package cms

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"math/big"
	"net/http"
	"regexp"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
)

// emailCodeTTL 邮件验证码有效期；备用邮箱验证与登录找回共用这个粒度。
const emailCodeTTL = 10 * time.Minute

var emailPattern = regexp.MustCompile(`^[^\s@]+@[^\s@]+\.[^\s@]+$`)

// newEmailCode 生成 6 位数字验证码。
func newEmailCode() (string, error) {
	n, err := rand.Int(rand.Reader, big.NewInt(1000000))
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("%06d", n.Int64()), nil
}

// hashEmailCode 邮件验证码同样不落明文。
func hashEmailCode(code string) string {
	sum := sha256.Sum256([]byte(strings.TrimSpace(code)))
	return hex.EncodeToString(sum[:])
}

// maskEmail 只露首字符与域名，避免验证码页面泄露完整地址。
func maskEmail(addr string) string {
	addr = strings.TrimSpace(addr)
	at := strings.LastIndex(addr, "@")
	if at <= 0 {
		return addr
	}
	local := addr[:at]
	if len(local) <= 1 {
		return "*" + addr[at:]
	}
	return local[:1] + "***" + addr[at:]
}

// sendSecurityCode 发送验证码邮件；测试里通过 mailSender 拦截。
func (a *App) sendSecurityCode(to, subject, code string) error {
	text := fmt.Sprintf("你的验证码是 %s，%d 分钟内有效。如非本人操作，请忽略本邮件。", code, int(emailCodeTTL/time.Minute))
	return a.deliverMailKind(to, subject, text, "", "security")
}

// consumeLoginEmailCode 校验并消费邮箱登录验证码。
func (a *App) consumeLoginEmailCode(user *User, code string) bool {
	if user == nil || user.LoginCodeHash == "" || time.Now().After(user.LoginCodeExpiresAt) {
		return false
	}
	if hashEmailCode(code) != user.LoginCodeHash {
		return false
	}
	a.db.Model(&User{}).Where("id = ?", user.ID).Updates(map[string]any{
		"login_code_hash":       "",
		"login_code_expires_at": time.Time{},
	})
	return true
}

// adminProfileRecoveryEmailSend 给备用邮箱发送验证码。
func (a *App) adminProfileRecoveryEmailSend(c *gin.Context) {
	user := a.CurrentUser(c)
	if user == nil {
		c.AbortWithStatus(http.StatusUnauthorized)
		return
	}
	var fresh User
	if err := a.db.First(&fresh, user.ID).Error; err != nil {
		a.SetFlash(c, "error", "账号不存在。")
		c.Redirect(http.StatusFound, "/admin/profile")
		return
	}
	if !checkPassword(fresh.PasswordHash, c.PostForm("password")) {
		a.SetFlash(c, "error", "密码不正确。")
		c.Redirect(http.StatusFound, "/admin/profile")
		return
	}
	email := strings.TrimSpace(c.PostForm("recovery_email"))
	if !emailPattern.MatchString(email) {
		a.SetFlash(c, "error", "备用邮箱格式不正确。")
		c.Redirect(http.StatusFound, "/admin/profile")
		return
	}
	if strings.EqualFold(email, fresh.Email) {
		a.SetFlash(c, "error", "备用邮箱不能与登录邮箱相同。")
		c.Redirect(http.StatusFound, "/admin/profile")
		return
	}
	code, err := newEmailCode()
	if err != nil {
		a.SetFlash(c, "error", "生成验证码失败，请重试。")
		c.Redirect(http.StatusFound, "/admin/profile")
		return
	}
	if err := a.sendSecurityCode(email, "GoCMS 备用邮箱验证码", code); err != nil {
		a.SetFlash(c, "error", "验证码邮件发送失败，请确认站点已开启邮件通知并配置 SMTP。")
		c.Redirect(http.StatusFound, "/admin/profile")
		return
	}
	if err := a.db.Model(&User{}).Where("id = ?", fresh.ID).Updates(map[string]any{
		"recovery_email":          email,
		"recovery_email_verified": false,
		"verify_code_hash":        hashEmailCode(code),
		"verify_code_expires_at":  time.Now().Add(emailCodeTTL),
	}).Error; err != nil {
		a.SetFlash(c, "error", "保存备用邮箱失败："+err.Error())
		c.Redirect(http.StatusFound, "/admin/profile")
		return
	}
	a.SetFlash(c, "success", "验证码已发送到 "+email+"，请查收后在「备用邮箱」里填写验证码。")
	c.Redirect(http.StatusFound, "/admin/profile")
}

// adminProfileRecoveryEmailVerify 确认备用邮箱验证码。
func (a *App) adminProfileRecoveryEmailVerify(c *gin.Context) {
	user := a.CurrentUser(c)
	if user == nil {
		c.AbortWithStatus(http.StatusUnauthorized)
		return
	}
	var fresh User
	if err := a.db.First(&fresh, user.ID).Error; err != nil {
		a.SetFlash(c, "error", "账号不存在。")
		c.Redirect(http.StatusFound, "/admin/profile")
		return
	}
	if fresh.RecoveryEmail == "" {
		a.SetFlash(c, "error", "请先填写备用邮箱并发送验证码。")
		c.Redirect(http.StatusFound, "/admin/profile")
		return
	}
	if fresh.RecoveryEmailVerified {
		a.SetFlash(c, "success", "备用邮箱已验证。")
		c.Redirect(http.StatusFound, "/admin/profile")
		return
	}
	if fresh.VerifyCodeHash == "" || time.Now().After(fresh.VerifyCodeExpiresAt) {
		a.SetFlash(c, "error", "验证码已过期，请重新发送。")
		c.Redirect(http.StatusFound, "/admin/profile")
		return
	}
	if hashEmailCode(c.PostForm("code")) != fresh.VerifyCodeHash {
		a.SetFlash(c, "error", "验证码不正确，请重试。")
		c.Redirect(http.StatusFound, "/admin/profile")
		return
	}
	if err := a.db.Model(&User{}).Where("id = ?", fresh.ID).Updates(map[string]any{
		"recovery_email_verified": true,
		"verify_code_hash":        "",
		"verify_code_expires_at":  time.Time{},
	}).Error; err != nil {
		a.SetFlash(c, "error", "保存验证状态失败："+err.Error())
		c.Redirect(http.StatusFound, "/admin/profile")
		return
	}
	a.SetFlash(c, "success", "备用邮箱已验证，验证器丢失时可用来接收登录验证码。")
	c.Redirect(http.StatusFound, "/admin/profile")
}

// adminProfileRecoveryEmailRemove 清空备用邮箱，需当前密码。
func (a *App) adminProfileRecoveryEmailRemove(c *gin.Context) {
	user := a.CurrentUser(c)
	if user == nil {
		c.AbortWithStatus(http.StatusUnauthorized)
		return
	}
	var fresh User
	if err := a.db.First(&fresh, user.ID).Error; err != nil {
		a.SetFlash(c, "error", "账号不存在。")
		c.Redirect(http.StatusFound, "/admin/profile")
		return
	}
	if !checkPassword(fresh.PasswordHash, c.PostForm("password")) {
		a.SetFlash(c, "error", "密码不正确。")
		c.Redirect(http.StatusFound, "/admin/profile")
		return
	}
	if err := a.db.Model(&User{}).Where("id = ?", fresh.ID).Updates(map[string]any{
		"recovery_email":          "",
		"recovery_email_verified": false,
		"verify_code_hash":        "",
		"verify_code_expires_at":  time.Time{},
	}).Error; err != nil {
		a.SetFlash(c, "error", "清除备用邮箱失败："+err.Error())
		c.Redirect(http.StatusFound, "/admin/profile")
		return
	}
	a.SetFlash(c, "success", "备用邮箱已清除。")
	c.Redirect(http.StatusFound, "/admin/profile")
}

// adminLoginEmailCode 在两步验证页给已验证的备用邮箱发送登录验证码。
func (a *App) adminLoginEmailCode(c *gin.Context) {
	uid, remember, next, _, err := a.parsePendingLogin(c.PostForm("pending"))
	if !strings.HasPrefix(next, "/admin") {
		next = "/admin"
	}
	if err != nil {
		a.adminRender(c, http.StatusBadRequest, "admin/login", gin.H{
			"title": "两步验证", "next": next, "error": err.Error(), "twofa": true,
			"pending": c.PostForm("pending"), "remember": remember,
		})
		return
	}
	var user User
	if err := a.db.First(&user, uid).Error; err != nil || !user.TwoFactorEnabled {
		a.adminRender(c, http.StatusBadRequest, "admin/login", gin.H{
			"title": "两步验证", "next": next, "error": "账号不存在或未开启两步验证，请重新登录。",
			"twofa": true, "pending": c.PostForm("pending"), "remember": remember,
		})
		return
	}
	if !user.RecoveryEmailVerified || strings.TrimSpace(user.RecoveryEmail) == "" {
		a.adminRender(c, http.StatusBadRequest, "admin/login", gin.H{
			"title": "两步验证", "next": next, "error": "该账号没有已验证的备用邮箱。",
			"twofa": true, "pending": c.PostForm("pending"), "remember": remember,
		})
		return
	}
	code, err := newEmailCode()
	if err != nil {
		a.adminRender(c, http.StatusInternalServerError, "admin/login", gin.H{
			"title": "两步验证", "next": next, "error": "生成验证码失败，请重试。",
			"twofa": true, "pending": c.PostForm("pending"), "remember": remember,
		})
		return
	}
	if err := a.sendSecurityCode(user.RecoveryEmail, "GoCMS 登录验证码", code); err != nil {
		a.adminRender(c, http.StatusServiceUnavailable, "admin/login", gin.H{
			"title": "两步验证", "next": next, "error": "验证码邮件发送失败，请确认站点已配置 SMTP。",
			"twofa": true, "pending": c.PostForm("pending"), "remember": remember,
		})
		return
	}
	if err := a.db.Model(&User{}).Where("id = ?", user.ID).Updates(map[string]any{
		"login_code_hash":       hashEmailCode(code),
		"login_code_expires_at": time.Now().Add(emailCodeTTL),
	}).Error; err != nil {
		a.adminRender(c, http.StatusInternalServerError, "admin/login", gin.H{
			"title": "两步验证", "next": next, "error": "保存验证码失败，请重试。",
			"twofa": true, "pending": c.PostForm("pending"), "remember": remember,
		})
		return
	}
	a.recordLogin(c, user.ID, user.Username, "2fa", false, "email-code-sent")
	a.adminRender(c, http.StatusOK, "admin/login", gin.H{
		"title": "两步验证", "next": next, "error": "", "twofa": true,
		"pending": c.PostForm("pending"), "recoveryEmail": maskEmail(user.RecoveryEmail), "emailSent": true,
	})
}

// frontLoginEmailCode 前台两步验证页的备用邮箱登录验证码。
func (a *App) frontLoginEmailCode(c *gin.Context) {
	uid, _, next, _, err := a.parsePendingLogin(c.PostForm("pending"))
	if !isLocalPath(next) || strings.HasPrefix(next, "/admin") {
		next = "/community"
	}
	fail := func(status int, msg string) {
		a.publicRender(c, status, "front/auth_login", gin.H{
			"title": "两步验证", "active": "community", "next": next, "error": msg,
			"twofa": true, "pending": c.PostForm("pending"),
		})
	}
	if err != nil {
		fail(http.StatusBadRequest, err.Error())
		return
	}
	var u User
	if err := a.db.First(&u, uid).Error; err != nil || !u.TwoFactorEnabled {
		fail(http.StatusBadRequest, "账号不存在或未开启两步验证，请重新登录")
		return
	}
	if !u.RecoveryEmailVerified || strings.TrimSpace(u.RecoveryEmail) == "" {
		fail(http.StatusBadRequest, "该账号没有已验证的备用邮箱")
		return
	}
	code, err := newEmailCode()
	if err != nil {
		fail(http.StatusInternalServerError, "生成验证码失败，请重试")
		return
	}
	if err := a.sendSecurityCode(u.RecoveryEmail, "GoCMS 登录验证码", code); err != nil {
		fail(http.StatusServiceUnavailable, "验证码邮件发送失败，请确认站点已配置 SMTP")
		return
	}
	if err := a.db.Model(&User{}).Where("id = ?", u.ID).Updates(map[string]any{
		"login_code_hash":       hashEmailCode(code),
		"login_code_expires_at": time.Now().Add(emailCodeTTL),
	}).Error; err != nil {
		fail(http.StatusInternalServerError, "保存验证码失败，请重试")
		return
	}
	a.recordLogin(c, u.ID, u.Username, "2fa", false, "email-code-sent")
	a.publicRender(c, http.StatusOK, "front/auth_login", gin.H{
		"title": "两步验证", "active": "community", "next": next, "error": "",
		"twofa": true, "pending": c.PostForm("pending"), "recoveryEmail": maskEmail(u.RecoveryEmail), "emailSent": true,
	})
}
