package cms

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"html"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"
)

// appSecretSetting 保存退订链接签名用的站点密钥。
const appSecretSetting = "app_secret"

// ensureAppSecret 返回站点密钥，缺失时生成并落库。签名密钥泄露就等于任何人都能退订别人。
func (a *App) ensureAppSecret() string {
	if secret := a.setting(appSecretSetting, ""); secret != "" {
		return secret
	}
	secret := randomHex(32)
	_ = a.saveSettings(map[string]string{appSecretSetting: secret})
	return secret
}

// unsubscribeToken 生成「用户 ID + HMAC」形式的退订令牌，不需要登录即可验证。
func (a *App) unsubscribeToken(userID uint) string {
	payload := strconv.FormatUint(uint64(userID), 10)
	mac := hmac.New(sha256.New, []byte(a.ensureAppSecret()))
	mac.Write([]byte("unsub:" + payload))
	sum := hex.EncodeToString(mac.Sum(nil))[:24]
	return base64.RawURLEncoding.EncodeToString([]byte(payload + "." + sum))
}

// parseUnsubscribeToken 校验退订令牌，返回用户 ID。
func (a *App) parseUnsubscribeToken(token string) (uint, bool) {
	raw, err := base64.RawURLEncoding.DecodeString(strings.TrimSpace(token))
	if err != nil {
		return 0, false
	}
	parts := strings.SplitN(string(raw), ".", 2)
	if len(parts) != 2 {
		return 0, false
	}
	id, err := strconv.ParseUint(parts[0], 10, 64)
	if err != nil || id == 0 {
		return 0, false
	}
	mac := hmac.New(sha256.New, []byte(a.ensureAppSecret()))
	mac.Write([]byte("unsub:" + parts[0]))
	want := hex.EncodeToString(mac.Sum(nil))[:24]
	if !hmac.Equal([]byte(want), []byte(parts[1])) {
		return 0, false
	}
	return uint(id), true
}

// unsubscribeURL 生成带站点域名的退订链接，邮件里点击即可。
func (a *App) unsubscribeURL(userID uint) string {
	path := "/unsubscribe?token=" + url.QueryEscape(a.unsubscribeToken(userID))
	if site := a.SiteSettings(); site.URL != "" {
		return strings.TrimRight(site.URL, "/") + path
	}
	return path
}

// applyEmailUnsubscribe 关闭该成员的邮件提醒，站内通知保持不变。
func (a *App) applyEmailUnsubscribe(userID uint) error {
	prefs := a.notificationPrefs(userID)
	prefs.Email = false
	return a.saveNotificationPrefs(userID, prefs)
}

// unsubscribePage 展示退订确认页；令牌无效时给出明确提示而不是 500。
func (a *App) unsubscribePage(c *gin.Context) {
	token := c.Query("token")
	userID, ok := a.parseUnsubscribeToken(token)
	data := gin.H{
		"title":  "退订邮件通知",
		"active": "",
		"valid":  ok,
	}
	if ok {
		var u User
		if err := a.db.Select("id", "username", "display_name").First(&u, userID).Error; err == nil {
			data["who"] = u.Name()
		}
		data["token"] = token
	}
	status := http.StatusOK
	if !ok {
		status = http.StatusBadRequest
	}
	a.publicRender(c, status, "front/unsubscribe", data)
}

// unsubscribeSubmit 处理退订确认。
func (a *App) unsubscribeSubmit(c *gin.Context) {
	userID, ok := a.parseUnsubscribeToken(c.PostForm("token"))
	if !ok {
		a.SetFlash(c, "error", "退订链接无效或已过期，请从最新邮件里重新打开。")
		c.Redirect(http.StatusFound, "/")
		return
	}
	if err := a.applyEmailUnsubscribe(userID); err != nil {
		a.SetFlash(c, "error", "退订失败，请稍后再试。")
		c.Redirect(http.StatusFound, "/")
		return
	}
	a.SetFlash(c, "success", "已退订邮件提醒，站内通知仍会保留。可随时在「通知设置」里重新开启。")
	c.Redirect(http.StatusFound, "/")
}

// htmlEscape 用于拼装邮件 HTML，避免标题里的尖括号破坏结构。
func htmlEscape(s string) string {
	return html.EscapeString(s)
}
