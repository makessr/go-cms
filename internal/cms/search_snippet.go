package cms

import (
	"html"
	"html/template"
	"strings"
	"unicode"
)

const (
	snippetLead = 30 // 命中词之前保留的字数，保证命中落在卡片前两行里
	snippetTail = 90 // 命中词之后保留的字数
)

// searchSnippet 为搜索结果生成一段围绕命中词的摘要，命中部分用 <mark> 标出。
// 正文里找不到关键词时退回正文开头，保证搜索结果仍有可读的简介。
func searchSnippet(p Post, query string) template.HTML {
	text := plainTextOf(p)
	if text == "" {
		return ""
	}
	runes := []rune(text)
	q := []rune(strings.TrimSpace(query))

	start, end, hitLen := 0, 110, 0
	if at := indexFoldRunes(runes, q); at >= 0 {
		hitLen = len(q)
		start = at - snippetLead
		if start < 0 {
			start = 0
		}
		end = at + hitLen + snippetTail
	}
	if end > len(runes) {
		end = len(runes)
	}

	var b strings.Builder
	if start > 0 {
		b.WriteString("…")
	}
	b.WriteString(highlightFold(runes[start:end], q))
	if end < len(runes) {
		b.WriteString("…")
	}
	return template.HTML(b.String()) //nolint:gosec // 片段逐字经 html.EscapeString 转义，只保留自己生成的 <mark>
}

// plainTextOf 把正文按格式转成纯文本，用于生成摘要。
func plainTextOf(p Post) string {
	text := p.Content
	if p.Format == FormatHTML {
		text = stripHTMLTags(text)
	} else {
		text = stripMarkdown(text)
	}
	return strings.Join(strings.Fields(text), " ")
}

// indexFoldRunes 在 haystack 中查找 needle 的首个位置，忽略大小写。
func indexFoldRunes(haystack, needle []rune) int {
	n := len(needle)
	if n == 0 || n > len(haystack) {
		return -1
	}
	for i := 0; i+n <= len(haystack); i++ {
		if equalFoldRunes(haystack[i:i+n], needle) {
			return i
		}
	}
	return -1
}

func equalFoldRunes(a, b []rune) bool {
	for i := range a {
		if foldRune(a[i]) != foldRune(b[i]) {
			return false
		}
	}
	return true
}

func foldRune(r rune) rune { return unicode.ToLower(r) }

// highlightFold 转义片段并把所有命中词包进 <mark class="hit">。
func highlightFold(frag, needle []rune) string {
	var b strings.Builder
	for i := 0; i < len(frag); {
		if len(needle) > 0 && i+len(needle) <= len(frag) && equalFoldRunes(frag[i:i+len(needle)], needle) {
			b.WriteString(`<mark class="hit">`)
			b.WriteString(html.EscapeString(string(frag[i : i+len(needle)])))
			b.WriteString(`</mark>`)
			i += len(needle)
			continue
		}
		b.WriteString(html.EscapeString(string(frag[i])))
		i++
	}
	return b.String()
}
