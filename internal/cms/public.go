package cms

import (
	"encoding/xml"
	"html/template"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

type categoryLink struct {
	Category
	Count int64
}

func (a *App) categoriesWithCounts() []categoryLink {
	var cats []Category
	a.db.Order("name asc").Find(&cats)

	type row struct {
		CategoryID uint
		Cnt        int64
	}
	var rows []row
	a.db.Model(&Post{}).Select("category_id, count(*) as cnt").
		Where("category_id IS NOT NULL AND status = ?", StatusPublish).
		Group("category_id").Scan(&rows)
	counts := make(map[uint]int64, len(rows))
	for _, r := range rows {
		counts[r.CategoryID] = r.Cnt
	}

	out := make([]categoryLink, 0, len(cats))
	for _, c := range cats {
		out = append(out, categoryLink{Category: c, Count: counts[c.ID]})
	}
	return out
}

// PostCard 是列表卡片所需的数据：文章本体加上审核通过的评论数。
type PostCard struct {
	Post
	CommentCount int64
	Lang         string
	Hit          template.HTML // 搜索结果里的命中摘要，为空时模板退回 Summary
}

// buildCards 为一批文章补上评论数，避免模板里逐篇查询。
func (a *App) buildCards(c *gin.Context, posts []Post) []PostCard {
	lang := langOf(c)
	out := make([]PostCard, 0, len(posts))
	if len(posts) == 0 {
		return out
	}

	ids := make([]uint, 0, len(posts))
	for _, p := range posts {
		ids = append(ids, p.ID)
	}

	type row struct {
		PostID uint
		Cnt    int64
	}
	var rows []row
	a.db.Model(&Comment{}).Select("post_id, count(*) as cnt").
		Where("post_id IN ? AND status = ?", ids, StatusApproved).
		Group("post_id").Scan(&rows)

	counts := make(map[uint]int64, len(rows))
	for _, r := range rows {
		counts[r.PostID] = r.Cnt
	}

	for _, p := range posts {
		out = append(out, PostCard{Post: p, CommentCount: counts[p.ID], Lang: lang})
	}
	return out
}

func (a *App) publicHome(c *gin.Context) {
	site := a.SiteSettings()
	perPage := site.PostsPerPage
	if perPage < 1 || perPage > 50 {
		perPage = 10
	}

	sortKey := c.Query("sort")
	order := "published_at desc, id desc"
	if sortKey == "hot" {
		order = "views desc, published_at desc"
	}

	var total int64
	a.db.Model(&Post{}).Where("type = ? AND status = ?", TypePost, StatusPublish).Count(&total)
	pager := a.paginate(c, atoiDefault(c.Query("page"), 1), perPage, int(total))

	var posts []Post
	a.db.Preload("Author").Preload("Category").Preload("Tags").
		Where("type = ? AND status = ?", TypePost, StatusPublish).
		Order(order).
		Limit(perPage).Offset((pager.Page - 1) * perPage).
		Find(&posts)

	a.publicRender(c, http.StatusOK, "front/home", gin.H{
		"title":      "",
		"seo":        a.seoSite(c, "", ""),
		"active":     "home",
		"posts":      posts,
		"jsonLD":     siteJSONLD(site),
		"cards":      a.buildCards(c, posts),
		"pagination": pager,
		"categories": a.categoriesWithCounts(),
		"sort":       sortKey,
		"total":      total,
	})
}

func (a *App) publicPost(c *gin.Context) {
	slug := c.Param("slug")
	var p Post
	err := a.db.Preload("Author").Preload("Category").Preload("Tags").
		Where("slug = ? AND type = ?", slug, TypePost).First(&p).Error
	if err != nil || p.Status != StatusPublish {
		a.publicNotFound(c)
		return
	}

	// 浏览数在内存里批量累计，避免每次 GET 都抢一次写锁；页面显示含未落库的增量。
	p.Views += int64(a.recordView(p.ID))

	var comments []Comment
	a.db.Preload("User").
		Where("post_id = ? AND status = ?", p.ID, StatusApproved).
		Order("created_at asc").Find(&comments)

	var related = a.relatedPosts(&p, 3)

	prev, next := a.adjacentPosts(&p)

	a.publicRender(c, http.StatusOK, "front/single", gin.H{
		"title":        p.Title,
		"seo":          a.seoForPost(c, &p),
		"active":       "home",
		"post":         &p,
		"prev":         prev,
		"next":         next,
		"comments":     comments,
		"commentCount": len(comments),
		"jsonLD":       a.jsonLDScript(postJSONLD(p, a.SiteSettings())),
		"related":      related,
		"commentURL":   p.URL() + "#comments",
	})
}

// adjacentPosts 取同一站点里按发布时间相邻的两篇文章：prev 更早、next 更新。
// 发布时间相同按 id 排序，保证翻页顺序稳定。
func (a *App) adjacentPosts(p *Post) (prev, next *Post) {
	if p.PublishedAt == nil {
		return nil, nil
	}
	var older, newer Post
	olderQ := a.db.Where("type = ? AND status = ? AND (published_at < ? OR (published_at = ? AND id < ?))",
		TypePost, StatusPublish, p.PublishedAt, p.PublishedAt, p.ID).
		Order("published_at desc, id desc")
	if err := olderQ.First(&older).Error; err == nil {
		prev = &older
	}
	newerQ := a.db.Where("type = ? AND status = ? AND (published_at > ? OR (published_at = ? AND id > ?))",
		TypePost, StatusPublish, p.PublishedAt, p.PublishedAt, p.ID).
		Order("published_at asc, id asc")
	if err := newerQ.First(&newer).Error; err == nil {
		next = &newer
	}
	return prev, next
}

// relatedPosts 按「同分类 → 同标签 → 最新」的顺序补满候选，
// 未分类或同分类文章太少时，相关阅读不会整块空掉。
func (a *App) relatedPosts(p *Post, limit int) []Post {
	out := make([]Post, 0, limit)
	if limit <= 0 {
		return out
	}
	seen := map[uint]struct{}{p.ID: {}}
	base := func() *gorm.DB {
		return a.db.Preload("Category").
			Where("type = ? AND status = ?", TypePost, StatusPublish)
	}
	take := func(posts []Post) {
		for _, item := range posts {
			if len(out) >= limit {
				return
			}
			if _, ok := seen[item.ID]; ok {
				continue
			}
			seen[item.ID] = struct{}{}
			out = append(out, item)
		}
	}

	if p.CategoryID != nil {
		var same []Post
		base().Where("category_id = ? AND id <> ?", *p.CategoryID, p.ID).
			Order("published_at desc, id desc").Limit(limit).Find(&same)
		take(same)
	}

	if len(out) < limit && len(p.Tags) > 0 {
		tagIDs := make([]uint, 0, len(p.Tags))
		for _, t := range p.Tags {
			tagIDs = append(tagIDs, t.ID)
		}
		var tagged []Post
		base().Where("id IN (SELECT post_id FROM post_tags WHERE tag_id IN ?) AND id <> ?", tagIDs, p.ID).
			Order("published_at desc, id desc").Limit(limit).Find(&tagged)
		take(tagged)
	}

	if len(out) < limit {
		var recent []Post
		base().Where("id <> ?", p.ID).
			Order("published_at desc, id desc").Limit(limit).Find(&recent)
		take(recent)
	}
	return out
}

// publicPageLegacy 兼容旧的 /page/:slug 链接，永久跳转到根路径下的新地址。
func (a *App) publicPageLegacy(c *gin.Context) {
	var p Post
	err := a.db.Where("slug = ? AND type = ?", c.Param("slug"), TypePage).First(&p).Error
	if err != nil || p.Status != StatusPublish {
		a.publicNotFound(c)
		return
	}
	c.Redirect(http.StatusMovedPermanently, p.URL())
}

// renderPageBySlug 按 slug 渲染独立页面，命中返回 true。
func (a *App) renderPageBySlug(c *gin.Context, slug string) bool {
	var p Post
	err := a.db.Preload("Author").Where("slug = ? AND type = ?", slug, TypePage).First(&p).Error
	if err != nil || p.Status != StatusPublish {
		return false
	}

	// 浏览数在内存里批量累计，避免每次 GET 都抢一次写锁；页面显示含未落库的增量。
	p.Views += int64(a.recordView(p.ID))
	a.publicRender(c, http.StatusOK, "front/page", gin.H{
		"title":  p.Title,
		"seo":    a.seoForPost(c, &p),
		"active": "page",
		"post":   &p,
	})
	return true
}

func (a *App) publicCategory(c *gin.Context) {
	slug := c.Param("slug")
	var cat Category
	if err := a.db.Where("slug = ?", slug).First(&cat).Error; err != nil {
		a.publicNotFound(c)
		return
	}
	a.renderArchive(c, archiveQuery{
		title:       cat.Name,
		description: cat.Description,
		active:      "category",
		where:       "type = ? AND status = ? AND category_id = ?",
		args:        []any{TypePost, StatusPublish, cat.ID},
		baseURL:     cat.URL(),
	})
}

func (a *App) publicTag(c *gin.Context) {
	slug := c.Param("slug")
	var tag Tag
	if err := a.db.Where("slug = ?", slug).First(&tag).Error; err != nil {
		a.publicNotFound(c)
		return
	}
	a.renderArchive(c, archiveQuery{
		title:   "#" + tag.Name,
		active:  "tag",
		join:    "JOIN post_tags pt ON pt.post_id = posts.id",
		where:   "posts.type = ? AND posts.status = ? AND pt.tag_id = ?",
		args:    []any{TypePost, StatusPublish, tag.ID},
		baseURL: tag.URL(),
	})
}

// likeEscapeChar 是 LIKE 条件统一使用的转义字符。这里不用反斜杠：MySQL 默认把
// 字符串字面量里的反斜杠当转义符，`ESCAPE '\'` 在 MySQL 上会直接报语法错误，
// 而 SQLite / PostgreSQL 又只认单个反斜杠字面量；用 `!` 可以让三套数据库共用
// 同一份 SQL。
const likeEscapeChar = "!"

// escapeLike 转义 LIKE 通配符，避免用户输入 % _ ! 干扰匹配。
func escapeLike(q string) string {
	return strings.NewReplacer("!", "!!", "%", "!%", "_", "!_").Replace(q)
}

// likePattern 返回包含匹配模式：%q%。
func likePattern(q string) string {
	return "%" + escapeLike(q) + "%"
}

// likeAny 生成对多列做包含匹配的 OR 条件，统一沿用 likeEscapeChar 转义。
func likeAny(cols ...string) string {
	parts := make([]string, 0, len(cols))
	for _, col := range cols {
		parts = append(parts, col+" LIKE ? ESCAPE '"+likeEscapeChar+"'")
	}
	return "(" + strings.Join(parts, " OR ") + ")"
}

func (a *App) publicSearch(c *gin.Context) {
	q := strings.TrimSpace(c.Query("q"))
	if q == "" {
		a.publicRender(c, http.StatusOK, "front/search", gin.H{
			"title":  "搜索",
			"active": "search",
			"query":  "",
		})
		return
	}
	if len(q) > 64 {
		q = truncateRunes(q, 64)
	}
	like := likePattern(q)
	where := "type = ? AND status = ? AND " + likeAny("title", "content")
	args := []any{TypePost, StatusPublish, like, like}
	// 外部搜索（Meilisearch）优先：命中 id 仍回数据库按 type/status/分类二次过滤，
	// 这样下架、草稿或索引残留文档都不会泄露到前台；不可用时回退内置 FTS/LIKE。
	if ids, ok := a.meiliPostSearchIDs(c.Request.Context(), q); ok {
		if len(ids) == 0 {
			where = "1 = 0"
			args = nil
		} else {
			where = "type = ? AND status = ? AND id IN ?"
			args = []any{TypePost, StatusPublish, ids}
		}
	} else if cond, phrase, ok := a.ftsMatchCondition(postFTS, q); ok {
		where = "type = ? AND status = ? AND " + cond
		args = []any{TypePost, StatusPublish, phrase}
	}

	// 分类筛选：只收窄命中结果，分页链接要跟着带上。
	listWhere, listArgs := where, args
	var activeCat *Category
	if slug := strings.TrimSpace(c.Query("cat")); slug != "" {
		var cat Category
		if err := a.db.Where("slug = ?", slug).First(&cat).Error; err == nil {
			activeCat = &cat
			listWhere += " AND category_id = ?"
			listArgs = append(append([]any{}, args...), cat.ID)
		}
	}

	base := url.Values{"q": {q}}
	if activeCat != nil {
		base.Set("cat", activeCat.Slug)
	}
	a.renderArchive(c, archiveQuery{
		title:      "搜索：" + q,
		query:      q,
		active:     "search",
		noindex:    true,
		where:      listWhere,
		args:       listArgs,
		baseURL:    "/search?" + base.Encode(),
		searchBase: "/search?q=" + url.QueryEscape(q),
		cat:        catSlugOf(activeCat),
		facets:     a.searchFacets(q, where, args, activeCat),
	})
}

// searchFacets 统计命中结果落在哪些分类里，供搜索结果页的筛选条使用。
func (a *App) searchFacets(q, where string, args []any, active *Category) []searchFacet {
	type row struct {
		CategoryID uint
		Cnt        int64
	}
	var rows []row
	a.db.Model(&Post{}).Select("category_id, count(*) as cnt").
		Where(where, args...).Where("category_id IS NOT NULL").
		Group("category_id").Order("cnt desc").Scan(&rows)
	if len(rows) == 0 {
		if active == nil {
			return nil
		}
		return []searchFacet{{
			Name:   active.Name,
			URL:    "/search?" + url.Values{"q": {q}, "cat": {active.Slug}}.Encode(),
			Active: true,
		}}
	}

	ids := make([]uint, 0, len(rows))
	for _, r := range rows {
		ids = append(ids, r.CategoryID)
	}
	var cats []Category
	a.db.Where("id IN ?", ids).Find(&cats)
	byID := make(map[uint]Category, len(cats))
	for _, c := range cats {
		byID[c.ID] = c
	}

	out := make([]searchFacet, 0, len(rows))
	foundActive := false
	for _, r := range rows {
		cat, ok := byID[r.CategoryID]
		if !ok {
			continue
		}
		if active != nil && active.ID == cat.ID {
			foundActive = true
		}
		out = append(out, searchFacet{
			Name:   cat.Name,
			Count:  r.Cnt,
			URL:    "/search?" + url.Values{"q": {q}, "cat": {cat.Slug}}.Encode(),
			Active: active != nil && active.ID == cat.ID,
		})
	}
	// 选中的分类一条都没命中时也要留在筛选条里，否则用户看不出当前筛了什么。
	if active != nil && !foundActive {
		out = append([]searchFacet{{
			Name:   active.Name,
			URL:    "/search?" + url.Values{"q": {q}, "cat": {active.Slug}}.Encode(),
			Active: true,
		}}, out...)
	}
	return out
}

type searchFacet struct {
	Name   string
	URL    string
	Count  int64
	Active bool
}

func catSlugOf(c *Category) string {
	if c == nil {
		return ""
	}
	return c.Slug
}

type archiveQuery struct {
	title       string
	description string
	query       string
	active      string
	join        string
	where       string
	args        []any
	baseURL     string
	noindex     bool
	searchBase  string
	cat         string
	facets      []searchFacet
}

func (a *App) renderArchive(c *gin.Context, q archiveQuery) {
	site := a.SiteSettings()
	perPage := site.PostsPerPage
	if perPage < 1 || perPage > 50 {
		perPage = 10
	}

	base := func() *gorm.DB {
		db := a.db.Model(&Post{})
		if q.join != "" {
			db = db.Joins(q.join)
		}
		return db.Where(q.where, q.args...)
	}

	var total int64
	if err := base().Count(&total).Error; err != nil {
		a.adminRender(c, http.StatusInternalServerError, "admin/error", gin.H{"title": "出错了", "message": err.Error()})
		return
	}
	pager := a.paginate(c, atoiDefault(c.Query("page"), 1), perPage, int(total))

	var posts []Post
	base().Preload("Author").Preload("Category").Preload("Tags").
		Order("published_at desc, id desc").
		Limit(perPage).Offset((pager.Page - 1) * perPage).
		Find(&posts)

	seo := a.seoSite(c, q.title, q.description)
	seo.NoIndex = q.noindex
	cards := a.buildCards(c, posts)
	if q.query != "" {
		for i := range cards {
			cards[i].Hit = searchSnippet(cards[i].Post, q.query)
		}
	}
	a.publicRender(c, http.StatusOK, "front/archive", gin.H{
		"seo":         seo,
		"title":       q.title,
		"description": q.description,
		"query":       q.query,
		"active":      q.active,
		"posts":       posts,
		"cards":       cards,
		"pagination":  pager,
		"categories":  a.categoriesWithCounts(),
		"searchBase":  q.searchBase,
		"cat":         q.cat,
		"facets":      q.facets,
		"total":       total,
	})
}

func (a *App) publicComment(c *gin.Context) {
	// 蜜罐字段：正常用户看不到，机器人往往会填。
	if strings.TrimSpace(c.PostForm("website")) != "" {
		c.Redirect(http.StatusFound, "/")
		return
	}

	postID := parseUint(c.PostForm("post_id"))
	var p Post
	if err := a.db.First(&p, postID).Error; err != nil {
		a.SetFlash(c, "error", "文章不存在")
		c.Redirect(http.StatusFound, "/")
		return
	}
	redirectTo := p.URL() + "#comments"

	site := a.SiteSettings()
	if !site.CommentsEnabled || p.CommentStatus != "open" || p.Status != StatusPublish {
		a.SetFlash(c, "error", "该内容已关闭评论")
		c.Redirect(http.StatusFound, redirectTo)
		return
	}

	name := strings.TrimSpace(c.PostForm("author"))
	email := strings.TrimSpace(c.PostForm("email"))
	content := strings.TrimSpace(c.PostForm("content"))

	// 登录用户直接使用账号资料，评论会带上头像与身份标识。
	var commentUser *User
	if u := a.CurrentUser(c); u != nil {
		commentUser = u
		name = u.Name()
		email = u.Email
	}

	if name == "" || content == "" {
		a.SetFlash(c, "error", "昵称和评论内容不能为空")
		c.Redirect(http.StatusFound, redirectTo)
		return
	}
	if email != "" && !strings.Contains(email, "@") {
		a.SetFlash(c, "error", "邮箱格式不正确")
		c.Redirect(http.StatusFound, redirectTo)
		return
	}
	if len([]rune(content)) > 3000 {
		a.SetFlash(c, "error", "评论内容过长")
		c.Redirect(http.StatusFound, redirectTo)
		return
	}

	status := StatusApproved
	if site.CommentModeration {
		status = StatusPending
	}
	// 链接过多的评论一律先进入待审核。
	if strings.Count(strings.ToLower(content), "http") > 2 && status == StatusApproved {
		status = StatusPending
	}

	cm := Comment{
		PostID:      p.ID,
		AuthorName:  name,
		AuthorEmail: email,
		AuthorURL:   strings.TrimSpace(c.PostForm("url")),
		Content:     content,
		Status:      status,
		IP:          c.ClientIP(),
		UserAgent:   truncateRunes(c.Request.UserAgent(), 250),
	}
	if commentUser != nil {
		uid := commentUser.ID
		cm.UserID = &uid
	}
	if err := a.db.Create(&cm).Error; err != nil {
		a.SetFlash(c, "error", "评论提交失败，请稍后重试")
		c.Redirect(http.StatusFound, redirectTo)
		return
	}

	if status == StatusPending {
		a.SetFlash(c, "success", "评论已提交，等待审核后显示。")
	} else {
		a.SetFlash(c, "success", "评论已发布。")
		link := p.URL() + "#comments"
		var actorID uint
		if commentUser != nil {
			actorID = commentUser.ID
		}
		a.notify(p.AuthorID, actorID, "comment", "「"+p.Title+"」有新的评论", content, link)
		if commentUser != nil {
			a.notifyMentions(commentUser, content, p.Title, link)
		}
	}
	c.Redirect(http.StatusFound, redirectTo)
}

func (a *App) publicNotFound(c *gin.Context) {
	seo := a.seoSite(c, "页面不存在", "")
	seo.NoIndex = true
	a.publicRender(c, http.StatusNotFound, "front/404", gin.H{
		"seo":    seo,
		"title":  "页面不存在",
		"active": "",
	})
}

// RSS 2.0 输出。
type rssFeed struct {
	XMLName xml.Name   `xml:"rss"`
	Version string     `xml:"version,attr"`
	Channel rssChannel `xml:"channel"`
}

type rssChannel struct {
	Title       string    `xml:"title"`
	Link        string    `xml:"link"`
	Description string    `xml:"description"`
	Language    string    `xml:"language"`
	LastBuild   string    `xml:"lastBuildDate"`
	Items       []rssItem `xml:"item"`
}

type rssItem struct {
	Title       string `xml:"title"`
	Link        string `xml:"link"`
	GUID        string `xml:"guid"`
	Description string `xml:"description"`
	PubDate     string `xml:"pubDate"`
}

func (a *App) publicFeed(c *gin.Context) {
	site := a.SiteSettings()
	scheme := "http"
	if c.Request.TLS != nil {
		scheme = "https"
	}
	host := scheme + "://" + c.Request.Host
	base := site.URL
	if base == "" {
		base = host
	}

	limit := a.settingInt("seo_rss_items", 20)
	if limit < 1 || limit > 200 {
		limit = 20
	}
	lang := strings.TrimSpace(a.setting("seo_rss_language", "zh-CN"))
	if lang == "" {
		lang = "zh-CN"
	}

	var posts []Post
	a.db.Where("type = ? AND status = ?", TypePost, StatusPublish).
		Order("published_at desc").Limit(limit).Find(&posts)

	feed := rssFeed{
		Version: "2.0",
		Channel: rssChannel{
			Title:       site.Title,
			Link:        base,
			Description: site.Description,
			Language:    lang,
			LastBuild:   time.Now().Format(time.RFC1123Z),
			Items:       make([]rssItem, 0, len(posts)),
		},
	}
	for _, p := range posts {
		pub := ""
		if p.PublishedAt != nil {
			pub = p.PublishedAt.Format(time.RFC1123Z)
		}
		feed.Channel.Items = append(feed.Channel.Items, rssItem{
			Title:       p.Title,
			Link:        base + p.URL(),
			GUID:        base + p.URL(),
			Description: p.Summary(160),
			PubDate:     pub,
		})
	}
	c.Header("Content-Type", "application/rss+xml; charset=utf-8")
	c.Header("Cache-Control", "public, max-age=600")
	c.XML(http.StatusOK, feed)
}
