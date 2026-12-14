package cms

import (
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
)

// ShippingZone 是按地区与重量计费的运费模板。
// 命中模板时按「首重 + 续重」计算运费；没有命中（或没有配置任何模板）时回退到
// 设置里的全站统一运费，保证未配置模板的站点行为与以前完全一致。
type ShippingZone struct {
	ID uint `gorm:"primaryKey" json:"id"`
	// Name 后台展示用的模板名，例如「华东地区」。
	Name string `gorm:"size:100;not null" json:"name"`
	// Regions 逗号/顿号分隔的省级行政区，例如「广东省、广西壮族自治区」；「全国」为通配。
	Regions string `gorm:"size:500" json:"regions"`
	// FirstWeightGrams 首重（克），默认 1000 克。
	FirstWeightGrams int `gorm:"default:1000" json:"first_weight_grams"`
	// FirstFee 首重费用（分）。
	FirstFee int64 `gorm:"default:0" json:"first_fee"`
	// ExtraPerKgFee 续重每 1000 克的费用（分），不足 1000 克按 1000 克向上取整。
	ExtraPerKgFee int64 `gorm:"default:0" json:"extra_per_kg_fee"`
	Enabled       bool  `gorm:"not null;default:true" json:"enabled"`
	Sort          int   `gorm:"default:0" json:"sort"`
	CreatedAt     time.Time
	UpdatedAt     time.Time
}

// TableName 固定表名，避免 GORM 复数化规则变化。
func (ShippingZone) TableName() string { return "shipping_zones" }

// chinaProvinces 是固定 34 个省级行政区白名单（不引入行政区划库，只精确到省级）。
var chinaProvinces = []string{
	"北京市", "天津市", "河北省", "山西省", "内蒙古自治区",
	"辽宁省", "吉林省", "黑龙江省",
	"上海市", "江苏省", "浙江省", "安徽省", "福建省", "江西省", "山东省",
	"河南省", "湖北省", "湖南省", "广东省", "广西壮族自治区", "海南省",
	"重庆市", "四川省", "贵州省", "云南省", "西藏自治区",
	"陕西省", "甘肃省", "青海省", "宁夏回族自治区", "新疆维吾尔自治区",
	"香港特别行政区", "澳门特别行政区", "台湾省",
}

// defaultProductWeightGrams 是商品未填重量时的计算重量（1 千克）。
const defaultProductWeightGrams = 1000

// validProvince 判断省份是否在白名单内（前后空格会被忽略，必须写全称）。
func validProvince(province string) bool {
	p := strings.TrimSpace(province)
	if p == "" {
		return false
	}
	for _, name := range chinaProvinces {
		if name == p {
			return true
		}
	}
	return false
}

// provinceShort 去掉省级行政区的后缀，便于把「广东」与「广东省」视为同一地区。
func provinceShort(name string) string {
	name = strings.TrimSpace(name)
	for _, suffix := range []string{"维吾尔自治区", "壮族自治区", "回族自治区", "特别行政区", "自治区", "省", "市"} {
		if strings.HasSuffix(name, suffix) && len(name) > len(suffix) {
			return strings.TrimSuffix(name, suffix)
		}
	}
	return name
}

// canonicalProvince 把「广东」「广东省」都归一成白名单里的全称，返回是否合法。
func canonicalProvince(region string) (string, bool) {
	r := strings.TrimSpace(region)
	if r == "" {
		return "", false
	}
	for _, name := range chinaProvinces {
		if name == r {
			return name, true
		}
	}
	want := provinceShort(r)
	for _, name := range chinaProvinces {
		if provinceShort(name) == want {
			return name, true
		}
	}
	return "", false
}

// splitZoneRegions 按中英文逗号、顿号、分号、斜杠、竖线和空白切分地区串。
func splitZoneRegions(s string) []string {
	return strings.FieldsFunc(s, func(r rune) bool {
		switch r {
		case ',', '，', '、', ';', '；', '/', '|', ' ', '\t', '\n', '\r':
			return true
		}
		return false
	})
}

// normalizeZoneRegions 校验并归一化地区串（去重后用「、」拼接），保持展示一致。
func normalizeZoneRegions(raw string) (string, error) {
	parts := splitZoneRegions(raw)
	out := make([]string, 0, len(parts))
	seen := make(map[string]bool, len(parts))
	for _, part := range parts {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		region := ""
		if part == "全国" {
			region = "全国"
		} else if name, ok := canonicalProvince(part); ok {
			region = name
		} else {
			return "", orderReject{reason: "地区「" + part + "」不是有效的省级行政区，请填全称如「广东省」，或填「全国」。"}
		}
		if seen[region] {
			continue
		}
		seen[region] = true
		out = append(out, region)
	}
	if len(out) == 0 {
		return "", orderReject{reason: "请填写适用的地区，例如「广东省、广西壮族自治区」，或填「全国」。"}
	}
	return strings.Join(out, "、"), nil
}

// zoneCoversProvince 判断模板是否覆盖某个省份。
func zoneCoversProvince(zone ShippingZone, province string) bool {
	province = strings.TrimSpace(province)
	if province == "" {
		return false
	}
	want := provinceShort(province)
	for _, raw := range splitZoneRegions(zone.Regions) {
		region := strings.TrimSpace(raw)
		if region == "" {
			continue
		}
		if region == "全国" {
			return true
		}
		if strings.EqualFold(region, province) || strings.EqualFold(provinceShort(region), want) {
			return true
		}
	}
	return false
}

// shippingZoneFor 挑出命中省份的模板：Sort 小的优先，Sort 相同取 ID 小的。
func shippingZoneFor(province string, zones []ShippingZone) (ShippingZone, bool) {
	var best ShippingZone
	found := false
	for _, zone := range zones {
		if !zone.Enabled || !zoneCoversProvince(zone, province) {
			continue
		}
		if !found || zone.Sort < best.Sort || (zone.Sort == best.Sort && zone.ID < best.ID) {
			best = zone
			found = true
		}
	}
	return best, found
}

// effectiveWeightGrams 把 0/负数重量按 1 千克计。
func effectiveWeightGrams(grams int) int {
	if grams <= 0 {
		return defaultProductWeightGrams
	}
	return grams
}

// shippingZoneFee 按首重与续重计算单个模板的运费（分），结果不为负。
func shippingZoneFee(zone ShippingZone, weightGrams int) int64 {
	first := zone.FirstWeightGrams
	if first <= 0 {
		first = defaultProductWeightGrams
	}
	weight := effectiveWeightGrams(weightGrams)
	if weight <= first {
		if zone.FirstFee < 0 {
			return 0
		}
		return zone.FirstFee
	}
	extra := (weight - first + 999) / 1000
	fee := zone.FirstFee + int64(extra)*zone.ExtraPerKgFee
	if fee < 0 {
		return 0
	}
	return fee
}

// shippingFeeForOrder 计算一单的运费。
//   - 虚拟商品不收运费；
//   - 命中地区模板时按重量计费，商品金额达到免邮门槛时免邮；
//   - 省份为空或没有命中模板时回退到全站统一运费（与旧行为一致）。
func shippingFeeForOrder(province string, weightGrams int, goods int64, virtual bool, site SiteSettings, zones []ShippingZone) int64 {
	if virtual || goods <= 0 {
		return 0
	}
	if zone, ok := shippingZoneFor(province, zones); ok {
		if site.ShopFreeShipping > 0 && goods >= site.ShopFreeShipping {
			return 0
		}
		return shippingZoneFee(zone, weightGrams)
	}
	return shippingFeeFor(goods, site)
}

// enabledShippingZones 读出所有启用的运费模板（按 Sort、ID 升序）。
func (a *App) enabledShippingZones() []ShippingZone {
	var zones []ShippingZone
	a.db.Where("enabled = ?", true).Order("sort asc, id asc").Find(&zones)
	return zones
}

// formatWeight 把克数格式化成便于阅读的重量，0 表示未统计。
func formatWeight(grams int) string {
	switch {
	case grams <= 0:
		return "—"
	case grams < 1000:
		return strconv.Itoa(grams) + " g"
	case grams%1000 == 0:
		return strconv.Itoa(grams/1000) + " kg"
	default:
		return strconv.FormatFloat(float64(grams)/1000, 'f', -1, 64) + " kg"
	}
}

// ---------- 后台：运费模板管理 ----------

func (a *App) adminShippingZones(c *gin.Context) {
	zones := make([]ShippingZone, 0, 16)
	a.db.Order("sort asc, id asc").Find(&zones)
	a.adminRender(c, http.StatusOK, "admin/shipping_zones", gin.H{
		"title":  "运费模板",
		"active": "shop-shipping-zones",
		"zones":  zones,
	})
}

func (a *App) adminShippingZoneNew(c *gin.Context) {
	zone := ShippingZone{FirstWeightGrams: defaultProductWeightGrams, Enabled: true}
	a.renderShippingZoneForm(c, zone, true, http.StatusOK, "")
}

func (a *App) adminShippingZoneEdit(c *gin.Context) {
	id := parseUint(c.Param("id"))
	zone := ShippingZone{}
	if id == 0 || a.db.First(&zone, id).Error != nil {
		a.SetFlash(c, "error", "运费模板不存在")
		c.Redirect(http.StatusFound, "/admin/shipping-zones")
		return
	}
	a.renderShippingZoneForm(c, zone, false, http.StatusOK, "")
}

// renderShippingZoneForm 渲染新增/编辑表单；firstFeeText/extraFeeText 按元回填。
func (a *App) renderShippingZoneForm(c *gin.Context, zone ShippingZone, isNew bool, status int, msg string) {
	title := "编辑运费模板"
	if isNew {
		title = "新建运费模板"
	}
	a.adminRender(c, status, "admin/shipping_zone_form", gin.H{
		"title":        title,
		"active":       "shop-shipping-zones",
		"isNew":        isNew,
		"zone":         zone,
		"firstFeeText": formatMoneyInput(zone.FirstFee),
		"extraFeeText": formatMoneyInput(zone.ExtraPerKgFee),
		"error":        msg,
	})
}

func (a *App) adminShippingZoneSave(c *gin.Context) {
	id := parseUint(c.PostForm("id"))
	isNew := id == 0

	zone := ShippingZone{}
	if !isNew && a.db.First(&zone, id).Error != nil {
		a.SetFlash(c, "error", "运费模板不存在")
		c.Redirect(http.StatusFound, "/admin/shipping-zones")
		return
	}

	fail := func(msg string) {
		a.renderShippingZoneForm(c, zone, isNew, http.StatusBadRequest, msg)
	}

	zone.Name = truncateRunes(strings.TrimSpace(c.PostForm("name")), 100)
	if zone.Name == "" {
		fail("请填写模板名称，例如「华东地区」。")
		return
	}

	regions, err := normalizeZoneRegions(c.PostForm("regions"))
	if err != nil {
		fail(err.Error())
		return
	}
	zone.Regions = regions

	firstWeight := atoiDefault(strings.TrimSpace(c.PostForm("first_weight_grams")), defaultProductWeightGrams)
	if firstWeight < 1 || firstWeight > 1000000 {
		fail("首重请填 1–1000000 的整数克，例如 1000。")
		return
	}
	zone.FirstWeightGrams = firstWeight

	firstFee, err := parseMoney(strings.TrimSpace(c.PostForm("first_fee")))
	if err != nil || firstFee < 0 {
		fail("首重费用格式不对，请填元，例如 8 或 8.00。")
		return
	}
	zone.FirstFee = firstFee

	extraFee, err := parseMoney(strings.TrimSpace(c.PostForm("extra_per_kg_fee")))
	if err != nil || extraFee < 0 {
		fail("续重费用格式不对，请填元，例如 3 或 3.00。")
		return
	}
	zone.ExtraPerKgFee = extraFee

	zone.Sort = atoiDefault(strings.TrimSpace(c.PostForm("sort")), 0)
	zone.Enabled = formFlag(c, "enabled") == "1"

	if isNew {
		// Select 显式列出字段，避免 Enabled=false 被 GORM 的默认值 true 覆盖。
		if err := a.db.Select("Name", "Regions", "FirstWeightGrams", "FirstFee", "ExtraPerKgFee", "Enabled", "Sort").Create(&zone).Error; err != nil {
			fail("保存运费模板失败：" + err.Error())
			return
		}
	} else if err := a.db.Save(&zone).Error; err != nil {
		fail("保存运费模板失败：" + err.Error())
		return
	}
	a.SetFlash(c, "success", "运费模板已保存")
	c.Redirect(http.StatusFound, "/admin/shipping-zones")
}

func (a *App) adminShippingZoneDelete(c *gin.Context) {
	id := parseUint(c.Param("id"))
	if id > 0 {
		a.db.Delete(&ShippingZone{}, id)
	}
	a.SetFlash(c, "success", "运费模板已删除")
	c.Redirect(http.StatusFound, "/admin/shipping-zones")
}

func (a *App) adminShippingZoneToggle(c *gin.Context) {
	id := parseUint(c.Param("id"))
	if id > 0 {
		zone := ShippingZone{}
		if a.db.First(&zone, id).Error == nil {
			zone.Enabled = !zone.Enabled
			a.db.Save(&zone)
		}
	}
	a.SetFlash(c, "success", "运费模板状态已更新")
	c.Redirect(http.StatusFound, "/admin/shipping-zones")
}
