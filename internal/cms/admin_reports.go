package cms

import (
	"encoding/csv"
	"fmt"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

// orderFilters 订单列表与导出共用的筛选条件：状态、关键词、下单日期区间。
type orderFilters struct {
	Status string
	Q      string
	From   string
	To     string
}

// parseOrderFilters 解析并校验订单筛选参数，非法值直接忽略。
func parseOrderFilters(c *gin.Context) orderFilters {
	f := orderFilters{
		Status: strings.TrimSpace(c.Query("status")),
		Q:      strings.TrimSpace(c.Query("q")),
		From:   strings.TrimSpace(c.Query("from")),
		To:     strings.TrimSpace(c.Query("to")),
	}
	if f.Status != "" && !validOrderStatus(f.Status) {
		f.Status = ""
	}
	for _, v := range []*string{&f.From, &f.To} {
		if *v != "" {
			if _, err := time.ParseInLocation("2006-01-02", *v, time.Local); err != nil {
				*v = ""
			}
		}
	}
	if len(f.Q) > 100 {
		f.Q = f.Q[:100]
	}
	return f
}

// applyOrderFilters 把筛选条件套到 GORM 查询上。
func applyOrderFilters(q *gorm.DB, f orderFilters) *gorm.DB {
	if f.Status != "" {
		q = q.Where("status = ?", f.Status)
	}
	if f.Q != "" {
		like := "%" + escapeLike(f.Q) + "%"
		q = q.Where("(order_no LIKE ? ESCAPE '\\' OR contact LIKE ? ESCAPE '\\' OR phone LIKE ? ESCAPE '\\' OR title LIKE ? ESCAPE '\\')", like, like, like, like)
	}
	if f.From != "" {
		if t, err := time.ParseInLocation("2006-01-02", f.From, time.Local); err == nil {
			q = q.Where("created_at >= ?", t)
		}
	}
	if f.To != "" {
		if t, err := time.ParseInLocation("2006-01-02", f.To, time.Local); err == nil {
			q = q.Where("created_at < ?", t.AddDate(0, 0, 1))
		}
	}
	return q
}

// adminOrdersExport 导出订单 CSV。含买家联系方式，仅管理员可用；筛选条件与列表一致。
func (a *App) adminOrdersExport(c *gin.Context) {
	f := parseOrderFilters(c)
	q := applyOrderFilters(a.db.Model(&Order{}).Preload("User").Preload("Items"), f)
	var orders []Order
	if err := q.Order("created_at desc, id desc").Limit(50000).Find(&orders).Error; err != nil {
		a.SetFlash(c, "error", "导出失败："+err.Error())
		c.Redirect(http.StatusFound, "/admin/orders")
		return
	}

	c.Header("Content-Type", "text/csv; charset=utf-8")
	c.Header("Content-Disposition", fmt.Sprintf(`attachment; filename="orders-%s.csv"`, time.Now().Format("20060102-150405")))
	_, _ = c.Writer.Write([]byte{0xEF, 0xBB, 0xBF})
	w := csv.NewWriter(c.Writer)
	_ = w.Write([]string{
		"订单号", "下单时间", "支付时间", "状态", "商品", "单价(元)", "数量",
		"商品金额(元)", "运费(元)", "优惠(元)", "实付(元)", "优惠码", "行小计(元)",
		"支付方式", "交易号", "买家", "邮箱", "联系电话", "收货人", "收货地址", "备注", "管理员备注",
		"快递公司", "运单号", "发货时间",
		"退款时间", "退款金额(元)", "退款原因", "退款申请时间", "退款申请备注",
	})
	for _, o := range orders {
		email := ""
		if o.User.ID != 0 {
			email = o.User.Email
		}
		paidAt, refundedAt, shippedAt, refundReqAt := "", "", "", ""
		if o.PaidAt != nil {
			paidAt = o.PaidAt.Format("2006-01-02 15:04:05")
		}
		if o.RefundedAt != nil {
			refundedAt = o.RefundedAt.Format("2006-01-02 15:04:05")
		}
		if o.ShippedAt != nil {
			shippedAt = o.ShippedAt.Format("2006-01-02 15:04:05")
		}
		if o.RefundRequestedAt != nil {
			refundReqAt = o.RefundRequestedAt.Format("2006-01-02 15:04:05")
		}

		// 一行一个商品；旧订单没有明细时用订单快照合成一行。
		type exportLine struct {
			title    string
			price    int64
			quantity int
			subtotal int64
		}
		lines := make([]exportLine, 0, len(o.Items))
		if len(o.Items) == 0 {
			lines = append(lines, exportLine{title: o.Title, price: o.UnitPrice, quantity: o.Quantity, subtotal: o.GoodsAmount()})
		} else {
			for _, item := range o.Items {
				lines = append(lines, exportLine{title: item.Title, price: item.UnitPrice, quantity: item.Quantity, subtotal: item.Subtotal})
			}
		}

		for _, line := range lines {
			_ = w.Write([]string{
				csvCell(o.OrderNo),
				o.CreatedAt.Format("2006-01-02 15:04:05"),
				paidAt,
				orderStatusName(o.Status),
				csvCell(line.title),
				money(line.price),
				strconv.Itoa(line.quantity),
				money(o.GoodsAmount()),
				money(o.ShippingFee),
				money(o.Discount),
				money(o.Total),
				csvCell(o.CouponCode),
				money(line.subtotal),
				csvCell(payMethodLabel(o)),
				csvCell(o.TradeNo),
				csvCell(o.User.Name()),
				csvCell(email),
				csvCell(o.Phone),
				csvCell(o.Contact),
				csvCell(o.Address),
				csvCell(o.Note),
				csvCell(o.AdminNote),
				csvCell(o.Carrier),
				csvCell(o.TrackingNo),
				shippedAt,
				refundedAt,
				money(o.RefundAmount),
				csvCell(o.RefundNote),
				refundReqAt,
				csvCell(o.RefundRequestNote),
			})
		}
	}
	w.Flush()
}

// adminOrderInvoice 输出订单收据打印页（内部记账/客户报销用）。
func (a *App) adminOrderInvoice(c *gin.Context) {
	id := parseUint(c.Param("id"))
	var o Order
	if id == 0 || a.db.Preload("User").Preload("Items").First(&o, id).Error != nil {
		a.SetFlash(c, "error", "订单不存在")
		c.Redirect(http.StatusFound, "/admin/orders")
		return
	}
	a.decorateOrderItems(o.Items)
	site := a.SiteSettings()
	a.adminRender(c, http.StatusOK, "admin/invoice", gin.H{
		"title":   "订单收据 " + o.OrderNo,
		"active":  "shop-orders",
		"order":   o,
		"site":    site,
		"issued":  time.Now().Format("2006-01-02 15:04"),
		"noPrint": true,
	})
}

// orderExportURL 生成带上当前筛选条件的导出链接。
func orderExportURL(f orderFilters) string {
	v := url.Values{}
	if f.Status != "" {
		v.Set("status", f.Status)
	}
	if f.Q != "" {
		v.Set("q", f.Q)
	}
	if f.From != "" {
		v.Set("from", f.From)
	}
	if f.To != "" {
		v.Set("to", f.To)
	}
	if len(v) == 0 {
		return "/admin/orders/export"
	}
	return "/admin/orders/export?" + v.Encode()
}

func money(cents int64) string {
	return fmt.Sprintf("%.2f", float64(cents)/100)
}

func payMethodLabel(o Order) string {
	switch o.Provider {
	case "epay":
		if o.PayChannel == PayChannelWxpay {
			return "易支付·微信"
		}
		return "易支付·支付宝"
	case "hupijiao":
		if o.PayChannel == PayChannelWxpay {
			return "虎皮椒·微信"
		}
		return "虎皮椒·支付宝"
	}
	return "未在线支付"
}

type reportDay struct {
	Date       string
	Orders     int
	PaidOrders int
	PaidAmount int64
	Refunded   int64
	Net        int64
}

// adminReports 汇总最近 N 天的订单与收入，给运营对账用。
func (a *App) adminReports(c *gin.Context) {
	days := atoiDefault(c.Query("days"), 30)
	if days < 1 || days > 365 {
		days = 30
	}
	now := time.Now()
	start := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location()).AddDate(0, 0, -(days - 1))

	var orders []Order
	a.db.Where("created_at >= ?", start).Order("created_at asc").Find(&orders)

	byDay := make(map[string]*reportDay, days)
	ordered := make([]string, 0, days)
	for i := 0; i < days; i++ {
		key := start.AddDate(0, 0, i).Format("2006-01-02")
		byDay[key] = &reportDay{Date: key}
		ordered = append(ordered, key)
	}

	statusCounts := map[string]int{}
	providerCounts := map[string]int{}
	var totalOrders, paidOrders, refundOrders int
	var paidAmount, refundedAmount int64
	for _, o := range orders {
		key := o.CreatedAt.In(now.Location()).Format("2006-01-02")
		d := byDay[key]
		if d == nil {
			continue
		}
		d.Orders++
		totalOrders++
		statusCounts[o.Status]++
		providerCounts[payMethodLabel(o)]++
		if o.Status == OrderPaid || o.Status == OrderShipped || o.Status == OrderDone || o.Status == OrderRefunded {
			d.PaidOrders++
			d.PaidAmount += o.Total
			paidOrders++
			paidAmount += o.Total
		}
		if o.Status == OrderRefunded {
			d.Refunded += o.RefundAmount
			refundedAmount += o.RefundAmount
			refundOrders++
		}
		d.Net = d.PaidAmount - d.Refunded
	}

	dayRows := make([]reportDay, 0, days)
	for _, key := range ordered {
		dayRows = append(dayRows, *byDay[key])
	}

	type kv struct {
		Name  string
		Count int
	}
	statusRows := make([]kv, 0, len(statusCounts))
	for _, s := range orderStatuses() {
		if n := statusCounts[s]; n > 0 {
			statusRows = append(statusRows, kv{orderStatusName(s), n})
		}
	}
	providerRows := make([]kv, 0, len(providerCounts))
	for name, n := range providerCounts {
		providerRows = append(providerRows, kv{name, n})
	}
	sort.Slice(providerRows, func(i, j int) bool { return providerRows[i].Count > providerRows[j].Count })

	a.adminRender(c, http.StatusOK, "admin/reports", gin.H{
		"title":          "对账报表",
		"active":         "shop-orders",
		"days":           days,
		"start":          start.Format("2006-01-02"),
		"end":            now.Format("2006-01-02"),
		"days_rows":      dayRows,
		"totalOrders":    totalOrders,
		"paidOrders":     paidOrders,
		"refundOrders":   refundOrders,
		"paidAmount":     money(paidAmount),
		"refundedAmount": money(refundedAmount),
		"netAmount":      money(paidAmount - refundedAmount),
		"statusRows":     statusRows,
		"providerRows":   providerRows,
	})
}
