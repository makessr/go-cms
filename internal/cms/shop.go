package cms

import (
	"errors"
	"fmt"
	"html/template"
	"log"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

// 商品状态。
const (
	ProductPublish = "publish"
	ProductDraft   = "draft"
)

// 订单状态。订单只能按 orderTransitions 里的方向推进，不能回退：
// 待处理 → 已付款 → 已发货 → 已完成；未发货前可以取消或退款，退款后为终态。
const (
	OrderPending  = "pending"  // 待处理
	OrderPaid     = "paid"     // 已付款
	OrderShipped  = "shipped"  // 已发货 / 已交付
	OrderDone     = "done"     // 已完成
	OrderCanceled = "canceled" // 已取消
	OrderRefunded = "refunded" // 已退款
)

// orderTransitions 定义每个状态允许的下一步。没有列出的流转一律拒绝，
// 这样已付款订单不会被改回待处理而重复收款，已取消/已退款也不会被重新激活。
var orderTransitions = map[string][]string{
	OrderPending:  {OrderPaid, OrderCanceled},
	OrderPaid:     {OrderShipped, OrderRefunded},
	OrderShipped:  {OrderDone, OrderRefunded},
	OrderDone:     {OrderRefunded},
	OrderCanceled: {},
	OrderRefunded: {},
}

// canOrderTransition 判断订单能否从 from 推进到 to。
func canOrderTransition(from, to string) bool {
	for _, next := range orderTransitions[from] {
		if next == to {
			return true
		}
	}
	return false
}

// orderNextStatuses 返回后台可以选择的下一步状态；终态返回空列表。
func orderNextStatuses(status string) []string {
	next := orderTransitions[status]
	out := make([]string, len(next))
	copy(out, next)
	return out
}

// 商品类型：实物要走物流，虚拟商品由站长私下发放（兑换码、文件等）。
const (
	ProductPhysical = "physical"
	ProductVirtual  = "virtual"
)

// Product 商城商品。
type Product struct {
	ID          uint   `gorm:"primaryKey" json:"id"`
	Title       string `gorm:"size:200;not null" json:"title"`
	Slug        string `gorm:"size:191;uniqueIndex;not null" json:"slug"`
	Summary     string `gorm:"size:500" json:"summary"`
	Description string `gorm:"type:text" json:"description"`
	Format      string `gorm:"size:10;default:markdown" json:"format"`
	Price       int64  `gorm:"default:0" json:"price"` // 单位：分
	Cover       string `gorm:"size:500" json:"cover"`
	Kind        string `gorm:"size:20;default:physical" json:"kind"`
	Stock       int    `gorm:"default:-1" json:"stock"` // -1 表示不限量
	Status      string `gorm:"size:20;index;default:draft" json:"status"`
	SortOrder   int    `gorm:"default:0" json:"sort_order"`
	// WeightGrams 商品重量（克），用于按重量计费；0 表示未填，按 1000 克计。
	WeightGrams int       `gorm:"default:0" json:"weight_grams"`
	CreatedAt   time.Time `json:"created_at"`
	UpdatedAt   time.Time `json:"updated_at"`
}

// URL 返回商品详情地址。
func (p Product) URL() string { return "/shop/" + p.Slug }

// IsPublished 判断商品是否上架。
func (p Product) IsPublished() bool { return p.Status == ProductPublish }

// SoldOut 判断是否售罄；-1 表示不限量，永远不售罄。
func (p Product) SoldOut() bool { return p.Stock == 0 }

// IsVirtual 判断是否虚拟商品。
func (p Product) IsVirtual() bool { return p.Kind == ProductVirtual }

// KindName 返回商品类型的中文名。
func (p Product) KindName() string {
	if p.IsVirtual() {
		return "虚拟商品"
	}
	return "实物商品"
}

// Order 商城订单。金额字段都用「分」，避免浮点误差。
type Order struct {
	ID        uint    `gorm:"primaryKey"`
	OrderNo   string  `gorm:"size:32;uniqueIndex;not null"`
	ProductID uint    `gorm:"index;not null"`
	Product   Product `gorm:"foreignKey:ProductID"`
	UserID    uint    `gorm:"index;not null"`
	User      User    `gorm:"foreignKey:UserID"`
	// Title/UnitPrice/Quantity 保留为「首件商品」的快照，兼容旧数据与旧模板；
	// 多商品订单的完整商品在 Items 里。
	Title     string `gorm:"size:200"`
	UnitPrice int64  `gorm:"default:0"`
	Quantity  int    `gorm:"default:1"`
	// Items 是订单的商品明细，订单金额之和以它为准。
	Items []OrderItem `gorm:"foreignKey:OrderID"`
	// Total 是实付金额 = 商品金额 + 运费 - 优惠（不低于 0）。
	Total       int64  `gorm:"default:0"`
	ShippingFee int64  `gorm:"default:0"` // 运费，单位：分
	CouponCode  string `gorm:"size:64"`   // 下单时使用的优惠码，空表示未用券
	Discount    int64  `gorm:"default:0"` // 优惠金额，单位：分
	Contact     string `gorm:"size:100"`
	Phone       string `gorm:"size:50"`
	Address     string `gorm:"size:500"`
	// Province 是下单时的省级行政区快照，用于运费模板命中地区。
	Province string `gorm:"size:40"`
	// ShipWeightGrams 是下单时的计费重量快照（克），虚拟商品不计入。
	ShipWeightGrams int    `gorm:"default:0"`
	Note            string `gorm:"type:text"`
	Status          string `gorm:"size:20;index;default:pending"`
	AdminNote       string `gorm:"type:text"`

	// 物流信息：管理员发货时填写，前台订单详情展示；更改后立即生效。
	Carrier    string `gorm:"size:64"`
	TrackingNo string `gorm:"size:64"`
	ShippedAt  *time.Time

	// 在线支付相关：下单时选中的网关、网关交易号、支付渠道与到账时间。
	Provider   string `gorm:"size:20"`
	PayChannel string `gorm:"size:20"`
	TradeNo    string `gorm:"size:128"`
	PaidAt     *time.Time

	// 退款记录：金额单位同样是分。RefundFrom 保存退款前的状态，
	// 用于在前台进度条上还原「发货后退款」还是「付款后未发货退款」。
	RefundedAt    *time.Time
	RefundAmount  int64  `gorm:"default:0"`
	RefundNote    string `gorm:"type:text"`
	RefundFrom    string `gorm:"size:20"`
	RefundedBy    string `gorm:"size:100"`
	StockRestored bool   `gorm:"default:false"` // 库存是否已经回补，避免重复加库存

	// 用户发起的退款申请（人工处理）：只记录申请，实际退款仍由后台确认。
	RefundRequestedAt *time.Time
	RefundRequestNote string `gorm:"type:text"`

	CreatedAt time.Time
	UpdatedAt time.Time
}

// URL 返回订单详情地址。
func (o Order) URL() string { return "/orders/" + o.OrderNo }

// GoodsAmount 返回订单的商品金额（各行小计之和），不含运费与优惠。
// 没有明细的旧订单回退到「单价 × 数量」。
func (o Order) GoodsAmount() int64 {
	if len(o.Items) == 0 {
		return o.UnitPrice * int64(o.Quantity)
	}
	var sum int64
	for _, item := range o.Items {
		sum += item.Subtotal
	}
	return sum
}

// ItemCount 返回订单里的商品总件数，用于列表页展示。
func (o Order) ItemCount() int {
	if len(o.Items) == 0 {
		return o.Quantity
	}
	count := 0
	for _, item := range o.Items {
		count += item.Quantity
	}
	return count
}

// shippingFeeFor 按站点设置计算订单运费：商品金额达到免运费门槛时不收运费。
// shop_free_shipping 为 0 表示不设门槛；商品金额为 0 时也不收运费。
func shippingFeeFor(goods int64, site SiteSettings) int64 {
	if goods <= 0 || site.ShopShippingFee <= 0 {
		return 0
	}
	if site.ShopFreeShipping > 0 && goods >= site.ShopFreeShipping {
		return 0
	}
	return site.ShopShippingFee
}

// orderStatusName 返回订单状态的中文名。
func orderStatusName(s string) string {
	switch s {
	case OrderPending:
		return "待处理"
	case OrderPaid:
		return "已付款"
	case OrderShipped:
		return "已发货"
	case OrderDone:
		return "已完成"
	case OrderCanceled:
		return "已取消"
	case OrderRefunded:
		return "已退款"
	}
	return s
}

// orderStatuses 列出后台可选的订单状态。
func orderStatuses() []string {
	return []string{OrderPending, OrderPaid, OrderShipped, OrderDone, OrderCanceled, OrderRefunded}
}

// formatMoney 把「分」格式化成带千分位的金额，例如 129900 → ¥1,299.00。
func formatMoney(cents int64) string {
	sign := ""
	if cents < 0 {
		sign = "-"
		cents = -cents
	}
	yuan := cents / 100
	rest := cents % 100
	d := strconv.FormatInt(yuan, 10)
	var b strings.Builder
	for i, r := range d {
		if i > 0 && (len(d)-i)%3 == 0 {
			b.WriteByte(',')
		}
		b.WriteRune(r)
	}
	return fmt.Sprintf("%s¥%s.%02d", sign, b.String(), rest)
}

// parseMoney 把「129」「129.9」「¥1,299.00」这类输入解析成「分」。
func parseMoney(raw string) (int64, error) {
	s := strings.TrimSpace(raw)
	s = strings.NewReplacer("¥", "", "￥", "", ",", "", " ", "").Replace(s)
	if s == "" {
		return 0, nil
	}
	neg := strings.HasPrefix(s, "-")
	s = strings.TrimPrefix(s, "-")
	parts := strings.SplitN(s, ".", 2)
	yuan, err := strconv.ParseInt(parts[0], 10, 64)
	if err != nil || yuan < 0 {
		return 0, fmt.Errorf("价格格式不正确")
	}
	var cents int64
	if len(parts) == 2 && parts[1] != "" {
		frac := parts[1]
		if len(frac) > 2 {
			frac = frac[:2]
		}
		for len(frac) < 2 {
			frac += "0"
		}
		cents, err = strconv.ParseInt(frac, 10, 64)
		if err != nil || cents < 0 {
			return 0, fmt.Errorf("价格格式不正确")
		}
	}
	total := yuan*100 + cents
	if neg {
		total = -total
	}
	return total, nil
}

// newOrderNo 生成订单号：日期 + 6 位随机十六进制，方便肉眼核对下单时间。
func newOrderNo() string {
	return "OD" + time.Now().Format("20060102") + strings.ToUpper(randomHex(3))
}

// uniqueProductSlug 保证商品地址唯一；传 id>0 时排除自身。
func (a *App) uniqueProductSlug(id uint, base string) string {
	if base == "" {
		base = "product-" + randomHex(3)
	}
	slug := base
	for i := 2; i < 500; i++ {
		var count int64
		q := a.db.Model(&Product{}).Where("slug = ?", slug)
		if id > 0 {
			q = q.Where("id <> ?", id)
		}
		if err := q.Count(&count).Error; err != nil {
			return slug
		}
		if count == 0 {
			return slug
		}
		slug = fmt.Sprintf("%s-%d", base, i)
	}
	return base + "-" + randomHex(3)
}

// shopList 前台商城首页：只列已上架商品。
func (a *App) shopList(c *gin.Context) {
	site := a.SiteSettings()
	if !site.ShopEnabled {
		a.publicNotFound(c)
		return
	}
	perPage := site.ShopPerPage
	if perPage < 1 || perPage > 60 {
		perPage = 12
	}

	var total int64
	a.db.Model(&Product{}).Where("status = ?", ProductPublish).Count(&total)
	pager := a.paginate(c, atoiDefault(c.Query("page"), 1), perPage, int(total))

	var products []Product
	a.db.Where("status = ?", ProductPublish).
		Order("sort_order asc, id desc").
		Limit(perPage).Offset((pager.Page - 1) * perPage).
		Find(&products)

	a.publicRender(c, http.StatusOK, "front/shop", gin.H{
		"title":       "商城",
		"active":      "shop",
		"products":    products,
		"pagination":  pager,
		"total":       total,
		"hotProducts": a.hotProducts(5),
	})
}

// HotProduct 是侧栏热销榜的一项，额外带上销量。
type HotProduct struct {
	Product
	Sold int64
}

// hotProducts 按已付款订单的销量排前几名；销量不足时用最新上架商品补齐，
// 这样商城空置或刚开业时侧栏也不会空着。
func (a *App) hotProducts(limit int) []HotProduct {
	if limit <= 0 {
		return nil
	}
	type soldRow struct {
		ProductID uint
		Sold      int64
	}
	var rows []soldRow
	a.db.Model(&OrderItem{}).
		Select("order_items.product_id AS product_id, SUM(order_items.quantity) AS sold").
		Joins("JOIN orders ON orders.id = order_items.order_id").
		Where("orders.status IN ?", []string{OrderPaid, OrderShipped, OrderDone}).
		Group("order_items.product_id").
		Order("sold DESC").
		Limit(limit * 3).
		Scan(&rows)

	out := make([]HotProduct, 0, limit)
	seen := make(map[uint]bool, limit)
	for _, r := range rows {
		if len(out) >= limit {
			break
		}
		var p Product
		if err := a.db.Where("id = ? AND status = ?", r.ProductID, ProductPublish).First(&p).Error; err != nil {
			continue
		}
		out = append(out, HotProduct{Product: p, Sold: r.Sold})
		seen[p.ID] = true
	}
	if len(out) < limit {
		var extra []Product
		a.db.Where("status = ?", ProductPublish).
			Order("sort_order asc, id desc").
			Limit(limit * 2).
			Find(&extra)
		for _, p := range extra {
			if len(out) >= limit {
				break
			}
			if seen[p.ID] {
				continue
			}
			out = append(out, HotProduct{Product: p})
		}
	}
	return out
}

// shopProduct 商品详情页，同时给出下单表单。
func (a *App) shopProduct(c *gin.Context) {
	site := a.SiteSettings()
	if !site.ShopEnabled {
		a.publicNotFound(c)
		return
	}
	slug := strings.TrimSpace(c.Param("slug"))
	var p Product
	if slug == "" || a.db.Where("slug = ? AND status = ?", slug, ProductPublish).First(&p).Error != nil {
		a.publicNotFound(c)
		return
	}

	// 运费按「省份 + 重量」计算；没有配置任何运费模板时回退到全站统一运费。
	zones := a.enabledShippingZones()
	data := gin.H{
		"title":    p.Title,
		"active":   "shop",
		"product":  p,
		"seo":      a.seoProduct(c, p),
		"jsonLD":   productJSONLD(p, site),
		"payReady": a.payConfig().ready(),
		"payName":  payProviderName(a.payConfig().provider()),
		// 表单默认值，避免未登录或没有历史订单时模板渲染出空值标记。
		"contact":       "",
		"phone":         "",
		"address":       "",
		"province":      "",
		"coupon":        "",
		"provinces":     chinaProvinces,
		"hasZones":      len(zones) > 0,
		"needsProvince": len(zones) > 0 && !p.IsVirtual(),
	}
	if u := a.CurrentUser(c); u != nil {
		// 上次下单填过的联系方式直接回填，省得重复输入。
		var last Order
		if a.db.Where("user_id = ?", u.ID).Order("id desc").First(&last).Error == nil {
			data["contact"] = last.Contact
			data["phone"] = last.Phone
			data["address"] = last.Address
			data["province"] = last.Province
		}
	}
	// 详情页侧栏同样用热销榜，但把当前商品排除掉。
	hot := a.hotProducts(6)
	others := make([]HotProduct, 0, len(hot))
	for _, hp := range hot {
		if hp.ID == p.ID {
			continue
		}
		others = append(others, hp)
		if len(others) >= 5 {
			break
		}
	}
	data["hotProducts"] = others
	a.publicRender(c, http.StatusOK, "front/shop_product", data)
}

// shopOrderCreate 提交订单。库存有限时在同一个事务里扣减，避免超卖。
func (a *App) shopOrderCreate(c *gin.Context) {
	site := a.SiteSettings()
	if !site.ShopEnabled {
		a.publicNotFound(c)
		return
	}
	slug := strings.TrimSpace(c.Param("slug"))
	var p Product
	if slug == "" || a.db.Where("slug = ? AND status = ?", slug, ProductPublish).First(&p).Error != nil {
		a.publicNotFound(c)
		return
	}

	u := a.CurrentUser(c)
	if u == nil {
		a.SetFlash(c, "error", "请先登录后再下单")
		c.Redirect(http.StatusFound, "/login?next="+p.URL())
		return
	}

	qty := atoiDefault(c.PostForm("quantity"), 1)
	contact := strings.TrimSpace(c.PostForm("contact"))
	phone := strings.TrimSpace(c.PostForm("phone"))
	address := strings.TrimSpace(c.PostForm("address"))
	province := strings.TrimSpace(c.PostForm("province"))
	note := strings.TrimSpace(c.PostForm("note"))
	couponInput := strings.TrimSpace(c.PostForm("coupon"))
	zones := a.enabledShippingZones()

	renderErr := func(msg string) {
		a.publicRender(c, http.StatusBadRequest, "front/shop_product", gin.H{
			"title":         p.Title,
			"active":        "shop",
			"product":       p,
			"seo":           a.seoProduct(c, p),
			"jsonLD":        productJSONLD(p, site),
			"error":         msg,
			"contact":       contact,
			"phone":         phone,
			"address":       address,
			"province":      province,
			"note":          note,
			"qty":           qty,
			"coupon":        couponInput,
			"provinces":     chinaProvinces,
			"hasZones":      len(zones) > 0,
			"needsProvince": len(zones) > 0 && !p.IsVirtual(),
		})
	}

	if p.SoldOut() {
		renderErr("这件商品已经售罄了。")
		return
	}
	if qty < 1 || qty > 9 {
		renderErr("数量请填 1 到 9 之间。")
		return
	}
	if n := len([]rune(contact)); n < 2 || n > 50 {
		renderErr("请填写称呼（2–50 个字），方便站长联系你。")
		return
	}
	if n := len([]rune(phone)); n < 5 || n > 30 {
		renderErr("请填写有效的手机号或联系方式。")
		return
	}
	if !p.IsVirtual() && len([]rune(address)) < 5 {
		renderErr("实物商品需要填写收货地址（不少于 5 个字）。")
		return
	}
	if len([]rune(note)) > 500 {
		renderErr("备注请控制在 500 字以内。")
		return
	}

	order, err := a.createOrder(orderInput{
		UserID:     u.ID,
		Lines:      []orderLineInput{{ProductID: p.ID, Quantity: qty}},
		Contact:    contact,
		Phone:      phone,
		Address:    address,
		Province:   province,
		Note:       note,
		CouponCode: couponInput,
	}, site)
	if err != nil {
		if err == errStockShort {
			renderErr("库存不足，换个小一点的数量试试。")
			return
		}
		var reject orderReject
		if errors.As(err, &reject) {
			renderErr(reject.reason)
			return
		}
		var couponErr couponReject
		if errors.As(err, &couponErr) {
			renderErr(couponErr.reason)
			return
		}
		log.Printf("创建订单失败: %v", err)
		renderErr("下单失败，请稍后重试。")
		return
	}
	a.finishOrder(c, order)
}

// errStockShort 表示扣库存时发现数量不够。
var errStockShort = fmt.Errorf("库存不足")

// myOrders 当前登录用户的下单记录。
func (a *App) myOrders(c *gin.Context) {
	u := a.CurrentUser(c)
	if u == nil {
		a.SetFlash(c, "error", "请先登录后查看订单")
		c.Redirect(http.StatusFound, "/login?next=/orders")
		return
	}
	if !a.SiteSettings().ShopEnabled {
		a.publicNotFound(c)
		return
	}

	status := c.Query("status")
	if status != "" && !validOrderStatus(status) {
		status = ""
	}
	const perPage = 10

	q := a.db.Model(&Order{}).Where("user_id = ?", u.ID)
	if status != "" {
		q = q.Where("status = ?", status)
	}
	var total int64
	q.Count(&total)
	pager := a.paginate(c, atoiDefault(c.Query("page"), 1), perPage, int(total))

	listQ := a.db.Preload("Product").Preload("Items").Where("user_id = ?", u.ID)
	if status != "" {
		listQ = listQ.Where("status = ?", status)
	}
	var orders []Order
	listQ.Order("created_at desc, id desc").
		Limit(perPage).Offset((pager.Page - 1) * perPage).Find(&orders)

	// 每个状态的数量用于筛选条上的计数。
	counts := map[string]int64{}
	type row struct {
		Status string
		Cnt    int64
	}
	var rows []row
	a.db.Model(&Order{}).Where("user_id = ?", u.ID).
		Select("status, count(*) as cnt").Group("status").Scan(&rows)
	for _, r := range rows {
		counts[r.Status] = r.Cnt
	}

	a.publicRender(c, http.StatusOK, "front/orders", gin.H{
		"title":      "我的订单",
		"active":     "shop",
		"orders":     orders,
		"total":      total,
		"status":     status,
		"statuses":   orderStatuses(),
		"counts":     counts,
		"pagination": pager,
	})
}

// orderDetail 订单详情：只有下单人和工作人员能看。
func (a *App) orderDetail(c *gin.Context) {
	u := a.CurrentUser(c)
	if u == nil {
		a.SetFlash(c, "error", "请先登录后查看订单")
		c.Redirect(http.StatusFound, "/login?next=/orders")
		return
	}
	var o Order
	if err := a.db.Preload("Product").Preload("Items").Where("order_no = ?", strings.TrimSpace(c.Param("no"))).First(&o).Error; err != nil {
		a.publicNotFound(c)
		return
	}
	a.decorateOrderItems(o.Items)
	if o.UserID != u.ID && !a.can(u, RoleAuthor) {
		a.publicNotFound(c)
		return
	}

	cfg := a.payConfig()
	owner := o.UserID == u.ID
	a.publicRender(c, http.StatusOK, "front/order", gin.H{
		"title":    "订单 " + o.OrderNo,
		"active":   "shop",
		"order":    o,
		"isStaff":  a.can(u, RoleAuthor),
		"timeline": orderTimeline(o),
		"canPay":   o.Status == OrderPending && owner && cfg.ready() && o.Total > 0,
		"payChannels": func() []string {
			if cfg.provider() == PayProviderHupijiao {
				return cfg.hupijiaoChannels()
			}
			return nil
		}(),
		"canCancel":        owner && o.Status == OrderPending,
		"canRequestRefund": owner && o.RefundRequestedAt == nil && canOrderTransition(o.Status, OrderRefunded),
		"refundRequested":  o.RefundRequestedAt != nil,
		"payEnabled":       cfg.Enabled,
		"payName":          payProviderName(o.Provider),
	})
}

// orderCancel 允许买家取消尚未付款的订单：库存与优惠券按 transitionOrder 的规则退回。
func (a *App) orderCancel(c *gin.Context) {
	u := a.CurrentUser(c)
	if u == nil {
		c.Redirect(http.StatusFound, "/login?next=/orders")
		return
	}
	var o Order
	if err := a.db.Where("order_no = ?", strings.TrimSpace(c.Param("no"))).First(&o).Error; err != nil || o.UserID != u.ID {
		a.publicNotFound(c)
		return
	}
	if o.Status != OrderPending {
		a.SetFlash(c, "error", "只有待付款的订单可以取消")
		c.Redirect(http.StatusFound, o.URL())
		return
	}
	if err := a.transitionOrder(&o, OrderCanceled, "", "", 0, u.Username, false); err != nil {
		a.SetFlash(c, "error", "取消失败："+err.Error())
	} else {
		a.SetFlash(c, "success", "订单已取消，库存与优惠券已退回")
		var fresh Order
		if err := a.db.First(&fresh, o.ID).Error; err == nil {
			a.notifyOrderStatus(&fresh)
		}
	}
	c.Redirect(http.StatusFound, o.URL())
}

// orderRefundRequest 记录买家的退款申请；实际退款仍由后台人工确认后操作。
func (a *App) orderRefundRequest(c *gin.Context) {
	u := a.CurrentUser(c)
	if u == nil {
		c.Redirect(http.StatusFound, "/login?next=/orders")
		return
	}
	var o Order
	if err := a.db.Where("order_no = ?", strings.TrimSpace(c.Param("no"))).First(&o).Error; err != nil || o.UserID != u.ID {
		a.publicNotFound(c)
		return
	}
	if o.RefundRequestedAt != nil {
		a.SetFlash(c, "info", "退款申请已提交过，站长会尽快处理")
		c.Redirect(http.StatusFound, o.URL())
		return
	}
	if !canOrderTransition(o.Status, OrderRefunded) {
		a.SetFlash(c, "error", "当前状态不能申请退款")
		c.Redirect(http.StatusFound, o.URL())
		return
	}

	note := truncateRunes(strings.TrimSpace(c.PostForm("note")), 500)
	now := time.Now()
	res := a.db.Model(&Order{}).
		Where("id = ? AND refund_requested_at IS NULL", o.ID).
		Updates(map[string]any{"refund_requested_at": &now, "refund_request_note": note})
	if res.Error != nil {
		a.SetFlash(c, "error", "提交失败，请稍后再试")
	} else if res.RowsAffected == 0 {
		a.SetFlash(c, "info", "退款申请已提交过，站长会尽快处理")
	} else {
		a.SetFlash(c, "success", "退款申请已提交，站长会尽快处理")
	}
	c.Redirect(http.StatusFound, o.URL())
}

// orderStep 是订单进度里的一步。
type orderStep struct {
	Label string
	Done  bool
}

// orderTimeline 把订单状态翻译成四步进度。退款是订单的终态，
// 但退款前的进度仍按 RefundFrom 还原，避免「发货后退款」看起来像没发过货。
func orderTimeline(o Order) []orderStep {
	paid := o.Status == OrderPaid || o.Status == OrderShipped || o.Status == OrderDone || o.Status == OrderRefunded
	shipped := o.Status == OrderShipped || o.Status == OrderDone ||
		(o.Status == OrderRefunded && (o.RefundFrom == OrderShipped || o.RefundFrom == OrderDone))
	done := o.Status == OrderDone || (o.Status == OrderRefunded && o.RefundFrom == OrderDone)
	return []orderStep{
		{Label: "已下单", Done: true},
		{Label: "已付款", Done: paid},
		{Label: "已发货", Done: shipped},
		{Label: "已完成", Done: done},
	}
}

// 后台：商品管理

func (a *App) adminProducts(c *gin.Context) {
	var products []Product
	a.db.Order("sort_order asc, id desc").Limit(300).Find(&products)

	var publishCount, draftCount int64
	a.db.Model(&Product{}).Where("status = ?", ProductPublish).Count(&publishCount)
	a.db.Model(&Product{}).Where("status = ?", ProductDraft).Count(&draftCount)

	a.adminRender(c, http.StatusOK, "admin/products", gin.H{
		"title":        "商品",
		"active":       "shop",
		"products":     products,
		"publishCount": publishCount,
		"draftCount":   draftCount,
	})
}

func (a *App) adminProductNew(c *gin.Context) {
	a.adminRender(c, http.StatusOK, "admin/product_form", gin.H{
		"title":  "新建商品",
		"active": "shop",
		"isNew":  true,
		"product": &Product{
			Status: ProductPublish,
			Kind:   ProductPhysical,
			Stock:  -1,
		},
		"priceText": "",
	})
}

func (a *App) adminProductEdit(c *gin.Context) {
	id := parseUint(c.Param("id"))
	p := &Product{}
	if id == 0 || a.db.First(p, id).Error != nil {
		a.SetFlash(c, "error", "商品不存在")
		c.Redirect(http.StatusFound, "/admin/shop")
		return
	}
	a.adminRender(c, http.StatusOK, "admin/product_form", gin.H{
		"title":     "编辑商品",
		"active":    "shop",
		"isNew":     false,
		"product":   p,
		"priceText": formatMoneyInput(p.Price),
	})
}

// formatMoneyInput 把「分」还原成表单里好编辑的「元」，例如 12900 → 129。
func formatMoneyInput(cents int64) string {
	if cents <= 0 {
		return ""
	}
	if cents%100 == 0 {
		return strconv.FormatInt(cents/100, 10)
	}
	return fmt.Sprintf("%d.%02d", cents/100, cents%100)
}

// renderProductForm 校验失败时带着原值回填表单。
func (a *App) renderProductForm(c *gin.Context, status int, p *Product, isNew bool, priceText, msg string) {
	a.adminRender(c, status, "admin/product_form", gin.H{
		"title":     "商品",
		"active":    "shop",
		"isNew":     isNew,
		"product":   p,
		"priceText": priceText,
		"error":     msg,
	})
}

func (a *App) adminProductSave(c *gin.Context) {
	id := parseUint(c.PostForm("id"))
	isNew := id == 0

	p := &Product{}
	if !isNew && a.db.First(p, id).Error != nil {
		a.SetFlash(c, "error", "商品不存在")
		c.Redirect(http.StatusFound, "/admin/shop")
		return
	}

	title := truncateRunes(strings.TrimSpace(c.PostForm("title")), 200)
	summary := truncateRunes(strings.TrimSpace(c.PostForm("summary")), 500)
	desc := strings.TrimSpace(c.PostForm("description"))
	priceText := strings.TrimSpace(c.PostForm("price"))
	slugInput := strings.TrimSpace(c.PostForm("slug"))
	stockText := strings.TrimSpace(c.PostForm("stock"))
	cover := localAssetURL(strings.TrimSpace(c.PostForm("cover")))

	kind := c.PostForm("kind")
	if kind != ProductVirtual {
		kind = ProductPhysical
	}
	status := c.PostForm("status")
	if status != ProductDraft {
		status = ProductPublish
	}
	format := normalizePostFormat(c.PostForm("format"))
	if format == FormatHTML {
		desc = sanitizeHTML(desc)
	}

	// 把提交值放回对象，校验失败时可以原样回填。
	p.Title = title
	p.Summary = summary
	p.Description = desc
	p.Format = format
	p.Kind = kind
	p.Status = status
	p.Cover = cover
	p.SortOrder = atoiDefault(c.PostForm("sort_order"), 0)

	price, err := parseMoney(priceText)
	if err != nil {
		a.renderProductForm(c, http.StatusBadRequest, p, isNew, priceText, err.Error())
		return
	}
	p.Price = price

	if stockText == "" {
		p.Stock = -1
	} else {
		stock, err := strconv.Atoi(stockText)
		if err != nil || stock < -1 {
			a.renderProductForm(c, http.StatusBadRequest, p, isNew, priceText, "库存请填 0 或正整数，留空表示不限量。")
			return
		}
		p.Stock = stock
	}

	// 重量单位是克，留空或 0 表示未填，按 1000 克计费。
	weightText := strings.TrimSpace(c.PostForm("weight_grams"))
	if weightText == "" {
		p.WeightGrams = 0
	} else {
		weight, err := strconv.Atoi(weightText)
		if err != nil || weight < 0 || weight > 1000000 {
			a.renderProductForm(c, http.StatusBadRequest, p, isNew, priceText, "重量请填 0–1000000 的整数克，留空或 0 表示按 1000 克计。")
			return
		}
		p.WeightGrams = weight
	}

	if title == "" {
		a.renderProductForm(c, http.StatusBadRequest, p, isNew, priceText, "商品名不能为空。")
		return
	}
	if p.Price < 0 {
		a.renderProductForm(c, http.StatusBadRequest, p, isNew, priceText, "价格不能为负数。")
		return
	}

	base := slugify(slugInput)
	if base == "" {
		if !isNew && p.Slug != "" {
			base = p.Slug
		} else {
			base = slugBase(title)
			if base == "" {
				base = "product-" + randomHex(3)
			}
		}
	}
	p.Slug = a.uniqueProductSlug(p.ID, base)

	if isNew {
		if err := a.db.Create(p).Error; err != nil {
			a.SetFlash(c, "error", "保存失败："+err.Error())
			c.Redirect(http.StatusFound, "/admin/shop")
			return
		}
	} else if err := a.db.Save(p).Error; err != nil {
		a.SetFlash(c, "error", "保存失败："+err.Error())
		c.Redirect(http.StatusFound, "/admin/shop")
		return
	}

	a.SetFlash(c, "success", "商品已保存")
	c.Redirect(http.StatusFound, "/admin/shop")
}

func (a *App) adminProductDelete(c *gin.Context) {
	id := parseUint(c.Param("id"))
	p := &Product{}
	if id == 0 || a.db.First(p, id).Error != nil {
		a.SetFlash(c, "error", "商品不存在")
		c.Redirect(http.StatusFound, "/admin/shop")
		return
	}

	// 有订单的商品不物理删除，改成下架，订单详情里还能看到当时的商品信息。
	// 多商品订单里商品可能不是首件，所以要同时查订单明细。
	var orders int64
	a.db.Model(&OrderItem{}).Where("product_id = ?", p.ID).Count(&orders)
	if orders == 0 {
		a.db.Model(&Order{}).Where("product_id = ?", p.ID).Count(&orders)
	}
	if orders > 0 {
		a.db.Model(p).Update("status", ProductDraft)
		a.SetFlash(c, "success", "该商品有 "+strconv.FormatInt(orders, 10)+" 条订单，已改为下架而不是删除。")
		c.Redirect(http.StatusFound, "/admin/shop")
		return
	}
	if err := a.db.Delete(p).Error; err != nil {
		a.SetFlash(c, "error", "删除失败："+err.Error())
	} else {
		a.SetFlash(c, "success", "商品已删除")
	}
	c.Redirect(http.StatusFound, "/admin/shop")
}

// 后台：订单管理

func (a *App) adminOrders(c *gin.Context) {
	f := parseOrderFilters(c)
	const perPage = 20

	countQ := applyOrderFilters(a.db.Model(&Order{}), f)
	var total int64
	countQ.Count(&total)
	pager := a.paginate(c, atoiDefault(c.Query("page"), 1), perPage, int(total))

	var orders []Order
	listQ := applyOrderFilters(a.db.Preload("User").Preload("Product").Preload("Items"), f)
	listQ.Order("created_at desc, id desc").
		Limit(perPage).Offset((pager.Page - 1) * perPage).Find(&orders)

	counts := map[string]int64{}
	type row struct {
		Status string
		Cnt    int64
	}
	var rows []row
	a.db.Model(&Order{}).Select("status, count(*) as cnt").Group("status").Scan(&rows)
	for _, r := range rows {
		counts[r.Status] = r.Cnt
	}

	a.adminRender(c, http.StatusOK, "admin/orders", gin.H{
		"title":      "订单",
		"active":     "shop-orders",
		"orders":     orders,
		"pagination": pager,
		"total":      total,
		"status":     f.Status,
		"statuses":   orderStatuses(),
		"counts":     counts,
		"q":          f.Q,
		"from":       f.From,
		"to":         f.To,
		"exportURL":  orderExportURL(f),
	})
}

func (a *App) adminOrderDetail(c *gin.Context) {
	id := parseUint(c.Param("id"))
	var o Order
	if id == 0 || a.db.Preload("User").Preload("Product").Preload("Items").First(&o, id).Error != nil {
		a.SetFlash(c, "error", "订单不存在")
		c.Redirect(http.StatusFound, "/admin/orders")
		return
	}
	a.decorateOrderItems(o.Items)
	a.adminRender(c, http.StatusOK, "admin/order", gin.H{
		"title":        "订单 " + o.OrderNo,
		"active":       "shop-orders",
		"order":        o,
		"statuses":     orderStatuses(),
		"nextStatuses": orderNextStatuses(o.Status),
		"canRefund":    canOrderTransition(o.Status, OrderRefunded),
		"canRestock":   o.Status == OrderShipped || o.Status == OrderDone,
		"canShip":      o.Status == OrderPaid || o.Status == OrderShipped || o.Status == OrderDone,
	})
}

// errOrderChanged 表示并发修改：状态已经被别的请求改掉，本次不能再动。
var errOrderChanged = fmt.Errorf("订单状态已被其他操作修改，请刷新后再试")

// transitionOrder 推进订单状态，并处理库存回补与退款记录。
// 返回的错误带中文说明，可以直接展示给管理员。
func (a *App) transitionOrder(o *Order, next, adminNote, refundNote string, refundAmount int64, operator string, restock bool) error {
	switch {
	case !validOrderStatus(next):
		return fmt.Errorf("未知的订单状态")
	case next == o.Status:
		return fmt.Errorf("订单已经是「%s」状态", orderStatusName(next))
	case !canOrderTransition(o.Status, next):
		return fmt.Errorf("订单不能从「%s」直接改为「%s」", orderStatusName(o.Status), orderStatusName(next))
	}

	refundNote = strings.TrimSpace(refundNote)
	if next == OrderRefunded && refundNote == "" {
		return fmt.Errorf("请填写退款说明（退款渠道、流水号等），方便以后对账")
	}
	// 0 表示全额退款；部分退款必须落在 (0, 订单金额] 区间内。
	if next == OrderRefunded {
		if refundAmount <= 0 {
			refundAmount = o.Total
		}
		if refundAmount > o.Total {
			return fmt.Errorf("退款金额不能超过订单金额 %s", money(o.Total))
		}
	}

	// 未发货的订单退款等同于取消，库存要还回去；已发货/已完成的订单
	// 只有管理员勾选「商品已退回」时才回补，避免把没退回的货算成可售库存。
	restore := false
	if !o.StockRestored {
		switch {
		case next == OrderCanceled && o.Status == OrderPending:
			restore = true
		case next == OrderRefunded && o.Status == OrderPaid:
			restore = true
		case next == OrderRefunded && (o.Status == OrderShipped || o.Status == OrderDone) && restock:
			restore = true
		}
	}

	now := time.Now()
	err := a.db.Transaction(func(tx *gorm.DB) error {
		updates := map[string]any{"status": next}
		if note := strings.TrimSpace(adminNote); note != "" {
			updates["admin_note"] = truncateRunes(note, 2000)
		}
		if next == OrderRefunded {
			updates["refunded_at"] = &now
			updates["refund_amount"] = refundAmount
			updates["refund_note"] = truncateRunes(refundNote, 2000)
			updates["refund_from"] = o.Status
			updates["refunded_by"] = truncateRunes(operator, 100)
		}
		if restore {
			// 多商品订单按明细逐行回补；旧订单没有明细时回退到主商品字段。
			var items []OrderItem
			if err := tx.Where("order_id = ?", o.ID).Find(&items).Error; err != nil {
				return err
			}
			if len(items) == 0 {
				if err := tx.Model(&Product{}).Where("id = ? AND stock >= 0", o.ProductID).
					UpdateColumn("stock", gorm.Expr("stock + ?", o.Quantity)).Error; err != nil {
					return err
				}
			} else {
				for _, item := range items {
					if err := tx.Model(&Product{}).Where("id = ? AND stock >= 0", item.ProductID).
						UpdateColumn("stock", gorm.Expr("stock + ?", item.Quantity)).Error; err != nil {
						return err
					}
				}
			}
			updates["stock_restored"] = true
		}
		// 以读取时的状态做条件更新，双击或并发操作时只有一次会成功。
		res := tx.Model(&Order{}).Where("id = ? AND status = ?", o.ID, o.Status).Updates(updates)
		if res.Error != nil {
			return res.Error
		}
		if res.RowsAffected == 0 {
			return errOrderChanged
		}
		o.Status = next
		if note, ok := updates["admin_note"].(string); ok {
			o.AdminNote = note
		}
		if next == OrderRefunded {
			o.RefundedAt = &now
			o.RefundAmount = refundAmount
			o.RefundNote = updates["refund_note"].(string)
			o.RefundFrom = updates["refund_from"].(string)
			o.RefundedBy = updates["refunded_by"].(string)
		}
		if restore {
			o.StockRestored = true
		}
		// 取消订单退回优惠券次数（不低于 0）。退款不回退，避免同一张券
		// 在退款后还能再次使用；该规则同样写在 README。
		if next == OrderCanceled && o.CouponCode != "" {
			if err := tx.Model(&Coupon{}).Where("code = ? AND used > 0", o.CouponCode).
				UpdateColumn("used", gorm.Expr("used - 1")).Error; err != nil {
				return err
			}
		}
		return nil
	})
	return err
}

// adminOrderStatus 后台推进订单状态；退款必须显式勾选确认，避免误点。
func (a *App) adminOrderStatus(c *gin.Context) {
	id := parseUint(c.Param("id"))
	var o Order
	if id == 0 || a.db.First(&o, id).Error != nil {
		a.SetFlash(c, "error", "订单不存在")
		c.Redirect(http.StatusFound, "/admin/orders")
		return
	}

	next := c.PostForm("status")
	if next == OrderRefunded && c.PostForm("refund_confirm") != "1" {
		a.SetFlash(c, "error", "退款前请勾选确认框，确认已经通过原渠道退款")
		c.Redirect(http.StatusFound, "/admin/orders/"+strconv.FormatUint(uint64(o.ID), 10))
		return
	}

	operator := ""
	if u := a.CurrentUser(c); u != nil {
		operator = u.Username
	}
	refundAmount := int64(0)
	if next == OrderRefunded {
		amount, err := parseRefundAmount(c.PostForm("refund_amount"), o.Total)
		if err != nil {
			a.SetFlash(c, "error", err.Error())
			c.Redirect(http.StatusFound, "/admin/orders/"+strconv.FormatUint(uint64(o.ID), 10))
			return
		}
		refundAmount = amount
	}
	if err := a.transitionOrder(&o, next, c.PostForm("admin_note"), c.PostForm("refund_note"), refundAmount, operator, c.PostForm("restock") == "1"); err != nil {
		a.SetFlash(c, "error", "更新失败："+err.Error())
	} else {
		a.SetFlash(c, "success", "订单状态已改为「"+orderStatusName(next)+"」")
		var fresh Order
		if err := a.db.First(&fresh, o.ID).Error; err == nil {
			a.notifyOrderStatus(&fresh)
		}
	}
	c.Redirect(http.StatusFound, "/admin/orders/"+strconv.FormatUint(uint64(o.ID), 10))
}

// adminOrderShipping 登记物流信息。已付款订单填好快递公司与运单号即视为发货；
// 已发货/已完成的订单允许修改运单号（比如填错重录）。
func (a *App) adminOrderShipping(c *gin.Context) {
	id := parseUint(c.Param("id"))
	var o Order
	if id == 0 || a.db.First(&o, id).Error != nil {
		a.SetFlash(c, "error", "订单不存在")
		c.Redirect(http.StatusFound, "/admin/orders")
		return
	}
	back := "/admin/orders/" + strconv.FormatUint(uint64(o.ID), 10)
	carrier := truncateRunes(strings.TrimSpace(c.PostForm("carrier")), 64)
	tracking := truncateRunes(strings.TrimSpace(c.PostForm("tracking_no")), 64)
	if carrier == "" || tracking == "" {
		a.SetFlash(c, "error", "快递公司和运单号都要填写")
		c.Redirect(http.StatusFound, back)
		return
	}
	switch o.Status {
	case OrderPaid, OrderShipped, OrderDone:
	default:
		a.SetFlash(c, "error", "只有已付款或已发货的订单可以登记物流信息")
		c.Redirect(http.StatusFound, back)
		return
	}

	updates := map[string]any{"carrier": carrier, "tracking_no": tracking}
	if o.Status == OrderPaid {
		// 首次登记物流即发货：时间只写一次，后续改单号不覆盖。
		now := time.Now()
		updates["status"] = OrderShipped
		updates["shipped_at"] = &now
	}
	res := a.db.Model(&Order{}).Where("id = ? AND status = ?", o.ID, o.Status).Updates(updates)
	if res.Error != nil {
		a.SetFlash(c, "error", "保存物流信息失败："+res.Error.Error())
		c.Redirect(http.StatusFound, back)
		return
	}
	if res.RowsAffected == 0 {
		a.SetFlash(c, "error", errOrderChanged.Error())
		c.Redirect(http.StatusFound, back)
		return
	}
	if o.Status == OrderPaid {
		a.SetFlash(c, "success", "已登记物流并发货（"+carrier+" "+tracking+"）")
		var fresh Order
		if err := a.db.First(&fresh, o.ID).Error; err == nil {
			a.notifyOrderStatus(&fresh)
		}
	} else {
		a.SetFlash(c, "success", "物流信息已更新")
	}
	c.Redirect(http.StatusFound, back)
}

// notifyOrderStatus 订单状态变更后提醒下单用户；游客订单没有账号，跳过。
func (a *App) notifyOrderStatus(o *Order) {
	if o == nil || o.UserID == 0 || o.Status == "" {
		return
	}
	body := "订单金额：" + formatMoney(o.Total)
	if o.Status == OrderRefunded && o.RefundAmount > 0 {
		body += "，退款：" + formatMoney(o.RefundAmount)
	}
	a.notify(o.UserID, 0, "order", "订单 "+o.OrderNo+" 状态更新："+orderStatusName(o.Status), body, o.URL())
}

// parseRefundAmount 把后台填的「元」转成「分」。留空表示全额退款。
func parseRefundAmount(raw string, total int64) (int64, error) {
	raw = strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(raw), "¥"))
	if raw == "" {
		return total, nil
	}
	parts := strings.Split(raw, ".")
	if len(parts) > 2 {
		return 0, fmt.Errorf("退款金额格式不对，请填元，例如 12.50")
	}
	intPart := parts[0]
	if intPart == "" {
		intPart = "0"
	}
	frac := ""
	if len(parts) == 2 {
		frac = parts[1]
	}
	if len(frac) > 2 {
		return 0, fmt.Errorf("退款金额最多两位小数")
	}
	for len(frac) < 2 {
		frac += "0"
	}
	yuan, err := strconv.ParseInt(intPart, 10, 64)
	if err != nil || yuan < 0 {
		return 0, fmt.Errorf("退款金额格式不对，请填元，例如 12.50")
	}
	cents, err := strconv.ParseInt(frac, 10, 64)
	if err != nil {
		return 0, fmt.Errorf("退款金额格式不对，请填元，例如 12.50")
	}
	amount := yuan*100 + cents
	if amount <= 0 || amount > total {
		return 0, fmt.Errorf("退款金额需在 0.01 到 %s 之间", money(total))
	}
	return amount, nil
}

// validOrderStatus 判断状态值是否在白名单内，避免把任意字符串写进库。
func validOrderStatus(s string) bool {
	for _, v := range orderStatuses() {
		if v == s {
			return true
		}
	}
	return false
}

// seoProduct 为商品详情页计算 SEO 信息，商品没有单独填 meta 的字段，用标题和简介。
func (a *App) seoProduct(c *gin.Context, p Product) seoMeta {
	site := a.SiteSettings()
	desc := strings.TrimSpace(p.Summary)
	if desc == "" {
		desc = stripMarkdown(p.Description)
	}
	image := strings.TrimSpace(p.Cover)
	if image == "" {
		image = strings.TrimSpace(site.OGImage)
	}
	if image != "" && !isAbsoluteURL(image) {
		image = absoluteURL(c, site, image)
	}
	return seoMeta{
		Title:       p.Title,
		Description: truncateRunes(desc, 160),
		Canonical:   absoluteURL(c, site, p.URL()),
		Image:       image,
		Type:        "product",
		SiteName:    site.Title,
		Keywords:    site.Keywords,
	}
}

// productJSONLD 生成 schema.org Product 结构化数据（价格用元，schema 要求浮点）。
func productJSONLD(p Product, site SiteSettings) template.JS {
	base := strings.TrimRight(site.URL, "/")
	availability := "https://schema.org/InStock"
	if p.SoldOut() {
		availability = "https://schema.org/OutOfStock"
	}
	return jsonLD(map[string]any{
		"@context":    "https://schema.org",
		"@type":       "Product",
		"name":        p.Title,
		"description": truncateRunes(stripMarkdown(p.Description), 300),
		"url":         base + p.URL(),
		"image":       base + p.Cover,
		"offers": map[string]any{
			"@type":         "Offer",
			"price":         strconv.FormatFloat(float64(p.Price)/100, 'f', 2, 64),
			"priceCurrency": "CNY",
			"availability":  availability,
			"url":           base + p.URL(),
		},
	})
}
