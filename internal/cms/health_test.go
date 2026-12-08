package cms

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
)

func TestHealthzOK(t *testing.T) {
	gin.SetMode(gin.TestMode)
	a := newTestApp(t)

	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodGet, "/healthz", nil)
	a.healthz(c)

	if w.Code != http.StatusOK {
		t.Fatalf("状态码 = %d，期望 200，body=%s", w.Code, w.Body.String())
	}
	if !strings.Contains(w.Body.String(), `"status":"ok"`) {
		t.Fatalf("响应缺少 status=ok: %s", w.Body.String())
	}
}

func TestHealthzDegradedWhenDBClosed(t *testing.T) {
	gin.SetMode(gin.TestMode)
	a := newTestApp(t)

	sqlDB, err := a.db.DB()
	if err != nil {
		t.Fatalf("取 sql.DB 失败: %v", err)
	}
	if err := sqlDB.Close(); err != nil {
		t.Fatalf("关闭数据库失败: %v", err)
	}

	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(http.MethodGet, "/healthz", nil)
	a.healthz(c)

	if w.Code != http.StatusServiceUnavailable {
		t.Fatalf("状态码 = %d，期望 503，body=%s", w.Code, w.Body.String())
	}
	if !strings.Contains(w.Body.String(), `"status":"degraded"`) {
		t.Fatalf("响应缺少 status=degraded: %s", w.Body.String())
	}
}
