package cms

import (
	"compress/gzip"
	"log"
	"net/http"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"
)

// gzipMiddleware 对文本类响应做 gzip 压缩。
// 只处理明确列出的文本类型；SSE（/events、/api/stream）、上传文件与静态资源
// 一律跳过，避免缓冲事件流或对已压缩的图片、zip 二次压缩。
func gzipMiddleware() gin.HandlerFunc {
	return func(c *gin.Context) {
		if gzipSkipPath(c.Request.URL.Path) {
			c.Next()
			return
		}
		w := &gzipResponseWriter{
			ResponseWriter: c.Writer,
			acceptGzip:     acceptsGzip(c.GetHeader("Accept-Encoding")),
		}
		c.Writer = w
		c.Next()
		if err := w.Close(); err != nil {
			log.Printf("gzip 关闭失败: %v", err)
		}
	}
}

// gzipSkipPath 判断请求路径是否不参与压缩：SSE 端点、上传文件与静态资源。
func gzipSkipPath(p string) bool {
	for _, prefix := range []string{"/events", "/api/stream", "/uploads/", "/static/"} {
		if strings.HasSuffix(prefix, "/") {
			if strings.HasPrefix(p, prefix) {
				return true
			}
			continue
		}
		if p == prefix || strings.HasPrefix(p, prefix+"/") {
			return true
		}
	}
	return false
}

// compressibleContentType 判断响应类型是否值得压缩。
func compressibleContentType(ct string) bool {
	if ct == "" {
		return false
	}
	if i := strings.IndexByte(ct, ';'); i >= 0 {
		ct = ct[:i]
	}
	switch strings.ToLower(strings.TrimSpace(ct)) {
	case "text/html", "application/json", "text/css", "application/javascript",
		"text/javascript", "text/plain", "application/xml", "text/xml":
		return true
	}
	return false
}

// acceptsGzip 解析 Accept-Encoding，支持 gzip、x-gzip 与通配符，
// 并尊重 q=0（客户端明确表示不接受）。
func acceptsGzip(header string) bool {
	for _, part := range strings.Split(header, ",") {
		item := strings.TrimSpace(part)
		if item == "" {
			continue
		}
		name, params, _ := strings.Cut(item, ";")
		name = strings.ToLower(strings.TrimSpace(name))
		if name != "gzip" && name != "x-gzip" && name != "*" {
			continue
		}
		q := 1.0
		for _, param := range strings.Split(params, ";") {
			k, v, ok := strings.Cut(strings.TrimSpace(param), "=")
			if !ok || !strings.EqualFold(strings.TrimSpace(k), "q") {
				continue
			}
			if f, err := strconv.ParseFloat(strings.TrimSpace(v), 64); err == nil {
				q = f
			}
		}
		if q > 0 {
			return true
		}
	}
	return false
}

// gzipResponseWriter 在写响应头时决定是否压缩，压缩后把字节流交给 gzip.Writer。
type gzipResponseWriter struct {
	gin.ResponseWriter
	gz         *gzip.Writer
	acceptGzip bool
	decided    bool
	shouldGzip bool
}

// WriteHeader 只记录状态码，此时处理器通常还没设置 Content-Type
// （gin 的 render 是先 Status 再写 Content-Type），所以压缩判断放到真正写响应体时。
func (w *gzipResponseWriter) WriteHeader(code int) {
	w.ResponseWriter.WriteHeader(code)
}

func (w *gzipResponseWriter) WriteHeaderNow() {
	if w.ResponseWriter.Written() {
		return
	}
	w.decide(w.Status())
	if w.shouldGzip {
		w.Header().Del("Content-Length")
		w.Header().Set("Content-Encoding", "gzip")
		w.gz = gzip.NewWriter(w.ResponseWriter)
	}
	w.ResponseWriter.WriteHeaderNow()
}

func (w *gzipResponseWriter) Write(b []byte) (int, error) {
	w.WriteHeaderNow()
	if w.gz != nil {
		return w.gz.Write(b)
	}
	return w.ResponseWriter.Write(b)
}

func (w *gzipResponseWriter) WriteString(s string) (int, error) {
	w.WriteHeaderNow()
	if w.gz != nil {
		return w.gz.Write([]byte(s))
	}
	return w.ResponseWriter.WriteString(s)
}

// Flush 先落定压缩头并刷出 gzip 缓冲，再把控制权交给底层；
// 这样 SSE 之外的流式响应也能及时到达客户端。
func (w *gzipResponseWriter) Flush() {
	w.WriteHeaderNow()
	if w.gz != nil {
		_ = w.gz.Flush()
	}
	w.ResponseWriter.Flush()
}

// Close 结束压缩流；未压缩或没有写过响应体时什么也不做。
func (w *gzipResponseWriter) Close() error {
	if w.gz == nil {
		return nil
	}
	err := w.gz.Close()
	w.gz = nil
	return err
}

// decide 只在第一次写头时判断一次，避免重复设置或二次压缩。
func (w *gzipResponseWriter) decide(status int) {
	if w.decided {
		return
	}
	w.decided = true
	if status < 200 || status == 204 || status == 304 {
		return
	}
	if !compressibleContentType(w.Header().Get("Content-Type")) {
		return
	}
	appendVary(w.Header(), "Accept-Encoding")
	if w.Header().Get("Content-Encoding") != "" {
		return // 上游已经压缩过，保持原样
	}
	w.shouldGzip = w.acceptGzip
}

// appendVary 把值追加到 Vary，保留已有的字段名并去重。
func appendVary(h http.Header, value string) {
	for _, line := range h["Vary"] {
		for _, item := range strings.Split(line, ",") {
			if strings.EqualFold(strings.TrimSpace(item), value) {
				return
			}
		}
	}
	h["Vary"] = append(h["Vary"], value)
}
