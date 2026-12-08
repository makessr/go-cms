package cms

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
)

// newObservedEngine 用被测中间件搭一个最小引擎，避免依赖真实业务路由。
func newObservedEngine(t *testing.T, a *App) *gin.Engine {
	t.Helper()
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(a.observabilityMiddleware())
	r.Use(gin.Recovery())
	r.GET("/ok", func(c *gin.Context) { c.String(http.StatusOK, "ok") })
	r.GET("/missing", func(c *gin.Context) { c.String(http.StatusNotFound, "missing") })
	r.GET("/boom", func(c *gin.Context) { c.String(http.StatusInternalServerError, "boom") })
	r.GET("/panic", func(c *gin.Context) { panic("boom") })
	r.GET("/echo-request-id", func(c *gin.Context) {
		c.String(http.StatusOK, c.GetString(requestIDKey))
	})
	return r
}

func serveTestRequest(r http.Handler, target string, header http.Header) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodGet, target, nil)
	for k, values := range header {
		for _, v := range values {
			req.Header.Add(k, v)
		}
	}
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)
	return w
}

func TestObservabilityMiddlewareCountsRequests(t *testing.T) {
	a := newTestApp(t)
	a.metrics = newMetricsStore()
	r := newObservedEngine(t, a)

	// /boom 故意带查询串，验证指标与日志只记录路径、不记录查询参数。
	targets := []string{"/ok", "/missing", "/boom?token=super-secret", "/panic"}
	for _, target := range targets {
		serveTestRequest(r, target, nil)
	}

	snap := a.metrics.snapshot()
	if snap.Total != 4 {
		t.Fatalf("总请求数 = %d, want 4", snap.Total)
	}
	if snap.Status2xx != 1 || snap.Status3xx != 0 || snap.Status4xx != 1 || snap.Status5xx != 2 {
		t.Fatalf("状态码分布 = 2xx:%d 3xx:%d 4xx:%d 5xx:%d, want 1/0/1/2",
			snap.Status2xx, snap.Status3xx, snap.Status4xx, snap.Status5xx)
	}
	if snap.SampleCount != 4 {
		t.Fatalf("延迟样本数 = %d, want 4", snap.SampleCount)
	}
	if snap.AvgLatencyMS < 0 || snap.P95LatencyMS < 0 {
		t.Fatalf("延迟不应为负: avg=%v p95=%v", snap.AvgLatencyMS, snap.P95LatencyMS)
	}
	if len(snap.Recent5xx) != 2 {
		t.Fatalf("最近 5xx 条数 = %d, want 2", len(snap.Recent5xx))
	}
	if got := snap.Recent5xx[0].Path; got != "/panic" {
		t.Fatalf("最新 5xx 路径 = %q, want /panic（最新在前）", got)
	}
	if got := snap.Recent5xx[1].Path; got != "/boom" {
		t.Fatalf("5xx 路径 = %q, want /boom（不应带查询串）", got)
	}
	for _, rec := range snap.Recent5xx {
		if strings.Contains(rec.Path, "super-secret") {
			t.Fatalf("5xx 记录不应包含查询参数: %q", rec.Path)
		}
		if rec.RequestID == "" {
			t.Fatal("5xx 记录应带 request_id")
		}
		if rec.Status != http.StatusInternalServerError {
			t.Fatalf("5xx 记录状态 = %d", rec.Status)
		}
	}
}

func TestObservabilityMiddlewareGeneratesRequestID(t *testing.T) {
	a := newTestApp(t)
	a.metrics = newMetricsStore()
	r := newObservedEngine(t, a)

	// 客户端已带合法 ID：原样透传（响应头与上下文一致）。
	passed := http.Header{requestIDHeader: []string{"client-req-123"}}
	w := serveTestRequest(r, "/echo-request-id", passed)
	if w.Code != http.StatusOK {
		t.Fatalf("状态码 = %d, want 200", w.Code)
	}
	if got := w.Header().Get(requestIDHeader); got != "client-req-123" {
		t.Fatalf("响应头 request id = %q, want client-req-123", got)
	}
	if got := w.Body.String(); got != "client-req-123" {
		t.Fatalf("上下文 request id = %q, want client-req-123", got)
	}

	// 未带 ID：自动生成，两次请求不同，且响应头与上下文一致。
	w1 := serveTestRequest(r, "/echo-request-id", nil)
	w2 := serveTestRequest(r, "/echo-request-id", nil)
	first, second := w1.Body.String(), w2.Body.String()
	if first == "" || second == "" {
		t.Fatalf("自动生成的 request id 不应为空: %q %q", first, second)
	}
	if first == second {
		t.Fatalf("两次请求应生成不同 request id，实际都是 %q", first)
	}
	if got := w1.Header().Get(requestIDHeader); got != first {
		t.Fatalf("响应头 = %q, 上下文 = %q", got, first)
	}

	// 非法字符的 ID 不被接受，改用自动生成。
	bad := http.Header{requestIDHeader: []string{"bad id!"}}
	w3 := serveTestRequest(r, "/echo-request-id", bad)
	if got := w3.Body.String(); got == "" || got == "bad id!" {
		t.Fatalf("非法 request id 应被丢弃并重新生成，实际 %q", got)
	}
}

func TestMetricsRecent5xxKeepsLast50(t *testing.T) {
	m := newMetricsStore()
	for i := 0; i < 60; i++ {
		m.observe(http.StatusInternalServerError, requestError{
			Time:       time.Now(),
			RequestID:  fmt.Sprintf("rid-%02d", i),
			Method:     http.MethodGet,
			Path:       fmt.Sprintf("/err/%02d", i),
			Status:     http.StatusInternalServerError,
			DurationMS: float64(i),
		})
	}

	snap := m.snapshot()
	if snap.Total != 60 || snap.Status5xx != 60 {
		t.Fatalf("计数 = total:%d 5xx:%d, want 60/60", snap.Total, snap.Status5xx)
	}
	if len(snap.Recent5xx) != metricsRecent5xxLimit {
		t.Fatalf("最近 5xx 条数 = %d, want %d", len(snap.Recent5xx), metricsRecent5xxLimit)
	}
	if got := snap.Recent5xx[0].Path; got != "/err/59" {
		t.Fatalf("最新一条 = %q, want /err/59", got)
	}
	if got := snap.Recent5xx[len(snap.Recent5xx)-1].Path; got != "/err/10" {
		t.Fatalf("最旧一条 = %q, want /err/10", got)
	}
}

func TestAdminMetricsPageRenders(t *testing.T) {
	a := newTestApp(t)
	a.metrics = newMetricsStore()
	a.metrics.observe(http.StatusInternalServerError, requestError{
		Time:       time.Now(),
		RequestID:  "rid-page-1",
		Method:     http.MethodGet,
		Path:       "/boom",
		Status:     http.StatusInternalServerError,
		DurationMS: 12.5,
	})

	chdirModuleRoot(t)
	if err := a.loadTemplates(); err != nil {
		t.Skipf("模板不可加载，跳过后台页面渲染断言: %v", err)
	}
	gin.SetMode(gin.TestMode)
	a.router = a.buildRouter()

	w := adminGetAs(t, a, "/admin/metrics")
	if w.Code != http.StatusOK {
		t.Fatalf("后台指标页状态码 = %d, want 200: %s", w.Code, w.Body.String())
	}
	body := w.Body.String()
	for _, want := range []string{"运行指标", "/boom", "rid-page-1"} {
		if !strings.Contains(body, want) {
			t.Fatalf("页面缺少 %q", want)
		}
	}
}

func TestHealthzIncludesRequestsTotal(t *testing.T) {
	a := newTestApp(t)
	a.metrics = newMetricsStore()
	gin.SetMode(gin.TestMode)
	a.router = a.buildRouter()

	w := serveTestRequest(a.router, "/healthz", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("healthz 状态码 = %d, want 200", w.Code)
	}
	// requests_total 统计的是已完成的请求，所以第一次请求读到 0。
	if !strings.Contains(w.Body.String(), `"requests_total":0`) {
		t.Fatalf("首次 healthz 的 requests_total 应为 0: %s", w.Body.String())
	}
	w2 := serveTestRequest(a.router, "/healthz", nil)
	if !strings.Contains(w2.Body.String(), `"requests_total":1`) {
		t.Fatalf("第二次 healthz 应包含 requests_total=1: %s", w2.Body.String())
	}
}
