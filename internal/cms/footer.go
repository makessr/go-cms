package cms

import (
	"strings"
)

// footerLink 是页脚的一个自定义链接。
type footerLink struct {
	Label string
	URL   string
}

// parseFooterLinks 解析 footer_links 设置：每行一个「文字|链接」。
// 空行、缺少分隔符、链接不合法的行都会被跳过。
func parseFooterLinks(raw string) []footerLink {
	out := make([]footerLink, 0, 4)
	for _, line := range strings.Split(raw, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		label, url, ok := strings.Cut(line, "|")
		if !ok {
			continue
		}
		label = strings.TrimSpace(label)
		url = cleanLinkURL(url)
		if label == "" || url == "" {
			continue
		}
		out = append(out, footerLink{Label: truncateRunes(label, 20), URL: url})
		if len(out) >= 8 {
			break
		}
	}
	return out
}

// cleanLinkURL 只放行站内绝对路径与 http(s) 外链，用来防止 javascript: 之类的地址。
func cleanLinkURL(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	if strings.HasPrefix(raw, "//") {
		return ""
	}
	if strings.HasPrefix(raw, "/") {
		return raw
	}
	lower := strings.ToLower(raw)
	if strings.HasPrefix(lower, "http://") || strings.HasPrefix(lower, "https://") {
		return raw
	}
	return ""
}
