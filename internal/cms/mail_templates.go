package cms

import (
	"strings"
	"time"
)

// applyMailTemplate 按 kind 应用后台自定义的邮件模板，未配置时返回默认主题与正文。
// 占位符由调用方传入，站点名、日期、默认主题会自动补齐。
func (a *App) applyMailTemplate(kind string, vars map[string]string, defSubject, defText string) (subject, text, htmlBody string) {
	return a.applyMailTemplateParts(
		a.setting("mail_tpl_"+kind+"_subject", ""),
		a.setting("mail_tpl_"+kind+"_text", ""),
		a.setting("mail_tpl_"+kind+"_html", ""),
		vars, defSubject, defText,
	)
}

// applyMailTemplateParts 应用给定的模板内容；subject/text/html 为空时回退默认文案。
// 预览与测试发送直接传入表单里的未保存内容，真实发送则传入已保存的设置。
func (a *App) applyMailTemplateParts(subjectTpl, textTpl, htmlTpl string, vars map[string]string, defSubject, defText string) (subject, text, htmlBody string) {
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

	subject = expandMailTemplate(defSubject, vars)
	text = expandMailTemplate(defText, vars)
	if tpl := strings.TrimSpace(subjectTpl); tpl != "" {
		subject = expandMailTemplate(tpl, vars)
	}
	if tpl := strings.TrimSpace(textTpl); tpl != "" {
		text = expandMailTemplate(tpl, vars)
	}
	if tpl := strings.TrimSpace(htmlTpl); tpl != "" {
		htmlBody = expandMailTemplate(tpl, vars)
	}
	return subject, text, htmlBody
}
