package cms

import (
	"net/http"

	"github.com/gin-gonic/gin"
)

// adminMailLogs 展示最近的邮件投递记录，方便排查「为什么没收到邮件」。
func (a *App) adminMailLogs(c *gin.Context) {
	var logs []MailLog
	a.db.Order("id desc").Limit(200).Find(&logs)

	var sent, failed int64
	a.db.Model(&MailLog{}).Where("status = ?", "sent").Count(&sent)
	a.db.Model(&MailLog{}).Where("status = ?", "failed").Count(&failed)

	a.adminRender(c, http.StatusOK, "admin/mail_logs", gin.H{
		"title":        "邮件记录",
		"active":       "settings",
		"logs":         logs,
		"sentCount":    sent,
		"failedCount":  failed,
		"retentionDay": a.settingInt("mail_log_retention_days", 30),
	})
}
