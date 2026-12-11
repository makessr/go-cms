package cms

import (
	"bytes"
	"html"
	"regexp"
	"strings"
	"unicode/utf8"
)

// 代码块高亮：只给常见语言的关键字、类型、字符串、注释、数字上色，不引第三方词法器。
// 识别不了的字符原样转义输出，所以任何语言都不会被破坏。

type langSpec struct {
	keywords        map[string]bool
	types           map[string]bool
	lineComments    []string
	blockComment    bool
	caseInsensitive bool
}

var langAliases = map[string]string{
	"golang":     "go",
	"sh":         "bash",
	"shell":      "bash",
	"zsh":        "bash",
	"console":    "bash",
	"javascript": "js",
	"jsx":        "js",
	"ts":         "js",
	"typescript": "js",
	"tsx":        "js",
	"yml":        "yaml",
	"htm":        "html",
	"xml":        "html",
	"sqlite":     "sql",
}

func words(s string) map[string]bool {
	out := map[string]bool{}
	for _, w := range strings.Fields(s) {
		out[w] = true
	}
	return out
}

var langs = map[string]langSpec{
	"go": {
		keywords: words(`break case chan const continue default defer else fallthrough for func go goto if import interface map package range return select struct switch type var
			true false nil iota`),
		types: words(`string int int8 int16 int32 int64 uint uint8 uint16 uint32 uint64 uintptr float32 float64 complex64 complex128 byte rune bool error any
			make len cap new append copy delete panic recover print println close
			fmt errors context sync time strings strconv os io net http gorm`),
		lineComments: []string{"//"},
		blockComment: true,
	},
	"sql": {
		keywords: words(`select from where insert into values update set delete create table index if not exists primary key unique default null and or order by
			group having limit offset join left right inner outer on as asc desc distinct case when then else end begin commit rollback transaction
			pragma vacuum analyze foreign references cascade drop alter add column integer text real blob boolean timestamp`),
		lineComments:    []string{"--"},
		blockComment:    true,
		caseInsensitive: true,
	},
	"bash": {
		keywords: words(`if then else elif fi for while until do done case esac function return exit export local read set unset source alias
			echo cd pwd mkdir rm cp mv cat grep sed awk curl chmod chown go git npm pnpm node docker`),
		lineComments: []string{"#"},
	},
	"js": {
		keywords: words(`break case catch class const continue debugger default delete do else export extends finally for function if import in instanceof
			let new return super switch this throw try typeof var void while with yield async await of from static get set
			true false null undefined NaN Infinity`),
		types:        words(`console document window JSON Math Object Array String Number Boolean Promise Map Set Date RegExp fetch`),
		lineComments: []string{"//"},
		blockComment: true,
	},
	"json": {
		keywords: words(`true false null`),
	},
	"yaml": {
		keywords:     words(`true false null yes no on off`),
		lineComments: []string{"#"},
	},
	"html": {
		blockComment: true, // <!-- -->
	},
	"css": {
		keywords:     words(`none auto inherit initial unset important`),
		blockComment: true,
	},
	"dockerfile": {
		keywords:        words(`from run cmd copy add env expose workdir entrypoint arg label user volume healthcheck onbuild shell as`),
		lineComments:    []string{"#"},
		caseInsensitive: true,
	},
}

func normalizeLang(lang string) string {
	lang = strings.ToLower(strings.TrimSpace(lang))
	if i := strings.IndexAny(lang, " \t{,"); i >= 0 {
		lang = lang[:i]
	}
	if alias, ok := langAliases[lang]; ok {
		return alias
	}
	return lang
}

var (
	codeBlockRe = regexp.MustCompile(`(?s)<pre><code(?:\s+class="language-([\w+#.-]+)")?>(.*?)</code></pre>`)
	codeEscaper = strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;")
)

// HighlightCodeBlocks 给渲染后的 HTML 里的代码块补上语法高亮，其它标签原样保留。
func HighlightCodeBlocks(src []byte) []byte {
	if !bytes.Contains(src, []byte("<pre><code")) {
		return src
	}
	return codeBlockRe.ReplaceAllFunc(src, func(m []byte) []byte {
		groups := codeBlockRe.FindSubmatch(m)
		lang := string(groups[1])
		body := html.UnescapeString(string(groups[2]))
		var b strings.Builder
		b.WriteString("<pre><code")
		if lang != "" {
			b.WriteString(` class="language-`)
			b.WriteString(codeEscaper.Replace(lang))
			b.WriteString(`"`)
		}
		b.WriteString(">")
		b.WriteString(highlightCode(lang, body))
		b.WriteString("</code></pre>")
		return []byte(b.String())
	})
}

func isIdentStart(r rune) bool {
	return r == '_' || (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || r > 127
}

func isIdentPart(r rune) bool {
	return isIdentStart(r) || (r >= '0' && r <= '9')
}

func highlightCode(lang, src string) string {
	spec, ok := langs[normalizeLang(lang)]
	if !ok {
		return codeEscaper.Replace(src)
	}

	var out strings.Builder
	out.Grow(len(src) + len(src)/4)

	writeSpan := func(class, text string) {
		out.WriteString(`<span class="`)
		out.WriteString(class)
		out.WriteString(`">`)
		out.WriteString(codeEscaper.Replace(text))
		out.WriteString("</span>")
	}
	writeText := func(text string) {
		out.WriteString(codeEscaper.Replace(text))
	}

	for i := 0; i < len(src); {
		r, size := utf8.DecodeRuneInString(src[i:])

		// HTML 注释
		if spec.blockComment && strings.HasPrefix(src[i:], "<!--") {
			end := strings.Index(src[i:], "-->")
			if end < 0 {
				writeSpan("tok-cmt", src[i:])
				break
			}
			writeSpan("tok-cmt", src[i:i+end+3])
			i += end + 3
			continue
		}
		// C 风格块注释
		if spec.blockComment && strings.HasPrefix(src[i:], "/*") {
			end := strings.Index(src[i:], "*/")
			if end < 0 {
				writeSpan("tok-cmt", src[i:])
				break
			}
			writeSpan("tok-cmt", src[i:i+end+2])
			i += end + 2
			continue
		}
		// 行注释
		if matched := false; !matched {
			for _, prefix := range spec.lineComments {
				if !strings.HasPrefix(src[i:], prefix) {
					continue
				}
				if end := strings.IndexByte(src[i:], '\n'); end >= 0 {
					writeSpan("tok-cmt", src[i:i+end])
					i += end
				} else {
					writeSpan("tok-cmt", src[i:])
					i = len(src)
				}
				matched = true
				break
			}
			if matched {
				continue
			}
		}

		// 字符串
		if r == '"' || r == '\'' || r == '`' {
			quote := r
			j := i + size
			escaped := false
			for j < len(src) {
				c, csize := utf8.DecodeRuneInString(src[j:])
				if escaped {
					escaped = false
					j += csize
					continue
				}
				if c == '\\' && quote != '`' {
					escaped = true
					j += csize
					continue
				}
				if c == quote {
					j += csize
					break
				}
				j += csize
			}
			writeSpan("tok-str", src[i:j])
			i = j
			continue
		}

		// 数字（前一个字符不是标识符的一部分）
		if r >= '0' && r <= '9' {
			prevIdent := false
			if i > 0 {
				pr, _ := utf8.DecodeLastRuneInString(src[:i])
				prevIdent = isIdentPart(pr)
			}
			if !prevIdent {
				j := i
				for j < len(src) {
					c, csize := utf8.DecodeRuneInString(src[j:])
					if isIdentPart(c) || c == '.' {
						j += csize
						continue
					}
					if (c == '+' || c == '-') && j > i {
						prev, _ := utf8.DecodeLastRuneInString(src[:j])
						if prev == 'e' || prev == 'E' {
							j += csize
							continue
						}
					}
					break
				}
				writeSpan("tok-num", src[i:j])
				i = j
				continue
			}
		}

		// 标识符：只给关键字和类型上色，其余按普通文本输出
		if isIdentStart(r) {
			j := i + size
			for j < len(src) {
				c, csize := utf8.DecodeRuneInString(src[j:])
				if !isIdentPart(c) {
					break
				}
				j += csize
			}
			word := src[i:j]
			key := word
			if spec.caseInsensitive {
				key = strings.ToLower(word)
			}
			switch {
			case spec.keywords[key]:
				writeSpan("tok-kw", word)
			case spec.types[key]:
				writeSpan("tok-typ", word)
			default:
				writeText(word)
			}
			i = j
			continue
		}

		writeText(src[i : i+size])
		i += size
	}
	return out.String()
}
