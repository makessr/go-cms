package cms

import (
	"crypto/tls"
	"encoding/base64"
	"errors"
	"fmt"
	"log"
	"mime"
	"net"
	"net/smtp"
	"strconv"
	"strings"
	"time"
)

// errMailDisabled 表示站点未启用邮件通知，或 SMTP 配置不完整。
var errMailDisabled = errors.New("未启用邮件通知或 SMTP 配置不完整")

const (
	// mailDigestBatch 积压到这个数量就立即发一次，避免用户等太久。
	mailDigestBatch = 50
	// mailDigestWindow 是合并发送的窗口：窗口内的多条通知合成一封邮件。
	mailDigestWindow = 3 * time.Minute
)

// mailItem 是一条等待合并发送的通知。
type mailItem struct {
	Subject string
	Body    string
	Link    string
	At      time.Time
}

// enqueueNotificationMail 把通知邮件放进合并队列。同一个成员在窗口期内的多条通知
// 只会收到一封汇总邮件，既避免刷屏，也减少 SMTP 连接次数。
func (a *App) enqueueNotificationMail(userID uint, subject, body, link string) {
	a.mailMu.Lock()
	if a.mailQueue == nil {
		a.mailQueue = map[uint][]mailItem{}
	}
	a.mailQueue[userID] = append(a.mailQueue[userID], mailItem{
		Subject: subject,
		Body:    body,
		Link:    link,
		At:      time.Now(),
	})
	pending := 0
	for _, items := range a.mailQueue {
		pending += len(items)
	}
	a.mailMu.Unlock()

	a.mailLoop.Do(func() { go a.mailFlushLoop() })
	if pending >= mailDigestBatch {
		go a.flushMailQueue()
	}
}

// mailFlushLoop 按窗口期定期把队列里的通知合并发出去。
func (a *App) mailFlushLoop() {
	ticker := time.NewTicker(mailDigestWindow)
	defer ticker.Stop()
	for range ticker.C {
		if n := a.flushMailQueue(); n > 0 {
			log.Printf("已合并发送 %d 封通知邮件", n)
		}
	}
}

// flushMailQueue 立即发送当前队列，返回成功发出的邮件数。测试里直接调用它。
func (a *App) flushMailQueue() int {
	a.mailMu.Lock()
	batch := a.mailQueue
	a.mailQueue = nil
	a.mailMu.Unlock()

	if len(batch) == 0 {
		return 0
	}
	if !a.SiteSettings().NotifyEmail {
		return 0
	}
	sent := 0
	for userID, items := range batch {
		if len(items) == 0 {
			continue
		}
		if !a.notificationPrefs(userID).Email {
			continue
		}
		var u User
		if err := a.db.First(&u, userID).Error; err != nil || strings.TrimSpace(u.Email) == "" {
			continue
		}
		subject, text, htmlBody := a.buildDigestMail(&u, items)
		if err := a.deliverMailKind(u.Email, subject, text, htmlBody, "digest"); err != nil {
			if !errors.Is(err, errMailDisabled) {
				logErrorf("通知邮件发送失败: %v", err)
			}
			continue
		}
		sent++
	}
	return sent
}

// buildDigestMail 把多条通知合并成一封邮件，同时产出纯文本与 HTML 两个版本。
// 后台可在「设置 → 邮件」里覆盖主题、正文和 HTML 模板，支持
// {site} {name} {count} {items} {unsubscribe} 占位符；留空用内置模板。
func (a *App) buildDigestMail(u *User, items []mailItem) (subject, text, htmlBody string) {
	site := a.SiteSettings()
	siteName := site.Title
	if siteName == "" {
		siteName = "Go CMS"
	}
	if len(items) == 1 {
		subject = items[0].Subject
	} else {
		subject = fmt.Sprintf("%s 有 %d 条新通知", siteName, len(items))
	}

	var itemText, itemHTML strings.Builder
	for _, it := range items {
		line := "· " + it.Subject
		if it.Body != "" && it.Body != it.Subject {
			line += " —— " + truncateRunes(it.Body, 120)
		}
		itemText.WriteString(line + "\n")
		link := a.absoluteLink(it.Link)
		if link != "" {
			itemText.WriteString("  " + link + "\n")
		}
		itemText.WriteString("\n")

		itemHTML.WriteString(`<li style="padding:12px 0;border-top:1px solid #eef0f4;">`)
		itemHTML.WriteString(`<div style="font-size:14px;font-weight:600;">` + htmlEscape(it.Subject) + `</div>`)
		if it.Body != "" && it.Body != it.Subject {
			itemHTML.WriteString(`<div style="margin-top:4px;font-size:13px;color:#5b6373;">` + htmlEscape(truncateRunes(it.Body, 200)) + `</div>`)
		}
		if link != "" {
			itemHTML.WriteString(`<div style="margin-top:8px;"><a href="` + htmlEscape(link) + `" style="display:inline-block;padding:6px 14px;border-radius:8px;background:#3a6df0;color:#fff;font-size:13px;text-decoration:none;">查看详情</a></div>`)
		}
		itemHTML.WriteString(`</li>`)
	}

	unsubscribe := a.unsubscribeURL(u.ID)
	vars := map[string]string{
		"site":        siteName,
		"name":        u.Name(),
		"count":       strconv.Itoa(len(items)),
		"items":       itemText.String(),
		"unsubscribe": unsubscribe,
	}

	var t strings.Builder
	t.WriteString("你好，" + u.Name() + "：\n\n")
	if len(items) > 1 {
		t.WriteString("你在 " + siteName + " 有 " + strconv.Itoa(len(items)) + " 条新通知：\n\n")
	}
	t.WriteString(itemText.String())
	t.WriteString("—— " + siteName + "\n")
	if unsubscribe != "" {
		t.WriteString("\n不想再收到邮件提醒？打开下面的链接退订：\n" + unsubscribe + "\n")
	}
	text = t.String()

	var h strings.Builder
	h.WriteString(`<!DOCTYPE html><html><body style="margin:0;padding:24px;background:#f5f6f8;font-family:-apple-system,BlinkMacSystemFont,'Segoe UI','Microsoft YaHei',sans-serif;color:#1f2430;">`)
	h.WriteString(`<div style="max-width:560px;margin:0 auto;background:#fff;border-radius:12px;padding:24px;">`)
	h.WriteString(`<p style="margin:0 0 4px;font-size:12px;color:#8a93a6;">` + htmlEscape(siteName) + `</p>`)
	h.WriteString(`<h1 style="margin:0 0 16px;font-size:18px;line-height:1.5;">` + htmlEscape(subject) + `</h1>`)
	h.WriteString(`<p style="margin:0 0 16px;font-size:14px;color:#4a5365;">你好，` + htmlEscape(u.Name()) + `：</p>`)
	h.WriteString(`<ul style="margin:0;padding:0;list-style:none;">`)
	h.WriteString(itemHTML.String())
	h.WriteString(`</ul>`)
	if unsubscribe != "" {
		h.WriteString(`<p style="margin:20px 0 0;padding-top:16px;border-top:1px solid #eef0f4;font-size:12px;color:#8a93a6;">不想再收到邮件提醒？<a href="` + htmlEscape(unsubscribe) + `" style="color:#3a6df0;">退订邮件通知</a>，站内通知仍会保留。</p>`)
	}
	h.WriteString(`</div></body></html>`)
	htmlBody = h.String()

	if tpl := strings.TrimSpace(a.setting("mail_tpl_digest_subject", "")); tpl != "" {
		subject = expandMailTemplate(tpl, vars)
	}
	if tpl := strings.TrimSpace(a.setting("mail_tpl_digest_text", "")); tpl != "" {
		text = expandMailTemplate(tpl, vars)
	}
	if tpl := strings.TrimSpace(a.setting("mail_tpl_digest_html", "")); tpl != "" {
		vars["items"] = itemHTML.String()
		htmlBody = expandMailTemplate(tpl, vars)
	}
	return subject, text, htmlBody
}

// expandMailTemplate 替换邮件模板占位符，未知占位符保持原样。
func expandMailTemplate(tpl string, vars map[string]string) string {
	pairs := make([]string, 0, len(vars)*2)
	for k, v := range vars {
		pairs = append(pairs, "{"+k+"}", v)
	}
	return strings.NewReplacer(pairs...).Replace(tpl)
}

// absoluteLink 把站内链接补成绝对地址，邮件客户端需要完整 URL。
func (a *App) absoluteLink(link string) string {
	if link == "" {
		return ""
	}
	if strings.HasPrefix(link, "http://") || strings.HasPrefix(link, "https://") {
		return link
	}
	site := a.SiteSettings()
	if site.URL == "" {
		return link
	}
	return strings.TrimRight(site.URL, "/") + "/" + strings.TrimLeft(link, "/")
}

// deliverMail 走可替换的发送函数，测试里替换成内存收集器。
func (a *App) deliverMail(to, subject, text, htmlBody string) error {
	return a.deliverMailKind(to, subject, text, htmlBody, "notification")
}

// deliverMailKind 发送邮件并记录投递结果，kind 用于区分 digest/test/notification。
func (a *App) deliverMailKind(to, subject, text, htmlBody, kind string) error {
	var err error
	if a.mailSender != nil {
		err = a.mailSender(to, subject, text, htmlBody)
	} else {
		err = a.sendMailParts(to, subject, text, htmlBody)
	}
	if err != nil {
		if !errors.Is(err, errMailDisabled) {
			a.recordMailLog(to, subject, kind, "failed", err.Error())
		}
		return err
	}
	a.recordMailLog(to, subject, kind, "sent", "")
	return nil
}

// recordMailLog 写入投递记录，并按设置顺带清理过期记录。
func (a *App) recordMailLog(to, subject, kind, status, errText string) {
	if a.db == nil {
		return
	}
	if kind == "" {
		kind = "notification"
	}
	entry := MailLog{
		To:      truncateRunes(to, 200),
		Subject: truncateRunes(subject, 300),
		Kind:    kind,
		Status:  status,
		Error:   truncateRunes(errText, 2000),
	}
	if err := a.db.Create(&entry).Error; err != nil {
		logErrorf("记录邮件日志失败: %v", err)
		return
	}
	days := a.settingInt("mail_log_retention_days", 30)
	if days < 1 || days > 365 {
		days = 30
	}
	if entry.ID%20 == 0 {
		a.db.Where("created_at < ?", time.Now().AddDate(0, 0, -days)).Delete(&MailLog{})
	}
}

// sendMail 通过站点配置的 SMTP 服务器发送纯文本邮件。
// 支持 465 端口的隐式 TLS，其余端口使用 smtp.SendMail（服务端通告 STARTTLS 时自动升级）。
func (a *App) sendMail(to, subject, body string) error {
	return a.sendMailParts(to, subject, body, "")
}

// sendMailParts 发送邮件；htmlBody 为空时退回纯文本，非空时用 multipart/alternative。
func (a *App) sendMailParts(to, subject, text, htmlBody string) error {
	site := a.SiteSettings()
	if !site.NotifyEmail || site.SMTPHost == "" || site.SMTPFrom == "" {
		return errMailDisabled
	}
	if strings.TrimSpace(to) == "" {
		return errors.New("收件地址为空")
	}
	msg := buildMailMessage(site.SMTPFrom, to, subject, text)
	if htmlBody != "" {
		msg = buildMailMessageHTML(site.SMTPFrom, to, subject, text, htmlBody)
	}
	return a.sendRawMail(to, msg)
}

// sendRawMail 把已经组装好的 MIME 内容交给 SMTP 服务器。
func (a *App) sendRawMail(to string, msg []byte) error {
	site := a.SiteSettings()
	addr := net.JoinHostPort(site.SMTPHost, strconv.Itoa(site.SMTPPort))
	var auth smtp.Auth
	if site.SMTPUser != "" {
		auth = smtp.PlainAuth("", site.SMTPUser, site.SMTPPass, site.SMTPHost)
	}

	if site.SMTPPort == 465 {
		conn, err := tls.Dial("tcp", addr, &tls.Config{ServerName: site.SMTPHost})
		if err != nil {
			return fmt.Errorf("连接 SMTP 服务器失败: %w", err)
		}
		client, err := smtp.NewClient(conn, site.SMTPHost)
		if err != nil {
			return fmt.Errorf("建立 SMTP 会话失败: %w", err)
		}
		defer client.Close()
		if auth != nil {
			if err := client.Auth(auth); err != nil {
				return fmt.Errorf("SMTP 认证失败: %w", err)
			}
		}
		if err := client.Mail(site.SMTPFrom); err != nil {
			return err
		}
		if err := client.Rcpt(to); err != nil {
			return err
		}
		w, err := client.Data()
		if err != nil {
			return err
		}
		if _, err := w.Write(msg); err != nil {
			return err
		}
		if err := w.Close(); err != nil {
			return err
		}
		return client.Quit()
	}

	if err := smtp.SendMail(addr, auth, site.SMTPFrom, []string{to}, msg); err != nil {
		return fmt.Errorf("发送邮件失败: %w", err)
	}
	return nil
}

// buildMailMessage 组装 RFC 5322 纯文本邮件，主题与正文都用 UTF-8 + base64 编码。
func buildMailMessage(from, to, subject, body string) []byte {
	return buildMailMessageHTML(from, to, subject, body, "")
}

// buildMailMessageHTML 组装邮件；htmlBody 非空时输出 multipart/alternative。
func buildMailMessageHTML(from, to, subject, text, htmlBody string) []byte {
	subject = mime.QEncoding.Encode("utf-8", subject)
	var b strings.Builder
	b.WriteString("From: " + from + "\r\n")
	b.WriteString("To: " + to + "\r\n")
	b.WriteString("Subject: " + subject + "\r\n")
	b.WriteString("Date: " + time.Now().Format(time.RFC1123Z) + "\r\n")
	b.WriteString("Message-ID: <" + randomHex(16) + "@" + mailIDDomain(from) + ">\r\n")
	b.WriteString("MIME-Version: 1.0\r\n")

	if htmlBody == "" {
		b.WriteString("Content-Type: text/plain; charset=UTF-8\r\n")
		b.WriteString("Content-Transfer-Encoding: base64\r\n")
		b.WriteString("\r\n")
		writeBase64Lines(&b, text)
		return []byte(b.String())
	}

	boundary := "gocms-" + randomHex(12)
	b.WriteString("Content-Type: multipart/alternative; boundary=\"" + boundary + "\"\r\n")
	b.WriteString("\r\n")
	b.WriteString("--" + boundary + "\r\n")
	b.WriteString("Content-Type: text/plain; charset=UTF-8\r\n")
	b.WriteString("Content-Transfer-Encoding: base64\r\n")
	b.WriteString("\r\n")
	writeBase64Lines(&b, text)
	b.WriteString("\r\n--" + boundary + "\r\n")
	b.WriteString("Content-Type: text/html; charset=UTF-8\r\n")
	b.WriteString("Content-Transfer-Encoding: base64\r\n")
	b.WriteString("\r\n")
	writeBase64Lines(&b, htmlBody)
	b.WriteString("\r\n--" + boundary + "--\r\n")
	return []byte(b.String())
}

// writeBase64Lines 按 76 字符折行写入 base64 正文，符合 SMTP 行长度限制。
func writeBase64Lines(b *strings.Builder, body string) {
	encoded := base64.StdEncoding.EncodeToString([]byte(body))
	for _, chunk := range chunkString(encoded, 76) {
		b.WriteString(chunk + "\r\n")
	}
}

// mailIDDomain 从发件地址里取域名，用于拼 Message-ID；取不到时用 gocms.local。
func mailIDDomain(from string) string {
	if i := strings.LastIndex(from, "@"); i >= 0 && i < len(from)-1 {
		domain := strings.TrimRight(strings.TrimSpace(from[i+1:]), ">")
		if domain != "" && !strings.ContainsAny(domain, " <>\"") {
			return domain
		}
	}
	return "gocms.local"
}

func chunkString(s string, size int) []string {
	var out []string
	for len(s) > size {
		out = append(out, s[:size])
		s = s[size:]
	}
	if s != "" {
		out = append(out, s)
	}
	return out
}

// notifyEmail 在后台异步发送一封邮件（用于测试按钮等即时场景），失败只写日志。
func (a *App) notifyEmail(to, subject, body string) {
	if strings.TrimSpace(to) == "" {
		return
	}
	go func() {
		if err := a.deliverMailKind(to, subject, body, "", "notification"); err != nil && !errors.Is(err, errMailDisabled) {
			logErrorf("通知邮件发送失败: %v", err)
		}
	}()
}

// logErrorf 统一记录后台任务错误，便于在服务日志里排查。
func logErrorf(format string, args ...any) {
	log.Printf(format, args...)
}

// mailQueueSize 返回当前积压的邮件条数，用于测试与排查。
func (a *App) mailQueueSize() int {
	a.mailMu.Lock()
	defer a.mailMu.Unlock()
	total := 0
	for _, items := range a.mailQueue {
		total += len(items)
	}
	return total
}
