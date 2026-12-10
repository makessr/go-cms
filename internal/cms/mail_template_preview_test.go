package cms

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// mailTplTest 记录测试发送捕获到的完整邮件内容。
type mailTplTest struct {
	To, Subject, Text, HTML string
}

func captureMailAll(a *App) *mailTplTest {
	got := &mailTplTest{}
	a.mailSender = func(to, subject, body, html string) error {
		got.To, got.Subject, got.Text, got.HTML = to, subject, body, html
		return nil
	}
	return got
}

// adminPostJSON 以管理员会话提交 JSON 请求（带 CSRF Cookie 与请求头）。
func adminPostJSON(t *testing.T, a *App, path string, payload any) *httptest.ResponseRecorder {
	t.Helper()
	body, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	u := User{Username: "admin-" + randomHex(3), DisplayName: "Admin", Email: randomHex(3) + "@example.com", Role: RoleAdmin}
	if err := a.db.Create(&u).Error; err != nil {
		t.Fatalf("创建管理员失败: %v", err)
	}
	token := "admin-session-" + randomHex(8)
	if err := a.db.Create(&Session{Token: token, UserID: u.ID, ExpiresAt: time.Now().Add(time.Hour)}).Error; err != nil {
		t.Fatal(err)
	}
	csrf := "csrf-" + randomHex(16)
	req := httptest.NewRequest(http.MethodPost, path, bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-CSRF-Token", csrf)
	req.AddCookie(&http.Cookie{Name: sessionCookie, Value: token})
	req.AddCookie(&http.Cookie{Name: csrfCookie, Value: csrf})
	w := httptest.NewRecorder()
	a.router.ServeHTTP(w, req)
	return w
}

func decodeMailPreview(t *testing.T, w *httptest.ResponseRecorder) (subject, text, htmlBody string) {
	t.Helper()
	if w.Code != http.StatusOK {
		t.Fatalf("预览应 200，实际 %d：%s", w.Code, w.Body.String())
	}
	var got struct {
		OK      bool   `json:"ok"`
		Subject string `json:"subject"`
		Text    string `json:"text"`
		HTML    string `json:"html"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil {
		t.Fatalf("预览响应不是 JSON: %v %s", err, w.Body.String())
	}
	if !got.OK {
		t.Fatalf("预览响应 ok=false: %s", w.Body.String())
	}
	return got.Subject, got.Text, got.HTML
}

func TestMailTemplatePreviewUsesUnsavedFields(t *testing.T) {
	a := newTestApp(t)
	setupAdminRouter(t, a)
	w := adminPostJSON(t, a, "/admin/settings/mail-preview", mailTemplatePayload{
		Kind:    "security",
		Subject: "{site} 验证码 {code}",
		Text:    "验证码 {code}，{minutes} 分钟内有效。",
		HTML:    "<p>验证码 <strong>{code}</strong></p>",
	})
	subject, text, htmlBody := decodeMailPreview(t, w)
	if strings.Contains(subject, "{site}") || !strings.Contains(subject, "123456") {
		t.Fatalf("主题未渲染占位符: %q", subject)
	}
	if text != "验证码 123456，10 分钟内有效。" {
		t.Fatalf("正文 = %q", text)
	}
	if htmlBody != "<p>验证码 <strong>123456</strong></p>" {
		t.Fatalf("HTML = %q", htmlBody)
	}
}

func TestMailTemplatePreviewFallsBackToBuiltinSample(t *testing.T) {
	a := newTestApp(t)
	setupAdminRouter(t, a)
	w := adminPostJSON(t, a, "/admin/settings/mail-preview", mailTemplatePayload{Kind: "login"})
	subject, text, htmlBody := decodeMailPreview(t, w)
	if subject != "新地址登录提醒" {
		t.Fatalf("默认主题 = %q", subject)
	}
	for _, want := range []string{"演示用户", "203.0.113.50"} {
		if !strings.Contains(text, want) {
			t.Fatalf("默认正文缺少 %q: %q", want, text)
		}
	}
	if htmlBody != "" {
		t.Fatalf("未配置 HTML 时应为空，got %q", htmlBody)
	}
}

func TestMailTemplatePreviewRejectsUnknownKind(t *testing.T) {
	a := newTestApp(t)
	setupAdminRouter(t, a)
	w := adminPostJSON(t, a, "/admin/settings/mail-preview", mailTemplatePayload{Kind: "unknown"})
	if w.Code != http.StatusBadRequest {
		t.Fatalf("未知类型应 400，实际 %d", w.Code)
	}
}

func TestMailTemplateTestSendUsesCustomRecipient(t *testing.T) {
	a := newTestApp(t)
	setupAdminRouter(t, a)
	got := captureMailAll(a)
	w := adminPostJSON(t, a, "/admin/settings/mail-test-tpl", mailTemplatePayload{
		Kind:    "login",
		To:      "ops@example.com",
		Subject: "登录提醒 {name}",
		Text:    "IP {ip}",
	})
	if w.Code != http.StatusOK {
		t.Fatalf("测试发送应 200，实际 %d：%s", w.Code, w.Body.String())
	}
	if got.To != "ops@example.com" {
		t.Fatalf("收件人 = %q", got.To)
	}
	if !strings.Contains(got.Subject, "演示用户") {
		t.Fatalf("主题未替换占位符: %q", got.Subject)
	}
	if got.Text != "IP 203.0.113.50" {
		t.Fatalf("正文 = %q", got.Text)
	}
}

func TestMailTemplateTestSendFallsBackToAdminEmail(t *testing.T) {
	a := newTestApp(t)
	setupAdminRouter(t, a)
	got := captureMailAll(a)
	if err := a.saveSettings(map[string]string{"admin_email": "owner@example.com"}); err != nil {
		t.Fatal(err)
	}
	w := adminPostJSON(t, a, "/admin/settings/mail-test-tpl", mailTemplatePayload{Kind: "security"})
	if w.Code != http.StatusOK {
		t.Fatalf("测试发送应 200，实际 %d：%s", w.Code, w.Body.String())
	}
	if got.To != "owner@example.com" {
		t.Fatalf("未填测试地址时应发给管理员邮箱，实际 %q", got.To)
	}
	if !strings.Contains(got.Text, "123456") {
		t.Fatalf("默认验证码正文应包含示例验证码: %q", got.Text)
	}
}
