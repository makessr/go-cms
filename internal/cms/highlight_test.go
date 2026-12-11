package cms

import (
	"strings"
	"testing"
)

func TestHighlightGoKeywordsAndStrings(t *testing.T) {
	src := []byte("<pre><code class=\"language-go\">func main() {\n\ts := \"hi\"\n}\n</code></pre>")
	out := string(HighlightCodeBlocks(src))
	if !strings.Contains(out, `<span class="tok-kw">func</span>`) {
		t.Fatalf("func 没被当成关键字: %s", out)
	}
	if !strings.Contains(out, `<span class="tok-str">"hi"</span>`) {
		t.Fatalf("字符串没上色: %s", out)
	}
	if strings.Contains(out, "&amp;") || strings.Contains(out, "&quot;") {
		t.Fatalf("普通字符被过度转义: %s", out)
	}
}

func TestHighlightSQLCaseInsensitive(t *testing.T) {
	out := highlightCode("sql", "SELECT id FROM posts -- 注释\nWHERE n = 3")
	for _, want := range []string{
		`<span class="tok-kw">SELECT</span>`,
		`<span class="tok-kw">FROM</span>`,
		`<span class="tok-cmt">-- 注释</span>`,
		`<span class="tok-num">3</span>`,
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("缺少 %s: %s", want, out)
		}
	}
}

func TestHighlightDockerfile(t *testing.T) {
	out := highlightCode("dockerfile", "FROM golang:1.24 AS build\nRUN go build ./cmd/gocms")
	for _, want := range []string{
		`<span class="tok-kw">FROM</span>`,
		`<span class="tok-kw">AS</span>`,
		`<span class="tok-kw">RUN</span>`,
	} {
		if !strings.Contains(out, want) {
			t.Fatalf("缺少 %s: %s", want, out)
		}
	}
}

func TestHighlightEscapesDangerousCode(t *testing.T) {
	out := highlightCode("go", `x := "<script>alert(1)</script>"`)
	if strings.Contains(out, "<script>") {
		t.Fatalf("代码里的脚本没被转义: %s", out)
	}
	if !strings.Contains(out, "&lt;script&gt;") {
		t.Fatalf("应输出转义后的文本: %s", out)
	}
}

func TestHighlightUnknownLanguageStaysPlain(t *testing.T) {
	out := highlightCode("brainfuck", "+[>>+<]")
	if strings.Contains(out, "<span") {
		t.Fatalf("未知语言不该出现 span: %s", out)
	}
	if out != "+[&gt;&gt;+&lt;]" {
		t.Fatalf("未知语言应原样转义: %q", out)
	}
}

func TestHighlightCodeBlocksLeavesNonCodeAlone(t *testing.T) {
	src := []byte(`<p>段落 <code>x</code></p><pre><code class="language-bash">echo $HOME</code></pre>`)
	out := string(HighlightCodeBlocks(src))
	if !strings.Contains(out, `<p>段落 <code>x</code></p>`) {
		t.Fatalf("普通段落被改动: %s", out)
	}
	if !strings.Contains(out, `<span class="tok-kw">echo</span>`) {
		t.Fatalf("bash 关键字没识别: %s", out)
	}
}

func TestHighlightNumbersInGo(t *testing.T) {
	out := highlightCode("go", "n := 42 * 1.5e-3")
	if !strings.Contains(out, `<span class="tok-num">42</span>`) {
		t.Fatalf("整数没识别: %s", out)
	}
	if !strings.Contains(out, `<span class="tok-num">1.5e-3</span>`) {
		t.Fatalf("指数形式没识别: %s", out)
	}
}
