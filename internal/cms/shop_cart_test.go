package cms

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"
)

// cartPost 以指定会话提交购物车表单，并自动带上 CSRF 令牌。
func cartPost(t *testing.T, a *App, path, session string, form url.Values, extras ...*http.Cookie) (*httptest.ResponseRecorder, []*http.Cookie) {
	t.Helper()
	csrfRec := httptest.NewRecorder()
	a.router.ServeHTTP(csrfRec, httptest.NewRequest(http.MethodGet, "/", nil))
	csrf := csrfCookieFrom(csrfRec)
	if csrf == "" {
		t.Fatal("前台页面应下发 CSRF cookie")
	}
	form.Set("_csrf", csrf)
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.AddCookie(&http.Cookie{Name: csrfCookie, Value: csrf})
	if session != "" {
		req.AddCookie(&http.Cookie{Name: sessionCookie, Value: session})
	}
	for _, extra := range extras {
		req.AddCookie(extra)
	}
	w := httptest.NewRecorder()
	a.router.ServeHTTP(w, req)
	return w, w.Result().Cookies()
}

// guestCartCookie 把访客令牌包装成请求 Cookie。
func guestCartCookie(token string) *http.Cookie {
	return &http.Cookie{Name: cartCookie, Value: token}
}

// cartCookieValue 从响应里取出 cms_cart 令牌。
func cartCookieValue(cookies []*http.Cookie) string {
	for _, c := range cookies {
		if c.Name == cartCookie && c.Value != "" {
			return c.Value
		}
	}
	return ""
}

// getCartWithCookies 带访客购物车 Cookie 查看购物车。
func getCartWithCookies(t *testing.T, a *App, token string, cookies []*http.Cookie) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, "/cart", nil)
	for _, c := range cookies {
		req.AddCookie(c)
	}
	if token != "" {
		req.AddCookie(&http.Cookie{Name: cartCookie, Value: token})
	}
	w := httptest.NewRecorder()
	a.router.ServeHTTP(w, req)
	return w
}

func newCartProduct(t *testing.T, a *App, title string, price int64, stock int) Product {
	t.Helper()
	p := Product{
		Title:  title,
		Slug:   "cart-" + randomHex(5),
		Price:  price,
		Stock:  stock,
		Status: ProductPublish,
		Kind:   ProductPhysical,
	}
	if err := a.db.Create(&p).Error; err != nil {
		t.Fatalf("创建商品失败: %v", err)
	}
	return p
}

func TestGuestCartAddUpdateRemove(t *testing.T) {
	a := newTestApp(t)
	setupShopRouter(t, a)
	p := newCartProduct(t, a, "访客商品", 1000, 10)

	w, cookies := cartPost(t, a, "/cart/add", "", url.Values{"slug": {p.Slug}, "quantity": {"2"}})
	if w.Code != http.StatusFound {
		t.Fatalf("加入购物车应 302，实际 %d", w.Code)
	}
	token := cartCookieValue(cookies)
	if token == "" {
		t.Fatal("访客加购应下发 cms_cart Cookie")
	}
	var item CartItem
	if err := a.db.Where("user_id = 0 AND token = ?", token).First(&item).Error; err != nil {
		t.Fatalf("访客购物车条目未落库: %v", err)
	}
	if item.Quantity != 2 || item.ProductID != p.ID {
		t.Fatalf("购物车条目 = %+v", item)
	}

	// 再加一次同款应累加数量，而不是新增一行。
	_, _ = cartPost(t, a, "/cart/add", "", url.Values{"slug": {p.Slug}, "quantity": {"1"}}, guestCartCookie(token))
	var count int64
	a.db.Model(&CartItem{}).Where("user_id = 0 AND token = ?", token).Count(&count)
	if count != 1 {
		t.Fatalf("同款商品应合并为一行，实际 %d 行", count)
	}
	a.db.First(&item, item.ID)
	if item.Quantity != 3 {
		t.Fatalf("累加后数量 = %d, want 3", item.Quantity)
	}

	w, _ = cartPost(t, a, "/cart/update", "", url.Values{"id": {strconv.Itoa(int(item.ID))}, "quantity": {"5"}}, guestCartCookie(token))
	if w.Code != http.StatusFound {
		t.Fatalf("改数量应 302，实际 %d", w.Code)
	}
	a.db.First(&item, item.ID)
	if item.Quantity != 5 {
		t.Fatalf("改数量后 = %d, want 5", item.Quantity)
	}

	if w := getCartWithCookies(t, a, token, nil); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), p.Title) {
		t.Fatalf("购物车页应展示商品: %d", w.Code)
	}

	_, _ = cartPost(t, a, "/cart/remove", "", url.Values{"id": {strconv.Itoa(int(item.ID))}}, guestCartCookie(token))
	a.db.Model(&CartItem{}).Where("user_id = 0 AND token = ?", token).Count(&count)
	if count != 0 {
		t.Fatalf("删除后应剩 0 行，实际 %d", count)
	}
}

func TestCartAddCapsAtStock(t *testing.T) {
	a := newTestApp(t)
	setupShopRouter(t, a)
	p := newCartProduct(t, a, "库存两件", 1000, 2)

	w, cookies := cartPost(t, a, "/cart/add", "", url.Values{"slug": {p.Slug}, "quantity": {"9"}})
	if w.Code != http.StatusFound {
		t.Fatalf("加购应 302，实际 %d", w.Code)
	}
	token := cartCookieValue(cookies)
	var item CartItem
	if err := a.db.Where("user_id = 0 AND token = ?", token).First(&item).Error; err != nil {
		t.Fatal(err)
	}
	if item.Quantity != 2 {
		t.Fatalf("加购数量应按库存封顶为 2，实际 %d", item.Quantity)
	}
}

func TestCartCheckoutMultiItemDeductsStock(t *testing.T) {
	a := newTestApp(t)
	setupShopRouter(t, a)
	buyer, token := newBuyerSession(t, a)
	p1 := newCartProduct(t, a, "商品甲", 1000, 5)
	p2 := newCartProduct(t, a, "商品乙", 2500, 4)

	_, _ = cartPost(t, a, "/cart/add", token, url.Values{"slug": {p1.Slug}, "quantity": {"2"}})
	_, _ = cartPost(t, a, "/cart/add", token, url.Values{"slug": {p2.Slug}, "quantity": {"1"}})

	w, _ := cartPost(t, a, "/cart/checkout", token, url.Values{
		"contact": {"测试买家"}, "phone": {"13800000000"}, "address": {"上海市测试路 1 号"},
	})
	if w.Code != http.StatusFound {
		t.Fatalf("结算应 302，实际 %d", w.Code)
	}
	var order Order
	if err := a.db.Preload("Items").Where("user_id = ?", buyer.ID).First(&order).Error; err != nil {
		t.Fatalf("订单未创建: %v", err)
	}
	if len(order.Items) != 2 {
		t.Fatalf("订单明细 = %d 行, want 2", len(order.Items))
	}
	if order.GoodsAmount() != 4500 || order.Total != 4500 {
		t.Fatalf("订单金额 = %d, total = %d, want 4500", order.GoodsAmount(), order.Total)
	}
	if got := reloadProductStock(t, a, p1.ID); got != 3 {
		t.Fatalf("商品甲库存 = %d, want 3", got)
	}
	if got := reloadProductStock(t, a, p2.ID); got != 3 {
		t.Fatalf("商品乙库存 = %d, want 3", got)
	}
	var left int64
	a.db.Model(&CartItem{}).Where("user_id = ?", buyer.ID).Count(&left)
	if left != 0 {
		t.Fatalf("结算后购物车应清空，实际 %d 行", left)
	}
}

func TestCartCheckoutRollsBackWhenStockShort(t *testing.T) {
	a := newTestApp(t)
	setupShopRouter(t, a)
	_, token := newBuyerSession(t, a)
	p1 := newCartProduct(t, a, "足量商品", 1000, 5)
	p2 := newCartProduct(t, a, "不足商品", 1000, 5)

	_, _ = cartPost(t, a, "/cart/add", token, url.Values{"slug": {p1.Slug}, "quantity": {"1"}})
	_, _ = cartPost(t, a, "/cart/add", token, url.Values{"slug": {p2.Slug}, "quantity": {"1"}})
	// 加购之后库存被别处买走，结算时第二行必然失败。
	if err := a.db.Model(&Product{}).Where("id = ?", p2.ID).Update("stock", 0).Error; err != nil {
		t.Fatal(err)
	}

	w, _ := cartPost(t, a, "/cart/checkout", token, url.Values{
		"contact": {"测试买家"}, "phone": {"13800000000"}, "address": {"上海市测试路 1 号"},
	})
	if w.Code != http.StatusFound {
		t.Fatalf("库存不足也应回到购物车，实际 %d", w.Code)
	}
	var count int64
	a.db.Model(&Order{}).Count(&count)
	if count != 0 {
		t.Fatalf("库存不足不应生成订单，实际 %d 条", count)
	}
	if got := reloadProductStock(t, a, p1.ID); got != 5 {
		t.Fatalf("整单回滚后商品甲库存 = %d, want 5", got)
	}
	a.db.Model(&CartItem{}).Count(&count)
	if count != 2 {
		t.Fatalf("失败后购物车应保留 2 行，实际 %d", count)
	}
}

func TestCreateOrderAppliesShippingAndCoupon(t *testing.T) {
	a := newTestApp(t)
	setupShopRouter(t, a)
	if err := a.saveSettings(map[string]string{
		"shop_shipping_fee":  "500",
		"shop_free_shipping": "0",
	}); err != nil {
		t.Fatal(err)
	}
	buyer, _ := newBuyerSession(t, a)
	if err := a.db.Create(&Coupon{Code: "CART10", Kind: CouponAmount, Value: 1000, Enabled: true}).Error; err != nil {
		t.Fatal(err)
	}
	p1 := newCartProduct(t, a, "叠加甲", 1000, 5)
	p2 := newCartProduct(t, a, "叠加乙", 2000, 5)

	order, err := a.createOrder(orderInput{
		UserID: buyer.ID,
		Lines: []orderLineInput{
			{ProductID: p1.ID, Quantity: 2},
			{ProductID: p2.ID, Quantity: 1},
		},
		Contact: "测试买家", Phone: "13800000000", Address: "上海市测试路 1 号",
		CouponCode: "CART10",
	}, a.SiteSettings())
	if err != nil {
		t.Fatalf("下单失败: %v", err)
	}
	if order.GoodsAmount() != 4000 {
		t.Fatalf("商品金额 = %d, want 4000", order.GoodsAmount())
	}
	if order.ShippingFee != 500 {
		t.Fatalf("运费 = %d, want 500", order.ShippingFee)
	}
	if order.Discount != 1000 {
		t.Fatalf("优惠 = %d, want 1000", order.Discount)
	}
	if order.Total != 3500 {
		t.Fatalf("实付 = %d, want 4000+500-1000=3500", order.Total)
	}
}

func TestCompletePayIdempotentForMultiItemOrder(t *testing.T) {
	a := newTestApp(t)
	setupShopRouter(t, a)
	buyer, _ := newBuyerSession(t, a)
	p1 := newCartProduct(t, a, "支付甲", 1000, 5)
	p2 := newCartProduct(t, a, "支付乙", 2000, 5)

	order, err := a.createOrder(orderInput{
		UserID:  buyer.ID,
		Lines:   []orderLineInput{{ProductID: p1.ID, Quantity: 1}, {ProductID: p2.ID, Quantity: 1}},
		Contact: "测试买家", Phone: "13800000000", Address: "上海市测试路 1 号",
	}, a.SiteSettings())
	if err != nil {
		t.Fatal(err)
	}

	paid, err := a.completePay("epay", order.OrderNo, "trade-1", PayChannelWxpay, "30.00")
	if err != nil || !paid {
		t.Fatalf("首次回调应成功: paid=%v err=%v", paid, err)
	}
	paid, err = a.completePay("epay", order.OrderNo, "trade-1", PayChannelWxpay, "30.00")
	if err != nil || paid {
		t.Fatalf("重复回调应幂等返回 false: paid=%v err=%v", paid, err)
	}
	var got Order
	a.db.Where("order_no = ?", order.OrderNo).First(&got)
	if got.Status != OrderPaid {
		t.Fatalf("订单状态 = %s, want paid", got.Status)
	}
	if got.TradeNo != "trade-1" {
		t.Fatalf("交易号 = %s", got.TradeNo)
	}
}

func TestTransitionOrderRefundRestoresPerItemStock(t *testing.T) {
	a := newTestApp(t)
	setupShopRouter(t, a)
	buyer, _ := newBuyerSession(t, a)
	p1 := newCartProduct(t, a, "退款甲", 1000, 5)
	p2 := newCartProduct(t, a, "退款乙", 2000, 5)

	order, err := a.createOrder(orderInput{
		UserID:  buyer.ID,
		Lines:   []orderLineInput{{ProductID: p1.ID, Quantity: 2}, {ProductID: p2.ID, Quantity: 1}},
		Contact: "测试买家", Phone: "13800000000", Address: "上海市测试路 1 号",
	}, a.SiteSettings())
	if err != nil {
		t.Fatal(err)
	}
	if err := a.db.Model(&Order{}).Where("id = ?", order.ID).Update("status", OrderPaid).Error; err != nil {
		t.Fatal(err)
	}
	order.Status = OrderPaid

	if err := a.transitionOrder(order, OrderRefunded, "", "原路退回", 0, "admin", false); err != nil {
		t.Fatalf("退款失败: %v", err)
	}
	if got := reloadProductStock(t, a, p1.ID); got != 5 {
		t.Fatalf("商品甲库存 = %d, want 5（退回 2 件）", got)
	}
	if got := reloadProductStock(t, a, p2.ID); got != 5 {
		t.Fatalf("商品乙库存 = %d, want 5（退回 1 件）", got)
	}
	if !order.StockRestored {
		t.Fatal("退款后应标记库存已回补")
	}
	// 重复退款不能再加库存。
	if err := a.transitionOrder(order, OrderRefunded, "", "再退一次", 0, "admin", false); err == nil {
		t.Fatal("重复退款应被拒绝")
	}
	if got := reloadProductStock(t, a, p1.ID); got != 5 {
		t.Fatalf("重复退款后商品甲库存 = %d, want 5", got)
	}
}

func TestBackfillOrderItemsIdempotent(t *testing.T) {
	a := newTestApp(t)
	p, o := newShopOrder(t, a, OrderPaid, 5, 2)

	if err := a.backfillOrderItems(); err != nil {
		t.Fatalf("回填失败: %v", err)
	}
	if err := a.backfillOrderItems(); err != nil {
		t.Fatalf("重复回填失败: %v", err)
	}
	var items []OrderItem
	if err := a.db.Where("order_id = ?", o.ID).Find(&items).Error; err != nil {
		t.Fatal(err)
	}
	if len(items) != 1 {
		t.Fatalf("回填应只有 1 行，实际 %d 行", len(items))
	}
	if items[0].ProductID != p.ID || items[0].Quantity != 2 || items[0].UnitPrice != p.Price {
		t.Fatalf("回填内容 = %+v", items[0])
	}
	if items[0].Subtotal != p.Price*2 {
		t.Fatalf("回填小计 = %d, want %d", items[0].Subtotal, p.Price*2)
	}
}

func TestAdminOrdersCSVMultiItem(t *testing.T) {
	a := newTestApp(t)
	setupShopRouter(t, a)
	buyer, _ := newBuyerSession(t, a)
	p1 := newCartProduct(t, a, "导出甲", 1000, 5)
	p2 := newCartProduct(t, a, "导出乙", 2500, 5)

	order, err := a.createOrder(orderInput{
		UserID:  buyer.ID,
		Lines:   []orderLineInput{{ProductID: p1.ID, Quantity: 2}, {ProductID: p2.ID, Quantity: 1}},
		Contact: "测试买家", Phone: "13800000000", Address: "上海市测试路 1 号",
	}, a.SiteSettings())
	if err != nil {
		t.Fatal(err)
	}

	w := adminGetAs(t, a, "/admin/orders/export")
	if w.Code != http.StatusOK {
		t.Fatalf("导出应 200，实际 %d", w.Code)
	}
	body := w.Body.String()
	if !strings.Contains(body, p1.Title) || !strings.Contains(body, p2.Title) {
		t.Fatalf("CSV 应包含两件商品: %s", body)
	}
	if strings.Count(body, order.OrderNo) != 2 {
		t.Fatalf("多商品订单应导出两行: %s", body)
	}
	if !strings.Contains(body, "行小计(元)") {
		t.Fatalf("CSV 应包含行小计列: %s", body)
	}
}

func TestMergeGuestCartOnLogin(t *testing.T) {
	a := newTestApp(t)
	setupShopRouter(t, a)
	p := newCartProduct(t, a, "合并商品", 1000, 10)
	buyer, _ := newBuyerSession(t, a)

	// 访客先加两件。
	_, cookies := cartPost(t, a, "/cart/add", "", url.Values{"slug": {p.Slug}, "quantity": {"2"}})
	token := cartCookieValue(cookies)
	if token == "" {
		t.Fatal("访客加购应拿到购物车令牌")
	}

	// 模拟登录成功后的合并：同一个 Cookie 里既有访客车，也有新会话。
	c, _ := newRecorderContext("GET", "http://example.com/community")
	c.Request.AddCookie(&http.Cookie{Name: cartCookie, Value: token})
	a.mergeGuestCart(c, buyer.ID)

	var items []CartItem
	a.db.Where("user_id = ?", buyer.ID).Find(&items)
	if len(items) != 1 || items[0].Quantity != 2 {
		t.Fatalf("合并后用户购物车 = %+v", items)
	}
	var guest int64
	a.db.Model(&CartItem{}).Where("user_id = 0 AND token = ?", token).Count(&guest)
	if guest != 0 {
		t.Fatalf("合并后访客条目应清空，实际 %d 行", guest)
	}
}

func TestBuyNowCreatesOrderItem(t *testing.T) {
	a := newTestApp(t)
	setupShopRouter(t, a)
	_, token := newBuyerSession(t, a)
	p := newCartProduct(t, a, "立即购买", 1500, 5)

	w := postShopOrder(t, a, p.Slug, token, url.Values{
		"quantity": {"2"}, "contact": {"测试买家"}, "phone": {"13800000000"}, "address": {"上海市测试路 1 号"},
	})
	if w.Code != http.StatusFound {
		t.Fatalf("立即购买应 302，实际 %d", w.Code)
	}
	var order Order
	if err := a.db.Preload("Items").Order("id desc").First(&order).Error; err != nil {
		t.Fatal(err)
	}
	if len(order.Items) != 1 || order.Items[0].Quantity != 2 {
		t.Fatalf("立即购买应生成 1 行明细: %+v", order.Items)
	}
	if order.Items[0].Subtotal != 3000 || order.Total != 3000 {
		t.Fatalf("金额 = %d / total = %d", order.Items[0].Subtotal, order.Total)
	}
	if got := reloadProductStock(t, a, p.ID); got != 3 {
		t.Fatalf("库存 = %d, want 3", got)
	}
}

// 确保测试里的时间字段不会因为零值导致回填异常。
func TestOrderItemCreatedAtNotZero(t *testing.T) {
	a := newTestApp(t)
	setupShopRouter(t, a)
	buyer, _ := newBuyerSession(t, a)
	p := newCartProduct(t, a, "时间商品", 1000, 5)
	order, err := a.createOrder(orderInput{
		UserID: buyer.ID, Lines: []orderLineInput{{ProductID: p.ID, Quantity: 1}},
		Contact: "测试买家", Phone: "13800000000", Address: "上海市测试路 1 号",
	}, a.SiteSettings())
	if err != nil {
		t.Fatal(err)
	}
	if len(order.Items) != 1 || order.Items[0].CreatedAt.IsZero() || order.Items[0].CreatedAt.Before(time.Now().Add(-time.Minute)) {
		t.Fatalf("明细创建时间异常: %+v", order.Items)
	}
}
