package cms

import (
	"fmt"
	"regexp"
	"strings"
)

// mailTemplateKindOrder 固定校验与报错顺序，保证同一条错误信息稳定可复现。
var mailTemplateKindOrder = []string{"security", "login", "digest", "test"}

// mailTemplateKindLabels 是给管理员看的模板名称，与后台设置页的分组一致。
var mailTemplateKindLabels = map[string]string{
	"security": "验证码邮件",
	"login":    "登录提醒",
	"digest":   "通知汇总",
	"test":     "测试邮件",
}

// mailTemplateAllowedVars 汇总各模板渲染时实际会传入的占位符。
// 变量来自各发送入口的 vars 以及 applyMailTemplateParts 统一补齐的
// site/date/subject/body；不在白名单里的占位符会被原样发出去，所以保存时拦掉。
var mailTemplateAllowedVars = map[string][]string{
	"security": {"site", "date", "subject", "body", "code", "minutes"},
	"login":    {"site", "date", "subject", "body", "name", "ip", "ua"},
	"digest":   {"site", "date", "subject", "body", "name", "count", "items", "unsubscribe"},
	"test":     {"site", "date", "subject", "body"},
}

// mailTemplateVarPattern 匹配 {name} 形式的占位符。只认标识符，避免把 HTML/CSS
// 里的花括号（如 .x{color:red}、style="…{…}"）误判成变量。
var mailTemplateVarPattern = regexp.MustCompile(`\{([A-Za-z_][A-Za-z0-9_]*)\}`)

// mailTemplateDotPattern 匹配 Go 模板风格的 {{.Name}}。本系统的邮件模板用单花括号，
// 这种写法不会被替换，单独给出改写提示。
var mailTemplateDotPattern = regexp.MustCompile(`\{\{\s*\.\s*([A-Za-z_][A-Za-z0-9_]*)\s*\}\}`)

// mailTemplateVars 返回某类模板的白名单及其查找集合。
func mailTemplateVars(kind string) ([]string, map[string]bool) {
	allowed := mailTemplateAllowedVars[kind]
	set := make(map[string]bool, len(allowed))
	for _, name := range allowed {
		set[name] = true
	}
	return allowed, set
}

// validateMailTemplate 校验一段邮件模板（主题/纯文本/HTML 均可），
// 未知占位符返回中文错误，空模板视为使用内置文案直接通过。
func validateMailTemplate(kind, tpl string) error {
	if strings.TrimSpace(tpl) == "" {
		return nil
	}
	label := mailTemplateKindLabels[kind]
	if label == "" {
		label = kind
	}
	allowed, allowedSet := mailTemplateVars(kind)
	usable := strings.Join(allowed, "、")

	if m := mailTemplateDotPattern.FindStringSubmatch(tpl); m != nil {
		return fmt.Errorf("「%s」模板变量 {{.%s}} 不存在：本系统用单花括号占位符，请改成 {%s}；可用：%s",
			label, m[1], m[1], usable)
	}

	unknown := make([]string, 0, 2)
	seen := make(map[string]bool, 2)
	for _, m := range mailTemplateVarPattern.FindAllStringSubmatch(tpl, -1) {
		name := m[1]
		if allowedSet[name] || seen[name] {
			continue
		}
		seen[name] = true
		unknown = append(unknown, "{"+name+"}")
	}
	if len(unknown) == 0 {
		return nil
	}
	return fmt.Errorf("「%s」模板变量 %s 不存在，可用：%s", label, strings.Join(unknown, "、"), usable)
}

// validateMailTemplateParts 依次校验主题、纯文本与 HTML 三段内容。
func validateMailTemplateParts(kind, subject, text, htmlBody string) error {
	for _, tpl := range []string{subject, text, htmlBody} {
		if err := validateMailTemplate(kind, tpl); err != nil {
			return err
		}
	}
	return nil
}

// validateMailTemplatesFromKV 校验设置表单里的全部邮件模板；保存设置时调用。
func validateMailTemplatesFromKV(kv map[string]string) error {
	for _, kind := range mailTemplateKindOrder {
		if err := validateMailTemplateParts(kind,
			kv["mail_tpl_"+kind+"_subject"],
			kv["mail_tpl_"+kind+"_text"],
			kv["mail_tpl_"+kind+"_html"],
		); err != nil {
			return err
		}
	}
	return nil
}
