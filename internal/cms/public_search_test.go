package cms

import (
	"net/url"
	"strings"
	"testing"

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
