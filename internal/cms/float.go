package cms

import (
	"strconv"
	"strings"
)

// floatLink 是前台右下角悬浮按钮组里的一个自定义入口。
type floatLink struct {
	Label string
	URL   string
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
		out = append(out, floatLink{Label: label, URL: url})
	}
	return out
}
