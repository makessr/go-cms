package cms

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"

	"github.com/gin-gonic/gin"
)

func newAssetRouter(t *testing.T, root string, versioned bool) *gin.Engine {
	t.Helper()
	gin.SetMode(gin.TestMode)
	r := gin.New()
	app := &App{cfg: Config{UploadDir: root}}
	handler := func(c *gin.Context) { app.serveFile(c, root, versioned) }
	r.GET("/f/*filepath", handler)
	r.HEAD("/f/*filepath", handler)
	return r
}

func TestServeFileCachingHeaders(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "app.css"), []byte("body{}"), 0o644); err != nil {
		t.Fatal(err)
	}

	r := newAssetRouter(t, dir, true)
	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/f/app.css?v=abc123", nil)
	r.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d", w.Code)
	}
	if got := w.Header().Get("Cache-Control"); got != "public, max-age=31536000, immutable" {
		t.Fatalf("带版本号应长缓存，实际 %q", got)
	}
	etag := w.Header().Get("ETag")
	if etag == "" {
		t.Fatal("应返回 ETag")
	}

	w = httptest.NewRecorder()
	req = httptest.NewRequest(http.MethodGet, "/f/app.css?v=abc123", nil)
	req.Header.Set("If-None-Match", etag)
	r.ServeHTTP(w, req)
	if w.Code != http.StatusNotModified {
		t.Fatalf("ETag 命中应 304，实际 %d", w.Code)
	}
	if w.Body.Len() != 0 {
		t.Fatalf("304 不应有响应体，实际 %d 字节", w.Body.Len())
	}

	// 不带版本号时只缓存一小时，避免直接访问拿到过期文件。
	w = httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/f/app.css", nil))
	if got := w.Header().Get("Cache-Control"); got != "public, max-age=3600" {
		t.Fatalf("不带版本号的缓存策略不对: %q", got)
	}
}

func TestServeUploadsUsesMonthCache(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "pic.webp"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	r := newAssetRouter(t, dir, false)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/f/pic.webp", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("status = %d", w.Code)
	}
	if got := w.Header().Get("Cache-Control"); got != "public, max-age=2592000" {
		t.Fatalf("附件缓存策略不对: %q", got)
	}
}

func TestServeFileBlocksTraversal(t *testing.T) {
	parent := t.TempDir()
	root := filepath.Join(parent, "uploads")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatal(err)
	}
	secret := filepath.Join(parent, "secret.txt")
	if err := os.WriteFile(secret, []byte("top secret"), 0o644); err != nil {
		t.Fatal(err)
	}
	r := newAssetRouter(t, root, false)
	for _, target := range []string{"/f/../secret.txt", "/f/..%2Fsecret.txt", "/f/%2e%2e/secret.txt"} {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, target, nil))
		if w.Code == http.StatusOK {
			t.Fatalf("%s 不应读到目录外的文件", target)
		}
	}
}

func TestServeFileMissingReturns404(t *testing.T) {
	r := newAssetRouter(t, t.TempDir(), true)
	w := httptest.NewRecorder()
	r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/f/nope.css", nil))
	if w.Code != http.StatusNotFound {
		t.Fatalf("status = %d", w.Code)
	}
}

func TestEtagMatch(t *testing.T) {
	etag := `W/"1a2b-3c"`
	cases := map[string]bool{
		etag:                   true,
		`"1a2b-3c"`:            true,
		`W/"1a2b-3c", "other"`: true,
		`*`:                    true,
		`"zzz"`:                false,
		``:                     false,
	}
	for header, want := range cases {
		if got := etagMatch(header, etag); got != want {
			t.Fatalf("etagMatch(%q) = %v, want %v", header, got, want)
		}
	}
}

func TestThemeVersionFollowsContent(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "theme.css")
	if err := os.WriteFile(p, []byte("a{color:red}"), 0o644); err != nil {
		t.Fatal(err)
	}
	app := &App{}
	v1 := app.themeVersion(p)
	if v1 == "" || v1 == "0" {
		t.Fatalf("主题版本不应为空: %q", v1)
	}
	if got := app.themeVersion(p); got != v1 {
		t.Fatalf("同一文件版本应稳定: %q vs %q", got, v1)
	}
	if err := os.WriteFile(p, []byte("a{color:blue}"), 0o644); err != nil {
		t.Fatal(err)
	}
	// 确保 mtime 变化（部分文件系统精度较粗）。
	info, _ := os.Stat(p)
	if info.Size() == int64(len("a{color:red}")) {
		// 长度不同时 size 已经变化，无需额外处理。
	}
	if v2 := app.themeVersion(p); v2 == v1 {
		t.Fatalf("内容变化后版本应变化: %q", v2)
	}
}
