package cms

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// TestCommunityGuidePage 验证指南索引只收录「使用帮助」标签下的教程，
// 并且普通问题不会混进来。
func TestCommunityGuidePage(t *testing.T) {
	a := newTestApp(t)
	chdirModuleRoot(t)
	if err := a.loadTemplates(); err != nil {
		t.Fatalf("加载模板失败: %v", err)
	}
	a.router = a.buildRouter()

	helpTag := ForumTag{Name: guideTagName, Slug: guideTagName, Description: "站点功能教程"}
	if err := a.db.Create(&helpTag).Error; err != nil {
		t.Fatal(err)
	}
	featureTag := ForumTag{Name: "内容", Slug: "content", Description: "文章与媒体"}
	if err := a.db.Create(&featureTag).Error; err != nil {
		t.Fatal(err)
	}

	guide := Question{
		Title:          "怎样发布第一篇文章",
		Content:        strings.Repeat("从标题、正文到发布状态，一步一步说明。", 20),
		AuthorID:       1,
		Status:         StatusOpen,
		LastActivityAt: time.Now(),
	}
	other := Question{
		Title:          "一个普通问题",
		Content:        "这个问题不应该出现在社区指南里。",
		AuthorID:       1,
		Status:         StatusClosed,
		LastActivityAt: time.Now(),
	}
	if err := a.db.Create(&guide).Error; err != nil {
		t.Fatal(err)
	}
	if err := a.db.Create(&other).Error; err != nil {
		t.Fatal(err)
	}
	if err := a.db.Model(&guide).Association("Tags").Append(&helpTag, &featureTag); err != nil {
		t.Fatal(err)
	}

	w := httptest.NewRecorder()
	a.router.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/community/guide", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("状态码 = %d：%s", w.Code, truncateRunes(w.Body.String(), 300))
	}
	body := w.Body.String()
	for _, want := range []string{"社区指南", guide.Title, guide.URL(), "#" + guideTagName, "#内容"} {
		if !strings.Contains(body, want) {
			t.Fatalf("指南页缺少 %q", want)
		}
	}
	if strings.Contains(body, other.Title) {
		t.Fatal("普通问题不应出现在社区指南")
	}

	// 社区列表里，指南帖需要带「指南」标记，和普通讨论区分开。
	w = httptest.NewRecorder()
	a.router.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/community", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("社区列表状态码 = %d", w.Code)
	}
	if !strings.Contains(w.Body.String(), "指南") {
		t.Fatal("社区列表没有渲染出指南标记")
	}
}
