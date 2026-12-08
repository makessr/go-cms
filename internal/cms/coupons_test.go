package cms

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

func TestShippingFeeFor(t *testing.T) {
	site := SiteSettings{ShopShippingFee: 500, ShopFreeShipping: 10000}
	cases := []struct {
		goods int64
		want  int64
	}{
		{0, 0},
		{100, 500},
		{6000, 500},
		{9999, 500},
		{10000, 0},
		{20000, 0},
	}
	for _, tc := range cases {
		if got := shippingFeeFor(tc.goods, site); got != tc.want {
			t.Errorf("shippingFeeFor(%d) = %d, want %d", tc.goods, got, tc.want)
		}
	}

	// 未配置运费时不收费；配置了运费但不设免运费门槛时始终收费。
	if got := shippingFeeFor(10000, SiteSettings{}); got != 0 {
		t.Errorf("未配置运费应为 0，实际 %d", got)
	}
	noFree := SiteSettings{ShopShippingFee: 500}
	if got := shippingFeeFor(1000000, noFree); got != 500 {
		t.Errorf("不设门槛时应收 500，实际 %d", got)
	}
}

func TestCouponDiscount(t *testing.T) {
	cases := []struct {
		name   string
		coupon Coupon
		goods  int64
		want   int64
	}{
		{"金额券", Coupon{Kind: CouponAmount, Value: 500}, 12900, 500},
		{"金额券封顶商品金额", Coupon{Kind: CouponAmount, Value: 20000}, 12900, 12900},
		{"百分比券", Coupon{Kind: CouponPercent, Value: 10}, 12900, 1290},
		{"百分比向下取整", Coupon{Kind: CouponPercent, Value: 10}, 101, 10},
		{"百分比全额", Coupon{Kind: CouponPercent, Value: 100}, 999, 999},
		{"商品金额为零", Coupon{Kind: CouponPercent, Value: 50}, 0, 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := couponDiscount(tc.coupon, tc.goods); got != tc.want {
				t.Fatalf("couponDiscount(%+v, %d) = %d, want %d", tc.coupon, tc.goods, got, tc.want)
			}
		})
	}
}

func createTestCoupon(t *testing.T, a *App, cp Coupon) Coupon {
	t.Helper()
	if cp.Code == "" {
		cp.Code = "CP" + strings.ToUpper(randomHex(6))
	}
	if cp.Kind == "" {
		cp.Kind = CouponAmount
	}
	if cp.MaxUses == 0 && cp.Used == 0 {
		// 默认给一个有限次数，避免测试之间互相影响。
		cp.MaxUses = 10
	}
	if err := a.db.Create(&cp).Error; err != nil {
		t.Fatalf("创建优惠券失败: %v", err)
	}
	return cp
}

func TestConsumeCouponRejectsInvalid(t *testing.T) {
	a := newTestApp(t)
	now := time.Now()
	future := now.Add(time.Hour)
	past := now.Add(-time.Hour)

	disabled := createTestCoupon(t, a, Coupon{Code: "DISABLED", Enabled: false})
	notStarted := createTestCoupon(t, a, Coupon{Code: "NOTSTART", Enabled: true, StartsAt: &future})
	expired := createTestCoupon(t, a, Coupon{Code: "EXPIRED", Enabled: true, ExpiresAt: &past})
	minTotal := createTestCoupon(t, a, Coupon{Code: "MIN", Enabled: true, Value: 500, MinTotal: 20000})
	exhausted := createTestCoupon(t, a, Coupon{Code: "USEDUP", Enabled: true, Value: 500, MaxUses: 1, Used: 1})

	cases := []struct {
		name string
		code string
		want string
	}{
		{"不存在", "MISSING", "不存在"},
		{"停用", disabled.Code, "停用"},
		{"未开始", notStarted.Code, "尚未"},
		{"已过期", expired.Code, "过期"},
		{"未达最低金额", minTotal.Code, "未满"},
		{"次数用完", exhausted.Code, "用完"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			_, _, err := consumeCoupon(a.db, tc.code, 12900, now)
			if err == nil {
				t.Fatal("应当拒绝")
			}
			var reject couponReject
			if !errors.As(err, &reject) || !strings.Contains(reject.reason, tc.want) {
				t.Fatalf("拒绝原因 = %v, want 包含 %q", err, tc.want)
			}
		})
	}
}

func TestCouponUsageSerialDoesNotOversell(t *testing.T) {
	a := newTestApp(t)
	cp := createTestCoupon(t, a, Coupon{Code: "ONCE", Enabled: true, Value: 500, MaxUses: 1})

	if _, _, err := consumeCoupon(a.db, cp.Code, 12900, time.Now()); err != nil {
		t.Fatalf("第一次使用失败: %v", err)
	}
	_, _, err := consumeCoupon(a.db, cp.Code, 12900, time.Now())
	if err == nil {
		t.Fatal("第二次使用应当因次数用完被拒绝")
	}
	var got Coupon
	if err := a.db.First(&got, cp.ID).Error; err != nil {
		t.Fatal(err)
	}
	if got.Used != 1 {
		t.Fatalf("并发的两次使用后 used = %d, want 1", got.Used)
	}
}

func TestCouponUsageRollsBackWithOrder(t *testing.T) {
	a := newTestApp(t)
	cp := createTestCoupon(t, a, Coupon{Code: "ROLLBACK", Enabled: true, Value: 500, MaxUses: 5})

	boom := errors.New("模拟订单创建失败")
	err := a.db.Transaction(func(tx *gorm.DB) error {
		if _, _, err := consumeCoupon(tx, cp.Code, 12900, time.Now()); err != nil {
			return err
		}
		return boom
	})
	if !errors.Is(err, boom) {
		t.Fatalf("事务应返回模拟错误，实际 %v", err)
	}
	var got Coupon
	if err := a.db.First(&got, cp.ID).Error; err != nil {
		t.Fatal(err)
	}
	if got.Used != 0 {
		t.Fatalf("事务回滚后 used = %d, want 0", got.Used)
	}
}

func TestCancelRestoresCouponRefundDoesNot(t *testing.T) {
	t.Run("取消退券", func(t *testing.T) {
		a := newTestApp(t)
		cp := createTestCoupon(t, a, Coupon{Code: "CANCEL", Enabled: true, Value: 500, MaxUses: 5, Used: 1})
		_, o := newShopOrder(t, a, OrderPending, 3, 1)
		if err := a.db.Model(&o).Update("coupon_code", cp.Code).Error; err != nil {
			t.Fatal(err)
		}
		o.CouponCode = cp.Code

		if err := a.transitionOrder(&o, OrderCanceled, "", "", 0, "admin", false); err != nil {
			t.Fatalf("取消订单失败: %v", err)
		}
		var got Coupon
		if err := a.db.First(&got, cp.ID).Error; err != nil {
			t.Fatal(err)
		}
		if got.Used != 0 {
			t.Fatalf("取消后退券 used = %d, want 0", got.Used)
		}
	})

	t.Run("退款不退券", func(t *testing.T) {
		a := newTestApp(t)
		cp := createTestCoupon(t, a, Coupon{Code: "REFUND", Enabled: true, Value: 500, MaxUses: 5, Used: 1})
		_, o := newShopOrder(t, a, OrderPaid, 3, 1)
		if err := a.db.Model(&o).Update("coupon_code", cp.Code).Error; err != nil {
			t.Fatal(err)
		}
		o.CouponCode = cp.Code

		if err := a.transitionOrder(&o, OrderRefunded, "", "原路退回", 0, "admin", false); err != nil {
			t.Fatalf("退款失败: %v", err)
		}
		var got Coupon
		if err := a.db.First(&got, cp.ID).Error; err != nil {
			t.Fatal(err)
		}
		if got.Used != 1 {
			t.Fatalf("退款不应退券，used = %d, want 1", got.Used)
		}
	})
}

func setupShopRouter(t *testing.T, a *App) {
	t.Helper()
	chdirModuleRoot(t)
	if err := a.loadTemplates(); err != nil {
		t.Fatalf("加载模板失败: %v", err)
	}
	gin.SetMode(gin.TestMode)
	a.router = a.buildRouter()
}

func newBuyerSession(t *testing.T, a *App) (User, string) {
	t.Helper()
	u := User{
		Username:    "buyer-" + randomHex(4),
		DisplayName: "测试买家",
		Email:       randomHex(4) + "@example.com",
		Role:        RoleMember,
	}
	if err := a.db.Create(&u).Error; err != nil {
		t.Fatalf("创建买家失败: %v", err)
	}
	token := "buyer-session-" + randomHex(8)
	if err := a.db.Create(&Session{Token: token, UserID: u.ID, ExpiresAt: time.Now().Add(time.Hour)}).Error; err != nil {
		t.Fatalf("创建买家会话失败: %v", err)
	}
	return u, token
}

func postShopOrder(t *testing.T, a *App, slug, token string, form url.Values) *httptest.ResponseRecorder {
	t.Helper()
	w := httptest.NewRecorder()
	a.router.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/", nil))
	csrf := csrfCookieFrom(w)
	if csrf == "" {
		t.Fatal("前台页面应下发 CSRF cookie")
	}
	form.Set("_csrf", csrf)
	req := httptest.NewRequest(http.MethodPost, "/shop/"+slug+"/order", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.AddCookie(&http.Cookie{Name: csrfCookie, Value: csrf})
	req.AddCookie(&http.Cookie{Name: sessionCookie, Value: token})
	w = httptest.NewRecorder()
	a.router.ServeHTTP(w, req)
	return w
}

func getWithSession(t *testing.T, a *App, path, token string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, path, nil)
	if token != "" {
		req.AddCookie(&http.Cookie{Name: sessionCookie, Value: token})
	}
	w := httptest.NewRecorder()
	a.router.ServeHTTP(w, req)
	return w
}

func TestShopOrderCreateAppliesShippingAndCoupon(t *testing.T) {
	a := newTestApp(t)
	setupShopRouter(t, a)
	if err := a.saveSettings(map[string]string{
		"shop_shipping_fee":  "500",
		"shop_free_shipping": "10000",
	}); err != nil {
		t.Fatal(err)
	}
	u, token := newBuyerSession(t, a)
	p := Product{
		Title:  "测试商品",
		Slug:   "order-" + randomHex(4),
		Price:  6000,
		Stock:  10,
		Status: ProductPublish,
		Kind:   ProductPhysical,
	}
	if err := a.db.Create(&p).Error; err != nil {
		t.Fatal(err)
	}
	cp := createTestCoupon(t, a, Coupon{Code: "SAVE5", Enabled: true, Kind: CouponAmount, Value: 500, MaxUses: 2})

	// 第一单：商品金额 60 元，未达到 100 元免运费门槛，运费 5 元。
	form := url.Values{
		"quantity": {"1"},
		"contact":  {"测试买家"},
		"phone":    {"13800000000"},
		"address":  {"测试省测试市测试路 1 号"},
		"coupon":   {strings.ToLower(cp.Code)},
	}
	if w := postShopOrder(t, a, p.Slug, token, form); w.Code != http.StatusFound {
		t.Fatalf("下单应 302，实际 %d: %s", w.Code, w.Body.String())
	}
	var first Order
	if err := a.db.Where("user_id = ?", u.ID).Order("id asc").First(&first).Error; err != nil {
		t.Fatal(err)
	}
	if first.GoodsAmount() != 6000 || first.ShippingFee != 500 || first.Discount != 500 || first.Total != 6000 {
		t.Fatalf("第一单金额不对: goods=%d shipping=%d discount=%d total=%d",
			first.GoodsAmount(), first.ShippingFee, first.Discount, first.Total)
	}
	if first.CouponCode != cp.Code {
		t.Fatalf("优惠码应统一为大写 %q，实际 %q", cp.Code, first.CouponCode)
	}

	// 第二单：数量 2，商品金额 120 元达到免运费门槛，运费 0。
	form.Set("quantity", "2")
	if w := postShopOrder(t, a, p.Slug, token, form); w.Code != http.StatusFound {
		t.Fatalf("第二单应 302，实际 %d: %s", w.Code, w.Body.String())
	}
	var second Order
	if err := a.db.Where("user_id = ?", u.ID).Order("id desc").First(&second).Error; err != nil {
		t.Fatal(err)
	}
	if second.GoodsAmount() != 12000 || second.ShippingFee != 0 || second.Discount != 500 || second.Total != 11500 {
		t.Fatalf("第二单金额不对: goods=%d shipping=%d discount=%d total=%d",
			second.GoodsAmount(), second.ShippingFee, second.Discount, second.Total)
	}

	var got Coupon
	if err := a.db.First(&got, cp.ID).Error; err != nil {
		t.Fatal(err)
	}
	if got.Used != 2 {
		t.Fatalf("两单后 used = %d, want 2", got.Used)
	}

	// 前台订单详情、商品页、后台订单详情与设置页都能正常渲染新增字段。
	if w := getWithSession(t, a, "/orders/"+first.OrderNo, token); w.Code != http.StatusOK ||
		!strings.Contains(w.Body.String(), "运费") || !strings.Contains(w.Body.String(), "实付") {
		t.Fatalf("前台订单详情渲染异常: %d %s", w.Code, w.Body.String())
	}
	if w := getWithSession(t, a, "/shop/"+p.Slug, ""); w.Code != http.StatusOK ||
		!strings.Contains(w.Body.String(), "免运费") {
		t.Fatalf("商品页应展示运费规则: %d", w.Code)
	}
	if w := getWithSession(t, a, "/shop/"+p.Slug, token); w.Code != http.StatusOK ||
		strings.Contains(w.Body.String(), "<no value>") {
		t.Fatalf("登录后商品页表单不应出现空值标记: %d", w.Code)
	}
	if w := adminGetAs(t, a, "/admin/orders/"+strconv.Itoa(int(first.ID))); w.Code != http.StatusOK ||
		!strings.Contains(w.Body.String(), "退款不退券") {
		t.Fatalf("后台订单详情渲染异常: %d %s", w.Code, w.Body.String())
	}
	if w := adminGetAs(t, a, "/admin/settings"); w.Code != http.StatusOK ||
		!strings.Contains(w.Body.String(), "shop_shipping_fee") {
		t.Fatalf("后台设置页渲染异常: %d", w.Code)
	}
}

func TestShopOrderCreateRejectsExpiredCouponWithoutSideEffects(t *testing.T) {
	a := newTestApp(t)
	setupShopRouter(t, a)
	past := time.Now().Add(-time.Hour)
	cp := createTestCoupon(t, a, Coupon{Code: "OLD", Enabled: true, Value: 500, ExpiresAt: &past})
	_, token := newBuyerSession(t, a)
	p := Product{
		Title:  "测试商品",
		Slug:   "expired-" + randomHex(4),
		Price:  6000,
		Stock:  3,
		Status: ProductPublish,
		Kind:   ProductVirtual,
	}
	if err := a.db.Create(&p).Error; err != nil {
		t.Fatal(err)
	}

	form := url.Values{
		"quantity": {"1"},
		"contact":  {"测试买家"},
		"phone":    {"13800000000"},
		"coupon":   {cp.Code},
	}
	w := postShopOrder(t, a, p.Slug, token, form)
	if w.Code != http.StatusBadRequest {
		t.Fatalf("过期优惠码应 400，实际 %d", w.Code)
	}
	if !strings.Contains(w.Body.String(), "过期") {
		t.Fatalf("页面应提示优惠券过期，实际: %s", w.Body.String())
	}
	var count int64
	a.db.Model(&Order{}).Count(&count)
	if count != 0 {
		t.Fatalf("失败下单不应生成订单，实际 %d 条", count)
	}
	if got := reloadProductStock(t, a, p.ID); got != 3 {
		t.Fatalf("失败下单应回滚库存，实际 %d", got)
	}
	var got Coupon
	if err := a.db.First(&got, cp.ID).Error; err != nil {
		t.Fatal(err)
	}
	if got.Used != 0 {
		t.Fatalf("失败下单不应占用优惠券，used = %d", got.Used)
	}
}

func adminGetAs(t *testing.T, a *App, path string) *httptest.ResponseRecorder {
	t.Helper()
	u := User{Username: "admin-" + randomHex(3), DisplayName: "Admin", Email: randomHex(3) + "@example.com", Role: RoleAdmin}
	if err := a.db.Create(&u).Error; err != nil {
		t.Fatalf("创建管理员失败: %v", err)
	}
	token := "admin-session-" + randomHex(8)
	if err := a.db.Create(&Session{Token: token, UserID: u.ID, ExpiresAt: time.Now().Add(time.Hour)}).Error; err != nil {
		t.Fatal(err)
	}
	req := httptest.NewRequest(http.MethodGet, path, nil)
	req.AddCookie(&http.Cookie{Name: sessionCookie, Value: token})
	w := httptest.NewRecorder()
	a.router.ServeHTTP(w, req)
	return w
}

func TestOrdersExportIncludesAmountColumns(t *testing.T) {
	a := newTestApp(t)
	setupShopRouter(t, a)
	_, o := newShopOrder(t, a, OrderPaid, 3, 1)
	if err := a.db.Model(&o).Updates(map[string]any{
		"shipping_fee": int64(500),
		"discount":     int64(1000),
		"coupon_code":  "SAVE10",
		"total":        int64(12400),
	}).Error; err != nil {
		t.Fatal(err)
	}

	w := adminGetAs(t, a, "/admin/orders/export")
	if w.Code != http.StatusOK {
		t.Fatalf("导出应 200，实际 %d", w.Code)
	}
	body := w.Body.String()
	if !strings.Contains(body, "商品金额(元),运费(元),优惠(元),实付(元),优惠码") {
		t.Fatalf("CSV 缺少新增金额列: %s", body)
	}
	if !strings.Contains(body, "129.00,1,129.00,5.00,10.00,124.00,SAVE10") {
		t.Fatalf("CSV 金额列数据不对: %s", body)
	}
}

func TestAdminCouponPagesAndSave(t *testing.T) {
	a := newTestApp(t)
	setupShopRouter(t, a)

	if w := adminGetAs(t, a, "/admin/coupons"); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "优惠码") {
		t.Fatalf("优惠券列表页异常: %d %s", w.Code, w.Body.String())
	}
	if w := adminGetAs(t, a, "/admin/coupons/new"); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "新建优惠券") {
		t.Fatalf("新建优惠券页异常: %d %s", w.Code, w.Body.String())
	}

	form := url.Values{
		"code":       {"save20"},
		"kind":       {CouponAmount},
		"value":      {"20"},
		"min_total":  {"100"},
		"max_uses":   {"5"},
		"enabled":    {"1"},
		"starts_at":  {"2026-01-01T00:00"},
		"expires_at": {"2027-01-01T00:00"},
	}
	if w := adminPost(t, a, "/admin/coupons/save", form); w.Code != http.StatusFound {
		t.Fatalf("保存优惠券应 302，实际 %d: %s", w.Code, w.Body.String())
	}
	var cp Coupon
	if err := a.db.Where("code = ?", "SAVE20").First(&cp).Error; err != nil {
		t.Fatalf("优惠券未保存: %v", err)
	}
	if cp.Kind != CouponAmount || cp.Value != 2000 || cp.MinTotal != 10000 || cp.MaxUses != 5 || !cp.Enabled {
		t.Fatalf("优惠券字段不对: %+v", cp)
	}
	if cp.StartsAt == nil || cp.ExpiresAt == nil {
		t.Fatalf("优惠券有效期未保存: %+v", cp)
	}
	if w := adminGetAs(t, a, "/admin/coupons"); w.Code != http.StatusOK ||
		!strings.Contains(w.Body.String(), "2026-01-01 00:00") ||
		strings.Contains(w.Body.String(), "<no value>") {
		t.Fatalf("优惠券列表页日期渲染异常: %d", w.Code)
	}
	if w := adminGetAs(t, a, "/admin/coupons/edit/"+strconv.FormatUint(uint64(cp.ID), 10)); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "SAVE20") {
		t.Fatalf("编辑优惠券页异常: %d", w.Code)
	}

	// 同一个优惠码不能重复创建。
	dup := url.Values{
		"code":    {"SAVE20"},
		"kind":    {CouponAmount},
		"value":   {"10"},
		"enabled": {"1"},
	}
	if w := adminPost(t, a, "/admin/coupons/save", dup); w.Code != http.StatusBadRequest {
		t.Fatalf("重复优惠码应 400，实际 %d", w.Code)
	}
	var count int64
	a.db.Model(&Coupon{}).Where("code = ?", "SAVE20").Count(&count)
	if count != 1 {
		t.Fatalf("重复保存后优惠券数量 = %d, want 1", count)
	}

	if w := adminPost(t, a, "/admin/coupons/delete/"+strconv.FormatUint(uint64(cp.ID), 10), url.Values{}); w.Code != http.StatusFound {
		t.Fatalf("删除优惠券应 302，实际 %d", w.Code)
	}
	if err := a.db.First(&cp, cp.ID).Error; !errors.Is(err, gorm.ErrRecordNotFound) {
		t.Fatalf("优惠券应已删除，实际 err=%v", err)
	}
}
