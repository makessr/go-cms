package cms

import (
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

// 优惠券类型：amount 为固定金额（分），percent 为按商品金额的百分比减免。
const (
	CouponAmount  = "amount"
	CouponPercent = "percent"
)

// Coupon 优惠券。所有金额字段单位都是分。
// 使用/取消规则：下单成功占用一次；管理员取消订单时退回一次；
// 退款不回退（见 README「退款不退券」）。
type Coupon struct {
	ID        uint   `gorm:"primaryKey"`
	Code      string `gorm:"size:64;uniqueIndex;not null"`
	Kind      string `gorm:"size:10;default:amount"`
	Value     int64  `gorm:"default:0"` // amount: 分；percent: 1-100
	MinTotal  int64  `gorm:"default:0"` // 商品金额门槛，分
	MaxUses   int    `gorm:"default:0"` // 0 表示不限次数
	Used      int    `gorm:"default:0"`
	StartsAt  *time.Time
	ExpiresAt *time.Time
	// 不用 default:true：GORM 会把零值 false 当作“未设置”而写入默认值，
	// 导致后台新建时取消勾选“启用”仍然落库为启用。
	Enabled   bool `gorm:"not null"`
	CreatedAt time.Time
}

// KindName 返回优惠券类型的中文名。
func (cp Coupon) KindName() string {
	if cp.Kind == CouponPercent {
		return "百分比"
	}
	return "固定金额"
}

// ValueText 返回优惠券面值的展示文本。
func (cp Coupon) ValueText() string {
	if cp.Kind == CouponPercent {
		return strconv.FormatInt(cp.Value, 10) + "%"
	}
	return formatMoney(cp.Value)
}

// MaxUsesText 返回使用次数的展示文本。
func (cp Coupon) MaxUsesText() string {
	if cp.MaxUses <= 0 {
		return "不限"
	}
	return strconv.Itoa(cp.MaxUses)
}

// Expired 判断优惠券在 now 时是否已经过期。
func (cp Coupon) Expired(now time.Time) bool {
	return cp.ExpiresAt != nil && now.After(*cp.ExpiresAt)
}

// couponDiscount 计算优惠金额：百分比向下取整，且不超过商品金额。
func couponDiscount(cp Coupon, goods int64) int64 {
	if goods <= 0 {
		return 0
	}
	var discount int64
	if cp.Kind == CouponPercent {
		if cp.Value <= 0 {
			return 0
		}
		discount = goods * cp.Value / 100
	} else {
		discount = cp.Value
	}
	if discount < 0 {
		return 0
	}
	if discount > goods {
		return goods
	}
	return discount
}

// normalizeCouponCode 统一优惠码格式：去空白、转大写，便于大小写不敏感地使用。
func normalizeCouponCode(raw string) string {
	return strings.ToUpper(strings.TrimSpace(raw))
}

// couponReject 是优惠码校验失败，reason 可以直接展示给下单用户。
type couponReject struct{ reason string }

func (e couponReject) Error() string { return e.reason }

// consumeCoupon 在订单事务内校验并占用一次优惠券。
// 使用次数用 `used < max_uses` 条件更新，避免并发下超发；
// 调用方必须在后续步骤失败时回滚事务，占用的次数会随之撤销。
func consumeCoupon(tx *gorm.DB, code string, goods int64, now time.Time) (Coupon, int64, error) {
	var cp Coupon
	if err := tx.Where("code = ?", code).First(&cp).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return cp, 0, couponReject{"优惠码不存在，请检查后重试。"}
		}
		return cp, 0, err
	}
	if !cp.Enabled {
		return cp, 0, couponReject{"该优惠券已停用。"}
	}
	if cp.StartsAt != nil && now.Before(*cp.StartsAt) {
		return cp, 0, couponReject{"该优惠券尚未到可使用时间。"}
	}
	if cp.ExpiresAt != nil && now.After(*cp.ExpiresAt) {
		return cp, 0, couponReject{"该优惠券已过期。"}
	}
	if goods < cp.MinTotal {
		return cp, 0, couponReject{fmt.Sprintf("订单商品金额未满 %s，不能使用该优惠券。", formatMoney(cp.MinTotal))}
	}

	if cp.MaxUses > 0 {
		res := tx.Model(&Coupon{}).Where("id = ? AND used < ?", cp.ID, cp.MaxUses).
			UpdateColumn("used", gorm.Expr("used + 1"))
		if res.Error != nil {
			return cp, 0, res.Error
		}
		if res.RowsAffected == 0 {
			return cp, 0, couponReject{"该优惠券使用次数已用完。"}
		}
	} else if err := tx.Model(&Coupon{}).Where("id = ?", cp.ID).
		UpdateColumn("used", gorm.Expr("used + 1")).Error; err != nil {
		return cp, 0, err
	}
	return cp, couponDiscount(cp, goods), nil
}

// 后台：优惠券管理

func (a *App) adminCoupons(c *gin.Context) {
	items := make([]Coupon, 0, 32)
	a.db.Order("created_at desc, id desc").Limit(200).Find(&items)
	a.adminRender(c, http.StatusOK, "admin/coupons", gin.H{
		"title":   "优惠券",
		"active":  "shop-coupons",
		"coupons": items,
		"now":     time.Now(),
	})
}

func (a *App) adminCouponNew(c *gin.Context) {
	a.renderCouponForm(c, &Coupon{Enabled: true, Kind: CouponAmount}, true, http.StatusOK, "")
}

func (a *App) adminCouponEdit(c *gin.Context) {
	id := parseUint(c.Param("id"))
	var cp Coupon
	if id == 0 || a.db.First(&cp, id).Error != nil {
		a.SetFlash(c, "error", "优惠券不存在")
		c.Redirect(http.StatusFound, "/admin/coupons")
		return
	}
	a.renderCouponForm(c, &cp, false, http.StatusOK, "")
}

// renderCouponForm 渲染新建/编辑表单；valueText 用「元」或百分比数字回填面值。
func (a *App) renderCouponForm(c *gin.Context, cp *Coupon, isNew bool, status int, msg string) {
	valueText := ""
	if cp.Kind == CouponPercent {
		if cp.Value > 0 {
			valueText = strconv.FormatInt(cp.Value, 10)
		}
	} else if cp.Value > 0 {
		valueText = formatMoneyInput(cp.Value)
	}
	starts, expires := "", ""
	if cp.StartsAt != nil {
		starts = cp.StartsAt.Format("2006-01-02T15:04")
	}
	if cp.ExpiresAt != nil {
		expires = cp.ExpiresAt.Format("2006-01-02T15:04")
	}
	title := "编辑优惠券"
	if isNew {
		title = "新建优惠券"
	}
	a.adminRender(c, status, "admin/coupon_form", gin.H{
		"title":   title,
		"active":  "shop-coupons",
		"isNew":   isNew,
		"coupon":  cp,
		"value":   valueText,
		"starts":  starts,
		"expires": expires,
		"error":   msg,
	})
}

func (a *App) adminCouponSave(c *gin.Context) {
	id := parseUint(c.PostForm("id"))
	isNew := id == 0

	cp := &Coupon{}
	if !isNew && a.db.First(cp, id).Error != nil {
		a.SetFlash(c, "error", "优惠券不存在")
		c.Redirect(http.StatusFound, "/admin/coupons")
		return
	}

	fail := func(msg string) {
		a.renderCouponForm(c, cp, isNew, http.StatusBadRequest, msg)
	}

	cp.Code = normalizeCouponCode(c.PostForm("code"))
	if n := len([]rune(cp.Code)); n < 2 || n > 64 || strings.ContainsAny(cp.Code, " \t\r\n") {
		fail("优惠码需为 2–64 个字符，且不能包含空白。")
		return
	}
	cp.Kind = strings.TrimSpace(c.PostForm("kind"))
	if cp.Kind != CouponAmount && cp.Kind != CouponPercent {
		cp.Kind = CouponAmount
	}

	rawValue := strings.TrimSpace(c.PostForm("value"))
	if cp.Kind == CouponPercent {
		v := atoiDefault(rawValue, 0)
		if v < 1 || v > 100 {
			fail("百分比券的面值请填 1–100 的整数（表示减免商品金额的百分比）。")
			return
		}
		cp.Value = int64(v)
	} else {
		v, err := parseMoney(rawValue)
		if err != nil || v <= 0 {
			fail("金额券的面值请填写大于 0 的金额，例如 5 或 5.00。")
			return
		}
		cp.Value = v
	}

	minTotal, err := parseMoney(c.PostForm("min_total"))
	if err != nil || minTotal < 0 {
		fail("最低商品金额格式不对，请填元，例如 99 或 99.00。")
		return
	}
	cp.MinTotal = minTotal

	maxUses := atoiDefault(c.PostForm("max_uses"), 0)
	if maxUses < 0 {
		fail("使用次数上限不能为负数，0 表示不限次数。")
		return
	}
	cp.MaxUses = maxUses
	cp.Enabled = formFlag(c, "enabled") == "1"

	rawStarts := strings.TrimSpace(c.PostForm("starts_at"))
	rawExpires := strings.TrimSpace(c.PostForm("expires_at"))
	cp.StartsAt = nil
	cp.ExpiresAt = nil
	if rawStarts != "" {
		t := parseLocalDateTime(rawStarts)
		if t.IsZero() {
			fail("开始时间格式不对。")
			return
		}
		cp.StartsAt = &t
	}
	if rawExpires != "" {
		t := parseLocalDateTime(rawExpires)
		if t.IsZero() {
			fail("结束时间格式不对。")
			return
		}
		cp.ExpiresAt = &t
	}
	if cp.StartsAt != nil && cp.ExpiresAt != nil && !cp.ExpiresAt.After(*cp.StartsAt) {
		fail("结束时间必须晚于开始时间。")
		return
	}

	var count int64
	q := a.db.Model(&Coupon{}).Where("code = ?", cp.Code)
	if !isNew {
		q = q.Where("id <> ?", id)
	}
	if err := q.Count(&count).Error; err != nil {
		fail("检查优惠码是否重复失败，请稍后重试。")
		return
	}
	if count > 0 {
		fail("优惠码已存在，请换一个。")
		return
	}

	if isNew {
		if err := a.db.Create(cp).Error; err != nil {
			fail("保存优惠券失败：" + err.Error())
			return
		}
	} else if err := a.db.Save(cp).Error; err != nil {
		fail("保存优惠券失败：" + err.Error())
		return
	}
	a.SetFlash(c, "success", "优惠券已保存")
	c.Redirect(http.StatusFound, "/admin/coupons")
}

func (a *App) adminCouponDelete(c *gin.Context) {
	id := parseUint(c.Param("id"))
	if id > 0 {
		a.db.Delete(&Coupon{}, id)
	}
	a.SetFlash(c, "success", "优惠券已删除")
	c.Redirect(http.StatusFound, "/admin/coupons")
}
