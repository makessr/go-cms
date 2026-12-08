package cms

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"encoding/xml"
	"fmt"
	"html/template"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
)

// jsonLD 把结构体编码成可安全注入 <script type="application/ld+json"> 的类型。
func jsonLD(v any) template.JS {
	raw, err := json.Marshal(v)
	if err != nil {
		return template.JS("")
	}
	// 避免 </script> 提前闭合。
	return template.JS(strings.ReplaceAll(string(raw), "</", "<\\/"))
}

func isoTime(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(time.RFC3339)
}

// questionJSONLD 生成 schema.org QAPage 结构化数据（GEO：帮助 AI 搜索理解问答）。
func questionJSONLD(q Question, answers []Answer, site SiteSettings) template.JS {
	base := strings.TrimRight(site.URL, "/")
	entity := map[string]any{
		"@type":       "Question",
		"name":        q.Title,
		"text":        truncateRunes(stripMarkdown(q.Content), 500),
		"url":         base + q.URL(),
		"answerCount": len(answers),
		"dateCreated": isoTime(q.CreatedAt),
		"author":      map[string]any{"@type": "Person", "name": q.AuthorName()},
	}
	var suggested []map[string]any
	var accepted map[string]any
	for _, ans := range answers {
		item := map[string]any{
			"@type":       "Answer",
			"text":        truncateRunes(stripMarkdown(ans.Content), 800),
			"dateCreated": isoTime(ans.CreatedAt),
			"author":      map[string]any{"@type": "Person", "name": answerAuthorName(ans)},
		}
		if ans.Accepted {
			accepted = item
		} else {
			suggested = append(suggested, item)
		}
	}
	if accepted != nil {
		entity["acceptedAnswer"] = accepted
	}
	if len(suggested) > 0 {
		entity["suggestedAnswer"] = suggested
	}
	return jsonLD(map[string]any{
		"@context":   "https://schema.org",
		"@type":      "QAPage",
		"mainEntity": entity,
	})
}

func answerAuthorName(ans Answer) string {
	if ans.Author.DisplayName != "" {
		return ans.Author.DisplayName
	}
	if ans.Author.Username != "" {
		return ans.Author.Username
	}
	return "匿名用户"
}

// postJSONLD 生成 BlogPosting 结构化数据。
func postJSONLD(p Post, site SiteSettings) template.JS {
	base := strings.TrimRight(site.URL, "/")
	author := "站长"
	if p.Author.DisplayName != "" {
		author = p.Author.DisplayName
	} else if p.Author.Username != "" {
		author = p.Author.Username
	}
	published := p.CreatedAt
	if p.PublishedAt != nil {
		published = *p.PublishedAt
	}
	return jsonLD(map[string]any{
		"@context":         "https://schema.org",
		"@type":            "BlogPosting",
		"headline":         p.Title,
		"description":      truncateRunes(stripMarkdown(p.Summary(160)), 160),
		"datePublished":    isoTime(published),
		"dateModified":     isoTime(p.UpdatedAt),
		"author":           map[string]any{"@type": "Person", "name": author},
		"mainEntityOfPage": base + p.URL(),
		"url":              base + p.URL(),
		"publisher":        map[string]any{"@type": "Organization", "name": site.Title},
	})
}

// siteJSONLD 生成带站内搜索的 WebSite 结构化数据。
func siteJSONLD(site SiteSettings) template.JS {
	base := strings.TrimRight(site.URL, "/")
	return jsonLD(map[string]any{
		"@context": "https://schema.org",
		"@type":    "WebSite",
		"name":     site.Title,
		"url":      base + "/",
		"potentialAction": map[string]any{
			"@type":       "SearchAction",
			"target":      base + "/search?q={search_term_string}",
			"query-input": "required name=search_term_string",
		},
	})
}

// absoluteURL 拼接绝对地址，站点地址没配置时用请求 Host 兜底。
func absoluteURL(c *gin.Context, site SiteSettings, path string) string {
	base := strings.TrimRight(site.URL, "/")
	if base == "" {
		scheme := "http"
		if c.Request.TLS != nil {
			scheme = "https"
		}
		base = scheme + "://" + c.Request.Host
	}
	return base + path
}

// jsonLDScript 在开关关闭时返回空，避免模板输出无意义的结构化数据。
func (a *App) jsonLDScript(js template.JS) template.JS {
	if !a.settingBool("seo_jsonld_enabled", true) {
		return ""
	}
	return js
}

// writeCached 输出带 ETag 与短缓存的公开文本，命中时返回 304。
func writeCached(c *gin.Context, contentType string, body []byte) {
	sum := sha256.Sum256(body)
	etag := `"` + hex.EncodeToString(sum[:8]) + `"`
	c.Header("ETag", etag)
	c.Header("Cache-Control", "public, max-age=600")
	if strings.TrimSpace(c.GetHeader("If-None-Match")) == etag {
		c.AbortWithStatus(http.StatusNotModified)
		return
	}
	c.Data(http.StatusOK, contentType, body)
}

// llmsTXT 输出给 AI 搜索/助手读取的站点索引（GEO）。
func (a *App) llmsTXT(c *gin.Context) {
	site := a.SiteSettings()
	var b strings.Builder
	fmt.Fprintf(&b, "# %s\n\n", site.Title)
	if site.Tagline != "" {
		fmt.Fprintf(&b, "> %s\n\n", site.Tagline)
	}
	if site.Description != "" {
		fmt.Fprintf(&b, "%s\n\n", site.Description)
	}

	var posts []Post
	a.db.Where("type = ? AND status = ?", TypePost, StatusPublish).
		Order("published_at desc").Limit(50).Find(&posts)
	if len(posts) > 0 {
		b.WriteString("## 文章\n\n")
		for _, p := range posts {
			fmt.Fprintf(&b, "- [%s](%s): %s\n", p.Title, absoluteURL(c, site, p.URL()), truncateRunes(stripMarkdown(p.Summary(100)), 100))
		}
		b.WriteString("\n")
	}

	var questions []Question
	a.db.Where("status IN ?", []string{StatusOpen, StatusClosed}).
		Order("last_activity_at desc").Limit(50).Find(&questions)
	if len(questions) > 0 {
		b.WriteString("## 社区问答\n\n")
		for _, q := range questions {
			fmt.Fprintf(&b, "- [%s](%s): %d 个回答\n", q.Title, absoluteURL(c, site, q.URL()), q.AnswerCount)
		}
		b.WriteString("\n")
	}

	var pages []Post
	a.db.Where("type = ? AND status = ?", TypePage, StatusPublish).Find(&pages)
	if len(pages) > 0 {
		b.WriteString("## 页面\n\n")
		for _, p := range pages {
			fmt.Fprintf(&b, "- [%s](%s)\n", p.Title, absoluteURL(c, site, p.URL()))
		}
		b.WriteString("\n")
	}

	b.WriteString("## 其他\n\n")
	fmt.Fprintf(&b, "- [RSS](%s)\n", absoluteURL(c, site, "/feed.xml"))
	fmt.Fprintf(&b, "- [社区](%s)\n", absoluteURL(c, site, "/community"))

	writeCached(c, "text/markdown; charset=utf-8", []byte(b.String()))
}

// robotsTXT 放开内容抓取，同时挡掉后台、搜索和账户类页面。
func (a *App) robotsTXT(c *gin.Context) {
	site := a.SiteSettings()
	var b strings.Builder
	b.WriteString("User-agent: *\nAllow: /\n")
	if a.settingBool("seo_robots_admin", true) {
		for _, path := range []string{"/admin", "/search", "/unsubscribe", "/messages", "/notifications", "/install"} {
			fmt.Fprintf(&b, "Disallow: %s\n", path)
		}
	}
	fmt.Fprintf(&b, "Sitemap: %s\n", absoluteURL(c, site, "/sitemap.xml"))
	fmt.Fprintf(&b, "# LLM index: %s\n", absoluteURL(c, site, "/llms.txt"))
	writeCached(c, "text/plain; charset=utf-8", []byte(b.String()))
}

type sitemapURL struct {
	Loc     string `xml:"loc"`
	LastMod string `xml:"lastmod,omitempty"`
}

type sitemapSet struct {
	XMLName xml.Name     `xml:"urlset"`
	Xmlns   string       `xml:"xmlns,attr"`
	URLs    []sitemapURL `xml:"url"`
}

// sitemapXML 输出文章、页面、问题与聚合页；尊重 no_index 与后台开关。
func (a *App) sitemapXML(c *gin.Context) {
	if !a.settingBool("seo_sitemap_enabled", true) {
		c.Status(http.StatusNotFound)
		return
	}
	site := a.SiteSettings()
	set := sitemapSet{Xmlns: "http://www.sitemaps.org/schemas/sitemap/0.9"}
	var latest time.Time
	add := func(path string, mod time.Time) {
		if mod.After(latest) {
			latest = mod
		}
		set.URLs = append(set.URLs, sitemapURL{Loc: absoluteURL(c, site, path), LastMod: mod.Format("2006-01-02")})
	}

	var posts []Post
	a.db.Where("status = ? AND no_index = ?", StatusPublish, false).Order("updated_at desc").Find(&posts)
	for _, p := range posts {
		add(p.URL(), p.UpdatedAt)
	}
	var questions []Question
	a.db.Where("status IN ?", []string{StatusOpen, StatusClosed}).Find(&questions)
	for _, q := range questions {
		add(q.URL(), q.UpdatedAt)
	}

	if latest.IsZero() {
		latest = time.Now()
	}
	add("/", latest)
	add("/community", latest)
	if a.settingBool("seo_sitemap_taxonomies", true) {
		var categories []Category
		a.db.Order("name asc").Find(&categories)
		for _, cat := range categories {
			add(cat.URL(), latest)
		}
		var tags []Tag
		a.db.Order("name asc").Find(&tags)
		for _, tag := range tags {
			add(tag.URL(), latest)
		}
	}

	body, err := xml.MarshalIndent(set, "", "  ")
	if err != nil {
		c.String(http.StatusInternalServerError, "")
		return
	}
	writeCached(c, "application/xml; charset=utf-8", []byte(xml.Header+string(body)))
}
