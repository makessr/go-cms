package cms

import (
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
)

// ftsMatchCount 直接查索引表，绕开 handler，确认 FTS 里到底有没有这条。
func ftsMatchCount(t *testing.T, a *App, table, phrase string) int64 {
	t.Helper()
	var n int64
	if err := a.db.Raw("SELECT count(*) FROM "+table+" WHERE "+table+" MATCH ?", phrase).Scan(&n).Error; err != nil {
		t.Fatalf("查询 %s 失败: %v", table, err)
	}
	return n
}

func newPublishedPost(t *testing.T, a *App, slug, title, content string) Post {
	t.Helper()
	var admin User
	if err := a.db.First(&admin).Error; err != nil {
		t.Fatalf("读取管理员失败: %v", err)
	}
	now := time.Now()
	p := Post{
		Title:       title,
		Slug:        slug,
		Content:     content,
		Format:      FormatMarkdown,
		Type:        TypePost,
		Status:      StatusPublish,
		AuthorID:    admin.ID,
		PublishedAt: &now,
	}
	if err := a.db.Create(&p).Error; err != nil {
		t.Fatalf("创建文章失败: %v", err)
	}
	return p
}

func TestSearchIndexTracksPostWrites(t *testing.T) {
	a := newTestApp(t)
	p := newPublishedPost(t, a, "fts-post", "对象存储备份教程", "正文介绍对象存储与备份策略。")

	if n := ftsMatchCount(t, a, postFTS, ftsPhrase("对象存储")); n != 1 {
		t.Fatalf("新建文章后索引命中 = %d, want 1", n)
	}

	// 改标题和正文：旧词应消失，新词应出现（UPDATE 触发器覆盖了索引）。
	if err := a.db.Model(&p).Updates(map[string]any{
		"title":   "换成 FTS5 索引重建",
		"content": "改成 FTS5 索引重建的正文",
	}).Error; err != nil {
		t.Fatalf("更新文章失败: %v", err)
	}
	if n := ftsMatchCount(t, a, postFTS, ftsPhrase("对象存储")); n != 0 {
		t.Fatalf("改正文后旧词仍命中 %d 条", n)
	}
	if n := ftsMatchCount(t, a, postFTS, ftsPhrase("索引重建")); n != 1 {
		t.Fatalf("改正文后新词命中 = %d, want 1", n)
	}

	// 删除：硬删除，行级触发器把索引条目一起删掉。
	if err := a.db.Delete(&p).Error; err != nil {
		t.Fatalf("删除文章失败: %v", err)
	}
	if n := ftsMatchCount(t, a, postFTS, ftsPhrase("索引重建")); n != 0 {
		t.Fatalf("删除文章后索引仍有 %d 条", n)
	}
}

func TestSearchIndexRebuildsWhenTriggersLost(t *testing.T) {
	a := newTestApp(t)
	for _, name := range []string{"post_fts_ai", "post_fts_au", "post_fts_ad"} {
		if err := a.db.Exec("DROP TRIGGER IF EXISTS " + name).Error; err != nil {
			t.Fatalf("删触发器 %s 失败: %v", name, err)
		}
	}
	newPublishedPost(t, a, "fts-lost", "索引触发器丢失", "触发器被删后写入的正文，必须能重建回来。")
	if n := ftsMatchCount(t, a, postFTS, ftsPhrase("重建回来")); n != 0 {
		t.Fatalf("触发器缺失时不应有索引，命中 %d 条", n)
	}

	if err := a.ensureSearchIndex(); err != nil {
		t.Fatalf("ensureSearchIndex 失败: %v", err)
	}
	if n := ftsMatchCount(t, a, postFTS, ftsPhrase("重建回来")); n != 1 {
		t.Fatalf("重建后索引命中 = %d, want 1", n)
	}
}

func TestRebuildSearchIndexForcesFullRebuild(t *testing.T) {
	a := newTestApp(t)
	newPublishedPost(t, a, "fts-reindex", "重新索引", "这段正文只会在强制重建后出现在索引里。")
	// 手动清空索引（FTS5 的 delete-all 命令），模拟索引与正文脱节。
	if err := a.db.Exec("INSERT INTO post_fts(post_fts) VALUES('delete-all')").Error; err != nil {
		t.Fatalf("清空索引失败: %v", err)
	}
	if n := ftsMatchCount(t, a, postFTS, ftsPhrase("强制重建后")); n != 0 {
		t.Fatalf("清空后不应命中，实际 %d", n)
	}
	if err := a.RebuildSearchIndex(); err != nil {
		t.Fatalf("RebuildSearchIndex 失败: %v", err)
	}
	if n := ftsMatchCount(t, a, postFTS, ftsPhrase("强制重建后")); n != 1 {
		t.Fatalf("强制重建后命中 = %d, want 1", n)
	}
}

func TestSearchFallbackConditions(t *testing.T) {
	a := newTestApp(t)
	cases := []struct {
		q    string
		want bool
	}{
		{"对象存储", true},
		{"abc", true},
		{"对象", false},     // 少于 3 个字，trigram 无法匹配
		{"备份 策略", false},  // 带空白，跟 LIKE 整串匹配语义保持一致
		{"S3\t上传", false}, // 制表符同理
		{"", false},
	}
	for _, c := range cases {
		if _, _, ok := a.ftsMatchCondition(postFTS, c.q); ok != c.want {
			t.Fatalf("ftsMatchCondition(%q) = %v, want %v", c.q, ok, c.want)
		}
	}

	// MySQL / PostgreSQL 没有 FTS5，必须回退 LIKE。
	a.cfg.Driver = DriverMySQL
	if _, _, ok := a.ftsMatchCondition(postFTS, "对象存储"); ok {
		t.Fatal("非 SQLite 方言不应启用 FTS")
	}
	if err := a.ensureSearchIndex(); err != nil {
		t.Fatalf("非 SQLite 上 ensureSearchIndex 应空转，实际报错: %v", err)
	}
}

func TestPublicSearchUsesIndexAndFallback(t *testing.T) {
	a := newTestApp(t)
	newPublishedPost(t, a, "search-fts", "对象存储备份实践", "本文讲对象存储与备份策略，以及 S3 协议上传。")

	chdirModuleRoot(t)
	if err := a.loadTemplates(); err != nil {
		t.Skipf("模板不可加载，跳过搜索页渲染: %v", err)
	}
	gin.SetMode(gin.TestMode)
	a.router = a.buildRouter()

	// 3 个字以上走 FTS 索引。
	w := serveTestRequest(a.router, "/search?q="+url.QueryEscape("对象存储"), nil)
	if w.Code != http.StatusOK {
		t.Fatalf("搜索页状态码 = %d, want 200: %s", w.Code, w.Body.String())
	}
	if !strings.Contains(w.Body.String(), "对象存储备份实践") {
		t.Fatal("FTS 搜索没找到目标文章")
	}

	// 2 个字回退 LIKE，仍应找到。
	w = serveTestRequest(a.router, "/search?q="+url.QueryEscape("对象"), nil)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "对象存储备份实践") {
		t.Fatalf("短词回退失败: code=%d", w.Code)
	}

	// 不存在的词不应命中：列表总数为 0（侧栏热门可能仍带标题，所以看总数）。
	w = serveTestRequest(a.router, "/search?q="+url.QueryEscape("完全不存在的词"), nil)
	if !strings.Contains(w.Body.String(), "共 0 篇内容") {
		t.Fatalf("不存在的词应显示 0 条结果: %s", w.Body.String())
	}
}

func TestForumSearchUsesIndex(t *testing.T) {
	a := newTestApp(t)
	var admin User
	if err := a.db.First(&admin).Error; err != nil {
		t.Fatalf("读取管理员失败: %v", err)
	}
	q := Question{
		Title:          "对象存储备份怎么做",
		Content:        "想问下对象存储和备份策略的搭配。",
		AuthorID:       admin.ID,
		Status:         StatusOpen,
		LastActivityAt: time.Now(),
	}
	if err := a.db.Create(&q).Error; err != nil {
		t.Fatalf("创建问题失败: %v", err)
	}

	chdirModuleRoot(t)
	if err := a.loadTemplates(); err != nil {
		t.Skipf("模板不可加载，跳过社区页渲染: %v", err)
	}
	gin.SetMode(gin.TestMode)
	a.router = a.buildRouter()

	w := serveTestRequest(a.router, "/community?q="+url.QueryEscape("对象存储"), nil)
	if w.Code != http.StatusOK {
		t.Fatalf("社区页状态码 = %d, want 200: %s", w.Code, w.Body.String())
	}
	if !strings.Contains(w.Body.String(), "对象存储备份怎么做") {
		t.Fatal("社区搜索没找到目标问题")
	}
}
