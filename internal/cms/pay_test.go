package cms

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

// 易支付 / 虎皮椒共用的 MD5 签名规则：过滤空值与 sign/sign_type/hash，
// 参数名 ASCII 升序拼 k=v&...，末尾直接接密钥。
func TestPaySignAndVerify(t *testing.T) {
	params := map[string]string{
		"pid":          "1001",
		"type":         "alipay",
		"out_trade_no": "OD202612080001",
		"name":         "拾光笔记本 A5",
		"money":        "1.00",
		"notify_url":   "http://127.0.0.1:8080/pay/notify/epay",
		"return_url":   "http://127.0.0.1:8080/pay/return/epay?order=OD202612080001",
		"sitename":     "拾光笔记",
		"param":        "",
		"clientip":     "",
		"sign":         "",
		"sign_type":    "MD5",
	}
	const secret = "secret123"
	const want = "46e3099d2e25340875e62e51cfae0a1c"

	if got := paySign(params, secret); got != want {
		t.Fatalf("paySign = %q, want %q", got, want)
	}

	// 签名字段本身不参与计算：带上也得到同一个值。
	params["sign"] = want
	if got := paySign(params, secret); got != want {
		t.Fatalf("带上 sign 后 paySign = %q, want %q", got, want)
	}

	if !payVerify(params, secret, "sign") {
		t.Fatal("正确的签名应当校验通过")
	}
	if payVerify(params, secret, "hash") {
		t.Fatal("签名字段名不对时不应通过")
	}
	if payVerify(params, "", "sign") {
		t.Fatal("密钥为空时不应通过")
	}

	params["money"] = "0.01"
	if payVerify(params, secret, "sign") {
		t.Fatal("金额被改过之后签名不应通过")
	}

	// 虎皮椒用 hash 字段名，规则相同。
	delete(params, "sign")
	params["hash"] = paySign(params, secret)
	if !payVerify(params, secret, "hash") {
		t.Fatal("虎皮椒 hash 签名应当校验通过")
	}
}

func TestMoneyConversion(t *testing.T) {
	cases := []struct {
		cents int64
		yuan  string
	}{
		{0, "0.00"},
		{999, "9.99"},
		{1250, "12.50"},
		{13600, "136.00"},
		{123456, "1234.56"},
	}
	for _, c := range cases {
		if got := moneyYuan(c.cents); got != c.yuan {
			t.Fatalf("moneyYuan(%d) = %q, want %q", c.cents, got, c.yuan)
		}
	}

	parsed := map[string]int64{
		"12.50":  1250,
		"136":    13600,
		"0.01":   1,
		"¥1,299": 129900,
		"abc":    -1,
		"":       -1,
	}
	for raw, want := range parsed {
		if got := parseYuanToCents(raw); got != want {
			t.Fatalf("parseYuanToCents(%q) = %d, want %d", raw, got, want)
		}
	}
}

func TestEpaySubmitURL(t *testing.T) {
	cfg := payConfig{EpayGateway: "https://pay.example.com/"}
	got := cfg.epaySubmitURL(map[string]string{"pid": "1001", "money": "1.00"})
	if !strings.HasPrefix(got, "https://pay.example.com/submit.php?") {
		t.Fatalf("epaySubmitURL = %q，缺少 submit.php", got)
	}
	if !strings.Contains(got, "money=1.00") || !strings.Contains(got, "pid=1001") {
		t.Fatalf("epaySubmitURL = %q，参数不完整", got)
	}

	// 已经是完整 php 地址时不再拼 submit.php。
	cfg.EpayGateway = "https://pay.example.com/submit.php"
	if got := cfg.epaySubmitURL(map[string]string{"pid": "1"}); strings.Count(got, "submit.php") != 1 {
		t.Fatalf("重复拼接 submit.php: %q", got)
	}

	// 没配置网关时不生成链接。
	cfg.EpayGateway = ""
	if got := cfg.epaySubmitURL(map[string]string{"pid": "1"}); got != "" {
		t.Fatalf("未配置网关时应当返回空串，得到 %q", got)
	}
}

func TestPayConfigReadyAndProvider(t *testing.T) {
	cases := []struct {
		name string
		cfg  payConfig
		want bool
	}{
		{"关闭", payConfig{Enabled: false, Provider: PayProviderEpay, EpayGateway: "https://p/", EpayPid: "1", EpayKey: "k"}, false},
		{"易支付缺密钥", payConfig{Enabled: true, Provider: PayProviderEpay, EpayGateway: "https://p/", EpayPid: "1"}, false},
		{"易支付齐全", payConfig{Enabled: true, Provider: PayProviderEpay, EpayGateway: "https://p/", EpayPid: "1", EpayKey: "k"}, true},
		{"虎皮椒缺 appid", payConfig{Enabled: true, Provider: PayProviderHupijiao, HupijiaoGateway: "https://h/", HupijiaoSecret: "s"}, false},
		{"虎皮椒齐全", payConfig{Enabled: true, Provider: PayProviderHupijiao, HupijiaoGateway: "https://h/", HupijiaoAppid: "a", HupijiaoSecret: "s"}, true},
	}
	for _, c := range cases {
		if got := c.cfg.ready(); got != c.want {
			t.Fatalf("%s: ready() = %v, want %v", c.name, got, c.want)
		}
	}

	if got := (payConfig{Provider: "unknown"}).provider(); got != PayProviderEpay {
		t.Fatalf("未知网关应当回落易支付，得到 %q", got)
	}
	if got := (payConfig{EpayType: "wxpay"}).channel(); got != PayChannelWxpay {
		t.Fatalf("channel() = %q, want wxpay", got)
	}
	if got := (payConfig{}).channel(); got != PayChannelAlipay {
		t.Fatalf("默认渠道应为支付宝，得到 %q", got)
	}
	if payProviderName(PayProviderHupijiao) != "虎皮椒" || payProviderName(PayProviderEpay) != "易支付" {
		t.Fatal("网关中文名不对")
	}
}

// completePay 是回调落库的唯一入口：金额、来源、状态都要拦得住，重复通知要幂等。
func TestCompletePay(t *testing.T) {
	a := newTestApp(t)

	product := Product{Title: "测试商品", Slug: "pay-test-item", Price: 1250, Stock: 5, Status: ProductPublish}
	if err := a.db.Create(&product).Error; err != nil {
		t.Fatalf("建商品失败: %v", err)
	}
	user := User{Username: "buyer", DisplayName: "买家", Email: "buyer@example.com", Role: RoleMember}
	if err := a.db.Create(&user).Error; err != nil {
		t.Fatalf("建用户失败: %v", err)
	}
	order := Order{
		OrderNo: "OD202612080001", ProductID: product.ID, UserID: user.ID,
		Title: product.Title, UnitPrice: 1250, Quantity: 2, Total: 2500,
		Contact: "买家", Phone: "13800000000", Status: OrderPending,
		Provider: PayProviderEpay,
	}
	if err := a.db.Create(&order).Error; err != nil {
		t.Fatalf("建订单失败: %v", err)
	}

	if _, err := a.completePay(PayProviderEpay, "OD_NOT_EXIST", "T1", PayChannelAlipay, "25.00"); err == nil {
		t.Fatal("订单不存在时应当报错")
	}
	if _, err := a.completePay(PayProviderHupijiao, order.OrderNo, "T1", "", "25.00"); err == nil {
		t.Fatal("回调网关与订单不符时应当报错")
	}
	if _, err := a.completePay(PayProviderEpay, order.OrderNo, "T1", PayChannelAlipay, "0.01"); err == nil {
		t.Fatal("金额不符时应当报错")
	}

	var after Order
	if err := a.db.First(&after, order.ID).Error; err != nil {
		t.Fatalf("读订单失败: %v", err)
	}
	if after.Status != OrderPending {
		t.Fatalf("校验失败不应改状态，得到 %q", after.Status)
	}

	changed, err := a.completePay(PayProviderEpay, order.OrderNo, "TRADE-001", PayChannelAlipay, "25.00")
	if err != nil {
		t.Fatalf("正常回调失败: %v", err)
	}
	if !changed {
		t.Fatal("首次回调应当改状态")
	}
	if err := a.db.First(&after, order.ID).Error; err != nil {
		t.Fatalf("读订单失败: %v", err)
	}
	if after.Status != OrderPaid {
		t.Fatalf("status = %q, want paid", after.Status)
	}
	if after.TradeNo != "TRADE-001" || after.PayChannel != PayChannelAlipay || after.PaidAt == nil {
		t.Fatalf("交易号/渠道/到账时间没写全: %+v", after)
	}

	// 重复通知：返回 false 且不报错，状态不变。
	changed, err = a.completePay(PayProviderEpay, order.OrderNo, "TRADE-002", PayChannelAlipay, "25.00")
	if err != nil || changed {
		t.Fatalf("重复通知应幂等返回 false, nil；得到 changed=%v err=%v", changed, err)
	}
	if err := a.db.First(&after, order.ID).Error; err != nil {
		t.Fatalf("读订单失败: %v", err)
	}
	if after.TradeNo != "TRADE-001" {
		t.Fatalf("重复通知不应覆盖交易号，得到 %q", after.TradeNo)
	}

	// 已取消的订单不能再被标记成已付款。
	canceled := Order{
		OrderNo: "OD202612080002", ProductID: product.ID, UserID: user.ID,
		Title: product.Title, UnitPrice: 1250, Quantity: 1, Total: 1250,
		Contact: "买家", Phone: "13800000000", Status: OrderCanceled,
	}
	if err := a.db.Create(&canceled).Error; err != nil {
		t.Fatalf("建取消订单失败: %v", err)
	}
	if _, err := a.completePay("", canceled.OrderNo, "T3", "", "12.50"); err == nil {
		t.Fatal("已取消订单不应被标记为已付款")
	}
}

func TestCompletePayKeepsPaidAtTimezone(t *testing.T) {
	a := newTestApp(t)
	product := Product{Title: "时区商品", Slug: "pay-tz-item", Price: 100, Stock: 1, Status: ProductPublish}
	if err := a.db.Create(&product).Error; err != nil {
		t.Fatalf("建商品失败: %v", err)
	}
	user := User{Username: "tzbuyer", DisplayName: "买家", Email: "tz@example.com", Role: RoleMember}
	if err := a.db.Create(&user).Error; err != nil {
		t.Fatalf("建用户失败: %v", err)
	}
	order := Order{
		OrderNo: "OD202612080003", ProductID: product.ID, UserID: user.ID,
		Title: "t", UnitPrice: 100, Quantity: 1, Total: 100,
		Contact: "c", Phone: "1", Status: OrderPending,
	}
	if err := a.db.Create(&order).Error; err != nil {
		t.Fatalf("建订单失败: %v", err)
	}
	if _, err := a.completePay("", order.OrderNo, "T9", "", "1.00"); err != nil {
		t.Fatalf("回调失败: %v", err)
	}
	var got Order
	if err := a.db.First(&got, order.ID).Error; err != nil {
		t.Fatalf("读订单失败: %v", err)
	}
	if got.PaidAt == nil || time.Since(*got.PaidAt) > 2*time.Minute {
		t.Fatalf("到账时间不对: %v", got.PaidAt)
	}
}

// 虎皮椒真实网关的 openid 有时是数字、有时是字符串，两种都要能解析。
func TestHupijiaoResponseToleratesOpenidTypes(t *testing.T) {
	cases := []string{
		`{"openid":20311222305,"url":"https://x/pay","url_qrcode":"https://x/qr","errcode":0,"errmsg":"success!"}`,
		`{"openid":"20311222296","url":"https://x/pay","url_qrcode":"https://x/qr","errcode":"0","errmsg":"success!"}`,
	}
	for _, raw := range cases {
		var out hupijiaoResponse
		if err := json.Unmarshal([]byte(raw), &out); err != nil {
			t.Fatalf("解析失败（%s）: %v", raw, err)
		}
		if out.URL == "" || out.URLQrcode == "" {
			t.Fatalf("缺少支付地址: %+v", out)
		}
	}
}
