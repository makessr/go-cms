package cms

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"
)

var emailCodeRe = regexp.MustCompile(`[0-9]{6}`)

// captureMail 拦截安全邮件，返回最后一次发送的收件人与正文。
func captureMail(a *App) *struct {
	to   string
	text string
} {
	captured := &struct {
		to   string
		text string
	}{}
	a.mailSender = func(to, subject, text, html string) error {
		captured.to = to
		captured.text = text
		return nil
	}
	return captured
}

// emailCodeFrom 从邮件正文里取出 6 位验证码。
func emailCodeFrom(t *testing.T, text string) string {
	t.Helper()
	code := emailCodeRe.FindString(text)
	if code == "" {
		t.Fatalf("邮件正文里没有验证码: %s", truncateRunes(text, 200))
	}
	return code
}

func TestRecoveryEmailSetAndVerify(t *testing.T) {
	a, u, sess := newRecoveryTestApp(t)
	mail := captureMail(a)

	w := postWithSession(t, a, sess.Token, "/admin/profile/recovery-email/send", url.Values{
		"password":       {"SuperSecret1"},
		"recovery_email": {"backup@example.com"},
	})
	if w.Code != http.StatusFound {
		t.Fatalf("发送验证码应 302，实际 %d", w.Code)
	}
	if mail.to != "backup@example.com" {
		t.Fatalf("验证码应发到备用邮箱，实际 %q", mail.to)
	}
	var fresh User
	if err := a.db.First(&fresh, u.ID).Error; err != nil {
		t.Fatal(err)
	}
	if fresh.RecoveryEmail != "backup@example.com" || fresh.RecoveryEmailVerified {
		t.Fatalf("备用邮箱应已记录且待验证，实际 %+v", fresh)
	}
	if fresh.VerifyCodeHash == "" {
		t.Fatal("验证码哈希应入库")
	}

	code := emailCodeFrom(t, mail.text)
	w = postWithSession(t, a, sess.Token, "/admin/profile/recovery-email/verify", url.Values{"code": {code}})
	if w.Code != http.StatusFound {
		t.Fatalf("验证备用邮箱应 302，实际 %d", w.Code)
	}
	fresh = User{}
	if err := a.db.First(&fresh, u.ID).Error; err != nil {
		t.Fatal(err)
	}
	if !fresh.RecoveryEmailVerified {
		t.Fatal("验证码正确后备用邮箱应已验证")
	}
	if fresh.VerifyCodeHash != "" {
		t.Fatal("验证成功后验证码哈希应清空")
	}
}

func TestRecoveryEmailSendRequiresPassword(t *testing.T) {
	a, u, sess := newRecoveryTestApp(t)
	mail := captureMail(a)

	postWithSession(t, a, sess.Token, "/admin/profile/recovery-email/send", url.Values{
		"password":       {"wrong"},
		"recovery_email": {"backup@example.com"},
	})
	if mail.to != "" {
		t.Fatal("密码错误不应发送验证码")
	}
	var fresh User
	if err := a.db.First(&fresh, u.ID).Error; err != nil {
		t.Fatal(err)
	}
	if fresh.RecoveryEmail != "" {
		t.Fatal("密码错误不应写入备用邮箱")
	}
}

func TestLoginWithRecoveryEmailCode(t *testing.T) {
	a, u, _ := newRecoveryTestApp(t)
	enable2FA(t, a, u)
	if err := a.db.Model(&User{}).Where("id = ?", u.ID).Updates(map[string]any{
		"recovery_email":          "backup@example.com",
		"recovery_email_verified": true,
	}).Error; err != nil {
		t.Fatal(err)
	}
	mail := captureMail(a)

	// 密码阶段进入两步验证页，再点「发送验证码到备用邮箱」。
	w := postLogin(t, a, "/admin/login", url.Values{
		"username": {"recovery-admin"},
		"password": {"SuperSecret1"},
	})
	pending := pendingFromBody(t, w.Body.String())
	w = postLogin(t, a, "/admin/login/email-code", url.Values{"pending": {pending}})
	if w.Code != http.StatusOK {
		t.Fatalf("发送登录验证码应 200，实际 %d：%s", w.Code, truncateRunes(w.Body.String(), 300))
	}
	if !strings.Contains(w.Body.String(), "b***@example.com") {
		t.Fatalf("页面应展示打码后的备用邮箱: %s", truncateRunes(w.Body.String(), 300))
	}
	code := emailCodeFrom(t, mail.text)

	w = postLogin(t, a, "/admin/login", url.Values{"pending": {pending}, "code": {code}})
	if w.Code != http.StatusFound {
		t.Fatalf("邮箱验证码登录应 302，实际 %d：%s", w.Code, truncateRunes(w.Body.String(), 300))
	}
	var ok LoginLog
	if err := a.db.Where("method = ? AND success = ?", "email-recovery", true).Last(&ok).Error; err != nil {
		t.Fatalf("应记录邮箱验证码登录审计: %v", err)
	}

	// 验证码一次性：同一个 pending + code 再提交应失败。
	w = postLogin(t, a, "/admin/login", url.Values{"pending": {pending}, "code": {code}})
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("验证码重复使用应 401，实际 %d", w.Code)
	}
}

// loginAdminFromIP 用指定来源 IP 走一遍管理员密码登录。
func loginAdminFromIP(t *testing.T, a *App, ip, username, password string) *httptest.ResponseRecorder {
	t.Helper()
	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/admin/login", nil)
	req.RemoteAddr = ip + ":50000"
	a.router.ServeHTTP(w, req)
	csrf := csrfCookieFrom(w)
	if csrf == "" {
		t.Fatal("登录页应下发 CSRF cookie")
	}
	form := url.Values{"username": {username}, "password": {password}, "_csrf": {csrf}}
	req = httptest.NewRequest(http.MethodPost, "/admin/login", strings.NewReader(form.Encode()))
	req.RemoteAddr = ip + ":50000"
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.AddCookie(&http.Cookie{Name: "cms_csrf", Value: csrf})
	w = httptest.NewRecorder()
	a.router.ServeHTTP(w, req)
	return w
}

func TestNewAddressLoginAlert(t *testing.T) {
	a, u, _ := newRecoveryTestApp(t)

	// 先造一条历史成功登录（另一个 IP），建立基线。
	if err := a.db.Create(&LoginLog{
		UserID: u.ID, Username: u.Username, Method: "password", Success: true, Reason: "ok",
		IP: "10.1.1.1", CreatedAt: time.Now().Add(-24 * time.Hour),
	}).Error; err != nil {
		t.Fatal(err)
	}
	w := loginAdminFromIP(t, a, "10.2.2.2", "recovery-admin", "SuperSecret1")
	if w.Code != http.StatusFound {
		t.Fatalf("登录应 302，实际 %d", w.Code)
	}
	var alerts int64
	a.db.Model(&Notification{}).Where("user_id = ? AND kind = ?", u.ID, "security").Count(&alerts)
	if alerts != 1 {
		t.Fatalf("陌生 IP 登录应产生 1 条安全通知，实际 %d", alerts)
	}

	// 同一 IP 再次登录不再告警。
	loginAdminFromIP(t, a, "10.2.2.2", "recovery-admin", "SuperSecret1")
	a.db.Model(&Notification{}).Where("user_id = ? AND kind = ?", u.ID, "security").Count(&alerts)
	if alerts != 1 {
		t.Fatalf("同一 IP 重复登录不应重复告警，实际 %d", alerts)
	}

	// 首次登录（无历史记录）不告警。
	hash, _ := hashPassword("AnotherPass1")
	fresh := User{Username: "fresh-user", Email: "fresh@example.com", Role: RoleAuthor, PasswordHash: hash}
	if err := a.db.Create(&fresh).Error; err != nil {
		t.Fatal(err)
	}
	loginAdminFromIP(t, a, "10.9.9.9", "fresh-user", "AnotherPass1")
	a.db.Model(&Notification{}).Where("user_id = ? AND kind = ?", fresh.ID, "security").Count(&alerts)
	if alerts != 0 {
		t.Fatalf("首次登录不应告警，实际 %d", alerts)
	}
}
