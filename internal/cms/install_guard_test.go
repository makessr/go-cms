package cms

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
)

// 安装向导页面在数据库打开之前就要能访问。浏览器里残留一个 cms_session
// Cookie（同一主机换端口、或重装前的老站点）时，会话中间件不能去查库。
func TestSessionMiddlewareWithoutDatabase(t *testing.T) {
	gin.SetMode(gin.TestMode)
	a := &App{}

	r := gin.New()
	r.Use(a.sessionMiddleware())
	r.GET("/install", func(c *gin.Context) { c.String(http.StatusOK, "install") })

	req := httptest.NewRequest(http.MethodGet, "/install", nil)
	req.AddCookie(&http.Cookie{Name: sessionCookie, Value: "stale-token"})
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("带旧 Cookie 打开安装页得到 %d，期望 200", w.Code)
	}
	if body := w.Body.String(); body != "install" {
		t.Fatalf("安装页响应被替换：%q", body)
	}
}
