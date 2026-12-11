package cms

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
)

// 首页没有文章时，访客看到订阅引导，站长看到写第一篇的入口。
func TestHomeEmptyStateForGuestAndAdmin(t *testing.T) {
	a := newTestApp(t)
	if err := a.db.Where("1 = 1").Delete(&Post{}).Error; err != nil {
		t.Fatalf("清空文章失败: %v", err)
	}
	chdirModuleRoot(t)
	if err := a.loadTemplates(); err != nil {
		t.Fatalf("加载模板失败: %v", err)
	}
	gin.SetMode(gin.TestMode)
	a.router = a.buildRouter()

	w := httptest.NewRecorder()
	a.router.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/", nil))
	guest := w.Body.String()
	if w.Code != http.StatusOK {
		t.Fatalf("首页状态码 = %d, want 200，响应：%s", w.Code, guest)
	}
	for _, want := range []string{"还没有发布任何内容", "站点还在准备中", `href="/feed.xml"`} {
		if !strings.Contains(guest, want) {
			t.Fatalf("访客空态缺少 %q", want)
		}
	}
	if strings.Contains(guest, "写第一篇") {
		t.Fatal("访客不应看到写文章入口")
	}

	login := loginAdminFromIP(t, a, "127.0.0.1", "admin", "admin123")
	var session *http.Cookie
	for _, c := range login.Result().Cookies() {
		if c.Name == "cms_session" {
			session = c
		}
	}
	if session == nil {
		t.Fatal("管理员登录后应下发会话 cookie")
	}

	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.AddCookie(session)
	w = httptest.NewRecorder()
	a.router.ServeHTTP(w, req)
	admin := w.Body.String()
	for _, want := range []string{"写第一篇", "/admin/posts/new?type=post"} {
		if !strings.Contains(admin, want) {
			t.Fatalf("站长空态缺少 %q", want)
		}
	}
	if strings.Contains(admin, "站点还在准备中") {
		t.Fatal("站长不应看到给访客的准备中提示")
	}
}
