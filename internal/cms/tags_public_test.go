package cms

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// setupTaggedContent 建一个已发布分类文章（带两个标签）、一个草稿和一个独立页面。
func setupTaggedContent(t *testing.T, a *App) (Post, Tag, Tag) {
	t.Helper()

	u := User{Username: "tagowner", DisplayName: "Tag Owner", Email: "tagowner@example.com", Role: RoleMember}
	if err := a.db.Create(&u).Error; err != nil {
		t.Fatalf("创建用户失败: %v", err)
	}
	cat := Category{Name: "技术", Slug: "tech"}
	if err := a.db.Create(&cat).Error; err != nil {
		t.Fatalf("创建分类失败: %v", err)
	}

	goTag := Tag{Name: "Go 语言", Slug: "go-lang"}
	tutorial := Tag{Name: "教程", Slug: "tutorial"}
	draftOnly := Tag{Name: "草稿标签", Slug: "draft-only"}
	pageOnly := Tag{Name: "独立页面标签", Slug: "page-only"}
	for _, tag := range []*Tag{&goTag, &tutorial, &draftOnly, &pageOnly} {
		if err := a.db.Create(tag).Error; err != nil {
			t.Fatalf("创建标签失败: %v", err)
		}
	}

	p := Post{
		Title: "带标签的文章", Slug: "tagged-post", Type: TypePost, Status: StatusPublish,
		Content: "正文", AuthorID: u.ID, CategoryID: &cat.ID, PublishedAt: ptrTime(time.Now()),
	}
	if err := a.db.Create(&p).Error; err != nil {
		t.Fatalf("创建文章失败: %v", err)
	}
	if err := a.db.Model(&p).Association("Tags").Append(&goTag, &tutorial); err != nil {
		t.Fatalf("关联标签失败: %v", err)
	}

	draft := Post{
		Title: "草稿文章", Slug: "tag-draft", Type: TypePost, Status: StatusDraft,
		Content: "正文", AuthorID: u.ID,
	}
	page := Post{
		Title: "独立页面", Slug: "tag-page", Type: TypePage, Status: StatusPublish,
		Content: "正文", AuthorID: u.ID, PublishedAt: ptrTime(time.Now()),
	}
	for _, item := range []*Post{&draft, &page} {
		if err := a.db.Create(item).Error; err != nil {
			t.Fatalf("创建内容失败: %v", err)
		}
	}
	if err := a.db.Model(&draft).Association("Tags").Append(&draftOnly); err != nil {
		t.Fatalf("关联草稿标签失败: %v", err)
	}
	if err := a.db.Model(&page).Association("Tags").Append(&pageOnly); err != nil {
		t.Fatalf("关联页面标签失败: %v", err)
	}

	return p, goTag, tutorial
}

// 内容标签只统计已发布文章，草稿和独立页面的标签不上标签页。
func TestContentTagsWithCounts(t *testing.T) {
	a := newTestApp(t)
	setupTaggedContent(t, a)

	all := a.contentTagsWithCounts(0)
	if len(all) != 2 {
		t.Fatalf("标签数 = %d, want 2（草稿与独立页面不计）", len(all))
	}
	got := map[string]int64{}
	for _, tag := range all {
		got[tag.Slug] = tag.Count
	}
	if got["go-lang"] != 1 || got["tutorial"] != 1 {
		t.Fatalf("标签计数 = %v, want go-lang=1 tutorial=1", got)
	}
	if _, ok := got["draft-only"]; ok {
		t.Fatal("草稿文章的标签不应出现")
	}
	if _, ok := got["page-only"]; ok {
		t.Fatal("独立页面的标签不应出现")
	}

	top := a.contentTagsWithCounts(1)
	if len(top) != 1 {
		t.Fatalf("limit=1 时标签数 = %d", len(top))
	}
}

// 首页、文章页和分类页的右栏都要出现标签模块，并能点到 /tags。
func TestContentTagsSidebarRenders(t *testing.T) {
	a := newTestApp(t)
	chdirModuleRoot(t)
	if err := a.loadTemplates(); err != nil {
		t.Fatalf("加载模板失败: %v", err)
	}
	a.router = a.buildRouter()
	setupTaggedContent(t, a)

	for _, path := range []string{"/", "/archives/tagged-post", "/category/tech"} {
		body := getBody(t, a, path)
		for _, want := range []string{"热门标签", "#Go 语言", `href="/tags"`} {
			if !strings.Contains(body, want) {
				t.Fatalf("%s 的右栏缺少 %q", path, want)
			}
		}
	}
}

// 标签汇总页列出全部内容标签，并提供进入标签归档的链接。
func TestContentTagsPage(t *testing.T) {
	a := newTestApp(t)
	chdirModuleRoot(t)
	if err := a.loadTemplates(); err != nil {
		t.Fatalf("加载模板失败: %v", err)
	}
	a.router = a.buildRouter()
	setupTaggedContent(t, a)

	body := getBody(t, a, "/tags")
	for _, want := range []string{"全部标签", "#Go 语言", "#教程", `href="/tag/go-lang"`} {
		if !strings.Contains(body, want) {
			t.Fatalf("标签页缺少 %q", want)
		}
	}
	if strings.Contains(body, "草稿标签") || strings.Contains(body, "独立页面标签") {
		t.Fatal("标签页不应出现草稿或独立页面的标签")
	}

	w := httptest.NewRecorder()
	a.router.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/tag/go-lang", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("标签归档状态码 = %d", w.Code)
	}
}

// 升级时只给旧布局追加标签模块，不改顺序，也不碰 "none"。
func TestMigrateContentTagsSidebar(t *testing.T) {
	a := newTestApp(t)
	if err := a.saveSettings(map[string]string{
		"sidebar_layout_home":    "announce:1,stats:2",
		"sidebar_layout_post":    "none",
		"sidebar_layout_archive": "announce:1,post_tags:3",
	}); err != nil {
		t.Fatalf("保存旧布局失败: %v", err)
	}

	read := func(key string) string {
		var row Setting
		if err := a.db.Where(&Setting{Key: key}).First(&row).Error; err != nil {
			t.Fatalf("读取 %s 失败: %v", key, err)
		}
		return row.Value
	}

	if err := a.migrateContentTagsSidebar(); err != nil {
		t.Fatalf("迁移失败: %v", err)
	}
	if got := read("sidebar_layout_home"); got != "announce:1,stats:2,post_tags:99" {
		t.Fatalf("home 布局 = %q", got)
	}
	if got := read("sidebar_layout_post"); got != "none" {
		t.Fatalf("post 布局被改动: %q", got)
	}
	if got := read("sidebar_layout_archive"); got != "announce:1,post_tags:3" {
		t.Fatalf("archive 布局被重复追加: %q", got)
	}

	// 幂等：再跑一次不应重复追加。
	if err := a.migrateContentTagsSidebar(); err != nil {
		t.Fatalf("重复迁移失败: %v", err)
	}
	if got := read("sidebar_layout_home"); strings.Count(got, "post_tags") != 1 {
		t.Fatalf("重复迁移后 home 布局 = %q", got)
	}
}
