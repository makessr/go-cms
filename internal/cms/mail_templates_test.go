package cms

import (
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
)

// captureMail 替换 mailSender，返回捕获到的最近一封邮件。
func captureMailFull(a *App) *[3]string {
	var got [3]string
	a.mailSender = func(to, subject, body, html string) error {
		got = [3]string{to, subject, body}
		return nil
	}
	return &got
}

func TestSecurityMailTemplateOverride(t *testing.T) {
	a := newTestApp(t)
	if err := a.saveSettings(map[string]string{
		"mail_tpl_security_subject": "{site} 验证码 {code}",
		"mail_tpl_security_text":    "验证码 {code}，{minutes} 分钟内有效。",
	}); err != nil {
		t.Fatal(err)
	}
	got := captureMailFull(a)
	if err := a.sendSecurityCode("bob@example.com", "登录验证码", "654321"); err != nil {
		t.Fatal(err)
	}
	site := a.SiteSettings().Title
	if site == "" {
		site = "Go CMS"
	}
	if got[0] != "bob@example.com" {
		t.Fatalf("收件人 = %q", got[0])
	}
	if want := site + " 验证码 654321"; got[1] != want {
		t.Fatalf("主题 = %q，期望 %q", got[1], want)
	}
	if !strings.Contains(got[2], "654321") || !strings.Contains(got[2], "10 分钟") {
		t.Fatalf("正文未替换占位符: %q", got[2])
	}
}

func TestSecurityMailTemplateDefaultFallback(t *testing.T) {
	a := newTestApp(t)
	got := captureMailFull(a)
	if err := a.sendSecurityCode("bob@example.com", "备用邮箱验证码", "111222"); err != nil {
		t.Fatal(err)
	}
	if got[1] != "备用邮箱验证码" {
		t.Fatalf("未配置模板时应沿用调用方主题，got %q", got[1])
	}
	if !strings.Contains(got[2], "111222") {
		t.Fatalf("默认正文应包含验证码: %q", got[2])
	}
}

func TestLoginAlertMailTemplate(t *testing.T) {
	a := newTestApp(t)
	if err := a.saveSettings(map[string]string{
		"notify_email_enabled":   "1",
		"mail_tpl_login_subject": "登录提醒：{name}",
		"mail_tpl_login_text":    "{name} 从 {ip} 登录，UA {ua}，时间 {date}。",
	}); err != nil {
		t.Fatal(err)
	}
	u := User{Username: "carol", DisplayName: "Carol", Email: "carol@example.com", PasswordHash: "x"}
	if err := a.db.Create(&u).Error; err != nil {
		t.Fatal(err)
	}
	// 先写一条其它 IP 的成功登录，建立基线，才会触发陌生 IP 告警。
	prior := LoginLog{UserID: u.ID, Username: u.Username, IP: "198.51.100.1", Success: true, Method: "password"}
	if err := a.db.Create(&prior).Error; err != nil {
		t.Fatal(err)
	}

	got := captureMailFull(a)
	gin.SetMode(gin.TestMode)
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest("GET", "/admin/login", nil)
	c.Request.RemoteAddr = "203.0.113.9:5555"
	c.Request.Header.Set("User-Agent", "Mozilla/5.0 TestAgent")
	a.maybeAlertNewLogin(c, &u)

	if got[0] != "carol@example.com" {
		t.Fatalf("收件人 = %q", got[0])
	}
	if !strings.Contains(got[1], "登录提醒：carol") {
		t.Fatalf("主题未替换 {name}: %q", got[1])
	}
	for _, want := range []string{"carol", "203.0.113.9", "Mozilla/5.0 TestAgent"} {
		if !strings.Contains(got[2], want) {
			t.Fatalf("正文缺少 %q: %q", want, got[2])
		}
	}
}
