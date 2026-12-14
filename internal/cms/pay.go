package cms

import (
	"crypto/md5"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

// 支持的在线支付网关。两种网关都是「个人/小微商户」常用的聚合通道：
//   - epay（彩虹易支付通用协议）：浏览器跳转 submit.php，MD5 签名，异步通知 GET；
//   - hupijiao（虎皮椒）：服务端 POST JSON 换支付链接 / 二维码，MD5 签名，异步通知 POST。
const (
	PayProviderEpay     = "epay"
	PayProviderHupijiao = "hupijiao"
)

// 易支付的下单渠道。
const (
	PayChannelAlipay = "alipay"
	PayChannelWxpay  = "wxpay"
)

// 虎皮椒的默认下单网关（官方地址；备用平台 api.dpweixin.com 可在后台改）。
const hupijiaoDefaultGateway = "https://api.xunhupay.com/payment/do.html"

// payProviderName 返回支付网关的中文名，用于前台与后台展示。
func payProviderName(p string) string {
	switch p {
	case PayProviderEpay:
		return "易支付"
	case PayProviderHupijiao:
		return "虎皮椒"
	}
	return p
}

// payConfig 把站点设置里散落的支付字段整理成一份配置。
type payConfig struct {
	Enabled  bool
	Provider string

	EpayGateway  string
	EpayPid      string
	EpayKey      string
	EpayType     string
	EpaySitename string

	HupijiaoGateway   string
	HupijiaoAppid     string
	HupijiaoSecret    string
	HupijiaoWxGateway string
	HupijiaoWxAppid   string
	HupijiaoWxSecret  string
}

// hupijiaoCreds 按渠道返回虎皮椒的网关与凭据。虎皮椒后台的支付宝与微信是
// 两个独立通道，各自的 APPID/APPSECRET/网关不能混用。
func (c payConfig) hupijiaoCreds(channel string) (gateway, appid, secret string) {
	if channel == PayChannelWxpay {
		return c.HupijiaoWxGateway, c.HupijiaoWxAppid, c.HupijiaoWxSecret
	}
	return c.HupijiaoGateway, c.HupijiaoAppid, c.HupijiaoSecret
}

// hupijiaoReady 判断某个虎皮椒渠道是否配置完整。
func (c payConfig) hupijiaoReady(channel string) bool {
	gateway, appid, secret := c.hupijiaoCreds(channel)
	return gateway != "" && appid != "" && secret != ""
}

// hupijiaoChannels 返回已配置完整的虎皮椒渠道，支付宝在前。
func (c payConfig) hupijiaoChannels() []string {
	out := make([]string, 0, 2)
	for _, ch := range []string{PayChannelAlipay, PayChannelWxpay} {
		if c.hupijiaoReady(ch) {
			out = append(out, ch)
		}
	}
	return out
}

// payConfig 读取当前支付配置。
func (a *App) payConfig() payConfig {
	site := a.SiteSettings()
	return payConfig{
		Enabled:           site.PayEnabled,
		Provider:          site.PayProvider,
		EpayGateway:       strings.TrimSpace(site.EpayGateway),
		EpayPid:           strings.TrimSpace(site.EpayPid),
		EpayKey:           strings.TrimSpace(site.EpayKey),
		EpayType:          site.EpayType,
		EpaySitename:      strings.TrimSpace(site.EpaySitename),
		HupijiaoGateway:   strings.TrimSpace(site.HupijiaoGateway),
		HupijiaoAppid:     strings.TrimSpace(site.HupijiaoAppid),
		HupijiaoSecret:    strings.TrimSpace(site.HupijiaoSecret),
		HupijiaoWxGateway: strings.TrimSpace(site.HupijiaoWxGateway),
		HupijiaoWxAppid:   strings.TrimSpace(site.HupijiaoWxAppid),
		HupijiaoWxSecret:  strings.TrimSpace(site.HupijiaoWxSecret),
	}
}

// ready 判断当前选中的网关是否配置完整、可以发起支付。
func (c payConfig) ready() bool {
	if !c.Enabled {
		return false
	}
	switch c.provider() {
	case PayProviderEpay:
		return c.EpayGateway != "" && c.EpayPid != "" && c.EpayKey != ""
	case PayProviderHupijiao:
		return len(c.hupijiaoChannels()) > 0
	}
	return false
}

// provider 归一化网关标识，非法值回落到易支付。
func (c payConfig) provider() string {
	if c.Provider == PayProviderHupijiao {
		return PayProviderHupijiao
	}
	return PayProviderEpay
}

// channel 返回易支付的下单渠道，默认支付宝。
func (c payConfig) channel() string {
	if c.EpayType == PayChannelWxpay {
		return PayChannelWxpay
	}
	return PayChannelAlipay
}

// paySign 按易支付 / 虎皮椒的通用规则生成签名：
// 过滤空值以及 sign / sign_type / hash，按参数名 ASCII 升序拼成 k=v&k=v，
// 末尾直接接上商户密钥，取 MD5 小写十六进制。
func paySign(params map[string]string, secret string) string {
	keys := make([]string, 0, len(params))
	for k, v := range params {
		if v == "" || k == "sign" || k == "sign_type" || k == "hash" {
			continue
		}
		keys = append(keys, k)
	}
	sort.Strings(keys)

	var b strings.Builder
	for i, k := range keys {
		if i > 0 {
			b.WriteByte('&')
		}
		b.WriteString(k)
		b.WriteByte('=')
		b.WriteString(params[k])
	}
	b.WriteString(secret)
	sum := md5.Sum([]byte(b.String()))
	return hex.EncodeToString(sum[:])
}

// payVerify 校验回调签名；signKey 是签名字段名（易支付 sign，虎皮椒 hash）。
func payVerify(params map[string]string, secret, signKey string) bool {
	got := strings.ToLower(strings.TrimSpace(params[signKey]))
	if got == "" || secret == "" {
		return false
	}
	want := paySign(params, secret)
	return subtle.ConstantTimeCompare([]byte(got), []byte(want)) == 1
}

// moneyYuan 把「分」转成网关要求的元字符串，保留两位小数。
func moneyYuan(cents int64) string {
	return fmt.Sprintf("%.2f", float64(cents)/100)
}

// parseYuanToCents 把网关回调里的金额（元）解析成「分」，解析失败返回 -1。
func parseYuanToCents(raw string) int64 {
	if strings.TrimSpace(raw) == "" {
		return -1
	}
	cents, err := parseMoney(raw)
	if err != nil {
		return -1
	}
	return cents
}

// payNotifyURL / payReturnURL 拼出交给网关的回调与同步跳转地址。
func (a *App) payNotifyURL(provider string) string {
	site := a.SiteSettings()
	return strings.TrimRight(site.URL, "/") + "/pay/notify/" + provider
}

func (a *App) payReturnURL(provider, orderNo string) string {
	site := a.SiteSettings()
	return strings.TrimRight(site.URL, "/") + "/pay/return/" + provider + "?order=" + url.QueryEscape(orderNo)
}

// epaySubmitURL 组装易支付页面跳转地址（submit.php + 查询串）。
func (c payConfig) epaySubmitURL(params map[string]string) string {
	gateway := strings.TrimSpace(c.EpayGateway)
	if gateway == "" {
		return ""
	}
	if !strings.HasSuffix(strings.ToLower(gateway), ".php") {
		gateway = strings.TrimRight(gateway, "/") + "/submit.php"
	}
	values := url.Values{}
	for k, v := range params {
		values.Set(k, v)
	}
	return gateway + "?" + values.Encode()
}

// payStart 用户点「去支付」：按当前网关拼参数，跳转到收银台或二维码页。
func (a *App) payStart(c *gin.Context) {
	site := a.SiteSettings()
	if !site.ShopEnabled {
		a.publicNotFound(c)
		return
	}
	u := a.CurrentUser(c)
	if u == nil {
		a.SetFlash(c, "error", "请先登录后再支付")
		c.Redirect(http.StatusFound, "/login?next=/orders")
		return
	}

	o, err := a.orderByNo(strings.TrimSpace(c.Param("no")))
	if err != nil || o.UserID != u.ID {
		a.publicNotFound(c)
		return
	}
	if o.Status != OrderPending {
		a.SetFlash(c, "info", "这笔订单当前状态不需要支付。")
		c.Redirect(http.StatusFound, o.URL())
		return
	}

	cfg := a.payConfig()
	if !cfg.ready() {
		a.SetFlash(c, "error", "站点还没有配置在线支付，请联系站长。")
		c.Redirect(http.StatusFound, o.URL())
		return
	}

	switch cfg.provider() {
	case PayProviderEpay:
		if err := a.startEpayPay(c, cfg, o); err != nil {
			log.Printf("易支付下单失败: %v", err)
			a.SetFlash(c, "error", "拉起支付失败："+err.Error())
			c.Redirect(http.StatusFound, o.URL())
		}
	case PayProviderHupijiao:
		channel := strings.TrimSpace(c.Query("channel"))
		if channel == "" {
			channels := cfg.hupijiaoChannels()
			channel = channels[0]
		}
		if (channel != PayChannelAlipay && channel != PayChannelWxpay) || !cfg.hupijiaoReady(channel) {
			a.SetFlash(c, "error", "该支付渠道尚未配置，请联系站长或换一个支付方式。")
			c.Redirect(http.StatusFound, o.URL())
			return
		}
		if err := a.startHupijiaoPay(c, cfg, o, channel); err != nil {
			log.Printf("虎皮椒下单失败: %v", err)
			a.SetFlash(c, "error", "拉起支付失败："+err.Error())
			c.Redirect(http.StatusFound, o.URL())
		}
	default:
		a.SetFlash(c, "error", "站点没有选择支付网关。")
		c.Redirect(http.StatusFound, o.URL())
	}
}

// rememberPayChannel 记录订单这次走的是哪个网关，回调时据此校验来源。
func (a *App) rememberPayChannel(o *Order, provider, channel string) error {
	if err := a.db.Model(&Order{}).Where("id = ?", o.ID).
		UpdateColumns(map[string]any{"provider": provider, "pay_channel": channel}).Error; err != nil {
		return err
	}
	o.Provider = provider
	o.PayChannel = channel
	return nil
}

// startEpayPay 走易支付页面跳转：参数签名后直接 302 到 submit.php。
func (a *App) startEpayPay(c *gin.Context, cfg payConfig, o *Order) error {
	if err := a.rememberPayChannel(o, PayProviderEpay, cfg.channel()); err != nil {
		return err
	}
	sitename := cfg.EpaySitename
	if sitename == "" {
		sitename = a.SiteSettings().Title
	}
	params := map[string]string{
		"pid":          cfg.EpayPid,
		"type":         cfg.channel(),
		"out_trade_no": o.OrderNo,
		"name":         truncateRunes(o.Title, 100),
		"money":        moneyYuan(o.Total),
		"notify_url":   a.payNotifyURL(PayProviderEpay),
		"return_url":   a.payReturnURL(PayProviderEpay, o.OrderNo),
		"sitename":     sitename,
		"sign_type":    "MD5",
	}
	params["sign"] = paySign(params, cfg.EpayKey)
	target := cfg.epaySubmitURL(params)
	if target == "" {
		return fmt.Errorf("易支付网关地址为空")
	}
	c.Redirect(http.StatusFound, target)
	return nil
}

// hupijiaoResponse 是虎皮椒下单接口的返回结构。不同网关版本会把字段放在
// 顶层或 data 里，这里两种都兼容。
type hupijiaoResponse struct {
	Oderid    any    `json:"oderid"`
	Openid    any    `json:"openid"`
	URL       string `json:"url"`
	URLQrcode string `json:"url_qrcode"`
	Errcode   any    `json:"errcode"`
	Errmsg    string `json:"errmsg"`
	Hash      string `json:"hash"`
	Data      *struct {
		URL         string `json:"url"`
		URLQrcode   string `json:"url_qrcode"`
		OpenOrderId string `json:"open_order_id"`
	} `json:"data"`
}

// errcodeIsZero 判断返回码是否表示成功（有的网关返回数字，有的返回字符串）。
func errcodeIsZero(v any) bool {
	switch t := v.(type) {
	case nil:
		return true
	case float64:
		return t == 0
	case string:
		s := strings.TrimSpace(t)
		return s == "" || s == "0"
	case json.Number:
		return t.String() == "0"
	}
	return false
}

// startHupijiaoPay 走虎皮椒：服务端 POST 换支付地址，手机端跳 url，PC 端出二维码。
func (a *App) startHupijiaoPay(c *gin.Context, cfg payConfig, o *Order, channel string) error {
	if err := a.rememberPayChannel(o, PayProviderHupijiao, channel); err != nil {
		return err
	}
	gateway, appid, secret := cfg.hupijiaoCreds(channel)
	params := map[string]string{
		"version":        "1.1",
		"appid":          appid,
		"trade_order_id": o.OrderNo,
		"total_fee":      moneyYuan(o.Total),
		"title":          truncateRunes(o.Title, 100),
		"time":           strconv.FormatInt(time.Now().Unix(), 10),
		"notify_url":     a.payNotifyURL(PayProviderHupijiao),
		"return_url":     a.payReturnURL(PayProviderHupijiao, o.OrderNo),
		"nonce_str":      randomHex(16),
		"plugins":        "gocms",
	}
	params["hash"] = paySign(params, secret)

	body, err := json.Marshal(params)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(c.Request.Context(), http.MethodPost, gateway, strings.NewReader(string(body)))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json;charset=UTF-8")
	client := &http.Client{Timeout: 10 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return fmt.Errorf("无法连接支付网关")
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return fmt.Errorf("读取支付网关响应失败")
	}

	var out hupijiaoResponse
	dec := json.NewDecoder(strings.NewReader(string(raw)))
	dec.UseNumber()
	if err := dec.Decode(&out); err != nil {
		return fmt.Errorf("支付网关返回了无法解析的内容")
	}
	if !errcodeIsZero(out.Errcode) {
		msg := strings.TrimSpace(out.Errmsg)
		if msg == "" {
			msg = "网关拒绝下单"
		}
		return fmt.Errorf("%s", msg)
	}

	payURL := out.URL
	qrcode := out.URLQrcode
	if out.Data != nil {
		if payURL == "" {
			payURL = out.Data.URL
		}
		if qrcode == "" {
			qrcode = out.Data.URLQrcode
		}
	}
	// 手机端直接跳支付页；PC 端优先渲染二维码，省得跳出站外。
	mobile := isMobileUA(c.GetHeader("User-Agent"))
	if payURL != "" && (qrcode == "" || mobile) {
		c.Redirect(http.StatusFound, payURL)
		return nil
	}
	if qrcode == "" {
		return fmt.Errorf("支付网关没有返回支付地址")
	}
	a.publicRender(c, http.StatusOK, "front/pay_qr", gin.H{
		"title":    "扫码支付 " + o.OrderNo,
		"active":   "shop",
		"order":    *o,
		"qrcode":   qrcode,
		"provider": payProviderName(PayProviderHupijiao),
	})
	return nil
}

// isMobileUA 粗判手机浏览器，用来决定跳到网关支付页还是留在本站出二维码。
func isMobileUA(ua string) bool {
	ua = strings.ToLower(ua)
	for _, marker := range []string{"iphone", "ipod", "android", "mobile", "micromessenger", "harmonyos"} {
		if strings.Contains(ua, marker) {
			return true
		}
	}
	return false
}

// payNotify 按网关分发异步通知。
func (a *App) payNotify(c *gin.Context) {
	switch strings.TrimSpace(c.Param("provider")) {
	case PayProviderEpay:
		a.payNotifyEpay(c)
	case PayProviderHupijiao:
		a.payNotifyHupijiao(c)
	default:
		c.String(http.StatusNotFound, "unknown provider")
	}
}

// payNotifyEpay 处理易支付异步通知（GET 或 POST 都接受）。
func (a *App) payNotifyEpay(c *gin.Context) {
	cfg := a.payConfig()
	// 关闭开关只影响新发起的支付；已经付出去的钱仍要能落账。
	if cfg.EpayKey == "" {
		c.String(http.StatusOK, "fail")
		return
	}
	params := requestParams(c)
	if params["sign_type"] != "" && !strings.EqualFold(params["sign_type"], "MD5") {
		c.String(http.StatusOK, "fail")
		return
	}
	if !payVerify(params, cfg.EpayKey, "sign") {
		log.Printf("易支付回调验签失败: out_trade_no=%s", params["out_trade_no"])
		c.String(http.StatusOK, "fail")
		return
	}
	if params["pid"] != "" && cfg.EpayPid != "" && params["pid"] != cfg.EpayPid {
		c.String(http.StatusOK, "fail")
		return
	}
	if !strings.EqualFold(params["trade_status"], "TRADE_SUCCESS") {
		c.String(http.StatusOK, "fail")
		return
	}
	if _, err := a.completePay(PayProviderEpay, params["out_trade_no"], params["trade_no"], params["type"], params["money"]); err != nil {
		log.Printf("易支付回调处理失败: %v", err)
		c.String(http.StatusOK, "fail")
		return
	}
	c.String(http.StatusOK, "success")
}

// payNotifyHupijiao 处理虎皮椒异步通知（POST 表单）。
func (a *App) payNotifyHupijiao(c *gin.Context) {
	cfg := a.payConfig()
	if len(cfg.hupijiaoChannels()) == 0 {
		c.String(http.StatusOK, "fail")
		return
	}
	params := requestParams(c)
	// 支付宝与微信是两个独立通道，各用各的密钥；按订单记录的渠道验签，
	// 没有记录（老订单）时依次尝试两个已配置的通道。
	channel := ""
	if o, err := a.orderByNo(params["trade_order_id"]); err == nil && (o.PayChannel == PayChannelAlipay || o.PayChannel == PayChannelWxpay) {
		channel = o.PayChannel
	}
	verifyChannel := func(ch string) bool {
		_, appid, secret := cfg.hupijiaoCreds(ch)
		if secret == "" {
			return false
		}
		if !payVerify(params, secret, "hash") {
			return false
		}
		return params["appid"] == "" || appid == "" || params["appid"] == appid
	}
	if channel != "" {
		if !verifyChannel(channel) {
			channel = ""
		}
	} else {
		for _, ch := range []string{PayChannelAlipay, PayChannelWxpay} {
			if verifyChannel(ch) {
				channel = ch
				break
			}
		}
	}
	if channel == "" {
		log.Printf("虎皮椒回调验签失败: trade_order_id=%s", params["trade_order_id"])
		c.String(http.StatusOK, "fail")
		return
	}
	switch strings.ToUpper(params["status"]) {
	case "OD":
		// 正常支付完成，继续处理。
	case "CD", "RD":
		// 已退款 / 退款中，不改订单状态，但要应答成功避免重复推送。
		c.String(http.StatusOK, "success")
		return
	default:
		c.String(http.StatusOK, "fail")
		return
	}
	if _, err := a.completePay(PayProviderHupijiao, params["trade_order_id"], params["transaction_id"], channel, params["total_fee"]); err != nil {
		log.Printf("虎皮椒回调处理失败: %v", err)
		c.String(http.StatusOK, "fail")
		return
	}
	c.String(http.StatusOK, "success")
}

// requestParams 把 query 与表单参数合成一个字符串映射（取第一个值）。
func requestParams(c *gin.Context) map[string]string {
	_ = c.Request.ParseForm()
	out := make(map[string]string, len(c.Request.Form)+len(c.Request.URL.Query()))
	for k, v := range c.Request.URL.Query() {
		if len(v) > 0 {
			out[k] = v[0]
		}
	}
	for k, v := range c.Request.PostForm {
		if len(v) > 0 {
			out[k] = v[0]
		}
	}
	return out
}

// completePay 校验订单、金额与来源后把订单置为已付款。
// 返回 true 表示本次真的改了状态，false 表示重复通知（幂等）。
func (a *App) completePay(provider, orderNo, tradeNo, channel, amountYuan string) (bool, error) {
	orderNo = strings.TrimSpace(orderNo)
	if orderNo == "" {
		return false, fmt.Errorf("缺少商户订单号")
	}
	o, err := a.orderByNo(orderNo)
	if err != nil {
		return false, fmt.Errorf("订单不存在: %s", orderNo)
	}
	if o.Provider != "" && o.Provider != provider {
		return false, fmt.Errorf("订单 %s 的支付来源是 %s，与回调 %s 不符", orderNo, o.Provider, provider)
	}
	// 金额必须参与核对：空金额意味着一分钱都没对上，不能跳过校验。
	// 否则支付网关漏传金额（或被伪造回调省掉金额参数）时，订单会绕过
	// 金额比对直接变成已付款，等于白拿订单。
	paid := parseYuanToCents(amountYuan)
	if paid < 0 || paid != o.Total {
		return false, fmt.Errorf("订单 %s 金额不符：回调 %q，应付 %s", orderNo, amountYuan, moneyYuan(o.Total))
	}
	if o.Status != OrderPending {
		if o.Status == OrderPaid || o.Status == OrderShipped || o.Status == OrderDone {
			// 已经在处理中或已完成，算重复通知。
			return false, nil
		}
		return false, fmt.Errorf("订单 %s 当前状态 %s 不能标记为已付款", orderNo, o.Status)
	}

	now := time.Now()
	updates := map[string]any{
		"status":   OrderPaid,
		"trade_no": truncateRunes(tradeNo, 128),
		"paid_at":  &now,
		"provider": provider,
	}
	if channel != "" {
		updates["pay_channel"] = truncateRunes(channel, 20)
	}
	res := a.db.Model(&Order{}).Where("id = ? AND status = ?", o.ID, OrderPending).Updates(updates)
	if res.Error != nil {
		return false, res.Error
	}
	if res.RowsAffected == 0 {
		// 并发下已被另一条通知处理，视为重复。
		return false, nil
	}
	// 通知下单用户：订单已到账。
	o.Status = OrderPaid
	o.PaidAt = &now
	o.Provider = provider
	o.TradeNo = truncateRunes(tradeNo, 128)
	if channel != "" {
		o.PayChannel = truncateRunes(channel, 20)
	}
	a.notifyOrderStatus(o)
	return true, nil
}

// payReturn 支付完成后浏览器回跳。这里只做提示，是否真正到账以异步通知为准。
func (a *App) payReturn(c *gin.Context) {
	u := a.CurrentUser(c)
	orderNo := strings.TrimSpace(c.Query("order"))
	if u == nil || orderNo == "" {
		c.Redirect(http.StatusFound, "/orders")
		return
	}
	o, err := a.orderByNo(orderNo)
	if err != nil || (o.UserID != u.ID && !a.can(u, RoleAuthor)) {
		c.Redirect(http.StatusFound, "/orders")
		return
	}
	if o.Status == OrderPending {
		a.SetFlash(c, "info", "支付结果确认中，到账后订单会自动变成「已付款」。")
	} else {
		a.SetFlash(c, "success", "支付成功，订单已更新。")
	}
	c.Redirect(http.StatusFound, o.URL())
}

// payStatus 给二维码页轮询用：返回订单当前状态。
func (a *App) payStatus(c *gin.Context) {
	u := a.CurrentUser(c)
	if u == nil {
		c.JSON(http.StatusUnauthorized, gin.H{"error": "请先登录"})
		return
	}
	o, err := a.orderByNo(strings.TrimSpace(c.Param("no")))
	if err != nil || o.UserID != u.ID {
		c.JSON(http.StatusNotFound, gin.H{"error": "订单不存在"})
		return
	}
	c.JSON(http.StatusOK, gin.H{"status": o.Status, "paid": o.Status != OrderPending && o.Status != OrderCanceled})
}

// orderByNo 按订单号取订单。
func (a *App) orderByNo(no string) (*Order, error) {
	var o Order
	if no == "" {
		return nil, gorm.ErrRecordNotFound
	}
	if err := a.db.Preload("Product").Where("order_no = ?", no).First(&o).Error; err != nil {
		return nil, err
	}
	return &o, nil
}
