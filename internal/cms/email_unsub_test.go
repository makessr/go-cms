package cms

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
)

func TestUnsubscribeTokenRoundTrip(t *testing.T) {
	a := newTestApp(t)
	token := a.unsubscribeToken(42)
	if token == "" {
		t.Fatal("令牌不应为空")
	}
	userID, ok := a.parseUnsubscribeToken(token)
	if !ok || userID != 42 {
		t.Fatalf("解析结果 = %d, %v", userID, ok)
	}

	if _, ok := a.parseUnsubscribeToken(""); ok {
		t.Fatal("空令牌不应通过")
	}
	if _, ok := a.parseUnsubscribeToken(token + "x"); ok {
		t.Fatal("篡改后的令牌不应通过")
	}
	if _, ok := a.parseUnsubscribeToken("bm90LWEtdG9rZW4="); ok {
		t.Fatal("乱码令牌不应通过")
	}
}

func TestUnsubscribeTokenIsStableAndSecretBound(t *testing.T) {
	a := newTestApp(t)
	first := a.unsubscribeToken(7)
	second := a.unsubscribeToken(7)
	if first != second {
		t.Fatal("同一用户的令牌应稳定，否则旧邮件里的链接会失效")
	}

	other := newTestApp(t)
	if _, ok := other.parseUnsubscribeToken(first); ok {
		t.Fatal("换一个站点密钥（新库）后旧令牌不应通过")
	}
}

func TestApplyEmailUnsubscribeKeepsSiteNotifications(t *testing.T) {
	a := newTestApp(t)
	u := User{Username: "erin", Email: "erin@example.com", Role: RoleAuthor}
	if err := a.db.Create(&u).Error; err != nil {
		t.Fatal(err)
	}
	if err := a.saveNotificationPrefs(u.ID, notificationPrefs{Answer: true, Comment: true, Mention: true, Accept: true, Message: true, Email: true}); err != nil {
		t.Fatal(err)
	}
	if err := a.applyEmailUnsubscribe(u.ID); err != nil {
		t.Fatal(err)
	}
	prefs := a.notificationPrefs(u.ID)
	if prefs.Email {
		t.Fatal("退订后 Email 应为 false")
	}
	if !prefs.Answer || !prefs.Comment || !prefs.Mention || !prefs.Accept || !prefs.Message {
		t.Fatalf("退订不应关掉站内提醒: %+v", prefs)
	}
}

func TestUnsubscribePageAndSubmit(t *testing.T) {
	a := newTestApp(t)
	chdirModuleRoot(t)
	if err := a.loadTemplates(); err != nil {
		t.Fatalf("加载模板失败: %v", err)
	}
	a.router = a.buildRouter()
	gin.SetMode(gin.TestMode)

	u := User{Username: "frank", DisplayName: "Frank", Email: "frank@example.com", Role: RoleAuthor}
	if err := a.db.Create(&u).Error; err != nil {
		t.Fatal(err)
	}
	if err := a.saveNotificationPrefs(u.ID, notificationPrefs{Email: true}); err != nil {
		t.Fatal(err)
	}
	token := a.unsubscribeToken(u.ID)

	w := httptest.NewRecorder()
	a.router.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/unsubscribe?token="+url.QueryEscape(token), nil))
	if w.Code != http.StatusOK {
		t.Fatalf("退订页状态 = %d", w.Code)
	}
	body := w.Body.String()
	if !strings.Contains(body, "确认退订邮件") || !strings.Contains(body, "Frank") {
		t.Fatalf("退订页内容不符合预期: %s", truncateRunes(body, 200))
	}

	csrf := csrfCookieFrom(w)
	if csrf == "" {
		t.Fatal("退订页应下发 CSRF cookie")
	}

	form := url.Values{}
	form.Set("_csrf", csrf)
	form.Set("token", token)
	req := httptest.NewRequest(http.MethodPost, "/unsubscribe", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.AddCookie(&http.Cookie{Name: "cms_csrf", Value: csrf})
	w = httptest.NewRecorder()
	a.router.ServeHTTP(w, req)
	if w.Code != http.StatusFound {
		t.Fatalf("提交退订应 302，实际 %d：%s", w.Code, truncateRunes(w.Body.String(), 200))
	}
	if a.notificationPrefs(u.ID).Email {
		t.Fatal("提交后应关闭邮件提醒")
	}
}

func TestUnsubscribePageInvalidToken(t *testing.T) {
	a := newTestApp(t)
	chdirModuleRoot(t)
	if err := a.loadTemplates(); err != nil {
		t.Fatalf("加载模板失败: %v", err)
	}
	a.router = a.buildRouter()
	gin.SetMode(gin.TestMode)

	w := httptest.NewRecorder()
	a.router.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/unsubscribe?token=bad", nil))
	if w.Code != http.StatusBadRequest {
		t.Fatalf("无效令牌应返回 400，实际 %d", w.Code)
	}
	if !strings.Contains(w.Body.String(), "退订链接") {
		t.Fatal("无效令牌页面缺少提示")
	}
}

// chdirModuleRoot 切到仓库根目录，模板与静态资源路径都是相对根目录写的。
func chdirModuleRoot(t *testing.T) {
	t.Helper()
	wd, err := os.Getwd()
	if err != nil {
		t.Fatalf("获取工作目录失败: %v", err)
	}
	if err := os.Chdir(filepath.Join(wd, "..", "..")); err != nil {
		t.Fatalf("切换到仓库根目录失败: %v", err)
	}
	t.Cleanup(func() { _ = os.Chdir(wd) })
}

// csrfCookieFrom 从响应里取出 CSRF cookie 值。
func csrfCookieFrom(w *httptest.ResponseRecorder) string {
	for _, c := range w.Result().Cookies() {
		if c.Name == csrfCookie {
			return c.Value
		}
	}
	return ""
}
