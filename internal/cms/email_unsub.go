package cms

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"html"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm/clause"
)

// appSecretSetting 保存退订链接签名用的站点密钥。
const appSecretSetting = "app_secret"

// 退订原因代码。空字符串表示「不告知」，与版本 15 回填的历史退订记录保持一致。
const (
	unsubReasonNone        = ""
	unsubReasonTooFrequent = "too_frequent"
	unsubReasonIrrelevant  = "irrelevant"
	unsubReasonNotNeeded   = "not_needed"
	unsubReasonOther       = "other"
)

// unsubscribeReasonOption 是退订页展示的一个原因选项，Code 会写入数据库。
type unsubscribeReasonOption struct {
	Code  string
	Label string
}

// unsubscribeReasonOptions 是退订页的可选原因；第一项为默认的「不告知」。
var unsubscribeReasonOptions = []unsubscribeReasonOption{
	{Code: unsubReasonNone, Label: "不告知"},
	{Code: unsubReasonTooFrequent, Label: "太频繁"},
	{Code: unsubReasonIrrelevant, Label: "内容不相关"},
	{Code: unsubReasonNotNeeded, Label: "不再需要"},
	{Code: unsubReasonOther, Label: "其他"},
}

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

// normalizeUnsubscribeReason 归一化表单提交的原因：未知代码按「不告知」处理，
// 只有选择「其他」时才保存补充说明并截断到 100 个字符。
func normalizeUnsubscribeReason(reason, detail string) (string, string) {
	switch strings.TrimSpace(reason) {
	case unsubReasonTooFrequent:
		return unsubReasonTooFrequent, ""
	case unsubReasonIrrelevant:
		return unsubReasonIrrelevant, ""
	case unsubReasonNotNeeded:
		return unsubReasonNotNeeded, ""
	case unsubReasonOther:
		return unsubReasonOther, trimUnsubscribeDetail(detail)
	default:
		return unsubReasonNone, ""
	}
}

// trimUnsubscribeDetail 把「其他」补充说明限制在 100 个字符内，避免长文本撑破记录。
func trimUnsubscribeDetail(s string) string {
	r := []rune(strings.TrimSpace(s))
	if len(r) > 100 {
		r = r[:100]
	}
	return string(r)
}

// recordEmailUnsubscribe 记录/更新成员最近一次退订的原因。user_id 唯一，
// 重复退订会覆盖旧原因；记录失败不应影响退订本身。
func (a *App) recordEmailUnsubscribe(userID uint, reason, detail string) error {
	if userID == 0 {
		return fmt.Errorf("记录退订原因缺少用户")
	}
	return a.db.Clauses(clause.OnConflict{
		Columns:   []clause.Column{{Name: "user_id"}},
		DoUpdates: clause.AssignmentColumns([]string{"reason", "detail", "updated_at"}),
	}).Create(&EmailUnsubscribe{UserID: userID, Reason: reason, Detail: detail}).Error
}

// backfillEmailUnsubscribeReasons 是版本 15 的数据迁移：把旧库中「通知设置里已关闭
// 邮件」的成员补成一条无原因退订记录。幂等，已存在的原因不会被空值覆盖。
func (a *App) backfillEmailUnsubscribeReasons() error {
	var prefs []NotificationPreference
	if err := a.db.Where("email = ?", false).Find(&prefs).Error; err != nil {
		return fmt.Errorf("读取邮件通知偏好失败: %w", err)
	}
	rows := make([]EmailUnsubscribe, 0, len(prefs))
	for _, p := range prefs {
		if p.UserID != 0 {
			rows = append(rows, EmailUnsubscribe{UserID: p.UserID})
		}
	}
	if len(rows) == 0 {
		return nil
	}
	return a.db.Clauses(clause.OnConflict{DoNothing: true}).Create(&rows).Error
}

// unsubscribePage 展示退订确认页；令牌无效时给出明确提示而不是 500。
func (a *App) unsubscribePage(c *gin.Context) {
	token := c.Query("token")
	userID, ok := a.parseUnsubscribeToken(token)
	data := gin.H{
		"title":   "退订邮件通知",
		"active":  "",
		"valid":   ok,
		"reasons": unsubscribeReasonOptions,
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

// unsubscribeSubmit 处理退订确认，并尽量记录退订原因。
func (a *App) unsubscribeSubmit(c *gin.Context) {
	userID, ok := a.parseUnsubscribeToken(c.PostForm("token"))
	if !ok {
		a.SetFlash(c, "error", "退订链接无效或已过期，请从最新邮件里重新打开。")
		c.Redirect(http.StatusFound, "/")
		return
	}
	reason, detail := normalizeUnsubscribeReason(c.PostForm("reason"), c.PostForm("detail"))
	if err := a.applyEmailUnsubscribe(userID); err != nil {
		a.SetFlash(c, "error", "退订失败，请稍后再试。")
		c.Redirect(http.StatusFound, "/")
		return
	}
	if err := a.recordEmailUnsubscribe(userID, reason, detail); err != nil {
		// 原因只是运营数据，记录失败不能让成员误以为退订没成功。
		logErrorf("记录退订原因失败 user=%d: %v", userID, err)
	}
	a.SetFlash(c, "success", "已退订邮件提醒，站内通知仍会保留。可随时在「通知设置」里重新开启。")
	c.Redirect(http.StatusFound, "/")
}

// htmlEscape 用于拼装邮件 HTML，避免标题里的尖括号破坏结构。
func htmlEscape(s string) string {
	return html.EscapeString(s)
}
