package cms

import (
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"testing"
	"time"
)

var recoveryCodeRe = regexp.MustCompile(`[A-Z2-7]{4}-[A-Z2-7]{4}`)

// newRecoveryTestApp 建一个带管理员与会话的测试站点。
func newRecoveryTestApp(t *testing.T) (*App, *User, *Session) {
	t.Helper()
	a := newTestApp(t)
	chdirModuleRoot(t)
	if err := a.loadTemplates(); err != nil {
		t.Fatalf("加载模板失败: %v", err)
	}
	a.router = a.buildRouter()
	hash, _ := hashPassword("SuperSecret1")
	u := User{Username: "recovery-admin", Email: "recovery@example.com", Role: RoleAdmin, PasswordHash: hash}
	if err := a.db.Create(&u).Error; err != nil {
		t.Fatal(err)
	}
	sess := Session{Token: "rec-session-" + randomHex(6), UserID: u.ID, ExpiresAt: time.Now().Add(time.Hour)}
	if err := a.db.Create(&sess).Error; err != nil {
		t.Fatal(err)
	}
	return a, &u, &sess
}

func TestRecoveryCodeGenerationRequiresPassword(t *testing.T) {
	a, u, sess := newRecoveryTestApp(t)
	enable2FA(t, a, u)

	if w := postWithSession(t, a, sess.Token, "/admin/profile/2fa/recovery", url.Values{"password": {"wrong"}}); w.Code != http.StatusFound {
		t.Fatalf("密码错误应 302，实际 %d", w.Code)
	}
	var n int64
	a.db.Model(&TwoFactorRecoveryCode{}).Count(&n)
	if n != 0 {
		t.Fatalf("密码错误不应生成恢复码，实际 %d", n)
	}
}

func TestRecoveryCodeLoginAndSingleUse(t *testing.T) {
	a, u, sess := newRecoveryTestApp(t)
	enable2FA(t, a, u)

	// 生成恢复码：页面只出现一次明文，库中只存哈希。
	w := postWithSession(t, a, sess.Token, "/admin/profile/2fa/recovery", url.Values{"password": {"SuperSecret1"}})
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
	if !strings.Contains(w.Body.String(), "recovery-admin") {
		t.Fatal("页面应来自个人资料页")
	}

	// 密码阶段通过后进入验证页，再用恢复码完成登录。
	w = postLogin(t, a, "/admin/login", url.Values{"username": {"recovery-admin"}, "password": {"SuperSecret1"}})
	pending := pendingFromBody(t, w.Body.String())
	w = postLogin(t, a, "/admin/login", url.Values{"pending": {pending}, "code": {codes[0]}})
	if w.Code != http.StatusFound {
		t.Fatalf("恢复码登录应 302，实际 %d：%s", w.Code, truncateRunes(w.Body.String(), 200))
	}
	var ok LoginLog
	if err := a.db.Where("method = ? AND success = ?", "recovery", true).Last(&ok).Error; err != nil {
		t.Fatalf("应记录恢复码登录审计: %v", err)
	}
	if ok.UserID != u.ID {
		t.Fatalf("审计用户 = %d, want %d", ok.UserID, u.ID)
	}
	var remaining int64
	a.db.Model(&TwoFactorRecoveryCode{}).Where("user_id = ? AND used_at IS NULL", u.ID).Count(&remaining)
	if remaining != recoveryCodeCount-1 {
		t.Fatalf("应消耗 1 个恢复码，剩余 %d", remaining)
	}

	// 同一个恢复码第二次使用必须失败，且写失败审计。
	var sessions int64
	a.db.Model(&Session{}).Count(&sessions)
	w = postLogin(t, a, "/admin/login", url.Values{"username": {"recovery-admin"}, "password": {"SuperSecret1"}})
	pending = pendingFromBody(t, w.Body.String())
	w = postLogin(t, a, "/admin/login", url.Values{"pending": {pending}, "code": {codes[0]}})
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("已用恢复码应 401，实际 %d", w.Code)
	}
	var fail LoginLog
	if err := a.db.Where("method = ? AND success = ? AND reason = ?", "2fa", false, "recovery").Last(&fail).Error; err != nil {
		t.Fatalf("应记录恢复码失败审计: %v", err)
	}
	var after int64
	a.db.Model(&Session{}).Count(&after)
	if after != sessions {
		t.Fatalf("失败登录不应新增会话，%d -> %d", sessions, after)
	}
}

func TestRecoveryCodesClearedOnDisable(t *testing.T) {
	a, u, sess := newRecoveryTestApp(t)
	secret := enable2FA(t, a, u)
	if w := postWithSession(t, a, sess.Token, "/admin/profile/2fa/recovery", url.Values{"password": {"SuperSecret1"}}); w.Code != http.StatusOK {
		t.Fatalf("生成恢复码应 200，实际 %d", w.Code)
	}
	code, _ := totpCode(secret, time.Now())
	if w := postWithSession(t, a, sess.Token, "/admin/profile/2fa/disable", url.Values{"password": {"SuperSecret1"}, "code": {code}}); w.Code != http.StatusFound {
		t.Fatalf("关闭两步验证应 302，实际 %d", w.Code)
	}
	var n int64
	a.db.Model(&TwoFactorRecoveryCode{}).Where("user_id = ?", u.ID).Count(&n)
	if n != 0 {
		t.Fatalf("关闭两步验证后应清空恢复码，实际 %d", n)
	}
}
