package cms

import (
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"testing"
)

func testZones() []ShippingZone {
	return []ShippingZone{
		{ID: 1, Name: "华东", Regions: "江苏省、上海市、浙江省、广东省", FirstWeightGrams: 1000, FirstFee: 800, ExtraPerKgFee: 300, Enabled: true, Sort: 0},
		{ID: 2, Name: "全国", Regions: "全国", FirstWeightGrams: 1000, FirstFee: 1200, ExtraPerKgFee: 500, Enabled: true, Sort: 10},
	}
}

func TestProvinceWhitelist(t *testing.T) {
	if len(chinaProvinces) != 34 {
		t.Fatalf("省级行政区应为 34 个，实际 %d", len(chinaProvinces))
	}
	for _, p := range chinaProvinces {
		if !validProvince(p) {
			t.Fatalf("白名单省份 %q 自身校验失败", p)
		}
		if validProvince("") || validProvince("  ") || validProvince("火星省") {
			t.Fatalf("非法省份不应通过校验: %q", p)
		}
	}
	cases := map[string]string{
		"广东省":      "广东",
		"广西壮族自治区":  "广西",
		"内蒙古自治区":   "内蒙古",
		"新疆维吾尔自治区": "新疆",
		"北京市":      "北京",
		"香港特别行政区":  "香港",
	}
	for full, short := range cases {
		if got := provinceShort(full); got != short {
			t.Fatalf("provinceShort(%q) = %q, want %q", full, got, short)
		}
		if got, ok := canonicalProvince(short); !ok || got != full {
			t.Fatalf("canonicalProvince(%q) = %q, want %q", short, got, full)
		}
	}
	if got, ok := canonicalProvince("广东"); !ok || got != "广东省" {
		t.Fatalf("canonicalProvince 应补全后缀，实际 %q", got)
	}
}

func TestShippingZoneCoversProvince(t *testing.T) {
	zone := ShippingZone{Regions: " 广东省 、广西壮族自治区， 湖南省;海南省 "}
	for _, province := range []string{"广东省", "广东", " 广东 ", "广西", "湖南省", "海南"} {
		if !zoneCoversProvince(zone, province) {
			t.Fatalf("zone 应命中省份 %q", province)
		}
	}
	for _, province := range []string{"", "  ", "福建省", "火星省"} {
		if zoneCoversProvince(zone, province) {
			t.Fatalf("zone 不应命中省份 %q", province)
		}
	}
	national := ShippingZone{Regions: "全国"}
	for _, province := range []string{"广东省", "新疆维吾尔自治区"} {
		if !zoneCoversProvince(national, province) {
			t.Fatalf("全国 zone 应命中 %q", province)
		}
	}
	// 空省份不命中任何 zone（走全站回退）。
	if zoneCoversProvince(national, "") {
		t.Fatalf("空省份不应命中 zone")
	}
}

func TestShippingZoneFeeBoundaries(t *testing.T) {
	zone := ShippingZone{FirstWeightGrams: 1000, FirstFee: 800, ExtraPerKgFee: 300}
	cases := []struct {
		weight int
		want   int64
	}{{-100, 800}, {0, 800}, {500, 800}, {1000, 800}, {1001, 1100}, {2000, 1100}, {2001, 1400}, {2500, 1400}, {3001, 1700}}
	for _, tc := range cases {
		if got := shippingZoneFee(zone, tc.weight); got != tc.want {
			t.Fatalf("重量 %d g 运费 = %d, want %d", tc.weight, got, tc.want)
		}
	}
	// 自定义首重：2000g 首重 10 元，续重每 1000g 4 元。
	custom := ShippingZone{FirstWeightGrams: 2000, FirstFee: 1000, ExtraPerKgFee: 400}
	if got := shippingZoneFee(custom, 2500); got != 1400 {
		t.Fatalf("自定义首重 2500g 运费 = %d, want 1400", got)
	}
	if got := shippingZoneFee(custom, 2001); got != 1400 {
		t.Fatalf("自定义首重 2001g 运费 = %d, want 1400", got)
	}
	// 费用不得为负。
	negative := ShippingZone{FirstWeightGrams: 1000, FirstFee: -100, ExtraPerKgFee: 0}
	if got := shippingZoneFee(negative, 1000); got != 0 {
		t.Fatalf("负首重费应归零，实际 %d", got)
	}
}

func TestShippingFeeForOrder(t *testing.T) {
	site := SiteSettings{ShopShippingFee: 500, ShopFreeShipping: 0}
	zones := testZones()

	// 无 zone 时与旧逻辑完全一致。
	if got := shippingFeeForOrder("广东省", 3000, 1000, false, site, nil); got != 500 {
		t.Fatalf("无 zone 应回退全站运费，实际 %d", got)
	}
	// 虚拟商品免运费。
	if got := shippingFeeForOrder("广东省", 3000, 1000, true, site, zones); got != 0 {
		t.Fatalf("虚拟商品运费应为 0，实际 %d", got)
	}
	// 商品金额为 0 时免运费。
	if got := shippingFeeForOrder("广东省", 3000, 0, false, site, zones); got != 0 {
		t.Fatalf("0 元商品运费应为 0，实际 %d", got)
	}
	// 命中 zone：首重 8 元 + 续重 1kg * 3 元。
	if got := shippingFeeForOrder("广东省", 2000, 1000, false, site, zones); got != 1100 {
		t.Fatalf("广东省 2001g 运费 = %d, want 1100", got)
	}
	// 未命中 zone 回退全站运费（此处不带全国通配 zone）。
	if got := shippingFeeForOrder("福建省", 2000, 1000, false, site, zones[:1]); got != 500 {
		t.Fatalf("未命中 zone 应回退，实际 %d", got)
	}
	// 全国通配 zone 覆盖未单独配置的省份。
	if got := shippingFeeForOrder("福建省", 2000, 1000, false, site, zones); got != 1700 {
		t.Fatalf("全国 zone 应覆盖福建省，实际 %d", got)
	}
	// 省份为空回退全站运费。
	if got := shippingFeeForOrder("", 2000, 1000, false, site, zones); got != 500 {
		t.Fatalf("空省份应回退，实际 %d", got)
	}
	// 达到免邮门槛：免运费。
	freeSite := SiteSettings{ShopShippingFee: 500, ShopFreeShipping: 10000}
	if got := shippingFeeForOrder("广东省", 2000, 10000, false, freeSite, zones); got != 0 {
		t.Fatalf("达到免邮门槛应为 0，实际 %d", got)
	}
	if got := shippingFeeForOrder("广东省", 2000, 9999, false, freeSite, zones); got != 1100 {
		t.Fatalf("未达门槛仍收 zone 运费，实际 %d", got)
	}
	// 门槛为 0 表示不设免邮。
	if got := shippingFeeForOrder("广东省", 2000, 1<<30, false, site, zones); got != 1100 {
		t.Fatalf("无门槛时不应免邮，实际 %d", got)
	}
	// 停用的 zone 不参与计算。
	disabled := []ShippingZone{{Regions: "广东省", FirstWeightGrams: 1000, FirstFee: 1, Enabled: false}}
	if got := shippingFeeForOrder("广东省", 2000, 1000, false, site, disabled); got != 500 {
		t.Fatalf("停用 zone 应回退，实际 %d", got)
	}
}

func TestShippingZoneMultipleZonesSort(t *testing.T) {
	// Sort 小的优先。
	zones := []ShippingZone{
		{ID: 1, Regions: "全国", FirstWeightGrams: 1000, FirstFee: 2000, Enabled: true, Sort: 20},
		{ID: 2, Regions: "广东省", FirstWeightGrams: 1000, FirstFee: 800, Enabled: true, Sort: 1},
	}
	if got := shippingFeeForOrder("广东省", 500, 1000, false, SiteSettings{}, zones); got != 800 {
		t.Fatalf("应取 Sort 小的 zone，实际 %d", got)
	}
	// Sort 并列取 ID 小的。
	tie := []ShippingZone{
		{ID: 9, Regions: "全国", FirstWeightGrams: 1000, FirstFee: 900, Enabled: true, Sort: 0},
		{ID: 3, Regions: "广东省", FirstWeightGrams: 1000, FirstFee: 300, Enabled: true, Sort: 0},
	}
	if got := shippingFeeForOrder("广东省", 500, 1000, false, SiteSettings{}, tie); got != 300 {
		t.Fatalf("Sort 并列应取 ID 小的 zone，实际 %d", got)
	}
}

func TestShippingZoneAdminCRUDAndOrderHit(t *testing.T) {
	a := newTestApp(t)
	setupShopRouter(t, a)
	if err := a.saveSettings(map[string]string{
		"shop_shipping_fee":  "500",
		"shop_free_shipping": "0",
	}); err != nil {
		t.Fatal(err)
	}

	// 后台创建 zone：首重 1kg 8 元，续重每 1kg 3 元。
	if w := adminPost(t, a, "/admin/shipping-zones/save", url.Values{
		"name":               {"华东"},
		"regions":            {"广东省、广西壮族自治区，湖南省"},
		"first_weight_grams": {"1000"},
		"first_fee":          {"8.00"},
		"extra_per_kg_fee":   {"3.00"},
		"sort":               {"0"},
		"enabled":            {"1"},
	}); w.Code != http.StatusFound {
		t.Fatalf("创建 zone 应 302，实际 %d: %s", w.Code, w.Body.String())
	}
	var zone ShippingZone
	if err := a.db.Where("name = ?", "华东").First(&zone).Error; err != nil {
		t.Fatalf("zone 未创建: %v", err)
	}
	if zone.Regions != "广东省、广西壮族自治区、湖南省" || zone.FirstWeightGrams != 1000 ||
		zone.FirstFee != 800 || zone.ExtraPerKgFee != 300 || !zone.Enabled {
		t.Fatalf("zone 字段不对: %+v", zone)
	}
	if w := adminGetAs(t, a, "/admin/shipping-zones"); w.Code != http.StatusOK ||
		!strings.Contains(w.Body.String(), "华东") || !strings.Contains(w.Body.String(), "广东省") {
		t.Fatalf("zone 列表渲染异常: %d", w.Code)
	}
	if w := adminGetAs(t, a, "/admin/shipping-zones/new"); w.Code != http.StatusOK ||
		!strings.Contains(w.Body.String(), "首重") {
		t.Fatalf("zone 新建表单渲染异常: %d", w.Code)
	}
	if w := adminGetAs(t, a, "/admin/shipping-zones/edit/"+strconv.Itoa(int(zone.ID))); w.Code != http.StatusOK ||
		!strings.Contains(w.Body.String(), "华东") || !strings.Contains(w.Body.String(), "广东省") {
		t.Fatalf("zone 编辑表单渲染异常: %d", w.Code)
	}

	_, token := newBuyerSession(t, a)
	p := Product{
		Title:       "称重商品",
		Slug:        "weight-" + randomHex(4),
		Price:       2000,
		Stock:       10,
		Status:      ProductPublish,
		Kind:        ProductPhysical,
		WeightGrams: 600,
	}
	if err := a.db.Create(&p).Error; err != nil {
		t.Fatal(err)
	}

	orderForm := func() url.Values {
		return url.Values{
			"quantity": {"2"},
			"contact":  {"测试买家"},
			"phone":    {"13800000000"},
			"address":  {"测试省测试市测试路 1 号"},
			"province": {"广东省"},
		}
	}

	// 实物商品必须选择省份。
	missing := orderForm()
	missing.Del("province")
	if w := postShopOrder(t, a, p.Slug, token, missing); w.Code != http.StatusBadRequest {
		t.Fatalf("缺少省份应 400，实际 %d", w.Code)
	}
	// 伪造省份被拒绝，且不产生订单、不扣库存。
	forged := orderForm()
	forged.Set("province", "火星省")
	if w := postShopOrder(t, a, p.Slug, token, forged); w.Code != http.StatusBadRequest {
		t.Fatalf("伪造省份应 400，实际 %d", w.Code)
	}
	var orderCount int64
	if err := a.db.Model(&Order{}).Count(&orderCount).Error; err != nil {
		t.Fatal(err)
	}
	if orderCount != 0 {
		t.Fatalf("非法下单不应产生订单，实际 %d", orderCount)
	}
	var afterReject Product
	if err := a.db.First(&afterReject, p.ID).Error; err != nil {
		t.Fatal(err)
	}
	if afterReject.Stock != 10 {
		t.Fatalf("非法下单不应扣库存，实际 %d", afterReject.Stock)
	}

	// 1200g：首重 800 + 续重 1kg * 300 = 1100 分。
	if w := postShopOrder(t, a, p.Slug, token, orderForm()); w.Code != http.StatusFound {
		t.Fatalf("下单应 302，实际 %d: %s", w.Code, w.Body.String())
	}
	var order Order
	if err := a.db.Order("id asc").First(&order).Error; err != nil {
		t.Fatal(err)
	}
	if order.Province != "广东省" || order.ShipWeightGrams != 1200 || order.ShippingFee != 1100 {
		t.Fatalf("订单运费快照不对: province=%q weight=%d fee=%d", order.Province, order.ShipWeightGrams, order.ShippingFee)
	}
	if order.Total != 4000+1100 {
		t.Fatalf("订单总额 = %d, want 5100", order.Total)
	}

	// 停用 zone 后回退全站运费 500。
	if w := adminPost(t, a, "/admin/shipping-zones/toggle/"+strconv.Itoa(int(zone.ID)), url.Values{}); w.Code != http.StatusFound {
		t.Fatalf("停用 zone 应 302，实际 %d", w.Code)
	}
	var stopped ShippingZone
	if err := a.db.First(&stopped, zone.ID).Error; err != nil {
		t.Fatal(err)
	}
	if stopped.Enabled {
		t.Fatalf("zone 应已停用")
	}
	if w := postShopOrder(t, a, p.Slug, token, orderForm()); w.Code != http.StatusFound {
		t.Fatalf("停用后下单应 302，实际 %d: %s", w.Code, w.Body.String())
	}
	var fallback Order
	if err := a.db.Order("id desc").First(&fallback).Error; err != nil {
		t.Fatal(err)
	}
	if fallback.ShippingFee != 500 {
		t.Fatalf("停用 zone 后应回退全站运费 500，实际 %d", fallback.ShippingFee)
	}

	// 删除 zone。
	if w := adminPost(t, a, "/admin/shipping-zones/delete/"+strconv.Itoa(int(zone.ID)), url.Values{}); w.Code != http.StatusFound {
		t.Fatalf("删除 zone 应 302，实际 %d", w.Code)
	}
	var left int64
	if err := a.db.Model(&ShippingZone{}).Where("id = ?", zone.ID).Count(&left).Error; err != nil {
		t.Fatal(err)
	}
	if left != 0 {
		t.Fatalf("zone 应已删除")
	}
}

func TestShippingZoneVirtualOrderNeedsNoProvince(t *testing.T) {
	a := newTestApp(t)
	setupShopRouter(t, a)
	if err := a.db.Create(&ShippingZone{
		Name: "全国", Regions: "全国", FirstWeightGrams: 1000, FirstFee: 800, Enabled: true,
	}).Error; err != nil {
		t.Fatal(err)
	}
	_, token := newBuyerSession(t, a)
	p := Product{
		Title:  "虚拟商品",
		Slug:   "virtual-" + randomHex(4),
		Price:  3000,
		Stock:  5,
		Status: ProductPublish,
		Kind:   ProductVirtual,
	}
	if err := a.db.Create(&p).Error; err != nil {
		t.Fatal(err)
	}
	if w := postShopOrder(t, a, p.Slug, token, url.Values{
		"quantity": {"1"},
		"contact":  {"测试买家"},
		"phone":    {"13800000000"},
		"address":  {"测试省测试市测试路 1 号"},
	}); w.Code != http.StatusFound {
		t.Fatalf("虚拟商品下单应 302，实际 %d: %s", w.Code, w.Body.String())
	}
	var order Order
	if err := a.db.Order("id desc").First(&order).Error; err != nil {
		t.Fatal(err)
	}
	if order.ShippingFee != 0 || order.Province != "" || order.ShipWeightGrams != 0 {
		t.Fatalf("虚拟商品订单应免运费且无省份/重量: %+v", order)
	}
}
