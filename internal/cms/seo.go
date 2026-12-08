package cms

import (
	"strings"

	"github.com/gin-gonic/gin"
)

// seoMeta 是前台 <head> 需要的 SEO / 社交分享信息。
type seoMeta struct {
	Title       string
	Description string
	Canonical   string
	Image       string
	Type        string
	NoIndex     bool
	SiteName    string
	Keywords    string
}

// seoForPost 为文章/页面计算 SEO 信息：手填优先，否则按正文自动生成。
func (a *App) seoForPost(c *gin.Context, p *Post) seoMeta {
	site := a.SiteSettings()

	title := strings.TrimSpace(p.MetaTitle)
	if title == "" {
		title = p.Title
	}
	desc := strings.TrimSpace(p.MetaDescription)
	if desc == "" {
		desc = p.Summary(160)
	}
	canonical := strings.TrimSpace(p.CanonicalURL)
	if canonical == "" {
		canonical = absoluteURL(c, site, p.URL())
	} else if !isAbsoluteURL(canonical) {
		canonical = absoluteURL(c, site, canonical)
	}
	image := strings.TrimSpace(p.OGImage)
	if image == "" {
		image = strings.TrimSpace(p.FeaturedImage)
	}
	if image == "" {
		image = strings.TrimSpace(site.OGImage)
	}
	if image != "" && !isAbsoluteURL(image) {
		image = absoluteURL(c, site, image)
	}

	kind := "article"
	if p.Type == TypePage {
		kind = "website"
	}
	return seoMeta{
		Title:       title,
		Description: desc,
		Canonical:   canonical,
		Image:       image,
		Type:        kind,
		NoIndex:     p.NoIndex,
		SiteName:    site.Title,
		Keywords:    site.Keywords,
	}
}

// seoSite 为首页、归档、搜索等页面计算 SEO 信息。
func (a *App) seoSite(c *gin.Context, title, description string) seoMeta {
	site := a.SiteSettings()
	if title == "" {
		title = site.Title
	}
	if description == "" {
		description = site.Description
		if description == "" {
			description = site.Tagline
		}
	}
	image := strings.TrimSpace(site.OGImage)
	if image != "" && !isAbsoluteURL(image) {
		image = absoluteURL(c, site, image)
	}
	return seoMeta{
		Title:       title,
		Description: truncateRunes(description, 160),
		Canonical:   absoluteURL(c, site, c.Request.URL.RequestURI()),
		Image:       image,
		Type:        "website",
		SiteName:    site.Title,
		Keywords:    site.Keywords,
	}
}

// isAbsoluteURL 判断是否已经是完整地址。
func isAbsoluteURL(v string) bool {
	return strings.HasPrefix(v, "http://") || strings.HasPrefix(v, "https://") || strings.HasPrefix(v, "//")
}
