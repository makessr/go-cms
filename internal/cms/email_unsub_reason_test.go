package cms

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
)

// setupUnsubApp 准备真实模板与路由，退订页与接口都走完整中间件（含 CSRF）。
func setupUnsubApp(t *testing.T) *App {
	t.Helper()
	a := newTestApp(t)
	chdirModuleRoot(t)
	if err := a.loadTemplates(); err != nil {
		t.Fatalf("加载模板失败: %v", err)
	}
	gin.SetMode(gin.TestMode)
	a.router = a.buildRouter()
	return a
}

// getUnsubscribePage 打开退订页并返回响应。
func getUnsubscribePage(t *testing.T, a *App, token string) *httptest.ResponseRecorder {
	t.Helper()
	w := httptest.NewRecorder()
	a.router.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/unsubscribe?token="+url.QueryEscape(token), nil))
	return w
}

// postUnsubscribe 从退订页取 CSRF 后提交退订表单。
func postUnsubscribe(t *testing.T, a *App, token string, form url.Values) *httptest.ResponseRecorder {
	t.Helper()
	page := getUnsubscribePage(t, a, token)
	csrf := csrfCookieFrom(page)
	if csrf == "" {
		t.Fatal("退订页应下发 CSRF cookie")
	}
	form.Set("_csrf", csrf)
	form.Set("token", token)
	req := httptest.NewRequest(http.MethodPost, "/unsubscribe", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.AddCookie(&http.Cookie{Name: csrfCookie, Value: csrf})
	w := httptest.NewRecorder()
	a.router.ServeHTTP(w, req)
	return w
}

// unsubTestUser 建一个已开启邮件提醒、可以退订的成员。
func unsubTestUser(t *testing.T, a *App) User {
	t.Helper()
	u := User{Username: "unsub-" + randomHex(4), Email: randomHex(4) + "@example.com", Role: RoleAuthor}
	if err := a.db.Create(&u).Error; err != nil {
		t.Fatalf("创建用户失败: %v", err)
	}
	if err := a.saveNotificationPrefs(u.ID, notificationPrefs{Answer: true, Email: true}); err != nil {
		t.Fatalf("保存通知偏好失败: %v", err)
	}
	return u
}

func TestUnsubscribePageShowsReasonOptions(t *testing.T) {
	a := setupUnsubApp(t)
	u := unsubTestUser(t, a)

	w := getUnsubscribePage(t, a, a.unsubscribeToken(u.ID))
	if w.Code != http.StatusOK {
		t.Fatalf("退订页状态 = %d", w.Code)
	}
	body := w.Body.String()
	for _, want := range []string{
		`name="reason"`, `name="detail"`, `maxlength="100"`,
		"太频繁", "内容不相关", "不再需要", "其他", "不告知",
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("退订页缺少 %q: %s", want, truncateRunes(body, 300))
		}
	}
}

func TestUnsubscribeSubmitRecordsReason(t *testing.T) {
	a := setupUnsubApp(t)
	u := unsubTestUser(t, a)

	w := postUnsubscribe(t, a, a.unsubscribeToken(u.ID), url.Values{
		"reason": {"too_frequent"},
		"detail": {"这条说明不应保存"},
	})
	if w.Code != http.StatusFound {
		t.Fatalf("提交退订应 302，实际 %d：%s", w.Code, truncateRunes(w.Body.String(), 200))
	}
	var row EmailUnsubscribe
	if err := a.db.Where("user_id = ?", u.ID).First(&row).Error; err != nil {
		t.Fatalf("应写入退订原因记录: %v", err)
	}
	if row.Reason != unsubReasonTooFrequent {
		t.Fatalf("原因 = %q", row.Reason)
	}
	if row.Detail != "" {
		t.Fatalf("非「其他」不应保存补充说明，实际 %q", row.Detail)
	}
	if a.notificationPrefs(u.ID).Email {
		t.Fatal("提交后应关闭邮件提醒")
	}
}

func TestUnsubscribeOtherReasonTruncatesDetail(t *testing.T) {
	a := setupUnsubApp(t)
	u := unsubTestUser(t, a)
	detail := strings.Repeat("长", 120)

	w := postUnsubscribe(t, a, a.unsubscribeToken(u.ID), url.Values{
		"reason": {"other"},
		"detail": {detail},
	})
	if w.Code != http.StatusFound {
		t.Fatalf("提交退订应 302，实际 %d", w.Code)
	}
	var row EmailUnsubscribe
	if err := a.db.Where("user_id = ?", u.ID).First(&row).Error; err != nil {
		t.Fatalf("应写入退订原因记录: %v", err)
	}
	if row.Reason != unsubReasonOther {
		t.Fatalf("原因 = %q", row.Reason)
	}
	if want := strings.Repeat("长", 100); row.Detail != want {
		t.Fatalf("补充说明应截断到 100 字，实际 %d 字", len([]rune(row.Detail)))
	}
}

func TestUnsubscribeSubmitNormalizesUnknownReason(t *testing.T) {
	a := setupUnsubApp(t)
	u := unsubTestUser(t, a)

	w := postUnsubscribe(t, a, a.unsubscribeToken(u.ID), url.Values{
		"reason": {"spam"},
		"detail": {"绕过前端提交的说明"},
	})
	if w.Code != http.StatusFound {
		t.Fatalf("提交退订应 302，实际 %d", w.Code)
	}
	var row EmailUnsubscribe
	if err := a.db.Where("user_id = ?", u.ID).First(&row).Error; err != nil {
		t.Fatalf("应写入退订原因记录: %v", err)
	}
	if row.Reason != unsubReasonNone || row.Detail != "" {
		t.Fatalf("非法原因应按「不告知」保存，实际 %+v", row)
	}
}

func TestRecordEmailUnsubscribeUpsertsLatestReason(t *testing.T) {
	a := newTestApp(t)
	u := User{Username: "upsert", Email: "upsert@example.com", Role: RoleMember}
	if err := a.db.Create(&u).Error; err != nil {
		t.Fatal(err)
	}
	if err := a.recordEmailUnsubscribe(u.ID, unsubReasonIrrelevant, ""); err != nil {
		t.Fatal(err)
	}
	if err := a.recordEmailUnsubscribe(u.ID, unsubReasonOther, "内容太杂"); err != nil {
		t.Fatal(err)
	}
	var rows []EmailUnsubscribe
	if err := a.db.Find(&rows).Error; err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 {
		t.Fatalf("同一成员只应保留一条记录，实际 %d 条", len(rows))
	}
	if rows[0].Reason != unsubReasonOther || rows[0].Detail != "内容太杂" {
		t.Fatalf("应覆盖为最新原因，实际 %+v", rows[0])
	}
}

func TestUnsubscribeBackfillReasons(t *testing.T) {
	a := newTestApp(t)
	off := User{Username: "off", Email: "off@example.com", Role: RoleMember}
	on := User{Username: "on", Email: "on@example.com", Role: RoleMember}
	for _, u := range []*User{&off, &on} {
		if err := a.db.Create(u).Error; err != nil {
			t.Fatal(err)
		}
	}
	if err := a.db.Create(&NotificationPreference{UserID: off.ID, Email: false}).Error; err != nil {
		t.Fatal(err)
	}
	if err := a.db.Create(&NotificationPreference{UserID: on.ID, Email: true}).Error; err != nil {
		t.Fatal(err)
	}

	if err := a.backfillEmailUnsubscribeReasons(); err != nil {
		t.Fatalf("回填失败: %v", err)
	}
	var row EmailUnsubscribe
	if err := a.db.Where("user_id = ?", off.ID).First(&row).Error; err != nil {
		t.Fatalf("已关闭邮件的成员应回填一条记录: %v", err)
	}
	if row.Reason != unsubReasonNone || row.Detail != "" {
		t.Fatalf("回填记录应为空原因，实际 %+v", row)
	}
	var onCount int64
	if err := a.db.Model(&EmailUnsubscribe{}).Where("user_id = ?", on.ID).Count(&onCount).Error; err != nil {
		t.Fatal(err)
	}
	if onCount != 0 {
		t.Fatalf("仍开启邮件的成员不应回填，实际 %d 条", onCount)
	}

	// 已有原因不能被回填覆盖，且重复执行保持幂等。
	if err := a.recordEmailUnsubscribe(off.ID, unsubReasonTooFrequent, ""); err != nil {
		t.Fatal(err)
	}
	if err := a.backfillEmailUnsubscribeReasons(); err != nil {
		t.Fatalf("重复回填失败: %v", err)
	}
	if err := a.db.Where("user_id = ?", off.ID).First(&row).Error; err != nil {
		t.Fatal(err)
	}
	if row.Reason != unsubReasonTooFrequent {
		t.Fatalf("回填不应覆盖已有原因，实际 %q", row.Reason)
	}
	var total int64
	if err := a.db.Model(&EmailUnsubscribe{}).Count(&total).Error; err != nil {
		t.Fatal(err)
	}
	if total != 1 {
		t.Fatalf("重复回填不应新增记录，实际 %d 条", total)
	}
}
