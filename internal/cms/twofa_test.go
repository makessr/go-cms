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

func TestTOTPMatchesRFC6238Vectors(t *testing.T) {
	// RFC 6238 Appendix B 的 SHA-1 测试向量（密钥为 ASCII "12345678901234567890"）。
	secret := "GEZDGNBVGY3TQOJQGEZDGNBVGY3TQOJQ"
	cases := []struct {
		unix int64
		want string
	}{
		{59, "287082"},
		{1111111109, "081804"},
		{1234567890, "005924"},
		{2000000000, "279037"},
	}
	for _, c := range cases {
		got, err := totpCode(secret, time.Unix(c.unix, 0))
		if err != nil {
			t.Fatalf("totpCode(%d): %v", c.unix, err)
		}
		if got != c.want {
			t.Fatalf("T=%d 验证码 = %q, want %q", c.unix, got, c.want)
		}
	}
}

func TestVerifyTOTPAllowsOneStepSkew(t *testing.T) {
	secret, err := newTOTPSecret()
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	code, err := totpCode(secret, now)
	if err != nil {
		t.Fatal(err)
	}
	if !verifyTOTP(secret, code, now) {
		t.Fatal("当前验证码应通过")
	}
	if !verifyTOTP(secret, code, now.Add(30*time.Second)) {
		t.Fatal("前后一个步长内应通过")
	}
	if verifyTOTP(secret, code, now.Add(90*time.Second)) {
		t.Fatal("超过一个步长不应通过")
	}
	prev, _ := totpCode(secret, now.Add(-30*time.Second))
	if !verifyTOTP(secret, prev, now) {
		t.Fatal("上一步长的验证码应通过")
	}
	if verifyTOTP(secret, "abcdef", now) {
		t.Fatal("非数字验证码应拒绝")
	}
	if verifyTOTP("", code, now) {
		t.Fatal("空密钥应拒绝")
	}
}

var pendingRe = regexp.MustCompile(`name="pending" value="([^"]+)"`)

// postLogin 取登录页 CSRF 后提交表单。
func postLogin(t *testing.T, a *App, path string, form url.Values) *httptest.ResponseRecorder {
	t.Helper()
	w := httptest.NewRecorder()
	a.router.ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))
	csrf := csrfCookieFrom(w)
	if csrf == "" {
		t.Fatalf("登录页应下发 CSRF cookie")
	}
	form.Set("_csrf", csrf)
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.AddCookie(&http.Cookie{Name: "cms_csrf", Value: csrf})
	w = httptest.NewRecorder()
	a.router.ServeHTTP(w, req)
	return w
}

// pendingFromBody 从两步验证页面里取出签名令牌。
func pendingFromBody(t *testing.T, body string) string {
	t.Helper()
	m := pendingRe.FindStringSubmatch(body)
	if len(m) != 2 {
		t.Fatalf("页面里没有 pending 令牌: %s", truncateRunes(body, 300))
	}
	return m[1]
}

// enable2FA 直接给用户打开两步验证，返回密钥。
func enable2FA(t *testing.T, a *App, u *User) string {
	t.Helper()
	secret, err := newTOTPSecret()
	if err != nil {
		t.Fatal(err)
	}
	if err := a.db.Model(&User{}).Where("id = ?", u.ID).Updates(map[string]any{
		"two_factor_secret":  secret,
		"two_factor_enabled": true,
	}).Error; err != nil {
		t.Fatal(err)
	}
	return secret
}

func TestAdminLoginRequiresTOTP(t *testing.T) {
	a := newTestApp(t)
	chdirModuleRoot(t)
	if err := a.loadTemplates(); err != nil {
		t.Fatalf("加载模板失败: %v", err)
	}
	a.router = a.buildRouter()

	hash, _ := hashPassword("SuperSecret1")
	u := User{Username: "totp-admin", Email: "totp@example.com", Role: RoleAdmin, PasswordHash: hash}
	if err := a.db.Create(&u).Error; err != nil {
		t.Fatal(err)
	}
	secret := enable2FA(t, a, &u)

	// 密码正确后应停在验证码步骤，不建会话。
	w := postLogin(t, a, "/admin/login", url.Values{"username": {"totp-admin"}, "password": {"SuperSecret1"}})
	if w.Code != http.StatusOK {
		t.Fatalf("密码通过后应返回验证码页，实际 %d", w.Code)
	}
	body := w.Body.String()
	if !strings.Contains(body, "两步验证") || !strings.Contains(body, "name=\"code\"") {
		t.Fatalf("验证码页内容不符: %s", truncateRunes(body, 300))
	}
	var sessions int64
	a.db.Model(&Session{}).Count(&sessions)
	if sessions != 0 {
		t.Fatalf("验证码未通过不应创建会话，实际 %d", sessions)
	}
	pending := pendingFromBody(t, body)

	// 错误验证码：401，不建会话，写审计日志。
	w = postLogin(t, a, "/admin/login", url.Values{"pending": {pending}, "code": {"000000"}})
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("错误验证码应 401，实际 %d", w.Code)
	}
	a.db.Model(&Session{}).Count(&sessions)
	if sessions != 0 {
		t.Fatal("错误验证码不应创建会话")
	}
	var failed LoginLog
	if err := a.db.Where("method = ? AND success = ?", "2fa", false).First(&failed).Error; err != nil {
		t.Fatalf("应记录失败的验证码尝试: %v", err)
	}
	if failed.Username != "totp-admin" || failed.Reason != "totp" {
		t.Fatalf("失败日志内容不符: %+v", failed)
	}

	// 正确验证码：302，建会话，审计日志成功。
	code, _ := totpCode(secret, time.Now())
	w = postLogin(t, a, "/admin/login", url.Values{"pending": {pending}, "code": {code}})
	if w.Code != http.StatusFound {
		t.Fatalf("正确验证码应 302，实际 %d：%s", w.Code, truncateRunes(w.Body.String(), 200))
	}
	a.db.Model(&Session{}).Count(&sessions)
	if sessions != 1 {
		t.Fatalf("应创建一个会话，实际 %d", sessions)
	}
	var ok LoginLog
	if err := a.db.Where("method = ? AND success = ?", "2fa", true).First(&ok).Error; err != nil {
		t.Fatalf("应记录成功的验证码登录: %v", err)
	}
	if ok.UserID != u.ID {
		t.Fatalf("日志用户 = %d, want %d", ok.UserID, u.ID)
	}
}

func TestWrongPasswordIsAudited(t *testing.T) {
	a := newTestApp(t)
	chdirModuleRoot(t)
	if err := a.loadTemplates(); err != nil {
		t.Fatalf("加载模板失败: %v", err)
	}
	a.router = a.buildRouter()

	hash, _ := hashPassword("SuperSecret1")
	u := User{Username: "audit-user", Email: "audit@example.com", Role: RoleAdmin, PasswordHash: hash}
	if err := a.db.Create(&u).Error; err != nil {
		t.Fatal(err)
	}
	w := postLogin(t, a, "/admin/login", url.Values{"username": {"audit-user"}, "password": {"wrong-pass"}})
	if w.Code != http.StatusUnauthorized {
		t.Fatalf("错误密码应 401，实际 %d", w.Code)
	}
	var log LoginLog
	if err := a.db.Where("username = ? AND method = ?", "audit-user", "password").First(&log).Error; err != nil {
		t.Fatalf("应记录密码失败日志: %v", err)
	}
	if log.Success || log.Reason != "password" || log.UserID != u.ID {
		t.Fatalf("失败日志内容不符: %+v", log)
	}
}

func TestFrontLoginRequiresTOTP(t *testing.T) {
	a := newTestApp(t)
	chdirModuleRoot(t)
	if err := a.loadTemplates(); err != nil {
		t.Fatalf("加载模板失败: %v", err)
	}
	a.router = a.buildRouter()

	hash, _ := hashPassword("SuperSecret1")
	u := User{Username: "totp-member", Email: "member@example.com", Role: RoleAuthor, PasswordHash: hash}
	if err := a.db.Create(&u).Error; err != nil {
		t.Fatal(err)
	}
	secret := enable2FA(t, a, &u)

	w := postLogin(t, a, "/login", url.Values{"username": {"totp-member"}, "password": {"SuperSecret1"}})
	if w.Code != http.StatusOK {
		t.Fatalf("前台密码通过后应返回验证码页，实际 %d", w.Code)
	}
	pending := pendingFromBody(t, w.Body.String())
	code, _ := totpCode(secret, time.Now())
	w = postLogin(t, a, "/login", url.Values{"pending": {pending}, "code": {code}})
	if w.Code != http.StatusFound {
		t.Fatalf("前台验证码通过应 302，实际 %d：%s", w.Code, truncateRunes(w.Body.String(), 200))
	}
	if loc := w.Header().Get("Location"); loc != "/community" {
		t.Fatalf("跳转地址 = %q, want /community", loc)
	}
	var session Session
	if err := a.db.Where("user_id = ?", u.ID).First(&session).Error; err != nil {
		t.Fatalf("应创建前台会话: %v", err)
	}
}

func TestProfile2FAEnableAndDisable(t *testing.T) {
	a := newTestApp(t)
	chdirModuleRoot(t)
	if err := a.loadTemplates(); err != nil {
		t.Fatalf("加载模板失败: %v", err)
	}
	a.router = a.buildRouter()

	hash, _ := hashPassword("SuperSecret1")
	u := User{Username: "profile-2fa", Email: "p2fa@example.com", Role: RoleAdmin, PasswordHash: hash}
	if err := a.db.Create(&u).Error; err != nil {
		t.Fatal(err)
	}
	sess := Session{Token: "p2fa-session-" + randomHex(6), UserID: u.ID, ExpiresAt: time.Now().Add(time.Hour)}
	if err := a.db.Create(&sess).Error; err != nil {
		t.Fatal(err)
	}

	// 生成密钥。
	w := postWithSession(t, a, sess.Token, "/admin/profile/2fa/setup", url.Values{})
	if w.Code != http.StatusFound {
		t.Fatalf("生成密钥应 302，实际 %d", w.Code)
	}
	var fresh User
	a.db.First(&fresh, u.ID)
	if fresh.TwoFactorSecret == "" || fresh.TwoFactorEnabled {
		t.Fatalf("生成后应有密钥但未开启: %+v", fresh)
	}

	// 错误验证码不开启。
	if w := postWithSession(t, a, sess.Token, "/admin/profile/2fa/enable", url.Values{"code": {"000000"}}); w.Code != http.StatusFound {
		t.Fatalf("开启接口应 302，实际 %d", w.Code)
	}
	a.db.First(&fresh, u.ID)
	if fresh.TwoFactorEnabled {
		t.Fatal("错误验证码不应开启两步验证")
	}

	// 正确验证码开启。
	code, _ := totpCode(fresh.TwoFactorSecret, time.Now())
	if w := postWithSession(t, a, sess.Token, "/admin/profile/2fa/enable", url.Values{"code": {code}}); w.Code != http.StatusFound {
		t.Fatalf("开启接口应 302，实际 %d", w.Code)
	}
	a.db.First(&fresh, u.ID)
	if !fresh.TwoFactorEnabled {
		t.Fatal("正确验证码应开启两步验证")
	}

	// 资料页展示已开启与关闭入口。
	w = httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/admin/profile", nil)
	req.AddCookie(&http.Cookie{Name: sessionCookie, Value: sess.Token})
	a.router.ServeHTTP(w, req)
	if !strings.Contains(w.Body.String(), "已开启") || !strings.Contains(w.Body.String(), "关闭两步验证") {
		t.Fatalf("资料页应展示已开启状态: %s", truncateRunes(w.Body.String(), 300))
	}

	// 关闭：需要密码 + 验证码。
	code, _ = totpCode(fresh.TwoFactorSecret, time.Now())
	if w := postWithSession(t, a, sess.Token, "/admin/profile/2fa/disable", url.Values{"password": {"SuperSecret1"}, "code": {code}}); w.Code != http.StatusFound {
		t.Fatalf("关闭接口应 302，实际 %d", w.Code)
	}
	a.db.First(&fresh, u.ID)
	if fresh.TwoFactorEnabled || fresh.TwoFactorSecret != "" {
		t.Fatalf("关闭后应清除密钥: %+v", fresh)
	}

	// 关闭后用密码即可登录。
	w = postLogin(t, a, "/admin/login", url.Values{"username": {"profile-2fa"}, "password": {"SuperSecret1"}})
	if w.Code != http.StatusFound {
		t.Fatalf("关闭两步验证后密码登录应 302，实际 %d", w.Code)
	}
}

func TestLoginLogsPageFilters(t *testing.T) {
	a := newTestApp(t)
	chdirModuleRoot(t)
	if err := a.loadTemplates(); err != nil {
		t.Fatalf("加载模板失败: %v", err)
	}
	a.router = a.buildRouter()

	admin := User{Username: "logs-admin", Email: "logs@example.com", Role: RoleAdmin}
	if err := a.db.Create(&admin).Error; err != nil {
		t.Fatal(err)
	}
	sess := Session{Token: "logs-session-" + randomHex(6), UserID: admin.ID, ExpiresAt: time.Now().Add(time.Hour)}
	if err := a.db.Create(&sess).Error; err != nil {
		t.Fatal(err)
	}
	for _, l := range []LoginLog{
		{Username: "u1", Method: "password", Success: false, Reason: "password", IP: "1.1.1.1"},
		{Username: "u2", Method: "password", Success: true, Reason: "ok", IP: "2.2.2.2"},
		{Username: "u3", Method: "2fa", Success: false, Reason: "totp", IP: "3.3.3.3"},
	} {
		if err := a.db.Create(&l).Error; err != nil {
			t.Fatal(err)
		}
	}

	get := func(path string) string {
		w := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.AddCookie(&http.Cookie{Name: sessionCookie, Value: sess.Token})
		a.router.ServeHTTP(w, req)
		if w.Code != http.StatusOK {
			t.Fatalf("%s 状态 = %d", path, w.Code)
		}
		return w.Body.String()
	}

	all := get("/admin/login-logs")
	for _, want := range []string{"登录审计", "u1", "u2", "u3", "验证码", "失败", "成功"} {
		if !strings.Contains(all, want) {
			t.Fatalf("全部日志页缺少 %q", want)
		}
	}

	failed := get("/admin/login-logs?result=fail")
	if strings.Contains(failed, "u2") {
		t.Fatal("失败筛选不应包含成功记录 u2")
	}
	if !strings.Contains(failed, "u1") || !strings.Contains(failed, "u3") {
		t.Fatal("失败筛选应包含 u1 与 u3")
	}
}

// postWithSession 用已有登录态提交后台表单（CSRF 取自后台页面）。
func postWithSession(t *testing.T, a *App, token, path string, form url.Values) *httptest.ResponseRecorder {
	t.Helper()
	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/admin", nil)
	req.AddCookie(&http.Cookie{Name: sessionCookie, Value: token})
	a.router.ServeHTTP(w, req)
	csrf := csrfCookieFrom(w)
	if csrf == "" {
		t.Fatal("后台页面应下发 CSRF cookie")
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
