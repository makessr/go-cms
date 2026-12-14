package cms

import (
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
)

// notificationPrefs 是成员的通知开关快照。
type notificationPrefs struct {
	Answer  bool
	Comment bool
	Mention bool
	Accept  bool
	Message bool
	Email   bool
}

// defaultPrefs 在没有保存过偏好时使用：站内通知全开，邮件默认关闭。
func defaultPrefs() notificationPrefs {
	return notificationPrefs{Answer: true, Comment: true, Mention: true, Accept: true, Message: true}
}

// (p notificationPrefs) allows 判断某一类通知是否开启；未知类型按开启处理。
func (p notificationPrefs) allows(kind string) bool {
	switch kind {
	case "answer":
		return p.Answer
	case "comment":
		return p.Comment
	case "mention":
		return p.Mention
	case "accept":
		return p.Accept
	case "message":
		return p.Message
	case "review":
		// 评论审核结果跟随「评论」开关，不单独占用一个偏好项。
		return p.Comment
	}
	return true
}

// notificationPrefs 读取成员的通知偏好，缺失记录时返回默认值。
func (a *App) notificationPrefs(userID uint) notificationPrefs {
	var row NotificationPreference
	if err := a.db.First(&row, "user_id = ?", userID).Error; err != nil {
		return defaultPrefs()
	}
	return notificationPrefs{
		Answer:  row.Answer,
		Comment: row.Comment,
		Mention: row.Mention,
		Accept:  row.Accept,
		Message: row.Message,
		Email:   row.Email,
	}
}

// saveNotificationPrefs 覆盖保存成员的通知偏好。
func (a *App) saveNotificationPrefs(userID uint, p notificationPrefs) error {
	var row NotificationPreference
	err := a.db.First(&row, "user_id = ?", userID).Error
	if err != nil {
		row = NotificationPreference{UserID: userID}
	}
	row.Answer = p.Answer
	row.Comment = p.Comment
	row.Mention = p.Mention
	row.Accept = p.Accept
	row.Message = p.Message
	row.Email = p.Email
	return a.db.Save(&row).Error
}

// notificationSettings 展示当前用户的通知设置。
func (a *App) notificationSettings(c *gin.Context) {
	u := a.CurrentUser(c)
	if u == nil {
		c.Redirect(http.StatusFound, "/login?next=/settings/notifications")
		return
	}
	a.publicRender(c, http.StatusOK, "front/notification_settings", gin.H{
		"title":  "通知设置",
		"active": "",
		"prefs":  a.notificationPrefs(u.ID),
		"mailOn": a.SiteSettings().NotifyEmail,
	})
}

// notificationSettingsSave 保存通知设置。
func (a *App) notificationSettingsSave(c *gin.Context) {
	u := a.CurrentUser(c)
	if u == nil {
		c.Redirect(http.StatusFound, "/login?next=/settings/notifications")
		return
	}
	prefs := notificationPrefs{
		Answer:  c.PostForm("answer") == "1",
		Comment: c.PostForm("comment") == "1",
		Mention: c.PostForm("mention") == "1",
		Accept:  c.PostForm("accept") == "1",
		Message: c.PostForm("message") == "1",
		Email:   c.PostForm("email") == "1",
	}
	if err := a.saveNotificationPrefs(u.ID, prefs); err != nil {
		a.SetFlash(c, "error", "保存失败，请稍后再试。")
	} else {
		a.SetFlash(c, "success", "通知设置已保存。")
	}
	c.Redirect(http.StatusFound, "/settings/notifications")
}

// adminSettingsMailTest 保存设置后向管理员邮箱发送一封测试邮件。
func (a *App) adminSettingsMailTest(c *gin.Context) {
	kv := a.settingsKVFromForm(c)
	if err := validateMailTemplatesFromKV(kv); err != nil {
		a.SetFlash(c, "error", "测试邮件未发送："+err.Error())
		c.Redirect(http.StatusFound, "/admin/settings")
		return
	}
	a.saveSettings(kv)
	site := a.SiteSettings()
	siteName := site.Title
	if siteName == "" {
		siteName = "Go CMS"
	}
	vars := map[string]string{"site": siteName}
	subject := "Go CMS 测试邮件"
	text := "这是一封测试邮件，说明 SMTP 配置可以使用。\n\n通知邮件默认按 3 分钟合并发送，正文里带退订链接。\n\n—— " + siteName
	htmlBody := `<div style="font-family:-apple-system,'Microsoft YaHei',sans-serif;font-size:14px;line-height:1.7;color:#1f2430;">` +
		`<p>这是一封 <strong>测试邮件</strong>，说明 SMTP 配置可以使用。</p>` +
		`<p style="color:#5b6373;">通知邮件默认按 3 分钟合并发送，正文里带退订链接。</p>` +
		`<p style="color:#8a93a6;font-size:12px;">—— ` + htmlEscape(siteName) + `</p></div>`
	if tpl := strings.TrimSpace(a.setting("mail_tpl_test_subject", "")); tpl != "" {
		subject = expandMailTemplate(tpl, vars)
	}
	if tpl := strings.TrimSpace(a.setting("mail_tpl_test_text", "")); tpl != "" {
		text = expandMailTemplate(tpl, vars)
	}
	if tpl := strings.TrimSpace(a.setting("mail_tpl_test_html", "")); tpl != "" {
		htmlBody = expandMailTemplate(tpl, vars)
	}
	if err := a.deliverMailKind(site.AdminEmail, subject, text, htmlBody, "test"); err != nil {
		a.SetFlash(c, "error", "测试邮件发送失败："+err.Error())
	} else {
		a.SetFlash(c, "success", "测试邮件已发送到 "+site.AdminEmail+"，请查收。")
	}
	c.Redirect(http.StatusFound, "/admin/settings")
}
