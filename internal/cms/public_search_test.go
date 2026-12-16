package cms

import (
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
)

func TestSearchSnippetHighlightsFirstHit(t *testing.T) {
	content := "开头的独有句子。" + strings.Repeat("用来占位的内容。", 40) + "这里讲表格的对齐方式。" + strings.Repeat("后面的内容。", 40)
	got := string(searchSnippet(Post{Content: content}, "表格"))

	if !strings.Contains(got, `<mark class="hit">表格</mark>`) {
		t.Fatalf("命中词没有被标出: %s", got)
	}
	if !strings.HasPrefix(got, "…") || !strings.HasSuffix(got, "…") {
		t.Fatalf("片断两端应带省略号: %s", got)
	}
	if strings.Contains(got, "开头的独有句子") {
		t.Fatal("摘要应从命中位置前面一点开始，而不是正文开头")
	}
}

func TestSearchSnippetFallsBackWithoutHit(t *testing.T) {
	got := string(searchSnippet(Post{Content: "正文讲的是一件毫不相关的事。"}, "关键词"))

	if strings.Contains(got, "<mark") {
		t.Fatalf("没命中时不应出现高亮: %s", got)
	}
	if !strings.Contains(got, "毫不相关") {
		t.Fatalf("没命中时应退回正文开头: %s", got)
	}
}

func TestSearchSnippetEscapesHTML(t *testing.T) {
	got := string(searchSnippet(Post{Content: "比较 a < b 的写法，再看表格对齐。"}, "表格"))

	if strings.Contains(got, "< b") {
		t.Fatalf("正文里的尖括号必须转义: %s", got)
	}
	if !strings.Contains(got, "a &lt; b") {
		t.Fatalf("转义结果不对: %s", got)
	}
	if !strings.Contains(got, `<mark class="hit">表格</mark>`) {
		t.Fatalf("转义后仍应标出命中词: %s", got)
	}
}

func TestSearchSnippetIsCaseInsensitive(t *testing.T) {
	got := string(searchSnippet(Post{Content: "前端用 WebP 压缩图片，后端保留原图。"}, "webp"))

	if !strings.Contains(got, `<mark class="hit">WebP</mark>`) {
		t.Fatalf("大小写不同也应命中并保留原文: %s", got)
	}
}

func TestPublicSearchPageHighlightsHit(t *testing.T) {
	a := newTestApp(t)
	newPublishedPost(t, a, "search-highlight", "排版笔记", "这是一段关于表格对齐与行距的正文，用来验证搜索结果里的摘要高亮。")

	chdirModuleRoot(t)
	if err := a.loadTemplates(); err != nil {
		t.Skipf("模板不可加载，跳过搜索页渲染: %v", err)
	}
	gin.SetMode(gin.TestMode)
	a.router = a.buildRouter()

	w := serveTestRequest(a.router, "/search?q="+url.QueryEscape("表格"), nil)
	if w.Code != 200 {
		t.Fatalf("搜索页状态码 = %d", w.Code)
	}
	body := w.Body.String()
	if !strings.Contains(body, `<mark class="hit">表格</mark>`) {
		t.Fatal("搜索页没有标出命中词")
	}
	if !strings.Contains(body, "card-excerpt has-hit") {
		t.Fatal("命中摘要应带上 has-hit 类，允许显示三行")
	}
}

func TestPublicSearchFiltersByCategory(t *testing.T) {
	a := newTestApp(t)
	owner := User{Username: "sf" + randomHex(3), DisplayName: "站长", Email: randomHex(4) + "@example.com", Role: RoleAdmin}
	if err := a.db.Create(&owner).Error; err != nil {
		t.Fatalf("创建用户失败: %v", err)
	}
	design := Category{Name: "设计观察", Slug: "design-" + randomHex(3)}
	tech := Category{Name: "技术笔记", Slug: "tech-" + randomHex(3)}
	if err := a.db.Create(&design).Error; err != nil {
		t.Fatalf("创建分类失败: %v", err)
	}
	if err := a.db.Create(&tech).Error; err != nil {
		t.Fatalf("创建分类失败: %v", err)
	}
	now := time.Now()
	mkSearchPost := func(title string, catID *uint, at time.Time) {
		t.Helper()
		p := Post{
			Type: TypePost, Title: title, Slug: "sf-" + randomHex(5),
			Content: "这篇讲的是间距与字号。", Status: StatusPublish,
			AuthorID: owner.ID, CategoryID: catID, PublishedAt: stamp(at),
		}
		if err := a.db.Create(&p).Error; err != nil {
			t.Fatalf("创建文章失败: %v", err)
		}
	}
	mkSearchPost("手记A", &design.ID, now.Add(2*time.Hour))
	mkSearchPost("手记B", &tech.ID, now.Add(time.Hour))

	chdirModuleRoot(t)
	if err := a.loadTemplates(); err != nil {
		t.Skipf("模板不可加载，跳过搜索页渲染: %v", err)
	}
	gin.SetMode(gin.TestMode)
	a.router = a.buildRouter()

	all := serveTestRequest(a.router, "/search?q="+url.QueryEscape("间距"), nil)
	if all.Code != 200 {
		t.Fatalf("搜索页状态码 = %d", all.Code)
	}
	body := all.Body.String()
	if !strings.Contains(body, "按分类筛选") || !strings.Contains(body, "设计观察") || !strings.Contains(body, "技术笔记") {
		t.Fatal("搜索结果页应出现分类筛选条")
	}

	filtered := serveTestRequest(a.router,
		"/search?q="+url.QueryEscape("间距")+"&cat="+design.Slug, nil)
	if filtered.Code != 200 {
		t.Fatalf("带分类筛选的状态码 = %d", filtered.Code)
	}
	fbody := filtered.Body.String()
	feed := feedSection(fbody)
	if !strings.Contains(fbody, "共 1 篇内容") {
		t.Fatalf("筛选后总数应为 1，实际页面头部: %s", pageHead(fbody))
	}
	if !strings.Contains(feed, "手记A") {
		t.Fatal("筛选后应保留本分类文章")
	}
	if strings.Contains(feed, "手记B") {
		t.Fatal("筛选后列表里不应出现其他分类文章")
	}
	if !strings.Contains(fbody, `class="chip is-active"`) {
		t.Fatal("当前分类的筛选项应处于选中态")
	}
}

// feedSection 截出列表区域，避开侧栏「热门阅读」里同标题的干扰。
func feedSection(body string) string {
	start := strings.Index(body, `class="feed-list"`)
	if start < 0 {
		return ""
	}
	rest := body[start:]
	for _, marker := range []string{`class="pagination"`, `<aside`} {
		if end := strings.Index(rest, marker); end >= 0 {
			rest = rest[:end]
		}
	}
	return rest
}

func pageHead(body string) string {
	start := strings.Index(body, `class="page-sub"`)
	if start < 0 {
		return ""
	}
	end := start + 200
	if end > len(body) {
		end = len(body)
	}
	return body[start:end]
}

// TestEscapeLikeHelpers 验证 LIKE 转义字符与条件拼装：三库统一用 ! 作转义符，
// 避免 MySQL 把 `ESCAPE '\'` 里的反斜杠当字符串转义导致语法错误。
func TestEscapeLikeHelpers(t *testing.T) {
	if got := escapeLike("50%_a!b"); got != "50!%!_a!!b" {
		t.Fatalf("escapeLike = %q", got)
	}
	if got := likePattern("100%"); got != "%100!%%" {
		t.Fatalf("likePattern = %q", got)
	}
	if got, want := likeAny("title", "content"), "(title LIKE ? ESCAPE '!' OR content LIKE ? ESCAPE '!')"; got != want {
		t.Fatalf("likeAny = %q, want %q", got, want)
	}
}

// TestLikeEscapeMatchesLiterals 验证 %、_、! 被当成普通字符，而不是 SQL 通配符。
func TestLikeEscapeMatchesLiterals(t *testing.T) {
	a := newTestApp(t)
	newPublishedPost(t, a, "like-pct", "折扣 100% 真实优惠", "正文")
	newPublishedPost(t, a, "like-plain", "折扣 1000 真实优惠", "正文")
	newPublishedPost(t, a, "like-underscore", "字段 a_b", "正文")
	newPublishedPost(t, a, "like-letter", "字段 axb", "正文")
	newPublishedPost(t, a, "like-bang", "感叹 a!b", "正文")

	count := func(term string) int64 {
		t.Helper()
		var n int64
		like := likePattern(term)
		if err := a.db.Model(&Post{}).Where(likeAny("title"), like).Count(&n).Error; err != nil {
			t.Fatalf("LIKE 查询 %q 失败: %v", term, err)
		}
		return n
	}
	if got := count("100%"); got != 1 {
		t.Fatalf("100%% 应只匹配字面百分号，命中 %d", got)
	}
	if got := count("100"); got != 2 {
		t.Fatalf("100 应命中两条，命中 %d", got)
	}
	if got := count("a_b"); got != 1 {
		t.Fatalf("a_b 应只匹配字面下划线，命中 %d", got)
	}
	if got := count("a!b"); got != 1 {
		t.Fatalf("a!b 应把 ! 当普通字符，命中 %d", got)
	}
}
