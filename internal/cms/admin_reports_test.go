package cms

import (
	"strings"
	"testing"
)

func TestOrdersCSVExport(t *testing.T) {
	app := newTestApp(t)
	p, o := newShopOrder(t, app, OrderPaid, 5, 2)
	_ = p
	var buyer User
	if err := app.db.First(&buyer, o.UserID).Error; err != nil {
		t.Fatal(err)
	}
	c, w := newRecorderContext("GET", "http://example.com/admin/orders/export")
	app.adminOrdersExport(c)
	if w.Code != 200 {
		t.Fatalf("状态码 = %d", w.Code)
	}
	body := w.Body.String()
	if !strings.Contains(body, o.OrderNo) || !strings.Contains(body, buyer.Email) {
		t.Fatalf("CSV 缺少订单或买家邮箱: %s", body)
	}
	if !strings.Contains(w.Header().Get("Content-Disposition"), "orders-") {
		t.Fatalf("下载文件名不正确: %s", w.Header().Get("Content-Disposition"))
	}
}

func TestNormalizeReportStatus(t *testing.T) {
	if got := normalizeReportStatus("all"); got != "all" {
		t.Fatalf("all 被改成 %q", got)
	}
	if got := normalizeReportStatus("bogus"); got != "open" {
		t.Fatalf("非法值应退回 open，实际 %q", got)
	}
}

func TestForumReportsCSVExport(t *testing.T) {
	app := newTestApp(t)
	if err := app.db.Create(&Report{TargetType: "question", TargetID: 9, Reason: "广告", Status: "open"}).Error; err != nil {
		t.Fatal(err)
	}
	c, w := newRecorderContext("GET", "http://example.com/admin/forum/reports/export.csv")
	app.adminForumReportsExport(c)
	if !strings.Contains(w.Body.String(), "广告") {
		t.Fatalf("举报 CSV 缺少内容: %s", w.Body.String())
	}
}

func TestMigrateRejectsNewerSchema(t *testing.T) {
	app := newTestApp(t)
	if err := app.saveSettings(map[string]string{"schema_version": "99"}); err != nil {
		t.Fatal(err)
	}
	if err := app.migrate(); err == nil {
		t.Fatal("更高 schema 版本应拒绝迁移")
	}
}
