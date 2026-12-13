package cms

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func newTestPage(t *testing.T, a *App, slug string) Post {
	t.Helper()
	p := Post{
		Type:     TypePage,
		Title:    "关于本站",
		Slug:     slug,
		Content:  "这是一个独立页面。",
		Status:   StatusPublish,
		AuthorID: 1,
	}
	if err := a.db.Create(&p).Error; err != nil {
		t.Fatalf("创建页面失败: %v", err)
	}
	return p
}

func TestPublicPageCountsViews(t *testing.T) {
	a := newTestApp(t)
	setupShopRouter(t, a)
	p := newTestPage(t, a, "about-"+randomHex(4))

	for i := 1; i <= 2; i++ {
		w := httptest.NewRecorder()
		req := httptest.NewRequest(http.MethodGet, "/"+p.Slug, nil)
		a.router.ServeHTTP(w, req)
		if w.Code != http.StatusOK {
			t.Fatalf("第 %d 次访问状态码 = %d", i, w.Code)
		}
		if !strings.Contains(w.Body.String(), "关于本站") {
			t.Fatalf("第 %d 次访问没有渲染页面内容", i)
		}
	}
	// 浏览量改为内存批量累加（64 次或 2 分钟才落库），显式 flush 后检查落库值。
	a.flushViewsNow()
	var got Post
	if err := a.db.First(&got, p.ID).Error; err != nil {
		t.Fatalf("读取页面失败: %v", err)
	}
	if got.Views != 2 {
		t.Fatalf("两次访问并 flush 后 views = %d, want 2", got.Views)
	}
}

// TestPublicPageDraftDoesNotCount 草稿页面既不该渲染，也不该被计数。
func TestPublicPageDraftDoesNotCount(t *testing.T) {
	a := newTestApp(t)
	setupShopRouter(t, a)
	p := newTestPage(t, a, "draft-"+randomHex(4))
	a.db.Model(&Post{}).Where("id = ?", p.ID).Update("status", StatusDraft)

	w := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/"+p.Slug, nil)
	a.router.ServeHTTP(w, req)
	if w.Code != http.StatusNotFound {
		t.Fatalf("草稿页面应 404，实际 %d", w.Code)
	}
	var got Post
	a.db.First(&got, p.ID)
	if got.Views != 0 {
		t.Fatalf("草稿页面不该计数，views = %d", got.Views)
	}
}
