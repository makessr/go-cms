package cms

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
)

func TestCanOrderTransition(t *testing.T) {
	cases := []struct {
		from, to string
		want     bool
	}{
		{OrderPending, OrderPaid, true},
		{OrderPending, OrderCanceled, true},
		{OrderPending, OrderShipped, false},
		{OrderPaid, OrderShipped, true},
		{OrderPaid, OrderRefunded, true},
		{OrderPaid, OrderPending, false},
		{OrderPaid, OrderCanceled, false},
		{OrderShipped, OrderDone, true},
		{OrderShipped, OrderRefunded, true},
		{OrderShipped, OrderPaid, false},
		{OrderDone, OrderRefunded, true},
		{OrderDone, OrderShipped, false},
		{OrderCanceled, OrderPaid, false},
		{OrderRefunded, OrderPaid, false},
		{OrderRefunded, OrderRefunded, false},
	}
	for _, tc := range cases {
		if got := canOrderTransition(tc.from, tc.to); got != tc.want {
			t.Errorf("canOrderTransition(%s, %s) = %v, want %v", tc.from, tc.to, got, tc.want)
		}
	}
	if got := orderNextStatuses(OrderRefunded); len(got) != 0 {
		t.Errorf("退款后应当是终态，实际还能改到 %v", got)
	}
}

func newShopOrder(t *testing.T, a *App, status string, stock int, qty int) (Product, Order) {
	t.Helper()
	p := Product{
		Title:  "测试商品",
		Slug:   "test-product-" + randomHex(4),
		Price:  12900,
		Stock:  stock,
		Status: ProductPublish,
		Kind:   ProductPhysical,
	}
	if err := a.db.Create(&p).Error; err != nil {
		t.Fatalf("创建商品失败: %v", err)
	}
	o := Order{
		OrderNo:   newOrderNo() + randomHex(2),
		ProductID: p.ID,
		UserID:    1,
		Title:     p.Title,
		UnitPrice: p.Price,
		Quantity:  qty,
		Total:     p.Price * int64(qty),
		Status:    status,
		Contact:   "测试买家",
		Phone:     "13800000000",
	}
	if status != OrderPending && status != OrderCanceled {
		now := time.Now()
		o.PaidAt = &now
	}
	if err := a.db.Create(&o).Error; err != nil {
		t.Fatalf("创建订单失败: %v", err)
	}
	return p, o
}

func reloadProductStock(t *testing.T, a *App, id uint) int {
	t.Helper()
	var p Product
	if err := a.db.First(&p, id).Error; err != nil {
		t.Fatalf("读取商品失败: %v", err)
	}
	return p.Stock
}

func TestTransitionOrderCancelRestoresStockOnce(t *testing.T) {
	a := newTestApp(t)
	p, o := newShopOrder(t, a, OrderPending, 3, 2)

	if err := a.transitionOrder(&o, OrderCanceled, "", "", 0, "admin", false); err != nil {
		t.Fatalf("取消订单失败: %v", err)
	}
	if got := reloadProductStock(t, a, p.ID); got != 5 {
		t.Fatalf("取消后库存 = %d, want 5", got)
	}
	if !o.StockRestored {
		t.Fatal("取消后应当标记库存已回补")
	}

	// 二次取消不能再加一次库存。
	if err := a.transitionOrder(&o, OrderCanceled, "", "", 0, "admin", false); err == nil {
		t.Fatal("重复取消应当被拒绝")
	}
	if got := reloadProductStock(t, a, p.ID); got != 5 {
		t.Fatalf("重复取消后库存 = %d, want 5", got)
	}
}

func TestTransitionOrderRefundBeforeShipping(t *testing.T) {
	a := newTestApp(t)
	p, o := newShopOrder(t, a, OrderPaid, 3, 2)

	if err := a.transitionOrder(&o, OrderRefunded, "", "   ", 0, "admin", false); err == nil {
		t.Fatal("没有退款说明应当被拒绝")
	}
	if o.Status != OrderPaid {
		t.Fatalf("拒绝后订单状态不应变化: %s", o.Status)
	}

	if err := a.transitionOrder(&o, OrderRefunded, "买家改主意", "微信原路退回，流水 4200001", 0, "admin", false); err != nil {
		t.Fatalf("退款失败: %v", err)
	}
	if o.Status != OrderRefunded || o.RefundFrom != OrderPaid {
		t.Fatalf("退款后状态/来源不对: status=%s from=%s", o.Status, o.RefundFrom)
	}
	if o.RefundedAt == nil || o.RefundAmount != o.Total {
		t.Fatalf("退款记录不完整: at=%v amount=%d total=%d", o.RefundedAt, o.RefundAmount, o.Total)
	}
	if o.RefundNote != "微信原路退回，流水 4200001" || o.RefundedBy != "admin" {
		t.Fatalf("退款说明/操作人不对: %q / %q", o.RefundNote, o.RefundedBy)
	}
	if got := reloadProductStock(t, a, p.ID); got != 5 {
		t.Fatalf("未发货退款应回补库存，实际 = %d, want 5", got)
	}

	// 已退款是终态，不能再改回已付款。
	if err := a.transitionOrder(&o, OrderPaid, "", "", 0, "admin", false); err == nil {
		t.Fatal("已退款订单不应能改回已付款")
	}
}

func TestTransitionOrderRefundAfterShippingNeedsRestockFlag(t *testing.T) {
	a := newTestApp(t)

	// 已发货退款但商品没退回：库存保持不变。
	p1, o1 := newShopOrder(t, a, OrderShipped, 3, 2)
	if err := a.transitionOrder(&o1, OrderRefunded, "", "买家已签收，仅退款", 0, "admin", false); err != nil {
		t.Fatalf("已发货退款失败: %v", err)
	}
	if got := reloadProductStock(t, a, p1.ID); got != 3 {
		t.Fatalf("未退回商品时库存应保持 3，实际 %d", got)
	}
	if o1.StockRestored {
		t.Fatal("未退回商品不应标记库存已回补")
	}

	// 已发货退款且商品退回：库存加回去。
	p2, o2 := newShopOrder(t, a, OrderShipped, 3, 2)
	if err := a.transitionOrder(&o2, OrderRefunded, "", "退货已入库", 0, "admin", true); err != nil {
		t.Fatalf("退货退款失败: %v", err)
	}
	if got := reloadProductStock(t, a, p2.ID); got != 5 {
		t.Fatalf("退货退款后库存 = %d, want 5", got)
	}
	if !o2.StockRestored {
		t.Fatal("退货退款后应标记库存已回补")
	}
}

func TestOrderTimelineKeepsShippedStepAfterRefund(t *testing.T) {
	o := Order{Status: OrderRefunded, RefundFrom: OrderShipped}
	steps := orderTimeline(o)
	if len(steps) != 4 {
		t.Fatalf("进度步数 = %d", len(steps))
	}
	if !steps[1].Done || !steps[2].Done {
		t.Fatalf("发货后退款应保留已付款/已发货进度: %+v", steps)
	}
	if steps[3].Done {
		t.Fatalf("未完成订单退款不应显示已完成: %+v", steps)
	}
}

// adminPost 登录管理员后提交表单，返回响应。
func adminPost(t *testing.T, a *App, path string, form url.Values) *httptest.ResponseRecorder {
	t.Helper()
	u := User{Username: "admin-" + randomHex(3), DisplayName: "Admin", Email: randomHex(3) + "@example.com", Role: RoleAdmin}
	if err := a.db.Create(&u).Error; err != nil {
		t.Fatalf("创建管理员失败: %v", err)
	}
	sess := Session{Token: "admin-session-" + randomHex(8), UserID: u.ID, ExpiresAt: time.Now().Add(time.Hour)}
	if err := a.db.Create(&sess).Error; err != nil {
		t.Fatalf("创建会话失败: %v", err)
	}

	w := httptest.NewRecorder()
	a.router.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/admin/orders", nil))
	csrf := csrfCookieFrom(w)
	if csrf == "" {
		t.Fatal("后台页面应下发 CSRF cookie")
	}
	form.Set("_csrf", csrf)
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.AddCookie(&http.Cookie{Name: "cms_csrf", Value: csrf})
	req.AddCookie(&http.Cookie{Name: sessionCookie, Value: sess.Token})
	w = httptest.NewRecorder()
	a.router.ServeHTTP(w, req)
	return w
}

func TestAdminRefundRequiresConfirm(t *testing.T) {
	a := newTestApp(t)
	chdirModuleRoot(t)
	if err := a.loadTemplates(); err != nil {
		t.Fatalf("加载模板失败: %v", err)
	}
	gin.SetMode(gin.TestMode)
	a.router = a.buildRouter()

	_, o := newShopOrder(t, a, OrderPaid, 3, 1)
	path := "/admin/orders/" + strconv.FormatUint(uint64(o.ID), 10) + "/status"

	form := url.Values{"status": {OrderRefunded}, "refund_note": {"微信原路退回"}}
	w := adminPost(t, a, path, form)
	if w.Code != http.StatusFound {
		t.Fatalf("提交应 302，实际 %d", w.Code)
	}
	var got Order
	if err := a.db.First(&got, o.ID).Error; err != nil {
		t.Fatal(err)
	}
	if got.Status != OrderPaid {
		t.Fatalf("没有勾选确认不应退款，实际状态 %s", got.Status)
	}

	form.Set("refund_confirm", "1")
	adminPost(t, a, path, form)
	if err := a.db.First(&got, o.ID).Error; err != nil {
		t.Fatal(err)
	}
	if got.Status != OrderRefunded {
		t.Fatalf("勾选确认后应退款，实际状态 %s", got.Status)
	}
}

func TestParseRefundAmount(t *testing.T) {
	cases := []struct {
		raw   string
		total int64
		want  int64
	}{
		{"", 1999, 1999},
		{"12.5", 1999, 1250},
		{"¥12.50", 1999, 1250},
		{"0.01", 1999, 1},
		{"19.99", 1999, 1999},
	}
	for _, c := range cases {
		got, err := parseRefundAmount(c.raw, c.total)
		if err != nil || got != c.want {
			t.Fatalf("parseRefundAmount(%q)=%d,%v want %d", c.raw, got, err, c.want)
		}
	}
	if _, err := parseRefundAmount("20", 1999); err == nil {
		t.Fatal("超过订单金额应报错")
	}
	if _, err := parseRefundAmount("0", 1999); err == nil {
		t.Fatal("0 元应报错")
	}
	if _, err := parseRefundAmount("1.234", 1999); err == nil {
		t.Fatal("三位小数应报错")
	}
}

func TestTransitionOrderPartialRefund(t *testing.T) {
	app := newTestApp(t)
	_, o := newShopOrder(t, app, OrderPaid, 5, 1)
	if err := app.transitionOrder(&o, OrderRefunded, "", "只退运费", 800, "admin", false); err != nil {
		t.Fatal(err)
	}
	var got Order
	if err := app.db.First(&got, o.ID).Error; err != nil {
		t.Fatal(err)
	}
	if got.Status != OrderRefunded || got.RefundAmount != 800 || got.Total != 12900 {
		t.Fatalf("部分退款结果不对: status=%s amount=%d", got.Status, got.RefundAmount)
	}
	if got.RefundFrom != OrderPaid {
		t.Fatalf("退款前状态=%s", got.RefundFrom)
	}
}
