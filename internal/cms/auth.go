package cms

import (
	"net/http"
	"net/url"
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
)

func hashPassword(pw string) (string, error) {
	b, err := bcrypt.GenerateFromPassword([]byte(pw), bcrypt.DefaultCost)
	return string(b), err
}

func checkPassword(hash, pw string) bool {
	return bcrypt.CompareHashAndPassword([]byte(hash), []byte(pw)) == nil
}

// sessionMiddleware 根据 Cookie 还原登录态，所有请求都会经过。
func (a *App) sessionMiddleware() gin.HandlerFunc {
	return func(c *gin.Context) {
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
	username := strings.TrimSpace(c.PostForm("username"))
	password := c.PostForm("password")
	remember := c.PostForm("remember") == "1"
	next := c.PostForm("next")
	if !strings.HasPrefix(next, "/admin") {
		next = "/admin"
	}

	key := c.ClientIP()
	if a.limiter.blocked(key) {
		a.adminRender(c, http.StatusTooManyRequests, "admin/login", gin.H{
			"title": "登录",
			"next":  next,
			"error": "尝试次数过多，请 15 分钟后再试。",
		})
		return
	}

	var user User
	err := a.db.Where("username = ? OR email = ?", username, username).First(&user).Error
	if err != nil || !checkPassword(user.PasswordHash, password) {
		a.limiter.fail(key)
		a.adminRender(c, http.StatusUnauthorized, "admin/login", gin.H{
			"title": "登录",
			"next":  next,
			"error": "用户名或密码不正确。",
		})
		return
	}

	a.limiter.reset(key)
	a.db.Where("expires_at < ?", time.Now()).Delete(&Session{})
	if err := a.startSession(c, user.ID, remember); err != nil {
		a.adminRender(c, http.StatusInternalServerError, "admin/login", gin.H{
			"title": "登录",
			"next":  next,
			"error": "创建会话失败，请稍后重试。",
		})
		return
	}
	c.Redirect(http.StatusFound, next)
}

func (a *App) logout(c *gin.Context) {
	if s := a.CurrentSession(c); s != nil {
		a.db.Delete(&Session{}, s.ID)
	}
	clearSessionCookie(c)
	c.Redirect(http.StatusFound, "/admin/login")
}
