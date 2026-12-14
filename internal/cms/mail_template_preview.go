package cms

import (
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
)

// mailTemplateKinds 是后台设置页支持「预览 / 发送测试」的模板类型。
var mailTemplateKinds = map[string]bool{
	"security": true,
	"login":    true,
	"digest":   true,
	"test":     true,
}

// mailTemplatePayload 是预览与测试发送共用的请求体。
type mailTemplatePayload struct {
	Kind    string `json:"kind"`
	To      string `json:"to"`
	Subject string `json:"subject"`
	Text    string `json:"text"`
	HTML    string `json:"html"`
}

// mailTemplateSampleVars 返回预览用的示例占位符，覆盖对应模板可能用到的全部变量。
func mailTemplateSampleVars(kind string) map[string]string {
	switch kind {
	case "security":
		return map[string]string{"code": "123456", "minutes": "10"}
	case "login":
		return map[string]string{
			"name": "演示用户",
			"ip":   "203.0.113.50",
			"ua":   "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/120.0 Safari/537.36",
		}
	case "digest":
		return map[string]string{
			"name":        "演示用户",
			"count":       "3",
			"items":       "· 文章《示例文章》收到了新评论\n· 你的提问有新回答\n· 订单 20261210001 已发货\n",
			"unsubscribe": "https://example.com/unsubscribe?token=demo",
		}
	default:
		return map[string]string{}
	}
}

// mailTemplateSamples 返回预览用的默认主题与正文，对应各模板「留空时」的内置文案。
func mailTemplateSamples(kind string) (subject, text string) {
	switch kind {
	case "security":
		return "备用邮箱验证码", "你的验证码是 123456，10 分钟内有效。如非本人操作，请忽略本邮件。"
	case "login":
		return "新地址登录提醒", "账号 演示用户 于 2026-12-10 14:00 从 IP 203.0.113.50 登录（Mozilla/5.0 …）。如非本人操作，请立刻修改密码并检查登录审计。"
	case "digest":
		return "Go CMS 有 3 条新通知", "你好，演示用户：\n\n你在 Go CMS 有 3 条新通知：\n\n· 文章《示例文章》收到了新评论\n· 你的提问有新回答\n· 订单 20261210001 已发货\n\n—— Go CMS\n\n不想再收到邮件提醒？打开下面的链接退订：\nhttps://example.com/unsubscribe?token=demo\n"
	default:
		return "Go CMS 测试邮件", "这是一封测试邮件，说明 SMTP 配置可以使用。\n\n通知邮件默认按 3 分钟合并发送，正文里带退订链接。\n\n—— Go CMS"
	}
}

// adminMailTemplatePreview 用表单当前内容（未保存也可以）渲染示例邮件，返回主题、纯文本与 HTML。
func (a *App) adminMailTemplatePreview(c *gin.Context) {
	var p mailTemplatePayload
	if err := c.ShouldBindJSON(&p); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"ok": false, "error": "参数格式不正确"})
		return
	}
	if !mailTemplateKinds[p.Kind] {
		c.JSON(http.StatusBadRequest, gin.H{"ok": false, "error": "不支持的模板类型"})
		return
	}
	if err := validateMailTemplateParts(p.Kind, p.Subject, p.Text, p.HTML); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"ok": false, "error": err.Error()})
		return
	}
	defSubject, defText := mailTemplateSamples(p.Kind)
	subject, text, htmlBody := a.applyMailTemplateParts(
		strings.TrimSpace(p.Subject), strings.TrimSpace(p.Text), strings.TrimSpace(p.HTML),
		mailTemplateSampleVars(p.Kind), defSubject, defText,
	)
	c.JSON(http.StatusOK, gin.H{"ok": true, "subject": subject, "text": text, "html": htmlBody})
}

// adminMailTemplateTestSend 用表单当前内容发送一封示例邮件；收件人优先用表单里的测试地址。
func (a *App) adminMailTemplateTestSend(c *gin.Context) {
	var p mailTemplatePayload
	if err := c.ShouldBindJSON(&p); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"ok": false, "error": "参数格式不正确"})
		return
	}
	if !mailTemplateKinds[p.Kind] {
		c.JSON(http.StatusBadRequest, gin.H{"ok": false, "error": "不支持的模板类型"})
		return
	}
	if err := validateMailTemplateParts(p.Kind, p.Subject, p.Text, p.HTML); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"ok": false, "error": err.Error()})
		return
	}
	defSubject, defText := mailTemplateSamples(p.Kind)
	subject, text, htmlBody := a.applyMailTemplateParts(
		strings.TrimSpace(p.Subject), strings.TrimSpace(p.Text), strings.TrimSpace(p.HTML),
		mailTemplateSampleVars(p.Kind), defSubject, defText,
	)

	to := strings.TrimSpace(p.To)
	if to == "" {
		to = strings.TrimSpace(a.SiteSettings().AdminEmail)
	}
	if to == "" {
		if u := a.CurrentUser(c); u != nil {
			to = strings.TrimSpace(u.Email)
		}
	}
	if to == "" {
		c.JSON(http.StatusBadRequest, gin.H{"ok": false, "error": "没有可用的收件地址，请先在「站点设置」填写管理员邮箱"})
		return
	}
	if err := a.deliverMailKind(to, subject, text, htmlBody, "test"); err != nil {
		c.JSON(http.StatusBadGateway, gin.H{"ok": false, "error": "发送失败：" + err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"ok": true, "message": "测试邮件已发送到 " + to})
}
