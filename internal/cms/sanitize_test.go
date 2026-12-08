package cms

import (
	"strings"
	"testing"
)

func TestSanitizeHTMLKeepsFormatting(t *testing.T) {
	source := `<h2>标题</h2><p>正文 <strong>加粗</strong> <em>斜体</em></p><ul><li>一</li></ul><blockquote>引用</blockquote>`
	out := sanitizeHTML(source)
	for _, want := range []string{"<h2>", "<strong>", "<em>", "<ul>", "<li>", "<blockquote>"} {
		if !strings.Contains(out, want) {
			t.Fatalf("清洗后缺少 %s：%s", want, out)
		}
	}
}

func TestSanitizeHTMLDropsScriptAndHandlers(t *testing.T) {
	source := `<p onclick="alert(1)">安全</p><script>alert(2)</script><img src="/a.png" onerror="alert(3)">`
	out := sanitizeHTML(source)
	if strings.Contains(strings.ToLower(out), "script") || strings.Contains(strings.ToLower(out), "onerror") || strings.Contains(strings.ToLower(out), "onclick") {
		t.Fatalf("没有清理干净：%s", out)
	}
	if !strings.Contains(out, "安全") || !strings.Contains(out, `src="/a.png"`) {
		t.Fatalf("误删了正常内容：%s", out)
	}
}

func TestSanitizeHTMLBlocksJavascriptURL(t *testing.T) {
	out := sanitizeHTML(`<a href="javascript:alert(1)">点我</a><a href="https://example.com">好链接</a>`)
	if strings.Contains(strings.ToLower(out), "javascript:") {
		t.Fatalf("javascript: 地址未被拦截：%s", out)
	}
	if !strings.Contains(out, "https://example.com") {
		t.Fatalf("正常链接被误删：%s", out)
	}
	if !strings.Contains(out, "noopener") {
		t.Fatalf("外链缺少 rel=noopener：%s", out)
	}
}

func TestSanitizeHTMLUnwrapsUnknownTags(t *testing.T) {
	out := sanitizeHTML(`<custom-tag>保留文字</custom-tag>`)
	if strings.Contains(out, "custom-tag") {
		t.Fatalf("未知标签应被拆掉：%s", out)
	}
	if !strings.Contains(out, "保留文字") {
		t.Fatalf("文字被误删：%s", out)
	}
}

func TestStripHTMLTags(t *testing.T) {
	got := stripHTMLTags(`<p>你好&nbsp;<strong>世界</strong></p>`)
	if got != "你好 世界" {
		t.Fatalf("stripHTMLTags = %q", got)
	}
}

func TestNormalizePostFormat(t *testing.T) {
	cases := map[string]string{
		"html":     FormatHTML,
		"HTML":     FormatMarkdown,
		"markdown": FormatMarkdown,
		"":         FormatMarkdown,
		"other":    FormatMarkdown,
	}
	for input, want := range cases {
		if got := normalizePostFormat(input); got != want {
			t.Fatalf("normalizePostFormat(%q) = %q, want %q", input, got, want)
		}
	}
}
