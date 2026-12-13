package cms

import (
	"crypto/hmac"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"log"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
	"golang.org/x/crypto/bcrypt"
)

const (
	sessionCookie      = "cms_session"
	ctxUserKey         = "cms_user"
	ctxSessionKey      = "cms_session_row"
	sessionTTL         = 7 * 24 * time.Hour
	sessionTTLRemember = 30 * 24 * time.Hour
	minPasswordLength  = 8
	pendingLoginTTL    = 5 * time.Minute
)

func hashPassword(pw string) (string, error) {
	b, err := bcrypt.GenerateFromPassword([]byte(pw), bcrypt.DefaultCost)
	return string(b), err
}

func checkPassword(hash, pw string) bool {
	return bcrypt.CompareHashAndPassword([]byte(hash), []byte(pw)) == nil
}

// dummyPasswordHash 是一个固定的 bcrypt 哈希（cost 10，与默认成本一致）。
// 账号不存在时也拿它执行一次真实的密码比较，让「用户不存在」与「密码错误」
// 的响应耗时接近，避免攻击者按时间差枚举账号。明文取自 bcrypt 官方示例，
// 不对应本站任何真实账号，也不存在被猜中的风险。
const dummyPasswordHash = "$2a$10$N9qo8uLOickgx2ZMRZoMyeIjZAgcfl7p92ldGxad68LJZdL17lhWy"

// sessionMiddleware 根据 Cookie 还原登录态，所有请求都会经过。
func (a *App) sessionMiddleware() gin.HandlerFunc {
	return func(c *gin.Context) {
		// 还没安装完成时数据库句柄是空的，带着旧 Cookie 打开安装向导不能再查库，
		// 否则会直接空指针。这里放过请求，让安装页自己处理。
		if a.db == nil {
			c.Next()
			return
		}
		// 静态资源不需要登录态。浏览器每开一个页面就并发拉十几个 CSS/JS/图片，
		// 每个都预加载一次 User 会白白放大数据库读压力。
		if isStaticAssetPath(c.Request.URL.Path) {
			c.Next()
			return
		}
		token, err := c.Cookie(sessionCookie)
		if err != nil || token == "" {
			c.Next()
			return
		}
		var s Session
		if err := a.db.Preload("User").Where("token = ?", token).First(&s).Error; err != nil {
			clearSessionCookie(c)
			c.Next()
			return
		}
		if s.ExpiresAt.Before(time.Now()) {
			a.db.Delete(&Session{}, s.ID)
			clearSessionCookie(c)
			c.Next()
			return
		}
		c.Set(ctxUserKey, &s.User)
		c.Set(ctxSessionKey, &s)
		c.Next()
	}
}

// CurrentUser 返回当前登录用户，未登录时为 nil。
func (a *App) CurrentUser(c *gin.Context) *User {
	v, ok := c.Get(ctxUserKey)
	if !ok {
		return nil
	}
	u, _ := v.(*User)
	return u
}

func (a *App) CurrentSession(c *gin.Context) *Session {
	v, ok := c.Get(ctxSessionKey)
	if !ok {
		return nil
	}
	s, _ := v.(*Session)
	return s
}

// RequireAuth 未登录时跳转登录页，并带上回跳地址。
func (a *App) RequireAuth() gin.HandlerFunc {
	return func(c *gin.Context) {
		if a.CurrentUser(c) == nil {
			next := c.Request.URL.RequestURI()
			c.Redirect(http.StatusFound, "/admin/login?next="+url.QueryEscape(next))
			c.Abort()
			return
		}
		c.Next()
	}
}

// RequireStaff 后台只允许员工（作者及以上）进入；前台注册的成员会被挡下。
func (a *App) RequireStaff() gin.HandlerFunc {
	return func(c *gin.Context) {
		u := a.CurrentUser(c)
		if u == nil {
			c.Redirect(http.StatusFound, "/login?next=/admin")
			c.Abort()
			return
		}
		if !a.can(u, RoleAuthor) {
			a.adminRender(c, http.StatusForbidden, "admin/forbidden", gin.H{"title": "没有权限"})
			c.Abort()
			return
		}
		c.Next()
	}
}

// RequireRole 要求至少达到指定角色。
func (a *App) RequireRole(role string) gin.HandlerFunc {
	return func(c *gin.Context) {
		u := a.CurrentUser(c)
		if u == nil {
			c.Redirect(http.StatusFound, "/admin/login")
			c.Abort()
			return
		}
		if !a.can(u, role) {
			a.adminRender(c, http.StatusForbidden, "admin/forbidden", gin.H{"title": "没有权限"})
			c.Abort()
			return
		}
		c.Next()
	}
}

func (a *App) startSession(c *gin.Context, userID uint, remember bool) error {
	ttl := sessionTTL
	if remember {
		ttl = sessionTTLRemember
	}
	s := Session{Token: randomHex(32), UserID: userID, ExpiresAt: time.Now().Add(ttl)}
	if err := a.db.Create(&s).Error; err != nil {
		return err
	}
	http.SetCookie(c.Writer, &http.Cookie{
		Name:     sessionCookie,
		Value:    s.Token,
		Path:     "/",
		MaxAge:   int(ttl.Seconds()),
		HttpOnly: true,
		Secure:   requestSecure(c),
		SameSite: http.SameSiteLaxMode,
	})
	return nil
}

func clearSessionCookie(c *gin.Context) {
	http.SetCookie(c.Writer, &http.Cookie{
		Name:     sessionCookie,
		Value:    "",
		Path:     "/",
		MaxAge:   -1,
		HttpOnly: true,
		Secure:   requestSecure(c),
		SameSite: http.SameSiteLaxMode,
	})
}

// loginLimiter 是简单的内存级失败计数，防止暴力破解。
type loginLimiter struct {
	mu       sync.Mutex
	attempts map[string][]time.Time
	max      int
	window   time.Duration
}

func newLoginLimiter(max int, window time.Duration) *loginLimiter {
	return &loginLimiter{attempts: make(map[string][]time.Time), max: max, window: window}
}

func (l *loginLimiter) blocked(key string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := time.Now()
	recent := l.prune(key, now)
	return len(recent) >= l.max
}

func (l *loginLimiter) fail(key string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := time.Now()
	l.attempts[key] = append(l.prune(key, now), now)
}

func (l *loginLimiter) reset(key string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	delete(l.attempts, key)
}

func (l *loginLimiter) prune(key string, now time.Time) []time.Time {
	list := l.attempts[key]
	kept := list[:0]
	for _, t := range list {
		if now.Sub(t) < l.window {
			kept = append(kept, t)
		}
	}
	if len(kept) == 0 {
		delete(l.attempts, key)
		return nil
	}
	l.attempts[key] = kept
	return kept
}

// loginAccountLimiter 是账号维度的失败计数：同一用户名 15 分钟内失败 10 次即锁定。
// IP 维度（App.limiter，6 次/15 分钟）可以靠换代理绕过，账号维度防的是
// 分布式撞库；两者都通过才算允许登录。进程内共享即可，无需落库。
var loginAccountLimiter = newLoginLimiter(10, 15*time.Minute)

// accountLimitKey 归一化账号限流键：用户名不区分大小写与首尾空白。
func accountLimitKey(username string) string {
	return "account:" + strings.ToLower(strings.TrimSpace(username))
}

// remoteHost 返回直连对端地址的主机部分（剥掉端口）。
// 登录限流改用 c.ClientIP()（可信代理已在 buildRouter 收紧），这里保留
// 直接的 RemoteAddr 解析用于审计/测试等不采信代理头的场景。
func remoteHost(c *gin.Context) string {
	addr := strings.TrimSpace(c.Request.RemoteAddr)
	if host, _, err := net.SplitHostPort(addr); err == nil {
		return strings.Trim(host, "[]")
	}
	return strings.Trim(addr, "[]")
}

// isStaticAssetPath 判断是否为无需登录态的静态资源地址。
func isStaticAssetPath(p string) bool {
	return strings.HasPrefix(p, "/static/") ||
		strings.HasPrefix(p, "/uploads/") ||
		p == "/theme.css"
}

// defaultTrustedProxies 只信任本机反向代理（同机 Nginx / Caddy）。
// gin 默认信任 0.0.0.0/0 与 ::/0，等于任何客户端都能用代理头伪造 ClientIP；
// 没有显式配置时必须收紧到回环地址。
const defaultTrustedProxies = "127.0.0.1,::1"

// configureTrustedProxies 按 settings key `trusted_proxies`（逗号分隔）配置
// gin 的可信代理，未配置时只用回环地址。由 buildRouter（router.go）调用一次，
// 必须在任何依赖 ClientIP 的中间件之前生效。
func (a *App) configureTrustedProxies(r *gin.Engine) {
	raw := defaultTrustedProxies
	// 安装向导阶段数据库还没打开，读不到 settings，直接用默认值。
	if a.db != nil {
		if v := strings.TrimSpace(a.setting("trusted_proxies", "")); v != "" {
			raw = v
		}
	}
	proxies := splitTrustedProxies(raw)
	if len(proxies) == 0 {
		proxies = splitTrustedProxies(defaultTrustedProxies)
	}
	if err := r.SetTrustedProxies(proxies); err != nil {
		log.Printf("可信代理配置 %q 无效，回退为 %s: %v", raw, defaultTrustedProxies, err)
		_ = r.SetTrustedProxies(splitTrustedProxies(defaultTrustedProxies))
	}
}

// validateTrustedProxies 校验逗号分隔的代理列表，每项必须是 IP 或 CIDR。
// 空串合法（回退为默认回环）。后台设置页保存前调用，避免把拼写错误
// 静默写进设置、直到重启才在日志里看到回退。
func validateTrustedProxies(raw string) error {
	for _, p := range splitTrustedProxies(raw) {
		if net.ParseIP(p) != nil {
			continue
		}
		if _, _, err := net.ParseCIDR(p); err == nil {
			continue
		}
		return fmt.Errorf("可信代理 %q 不是合法 IP 或 CIDR", p)
	}
	return nil
}

// splitTrustedProxies 解析逗号分隔的代理列表，去掉空白项。
func splitTrustedProxies(raw string) []string {
	parts := strings.Split(raw, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

func (a *App) loginPage(c *gin.Context) {
	if a.CurrentUser(c) != nil {
		c.Redirect(http.StatusFound, "/admin")
		return
	}
	next := c.Query("next")
	if !strings.HasPrefix(next, "/admin") {
		next = "/admin"
	}
	a.adminRender(c, http.StatusOK, "admin/login", gin.H{
		"title": "登录",
		"next":  next,
		"error": "",
	})
}

func (a *App) loginPost(c *gin.Context) {
	// 第二步：密码已通过，正在校验两步验证码。
	if pending := strings.TrimSpace(c.PostForm("pending")); pending != "" {
		a.adminTwoFactor(c, pending)
		return
	}

	username := strings.TrimSpace(c.PostForm("username"))
	password := c.PostForm("password")
	remember := c.PostForm("remember") == "1"
	next := c.PostForm("next")
	if !strings.HasPrefix(next, "/admin") {
		next = "/admin"
	}

	// 可信代理在 buildRouter 里已收紧到回环地址，ClientIP() 只在代理链内采信
	// X-Forwarded-For，直连客户端伪造不了；若改用直连 IP，反代后面的所有用户
	// 会共用一个限流桶，6 次失败就锁死全站后台登录。
	key := c.ClientIP()
	accountKey := accountLimitKey(username)
	if a.limiter.blocked(key) || (username != "" && loginAccountLimiter.blocked(accountKey)) {
		a.adminRender(c, http.StatusTooManyRequests, "admin/login", gin.H{
			"title": "登录",
			"next":  next,
			"error": "尝试次数过多，请 15 分钟后再试。",
		})
		return
	}

	var user User
	err := a.db.Where("username = ? OR email = ?", username, username).First(&user).Error
	// 用户不存在（或哈希为空）时也跑一次同成本的 bcrypt 比较：否则「查不到
	// 用户」会立即返回，攻击者能按响应时间枚举出哪些账号存在。
	hash := user.PasswordHash
	if err != nil || hash == "" {
		hash = dummyPasswordHash
	}
	valid := checkPassword(hash, password)
	if err != nil || !valid {
		uid := uint(0)
		if err == nil {
			uid = user.ID
		}
		a.recordLogin(c, uid, username, "password", false, "password")
		a.limiter.fail(key)
		if username != "" {
			loginAccountLimiter.fail(accountKey)
		}
		a.adminRender(c, http.StatusUnauthorized, "admin/login", gin.H{
			"title": "登录",
			"next":  next,
			"error": "用户名或密码不正确。",
		})
		return
	}

	a.limiter.reset(key)
	loginAccountLimiter.reset(accountKey)
	if user.TwoFactorEnabled {
		a.adminRender(c, http.StatusOK, "admin/login", gin.H{
			"title":    "两步验证",
			"next":     next,
			"error":    "",
			"twofa":    true,
			"pending":  a.signPendingLogin(user.ID, remember, next),
			"username": user.Username,
		})
		return
	}
	a.finishAdminLogin(c, &user, remember, next, "password")
}

// finishAdminLogin 创建会话、写审计日志并跳转，密码与验证码两个阶段共用。
func (a *App) finishAdminLogin(c *gin.Context, user *User, remember bool, next, method string) {
	a.db.Where("expires_at < ?", time.Now()).Delete(&Session{})
	if err := a.startSession(c, user.ID, remember); err != nil {
		a.recordLogin(c, user.ID, user.Username, method, false, "session")
		a.adminRender(c, http.StatusInternalServerError, "admin/login", gin.H{
			"title": "登录",
			"next":  next,
			"error": "创建会话失败，请稍后重试。",
		})
		return
	}
	a.maybeAlertNewLogin(c, user)
	a.recordLogin(c, user.ID, user.Username, method, true, "ok")
	c.Redirect(http.StatusFound, next)
}

// adminTwoFactor 校验两步验证码并完成登录。
func (a *App) adminTwoFactor(c *gin.Context, token string) {
	uid, remember, next, _, err := a.parsePendingLogin(token)
	if !strings.HasPrefix(next, "/admin") {
		next = "/admin"
	}
	fail := func(status int, msg string) {
		a.adminRender(c, status, "admin/login", gin.H{
			"title":   "两步验证",
			"next":    next,
			"error":   msg,
			"twofa":   true,
			"pending": token,
		})
	}
	if err != nil {
		fail(http.StatusBadRequest, err.Error())
		return
	}
	key := c.ClientIP()
	if a.limiter.blocked(key) {
		fail(http.StatusTooManyRequests, "尝试次数过多，请 15 分钟后再试。")
		return
	}
	var user User
	if err := a.db.First(&user, uid).Error; err != nil {
		fail(http.StatusBadRequest, "账号不存在，请重新登录。")
		return
	}
	if !user.TwoFactorEnabled {
		// 等待验证期间被关闭两步验证：按密码登录处理。
		a.limiter.reset(key)
		a.finishAdminLogin(c, &user, remember, next, "password")
		return
	}
	// 用户信息已加载，从这里开始的失败页面带上备用邮箱入口。
	failUser := func(status int, msg string) {
		data := gin.H{
			"title":   "两步验证",
			"next":    next,
			"error":   msg,
			"twofa":   true,
			"pending": token,
		}
		if user.RecoveryEmailVerified && strings.TrimSpace(user.RecoveryEmail) != "" {
			data["recoveryEmail"] = maskEmail(user.RecoveryEmail)
		}
		a.adminRender(c, status, "admin/login", data)
	}
	code := strings.TrimSpace(c.PostForm("code"))
	if !verifyTOTP(user.TwoFactorSecret, code, time.Now()) {
		// 动态码不匹配时再按一次性恢复码校验；恢复码消费成功即登录成功。
		if used, _ := a.consumeRecoveryCode(user.ID, code); used {
			a.limiter.reset(key)
			a.finishAdminLogin(c, &user, remember, next, "recovery")
			return
		}
		// 最后尝试备用邮箱登录验证码（两步验证页点「发送验证码」后收到的 6 位码）。
		if used := a.consumeLoginEmailCode(&user, code); used {
			a.limiter.reset(key)
			a.finishAdminLogin(c, &user, remember, next, "email-recovery")
			return
		}
		reason := "totp"
		if len(normalizeRecoveryCode(code)) == 8 {
			reason = "recovery"
		} else if user.LoginCodeHash != "" && len(code) == 6 {
			reason = "email-code"
		}
		a.limiter.fail(key)
		a.recordLogin(c, user.ID, user.Username, "2fa", false, reason)
		failUser(http.StatusUnauthorized, "验证码或恢复码不正确，请重试。")
		return
	}
	a.limiter.reset(key)
	a.finishAdminLogin(c, &user, remember, next, "2fa")
}

// appSecret 返回用于签名短期令牌的服务端密钥，首次使用时生成并落库。
func (a *App) appSecret() string {
	if v := a.setting("app_secret", ""); v != "" {
		return v
	}
	s := randomHex(32)
	if err := a.saveSettings(map[string]string{"app_secret": s}); err != nil {
		return s
	}
	return s
}

// signPendingLogin 生成「密码已通过、等待验证码」的短期签名令牌。
func (a *App) signPendingLogin(userID uint, remember bool, next string) string {
	flag := "0"
	if remember {
		flag = "1"
	}
	raw := fmt.Sprintf("%d|%s|%d|%s", userID, flag, time.Now().Add(pendingLoginTTL).Unix(), next)
	mac := hmac.New(sha256.New, []byte(a.appSecret()))
	mac.Write([]byte(raw))
	return base64.RawURLEncoding.EncodeToString([]byte(raw)) + "." + hex.EncodeToString(mac.Sum(nil))
}

// parsePendingLogin 校验短期令牌，返回用户、记住我、跳转地址与过期时间。
func (a *App) parsePendingLogin(token string) (uint, bool, string, time.Time, error) {
	parts := strings.SplitN(strings.TrimSpace(token), ".", 2)
	if len(parts) != 2 {
		return 0, false, "", time.Time{}, fmt.Errorf("登录验证已失效，请重新登录。")
	}
	raw, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		return 0, false, "", time.Time{}, fmt.Errorf("登录验证已失效，请重新登录。")
	}
	want, err := hex.DecodeString(parts[1])
	if err != nil {
		return 0, false, "", time.Time{}, fmt.Errorf("登录验证已失效，请重新登录。")
	}
	mac := hmac.New(sha256.New, []byte(a.appSecret()))
	mac.Write(raw)
	if subtle.ConstantTimeCompare(mac.Sum(nil), want) != 1 {
		return 0, false, "", time.Time{}, fmt.Errorf("登录验证已失效，请重新登录。")
	}
	fields := strings.Split(string(raw), "|")
	if len(fields) != 4 {
		return 0, false, "", time.Time{}, fmt.Errorf("登录验证已失效，请重新登录。")
	}
	uid, err := strconv.Atoi(fields[0])
	if err != nil || uid <= 0 {
		return 0, false, "", time.Time{}, fmt.Errorf("登录验证已失效，请重新登录。")
	}
	exp, err := strconv.ParseInt(fields[2], 10, 64)
	if err != nil {
		return 0, false, "", time.Time{}, fmt.Errorf("登录验证已失效，请重新登录。")
	}
	deadline := time.Unix(exp, 0)
	if time.Now().After(deadline) {
		return 0, false, "", deadline, fmt.Errorf("登录验证已过期，请重新登录。")
	}
	return uint(uid), fields[1] == "1", fields[3], deadline, nil
}

// recordLogin 写一条登录审计日志，单条失败不影响登录流程。
func (a *App) recordLogin(c *gin.Context, userID uint, username, method string, success bool, reason string) {
	ua := c.Request.UserAgent()
	if len(ua) > 255 {
		ua = ua[:255]
	}
	_ = a.db.Create(&LoginLog{
		UserID:    userID,
		Username:  username,
		IP:        c.ClientIP(),
		UserAgent: ua,
		Method:    method,
		Success:   success,
		Reason:    reason,
	}).Error
}

func (a *App) logout(c *gin.Context) {
	if s := a.CurrentSession(c); s != nil {
		a.db.Delete(&Session{}, s.ID)
	}
	clearSessionCookie(c)
	c.Redirect(http.StatusFound, "/admin/login")
}
