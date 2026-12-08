package cms

import (
	"strings"

	"golang.org/x/net/html"
)

// 富文本内容的白名单：只保留排版需要的标签与属性，
// 其余标签一律拆掉（危险标签连同内容一起丢弃）。
var allowedHTMLTags = map[string]bool{
	"p": true, "br": true, "hr": true,
	"h1": true, "h2": true, "h3": true, "h4": true, "h5": true, "h6": true,
	"strong": true, "b": true, "em": true, "i": true, "u": true, "s": true, "del": true,
	"ul": true, "ol": true, "li": true,
	"blockquote": true, "pre": true, "code": true,
	"a": true, "img": true,
	"table": true, "thead": true, "tbody": true, "tr": true, "th": true, "td": true,
	"figure": true, "figcaption": true, "span": true, "div": true,
}

// 这些标签连同内部内容一起扔掉。
var dangerousHTMLTags = map[string]bool{
	"script": true, "style": true, "iframe": true, "object": true, "embed": true,
	"form": true, "input": true, "button": true, "textarea": true, "select": true,
	"option": true, "link": true, "meta": true, "base": true, "svg": true,
	"math": true, "template": true, "noscript": true,
}

var allowedHTMLAttrs = map[string]bool{
	"href": true, "src": true, "alt": true, "title": true,
}

// sanitizeHTML 用白名单把富文本内容清洗成可信 HTML。
func sanitizeHTML(source string) string {
	source = strings.TrimSpace(source)
	if source == "" {
		return ""
	}
	root, err := html.Parse(strings.NewReader(source))
	if err != nil {
		return ""
	}
	sanitizeNode(root)
	var builder strings.Builder
	for child := root.FirstChild; child != nil; child = child.NextSibling {
		_ = html.Render(&builder, child)
	}
	return builder.String()
}

// sanitizeNode 自底向上清理节点树。
func sanitizeNode(node *html.Node) {
	for child := node.FirstChild; child != nil; {
		next := child.NextSibling
		sanitizeNode(child)
		switch child.Type {
		case html.ElementNode:
			name := strings.ToLower(child.Data)
			switch {
			case dangerousHTMLTags[name]:
				node.RemoveChild(child)
			case !allowedHTMLTags[name]:
				// 不认识的标签保留内容，去掉标签本身。
				unwrapNode(node, child)
			default:
				cleanAttrs(child)
			}
		case html.CommentNode, html.DoctypeNode:
			node.RemoveChild(child)
		}
		child = next
	}
}

// unwrapNode 把元素的子节点提升到父节点上，再删除元素。
func unwrapNode(parent, node *html.Node) {
	for child := node.FirstChild; child != nil; {
		next := child.NextSibling
		node.RemoveChild(child)
		parent.InsertBefore(child, node)
		child = next
	}
	parent.RemoveChild(node)
}

// cleanAttrs 过滤属性：只留白名单里的，并把链接地址限制在安全协议内。
func cleanAttrs(node *html.Node) {
	kept := node.Attr[:0]
	for _, attr := range node.Attr {
		name := strings.ToLower(attr.Key)
		if !allowedHTMLAttrs[name] {
			continue
		}
		if name == "href" || name == "src" {
			if !safeURL(attr.Val) {
				if name == "src" {
					continue
				}
				attr.Val = "#"
			}
		}
		kept = append(kept, attr)
	}
	node.Attr = kept

	if strings.ToLower(node.Data) == "a" {
		node.Attr = append(node.Attr, html.Attribute{Key: "rel", Val: "noopener noreferrer"})
		for _, attr := range node.Attr {
			if attr.Key == "href" && strings.HasPrefix(strings.ToLower(attr.Val), "http") {
				node.Attr = append(node.Attr, html.Attribute{Key: "target", Val: "_blank"})
				break
			}
		}
	}
}

// safeURL 判断地址是否允许出现在 href/src 里。
func safeURL(raw string) bool {
	value := strings.TrimSpace(strings.ToLower(raw))
	if value == "" {
		return false
	}
	// 相对地址、锚点、协议相对地址都允许。
	if strings.HasPrefix(value, "/") || strings.HasPrefix(value, "#") || strings.HasPrefix(value, "?") {
		return true
	}
	if strings.HasPrefix(value, "http://") || strings.HasPrefix(value, "https://") || strings.HasPrefix(value, "mailto:") {
		return true
	}
	// 带冒号的其它协议一律拒绝（javascript:、data: 等）。
	if idx := strings.Index(value, ":"); idx > 0 && !strings.Contains(value[:idx], "/") {
		return false
	}
	return true
}
