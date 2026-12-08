package cms

import (
	"strings"
	"testing"
)

func TestParseFooterLinks(t *testing.T) {
	raw := strings.Join([]string{
		"RSS|/feed.xml",
		"  关于 | /page/about  ",
		"",
		"没有分隔符的一行",
		"|/no-label",
		"坏链接|javascript:alert(1)",
		"外链|https://example.com/x",
		"协议相对|//evil.example.com",
	}, "\n")

	got := parseFooterLinks(raw)
	if len(got) != 3 {
		t.Fatalf("解析出 %d 条，want 3: %#v", len(got), got)
	}
	if got[0].Label != "RSS" || got[0].URL != "/feed.xml" {
		t.Fatalf("第 1 条 = %#v", got[0])
	}
	if got[1].Label != "关于" || got[1].URL != "/page/about" {
		t.Fatalf("第 2 条 = %#v", got[1])
	}
	if got[2].URL != "https://example.com/x" {
		t.Fatalf("第 3 条 = %#v", got[2])
	}
}

func TestParseFooterLinksCapsAndTruncates(t *testing.T) {
	var lines []string
	for i := 0; i < 12; i++ {
		lines = append(lines, "链接"+strings.Repeat("长", 30)+"|/p")
	}
	got := parseFooterLinks(strings.Join(lines, "\n"))
	if len(got) != 8 {
		t.Fatalf("最多 8 条，实际 %d", len(got))
	}
	if n := len([]rune(got[0].Label)); n > 21 || !strings.HasSuffix(got[0].Label, "…") {
		t.Fatalf("标签应被截断并加省略号，实际 %q", got[0].Label)
	}
}

func TestCleanLinkURL(t *testing.T) {
	cases := map[string]string{
		"/feed.xml":             "/feed.xml",
		"https://example.com/a": "https://example.com/a",
		"HTTP://EXAMPLE.COM/a":  "HTTP://EXAMPLE.COM/a",
		"//evil.example.com":    "",
		"javascript:alert(1)":   "",
		"data:text/html,x":      "",
		"":                      "",
		"   ":                   "",
		"example.com":           "",
	}
	for in, want := range cases {
		if got := cleanLinkURL(in); got != want {
			t.Errorf("cleanLinkURL(%q) = %q, want %q", in, got, want)
		}
	}
}
