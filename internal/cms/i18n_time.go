package cms

import (
	"fmt"
	"time"
)

// humanTimeLang 按界面语言输出相对时间；未收录的语言回落中文。
func humanTimeLang(lang string, t time.Time) string {
	if t.IsZero() {
		return ""
	}
	en := lang == "en"
	d := time.Since(t)
	switch {
	case d < time.Minute:
		if en {
			return "just now"
		}
		return "刚刚"
	case d < time.Hour:
		if en {
			n := int(d.Minutes())
			if n == 1 {
				return "1 minute ago"
			}
			return fmt.Sprintf("%d minutes ago", n)
		}
		return fmt.Sprintf("%d 分钟前", int(d.Minutes()))
	case d < 24*time.Hour:
		if en {
			n := int(d.Hours())
			if n == 1 {
				return "1 hour ago"
			}
			return fmt.Sprintf("%d hours ago", n)
		}
		return fmt.Sprintf("%d 小时前", int(d.Hours()))
	case d < 30*24*time.Hour:
		if en {
			n := int(d.Hours() / 24)
			if n == 1 {
				return "yesterday"
			}
			return fmt.Sprintf("%d days ago", n)
		}
		return fmt.Sprintf("%d 天前", int(d.Hours()/24))
	}
	if en {
		return t.Format("Jan 2, 2006")
	}
	return t.Format("2006-01-02")
}
