package cms

import (
	"strings"
	"time"
)

// applyMailTemplate 按 kind 应用后台自定义的邮件模板，未配置时返回默认主题与正文。
// 占位符由调用方传入，站点名、日期、默认主题会自动补齐。
func (a *App) applyMailTemplate(kind string, vars map[string]string, defSubject, defText string) (subject, text, htmlBody string) {
	if vars == nil {
		vars = map[string]string{}
	}
	if _, ok := vars["site"]; !ok {
		title := a.SiteSettings().Title
		if title == "" {
			title = "Go CMS"
		}
		vars["site"] = title
	}
	if _, ok := vars["date"]; !ok {
		vars["date"] = time.Now().Format("2006-01-02 15:04")
	}
	vars["subject"] = defSubject
	vars["body"] = defText

	subject, text = defSubject, defText
	if tpl := strings.TrimSpace(a.setting("mail_tpl_"+kind+"_subject", "")); tpl != "" {
		subject = expandMailTemplate(tpl, vars)
	}
	if tpl := strings.TrimSpace(a.setting("mail_tpl_"+kind+"_text", "")); tpl != "" {
		text = expandMailTemplate(tpl, vars)
	}
	if tpl := strings.TrimSpace(a.setting("mail_tpl_"+kind+"_html", "")); tpl != "" {
		htmlBody = expandMailTemplate(tpl, vars)
	}
	return subject, text, htmlBody
}
