package cms

import (
	"context"
	"fmt"
	"net/http"
	"sort"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"
)

func (a *App) adminDashboard(c *gin.Context) {
	count := func(q string, args ...any) int64 {
		var n int64
		a.db.Model(&Post{}).Where(q, args...).Count(&n)
		return n
	}

	publishedPosts := count("type = ? AND status = ?", TypePost, StatusPublish)
	draftPosts := count("type = ? AND status = ?", TypePost, StatusDraft)
	scheduledPosts := count("type = ? AND status = ?", TypePost, StatusScheduled)
	pages := count("type = ? AND status = ?", TypePage, StatusPublish)
	trashed := count("status = ?", StatusTrash)

	var pendingComments, approvedComments int64
	a.db.Model(&Comment{}).Where("status = ?", StatusPending).Count(&pendingComments)
	a.db.Model(&Comment{}).Where("status = ?", StatusApproved).Count(&approvedComments)

	var mediaCount int64
	var mediaSize int64
	a.db.Model(&Media{}).Count(&mediaCount)
	a.db.Model(&Media{}).Select("COALESCE(SUM(size), 0)").Scan(&mediaSize)

	var recentPosts []Post
	a.db.Preload("Author").Preload("Category").
		Where("type = ?", TypePost).
		Order("updated_at desc").Limit(5).Find(&recentPosts)

	var recentComments []Comment
	a.db.Preload("Post").Order("created_at desc").Limit(5).Find(&recentComments)

	regDays := a.registrationStats(14)
	regMax := int64(0)
	regTotal := int64(0)
	for _, d := range regDays {
		regTotal += d.Count
		if d.Count > regMax {
			regMax = d.Count
		}
	}
	regBars := make([]gin.H, 0, len(regDays))
	for _, d := range regDays {
		pct := 6
		if regMax > 0 {
			pct = 8 + int(float64(d.Count)/float64(regMax)*92)
		}
		regBars = append(regBars, gin.H{"day": d.Day, "count": d.Count, "pct": pct})
	}

	var forumQuestions, forumAnswers, forumHidden int64
	a.db.Model(&Question{}).Count(&forumQuestions)
	a.db.Model(&Answer{}).Count(&forumAnswers)
	a.db.Model(&Question{}).Where("status = ?", StatusHidden).Count(&forumHidden)

	a.adminRender(c, http.StatusOK, "admin/dashboard", gin.H{
		"title":            "仪表盘",
		"active":           "dashboard",
		"publishedPosts":   publishedPosts,
		"draftPosts":       draftPosts,
		"scheduledPosts":   scheduledPosts,
		"pages":            pages,
		"trashed":          trashed,
		"pendingComments":  pendingComments,
		"approvedComments": approvedComments,
		"mediaCount":       mediaCount,
		"mediaSize":        mediaSize,
		"recentPosts":      recentPosts,
		"recentComments":   recentComments,
		"regBars":          regBars,
		"regTotal":         regTotal,
		"communityStats": gin.H{
			"questions": forumQuestions,
			"answers":   forumAnswers,
			"hidden":    forumHidden,
		},
	})
}

func (a *App) adminUsers(c *gin.Context) {
	var users []User
	a.db.Order("id asc").Find(&users)

	type row struct {
		AuthorID uint
		Cnt      int64
	}
	var rows []row
	a.db.Model(&Post{}).Select("author_id, count(*) as cnt").Group("author_id").Scan(&rows)
	counts := make(map[uint]int64, len(rows))
	for _, r := range rows {
		counts[r.AuthorID] = r.Cnt
	}

	a.adminRender(c, http.StatusOK, "admin/users", gin.H{
		"title":  "用户",
		"active": "users",
		"users":  users,
		"counts": counts,
	})
}

func (a *App) adminUserNew(c *gin.Context) {
	a.adminRender(c, http.StatusOK, "admin/user_form", gin.H{
		"title":    "添加用户",
		"active":   "users",
		"editUser": &User{Role: RoleAuthor},
		"isNew":    true,
		"error":    "",
	})
}

func (a *App) adminUserEdit(c *gin.Context) {
	id := parseUint(c.Param("id"))
	var u User
	if err := a.db.First(&u, id).Error; err != nil {
		a.SetFlash(c, "error", "用户不存在")
		c.Redirect(http.StatusFound, "/admin/users")
		return
	}
	a.adminRender(c, http.StatusOK, "admin/user_form", gin.H{
		"title":    "编辑用户",
		"active":   "users",
		"editUser": &u,
		"isNew":    false,
		"error":    "",
	})
}

var validRoles = map[string]bool{RoleAdmin: true, RoleEditor: true, RoleAuthor: true, RoleMember: true}

func (a *App) adminUserSave(c *gin.Context) {
	id := parseUint(c.PostForm("id"))
	isNew := id == 0
	username := strings.TrimSpace(c.PostForm("username"))
	email := strings.TrimSpace(c.PostForm("email"))
	displayName := strings.TrimSpace(c.PostForm("display_name"))
	role := c.PostForm("role")
	password := c.PostForm("password")
	bio := strings.TrimSpace(c.PostForm("bio"))
	uploaderID := uint(0)
	if cu := a.CurrentUser(c); cu != nil {
		uploaderID = cu.ID
	}
	avatar := a.avatarFromForm(c, uploaderID)

	if role == "" || !validRoles[role] {
		role = RoleAuthor
	}

	u := &User{Username: username, Email: email, DisplayName: displayName, Role: role, Bio: bio, Avatar: avatar}
	if !isNew {
		if err := a.db.First(u, id).Error; err != nil {
			a.SetFlash(c, "error", "用户不存在")
			c.Redirect(http.StatusFound, "/admin/users")
			return
		}
		u.Username = username
		u.Email = email
		u.DisplayName = displayName
		u.Role = role
		u.Bio = bio
		u.Avatar = avatar
	}

	fail := func(msg string) {
		a.adminRender(c, http.StatusBadRequest, "admin/user_form", gin.H{
			"title":    "编辑用户",
			"active":   "users",
			"editUser": u,
			"isNew":    isNew,
			"error":    msg,
		})
	}

	if username == "" || email == "" {
		fail("用户名和邮箱都必须填写。")
		return
	}
	if !strings.Contains(email, "@") {
		fail("邮箱格式不正确。")
		return
	}
	if isNew && len(password) < minPasswordLength {
		fail("新用户密码至少 8 位。")
		return
	}
	if !isNew && password != "" && len(password) < minPasswordLength {
		fail("密码至少 8 位。")
		return
	}

	var dup int64
	q := a.db.Model(&User{}).Where("username = ? OR email = ?", username, email)
	if !isNew {
		q = q.Where("id <> ?", id)
	}
	q.Count(&dup)
	if dup > 0 {
		fail("用户名或邮箱已被占用。")
		return
	}

	if password != "" {
		hash, err := hashPassword(password)
		if err != nil {
			fail("密码加密失败。")
			return
		}
		u.PasswordHash = hash
	}

	if err := a.db.Save(u).Error; err != nil {
		fail("保存失败：" + err.Error())
		return
	}
	a.SetFlash(c, "success", "用户已保存")
	c.Redirect(http.StatusFound, "/admin/users")
}

func (a *App) adminUserDelete(c *gin.Context) {
	id := parseUint(c.Param("id"))
	current := a.CurrentUser(c)
	if id == 0 || (current != nil && id == current.ID) {
		a.SetFlash(c, "error", "不能删除当前登录的账号")
		c.Redirect(http.StatusFound, "/admin/users")
		return
	}

	var u User
	if err := a.db.First(&u, id).Error; err != nil {
		a.SetFlash(c, "error", "用户不存在")
		c.Redirect(http.StatusFound, "/admin/users")
		return
	}

	if u.Role == RoleAdmin {
		var admins int64
		a.db.Model(&User{}).Where("role = ?", RoleAdmin).Count(&admins)
		if admins <= 1 {
			a.SetFlash(c, "error", "至少要保留一个管理员")
			c.Redirect(http.StatusFound, "/admin/users")
			return
		}
	}

	var posts int64
	a.db.Model(&Post{}).Where("author_id = ?", id).Count(&posts)
	if posts > 0 {
		a.SetFlash(c, "error", "该用户还有内容，请先转移或删除其文章")
		c.Redirect(http.StatusFound, "/admin/users")
		return
	}

	a.db.Where("user_id = ?", id).Delete(&Session{})
	if err := a.db.Delete(&User{}, id).Error; err != nil {
		a.SetFlash(c, "error", "删除失败："+err.Error())
	} else {
		a.SetFlash(c, "success", "用户已删除")
	}
	c.Redirect(http.StatusFound, "/admin/users")
}

// sidebarWidgetForm 是设置页「侧栏小部件」卡片的展示模型。
type sidebarWidgetForm struct {
	Key     string
	Label   string
	Hint    string
	Enabled bool
	Title   string
	Content string
}

func (a *App) sidebarWidgetForms() []sidebarWidgetForm {
	m := a.settingsMap()
	widgets := []sidebarWidgetForm{
		{Key: "stats", Label: "站点概览", Hint: "留空正文时显示文章 / 评论 / 阅读 / 分类四项统计。"},
		{Key: "hot", Label: "热门阅读", Hint: "留空正文时按阅读量展示 5 篇文章。"},
		{Key: "replies", Label: "最新回复", Hint: "留空正文时展示最新 4 条评论。"},
		{Key: "subscribe", Label: "订阅卡片", Hint: "留空正文时显示「订阅 RSS」按钮。"},
		{Key: "hot_products", Label: "最热商品（商城侧栏）", Hint: "留空正文时按已付款销量展示 5 件商品，销量不足补上架商品。"},
		{Key: "hot_questions", Label: "最热帖子（社区侧栏）", Hint: "留空正文时按浏览数展示 5 个开放中的问题。"},
	}
	for i := range widgets {
		key := widgets[i].Key
		widgets[i].Enabled = m["sidebar_"+key+"_enabled"] != "0"
		widgets[i].Title = m["sidebar_"+key+"_title"]
		widgets[i].Content = m["sidebar_"+key+"_content"]
	}
	return widgets
}

func (a *App) adminSettingsGet(c *gin.Context) {
	a.adminRender(c, http.StatusOK, "admin/settings", gin.H{
		"title":          "设置",
		"active":         "settings",
		"settings":       a.settingsMap(),
		"storageDrivers": storageDrivers,
		"widgets":        a.sidebarWidgetForms(),
		"sidebarLayouts": a.sidebarLayoutForms(),
	})
}

// sidebarLayoutValue 把某类页面的勾选与排序号拼成 "key:order,key:order"；全不选时为 "none"。
func sidebarLayoutValue(c *gin.Context, pageType string) string {
	type item struct {
		key        string
		order, pos int
	}
	var items []item
	keys := sidebarModuleKeysFor(pageType)
	for i, key := range keys {
		prefix := "sb_" + pageType + "_" + key
		if formFlag(c, prefix) != "1" {
			continue
		}
		order := i + 1
		if n := atoiDefault(c.PostForm(prefix+"_n"), 0); n > 0 {
			order = n
		}
		items = append(items, item{key: key, order: order, pos: i})
	}
	if len(items) == 0 {
		return "none"
	}
	sort.Slice(items, func(i, j int) bool {
		if items[i].order != items[j].order {
			return items[i].order < items[j].order
		}
		return items[i].pos < items[j].pos
	})
	parts := make([]string, 0, len(items))
	for _, it := range items {
		parts = append(parts, it.key+":"+strconv.Itoa(it.order))
	}
	return strings.Join(parts, ",")
}

// settingsKVFromForm 把设置表单转换为键值对；密钥为空表示「保持原值」。
// localAssetURL 只接受站内路径或 http(s) 绝对地址，其余一律清空。
func localAssetURL(raw string) string {
	v := strings.TrimSpace(raw)
	if v == "" {
		return ""
	}
	if strings.HasPrefix(v, "/") || strings.HasPrefix(v, "http://") || strings.HasPrefix(v, "https://") {
		return v
	}
	return ""
}

func (a *App) settingsKVFromForm(c *gin.Context) map[string]string {
	kv := map[string]string{
		"site_title":                    strings.TrimSpace(c.PostForm("site_title")),
		"site_tagline":                  strings.TrimSpace(c.PostForm("site_tagline")),
		"site_description":              strings.TrimSpace(c.PostForm("site_description")),
		"site_keywords":                 strings.TrimSpace(c.PostForm("site_keywords")),
		"site_url":                      strings.TrimRight(strings.TrimSpace(c.PostForm("site_url")), "/"),
		"admin_email":                   strings.TrimSpace(c.PostForm("admin_email")),
		"trusted_proxies":               strings.TrimSpace(c.PostForm("trusted_proxies")),
		"footer_text":                   truncateRunes(strings.TrimSpace(c.PostForm("footer_text")), 500),
		"footer_links":                  truncateRunes(strings.TrimSpace(c.PostForm("footer_links")), 1200),
		"comments_enabled":              formFlag(c, "comments_enabled"),
		"comment_moderation":            formFlag(c, "comment_moderation"),
		"nav_search_enabled":            formFlag(c, "nav_search_enabled"),
		"nav_categories_enabled":        formFlag(c, "nav_categories_enabled"),
		"sidebar_stats_enabled":         formFlag(c, "sidebar_stats_enabled"),
		"sidebar_hot_enabled":           formFlag(c, "sidebar_hot_enabled"),
		"sidebar_replies_enabled":       formFlag(c, "sidebar_replies_enabled"),
		"sidebar_subscribe_enabled":     formFlag(c, "sidebar_subscribe_enabled"),
		"sidebar_hot_products_enabled":  formFlag(c, "sidebar_hot_products_enabled"),
		"sidebar_hot_questions_enabled": formFlag(c, "sidebar_hot_questions_enabled"),
		"community_enabled":             formFlag(c, "community_enabled"),
		"community_review":              formFlag(c, "community_review"),
		"shop_enabled":                  formFlag(c, "shop_enabled"),
		"sensitive_words_enabled":       formFlag(c, "sensitive_words_enabled"),
	}
	perPage := atoiDefault(c.PostForm("posts_per_page"), 10)
	if perPage < 1 || perPage > 100 {
		perPage = 10
	}
	kv["posts_per_page"] = strconv.Itoa(perPage)
	forumPerPage := atoiDefault(c.PostForm("community_per_page"), 15)
	if forumPerPage < 5 || forumPerPage > 50 {
		forumPerPage = 15
	}
	kv["community_per_page"] = strconv.Itoa(forumPerPage)
	shopPerPage := atoiDefault(c.PostForm("shop_per_page"), 12)
	if shopPerPage < 4 || shopPerPage > 48 {
		shopPerPage = 12
	}
	kv["shop_per_page"] = strconv.Itoa(shopPerPage)
	shippingFee, err := parseMoney(c.PostForm("shop_shipping_fee"))
	if err != nil || shippingFee < 0 {
		shippingFee = 0
	}
	kv["shop_shipping_fee"] = strconv.FormatInt(shippingFee, 10)
	freeShipping, err := parseMoney(c.PostForm("shop_free_shipping"))
	if err != nil || freeShipping < 0 {
		freeShipping = 0
	}
	kv["shop_free_shipping"] = strconv.FormatInt(freeShipping, 10)

	// 在线支付：易支付（通用）与虎皮椒共用一个开关，同一时间只走一个网关。
	kv["pay_enabled"] = formFlag(c, "pay_enabled")
	provider := strings.TrimSpace(c.PostForm("pay_provider"))
	if provider != PayProviderEpay && provider != PayProviderHupijiao {
		provider = PayProviderEpay
	}
	kv["pay_provider"] = provider
	kv["epay_gateway"] = strings.TrimSpace(c.PostForm("epay_gateway"))
	kv["epay_pid"] = strings.TrimSpace(c.PostForm("epay_pid"))
	kv["epay_sitename"] = truncateRunes(strings.TrimSpace(c.PostForm("epay_sitename")), 60)
	epayType := strings.TrimSpace(c.PostForm("epay_type"))
	if epayType != PayChannelAlipay && epayType != PayChannelWxpay {
		epayType = PayChannelAlipay
	}
	kv["epay_type"] = epayType
	gateway := strings.TrimSpace(c.PostForm("hupijiao_gateway"))
	if gateway == "" {
		gateway = hupijiaoDefaultGateway
	}
	kv["hupijiao_gateway"] = gateway
	kv["hupijiao_appid"] = strings.TrimSpace(c.PostForm("hupijiao_appid"))
	wxGateway := strings.TrimSpace(c.PostForm("hupijiao_wx_gateway"))
	if wxGateway == "" {
		wxGateway = hupijiaoDefaultGateway
	}
	kv["hupijiao_wx_gateway"] = wxGateway
	kv["hupijiao_wx_appid"] = strings.TrimSpace(c.PostForm("hupijiao_wx_appid"))
	if secret, ok := c.GetPostForm("epay_key"); ok && strings.TrimSpace(secret) != "" && secret != "********" {
		kv["epay_key"] = strings.TrimSpace(secret)
	}
	if secret, ok := c.GetPostForm("hupijiao_secret"); ok && strings.TrimSpace(secret) != "" && secret != "********" {
		kv["hupijiao_secret"] = strings.TrimSpace(secret)
	}
	if secret, ok := c.GetPostForm("hupijiao_wx_secret"); ok && strings.TrimSpace(secret) != "" && secret != "********" {
		kv["hupijiao_wx_secret"] = strings.TrimSpace(secret)
	}
	action := strings.TrimSpace(c.PostForm("sensitive_words_action"))
	if action != "mask" && action != "block" {
		action = "mask"
	}
	kv["sensitive_words_action"] = action
	for _, pageType := range []string{"home", "post", "page", "archive", "shop", "community"} {
		kv["sidebar_layout_"+pageType] = sidebarLayoutValue(c, pageType)
	}
	if raw, ok := c.GetPostForm("sensitive_whitelist"); ok {
		kv["sensitive_whitelist"] = truncateRunes(strings.TrimSpace(raw), 5000)
	}

	prefix := strings.Trim(strings.TrimSpace(c.PostForm("permalink_prefix")), "/")
	if !validPrefix(prefix) || len(prefix) > 40 {
		prefix = "archives"
	}
	kv["permalink_prefix"] = prefix
	kv["seo_default_og_image"] = strings.TrimSpace(c.PostForm("seo_default_og_image"))
	kv["seo_sitemap_enabled"] = formFlag(c, "seo_sitemap_enabled")
	kv["seo_sitemap_taxonomies"] = formFlag(c, "seo_sitemap_taxonomies")
	kv["seo_robots_admin"] = formFlag(c, "seo_robots_admin")
	kv["seo_jsonld_enabled"] = formFlag(c, "seo_jsonld_enabled")
	rssItems := atoiDefault(c.PostForm("seo_rss_items"), 20)
	if rssItems < 1 || rssItems > 200 {
		rssItems = 20
	}
	kv["seo_rss_items"] = strconv.Itoa(rssItems)
	rssLang := truncateRunes(strings.TrimSpace(c.PostForm("seo_rss_language")), 20)
	if rssLang == "" {
		rssLang = "zh-CN"
	}
	kv["seo_rss_language"] = rssLang

	// 站点标识：Logo 与站点图标（favicon），以及前台最大宽度。
	kv["site_logo"] = localAssetURL(c.PostForm("site_logo"))
	kv["site_favicon"] = localAssetURL(c.PostForm("site_favicon"))
	width := atoiDefault(c.PostForm("theme_content_width"), 1200)
	if width < 960 || width > 1600 {
		width = 1200
	}
	kv["theme_content_width"] = strconv.Itoa(width)

	// 邮件通知：SMTP 配置与总开关；密码留空表示不修改。
	kv["smtp_host"] = strings.TrimSpace(c.PostForm("smtp_host"))
	smtpPort := atoiDefault(c.PostForm("smtp_port"), 587)
	if smtpPort < 1 || smtpPort > 65535 {
		smtpPort = 587
	}
	kv["smtp_port"] = strconv.Itoa(smtpPort)
	kv["smtp_user"] = strings.TrimSpace(c.PostForm("smtp_user"))
	kv["smtp_from"] = strings.TrimSpace(c.PostForm("smtp_from"))
	kv["notify_email_enabled"] = formFlag(c, "notify_email_enabled")
	if pass, ok := c.GetPostForm("smtp_pass"); ok && strings.TrimSpace(pass) != "" && pass != "********" {
		kv["smtp_pass"] = pass
	}
	for _, key := range []string{
		"mail_tpl_digest_subject", "mail_tpl_digest_text", "mail_tpl_digest_html",
		"mail_tpl_test_subject", "mail_tpl_test_text", "mail_tpl_test_html",
		"mail_tpl_security_subject", "mail_tpl_security_text", "mail_tpl_security_html",
		"mail_tpl_login_subject", "mail_tpl_login_text", "mail_tpl_login_html",
	} {
		if raw, ok := c.GetPostForm(key); ok {
			kv[key] = truncateRunes(strings.TrimSpace(raw), 20000)
		}
	}
	logDays := atoiDefault(c.PostForm("mail_log_retention_days"), 30)
	if logDays < 1 || logDays > 365 {
		logDays = 30
	}
	kv["mail_log_retention_days"] = strconv.Itoa(logDays)
	// 右侧小部件：自定义标题与正文（正文为空时前台显示内置内容）。
	for i := 1; i <= 3; i++ {
		prefix := "banner" + strconv.Itoa(i) + "_"
		kv[prefix+"image"] = localAssetURL(strings.TrimSpace(c.PostForm(prefix + "image")))
		kv[prefix+"title"] = truncateRunes(strings.TrimSpace(c.PostForm(prefix+"title")), 60)
		kv[prefix+"text"] = truncateRunes(strings.TrimSpace(c.PostForm(prefix+"text")), 120)
		kv[prefix+"link"] = localAssetURL(strings.TrimSpace(c.PostForm(prefix + "link")))
	}
	kv["announce_enabled"] = formFlag(c, "announce_enabled")
	kv["announce_title"] = truncateRunes(strings.TrimSpace(c.PostForm("announce_title")), 40)
	kv["float_buttons_enabled"] = formFlag(c, "float_buttons_enabled")
	for i := 1; i <= 3; i++ {
		prefix := "float" + strconv.Itoa(i) + "_"
		kv[prefix+"label"] = truncateRunes(strings.TrimSpace(c.PostForm(prefix+"label")), 12)
		kv[prefix+"url"] = localAssetURL(strings.TrimSpace(c.PostForm(prefix + "url")))
	}

	for _, key := range []string{"stats", "hot", "replies", "subscribe", "hot_products", "hot_questions"} {
		title := strings.TrimSpace(c.PostForm("sidebar_" + key + "_title"))
		if len([]rune(title)) > 40 {
			title = string([]rune(title)[:40])
		}
		content := strings.TrimSpace(c.PostForm("sidebar_" + key + "_content"))
		if len([]rune(content)) > 5000 {
			content = string([]rune(content)[:5000])
		}
		kv["sidebar_"+key+"_title"] = title
		kv["sidebar_"+key+"_content"] = content
	}

	driver := strings.TrimSpace(c.PostForm("storage_driver"))
	switch driver {
	case "", "local", "s3", "oss", "qiniu":
	default:
		driver = "local"
	}
	kv["storage_driver"] = driver
	kv["storage_endpoint"] = strings.TrimSpace(c.PostForm("storage_endpoint"))
	kv["storage_region"] = strings.TrimSpace(c.PostForm("storage_region"))
	kv["storage_bucket"] = strings.TrimSpace(c.PostForm("storage_bucket"))
	kv["storage_access_key"] = strings.TrimSpace(c.PostForm("storage_access_key"))
	kv["storage_public_base"] = strings.TrimRight(strings.TrimSpace(c.PostForm("storage_public_base")), "/")
	kv["storage_path_style"] = formFlag(c, "storage_path_style")
	if secret := strings.TrimSpace(c.PostForm("storage_secret_key")); secret != "" {
		kv["storage_secret_key"] = secret
	}

	// 外部搜索（Meilisearch）：引擎枚举归一，地址去尾部斜杠，密钥留空表示不修改。
	engine := strings.ToLower(strings.TrimSpace(c.PostForm("search_engine")))
	if engine != SearchEngineMeili {
		engine = SearchEngineBuiltin
	}
	kv["search_engine"] = engine
	kv["meili_url"] = strings.TrimRight(strings.TrimSpace(c.PostForm("meili_url")), "/")
	kv["meili_index_prefix"] = normalizeMeiliPrefix(c.PostForm("meili_index_prefix"))
	if secret, ok := c.GetPostForm("meili_api_key"); ok && strings.TrimSpace(secret) != "" && secret != "********" {
		kv["meili_api_key"] = strings.TrimSpace(secret)
	}
	return kv
}

func (a *App) adminSettingsSave(c *gin.Context) {
	kv := a.settingsKVFromForm(c)
	if kv["site_title"] == "" {
		a.SetFlash(c, "error", "站点标题不能为空")
		c.Redirect(http.StatusFound, "/admin/settings")
		return
	}
	if err := validateTrustedProxies(kv["trusted_proxies"]); err != nil {
		a.SetFlash(c, "error", err.Error())
		c.Redirect(http.StatusFound, "/admin/settings")
		return
	}
	if err := validateMeiliURL(kv["meili_url"]); err != nil {
		a.SetFlash(c, "error", err.Error())
		c.Redirect(http.StatusFound, "/admin/settings")
		return
	}
	// 邮件模板里的未知占位符不会被替换，保存前直接拦下并给出可用变量。
	if err := validateMailTemplatesFromKV(kv); err != nil {
		a.SetFlash(c, "error", "保存失败："+err.Error())
		c.Redirect(http.StatusFound, "/admin/settings")
		return
	}
	if err := a.saveSettings(kv); err != nil {
		a.SetFlash(c, "error", "保存失败："+err.Error())
		c.Redirect(http.StatusFound, "/admin/settings")
		return
	}

	// 非本地存储时立刻校验配置，配置不全也给用户一个明确提示。
	a.invalidateSensitiveWords()
	msg := "设置已保存"
	SetPostPrefix(kv["permalink_prefix"])
	if cfg := storageConfigFromSettings(kv); cfg.Driver != "" && cfg.Driver != "local" {
		if _, err := buildStorage(cfg, a.cfg.UploadDir); err != nil {
			a.SetFlash(c, "error", "设置已保存，但存储配置不完整："+err.Error())
			c.Redirect(http.StatusFound, "/admin/settings")
			return
		}
	}
	if kv["search_engine"] == SearchEngineMeili && kv["meili_url"] == "" {
		a.SetFlash(c, "error", "设置已保存，但尚未填写 Meilisearch 服务地址，前台搜索会回退到内置搜索；填写并保存后再点「重建搜索索引」")
		c.Redirect(http.StatusFound, "/admin/settings")
		return
	}
	a.SetFlash(c, "success", msg)
	c.Redirect(http.StatusFound, "/admin/settings")
}

// adminSettingsReindexSearch 用设置页当前填写的搜索配置触发一次 Meilisearch 全量
// 重建。只保存搜索相关字段（而不是整张设置表单），这样即使请求只带了搜索字段，
// 也不会把其它设置清空；点按钮前刚填的 URL/密钥会先生效，再执行重建。
func (a *App) adminSettingsReindexSearch(c *gin.Context) {
	updates := searchSettingsFromRequest(c)
	if raw, ok := updates["meili_url"]; ok {
		if err := validateMeiliURL(raw); err != nil {
			a.SetFlash(c, "error", "重建失败："+err.Error())
			c.Redirect(http.StatusFound, "/admin/settings")
			return
		}
	}
	if len(updates) > 0 {
		if err := a.saveSettings(updates); err != nil {
			a.SetFlash(c, "error", "保存搜索配置失败："+err.Error())
			c.Redirect(http.StatusFound, "/admin/settings")
			return
		}
	}
	res, err := a.ReindexMeiliSearch(c.Request.Context())
	if err != nil {
		a.SetFlash(c, "error", "重建搜索索引失败："+err.Error())
		c.Redirect(http.StatusFound, "/admin/settings")
		return
	}
	a.SetFlash(c, "success", fmt.Sprintf("搜索索引已重建：文章 %d 篇，问答 %d 条", res.Posts, res.Questions))
	c.Redirect(http.StatusFound, "/admin/settings")
}

// adminStorageTest 先保存表单，再用当前配置写入/删除一个探针对象。
func (a *App) adminStorageTest(c *gin.Context) {
	kv := a.settingsKVFromForm(c)
	if err := validateMailTemplatesFromKV(kv); err != nil {
		a.SetFlash(c, "error", "保存失败："+err.Error())
		c.Redirect(http.StatusFound, "/admin/settings")
		return
	}
	if err := a.saveSettings(kv); err != nil {
		a.SetFlash(c, "error", "保存配置失败："+err.Error())
		c.Redirect(http.StatusFound, "/admin/settings")
		return
	}
	SetPostPrefix(kv["permalink_prefix"])
	store, err := buildStorage(storageConfigFromSettings(kv), a.cfg.UploadDir)
	if err != nil {
		a.SetFlash(c, "error", "配置不完整："+err.Error())
		c.Redirect(http.StatusFound, "/admin/settings")
		return
	}
	if err := testStorage(context.Background(), store); err != nil {
		a.SetFlash(c, "error", "存储「"+store.Name()+"」连接失败："+err.Error())
		c.Redirect(http.StatusFound, "/admin/settings")
		return
	}
	a.SetFlash(c, "success", "存储「"+store.Name()+"」连接正常，测试对象已自动清理")
	c.Redirect(http.StatusFound, "/admin/settings")
}

// formFlag 处理「隐藏域 0 + 复选框 1」的提交：只要任一值为真就算开启。
// 直接用 PostForm 取首个值会拿到隐藏域的 0，导致保存后开关总是关闭。
func formFlag(c *gin.Context, name string) string {
	for _, v := range c.PostFormArray(name) {
		if v == "1" || v == "on" || v == "true" {
			return "1"
		}
	}
	return "0"
}
func boolString(v string) string {
	if v == "1" || v == "on" || v == "true" {
		return "1"
	}
	return "0"
}

// profileData 组装个人资料页数据，GET 与生成恢复码后的直接渲染共用。
func (a *App) profileData(c *gin.Context) gin.H {
	data := gin.H{
		"title":  "个人资料",
		"active": "profile",
	}
	if user := a.CurrentUser(c); user != nil {
		if user.RecoveryEmail != "" {
			data["recoveryEmail"] = user.RecoveryEmail
			data["recoveryVerified"] = user.RecoveryEmailVerified
		}
		if user.TwoFactorEnabled {
			data["twofaEnabled"] = true
			data["recoveryRemaining"] = a.recoveryCodesRemaining(user.ID)
		} else if user.TwoFactorSecret != "" {
			data["twofaPending"] = true
			data["twofaSecret"] = user.TwoFactorSecret
			uri := totpProvisioningURI(user.TwoFactorSecret, user.Username)
			data["twofaURI"] = uri
			if svg, err := qrCodeSVG(uri); err == nil {
				data["twofaQR"] = svg
			}
		}
	}
	return data
}

func (a *App) adminProfileGet(c *gin.Context) {
	a.adminRender(c, http.StatusOK, "admin/profile", a.profileData(c))
}

// adminProfile2FASetup 生成新的 TOTP 密钥并暂存，等待用户用验证器确认。
func (a *App) adminProfile2FASetup(c *gin.Context) {
	user := a.CurrentUser(c)
	if user == nil {
		c.AbortWithStatus(http.StatusUnauthorized)
		return
	}
	ok, msg := a.start2FASetup(user)
	a.flashResult(c, ok, msg)
	c.Redirect(http.StatusFound, "/admin/profile")
}

// adminProfile2FAEnable 校验验证码后正式开启两步验证。
func (a *App) adminProfile2FAEnable(c *gin.Context) {
	user := a.CurrentUser(c)
	if user == nil {
		c.AbortWithStatus(http.StatusUnauthorized)
		return
	}
	ok, msg := a.enable2FAWithCode(user, c.PostForm("code"))
	a.flashResult(c, ok, msg)
	c.Redirect(http.StatusFound, "/admin/profile")
}

// adminProfile2FADisable 校验当前密码与验证码后关闭两步验证并清除密钥。
func (a *App) adminProfile2FADisable(c *gin.Context) {
	user := a.CurrentUser(c)
	if user == nil {
		c.AbortWithStatus(http.StatusUnauthorized)
		return
	}
	ok, msg := a.disable2FAWithPassword(user, c.PostForm("password"), c.PostForm("code"))
	a.flashResult(c, ok, msg)
	c.Redirect(http.StatusFound, "/admin/profile")
}

// adminProfileRecoveryGenerate 校验当前密码后生成一批一次性恢复码，
// 明文只在本页展示一次，库里只存哈希。
func (a *App) adminProfileRecoveryGenerate(c *gin.Context) {
	user := a.CurrentUser(c)
	if user == nil {
		c.AbortWithStatus(http.StatusUnauthorized)
		return
	}
	codes, ok, msg := a.generateRecoveryCodes(user, c.PostForm("password"))
	if !ok {
		a.flashResult(c, false, msg)
		c.Redirect(http.StatusFound, "/admin/profile")
		return
	}
	data := a.profileData(c)
	data["recoveryCodes"] = codes
	data["recoveryRemaining"] = int64(len(codes))
	a.adminRender(c, http.StatusOK, "admin/profile", data)
}

// adminLoginLogs 展示登录审计记录，可按结果筛选。
func (a *App) adminLoginLogs(c *gin.Context) {
	perPage := 50
	page := atoiDefault(c.Query("page"), 1)
	result := c.Query("result")

	q := a.db.Model(&LoginLog{})
	switch result {
	case "success":
		q = q.Where("success = ?", true)
	case "fail":
		q = q.Where("success = ?", false)
	}
	var total int64
	q.Count(&total)
	pager := a.paginate(c, page, perPage, int(total))

	var logs []LoginLog
	q.Order("id desc").Offset((pager.Page - 1) * perPage).Limit(perPage).Find(&logs)

	a.adminRender(c, http.StatusOK, "admin/login_logs", gin.H{
		"title":      "登录审计",
		"active":     "login-logs",
		"logs":       logs,
		"pagination": pager,
		"result":     result,
		"total":      total,
	})
}

// avatarFromForm 解析头像：优先使用上传的图片，其次使用表单里的地址；都没有则清空。
func (a *App) avatarFromForm(c *gin.Context, uploaderID uint) string {
	if fh, err := c.FormFile("avatar_file"); err == nil && fh != nil && fh.Size > 0 {
		if m, err := a.saveUpload(fh, uploaderID); err == nil {
			if err := a.db.Create(m).Error; err == nil {
				return m.URL
			}
		}
	}
	return cleanAvatarURL(c.PostForm("avatar"))
}

func (a *App) adminProfileSave(c *gin.Context) {
	user := a.CurrentUser(c)
	email := strings.TrimSpace(c.PostForm("email"))
	displayName := strings.TrimSpace(c.PostForm("display_name"))
	bio := strings.TrimSpace(c.PostForm("bio"))
	avatar := a.avatarFromForm(c, user.ID)

	fail := func(msg string) {
		u := *user
		u.Email = email
		u.DisplayName = displayName
		u.Bio = bio
		u.Avatar = avatar
		a.adminRender(c, http.StatusBadRequest, "admin/profile", gin.H{
			"title":  "个人资料",
			"active": "profile",
			"user":   &u,
			"error":  msg,
		})
	}

	if email == "" || !strings.Contains(email, "@") {
		fail("请填写有效的邮箱。")
		return
	}
	var dup int64
	a.db.Model(&User{}).Where("email = ? AND id <> ?", email, user.ID).Count(&dup)
	if dup > 0 {
		fail("该邮箱已被其他账号使用。")
		return
	}

	updates := map[string]any{"email": email, "display_name": displayName, "bio": bio, "avatar": avatar}
	if err := a.db.Model(&User{}).Where("id = ?", user.ID).Updates(updates).Error; err != nil {
		fail("保存失败：" + err.Error())
		return
	}
	a.SetFlash(c, "success", "资料已更新")
	c.Redirect(http.StatusFound, "/admin/profile")
}

func (a *App) adminPasswordSave(c *gin.Context) {
	user := a.CurrentUser(c)
	current := c.PostForm("current_password")
	newPass := c.PostForm("new_password")
	confirm := c.PostForm("confirm_password")

	fail := func(msg string) {
		a.adminRender(c, http.StatusBadRequest, "admin/profile", gin.H{
			"title":  "个人资料",
			"active": "profile",
			"error":  msg,
		})
	}

	if !checkPassword(user.PasswordHash, current) {
		fail("当前密码不正确。")
		return
	}
	if len(newPass) < minPasswordLength {
		fail("新密码至少 8 位。")
		return
	}
	if newPass != confirm {
		fail("两次输入的新密码不一致。")
		return
	}

	hash, err := hashPassword(newPass)
	if err != nil {
		fail("密码加密失败。")
		return
	}
	if err := a.db.Model(&User{}).Where("id = ?", user.ID).Update("password_hash", hash).Error; err != nil {
		fail("保存失败：" + err.Error())
		return
	}
	// 修改密码后踢掉其他设备上的会话。
	if s := a.CurrentSession(c); s != nil {
		a.db.Where("user_id = ? AND id <> ?", user.ID, s.ID).Delete(&Session{})
	}
	a.SetFlash(c, "success", "密码已修改")
	c.Redirect(http.StatusFound, "/admin/profile")
}
