package cms

import (
	"strconv"
	"strings"
	"testing"
	"time"
)

// TestOrdersExportRespectsFilters 验证导出 CSV 会带上状态、关键词与日期筛选。
func TestOrdersExportRespectsFilters(t *testing.T) {
	a := newTestApp(t)

	_, recent := newShopOrder(t, a, OrderPaid, 5, 1)
	recent.OrderNo = "EXP-RECENT"
	recent.Contact = "张三"
	if err := a.db.Save(&recent).Error; err != nil {
		t.Fatal(err)
	}

	_, old := newShopOrder(t, a, OrderPaid, 5, 1)
	old.OrderNo = "EXP-OLD"
	old.CreatedAt = time.Now().AddDate(0, 0, -30)
	if err := a.db.Save(&old).Error; err != nil {
		t.Fatal(err)
	}

	_, pending := newShopOrder(t, a, OrderPending, 5, 1)
	pending.OrderNo = "EXP-PENDING"
	if err := a.db.Save(&pending).Error; err != nil {
		t.Fatal(err)
	}

	export := func(query string) string {
		c, w := newRecorderContext("GET", "http://example.com/admin/orders/export"+query)
		a.adminOrdersExport(c)
		if w.Code != 200 {
			t.Fatalf("导出 %s 状态码 = %d", query, w.Code)
		}
		return w.Body.String()
	}

	body := export("?q=EXP-RECENT")
	if !strings.Contains(body, "EXP-RECENT") || strings.Contains(body, "EXP-OLD") || strings.Contains(body, "EXP-PENDING") {
		t.Fatalf("关键词筛选不正确: %q", body)
	}

	since := time.Now().AddDate(0, 0, -7).Format("2006-01-02")
	body = export("?from=" + since)
	if !strings.Contains(body, "EXP-RECENT") || strings.Contains(body, "EXP-OLD") {
		t.Fatalf("日期筛选不正确: %q", body)
	}

	body = export("?status=" + OrderPending)
	if !strings.Contains(body, "EXP-PENDING") || strings.Contains(body, "EXP-RECENT") {
		t.Fatalf("状态筛选不正确: %q", body)
	}
}

// TestAdminOrderInvoiceRenders 验证收据页渲染商品、金额与打印入口。
func TestAdminOrderInvoiceRenders(t *testing.T) {
	a := newTestApp(t)
	setupAdminRouter(t, a)

	_, o := newShopOrder(t, a, OrderPaid, 5, 2)
	o.Contact = "李四"
	o.Phone = "13800000000"
	if err := a.db.Save(&o).Error; err != nil {
		t.Fatal(err)
	}

	w := adminGetAs(t, a, "/admin/orders/"+strconv.FormatUint(uint64(o.ID), 10)+"/invoice")
	if w.Code != 200 {
		t.Fatalf("状态码 = %d", w.Code)
	}
	body := w.Body.String()
	for _, want := range []string{"订单收据", "收据编号", o.OrderNo, "打印", "实付合计", "李四"} {
		if !strings.Contains(body, want) {
			t.Fatalf("收据页缺少 %q", want)
		}
	}
}
