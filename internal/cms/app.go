package cms

import (
	"errors"
	"fmt"
	"html/template"
	"log"
	"mime"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/extension"
	"github.com/yuin/goldmark/renderer/html"
	"golang.org/x/crypto/bcrypt"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
)

// App 聚合数据库、模板、路由等运行时依赖。
type App struct {
	cfg       Config
	db        *gorm.DB
	router    *gin.Engine
	templates map[string]*template.Template
	md        goldmark.Markdown
	limiter   *loginLimiter
	cache     *cacheStore
	metrics   *metricsStore
	geo       *geoService
	sensitive sensitiveCache
	tplMu     sync.RWMutex
	assetOnce sync.Once
	assetVer  string
	themeMu   sync.Mutex
	themeVer  map[string]string
	mailMu    sync.Mutex
	mailQueue map[uint][]mailItem
	mailLoop  sync.Once
	// mailSender 在测试里替换成内存收集器，正常运行时为 nil（走 SMTP）。
	mailSender func(to, subject, text, html string) error
	installed  bool
	stateMu    sync.RWMutex
	installMu  sync.Mutex
	restoreMu  sync.Mutex

	// 站点配置快照：settings 表在一次请求里会被读 3–5 次，这里缓存整表，
	// 写路径（saveSettings / seed / 迁移）主动失效，另有 TTL 兜底。
	settingsMu sync.RWMutex
	settingsKV map[string]string
	settingsAt time.Time

	// 缩略图地址缓存：前台列表每张图都会调 thumbURL，命中后不再查 media 表。
	thumbMu sync.Mutex
	thumbKV map[string]thumbEntry

	// 浏览数在内存里累计，攒够一批再落库：每次 GET 都写一次会把 SQLite 写锁拖成瓶颈。
	viewsMu      sync.Mutex
	viewsPending map[uint]int
	viewsDirtyAt time.Time

	backupMu      sync.Mutex
	backupOnce    sync.Once
	backupStarted time.Time
	backupState   backupStatus

	publishOnce sync.Once
}

// New 初始化数据库、种子数据、模板与路由。
func New(cfg Config) (*App, error) {
	// Windows 的注册表里常常没有 .webp 的 MIME，显式注册一次，
	// 让 /uploads/*.webp 以 image/webp 返回而不是 octet-stream。
	mime.AddExtensionType(".webp", "image/webp")

	if err := os.MkdirAll(cfg.UploadDir, 0o755); err != nil {
		return nil, fmt.Errorf("创建上传目录失败: %w", err)
	}

	a := &App{
		cfg:     cfg,
		md:      newMarkdown(),
		limiter: newLoginLimiter(6, 15*time.Minute),
		cache:   newCacheStore(),
		metrics: newMetricsStore(),
	}
	// 归属地库是可选的：优先仓库自带 assets/，其次运行时数据目录。
	a.geo = openGeoService("assets/ip2region_v4.xdb", filepath.Join(cfg.DataDir, "ip2region_v4.xdb"))

	// 没有数据库配置时进入安装向导，而不是直接报错退出。
	if cfg.Driver != "" {
		if err := a.connectDatabase(cfg.Driver, cfg.DSN, cfg.SeedDemo); err != nil {
			return nil, err
		}
	}

	if err := a.loadTemplates(); err != nil {
		return nil, err
	}

	if !cfg.Debug {
		gin.SetMode(gin.ReleaseMode)
	}
	a.router = a.buildRouter()
	a.startBackupScheduler()
	a.startPublishScheduler()
	return a, nil
}

// connectDatabase 打开数据库、迁移并写入种子数据。
func (a *App) connectDatabase(driver, dsn string, demo int) error {
	db, err := openDB(driver, dsn)
	if err != nil {
		return err
	}
	a.db = db
	a.cfg.Driver = driver
	a.cfg.DSN = dsn
	// 升级前先留一份旧版本备份：即使新版本的迁移有问题，也能回到旧库。
	a.backupBeforeUpgrade()
	if err := a.migrate(); err != nil {
		return err
	}
	if err := a.seed(); err != nil {
		return err
	}
	if demo > 0 {
		if n, err := a.generateDemoPosts(demo); err != nil {
			log.Printf("生成示例文章失败: %v", err)
		} else if n > 0 {
			log.Printf("已生成 %d 篇 Markdown 教程示例文章", n)
		}
	}
	SetPostPrefix(a.SiteSettings().PermalinkPrefix)
	a.setInstalled(true)
	a.recordAppVersion()
	return nil
}

// Installed 表示数据库已就绪，可以对外提供服务。
func (a *App) Installed() bool {
	a.stateMu.RLock()
	defer a.stateMu.RUnlock()
	return a.installed
}

func (a *App) setInstalled(v bool) {
	a.stateMu.Lock()
	a.installed = v
	a.stateMu.Unlock()
}

// DB 暴露数据库句柄，供测试或扩展使用。
func (a *App) DB() *gorm.DB { return a.db }

// Router 返回 HTTP 处理器。
func (a *App) Router() *gin.Engine { return a.router }

func (a *App) migrate() error {
	// 降级保护：数据已经被更新版本迁移过时，旧二进制不能继续写。
	if a.db.Migrator().HasTable(&Setting{}) {
		var row Setting
		if err := a.db.Where(&Setting{Key: "schema_version"}).First(&row).Error; err == nil {
			if old := atoiDefault(row.Value, 0); old > SchemaVersion {
				return fmt.Errorf("数据库结构版本为 %d，高于当前程序支持的 %d；请升级程序，不要用旧版本降级运行", old, SchemaVersion)
			}
		}
	}
	if err := a.db.AutoMigrate(
		&User{}, &Session{}, &Category{}, &Tag{}, &Post{},
		&Comment{}, &Media{}, &Setting{}, &MenuItem{},
		&PostRevision{}, &AutosaveDraft{},
		&Question{}, &Answer{}, &ForumComment{}, &ForumTag{}, &SensitiveWord{}, &QuestionFollow{}, &Notification{}, &Message{}, &Report{},
		&NotificationPreference{}, &SensitiveHit{}, &MessageBlock{},
		&ModerationAppeal{}, &ModerationLog{},
		&Announcement{},
		&Product{}, &Order{}, &OrderItem{}, &CartItem{}, &Coupon{}, &ShippingZone{},
		&MailLog{}, &EmailUnsubscribe{},
		&SchemaMigration{},
		&LoginLog{},
		&TwoFactorRecoveryCode{},
	); err != nil {
		return fmt.Errorf("数据库迁移失败: %w", err)
	}
	// 显式迁移台账：记录哪些版本已应用，并执行尚未执行的数据迁移。
	if err := a.applySchemaMigrations(); err != nil {
		return err
	}
	// 搜索索引每次启动都校验一遍：AutoMigrate 重建表可能带走触发器，
	// 这里补齐并重建索引；其它数据库上是空操作。
	if err := a.ensureSearchIndex(); err != nil {
		return err
	}
	if a.db.Migrator().HasTable(&Setting{}) {
		if err := a.saveSettings(map[string]string{"schema_version": strconv.Itoa(SchemaVersion)}); err != nil {
			return err
		}
	}
	return nil
}

// 默认站点配置。仅在键不存在时写入，不会覆盖用户修改。
var defaultSettings = map[string]string{
	"site_title":          "我的 CMS 站点",
	"site_tagline":        "用 Go 驱动的内容管理系统",
	"site_description":    "一个基于 Go + Gin + GORM 的轻量级 CMS。",
	"site_keywords":       "Go,CMS,博客",
	"site_url":            "",
	"admin_email":         "admin@example.com",
	"posts_per_page":      "10",
	"comments_enabled":    "1",
	"comment_moderation":  "1",
	"footer_text":         "由 Go CMS 强力驱动",
	"permalink_structure": "/archives/{slug}",

	"nav_search_enabled":        "1",
	"announce_enabled":          "1",
	"announce_title":            "站点公告",
	"float_buttons_enabled":     "1",
	"nav_categories_enabled":    "1",
	"sidebar_stats_enabled":     "1",
	"sidebar_hot_enabled":       "1",
	"sidebar_replies_enabled":   "1",
	"sidebar_subscribe_enabled": "1",
	"sidebar_layout_home":       "announce:1,stats:2,hot:3,replies:4,subscribe:5,post_tags:6",
	"sidebar_layout_post":       "announce:1,stats:2,hot:3,replies:4,post_tags:5",
	"sidebar_layout_page":       "announce:1,stats:2,subscribe:3",
	"sidebar_layout_archive":    "announce:1,stats:2,hot:3,replies:4,subscribe:5,post_tags:6",
	"sidebar_layout_shop":       "hot_products:1,cart:2,announce:3",
	"sidebar_layout_community":  "hot_questions:1,announce:2,stats:3,tags:4,ranking:5,ask:6",

	"community_enabled":  "1",
	"community_review":   "0",
	"community_per_page": "15",

	// 搜索：默认使用内置搜索（SQLite FTS5 / LIKE）；meilisearch 为可选外部服务。
	"search_engine":      "builtin",
	"meili_url":          "",
	"meili_api_key":      "",
	"meili_index_prefix": "gocms",

	"shop_enabled":            "1",
	"shop_per_page":           "12",
	"shop_shipping_fee":       "0",
	"shop_free_shipping":      "0",
	"menu_shop_added":         "0",
	"pay_enabled":             "0",
	"pay_provider":            "epay",
	"epay_gateway":            "",
	"epay_pid":                "",
	"epay_key":                "",
	"epay_type":               "alipay",
	"epay_sitename":           "",
	"hupijiao_gateway":        "https://api.xunhupay.com/payment/do.html",
	"hupijiao_appid":          "",
	"hupijiao_secret":         "",
	"theme_name":              "default",
	"theme_accent":            "#3a6df0",
	"theme_radius":            "12",
	"theme_content_width":     "1200",
	"theme_font_scale":        "100",
	"sensitive_words_enabled": "1",
	"sensitive_words_action":  "mask",
	"menu_community_added":    "0",
	"smtp_host":               "",
	"smtp_port":               "587",
	"smtp_user":               "",
	"smtp_pass":               "",
	"smtp_from":               "",
	"notify_email_enabled":    "0",

	"seo_sitemap_enabled":    "1",
	"seo_sitemap_taxonomies": "1",
	"seo_rss_items":          "20",
	"seo_rss_language":       "zh-CN",
	"seo_robots_admin":       "1",
	"seo_jsonld_enabled":     "1",

	"mail_tpl_digest_subject":   "",
	"mail_tpl_digest_text":      "",
	"mail_tpl_digest_html":      "",
	"mail_tpl_test_subject":     "",
	"mail_tpl_test_text":        "",
	"mail_tpl_test_html":        "",
	"mail_tpl_security_subject": "",
	"mail_tpl_security_text":    "",
	"mail_tpl_security_html":    "",
	"mail_tpl_login_subject":    "",
	"mail_tpl_login_text":       "",
	"mail_tpl_login_html":       "",
	"mail_log_retention_days":   "30",
}

func (a *App) seed() error {
	// seed 会直接写 Setting 表，结束时统一失效一次配置快照。
	defer a.invalidateSettings()

	// 站点配置
	for k, v := range defaultSettings {
		var s Setting
		err := a.db.Where(&Setting{Key: k}).First(&s).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			if err := a.db.Create(&Setting{Key: k, Value: v}).Error; err != nil {
				return fmt.Errorf("写入默认配置失败: %w", err)
			}
		} else if err != nil {
			return err
		}
	}

	// 旧版单条公告迁移到新表（只跑一次）。
	if err := a.migrateLegacyAnnouncement(); err != nil {
		return fmt.Errorf("迁移旧版公告失败: %w", err)
	}

	// 退订链接的签名密钥：老站升级时补一份。
	a.ensureAppSecret()

	// 默认侧栏菜单（仅在表为空时写入）
	var menuCount int64
	if err := a.db.Model(&MenuItem{}).Count(&menuCount).Error; err != nil {
		return err
	}
	if menuCount == 0 {
		items := []MenuItem{
			{Label: "首页", URL: "/", Icon: "home", SortOrder: 10, Visible: true},
			{Label: "社区", URL: "/community", Icon: "community", SortOrder: 15, Visible: true},
			{Label: "搜索", URL: "/search", Icon: "search", SortOrder: 20, Visible: true},
			{Label: "关于本站", URL: "/about", Icon: "page", SortOrder: 30, Visible: true},
			{Label: "RSS 订阅", URL: "/feed.xml", Icon: "feed", SortOrder: 40, Visible: true},
		}
		if err := a.db.Create(&items).Error; err != nil {
			return fmt.Errorf("创建默认菜单失败: %w", err)
		}
	}
	// 已有站点升级后补一条「社区」入口，只做一次，删除后不会再加回来。
	if a.setting("menu_community_added", "0") != "1" {
		var exists int64
		a.db.Model(&MenuItem{}).Where("url = ?", "/community").Count(&exists)
		if exists == 0 {
			var maxSort struct{ V int }
			a.db.Model(&MenuItem{}).Select("coalesce(max(sort_order), 0) as v").Scan(&maxSort)
			item := MenuItem{Label: "社区", URL: "/community", Icon: "community", SortOrder: maxSort.V + 5, Visible: true}
			if err := a.db.Create(&item).Error; err != nil {
				return fmt.Errorf("创建社区菜单失败: %w", err)
			}
		}
		if err := a.db.Clauses(clause.OnConflict{UpdateAll: true}).
			Create(&Setting{Key: "menu_community_added", Value: "1"}).Error; err != nil {
			return fmt.Errorf("写入菜单标记失败: %w", err)
		}
	}
	// 同样只为老站补一次「商城」入口。
	if a.setting("menu_shop_added", "0") != "1" {
		var exists int64
		a.db.Model(&MenuItem{}).Where("url = ?", "/shop").Count(&exists)
		if exists == 0 {
			var maxSort struct{ V int }
			a.db.Model(&MenuItem{}).Select("coalesce(max(sort_order), 0) as v").Scan(&maxSort)
			item := MenuItem{Label: "商城", URL: "/shop", Icon: "shop", SortOrder: maxSort.V + 6, Visible: true}
			if err := a.db.Create(&item).Error; err != nil {
				return fmt.Errorf("创建商城菜单失败: %w", err)
			}
		}
		if err := a.db.Clauses(clause.OnConflict{UpdateAll: true}).
			Create(&Setting{Key: "menu_shop_added", Value: "1"}).Error; err != nil {
			return fmt.Errorf("写入商城菜单标记失败: %w", err)
		}
	}

	var userCount int64
	if err := a.db.Model(&User{}).Count(&userCount).Error; err != nil {
		return err
	}
	if userCount > 0 {
		return nil
	}

	hash, err := bcrypt.GenerateFromPassword([]byte(a.cfg.SeedPass), bcrypt.DefaultCost)
	if err != nil {
		return fmt.Errorf("生成初始密码失败: %w", err)
	}
	admin := User{
		Username:     a.cfg.SeedUser,
		Email:        a.cfg.SeedEmail,
		PasswordHash: string(hash),
		DisplayName:  "站长",
		Role:         RoleAdmin,
		Bio:          "这个站点的管理员。",
	}
	if err := a.db.Create(&admin).Error; err != nil {
		return fmt.Errorf("创建管理员失败: %w", err)
	}

	cat := Category{Name: "未分类", Slug: "uncategorized", Description: "默认分类"}
	if err := a.db.Create(&cat).Error; err != nil {
		return fmt.Errorf("创建默认分类失败: %w", err)
	}

	now := time.Now()
	welcome := Post{
		Title:         "你好，世界！",
		Slug:          "hello-world",
		Type:          TypePost,
		Status:        StatusPublish,
		AuthorID:      admin.ID,
		CategoryID:    &cat.ID,
		Content:       welcomeMarkdown,
		Excerpt:       "欢迎使用 Go CMS。这篇文章会带你快速了解后台能做什么。",
		CommentStatus: "open",
		PublishedAt:   &now,
	}
	if err := a.db.Create(&welcome).Error; err != nil {
		return fmt.Errorf("创建示例文章失败: %w", err)
	}

	about := Post{
		Title:         "关于本站",
		Slug:          "about",
		Type:          TypePage,
		Status:        StatusPublish,
		AuthorID:      admin.ID,
		Content:       aboutMarkdown,
		Excerpt:       "关于这个站点的一点介绍。",
		CommentStatus: "closed",
		PublishedAt:   &now,
	}
	if err := a.db.Create(&about).Error; err != nil {
		return fmt.Errorf("创建示例页面失败: %w", err)
	}

	log.Printf("已创建初始管理员 %s / %s，请登录后立即修改密码", a.cfg.SeedUser, a.cfg.SeedPass)
	return nil
}

// settingsCacheTTL 是配置快照的兜底过期时间。所有写路径都会主动失效，
// 这里只防御绕过 saveSettings 的直接写库（以及多实例部署时其它进程的修改）。
const settingsCacheTTL = 60 * time.Second

// settingsSnapshot 返回配置快照；返回的 map 是只读的，调用方不要修改。
func (a *App) settingsSnapshot() map[string]string {
	if a.db == nil {
		return map[string]string{}
	}
	a.settingsMu.RLock()
	kv, at := a.settingsKV, a.settingsAt
	a.settingsMu.RUnlock()
	if kv != nil && time.Since(at) < settingsCacheTTL {
		return kv
	}

	a.settingsMu.Lock()
	defer a.settingsMu.Unlock()
	// 等锁期间可能已有其它 goroutine 刷新过。
	if a.settingsKV != nil && time.Since(a.settingsAt) < settingsCacheTTL {
		return a.settingsKV
	}
	var rows []Setting
	if err := a.db.Find(&rows).Error; err != nil {
		// 读失败时不缓存，让下一个请求重试。
		return map[string]string{}
	}
	kv = make(map[string]string, len(rows))
	for _, r := range rows {
		kv[r.Key] = r.Value
	}
	a.settingsKV = kv
	a.settingsAt = time.Now()
	return kv
}

// invalidateSettings 丢弃配置快照，下次读取重新查库。
func (a *App) invalidateSettings() {
	a.settingsMu.Lock()
	a.settingsKV = nil
	a.settingsAt = time.Time{}
	a.settingsMu.Unlock()
}

// setting 读取单个配置，不存在时返回默认值。
func (a *App) setting(key, fallback string) string {
	if v, ok := a.settingsSnapshot()[key]; ok {
		return v
	}
	return fallback
}

// settingBool 读取布尔开关，未配置时用 fallback。
func (a *App) settingBool(key string, fallback bool) bool {
	v := strings.TrimSpace(a.setting(key, ""))
	if v == "" {
		return fallback
	}
	return v == "1" || strings.EqualFold(v, "true") || strings.EqualFold(v, "yes") || strings.EqualFold(v, "on")
}

// settingInt 读取整数配置，非法或缺失时用 fallback。
func (a *App) settingInt(key string, fallback int) int {
	v := strings.TrimSpace(a.setting(key, ""))
	if v == "" {
		return fallback
	}
	n, err := strconv.Atoi(v)
	if err != nil {
		return fallback
	}
	return n
}

// settingsMap 一次性读出全部配置（走快照缓存）。
func (a *App) settingsMap() map[string]string {
	return a.settingsSnapshot()
}

// saveSettings 以 upsert 方式写入配置。
func (a *App) saveSettings(kv map[string]string) error {
	if len(kv) == 0 {
		return nil
	}
	for k, v := range kv {
		row := Setting{Key: k, Value: v}
		if err := a.db.Clauses(clause.OnConflict{UpdateAll: true}).Create(&row).Error; err != nil {
			return fmt.Errorf("保存配置 %s 失败: %w", k, err)
		}
	}
	a.invalidateSettings()
	return nil
}

// SiteSettings 是模板中使用的站点配置快照。
type SiteSettings struct {
	Title             string
	Tagline           string
	Description       string
	Keywords          string
	URL               string
	AdminEmail        string
	FooterText        string
	Logo              string
	Favicon           string
	Permalink         string
	PermalinkPrefix   string
	OGImage           string
	PostsPerPage      int
	CommentsEnabled   bool
	CommentModeration bool
	NavSearch         bool
	NavCategories     bool
	SidebarStats      bool
	SidebarHot        bool
	SidebarReplies    bool
	SidebarSubscribe  bool
	AnnounceEnabled   bool
	FloatEnabled      bool

	// 站点公告与悬浮按钮。
	AnnounceTitle string
	FloatLinks    []floatLink
	// 页脚自定义链接；为空时前台用默认的 RSS / 关于 / 管理后台。
	FooterLinks []footerLink
	// 四个右侧小部件可自定义标题与正文；正文非空时替换内置内容。
	SidebarStatsTitle       string
	SidebarStatsContent     string
	SidebarHotTitle         string
	SidebarHotContent       string
	SidebarRepliesTitle     string
	SidebarRepliesContent   string
	SidebarSubscribeTitle   string
	SidebarSubscribeContent string

	// 商城与社区侧栏里的最热模块。
	SidebarHotProductsEnabled  bool
	SidebarHotProductsTitle    string
	SidebarHotProductsContent  string
	SidebarHotQuestionsEnabled bool
	SidebarHotQuestionsTitle   string
	SidebarHotQuestionsContent string
	// 四类页面的右栏模块布局（值形如 "announce:1,stats:2"）。
	SidebarLayouts map[string]string

	CommunityEnabled bool
	CommunityReview  bool
	CommunityPerPage int
	ShopEnabled      bool
	ShopPerPage      int
	// 商城运费，单位均为分。ShopFreeShipping 为 0 表示不设免运费门槛。
	ShopShippingFee    int64
	ShopFreeShipping   int64
	SensitiveEnabled   bool
	SensitiveAction    string
	SensitiveWhitelist string

	// 在线支付：易支付（彩虹易支付协议）与虎皮椒二选一。
	PayEnabled        bool
	PayProvider       string
	EpayGateway       string
	EpayPid           string
	EpayKey           string
	EpayType          string
	EpaySitename      string
	HupijiaoGateway   string
	HupijiaoAppid     string
	HupijiaoSecret    string
	HupijiaoWxGateway string
	HupijiaoWxAppid   string
	HupijiaoWxSecret  string

	SMTPHost    string
	SMTPPort    int
	SMTPUser    string
	SMTPPass    string
	SMTPFrom    string
	NotifyEmail bool

	Theme        string
	Accent       string
	Radius       int
	ContentWidth int
	FontScale    int
}

// SiteSettings 读取并转换站点配置。
func (a *App) SiteSettings() SiteSettings {
	m := a.settingsMap()
	get := func(k, def string) string {
		if v, ok := m[k]; ok {
			return v
		}
		return def
	}
	return SiteSettings{
		Title:             get("site_title", "我的 CMS 站点"),
		Tagline:           get("site_tagline", ""),
		Description:       get("site_description", ""),
		Keywords:          get("site_keywords", ""),
		URL:               strings.TrimRight(get("site_url", a.cfg.BaseURL), "/"),
		AdminEmail:        get("admin_email", ""),
		FooterText:        get("footer_text", ""),
		Logo:              strings.TrimSpace(get("site_logo", "")),
		Favicon:           strings.TrimSpace(get("site_favicon", "")),
		Permalink:         get("permalink_structure", "/archives/{slug}"),
		PermalinkPrefix:   get("permalink_prefix", "archives"),
		OGImage:           get("seo_default_og_image", ""),
		PostsPerPage:      atoiDefault(get("posts_per_page", "10"), 10),
		CommentsEnabled:   get("comments_enabled", "1") == "1",
		CommentModeration: get("comment_moderation", "1") == "1",
		NavSearch:         get("nav_search_enabled", "1") == "1",
		NavCategories:     get("nav_categories_enabled", "1") == "1",
		SidebarStats:      get("sidebar_stats_enabled", "1") == "1",
		SidebarHot:        get("sidebar_hot_enabled", "1") == "1",
		SidebarReplies:    get("sidebar_replies_enabled", "1") == "1",
		SidebarSubscribe:  get("sidebar_subscribe_enabled", "1") == "1",
		AnnounceEnabled:   get("announce_enabled", "1") == "1",
		FloatEnabled:      get("float_buttons_enabled", "1") == "1",

		AnnounceTitle:           strings.TrimSpace(get("announce_title", "")),
		FloatLinks:              a.floatLinks(m),
		FooterLinks:             parseFooterLinks(get("footer_links", "")),
		SidebarStatsTitle:       strings.TrimSpace(get("sidebar_stats_title", "")),
		SidebarStatsContent:     get("sidebar_stats_content", ""),
		SidebarHotTitle:         strings.TrimSpace(get("sidebar_hot_title", "")),
		SidebarHotContent:       get("sidebar_hot_content", ""),
		SidebarRepliesTitle:     strings.TrimSpace(get("sidebar_replies_title", "")),
		SidebarRepliesContent:   get("sidebar_replies_content", ""),
		SidebarSubscribeTitle:   strings.TrimSpace(get("sidebar_subscribe_title", "")),
		SidebarSubscribeContent: get("sidebar_subscribe_content", ""),

		SidebarHotProductsEnabled:  get("sidebar_hot_products_enabled", "1") == "1",
		SidebarHotProductsTitle:    strings.TrimSpace(get("sidebar_hot_products_title", "")),
		SidebarHotProductsContent:  get("sidebar_hot_products_content", ""),
		SidebarHotQuestionsEnabled: get("sidebar_hot_questions_enabled", "1") == "1",
		SidebarHotQuestionsTitle:   strings.TrimSpace(get("sidebar_hot_questions_title", "")),
		SidebarHotQuestionsContent: get("sidebar_hot_questions_content", ""),
		SidebarLayouts: map[string]string{
			"home":      get("sidebar_layout_home", ""),
			"post":      get("sidebar_layout_post", ""),
			"page":      get("sidebar_layout_page", ""),
			"archive":   get("sidebar_layout_archive", ""),
			"shop":      get("sidebar_layout_shop", ""),
			"community": get("sidebar_layout_community", ""),
		},

		CommunityEnabled:  get("community_enabled", "1") == "1",
		CommunityReview:   get("community_review", "0") == "1",
		CommunityPerPage:  atoiDefault(get("community_per_page", "15"), 15),
		ShopEnabled:       get("shop_enabled", "1") == "1",
		ShopPerPage:       atoiDefault(get("shop_per_page", "12"), 12),
		ShopShippingFee:   parseCents(get("shop_shipping_fee", "0")),
		ShopFreeShipping:  parseCents(get("shop_free_shipping", "0")),
		PayEnabled:        get("pay_enabled", "0") == "1",
		PayProvider:       get("pay_provider", PayProviderEpay),
		EpayGateway:       get("epay_gateway", ""),
		EpayPid:           get("epay_pid", ""),
		EpayKey:           get("epay_key", ""),
		EpayType:          get("epay_type", PayChannelAlipay),
		EpaySitename:      get("epay_sitename", ""),
		HupijiaoGateway:   get("hupijiao_gateway", "https://api.xunhupay.com/payment/do.html"),
		HupijiaoAppid:     get("hupijiao_appid", ""),
		HupijiaoSecret:    get("hupijiao_secret", ""),
		HupijiaoWxGateway: get("hupijiao_wx_gateway", "https://api.xunhupay.com/payment/do.html"),
		HupijiaoWxAppid:   get("hupijiao_wx_appid", ""),
		HupijiaoWxSecret:  get("hupijiao_wx_secret", ""),
		SensitiveEnabled:  get("sensitive_words_enabled", "1") == "1",
		SensitiveAction:   get("sensitive_words_action", "mask"),

		SensitiveWhitelist: get("sensitive_whitelist", ""),

		SMTPHost:    strings.TrimSpace(get("smtp_host", "")),
		SMTPPort:    atoiDefault(get("smtp_port", "587"), 587),
		SMTPUser:    get("smtp_user", ""),
		SMTPPass:    get("smtp_pass", ""),
		SMTPFrom:    strings.TrimSpace(get("smtp_from", "")),
		NotifyEmail: get("notify_email_enabled", "0") == "1",

		Theme:        get("theme_name", "default"),
		Accent:       get("theme_accent", "#3a6df0"),
		Radius:       atoiDefault(get("theme_radius", "12"), 12),
		ContentWidth: atoiDefault(get("theme_content_width", "1200"), 1200),
		FontScale:    atoiDefault(get("theme_font_scale", "100"), 100),
	}
}

// parseCents 读取以「分」为单位的设置值，非法或负数按 0 处理。
func parseCents(s string) int64 {
	n, err := strconv.ParseInt(strings.TrimSpace(s), 10, 64)
	if err != nil || n < 0 {
		return 0
	}
	return n
}

func newMarkdown() goldmark.Markdown {
	return goldmark.New(
		goldmark.WithExtensions(extension.GFM, extension.Table, extension.Strikethrough, extension.Linkify),
		goldmark.WithRendererOptions(html.WithUnsafe()),
	)
}

const welcomeMarkdown = `## 欢迎使用 Go CMS

这是一个用 **Go** 编写、交互习惯参考 WordPress 的轻量级内容管理系统。

### 你可以做什么

- 撰写、发布和管理**文章**与**页面**
- 用分类和标签组织内容
- 上传图片到媒体库，并在文章中引用
- 审核读者评论
- 管理用户与站点设置

### 正文支持 Markdown

| 语法 | 效果 |
| --- | --- |
| ` + "`**粗体**`" + ` | **粗体** |
| ` + "`[链接](https://go.dev)`" + ` | [链接](https://go.dev) |
| ` + "`> 引用`" + ` | 引用块 |

> 提示：保存后正文会被渲染成 HTML 输出到前台。

现在，去后台写第一篇文章吧。`

const aboutMarkdown = `这是一个使用 Go 语言构建的示例站点。

- 后端：Gin + GORM + MySQL / PostgreSQL
- 模板：Go html/template
- 后台：文章、页面、分类、标签、媒体、评论、用户、设置

你可以在后台的「设置」中修改站点标题、简介等信息。`
