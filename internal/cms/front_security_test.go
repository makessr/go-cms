package cms

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"
)

// newFrontSecurityApp 建一个普通成员账号与会话的后台路由，用来测前台安全设置。
func newFrontSecurityApp(t *testing.T) (*App, *User, *Session) {
	t.Helper()
	a := newTestApp(t)
	chdirModuleRoot(t)
	if err := a.loadTemplates(); err != nil {
		t.Fatalf("加载模板失败: %v", err)
	}
	a.router = a.buildRouter()
	hash, _ := hashPassword("SuperSecret1")
	u := User{Username: "sec-member", Email: "sec@example.com", Role: RoleMember, PasswordHash: hash}
	if err := a.db.Create(&u).Error; err != nil {
		t.Fatal(err)
	}
	sess := Session{Token: "sec-session-" + randomHex(6), UserID: u.ID, ExpiresAt: time.Now().Add(time.Hour)}
	if err := a.db.Create(&sess).Error; err != nil {
		t.Fatal(err)
	}
	return a, &u, &sess
}

// frontPost 用成员会话提交前台表单（CSRF 取自安全设置页）。
func frontPost(t *testing.T, a *App, token, path string, form url.Values) *httptest.ResponseRecorder {
	t.Helper()
	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/settings/security", nil)
	req.AddCookie(&http.Cookie{Name: sessionCookie, Value: token})
	a.router.ServeHTTP(w, req)
	csrf := csrfCookieFrom(w)
	if csrf == "" {
		t.Fatal("安全设置页应下发 CSRF cookie")
	}
	form.Set("_csrf", csrf)
	req = httptest.NewRequest(http.MethodPost, path, strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.AddCookie(&http.Cookie{Name: "cms_csrf", Value: csrf})
	req.AddCookie(&http.Cookie{Name: sessionCookie, Value: token})
	w = httptest.NewRecorder()
	a.router.ServeHTTP(w, req)
	return w
}

func TestFrontSecurityPageRequiresLogin(t *testing.T) {
	a := newTestApp(t)
	chdirModuleRoot(t)
	if err := a.loadTemplates(); err != nil {
		t.Fatal(err)
	}
	a.router = a.buildRouter()

	w := getWithSession(t, a, "/settings/security", "")
	if w.Code != http.StatusFound {
		t.Fatalf("未登录应 302，实际 %d", w.Code)
	}
	if loc := w.Header().Get("Location"); !strings.Contains(loc, "/login?next=/settings/security") {
		t.Fatalf("应跳转登录并带回跳地址，实际 %q", loc)
	}
}

func TestFrontSecurityPageShowsRecentLogins(t *testing.T) {
	a, u, sess := newFrontSecurityApp(t)
	if err := a.db.Create(&LoginLog{
		UserID: u.ID, Username: u.Username, Method: "password", Success: true, Reason: "ok", IP: "10.0.0.7",
	}).Error; err != nil {
		t.Fatal(err)
	}
	if err := a.db.Create(&LoginLog{
		UserID: u.ID, Username: u.Username, Method: "password", Success: false, Reason: "password", IP: "10.0.0.8",
	}).Error; err != nil {
		t.Fatal(err)
	}

	w := getWithSession(t, a, "/settings/security", sess.Token)
	if w.Code != http.StatusOK {
		t.Fatalf("页面应 200，实际 %d：%s", w.Code, truncateRunes(w.Body.String(), 200))
	}
	body := w.Body.String()
	for _, want := range []string{"最近登录", "10.0.0.7", "10.0.0.8", "密码登录", "密码错误"} {
		if !strings.Contains(body, want) {
			t.Fatalf("页面应包含 %q", want)
		}
	}
}

func TestFrontSecurityRecoveryEmailFlow(t *testing.T) {
	a, u, sess := newFrontSecurityApp(t)
	mail := captureMail(a)

	w := frontPost(t, a, sess.Token, "/settings/security/recovery-email/send", url.Values{
		"password":       {"SuperSecret1"},
		"recovery_email": {"backup@example.com"},
	})
	if w.Code != http.StatusFound {
		t.Fatalf("发送验证码应 302，实际 %d", w.Code)
	}
	if mail.to != "backup@example.com" {
		t.Fatalf("验证码应发到备用邮箱，实际 %q", mail.to)
	}
	fresh, err := a.refreshUser(u.ID)
	if err != nil {
		t.Fatal(err)
	}
	if fresh.RecoveryEmail != "backup@example.com" || fresh.RecoveryEmailVerified {
		t.Fatalf("备用邮箱应待验证，实际 %+v", fresh.RecoveryEmail)
	}

	w = frontPost(t, a, sess.Token, "/settings/security/recovery-email/verify", url.Values{
		"code": {emailCodeFrom(t, mail.text)},
	})
	if w.Code != http.StatusFound {
		t.Fatalf("验证备用邮箱应 302，实际 %d", w.Code)
	}
	fresh, _ = a.refreshUser(u.ID)
	if !fresh.RecoveryEmailVerified {
		t.Fatal("验证码正确后备用邮箱应已验证")
	}
	if fresh.VerifyCodeHash != "" {
		t.Fatal("验证成功后验证码哈希应清空")
	}

	// 页面应展示已验证状态。
	if page := getWithSession(t, a, "/settings/security", sess.Token); !strings.Contains(page.Body.String(), "backup@example.com") {
		t.Fatal("安全设置页应显示备用邮箱")
	}

	w = frontPost(t, a, sess.Token, "/settings/security/recovery-email/remove", url.Values{
		"password": {"SuperSecret1"},
	})
	if w.Code != http.StatusFound {
		t.Fatalf("清除备用邮箱应 302，实际 %d", w.Code)
	}
	fresh, _ = a.refreshUser(u.ID)
	if fresh.RecoveryEmail != "" || fresh.RecoveryEmailVerified {
		t.Fatal("清除后备用邮箱应为空")
	}
}

func TestFrontSecurityTwoFAFlow(t *testing.T) {
	a, u, sess := newFrontSecurityApp(t)

	// 1. 生成密钥 → 页面出现二维码与密钥。
	w := frontPost(t, a, sess.Token, "/settings/security/2fa/setup", url.Values{})
	if w.Code != http.StatusFound {
		t.Fatalf("生成密钥应 302，实际 %d", w.Code)
	}
	fresh, _ := a.refreshUser(u.ID)
	if fresh.TwoFactorSecret == "" || fresh.TwoFactorEnabled {
		t.Fatalf("应处于待开启状态，实际 secret=%q enabled=%v", fresh.TwoFactorSecret, fresh.TwoFactorEnabled)
	}
	page := getWithSession(t, a, "/settings/security", sess.Token)
	if page.Code != http.StatusOK {
		t.Fatalf("页面应 200，实际 %d", page.Code)
	}
	body := page.Body.String()
	if !strings.Contains(body, `class="twofa-qr"`) || !strings.Contains(body, "<svg") {
		t.Fatal("待开启状态应展示二维码")
	}
	if !strings.Contains(body, fresh.TwoFactorSecret) {
		t.Fatal("待开启状态应展示手动密钥")
	}

	// 2. 输入正确验证码开启。
	code, err := totpCode(fresh.TwoFactorSecret, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	w = frontPost(t, a, sess.Token, "/settings/security/2fa/enable", url.Values{"code": {code}})
	if w.Code != http.StatusFound {
		t.Fatalf("开启应 302，实际 %d", w.Code)
	}
	fresh, _ = a.refreshUser(u.ID)
	if !fresh.TwoFactorEnabled {
		t.Fatal("验证码正确后应开启两步验证")
	}

	// 3. 生成恢复码：页面展示明文，库里存哈希。
	w = frontPost(t, a, sess.Token, "/settings/security/2fa/recovery", url.Values{
		"password": {"SuperSecret1"},
	})
	if w.Code != http.StatusOK {
		t.Fatalf("生成恢复码应 200，实际 %d", w.Code)
	}
	codes := recoveryCodeRe.FindAllString(w.Body.String(), -1)
	if len(codes) != recoveryCodeCount {
		t.Fatalf("应展示 %d 个恢复码，实际 %d", recoveryCodeCount, len(codes))
	}
	var rows int64
	a.db.Model(&TwoFactorRecoveryCode{}).Where("user_id = ?", u.ID).Count(&rows)
	if rows != recoveryCodeCount {
		t.Fatalf("应存 %d 条哈希，实际 %d", recoveryCodeCount, rows)
	}

	// 4. 关闭两步验证。
	code, _ = totpCode(fresh.TwoFactorSecret, time.Now())
	w = frontPost(t, a, sess.Token, "/settings/security/2fa/disable", url.Values{
		"password": {"SuperSecret1"},
		"code":     {code},
	})
	if w.Code != http.StatusFound {
		t.Fatalf("关闭应 302，实际 %d", w.Code)
	}
	fresh, _ = a.refreshUser(u.ID)
	if fresh.TwoFactorEnabled || fresh.TwoFactorSecret != "" {
		t.Fatalf("关闭后应清除密钥，实际 enabled=%v secret=%q", fresh.TwoFactorEnabled, fresh.TwoFactorSecret)
	}
	rows = 0
	a.db.Model(&TwoFactorRecoveryCode{}).Where("user_id = ?", u.ID).Count(&rows)
	if rows != 0 {
		t.Fatalf("关闭后恢复码应清空，实际 %d", rows)
	}
}
