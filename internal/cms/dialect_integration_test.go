package cms

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// 真实数据库方言验证。默认跳过，只有设置了对应环境变量才会执行：
//
//	CMS_TEST_MYSQL_DSN='user:pass@tcp(127.0.0.1:3306)/gocms_it?charset=utf8mb4&parseTime=True&loc=Local' go test ./internal/cms -run TestDatabaseDialect -v
//	CMS_TEST_PG_DSN='host=127.0.0.1 port=5432 user=postgres password=x dbname=gocms_it sslmode=disable' go test ./internal/cms -run TestDatabaseDialect -v
//
// 用例覆盖三种驱动下写法不同的 SQL：保留字列名（settings.key）、按天分组统计、
// 配置 upsert、分页排序、LIKE 检索、多对多标签与论坛标签聚合。
func TestDatabaseDialect(t *testing.T) {
	targets := []struct {
		name   string
		driver string
		env    string
	}{
		{"mysql", DriverMySQL, "CMS_TEST_MYSQL_DSN"},
		{"postgres", DriverPostgres, "CMS_TEST_PG_DSN"},
	}
	ran := 0
	for _, target := range targets {
		dsn := os.Getenv(target.env)
		if dsn == "" {
			t.Logf("%s: 未设置 %s，跳过", target.name, target.env)
			continue
		}
		ran++
		t.Run(target.name, func(t *testing.T) {
			a := newDialectApp(t, target.driver, dsn)
			checkSettingsDialect(t, a)
			checkContentDialect(t, a)
			checkLikeEscapeDialect(t, a)
			checkForumDialect(t, a)
			checkStatsDialect(t, a)
		})
	}
	if ran == 0 {
		t.Skip("没有配置真实数据库连接串，跳过方言验证")
	}
}

func newDialectApp(t *testing.T, driver, dsn string) *App {
	t.Helper()
	dir := t.TempDir()
	a := &App{
		cfg: Config{
			DataDir:   dir,
			UploadDir: filepath.Join(dir, "uploads"),
			SeedUser:  "admin",
			SeedPass:  "admin123",
			SeedEmail: "admin@example.com",
		},
		md:      newMarkdown(),
		limiter: newLoginLimiter(6, time.Minute),
		cache:   newCacheStore(),
	}
	if err := a.connectDatabase(driver, dsn, 0); err != nil {
		t.Fatalf("连接/迁移失败: %v", err)
	}
	t.Cleanup(func() {
		if sqlDB, err := a.db.DB(); err == nil {
			_ = sqlDB.Close()
		}
	})
	return a
}

// checkSettingsDialect 验证 settings.key 这种保留字列名与 upsert 行为。
func checkSettingsDialect(t *testing.T, a *App) {
	t.Helper()
	if got := a.setting("site_title", ""); got == "" {
		t.Fatal("读取默认配置失败：settings.key 查询不通")
	}
	if len(a.settingsMap()) < 30 {
		t.Fatalf("默认配置数量异常: %d", len(a.settingsMap()))
	}
	first := time.Now().Format(time.RFC3339Nano)
	if err := a.saveSettings(map[string]string{"theme_accent": first}); err != nil {
		t.Fatalf("保存配置失败: %v", err)
	}
	second := first + "-v2"
	if err := a.saveSettings(map[string]string{"theme_accent": second}); err != nil {
		t.Fatalf("二次保存（upsert）失败: %v", err)
	}
	if got := a.setting("theme_accent", ""); got != second {
		t.Fatalf("upsert 未覆盖旧值: %q", got)
	}
}

// checkContentDialect 验证文章的增删查、分页排序、LIKE 检索与多对多标签。
func checkContentDialect(t *testing.T, a *App) {
	t.Helper()
	stamp := time.Now().Format("150405.000000")
	cat := Category{Name: "集成" + stamp, Slug: "it-cat-" + stamp, Description: "集成测试"}
	if err := a.db.Create(&cat).Error; err != nil {
		t.Fatalf("创建分类失败: %v", err)
	}
	now := time.Now()
	posts := make([]Post, 0, 3)
	for i := 0; i < 3; i++ {
		p := Post{
			Title:       fmt.Sprintf("集成测试文章 %d %s", i, stamp),
			Slug:        fmt.Sprintf("it-post-%s-%d", stamp, i),
			Content:     "正文",
			Excerpt:     "摘要",
			Format:      FormatMarkdown,
			Type:        TypePost,
			Status:      StatusPublish,
			AuthorID:    1,
			CategoryID:  &cat.ID,
			PublishedAt: &now,
		}
		if err := a.db.Create(&p).Error; err != nil {
			t.Fatalf("创建文章失败: %v", err)
		}
		posts = append(posts, p)
	}
	tag := Tag{Name: "集成标签" + stamp, Slug: "it-tag-" + stamp}
	if err := a.db.Create(&tag).Error; err != nil {
		t.Fatalf("创建标签失败: %v", err)
	}
	if err := a.db.Model(&posts[0]).Association("Tags").Replace([]Tag{tag}); err != nil {
		t.Fatalf("关联标签失败: %v", err)
	}

	var page []Post
	if err := a.db.Where("status = ?", StatusPublish).
		Order("published_at desc, id desc").Limit(2).Offset(1).Find(&page).Error; err != nil {
		t.Fatalf("分页查询失败: %v", err)
	}
	if len(page) != 2 {
		t.Fatalf("分页返回 %d 条，期望 2 条", len(page))
	}

	var hit int64
	if err := a.db.Model(&Post{}).Where("title LIKE ?", "%集成测试文章%"+stamp+"%").Count(&hit).Error; err != nil {
		t.Fatalf("LIKE 查询失败: %v", err)
	}
	if hit != 3 {
		t.Fatalf("LIKE 命中 %d 条，期望 3 条", hit)
	}

	var loaded Post
	if err := a.db.Preload("Tags").Preload("Category").Where("slug = ?", posts[0].Slug).First(&loaded).Error; err != nil {
		t.Fatalf("按 slug 读取失败: %v", err)
	}
	if len(loaded.Tags) != 1 || loaded.Category == nil {
		t.Fatalf("预加载关联失败: tags=%d category=%v", len(loaded.Tags), loaded.Category)
	}

	if err := a.db.Model(&Post{}).Where("id = ?", posts[0].ID).Update("views", 7).Error; err != nil {
		t.Fatalf("更新阅读数失败: %v", err)
	}
	if err := a.db.Delete(&Post{}, posts[1].ID).Error; err != nil {
		t.Fatalf("删除文章失败: %v", err)
	}
}

// checkLikeEscapeDialect 验证三库共用的 LIKE 转义 SQL。MySQL 默认把字符串字面量
// 里的反斜杠当转义符，历史写法 `ESCAPE '\'` 在 MySQL 上会直接报语法错误；这里
// 回归 `!` 转义方案在真实 MySQL / PostgreSQL 上可执行，且 %、_、! 按字面匹配。
func checkLikeEscapeDialect(t *testing.T, a *App) {
	t.Helper()
	stamp := time.Now().Format("150405.000000")
	now := time.Now()
	titles := []string{
		"折扣 100% 真实 " + stamp,
		"折扣 1000 真实 " + stamp,
		"字段 a_b " + stamp,
		"字段 axb " + stamp,
		"感叹 a!b " + stamp,
	}
	for i, title := range titles {
		p := Post{
			Title:       title,
			Slug:        fmt.Sprintf("it-like-%s-%d", stamp, i),
			Content:     "正文",
			Format:      FormatMarkdown,
			Type:        TypePost,
			Status:      StatusPublish,
			AuthorID:    1,
			PublishedAt: &now,
		}
		if err := a.db.Create(&p).Error; err != nil {
			t.Fatalf("创建 LIKE 测试文章失败: %v", err)
		}
	}
	count := func(term string) int64 {
		t.Helper()
		var n int64
		like := likePattern(term)
		if err := a.db.Model(&Post{}).Where(likeAny("title"), like).Count(&n).Error; err != nil {
			t.Fatalf("LIKE ESCAPE 查询 %q 失败: %v", term, err)
		}
		return n
	}
	if got := count("100% 真实 " + stamp); got != 1 {
		t.Fatalf("100%% 应只匹配字面百分号，命中 %d", got)
	}
	if got := count("1000 真实 " + stamp); got != 1 {
		t.Fatalf("1000 命中 = %d, want 1", got)
	}
	if got := count("a_b " + stamp); got != 1 {
		t.Fatalf("a_b 应只匹配字面下划线，命中 %d", got)
	}
	if got := count("a!b " + stamp); got != 1 {
		t.Fatalf("a!b 应把 ! 当普通字符，命中 %d", got)
	}
}

// checkForumDialect 验证问答、回答与论坛标签聚合（GROUP BY + count 别名排序）。
func checkForumDialect(t *testing.T, a *App) {
	t.Helper()
	stamp := time.Now().Format("150405.000000")
	tags := a.ensureForumTags([]string{"集成问答" + stamp})
	if len(tags) != 1 {
		t.Fatalf("论坛标签创建数量 = %d", len(tags))
	}
	q := Question{
		Title:          "集成问题 " + stamp,
		Content:        "问题正文",
		AuthorID:       1,
		Status:         StatusOpen,
		Views:          1,
		LastActivityAt: time.Now(),
	}
	if err := a.db.Create(&q).Error; err != nil {
		t.Fatalf("创建问题失败: %v", err)
	}
	if err := a.db.Model(&q).Association("Tags").Replace(tags); err != nil {
		t.Fatalf("问题关联标签失败: %v", err)
	}
	answer := Answer{QuestionID: q.ID, Content: "回答正文", AuthorID: 1}
	if err := a.db.Create(&answer).Error; err != nil {
		t.Fatalf("创建回答失败: %v", err)
	}
	type tagCount struct {
		Name  string
		Count int64
	}
	var stats []tagCount
	err := a.db.Table("forum_tags").
		Select("forum_tags.name as name, count(*) as count").
		Joins("JOIN question_tags ON question_tags.forum_tag_id = forum_tags.id").
		Group("forum_tags.name").Order("count desc, forum_tags.name asc").
		Scan(&stats).Error
	if err != nil {
		t.Fatalf("论坛标签聚合失败: %v", err)
	}
	if len(stats) == 0 || stats[0].Count < 1 {
		t.Fatalf("论坛标签聚合结果异常: %+v", stats)
	}
}

// checkStatsDialect 验证按天分组统计（分桶在 Go 里按本地时区完成）。
func checkStatsDialect(t *testing.T, a *App) {
	t.Helper()
	// 数据库里可能已经存在昨天创建的种子管理员，先造一个今天注册的用户，
	// 否则「今天注册数 >= 1」会因为测试库复用而误报。
	stamp := time.Now().UnixNano()
	user := User{
		Username:     fmt.Sprintf("stats_%d", stamp),
		Email:        fmt.Sprintf("stats_%d@example.com", stamp),
		PasswordHash: "x",
		Role:         "author",
	}
	if err := a.db.Create(&user).Error; err != nil {
		t.Fatalf("创建统计用户失败: %v", err)
	}
	stats := a.registrationStats(7)
	if len(stats) != 7 {
		t.Fatalf("按天统计返回 %d 天，期望 7 天", len(stats))
	}
	today := time.Now().Format("2006-01-02")
	found := false
	for _, s := range stats {
		if s.Day == today {
			found = true
			if s.Count < 1 {
				t.Fatalf("今日注册数 = %d", s.Count)
			}
		}
	}
	if !found {
		t.Fatalf("按天统计缺少今天: %+v", stats)
	}
}
