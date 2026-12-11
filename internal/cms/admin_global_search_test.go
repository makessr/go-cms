package cms

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

// globalSearchBody 以管理员身份请求全局搜索页并返回响应体。
func globalSearchBody(t *testing.T, a *App, query string) string {
	t.Helper()
	w := adminGetAs(t, a, "/admin/search?q="+url.QueryEscape(query))
	if w.Code != http.StatusOK {
		t.Fatalf("全局搜索状态码 = %d，响应: %s", w.Code, w.Body.String())
	}
	return w.Body.String()
}

func TestGlobalSearchFindsAcrossEntities(t *testing.T) {
	a := newTestApp(t)
	setupAdminRouter(t, a)

	kw := "Zx" + randomHex(4)
	owner := User{Username: "owner-" + randomHex(3), DisplayName: "作者" + kw, Email: randomHex(4) + "@example.com", Role: RoleAdmin}
	if err := a.db.Create(&owner).Error; err != nil {
		t.Fatalf("创建用户失败: %v", err)
	}
	post := Post{Type: TypePost, Title: "文章 " + kw, Slug: "search-post-" + randomHex(4), Content: "正文", Status: StatusPublish, AuthorID: owner.ID}
	page := Post{Type: TypePage, Title: "页面 " + kw, Slug: "search-page-" + randomHex(4), Content: "正文", Status: StatusPublish, AuthorID: owner.ID}
	product := Product{Title: "商品 " + kw, Slug: "search-product-" + randomHex(4), Price: 9900, Status: ProductPublish, Kind: ProductPhysical}
	for _, v := range []any{&post, &page, &product} {
		if err := a.db.Create(v).Error; err != nil {
			t.Fatalf("创建内容失败: %v", err)
		}
	}
	media := Media{FileName: "file-" + randomHex(4) + ".jpg", OriginalName: "图片-" + kw + ".jpg", MimeType: "image/jpeg", Size: 2048, URL: "/uploads/x.jpg"}
	order := Order{OrderNo: "NO" + kw, ProductID: product.ID, UserID: owner.ID, Title: "商品 " + kw, Contact: "买家" + kw, Phone: "13800000000", Status: OrderPending}
	comment := Comment{PostID: post.ID, AuthorName: "评论者", Content: "评论提到 " + kw, Status: StatusApproved}
	for _, v := range []any{&media, &order, &comment} {
		if err := a.db.Create(v).Error; err != nil {
			t.Fatalf("创建数据失败: %v", err)
		}
	}

	body := globalSearchBody(t, a, kw)
	for _, want := range []string{"文章", "页面", "订单", "商品", "用户", "媒体", "评论", "文章 " + kw, "页面 " + kw, "NO" + kw, "商品 " + kw, "图片-" + kw + ".jpg", "评论提到 " + kw} {
		if !strings.Contains(body, want) {
			t.Fatalf("全局搜索应包含 %q", want)
		}
	}
}

// TestGlobalSearchEscapesWildcards 检查 % 与 _ 被当成普通字符，而不是 SQL 通配符。
func TestGlobalSearchEscapesWildcards(t *testing.T) {
	a := newTestApp(t)
	setupAdminRouter(t, a)

	for _, title := range []string{"折扣100%优惠", "折扣1000优惠"} {
		p := Post{Type: TypePost, Title: title, Slug: "esc-" + randomHex(5), Content: "正文", Status: StatusPublish, AuthorID: 1}
		if err := a.db.Create(&p).Error; err != nil {
			t.Fatalf("创建文章失败: %v", err)
		}
	}

	body := globalSearchBody(t, a, "100%")
	if !strings.Contains(body, "折扣100%优惠") {
		t.Fatal("应匹配含 % 的标题")
	}
	if strings.Contains(body, "折扣1000优惠") {
		t.Fatal("% 不应被当成通配符匹配到其他标题")
	}

	body = globalSearchBody(t, a, "100_")
	if strings.Contains(body, "折扣1000优惠") {
		t.Fatal("_ 不应被当成通配符")
	}
}

func TestGlobalSearchEmptyQuery(t *testing.T) {
	a := newTestApp(t)
	setupAdminRouter(t, a)

	w := adminGetAs(t, a, "/admin/search")
	if w.Code != http.StatusOK {
		t.Fatalf("空搜索状态码 = %d", w.Code)
	}
	if !strings.Contains(w.Body.String(), "输入关键词开始搜索") {
		t.Fatal("空关键词应显示使用提示")
	}
}

func TestGlobalSearchRequiresAdmin(t *testing.T) {
	a := newTestApp(t)
	setupAdminRouter(t, a)
	_, token := newNotifyUser(t, a, RoleEditor)

	req := httptest.NewRequest(http.MethodGet, "/admin/search?q=x", nil)
	req.AddCookie(&http.Cookie{Name: sessionCookie, Value: token})
	w := httptest.NewRecorder()
	a.router.ServeHTTP(w, req)
	if w.Code != http.StatusForbidden {
		t.Fatalf("编辑角色访问全局搜索应 403，实际 %d", w.Code)
	}
}

// TestGlobalSearchTruncatesLargeResult 检查超过 8 条时提示只展示前 8 条。
func TestGlobalSearchTruncatesLargeResult(t *testing.T) {
	a := newTestApp(t)
	setupAdminRouter(t, a)

	kw := "Many" + randomHex(4)
	for i := 0; i < 10; i++ {
		p := Post{Type: TypePost, Title: fmt.Sprintf("%s-%d", kw, i), Slug: "many-" + randomHex(5), Content: "正文", Status: StatusPublish, AuthorID: 1}
		if err := a.db.Create(&p).Error; err != nil {
			t.Fatalf("创建文章失败: %v", err)
		}
	}
	body := globalSearchBody(t, a, kw)
	if !strings.Contains(body, "仅显示前 8 条") {
		t.Fatal("超过 8 条时应提示截断")
	}
}
