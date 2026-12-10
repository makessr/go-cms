package cms

import (
	"fmt"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
)

// maybeAlertNewLogin 在登录成功后检查是否为陌生 IP：同账号近期成功登录过的 IP 不重复告警。
// 必须在 recordLogin 写本次成功记录之前调用，这样「同 IP」判断只覆盖历史登录。
func (a *App) maybeAlertNewLogin(c *gin.Context, user *User) {
	if a.db == nil || user == nil || c == nil {
		return
	}
	ip := c.ClientIP()
	var same int64
	a.db.Model(&LoginLog{}).Where("user_id = ? AND success = ? AND ip = ?", user.ID, true, ip).Count(&same)
	if same > 0 {
		return
	}
	var prior int64
	a.db.Model(&LoginLog{}).Where("user_id = ? AND success = ?", user.ID, true).Count(&prior)
	if prior == 0 {
		// 首次登录没有基线，不做告警。
		return
	}
	ua := truncateRunes(strings.TrimSpace(c.Request.UserAgent()), 60)
	body := fmt.Sprintf("账号 %s 于 %s 从 IP %s 登录（%s）。如非本人操作，请立刻修改密码并检查登录审计。",
		user.Username, time.Now().Format("2006-01-02 15:04"), ip, ua)
	_ = a.db.Create(&Notification{
		UserID:  user.ID,
		Kind:    "security",
		Subject: "新地址登录提醒",
		Body:    truncateRunes(body, 200),
		Link:    "/notifications",
	}).Error
	if user.Email != "" && a.SiteSettings().NotifyEmail {
		subject, text, htmlBody := a.applyMailTemplate("login", map[string]string{
			"name": user.Username,
			"ip":   ip,
			"ua":   ua,
		}, "新地址登录提醒", body)
		_ = a.deliverMailKind(user.Email, subject, text, htmlBody, "security")
	}
}
