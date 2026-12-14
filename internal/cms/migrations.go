package cms

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"gorm.io/gorm"
)

// SchemaMigration 记录每个已应用的结构/数据迁移，给升级与回滚排查用。
// 表本身由 AutoMigrate 建；版本号与 settings.schema_version 保持一致。
type SchemaMigration struct {
	Version   int       `gorm:"primaryKey;autoIncrement:false"`
	Name      string    `gorm:"size:80;not null"`
	AppliedAt time.Time `gorm:"not null"`
}

func (SchemaMigration) TableName() string { return "schema_migrations" }

// schemaStep 是一次显式迁移。结构变更仍由 AutoMigrate 完成，
// Up 只放必须按顺序执行的数据迁移；结构版本与 settings.schema_version 对齐。
type schemaStep struct {
	Version int
	Name    string
	Up      func(a *App, db *gorm.DB) error
}

// schemaSteps 必须按 Version 升序，且新增版本时同时提升 version.go 的 SchemaVersion。
var schemaSteps = []schemaStep{
	{Version: 1, Name: "initial"},
	{Version: 2, Name: "community-moderation"},
	{Version: 3, Name: "shop-shipping-coupons"},
	{Version: 4, Name: "order-items-cart", Up: func(a *App, _ *gorm.DB) error {
		// 旧订单没有商品明细时按原商品快照回填一行，幂等，可重复执行。
		return a.backfillOrderItems()
	}},
	{Version: 5, Name: "search-fts", Up: func(a *App, _ *gorm.DB) error {
		// SQLite 上建 FTS5 索引与同步触发器，其它数据库空转（搜索继续用 LIKE）。
		return a.ensureSearchIndex()
	}},
	{Version: 6, Name: "auth-2fa-audit"},
	{Version: 7, Name: "auth-recovery-codes"},
	{Version: 8, Name: "auth-recovery-email"},
	{Version: 9, Name: "shop-refund-request"},
	{Version: 10, Name: "shop-shipping-info"},
	{Version: 11, Name: "page-root-url", Up: func(a *App, _ *gorm.DB) error {
		// 独立页面从 /page/:slug 挪到根路径 /:slug，把菜单与设置里存的旧地址一起改掉，
		// 否则站点上还留着一批会 301 的链接。
		return a.migratePageRootURL()
	}},
	{Version: 13, Name: "media-url-index", Up: func(_ *App, db *gorm.DB) error {
		// thumbURL 每次展示都要按 url 反查缩略图，没索引时是全表扫描。
		// AutoMigrate 通常已经建好索引，这里只兜住跳过 AutoMigrate 的老库。
		if db.Migrator().HasIndex(&Media{}, "idx_media_url") {
			return nil
		}
		return db.Migrator().CreateIndex(&Media{}, "idx_media_url")
	}},
	{Version: 14, Name: "content-tags-sidebar", Up: func(a *App, _ *gorm.DB) error {
		// 旧站的右栏布局是显式存下来的，不会跟着默认值新增模块；这里只追加标签模块，
		// 不改变管理员已排好的顺序，"none" 与已包含的布局保持原样。
		return a.migrateContentTagsSidebar()
	}},
	{Version: 15, Name: "email-unsubscribe-reason", Up: func(a *App, _ *gorm.DB) error {
		// 退订原因表由 AutoMigrate 建；旧库里只有「通知设置中关闭了邮件」的记录，
		// 补一条无原因退订记录，让退订人数与原因分布从版本 15 起口径一致。
		return a.backfillEmailUnsubscribeReasons()
	}},
	{Version: 16, Name: "shop-shipping-zones"},
}

// schemaStepsAreOrdered 校验迁移步骤版本号严格升序，避免乱序登记导致漏跑。
func schemaStepsAreOrdered() bool {
	for i := 1; i < len(schemaSteps); i++ {
		if schemaSteps[i].Version <= schemaSteps[i-1].Version {
			return false
		}
	}
	return true
}

// applySchemaMigrations 在 AutoMigrate 之后补齐未执行的迁移记录。
// 老库第一次升级到带 ledger 的版本时，会把已有 schema_version 之前的步骤登记为已应用，
// 避免重复跑历史数据迁移。
func (a *App) applySchemaMigrations() error {
	// 迁移会直接写 Setting 表（URL 重写、右栏布局补模块），结束时失效配置快照。
	defer a.invalidateSettings()

	var applied []SchemaMigration
	if err := a.db.Order("version").Find(&applied).Error; err != nil {
		return fmt.Errorf("读取迁移记录失败: %w", err)
	}

	have := make(map[int]bool, len(applied))
	maxApplied := 0
	for _, m := range applied {
		have[m.Version] = true
		if m.Version > maxApplied {
			maxApplied = m.Version
		}
	}

	// 没有 ledger 的旧库：按 settings.schema_version 补登记，不重跑历史 Up。
	if len(applied) == 0 {
		legacy := 0
		var row Setting
		if a.db.Migrator().HasTable(&Setting{}) {
			if err := a.db.Where(&Setting{Key: "schema_version"}).First(&row).Error; err == nil {
				legacy = atoiDefault(row.Value, 0)
			}
		}
		for _, step := range schemaSteps {
			if step.Version > legacy {
				continue
			}
			rec := SchemaMigration{Version: step.Version, Name: step.Name, AppliedAt: time.Now()}
			if err := a.db.Create(&rec).Error; err != nil {
				return fmt.Errorf("登记历史迁移 %d 失败: %w", step.Version, err)
			}
			have[step.Version] = true
			maxApplied = step.Version
		}
	}

	for _, step := range schemaSteps {
		if have[step.Version] || step.Version <= maxApplied {
			continue
		}
		if step.Up != nil {
			if err := step.Up(a, a.db); err != nil {
				return fmt.Errorf("迁移 %d（%s）失败: %w", step.Version, step.Name, err)
			}
		}
		rec := SchemaMigration{Version: step.Version, Name: step.Name, AppliedAt: time.Now()}
		if err := a.db.Create(&rec).Error; err != nil {
			return fmt.Errorf("记录迁移 %d 失败: %w", step.Version, err)
		}
		maxApplied = step.Version
	}
	return nil
}

// AppliedMigrations 返回已应用的迁移，供 `gocms migrate` 与排查使用。
func (a *App) AppliedMigrations() ([]SchemaMigration, error) {
	var list []SchemaMigration
	err := a.db.Order("version").Find(&list).Error
	return list, err
}

// migratePageRootURL 把菜单与设置里存的 /page/:slug 改成 /:slug。
// 只改本地站点用的那种相对地址，外部链接与其它路径保持原样。
func (a *App) migratePageRootURL() error {
	rewrite := func(v string) string {
		v = strings.TrimSpace(v)
		if strings.HasPrefix(v, "/page/") {
			return "/" + strings.TrimPrefix(v, "/page/")
		}
		return v
	}

	var menus []MenuItem
	if err := a.db.Find(&menus).Error; err != nil {
		return err
	}
	for _, m := range menus {
		if next := rewrite(m.URL); next != m.URL {
			if err := a.db.Model(&MenuItem{}).Where("id = ?", m.ID).Update("url", next).Error; err != nil {
				return err
			}
		}
	}

	var settings []Setting
	if err := a.db.Find(&settings).Error; err != nil {
		return err
	}
	for _, s := range settings {
		next := s.Value
		switch {
		case s.Key == "footer_links":
			lines := strings.Split(next, "\n")
			for i, line := range lines {
				parts := strings.SplitN(line, "|", 2)
				if len(parts) == 2 {
					lines[i] = strings.TrimSpace(parts[0]) + "|" + rewrite(parts[1])
				}
			}
			next = strings.Join(lines, "\n")
		case strings.HasSuffix(s.Key, "_url"):
			next = rewrite(s.Value)
		}
		if next != s.Value {
			if err := a.db.Model(&Setting{}).Where("key = ?", s.Key).Update("value", next).Error; err != nil {
				return err
			}
		}
	}
	return nil
}

// migrateContentTagsSidebar 给旧站的首页、文章页与归档页右栏补上标签模块。
// 只追加、不改已有顺序；管理员手动设为 "none" 或已包含该模块时保持原样。
func (a *App) migrateContentTagsSidebar() error {
	for _, page := range []string{"home", "post", "archive"} {
		key := "sidebar_layout_" + page
		var row Setting
		err := a.db.Where(&Setting{Key: key}).First(&row).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			continue
		}
		if err != nil {
			return fmt.Errorf("读取右栏布局 %s 失败: %w", key, err)
		}

		value := strings.TrimSpace(row.Value)
		if value == "" || value == "none" || strings.Contains(value, "post_tags") {
			continue
		}
		next := strings.TrimRight(value, ",") + ",post_tags:99"
		if err := a.db.Model(&Setting{}).Where("key = ?", key).Update("value", next).Error; err != nil {
			return fmt.Errorf("更新右栏布局 %s 失败: %w", key, err)
		}
	}
	return nil
}
