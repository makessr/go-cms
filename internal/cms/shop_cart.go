package cms

import (
	"errors"
	"fmt"
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

// maxCartQuantity 是购物车里单件商品的数量上限，避免误输入造成离谱订单。
const maxCartQuantity = 99

// cartCookie 是访客购物车令牌。登录用户用 user_id 关联，不写这个 Cookie。
const cartCookie = "cms_cart"

// OrderItem 是订单里的一行商品。标题与单价都在下单时快照，
// 之后商品改价、改名或删除都不影响历史订单。
type OrderItem struct {
	ID        uint   `gorm:"primaryKey"`
	OrderID   uint   `gorm:"index;not null"`
	ProductID uint   `gorm:"index;not null"`
	Title     string `gorm:"size:200;not null"`
	UnitPrice int64  `gorm:"default:0"`
	Quantity  int    `gorm:"default:1"`
	Subtotal  int64  `gorm:"default:0"`
	CreatedAt time.Time

	// 展示用字段，不落库：从当前商品补封面和链接。
	Cover string `gorm:"-"`
	Slug  string `gorm:"-"`
}

// CartItem 是购物车条目。登录用户 user_id > 0；访客 user_id = 0，
// 用 token 关联 cms_cart Cookie。两种模式共用一张表，登录时合并。
type CartItem struct {
	ID        uint   `gorm:"primaryKey"`
	UserID    uint   `gorm:"index;not null;default:0"`
	Token     string `gorm:"size:64;index"`
	ProductID uint   `gorm:"index;not null"`
	Quantity  int    `gorm:"default:1"`
	CreatedAt time.Time
	UpdatedAt time.Time
}

// orderLineInput 是创建订单时的一行输入，只带商品与数量。
type orderLineInput struct {
	ProductID uint
	Quantity  int
}

// orderInput 是多商品下单的输入。收货信息与优惠码是订单级字段。
type orderInput struct {
	UserID     uint
	Lines      []orderLineInput
	Contact    string
	Phone      string
	Address    string
	Province   string
	Note       string
	CouponCode string
}

// orderReject 是可以直接展示给买家的下单错误。
type orderReject struct{ reason string }

func (e orderReject) Error() string { return e.reason }

// backfillOrderItems 把没有明细的旧订单回填成一行 OrderItem。
// 用 NOT EXISTS 过滤已回填订单，重复执行不会产生重复行。
func (a *App) backfillOrderItems() error {
	if !a.db.Migrator().HasTable(&Order{}) || !a.db.Migrator().HasTable(&OrderItem{}) {
		return nil
	}
	var orders []Order
	err := a.db.Where("NOT EXISTS (SELECT 1 FROM order_items WHERE order_items.order_id = orders.id)").
		Order("id asc").Find(&orders).Error
	if err != nil {
		return err
	}
	for _, o := range orders {
		title := strings.TrimSpace(o.Title)
		price := o.UnitPrice
		productID := o.ProductID
		if title == "" || price == 0 {
			var p Product
			if productID > 0 && a.db.First(&p, productID).Error == nil {
				if title == "" {
					title = p.Title
				}
				if price == 0 {
					price = p.Price
				}
			}
		}
		if title == "" {
			title = "历史商品"
		}
		qty := o.Quantity
		if qty < 1 {
			qty = 1
		}
		created := o.CreatedAt
		if created.IsZero() {
			created = time.Now()
		}
		item := OrderItem{
			OrderID:   o.ID,
			ProductID: productID,
			Title:     title,
			UnitPrice: price,
			Quantity:  qty,
			Subtotal:  price * int64(qty),
			CreatedAt: created,
		}
		if err := a.db.Create(&item).Error; err != nil {
			return err
		}
	}
	return nil
}

// decorateOrderItems 从当前商品补上封面与链接。商品删除后明细仍保留
// 下单时的标题与单价，只是没有图片和链接。
func (a *App) decorateOrderItems(items []OrderItem) {
	ids := make([]uint, 0, len(items))
	seen := make(map[uint]bool, len(items))
	for _, item := range items {
		if item.ProductID > 0 && !seen[item.ProductID] {
			seen[item.ProductID] = true
			ids = append(ids, item.ProductID)
		}
	}
	if len(ids) == 0 {
		return
	}
	var products []Product
	a.db.Where("id IN ?", ids).Find(&products)
	byID := make(map[uint]Product, len(products))
	for _, p := range products {
		byID[p.ID] = p
	}
	for i := range items {
		if p, ok := byID[items[i].ProductID]; ok {
			items[i].Cover = p.Cover
			items[i].Slug = p.Slug
		}
	}
}

// cartOwner 返回当前购物车归属。登录用户返回 user_id；访客返回 Cookie 令牌。
// create 为 true 时给访客下发新令牌。
func (a *App) cartOwner(c *gin.Context, create bool) (uint, string) {
	if u := a.CurrentUser(c); u != nil {
		return u.ID, ""
	}
	token, _ := c.Cookie(cartCookie)
	if len(token) > 64 {
		token = ""
	}
	if token == "" && create {
		token = randomHex(16)
		http.SetCookie(c.Writer, &http.Cookie{
			Name:     cartCookie,
			Value:    token,
			Path:     "/",
			MaxAge:   30 * 24 * 60 * 60,
			HttpOnly: true,
			Secure:   requestSecure(c),
			SameSite: http.SameSiteLaxMode,
		})
	}
	return 0, token
}

// cartScope 把查询限制在当前用户或访客令牌的购物车内。
func (a *App) cartScope(c *gin.Context) *gorm.DB {
	uid, token := a.cartOwner(c, false)
	if uid > 0 {
		return a.db.Where("user_id = ?", uid)
	}
	if token == "" {
		return a.db.Where("1 = 0")
	}
	return a.db.Where("user_id = 0 AND token = ?", token)
}

// clearCartCookie 删除访客购物车令牌。
func clearCartCookie(c *gin.Context) {
	http.SetCookie(c.Writer, &http.Cookie{
		Name:     cartCookie,
		Value:    "",
		Path:     "/",
		MaxAge:   -1,
		HttpOnly: true,
		Secure:   requestSecure(c),
		SameSite: http.SameSiteLaxMode,
	})
}

// mergeGuestCart 在登录/注册成功后把访客购物车并入用户购物车。
func (a *App) mergeGuestCart(c *gin.Context, uid uint) {
	if uid == 0 {
		return
	}
	token, _ := c.Cookie(cartCookie)
	if token == "" || len(token) > 64 {
		return
	}
	var guest []CartItem
	if err := a.db.Where("user_id = 0 AND token = ?", token).Find(&guest).Error; err != nil {
		return
	}
	for _, g := range guest {
		var mine CartItem
		if a.db.Where("user_id = ? AND product_id = ?", uid, g.ProductID).First(&mine).Error == nil {
			qty := mine.Quantity + g.Quantity
			if qty > maxCartQuantity {
				qty = maxCartQuantity
			}
			a.db.Model(&CartItem{}).Where("id = ?", mine.ID).Update("quantity", qty)
			continue
		}
		row := CartItem{UserID: uid, ProductID: g.ProductID, Quantity: g.Quantity}
		if row.Quantity > maxCartQuantity {
			row.Quantity = maxCartQuantity
		}
		a.db.Create(&row)
	}
	a.db.Where("user_id = 0 AND token = ?", token).Delete(&CartItem{})
	clearCartCookie(c)
}

// cartLine 是购物车页面的一行，带上当前商品信息与是否可结算。
type cartLine struct {
	Item      CartItem
	Product   Product
	Available bool
	Reason    string
	Subtotal  int64
}

// cartLines 读取当前购物车并计算可售金额。下架或库存不足的行会标出来，
// 不计入商品金额，结算时也会被服务端再次拒绝。
func (a *App) cartLines(c *gin.Context) ([]cartLine, int64) {
	var items []CartItem
	a.cartScope(c).Order("id asc").Find(&items)
	if len(items) == 0 {
		return nil, 0
	}
	ids := make([]uint, 0, len(items))
	seen := make(map[uint]bool, len(items))
	for _, item := range items {
		if !seen[item.ProductID] {
			seen[item.ProductID] = true
			ids = append(ids, item.ProductID)
		}
	}
	var products []Product
	a.db.Where("id IN ?", ids).Find(&products)
	byID := make(map[uint]Product, len(products))
	for _, p := range products {
		byID[p.ID] = p
	}

	lines := make([]cartLine, 0, len(items))
	var goods int64
	for _, item := range items {
		line := cartLine{Item: item}
		p, ok := byID[item.ProductID]
		line.Product = p
		switch {
		case !ok || !p.IsPublished():
			line.Reason = "已下架"
		case p.Stock >= 0 && p.Stock < item.Quantity:
			line.Reason = "库存不足"
		default:
			line.Available = true
			line.Subtotal = p.Price * int64(item.Quantity)
			goods += line.Subtotal
		}
		lines = append(lines, line)
	}
	return lines, goods
}

// cartShipWeight 统计可结算商品的计费重量（克）；虚拟商品不计入。
func cartShipWeight(lines []cartLine) int {
	weight := 0
	for _, line := range lines {
		if !line.Available || line.Product.IsVirtual() {
			continue
		}
		weight += effectiveWeightGrams(line.Product.WeightGrams) * line.Item.Quantity
	}
	return weight
}

// cartHasPhysical 判断可结算商品里是否含实物商品。
func cartHasPhysical(lines []cartLine) bool {
	for _, line := range lines {
		if line.Available && !line.Product.IsVirtual() {
			return true
		}
	}
	return false
}

// cartView 展示购物车与结算表单。
func (a *App) cartView(c *gin.Context) {
	site := a.SiteSettings()
	if !site.ShopEnabled {
		a.publicNotFound(c)
		return
	}
	lines, goods := a.cartLines(c)
	hasUnavailable := false
	for _, line := range lines {
		if !line.Available {
			hasUnavailable = true
		}
	}
	// 运费按「省份 + 重量」计算；没有配置任何运费模板时回退到全站统一运费。
	zones := a.enabledShippingZones()
	weight := cartShipWeight(lines)
	physical := cartHasPhysical(lines)
	data := gin.H{
		"title":          "购物车",
		"active":         "shop",
		"lines":          lines,
		"goods":          goods,
		"hasUnavailable": hasUnavailable,
		"contact":        "",
		"phone":          "",
		"address":        "",
		"province":       "",
		"note":           "",
		"coupon":         "",
		"provinces":      chinaProvinces,
		"weightGrams":    weight,
		"hasZones":       len(zones) > 0,
		"needsProvince":  len(zones) > 0 && physical,
		"hotProducts":    a.hotProducts(5),
	}
	province := ""
	if u := a.CurrentUser(c); u != nil {
		var last Order
		if a.db.Where("user_id = ?", u.ID).Order("id desc").First(&last).Error == nil {
			data["contact"] = last.Contact
			data["phone"] = last.Phone
			data["address"] = last.Address
			province = last.Province
			data["province"] = province
		}
	}
	shipping := shippingFeeForOrder(province, weight, goods, !physical, site, zones)
	data["shipping"] = shipping
	data["total"] = goods + shipping
	a.publicRender(c, http.StatusOK, "front/cart", data)
}

// cartAdd 加入购物车。访客会拿到 cms_cart Cookie，登录后自动合并。
func (a *App) cartAdd(c *gin.Context) {
	site := a.SiteSettings()
	if !site.ShopEnabled {
		a.publicNotFound(c)
		return
	}
	slug := strings.TrimSpace(c.PostForm("slug"))
	var p Product
	if slug == "" || a.db.Where("slug = ? AND status = ?", slug, ProductPublish).First(&p).Error != nil {
		a.SetFlash(c, "error", "商品不存在或已下架")
		c.Redirect(http.StatusFound, "/shop")
		return
	}
	if p.SoldOut() {
		a.SetFlash(c, "error", "这件商品已经售罄了")
		c.Redirect(http.StatusFound, p.URL())
		return
	}
	qty := atoiDefault(c.PostForm("quantity"), 1)
	if qty < 1 || qty > maxCartQuantity {
		a.SetFlash(c, "error", fmt.Sprintf("数量请填 1 到 %d 之间", maxCartQuantity))
		c.Redirect(http.StatusFound, p.URL())
		return
	}
	if p.Stock >= 0 && qty > p.Stock {
		qty = p.Stock
	}
	if qty < 1 {
		a.SetFlash(c, "error", "库存不足，暂时不能加入购物车")
		c.Redirect(http.StatusFound, p.URL())
		return
	}

	uid, token := a.cartOwner(c, true)
	var item CartItem
	err := a.db.Where("user_id = ? AND token = ? AND product_id = ?", uid, token, p.ID).First(&item).Error
	if err == nil {
		qty += item.Quantity
		if qty > maxCartQuantity {
			qty = maxCartQuantity
		}
		if p.Stock >= 0 && qty > p.Stock {
			qty = p.Stock
		}
		err = a.db.Model(&CartItem{}).Where("id = ?", item.ID).Update("quantity", qty).Error
	} else {
		err = a.db.Create(&CartItem{UserID: uid, Token: token, ProductID: p.ID, Quantity: qty}).Error
	}
	if err != nil {
		log.Printf("加入购物车失败: %v", err)
		a.SetFlash(c, "error", "加入购物车失败，请稍后重试")
		c.Redirect(http.StatusFound, p.URL())
		return
	}
	a.SetFlash(c, "success", "「"+p.Title+"」已加入购物车")
	c.Redirect(http.StatusFound, "/cart")
}

// cartUpdate 修改购物车数量；数量改为 0 或更少时直接删除。
func (a *App) cartUpdate(c *gin.Context) {
	if !a.SiteSettings().ShopEnabled {
		a.publicNotFound(c)
		return
	}
	id := parseUint(c.PostForm("id"))
	qty := atoiDefault(c.PostForm("quantity"), 0)
	var item CartItem
	if id == 0 || a.cartScope(c).Where("id = ?", id).First(&item).Error != nil {
		a.SetFlash(c, "error", "购物车条目不存在")
		c.Redirect(http.StatusFound, "/cart")
		return
	}
	if qty <= 0 {
		a.db.Delete(&CartItem{}, item.ID)
		a.SetFlash(c, "success", "已从购物车移除")
		c.Redirect(http.StatusFound, "/cart")
		return
	}
	if qty > maxCartQuantity {
		qty = maxCartQuantity
	}
	var p Product
	if err := a.db.First(&p, item.ProductID).Error; err == nil && p.Stock >= 0 && qty > p.Stock {
		qty = p.Stock
	}
	if qty <= 0 {
		a.db.Delete(&CartItem{}, item.ID)
		a.SetFlash(c, "success", "商品库存不足，已从购物车移除")
		c.Redirect(http.StatusFound, "/cart")
		return
	}
	if err := a.db.Model(&CartItem{}).Where("id = ?", item.ID).Update("quantity", qty).Error; err != nil {
		a.SetFlash(c, "error", "更新购物车失败，请稍后重试")
	} else {
		a.SetFlash(c, "success", "购物车已更新")
	}
	c.Redirect(http.StatusFound, "/cart")
}

// cartRemove 删除当前用户/访客购物车里的一条商品。
func (a *App) cartRemove(c *gin.Context) {
	if !a.SiteSettings().ShopEnabled {
		a.publicNotFound(c)
		return
	}
	id := parseUint(c.PostForm("id"))
	if id == 0 {
		a.SetFlash(c, "error", "购物车条目不存在")
		c.Redirect(http.StatusFound, "/cart")
		return
	}
	res := a.cartScope(c).Where("id = ?", id).Delete(&CartItem{})
	if res.Error != nil {
		a.SetFlash(c, "error", "删除失败，请稍后重试")
	} else if res.RowsAffected == 0 {
		a.SetFlash(c, "error", "购物车条目不存在")
	} else {
		a.SetFlash(c, "success", "已从购物车移除")
	}
	c.Redirect(http.StatusFound, "/cart")
}

// cartCheckout 从购物车一次性提交多商品订单。购物车必须登录后才能结算，
// 访客登录时会先把访客购物车合并进来。
func (a *App) cartCheckout(c *gin.Context) {
	site := a.SiteSettings()
	if !site.ShopEnabled {
		a.publicNotFound(c)
		return
	}
	u := a.CurrentUser(c)
	if u == nil {
		a.SetFlash(c, "error", "请先登录后再结算")
		c.Redirect(http.StatusFound, "/login?next=/cart")
		return
	}

	var items []CartItem
	a.db.Where("user_id = ?", u.ID).Order("id asc").Find(&items)
	if len(items) == 0 {
		a.SetFlash(c, "error", "购物车是空的，先去挑几件商品吧")
		c.Redirect(http.StatusFound, "/shop")
		return
	}

	contact := strings.TrimSpace(c.PostForm("contact"))
	phone := strings.TrimSpace(c.PostForm("phone"))
	address := strings.TrimSpace(c.PostForm("address"))
	province := strings.TrimSpace(c.PostForm("province"))
	note := strings.TrimSpace(c.PostForm("note"))
	couponInput := strings.TrimSpace(c.PostForm("coupon"))

	ids := make([]uint, 0, len(items))
	for _, item := range items {
		ids = append(ids, item.ProductID)
	}
	var products []Product
	a.db.Where("id IN ?", ids).Find(&products)
	physical := false
	for _, p := range products {
		if !p.IsVirtual() {
			physical = true
		}
	}
	if msg := validateOrderContact(contact, phone, address, note, physical); msg != "" {
		a.SetFlash(c, "error", msg)
		c.Redirect(http.StatusFound, "/cart")
		return
	}

	lines := make([]orderLineInput, 0, len(items))
	for _, item := range items {
		lines = append(lines, orderLineInput{ProductID: item.ProductID, Quantity: item.Quantity})
	}
	order, err := a.createOrder(orderInput{
		UserID:     u.ID,
		Lines:      lines,
		Contact:    contact,
		Phone:      phone,
		Address:    address,
		Province:   province,
		Note:       note,
		CouponCode: couponInput,
	}, site)
	if err != nil {
		a.flashOrderError(c, err)
		c.Redirect(http.StatusFound, "/cart")
		return
	}
	a.db.Where("user_id = ?", u.ID).Delete(&CartItem{})
	a.finishOrder(c, order)
}

// flashOrderError 把下单错误翻译成给买家看的提示。
func (a *App) flashOrderError(c *gin.Context, err error) {
	if err == errStockShort {
		a.SetFlash(c, "error", "库存不足，请调整数量后重试")
		return
	}
	var orderErr orderReject
	if errors.As(err, &orderErr) {
		a.SetFlash(c, "error", orderErr.reason)
		return
	}
	var couponErr couponReject
	if errors.As(err, &couponErr) {
		a.SetFlash(c, "error", couponErr.reason)
		return
	}
	log.Printf("创建订单失败: %v", err)
	a.SetFlash(c, "error", "下单失败，请稍后重试")
}

// finishOrder 根据支付配置决定下单后跳支付页还是订单详情。
func (a *App) finishOrder(c *gin.Context, order *Order) {
	cfg := a.payConfig()
	if cfg.ready() && order.Total > 0 {
		a.SetFlash(c, "success", "下单成功，订单号 "+order.OrderNo+"，请完成支付。")
		c.Redirect(http.StatusFound, "/pay/order/"+order.OrderNo)
		return
	}
	if order.Total == 0 {
		a.SetFlash(c, "success", "下单成功，订单号 "+order.OrderNo+"，订单金额已为 0，无需在线支付。")
		c.Redirect(http.StatusFound, order.URL())
		return
	}
	a.SetFlash(c, "success", "下单成功，订单号 "+order.OrderNo+"，站长会尽快联系你确认付款。")
	c.Redirect(http.StatusFound, order.URL())
}

// validateOrderContact 校验订单级联系信息，返回空串表示通过。
func validateOrderContact(contact, phone, address, note string, physical bool) string {
	if n := len([]rune(contact)); n < 2 || n > 50 {
		return "请填写称呼（2–50 个字），方便站长联系你。"
	}
	if n := len([]rune(phone)); n < 5 || n > 30 {
		return "请填写有效的手机号或联系方式。"
	}
	if physical && len([]rune(address)) < 5 {
		return "实物商品需要填写收货地址（不少于 5 个字）。"
	}
	if len([]rune(note)) > 500 {
		return "备注请控制在 500 字以内。"
	}
	return ""
}

// createOrder 在一个事务里完成多商品下单：逐项重新读取商品、校验上架与库存、
// 条件扣减库存、占用优惠券、写订单与明细。任一步失败整单回滚。
func (a *App) createOrder(in orderInput, site SiteSettings) (*Order, error) {
	if len(in.Lines) == 0 {
		return nil, orderReject{"购物车是空的。"}
	}
	now := time.Now()
	order := Order{
		OrderNo: newOrderNo(),
		UserID:  in.UserID,
		Contact: truncateRunes(in.Contact, 100),
		Phone:   truncateRunes(in.Phone, 50),
		Address: truncateRunes(in.Address, 500),
		Note:    truncateRunes(in.Note, 2000),
		Status:  OrderPending,
	}
	items := make([]OrderItem, 0, len(in.Lines))
	var goods int64
	// 计费重量只累计实物商品；虚拟商品由站长私下发放，不产生运费。
	physical := false
	weight := 0
	zones := a.enabledShippingZones()

	err := a.db.Transaction(func(tx *gorm.DB) error {
		for _, line := range in.Lines {
			if line.Quantity < 1 || line.Quantity > maxCartQuantity {
				return orderReject{fmt.Sprintf("商品数量请填 1 到 %d 之间。", maxCartQuantity)}
			}
			var p Product
			if err := tx.First(&p, line.ProductID).Error; err != nil {
				return orderReject{"购物车里有商品已不存在，请返回购物车调整。"}
			}
			if !p.IsPublished() {
				return orderReject{fmt.Sprintf("「%s」已下架，请从购物车移除。", p.Title)}
			}
			if p.Stock >= 0 && p.Stock < line.Quantity {
				return orderReject{fmt.Sprintf("「%s」库存不足，仅剩 %d 件。", p.Title, p.Stock)}
			}
			if p.Stock >= 0 {
				res := tx.Model(&Product{}).Where("id = ? AND stock >= ?", p.ID, line.Quantity).
					UpdateColumn("stock", gorm.Expr("stock - ?", line.Quantity))
				if res.Error != nil {
					return res.Error
				}
				if res.RowsAffected == 0 {
					return errStockShort
				}
			}
			if !p.IsVirtual() {
				physical = true
				weight += effectiveWeightGrams(p.WeightGrams) * line.Quantity
			}
			subtotal := p.Price * int64(line.Quantity)
			goods += subtotal
			items = append(items, OrderItem{
				ProductID: p.ID,
				Title:     p.Title,
				UnitPrice: p.Price,
				Quantity:  line.Quantity,
				Subtotal:  subtotal,
				CreatedAt: now,
			})
		}

		province := strings.TrimSpace(in.Province)
		if physical && len(zones) > 0 && province == "" {
			return orderReject{"请选择省份，运费按省份与重量计算。"}
		}
		if province != "" && !validProvince(province) {
			return orderReject{"省份不正确，请从列表中选择。"}
		}
		if !physical {
			province = ""
			weight = 0
		}
		order.Province = truncateRunes(province, 40)
		order.ShipWeightGrams = weight
		order.ShippingFee = shippingFeeForOrder(province, weight, goods, !physical, site, zones)
		couponCode := normalizeCouponCode(in.CouponCode)
		if couponCode != "" {
			cp, discount, err := consumeCoupon(tx, couponCode, goods, now)
			if err != nil {
				return err
			}
			order.CouponCode = cp.Code
			order.Discount = discount
		}
		order.Total = goods + order.ShippingFee - order.Discount
		if order.Total < 0 {
			order.Total = 0
		}

		// 兼容旧展示：订单主商品字段取第一行，完整商品在 order_items。
		lead := items[0]
		order.ProductID = lead.ProductID
		order.Title = lead.Title
		order.UnitPrice = lead.UnitPrice
		order.Quantity = lead.Quantity

		if err := tx.Create(&order).Error; err != nil {
			return err
		}
		for i := range items {
			items[i].OrderID = order.ID
		}
		return tx.Create(&items).Error
	})
	if err != nil {
		return nil, err
	}
	order.Items = items
	return &order, nil
}
