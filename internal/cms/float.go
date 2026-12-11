package cms

import (
	"strconv"
	"strings"
)

// floatLink 是前台右下角悬浮按钮组里的一个自定义入口。
type floatLink struct {
	Label string
	URL   string
	Icon  string
}

// floatLinks 读取 float1..float3 的 label/url，只保留配置了 URL 的项。
func (a *App) floatLinks(m map[string]string) []floatLink {
	out := make([]floatLink, 0, 3)
	for i := 1; i <= 3; i++ {
		prefix := "float" + strconv.Itoa(i)
		url := strings.TrimSpace(m[prefix+"_url"])
		if url == "" {
			continue
		}
		label := strings.TrimSpace(m[prefix+"_label"])
		if label == "" {
			label = "链接 " + strconv.Itoa(i)
		}
		out = append(out, floatLink{Label: label, URL: url, Icon: floatIcon(url)})
	}
	return out
}

// floatIcon 按链接形态挑一个图标，避免多个入口共用同一个「链条」图标。
func floatIcon(url string) string {
	u := strings.ToLower(url)
	switch {
	case strings.HasPrefix(u, "mailto:"):
		return "mail"
	case strings.Contains(u, "feed") || strings.Contains(u, "rss") || strings.HasSuffix(u, ".xml"):
		return "rss"
	case strings.Contains(u, "/community"):
		return "community"
	case strings.Contains(u, "/admin"):
		return "admin"
	case strings.Contains(u, "/shop") || strings.Contains(u, "/cart"):
		return "cart"
	}
	return "link"
}
