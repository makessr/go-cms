package cms

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

// 独立页面挂在根路径：/about 直接可访问，旧地址 /page/about 永久跳到新地址。
func TestPageServedAtRootPath(t *testing.T) {
	a := newTestApp(t)
	setupShopRouter(t, a)

	var admin User
	if err := a.db.Where("role = ?", RoleAdmin).First(&admin).Error; err != nil {
		t.Fatalf("找不到管理员: %v", err)
	}
	page := Post{
		Title: "关于本站", Slug: "about-page", Type: TypePage, AuthorID: admin.ID,
		Status: StatusPublish, Format: FormatMarkdown, Content: "这是关于页。",
	}
	if err := a.db.Create(&page).Error; err != nil {
		t.Fatalf("创建页面失败: %v", err)
	}
	if got := page.URL(); got != "/about-page" {
		t.Fatalf("页面地址应为 /about-page，实际 %s", got)
	}

	w := httptest.NewRecorder()
	a.router.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/about-page", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("/about-page 应返回 200，实际 %d", w.Code)
	}
	if !strings.Contains(w.Body.String(), "关于本站") {
		t.Fatal("/about-page 应渲染页面标题")
	}

	w = httptest.NewRecorder()
	a.router.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/page/about-page", nil))
	if w.Code != http.StatusMovedPermanently {
		t.Fatalf("/page/about-page 应 301，实际 %d", w.Code)
	}
	if loc := w.Header().Get("Location"); loc != "/about-page" {
		t.Fatalf("跳转目标应为 /about-page，实际 %s", loc)
	}

	w = httptest.NewRecorder()
	a.router.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/about-page-missing", nil))
	if w.Code != http.StatusNotFound {
		t.Fatalf("不存在的页面应 404，实际 %d", w.Code)
	}
}

// 页面地址不能占用站点已有的路由，否则前端永远打不到页面。
func TestPageSlugCannotShadowRoutes(t *testing.T) {
	for _, slug := range []string{"shop", "search", "community", "admin", "feed.xml"} {
		if !reservedPageSlug(slug) {
			t.Fatalf("%s 应被视为保留路径", slug)
		}
	}
	if reservedPageSlug("about") {
		t.Fatal("about 不应被视为保留路径")
	}

	a := newTestApp(t)
	setupShopRouter(t, a)
	w := adminPost(t, a, "/admin/posts/save", url.Values{
		"id":      {"0"},
		"type":    {"page"},
		"title":   {"商城说明"},
		"slug":    {"shop"},
		"format":  {"markdown"},
		"content": {"正文"},
		"status":  {"publish"},
	})
	if w.Code != http.StatusBadRequest {
		t.Fatalf("保留路径应被拒绝，实际 %d", w.Code)
	}
	if !strings.Contains(w.Body.String(), "保留路径") {
		t.Fatal("应提示保留路径")
	}
}

// 升级时要把菜单与页脚里存的旧地址一起改掉。
func TestMigratePageRootURL(t *testing.T) {
	a := newTestApp(t)
	menu := MenuItem{Label: "关于本站", URL: "/page/about", Icon: "page", Visible: true}
	if err := a.db.Create(&menu).Error; err != nil {
		t.Fatalf("创建菜单失败: %v", err)
	}
	if err := a.saveSettings(map[string]string{
		"footer_links": "关于|/page/about\nRSS|/feed.xml",
		"float1_url":   "/page/about",
		"site_title":   "/page/keep",
	}); err != nil {
		t.Fatalf("写入设置失败: %v", err)
	}

	if err := a.migratePageRootURL(); err != nil {
		t.Fatalf("迁移失败: %v", err)
	}

	var got MenuItem
	a.db.First(&got, menu.ID)
	if got.URL != "/about" {
		t.Fatalf("菜单地址未改：%s", got.URL)
	}
	if v := a.setting("footer_links", ""); v != "关于|/about\nRSS|/feed.xml" {
		t.Fatalf("页脚链接未改：%q", v)
	}
	if v := a.setting("float1_url", ""); v != "/about" {
		t.Fatalf("悬浮按钮地址未改：%q", v)
	}
	if v := a.setting("site_title", ""); v != "/page/keep" {
		t.Fatalf("非链接设置不应被改动：%q", v)
	}
}
