package cms

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
)

func ptrTime(t time.Time) *time.Time { return &t }

func newRecorderContext(method, target string) (*gin.Context, *httptest.ResponseRecorder) {
	gin.SetMode(gin.TestMode)
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = httptest.NewRequest(method, target, nil)
	c.Request.Host = "example.com"
	return c, w
}

func TestSitemapHonorsSettingsAndNoIndex(t *testing.T) {
	app := newTestApp(t)
	var admin User
	if err := app.db.Where("username = ?", "admin").First(&admin).Error; err != nil {
		t.Fatal(err)
	}
	visible := Post{Title: "可见文章", Slug: "visible", Type: TypePost, Status: StatusPublish, Content: "x", AuthorID: admin.ID, PublishedAt: ptrTime(time.Now())}
	hidden := Post{Title: "隐藏文章", Slug: "hidden-noindex", Type: TypePost, Status: StatusPublish, Content: "x", AuthorID: admin.ID, NoIndex: true, PublishedAt: ptrTime(time.Now())}
	if err := app.db.Create(&visible).Error; err != nil {
		t.Fatal(err)
	}
	if err := app.db.Create(&hidden).Error; err != nil {
		t.Fatal(err)
	}

	c, w := newRecorderContext("GET", "http://example.com/sitemap.xml")
	app.sitemapXML(c)
	if w.Code != http.StatusOK {
		t.Fatalf("sitemap 状态码 = %d", w.Code)
	}
	body := w.Body.String()
	if !strings.Contains(body, "/archives/visible") {
		t.Fatalf("sitemap 缺少可见文章: %s", body)
	}
	if strings.Contains(body, "hidden-noindex") {
		t.Fatalf("sitemap 不应包含 noindex 文章")
	}
	if w.Header().Get("ETag") == "" {
		t.Fatal("sitemap 应带 ETag")
	}

	if err := app.saveSettings(map[string]string{"seo_sitemap_enabled": "0"}); err != nil {
		t.Fatal(err)
	}
	if got := app.setting("seo_sitemap_enabled", "?"); got != "0" {
		t.Fatalf("设置未保存: %q", got)
	}
	if app.settingBool("seo_sitemap_enabled", true) {
		t.Fatal("settingBool 仍为 true")
	}
	c2, _ := newRecorderContext("GET", "http://example.com/sitemap.xml")
	app.sitemapXML(c2)
	if c2.Writer.Status() != http.StatusNotFound {
		t.Fatalf("关闭后状态码 = %d，期望 404", c2.Writer.Status())
	}
}

func TestRobotsAdminSwitch(t *testing.T) {
	app := newTestApp(t)
	app.saveSettings(map[string]string{"seo_robots_admin": "1"})
	c, w := newRecorderContext("GET", "http://example.com/robots.txt")
	app.robotsTXT(c)
	if !strings.Contains(w.Body.String(), "Disallow: /admin") {
		t.Fatalf("robots 应禁止后台: %s", w.Body.String())
	}

	app.saveSettings(map[string]string{"seo_robots_admin": "0"})
	c2, w2 := newRecorderContext("GET", "http://example.com/robots.txt")
	app.robotsTXT(c2)
	if strings.Contains(w2.Body.String(), "Disallow: /admin") {
		t.Fatalf("关闭后不应禁止后台: %s", w2.Body.String())
	}
}

func TestDigestMailTemplateAndLog(t *testing.T) {
	app := newTestApp(t)
	app.saveSettings(map[string]string{
		"mail_tpl_digest_subject": "{site} 有 {count} 条新消息",
		"mail_tpl_digest_text":    "你好 {name}：\n{items}\n退订：{unsubscribe}",
	})
	u := User{Username: "alice", DisplayName: "爱丽丝", Email: "alice@example.com", PasswordHash: "x"}
	if err := app.db.Create(&u).Error; err != nil {
		t.Fatal(err)
	}
	subject, text, _ := app.buildDigestMail(&u, []mailItem{{Subject: "有人回复了你", Body: "内容", Link: "/p/1"}})
	if subject != app.SiteSettings().Title+" 有 1 条新消息" {
		t.Fatalf("主题模板未生效: %q", subject)
	}
	if !strings.Contains(text, "爱丽丝") || strings.Contains(text, "{name}") || !strings.Contains(text, "有人回复了你") {
		t.Fatalf("正文模板未生效: %q", text)
	}

	var captured string
	app.mailSender = func(to, subject, body, html string) error {
		captured = to + "|" + subject
		return nil
	}
	if err := app.deliverMailKind("bob@example.com", "主题", "正文", "", "test"); err != nil {
		t.Fatal(err)
	}
	if captured == "" {
		t.Fatal("邮件未交给发送器")
	}
	var log MailLog
	if err := app.db.Order("id desc").First(&log).Error; err != nil {
		t.Fatal(err)
	}
	if log.To != "bob@example.com" || log.Status != "sent" || log.Kind != "test" {
		t.Fatalf("投递记录不正确: %+v", log)
	}
}
