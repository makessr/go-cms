package cms

import (
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
)

// 前台「安全设置」页与后台个人资料页共用同一套动作实现，避免两处逻辑漂移：
// 这里只做校验与落库，成功/失败文案原样返回，由调用方决定渲染方式与跳转地址。

// refreshUser 读取最新的用户行，避免拿会话里的旧数据做安全判断。
func (a *App) refreshUser(id uint) (*User, error) {
	var fresh User
	if err := a.db.First(&fresh, id).Error; err != nil {
		return nil, err
	}
	return &fresh, nil
}

// sendRecoveryEmailCode 校验密码后给备用邮箱发验证码，并把待验证状态落库。
func (a *App) sendRecoveryEmailCode(u *User, password, email string) (bool, string) {
	fresh, err := a.refreshUser(u.ID)
	if err != nil {
		return false, "账号不存在。"
	}
	if !checkPassword(fresh.PasswordHash, password) {
		return false, "密码不正确。"
	}
	email = strings.TrimSpace(email)
	if !emailPattern.MatchString(email) {
		return false, "备用邮箱格式不正确。"
	}
	if strings.EqualFold(email, fresh.Email) {
		return false, "备用邮箱不能与登录邮箱相同。"
	}
	code, err := newEmailCode()
	if err != nil {
		return false, "生成验证码失败，请重试。"
	}
	if err := a.sendSecurityCode(email, "GoCMS 备用邮箱验证码", code); err != nil {
		return false, "验证码邮件发送失败，请确认站点已开启邮件通知并配置 SMTP。"
	}
	if err := a.db.Model(&User{}).Where("id = ?", fresh.ID).Updates(map[string]any{
		"recovery_email":          email,
		"recovery_email_verified": false,
		"verify_code_hash":        hashEmailCode(code),
		"verify_code_expires_at":  time.Now().Add(emailCodeTTL),
	}).Error; err != nil {
		return false, "保存备用邮箱失败：" + err.Error()
	}
	return true, "验证码已发送到 " + email + "，请查收后在「备用邮箱」里填写验证码。"
}

// verifyRecoveryEmailCode 校验备用邮箱验证码。
func (a *App) verifyRecoveryEmailCode(u *User, code string) (bool, string) {
	fresh, err := a.refreshUser(u.ID)
	if err != nil {
		return false, "账号不存在。"
	}
	if fresh.RecoveryEmail == "" {
		return false, "请先填写备用邮箱并发送验证码。"
	}
	if fresh.RecoveryEmailVerified {
		return true, "备用邮箱已验证。"
	}
	if fresh.VerifyCodeHash == "" || fresh.VerifyCodeExpiresAt == nil || time.Now().After(*fresh.VerifyCodeExpiresAt) {
		return false, "验证码已过期，请重新发送。"
	}
	if hashEmailCode(code) != fresh.VerifyCodeHash {
		return false, "验证码不正确，请重试。"
	}
	if err := a.db.Model(&User{}).Where("id = ?", fresh.ID).Updates(map[string]any{
		"recovery_email_verified": true,
		"verify_code_hash":        "",
		"verify_code_expires_at":  nil,
	}).Error; err != nil {
		return false, "保存验证状态失败：" + err.Error()
	}
	return true, "备用邮箱已验证，验证器丢失时可用来接收登录验证码。"
}

// clearRecoveryEmail 清空备用邮箱，需当前密码。
func (a *App) clearRecoveryEmail(u *User, password string) (bool, string) {
	fresh, err := a.refreshUser(u.ID)
	if err != nil {
		return false, "账号不存在。"
	}
	if !checkPassword(fresh.PasswordHash, password) {
		return false, "密码不正确。"
	}
	if err := a.db.Model(&User{}).Where("id = ?", fresh.ID).Updates(map[string]any{
		"recovery_email":          "",
		"recovery_email_verified": false,
		"verify_code_hash":        "",
		"verify_code_expires_at":  nil,
	}).Error; err != nil {
		return false, "清除备用邮箱失败：" + err.Error()
	}
	return true, "备用邮箱已清除。"
}

// start2FASetup 生成新的 TOTP 密钥并暂存，等待用户用验证器确认。
func (a *App) start2FASetup(u *User) (bool, string) {
	if u.TwoFactorEnabled {
		return false, "两步验证已开启，如需重新绑定请先关闭。"
	}
	secret, err := newTOTPSecret()
	if err != nil {
		return false, "生成密钥失败，请重试。"
	}
	if err := a.db.Model(&User{}).Where("id = ?", u.ID).Updates(map[string]any{
		"two_factor_secret":  secret,
		"two_factor_enabled": false,
	}).Error; err != nil {
		return false, "保存密钥失败：" + err.Error()
	}
	return true, "密钥已生成，请用验证器 App 添加后输入 6 位验证码完成开启。"
}

// enable2FAWithCode 校验验证码后正式开启两步验证。
func (a *App) enable2FAWithCode(u *User, code string) (bool, string) {
	fresh, err := a.refreshUser(u.ID)
	if err != nil {
		return false, "账号不存在。"
	}
	if fresh.TwoFactorEnabled {
		return true, "两步验证已开启。"
	}
	if fresh.TwoFactorSecret == "" {
		return false, "请先生成密钥。"
	}
	if !verifyTOTP(fresh.TwoFactorSecret, code, time.Now()) {
		return false, "验证码不正确，请确认验证器时间后重试。"
	}
	if err := a.db.Model(&User{}).Where("id = ?", fresh.ID).Update("two_factor_enabled", true).Error; err != nil {
		return false, "开启失败：" + err.Error()
	}
	return true, "两步验证已开启，下次登录需要输入验证码。"
}

// disable2FAWithPassword 校验当前密码与验证码后关闭两步验证并清除密钥。
func (a *App) disable2FAWithPassword(u *User, password, code string) (bool, string) {
	fresh, err := a.refreshUser(u.ID)
	if err != nil {
		return false, "账号不存在。"
	}
	if !fresh.TwoFactorEnabled {
		return true, "两步验证当前未开启。"
	}
	if !checkPassword(fresh.PasswordHash, password) {
		return false, "密码不正确。"
	}
	if !verifyTOTP(fresh.TwoFactorSecret, code, time.Now()) {
		return false, "验证码不正确。"
	}
	if err := a.db.Model(&User{}).Where("id = ?", fresh.ID).Updates(map[string]any{
		"two_factor_enabled": false,
		"two_factor_secret":  "",
	}).Error; err != nil {
		return false, "关闭失败：" + err.Error()
	}
	_ = a.clearRecoveryCodes(fresh.ID)
	return true, "两步验证已关闭。"
}

// generateRecoveryCodes 校验密码后重新生成一批一次性恢复码，返回展示用的明文。
func (a *App) generateRecoveryCodes(u *User, password string) ([]string, bool, string) {
	fresh, err := a.refreshUser(u.ID)
	if err != nil {
		return nil, false, "账号不存在。"
	}
	if !fresh.TwoFactorEnabled {
		return nil, false, "请先开启两步验证。"
	}
	if !checkPassword(fresh.PasswordHash, password) {
		return nil, false, "密码不正确。"
	}
	codes, err := a.replaceRecoveryCodes(fresh.ID)
	if err != nil {
		return nil, false, "生成恢复码失败：" + err.Error()
	}
	display := make([]string, 0, len(codes))
	for _, code := range codes {
		display = append(display, formatRecoveryCode(code))
	}
	return display, true, "已生成新的恢复码，旧恢复码立即失效。"
}

// securityLoginView 是前台登录记录表格的一行，Method/Reason 已转成可读中文。
type securityLoginView struct {
	At     string
	Method string
	IP     string
	OK     bool
	Reason string
}

func loginMethodLabel(method string) string {
	switch method {
	case "password":
		return "密码登录"
	case "2fa":
		return "两步验证"
	case "recovery_code":
		return "恢复码"
	default:
		return method
	}
}

func (a *App) recentLoginViews(userID uint, limit int) []securityLoginView {
	var logs []LoginLog
	a.db.Where("user_id = ?", userID).Order("id desc").Limit(limit).Find(&logs)
	views := make([]securityLoginView, 0, len(logs))
	for _, l := range logs {
		reason := ""
		if !l.Success {
			reason = loginReasonLabel(l.Reason)
		}
		views = append(views, securityLoginView{
			At:     l.CreatedAt.Format("2006-01-02 15:04"),
			Method: loginMethodLabel(l.Method),
			IP:     l.IP,
			OK:     l.Success,
			Reason: reason,
		})
	}
	return views
}

func loginReasonLabel(reason string) string {
	switch reason {
	case "ok":
		return ""
	case "password":
		return "密码错误"
	case "session":
		return "会话已失效"
	case "email-code-sent":
		return "已发送邮箱验证码"
	case "code":
		return "验证码错误"
	case "recovery":
		return "恢复码错误"
	case "expired":
		return "验证码已过期"
	default:
		return reason
	}
}

// securityData 组装前台安全设置页的数据。
func (a *App) securityData(u *User) gin.H {
	data := gin.H{"title": "安全设置", "active": ""}
	if u == nil {
		return data
	}
	fresh, err := a.refreshUser(u.ID)
	if err != nil {
		fresh = u
	}
	if fresh.RecoveryEmail != "" {
		data["recoveryEmail"] = fresh.RecoveryEmail
		data["recoveryVerified"] = fresh.RecoveryEmailVerified
	}
	if fresh.TwoFactorEnabled {
		data["twofaEnabled"] = true
		data["recoveryRemaining"] = a.recoveryCodesRemaining(fresh.ID)
	} else if fresh.TwoFactorSecret != "" {
		data["twofaPending"] = true
		data["twofaSecret"] = fresh.TwoFactorSecret
		uri := totpProvisioningURI(fresh.TwoFactorSecret, fresh.Username)
		data["twofaURI"] = uri
		if svg, err := qrCodeSVG(uri); err == nil {
			data["twofaQR"] = svg
		}
	}
	data["recentLogins"] = a.recentLoginViews(fresh.ID, 10)
	return data
}

// frontSecurityPage 展示前台安全设置：备用邮箱、两步验证与最近登录记录。
func (a *App) frontSecurityPage(c *gin.Context) {
	u := a.CurrentUser(c)
	if u == nil {
		c.Redirect(http.StatusFound, "/login?next=/settings/security")
		return
	}
	a.publicRender(c, http.StatusOK, "front/security", a.securityData(u))
}

// frontRecoveryEmailSend 给备用邮箱发送验证码。
func (a *App) frontRecoveryEmailSend(c *gin.Context) {
	u := a.CurrentUser(c)
	if u == nil {
		c.Redirect(http.StatusFound, "/login?next=/settings/security")
		return
	}
	ok, msg := a.sendRecoveryEmailCode(u, c.PostForm("password"), c.PostForm("recovery_email"))
	a.flashResult(c, ok, msg)
	c.Redirect(http.StatusFound, "/settings/security")
}

// frontRecoveryEmailVerify 确认备用邮箱验证码。
func (a *App) frontRecoveryEmailVerify(c *gin.Context) {
	u := a.CurrentUser(c)
	if u == nil {
		c.Redirect(http.StatusFound, "/login?next=/settings/security")
		return
	}
	ok, msg := a.verifyRecoveryEmailCode(u, c.PostForm("code"))
	a.flashResult(c, ok, msg)
	c.Redirect(http.StatusFound, "/settings/security")
}

// frontRecoveryEmailRemove 清除备用邮箱。
func (a *App) frontRecoveryEmailRemove(c *gin.Context) {
	u := a.CurrentUser(c)
	if u == nil {
		c.Redirect(http.StatusFound, "/login?next=/settings/security")
		return
	}
	ok, msg := a.clearRecoveryEmail(u, c.PostForm("password"))
	a.flashResult(c, ok, msg)
	c.Redirect(http.StatusFound, "/settings/security")
}

// front2FASetup 生成 TOTP 密钥并暂存。
func (a *App) front2FASetup(c *gin.Context) {
	u := a.CurrentUser(c)
	if u == nil {
		c.Redirect(http.StatusFound, "/login?next=/settings/security")
		return
	}
	ok, msg := a.start2FASetup(u)
	a.flashResult(c, ok, msg)
	c.Redirect(http.StatusFound, "/settings/security")
}

// front2FAEnable 校验验证码后开启两步验证。
func (a *App) front2FAEnable(c *gin.Context) {
	u := a.CurrentUser(c)
	if u == nil {
		c.Redirect(http.StatusFound, "/login?next=/settings/security")
		return
	}
	ok, msg := a.enable2FAWithCode(u, c.PostForm("code"))
	a.flashResult(c, ok, msg)
	c.Redirect(http.StatusFound, "/settings/security")
}

// front2FADisable 校验密码与验证码后关闭两步验证。
func (a *App) front2FADisable(c *gin.Context) {
	u := a.CurrentUser(c)
	if u == nil {
		c.Redirect(http.StatusFound, "/login?next=/settings/security")
		return
	}
	ok, msg := a.disable2FAWithPassword(u, c.PostForm("password"), c.PostForm("code"))
	a.flashResult(c, ok, msg)
	c.Redirect(http.StatusFound, "/settings/security")
}

// front2FARecoveryGenerate 重新生成恢复码，明文只在本次响应里展示一次。
func (a *App) front2FARecoveryGenerate(c *gin.Context) {
	u := a.CurrentUser(c)
	if u == nil {
		c.Redirect(http.StatusFound, "/login?next=/settings/security")
		return
	}
	codes, ok, msg := a.generateRecoveryCodes(u, c.PostForm("password"))
	if !ok {
		a.SetFlash(c, "error", msg)
		c.Redirect(http.StatusFound, "/settings/security")
		return
	}
	a.SetFlash(c, "success", msg)
	data := a.securityData(u)
	data["recoveryCodes"] = codes
	data["recoveryRemaining"] = int64(len(codes))
	a.publicRender(c, http.StatusOK, "front/security", data)
}

// flashResult 依据成功与否写 flash。
func (a *App) flashResult(c *gin.Context, ok bool, msg string) {
	if ok {
		a.SetFlash(c, "success", msg)
		return
	}
	a.SetFlash(c, "error", msg)
}
