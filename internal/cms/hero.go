package cms

import (
	"strconv"
	"strings"
)

// heroSlide 描述首页顶部的一张轮播图。
type heroSlide struct {
	Image string
	Title string
	Text  string
	Link  string
}

// heroSlides 读取 banner1…banner3 设置，只返回配置了图片的项。
func (a *App) heroSlides() []heroSlide {
	m := a.settingsMap()
	out := make([]heroSlide, 0, 3)
	for i := 1; i <= 3; i++ {
		prefix := "banner" + strconv.Itoa(i) + "_"
		image := strings.TrimSpace(m[prefix+"image"])
		if image == "" {
			continue
		}
		out = append(out, heroSlide{
			Image: image,
			Title: strings.TrimSpace(m[prefix+"title"]),
			Text:  strings.TrimSpace(m[prefix+"text"]),
			Link:  strings.TrimSpace(m[prefix+"link"]),
		})
	}
	return out
}
