package cms

import (
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

func TestValidateMailTemplateAcceptsWhitelistedVars(t *testing.T) {
	valid := []struct{ kind, tpl string }{
		{"security", "「{site}」验证码 {code}，{minutes} 分钟内有效（{date}）"},
		{"login", "账号 {name} 于 {date} 从 IP {ip} 登录（{ua}）"},
		{"digest", "{site} 有 {count} 条新通知：\n{items}\n不想再收到？{unsubscribe}\n{subject}{body}"},
		{"test", "{site} 测试邮件 {date}"},
	}
	for _, c := range valid {
		if err := validateMailTemplate(c.kind, c.tpl); err != nil {
			t.Fatalf("%s 模板应通过校验: %v", c.kind, err)
		}
	}
	// 留空表示使用内置文案，必须放行。
	for _, kind := range mailTemplateKindOrder {
		if err := validateMailTemplate(kind, "  \n"); err != nil {
			t.Fatalf("%s 空模板应通过校验: %v", kind, err)
		}
	}
}

func TestValidateMailTemplateIgnoresCSSBraces(t *testing.T) {
	tpl := `<style>@media (max-width:600px){.mail{width:100%}}</style>` +
		`<div style="max-width:600px"><p>{site} 的 {items}</p></div>`
	if err := validateMailTemplate("digest", tpl); err != nil {
		t.Fatalf("CSS 花括号不应被当成变量: %v", err)
	}
}

func TestValidateMailTemplateRejectsUnknownVar(t *testing.T) {
	err := validateMailTemplate("digest", "你好 {nmae}：\n{items}")
	if err == nil {
		t.Fatal("未知变量应被拒绝")
	}
	msg := err.Error()
	for _, want := range []string{"模板变量 {nmae} 不存在", "可用：", "name", "items", "unsubscribe"} {
		if !strings.Contains(msg, want) {
			t.Fatalf("错误信息缺少 %q: %s", want, msg)
		}
	}
}

func TestValidateMailTemplateReportsAllUnknownVars(t *testing.T) {
	err := validateMailTemplate("login", "{nmae} 于 {date} 从 {adress} 登录")
	if err == nil {
		t.Fatal("未知变量应被拒绝")
	}
	for _, want := range []string{"{nmae}", "{adress}"} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("错误信息应列出 %s: %s", want, err.Error())
		}
	}
	if strings.Contains(err.Error(), "{date} 不存在") {
		t.Fatalf("合法变量不应出现在未知列表: %s", err.Error())
	}
}

func TestValidateMailTemplateRejectsDotStyle(t *testing.T) {
	err := validateMailTemplate("digest", "你好 {{.UserName}}")
	if err == nil {
		t.Fatal("{{.Xxx}} 不是本系统的占位符，应被拒绝")
	}
	for _, want := range []string{"模板变量 {{.UserName}} 不存在", "单花括号", "可用："} {
		if !strings.Contains(err.Error(), want) {
			t.Fatalf("错误信息缺少 %q: %s", want, err.Error())
		}
	}
}

func TestValidateMailTemplatesFromKV(t *testing.T) {
	ok := map[string]string{
		"mail_tpl_digest_subject": "{site} 有 {count} 条新消息",
		"mail_tpl_digest_text":    "你好 {name}：\n{items}\n退订：{unsubscribe}",
		"mail_tpl_security_text":  "验证码 {code}，{minutes} 分钟内有效。",
		"mail_tpl_login_text":     "账号 {name} 于 {date} 从 IP {ip} 登录（{ua}）。",
		"mail_tpl_test_subject":   "{site} 测试邮件",
	}
	if err := validateMailTemplatesFromKV(ok); err != nil {
		t.Fatalf("合法模板应通过: %v", err)
	}
	bad := map[string]string{
		"mail_tpl_digest_subject": "{site} 有 {count} 条新消息",
		"mail_tpl_digest_text":    "你好 {nmae}",
	}
	if err := validateMailTemplatesFromKV(bad); err == nil {
		t.Fatal("含未知变量的模板应被拒绝")
	}
}

func TestMailTemplatePreviewRejectsUnknownVar(t *testing.T) {
	a := newTestApp(t)
	setupAdminRouter(t, a)
	w := adminPostJSON(t, a, "/admin/settings/mail-preview", mailTemplatePayload{
		Kind:    "digest",
		Subject: "{site} 有 {count} 条新消息",
		Text:    "你好 {nmae}",
	})
	if w.Code != http.StatusBadRequest {
		t.Fatalf("未知变量应返回 400，实际 %d：%s", w.Code, w.Body.String())
	}
	var got struct {
		OK    bool   `json:"ok"`
		Error string `json:"error"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatalf("响应不是 JSON: %v %s", err, w.Body.String())
	}
	if got.OK || !strings.Contains(got.Error, "模板变量 {nmae} 不存在") {
		t.Fatalf("错误提示不符合预期: %s", w.Body.String())
	}
}

func TestMailTemplateTestSendRejectsUnknownVar(t *testing.T) {
	a := newTestApp(t)
	setupAdminRouter(t, a)
	got := captureMailAll(a)
	w := adminPostJSON(t, a, "/admin/settings/mail-test-tpl", mailTemplatePayload{
		Kind: "security",
		Text: "验证码 {nope}",
	})
	if w.Code != http.StatusBadRequest {
		t.Fatalf("未知变量应返回 400，实际 %d：%s", w.Code, w.Body.String())
	}
	if got.Subject != "" {
		t.Fatalf("校验失败不应发信，实际发出了 %q", got.Subject)
	}
}

// flashCookieValue 取出响应里一次性提示的原始值。
func flashCookieValue(t *testing.T, w *httptest.ResponseRecorder) string {
	t.Helper()
	for _, c := range w.Result().Cookies() {
		if c.Name == flashCookie && c.Value != "" {
			return c.Value
		}
	}
	t.Fatal("响应缺少一次性提示 cookie")
	return ""
}

// decodeFlash 解出 SetFlash 写进 cookie 的提示内容。
func decodeFlash(t *testing.T, raw string) Flash {
	t.Helper()
	b, err := base64.RawURLEncoding.DecodeString(raw)
	if err != nil {
		t.Fatalf("提示 cookie 解码失败: %v", err)
	}
	var f Flash
	if err := json.Unmarshal(b, &f); err != nil {
		t.Fatalf("提示内容不是 JSON: %v", err)
	}
	return f
}

func TestAdminSettingsSaveRejectsUnknownMailVar(t *testing.T) {
	a := newTestApp(t)
	setupAdminRouter(t, a)
	_, token := newNotifyUser(t, a, RoleAdmin)
	before := a.setting("site_title", "")

	w := postAs(t, a, "/admin/settings", token, url.Values{
		"site_title":              {"新标题"},
		"mail_tpl_digest_text":    {"你好 {nmae}：{items}"},
		"mail_tpl_digest_subject": {"{site} 有 {count} 条新消息"},
	})
	if w.Code != http.StatusFound {
		t.Fatalf("应重定向回设置页，实际 %d：%s", w.Code, truncateRunes(w.Body.String(), 200))
	}
	if loc := w.Header().Get("Location"); loc != "/admin/settings" {
		t.Fatalf("重定向地址 = %q", loc)
	}
	if got := a.setting("site_title", ""); got != before {
		t.Fatalf("模板校验失败时不应保存其它设置，site_title = %q", got)
	}
	if got := a.setting("mail_tpl_digest_text", ""); got != "" {
		t.Fatalf("非法模板不应写入设置，实际 %q", got)
	}
	f := decodeFlash(t, flashCookieValue(t, w))
	if f.Kind != "error" || !strings.Contains(f.Message, "模板变量 {nmae} 不存在") {
		t.Fatalf("错误提示不符合预期: %+v", f)
	}
}

func TestAdminSettingsSaveAcceptsValidMailTemplate(t *testing.T) {
	a := newTestApp(t)
	setupAdminRouter(t, a)
	_, token := newNotifyUser(t, a, RoleAdmin)

	w := postAs(t, a, "/admin/settings", token, url.Values{
		"site_title":              {"测试站点"},
		"mail_tpl_digest_subject": {"{site} 有 {count} 条新消息"},
		"mail_tpl_digest_text":    {"你好 {name}：\n{items}\n退订：{unsubscribe}"},
	})
	if w.Code != http.StatusFound {
		t.Fatalf("应重定向回设置页，实际 %d：%s", w.Code, truncateRunes(w.Body.String(), 200))
	}
	if got := a.setting("mail_tpl_digest_text", ""); !strings.Contains(got, "{unsubscribe}") {
		t.Fatalf("合法模板应保存成功，实际 %q", got)
	}
}
