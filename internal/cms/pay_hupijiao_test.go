package cms

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
)

// 虎皮椒支付宝/微信是独立通道：两个网关配置与验签密钥互不混用。
func TestHupijiaoChannelConfigs(t *testing.T) {
	cfg := payConfig{Enabled: true, Provider: PayProviderHupijiao,
		HupijiaoGateway: "https://ali/do.html", HupijiaoAppid: "ali-id", HupijiaoSecret: "ali-sec"}
	if !cfg.ready() {
		t.Fatal("只配置支付宝通道就应可用")
	}
	if got := cfg.hupijiaoChannels(); len(got) != 1 || got[0] != PayChannelAlipay {
		t.Fatalf("channels=%v want [alipay]", got)
	}
	cfg.HupijiaoWxGateway = "https://wx/do.html"
	cfg.HupijiaoWxAppid = "wx-id"
	cfg.HupijiaoWxSecret = "wx-sec"
	if got := cfg.hupijiaoChannels(); len(got) != 2 || got[0] != PayChannelAlipay || got[1] != PayChannelWxpay {
		t.Fatalf("channels=%v want [alipay wxpay]", got)
	}
	gw, id, sec := cfg.hupijiaoCreds(PayChannelWxpay)
	if gw != "https://wx/do.html" || id != "wx-id" || sec != "wx-sec" {
		t.Fatalf("wx creds = %q,%q,%q", gw, id, sec)
	}
	if (payConfig{Enabled: true, Provider: PayProviderHupijiao}).ready() {
		t.Fatal("未配置任何通道不应 ready")
	}
}

// 微信通道的回调必须用微信通道的密钥验签，支付宝密钥签的同样参数不能通过。
func TestHupijiaoNotifyVerifiesByChannelSecret(t *testing.T) {
	a := newTestApp(t)
	kv := map[string]string{
		"pay_enabled": "1", "pay_provider": PayProviderHupijiao,
		"hupijiao_gateway": "https://ali/do.html", "hupijiao_appid": "ali-id", "hupijiao_secret": "ali-sec",
		"hupijiao_wx_gateway": "https://wx/do.html", "hupijiao_wx_appid": "wx-id", "hupijiao_wx_secret": "wx-sec",
	}
	if err := a.saveSettings(kv); err != nil {
		t.Fatalf("保存设置失败: %v", err)
	}
	product := Product{Title: "通道测试", Slug: "hupijiao-channel", Price: 100, Stock: 5, Status: ProductPublish}
	if err := a.db.Create(&product).Error; err != nil {
		t.Fatalf("建商品失败: %v", err)
	}
	user := User{Username: "hupijiao-buyer", DisplayName: "买家", Email: "hupijiao@example.com", Role: RoleMember}
	if err := a.db.Create(&user).Error; err != nil {
		t.Fatalf("建用户失败: %v", err)
	}
	order := Order{
		OrderNo: "OD202612140001", ProductID: product.ID, UserID: user.ID,
		Title: product.Title, UnitPrice: 100, Quantity: 1, Total: 100,
		Contact: "买家", Phone: "13800000000", Status: OrderPending,
		Provider: PayProviderHupijiao, PayChannel: PayChannelWxpay,
	}
	if err := a.db.Create(&order).Error; err != nil {
		t.Fatalf("建订单失败: %v", err)
	}

	notify := func(secret, appid string) string {
		params := map[string]string{
			"trade_order_id": order.OrderNo, "transaction_id": "TX-WX-1",
			"total_fee": "1.00", "status": "OD", "appid": appid,
		}
		params["hash"] = paySign(params, secret)
		form := url.Values{}
		for k, v := range params {
			form.Set(k, v)
		}
		req := httptest.NewRequest(http.MethodPost, "/pay/notify/hupijiao", strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.Header.Set("X-Forwarded-For", "127.0.0.1")
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = req
		a.payNotifyHupijiao(c)
		return strings.TrimSpace(rec.Body.String())
	}

	if body := notify("ali-sec", "ali-id"); body != "fail" {
		t.Fatalf("用支付宝通道密钥签微信订单应被拒，body=%q", body)
	}
	var after Order
	if err := a.db.First(&after, order.ID).Error; err != nil {
		t.Fatalf("读订单失败: %v", err)
	}
	if after.Status != OrderPending {
		t.Fatalf("验签失败不应改订单状态，得到 %q", after.Status)
	}

	if body := notify("wx-sec", "wx-id"); body != "success" {
		t.Fatalf("微信通道密钥签名的回调应通过，body=%q", body)
	}
	if err := a.db.First(&after, order.ID).Error; err != nil {
		t.Fatalf("读订单失败: %v", err)
	}
	if after.Status != OrderPaid || after.PayChannel != PayChannelWxpay {
		t.Fatalf("订单状态/渠道不对: status=%q channel=%q", after.Status, after.PayChannel)
	}
}
