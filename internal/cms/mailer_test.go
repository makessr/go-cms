package cms

import (
	"encoding/base64"
	"strings"
	"testing"
)

// enableTestMail 打开邮件通知并把 SMTP 填成假值，发送函数由测试替换。
func enableTestMail(t *testing.T, a *App) {
	t.Helper()
	err := a.saveSettings(map[string]string{
		"notify_email_enabled": "1",
		"smtp_host":            "smtp.example.com",
		"smtp_port":            "587",
		"smtp_from":            "noreply@example.com",
	})
	if err != nil {
		t.Fatalf("写入邮件配置失败: %v", err)
	}
}

func decodeMailPart(t *testing.T, msg, contentType string) string {
	t.Helper()
	idx := strings.Index(msg, "Content-Type: "+contentType)
	if idx < 0 {
		t.Fatalf("邮件里找不到 %s 部分", contentType)
	}
	rest := msg[idx:]
	sep := strings.Index(rest, "\r\n\r\n")
	if sep < 0 {
		t.Fatalf("%s 部分缺少头尾分隔", contentType)
	}
	body := rest[sep+4:]
	if end := strings.Index(body, "\r\n--"); end >= 0 {
		body = body[:end]
	}
	encoded := strings.ReplaceAll(strings.TrimSpace(body), "\r\n", "")
	decoded, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil {
		t.Fatalf("%s 部分 base64 解码失败: %v", contentType, err)
	}
	return string(decoded)
}

func TestBuildMailMessageHTML(t *testing.T) {
	text := "纯文本第一行\n第二行"
	htmlBody := `<p>HTML 版本</p>`
	msg := string(buildMailMessageHTML("from@example.com", "to@example.com", "主题 <测试>", text, htmlBody))

	for _, want := range []string{
		"From: from@example.com",
		"To: to@example.com",
		"Subject: =?utf-8?",
		"multipart/alternative",
		"text/plain; charset=UTF-8",
		"text/html; charset=UTF-8",
	} {
		if !strings.Contains(msg, want) {
			t.Fatalf("邮件缺少 %q", want)
		}
	}
	if got := decodeMailPart(t, msg, "text/plain; charset=UTF-8"); got != text {
		t.Fatalf("纯文本部分 = %q", got)
	}
	if got := decodeMailPart(t, msg, "text/html; charset=UTF-8"); got != htmlBody {
		t.Fatalf("HTML 部分 = %q", got)
	}
}

func TestBuildMailMessagePlainStaysTextOnly(t *testing.T) {
	msg := string(buildMailMessage("a@example.com", "b@example.com", "hi", "body"))
	if strings.Contains(msg, "multipart/alternative") {
		t.Fatal("没有 HTML 时不应使用 multipart")
	}
	if !strings.Contains(msg, "Content-Type: text/plain; charset=UTF-8") {
		t.Fatal("缺少纯文本 Content-Type")
	}
}

func TestMailDigestBatchesPerUser(t *testing.T) {
	a := newTestApp(t)
	enableTestMail(t, a)

	alice := User{Username: "alice", DisplayName: "Alice", Email: "alice@example.com", Role: RoleAuthor}
	bob := User{Username: "bob", DisplayName: "Bob", Email: "bob@example.com", Role: RoleAuthor}
	if err := a.db.Create(&alice).Error; err != nil {
		t.Fatal(err)
	}
	if err := a.db.Create(&bob).Error; err != nil {
		t.Fatal(err)
	}
	if err := a.saveNotificationPrefs(alice.ID, notificationPrefs{Answer: true, Comment: true, Mention: true, Accept: true, Message: true, Email: true}); err != nil {
		t.Fatal(err)
	}

	type sentMail struct{ to, subject, text, html string }
	var sent []sentMail
	a.mailSender = func(to, subject, text, html string) error {
		sent = append(sent, sentMail{to, subject, text, html})
		return nil
	}

	a.enqueueNotificationMail(alice.ID, "有人回答了你的问题", "回答：先看文档", "/community/q/1")
	a.enqueueNotificationMail(alice.ID, "有人 @ 了你", "在「如何部署」里提到了你", "/community/q/2")
	a.enqueueNotificationMail(alice.ID, "你的回答被采纳", "提问者采纳了你的回答", "/community/q/3")
	a.enqueueNotificationMail(bob.ID, "有人评论了你的问题", "评论内容", "/community/q/4")

	if got := a.mailQueueSize(); got != 4 {
		t.Fatalf("队列长度 = %d, want 4", got)
	}
	if n := a.flushMailQueue(); n != 1 {
		t.Fatalf("只应给 alice 发一封，实际 %d 封", n)
	}
	if len(sent) != 1 {
		t.Fatalf("发送 %d 封，want 1", len(sent))
	}
	mail := sent[0]
	if mail.to != "alice@example.com" {
		t.Fatalf("收件人 = %q", mail.to)
	}
	if !strings.Contains(mail.subject, "3 条新通知") {
		t.Fatalf("多条通知应合并主题，实际 %q", mail.subject)
	}
	for _, want := range []string{"有人回答了你的问题", "有人 @ 了你", "你的回答被采纳", "/community/q/2"} {
		if !strings.Contains(mail.text, want) {
			t.Fatalf("纯文本缺少 %q", want)
		}
	}
	if !strings.Contains(mail.html, "退订邮件通知") || !strings.Contains(mail.html, "token=") {
		t.Fatal("HTML 邮件缺少退订链接")
	}
	if !strings.Contains(mail.text, "退订") {
		t.Fatal("纯文本邮件缺少退订提示")
	}
	if a.mailQueueSize() != 0 {
		t.Fatalf("发送后队列应为空，实际 %d", a.mailQueueSize())
	}
}

func TestMailDigestSingleKeepsSubject(t *testing.T) {
	a := newTestApp(t)
	enableTestMail(t, a)

	u := User{Username: "carol", Email: "carol@example.com", Role: RoleAuthor}
	if err := a.db.Create(&u).Error; err != nil {
		t.Fatal(err)
	}
	if err := a.saveNotificationPrefs(u.ID, notificationPrefs{Email: true}); err != nil {
		t.Fatal(err)
	}
	var got string
	a.mailSender = func(to, subject, text, html string) error {
		got = subject
		return nil
	}
	a.enqueueNotificationMail(u.ID, "单条通知主题", "正文", "/community/q/9")
	if n := a.flushMailQueue(); n != 1 {
		t.Fatalf("应发送 1 封，实际 %d", n)
	}
	if got != "单条通知主题" {
		t.Fatalf("单条通知主题 = %q", got)
	}
}

func TestFlushDropsWhenMailDisabled(t *testing.T) {
	a := newTestApp(t) // 默认未开启邮件通知
	u := User{Username: "dave", Email: "dave@example.com", Role: RoleAuthor}
	if err := a.db.Create(&u).Error; err != nil {
		t.Fatal(err)
	}
	if err := a.saveNotificationPrefs(u.ID, notificationPrefs{Email: true}); err != nil {
		t.Fatal(err)
	}
	a.enqueueNotificationMail(u.ID, "主题", "正文", "/")
	if n := a.flushMailQueue(); n != 0 {
		t.Fatalf("未开启邮件时不应发送，实际 %d", n)
	}
	if a.mailQueueSize() != 0 {
		t.Fatal("未开启邮件时应清空队列，避免无限积压")
	}
}

func TestAbsoluteLink(t *testing.T) {
	a := newTestApp(t)
	if err := a.saveSettings(map[string]string{"site_url": "https://cms.example.com/"}); err != nil {
		t.Fatal(err)
	}
	if got := a.absoluteLink("/community/q/3"); got != "https://cms.example.com/community/q/3" {
		t.Fatalf("站内链接补齐 = %q", got)
	}
	if got := a.absoluteLink("https://other.example.com/x"); got != "https://other.example.com/x" {
		t.Fatalf("绝对链接不应改写: %q", got)
	}
	if got := a.absoluteLink(""); got != "" {
		t.Fatalf("空链接应返回空，实际 %q", got)
	}
}
