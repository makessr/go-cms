package cms

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
)

func newGzipTestRouter() *gin.Engine {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(gzipMiddleware())
	return r
}

// getWithEncoding 发一个带 Accept-Encoding 的 GET，返回响应记录器。
func getWithEncoding(r http.Handler, path, acceptEncoding string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodGet, path, nil)
	if acceptEncoding != "" {
		req.Header.Set("Accept-Encoding", acceptEncoding)
	}
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w
}

func gunzipBody(t *testing.T, w *httptest.ResponseRecorder) string {
	t.Helper()
	zr, err := gzip.NewReader(bytes.NewReader(w.Body.Bytes()))
	if err != nil {
		t.Fatalf("响应不是合法 gzip: %v", err)
	}
	defer zr.Close()
	b, err := io.ReadAll(zr)
	if err != nil {
		t.Fatalf("解压响应失败: %v", err)
	}
	return string(b)
}

func hasHeaderToken(h http.Header, key, token string) bool {
	for _, line := range h.Values(key) {
		for _, item := range strings.Split(line, ",") {
			if strings.EqualFold(strings.TrimSpace(item), token) {
				return true
			}
		}
	}
	return false
}

func TestGzipCompressesHTML(t *testing.T) {
	r := newGzipTestRouter()
	body := strings.Repeat("<p>你好，世界</p>", 200)
	r.GET("/page", func(c *gin.Context) {
		c.Data(http.StatusOK, "text/html; charset=utf-8", []byte(body))
	})

	w := getWithEncoding(r, "/page", "gzip, deflate, br")
	if w.Code != http.StatusOK {
		t.Fatalf("状态码 = %d", w.Code)
	}
	if got := w.Header().Get("Content-Encoding"); got != "gzip" {
		t.Fatalf("Content-Encoding = %q, want gzip", got)
	}
	if !hasHeaderToken(w.Header(), "Vary", "Accept-Encoding") {
		t.Errorf("Vary = %q, 应包含 Accept-Encoding", w.Header().Values("Vary"))
	}
	if got := w.Header().Get("Content-Length"); got != "" {
		t.Errorf("压缩后不应保留 Content-Length，得到 %q", got)
	}
	if !bytes.HasPrefix(w.Body.Bytes(), []byte{0x1f, 0x8b}) {
		t.Errorf("响应体不是 gzip 流: %x", w.Body.Bytes()[:min(8, w.Body.Len())])
	}
	if got := gunzipBody(t, w); got != body {
		t.Errorf("解压后内容不一致: got %d bytes, want %d", len(got), len(body))
	}
}

func TestGzipCompressesJSON(t *testing.T) {
	r := newGzipTestRouter()
	r.GET("/api/data", func(c *gin.Context) {
		c.JSON(http.StatusOK, gin.H{"message": "你好", "ok": true})
	})

	w := getWithEncoding(r, "/api/data", "gzip")
	if got := w.Header().Get("Content-Encoding"); got != "gzip" {
		t.Fatalf("Content-Encoding = %q, want gzip", got)
	}
	var decoded map[string]any
	if err := json.Unmarshal([]byte(gunzipBody(t, w)), &decoded); err != nil {
		t.Fatalf("解压后 JSON 无效: %v", err)
	}
	if decoded["message"] != "你好" {
		t.Errorf("message = %v", decoded["message"])
	}
}

func TestGzipHonorsAcceptEncoding(t *testing.T) {
	r := newGzipTestRouter()
	r.GET("/page", func(c *gin.Context) {
		c.Data(http.StatusOK, "text/html; charset=utf-8", []byte("<p>plain</p>"))
	})

	w := getWithEncoding(r, "/page", "")
	if got := w.Header().Get("Content-Encoding"); got != "" {
		t.Errorf("未声明 Accept-Encoding 时不应压缩，得到 %q", got)
	}
	if !hasHeaderToken(w.Header(), "Vary", "Accept-Encoding") {
		t.Errorf("Vary 应包含 Accept-Encoding，得到 %q", w.Header().Values("Vary"))
	}
	if got := w.Body.String(); got != "<p>plain</p>" {
		t.Errorf("响应体 = %q", got)
	}

	w = getWithEncoding(r, "/page", "gzip;q=0")
	if got := w.Header().Get("Content-Encoding"); got != "" {
		t.Errorf("gzip;q=0 时不应压缩，得到 %q", got)
	}
}

func TestGzipSkipsEventStream(t *testing.T) {
	r := newGzipTestRouter()
	r.GET("/events", func(c *gin.Context) {
		c.Header("Content-Type", "text/event-stream")
		c.Status(http.StatusOK)
		c.Writer.WriteString("data: hello\n\n")
		c.Writer.Flush()
		c.Writer.WriteString("data: world\n\n")
		c.Writer.Flush()
	})

	w := getWithEncoding(r, "/events", "gzip")
	if got := w.Header().Get("Content-Encoding"); got != "" {
		t.Errorf("SSE 不应压缩，Content-Encoding = %q", got)
	}
	if !w.Flushed {
		t.Error("SSE 的 Flush 没有透传，事件会被缓冲")
	}
	if got := w.Body.String(); !strings.Contains(got, "data: hello") || !strings.Contains(got, "data: world") {
		t.Errorf("SSE 响应体缺少事件: %q", got)
	}
}

func TestGzipSkipsStaticAndUploads(t *testing.T) {
	r := newGzipTestRouter()
	r.GET("/static/site.css", func(c *gin.Context) {
		c.Data(http.StatusOK, "text/css; charset=utf-8", []byte("body{color:red}"))
	})
	r.GET("/uploads/2026/12/pic.webp", func(c *gin.Context) {
		c.Data(http.StatusOK, "image/webp", []byte("RIFFxxxxWEBP"))
	})

	for _, path := range []string{"/static/site.css", "/uploads/2026/12/pic.webp"} {
		w := getWithEncoding(r, path, "gzip")
		if got := w.Header().Get("Content-Encoding"); got != "" {
			t.Errorf("%s 不应压缩，Content-Encoding = %q", path, got)
		}
		if len(w.Body.Bytes()) == 0 {
			t.Errorf("%s 响应体为空", path)
		}
	}
}

func TestGzipSkipsAPIStreamPath(t *testing.T) {
	r := newGzipTestRouter()
	r.GET("/api/stream", func(c *gin.Context) {
		c.Data(http.StatusOK, "text/plain; charset=utf-8", []byte("data: 1\n\n"))
	})
	w := getWithEncoding(r, "/api/stream", "gzip")
	if got := w.Header().Get("Content-Encoding"); got != "" {
		t.Errorf("流式接口不应压缩，Content-Encoding = %q", got)
	}
}

func TestGzipDoesNotRecompress(t *testing.T) {
	r := newGzipTestRouter()
	r.GET("/encoded", func(c *gin.Context) {
		c.Header("Content-Encoding", "br")
		c.Data(http.StatusOK, "text/html; charset=utf-8", []byte("already-encoded"))
	})
	w := getWithEncoding(r, "/encoded", "gzip")
	if got := w.Header().Get("Content-Encoding"); got != "br" {
		t.Errorf("不应重复压缩，Content-Encoding = %q", got)
	}
	if got := w.Body.String(); got != "already-encoded" {
		t.Errorf("响应体被改动: %q", got)
	}
}

func TestAcceptsGzip(t *testing.T) {
	cases := []struct {
		header string
		want   bool
	}{
		{"gzip", true},
		{"GZIP, deflate", true},
		{"br, gzip;q=0.8", true},
		{"x-gzip", true},
		{"*", true},
		{"gzip;q=0", false},
		{"*;q=0", false},
		{"br, deflate", false},
		{"", false},
	}
	for _, c := range cases {
		if got := acceptsGzip(c.header); got != c.want {
			t.Errorf("acceptsGzip(%q) = %v, want %v", c.header, got, c.want)
		}
	}
}
