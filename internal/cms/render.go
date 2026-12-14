package cms

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"html/template"
	"log"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
)

const (
	flashCookie = "cms_flash"
	csrfCookie  = "cms_csrf"
	csrfField   = "_csrf"
)

// Flash 是一次性提示消息。
type Flash struct {
	Kind    string `json:"kind"` // success | error | info
	Message string `json:"message"`
}

// loadTemplates 为每个页面单独构建模板集：布局 + 公共片段 + 页面。
// themeRoots 返回模板搜索路径：基础模板在前，当前主题目录在后（同名文件以后解析的为准）。
func (a *App) themeRoots() []string {
	roots := []string{"templates"}
	// 安装前没有数据库，按内置模板加载即可。
	if !a.Installed() || a.db == nil {
		return roots
	}
	theme := a.SiteSettings().Theme
	if theme == "" || theme == "default" {
		return roots
	}
	dir := filepath.Join("themes", theme, "templates")
	if info, err := os.Stat(dir); err == nil && info.IsDir() {
		roots = append(roots, dir)
	}
	return roots
}

// themeCSSPath 返回当前主题的额外样式文件，没有则返回空字符串。
func (a *App) themeCSSPath() string {
	theme := a.SiteSettings().Theme
	if theme == "" || theme == "default" {
		return ""
	}
	p := filepath.Join("themes", theme, "static", "theme.css")
	if info, err := os.Stat(p); err == nil && !info.IsDir() {
		return p
	}
	return ""
}

// themeCSSURL 返回主题额外样式的可访问地址，带内容指纹。
func (a *App) themeCSSURL() string {
	p := a.themeCSSPath()
	if p == "" {
		return ""
	}
	return "/theme.css?v=" + a.themeVersion(p)
}

// pickTemplateFile 在多个模板根目录里取最后存在的同名文件。
func pickTemplateFile(roots []string, group, name string) string {
	picked := ""
	for _, root := range roots {
		p := filepath.Join(root, group, name)
		if info, err := os.Stat(p); err == nil && !info.IsDir() {
			picked = p
		}
	}
	return picked
}

func (a *App) loadTemplates() error {
	roots := a.themeRoots()
	groups := []struct {
		name   string
		layout string
	}{
		{"admin", "layout.html"},
		{"front", "layout.html"},
		{"install", "layout.html"},
	}

	built := make(map[string]*template.Template)
	for _, g := range groups {
		pages := map[string]string{}
		for _, root := range roots {
			files, err := filepath.Glob(filepath.Join(root, g.name, "*.html"))
			if err != nil {
				return fmt.Errorf("查找模板失败: %w", err)
			}
			for _, f := range files {
				base := filepath.Base(f)
				if strings.HasPrefix(base, "_") || strings.HasPrefix(base, "layout") {
					continue
				}
				pages[base] = f
			}
		}
		if len(pages) == 0 {
			return fmt.Errorf("模板目录为空: %s", g.name)
		}

		var partials []string
		for _, root := range roots {
			p := filepath.Join(root, "partials.html")
			if info, err := os.Stat(p); err == nil && !info.IsDir() {
				partials = append(partials, p)
			}
		}

		for base, pageFile := range pages {
			layoutName := g.layout
			if base == "login.html" {
				layoutName = "layout_auth.html"
			}
			layoutFile := pickTemplateFile(roots, g.name, layoutName)
			if layoutFile == "" {
				return fmt.Errorf("缺少布局: %s/%s", g.name, layoutName)
			}
			tpl := template.New("layout").Funcs(a.templateFuncs())
			if len(partials) > 0 {
				if _, err := tpl.ParseFiles(partials...); err != nil {
					return fmt.Errorf("解析公共模板失败: %w", err)
				}
			}
			if _, err := tpl.ParseFiles(pageFile); err != nil {
				return fmt.Errorf("解析模板 %s 失败: %w", pageFile, err)
			}
			// 布局文件本身是页面骨架，直接解析进根模板 "layout"，避免执行空模板。
			raw, err := os.ReadFile(layoutFile)
			if err != nil {
				return fmt.Errorf("读取布局 %s 失败: %w", layoutFile, err)
			}
			if _, err := tpl.Parse(string(raw)); err != nil {
				return fmt.Errorf("解析布局 %s 失败: %w", layoutFile, err)
			}
			built[g.name+"/"+strings.TrimSuffix(base, ".html")] = tpl
		}
	}

	a.tplMu.Lock()
	a.templates = built
	a.tplMu.Unlock()
	return nil
}

func (a *App) templateFuncs() template.FuncMap {
	return template.FuncMap{
		// content 按文章自身格式渲染正文：Markdown 走 goldmark，HTML 走白名单清洗。
		"customHTML": func(source string) template.HTML {
			return template.HTML(sanitizeHTML(source))
		},
		"T": frontText,
		// thumbURL 给列表图片用缩略图地址，没有缩略图时回退原图。
		"thumbURL": a.thumbURL,
		"content": func(p Post) template.HTML {
			if p.Format == FormatHTML {
				return template.HTML(sanitizeHTML(p.Content))
			}
			var buf bytes.Buffer
			if err := a.md.Convert([]byte(p.Content), &buf); err != nil {
				log.Printf("Markdown 渲染失败: %v", err)
				return template.HTML(template.HTMLEscapeString(p.Content))
			}
			return template.HTML(HighlightCodeBlocks(buf.Bytes()))
		},
		"md": func(s string) template.HTML {
			var buf bytes.Buffer
			if err := a.md.Convert([]byte(s), &buf); err != nil {
				log.Printf("Markdown 渲染失败: %v", err)
				return template.HTML(template.HTMLEscapeString(s))
			}
			return template.HTML(HighlightCodeBlocks(buf.Bytes()))
		},
		"date": func(v any) string {
			switch t := v.(type) {
			case time.Time:
				if t.IsZero() {
					return ""
				}
				return t.Format("2006-01-02")
			case *time.Time:
				if t == nil {
					return ""
				}
				return t.Format("2006-01-02")
			}
			return ""
		},
		"datetime": func(v any) string {
			switch t := v.(type) {
			case time.Time:
				if t.IsZero() {
					return ""
				}
				return t.Format("2006-01-02 15:04")
			case *time.Time:
				if t == nil {
					return ""
				}
				return t.Format("2006-01-02 15:04")
			}
			return ""
		},
		"humanTime":  humanTime,
		"relTime":    humanTimeLang,
		"truncate":   truncateRunes,
		"initial":    initialRune,
		"menuActive": menuActive,
		"add":        func(a, b int) int { return a + b },
		"sub":        func(a, b int) int { return a - b },
		"roleName":   roleName,
		"roleTitle":  roleTitle,
		"statusName": statusName,
		"commentStatusName": func(s string) string {
			switch s {
			case StatusApproved:
				return "已批准"
			case StatusPending:
				return "待审核"
			case StatusSpam:
				return "垃圾"
			case StatusTrash:
				return "回收站"
			}
			return s
		},
		"formatBytes": formatBytes,
		"queryEscape": url.QueryEscape,
		"derefUint": func(p *uint) uint {
			if p == nil {
				return 0
			}
			return *p
		},
		"isActivePath": func(current, prefix string) bool {
			return current == prefix
		},
		"roleRank": roleRank,
		// 商城模板用：金额按「分」存，展示时格式化成 ¥1,299.00。
		"money":       formatMoney,
		"moneyInput":  formatMoneyInput,
		"orderStatus": orderStatusName,
		// 商品重量按克存，展示时格式化成 g / kg。
		"weight": formatWeight,
		// 设置里的金额以「分」存储，编辑表单按「元」回填。
		"centsInput": func(s string) string {
			v := parseCents(s)
			if v == 0 {
				return "0"
			}
			return formatMoneyInput(v)
		},
		// 支付网关中文名，后台订单详情与前台订单页共用。
		"payProviderName": payProviderName,
		"productKind": func(k string) string {
			if k == ProductVirtual {
				return "虚拟商品"
			}
			return "实物商品"
		},
	}
}

// render 先渲染到缓冲区，避免模板出错时只输出半截 HTML。
// HTML 带 ETag 但不允许共享缓存：评论表单里是每个会话独立的 CSRF token，
// 一旦被中间缓存复用就会出现「串号」提交。浏览器每次带 If-None-Match
// 回来校验，内容没变就只有 304，既省带宽也不会串数据。
func (a *App) render(c *gin.Context, status int, name string, data gin.H) {
	a.tplMu.RLock()
	tpl, ok := a.templates[name]
	a.tplMu.RUnlock()
	if !ok {
		c.String(http.StatusInternalServerError, "模板不存在: %s", name)
		return
	}
	var buf bytes.Buffer
	if err := tpl.ExecuteTemplate(&buf, "layout", data); err != nil {
		log.Printf("渲染模板 %s 失败: %v", name, err)
		c.String(http.StatusInternalServerError, "页面渲染失败")
		return
	}
	sum := sha256.Sum256(buf.Bytes())
	etag := `"` + hex.EncodeToString(sum[:8]) + `"`
	c.Header("ETag", etag)
	c.Header("Cache-Control", "no-cache")
	if etagMatch(c.GetHeader("If-None-Match"), etag) {
		c.Status(http.StatusNotModified)
		return
	}
	c.Data(status, "text/html; charset=utf-8", buf.Bytes())
}

// assetVersion 把 static 目录下所有文件的内容哈希成一个短版本号，
// 拼在静态资源地址后面。内容不变时地址不变，浏览器可以长期缓存。
func (a *App) assetVersion() string {
	a.assetOnce.Do(func() {
		h := sha256.New()
		_ = filepath.Walk("static", func(p string, info os.FileInfo, err error) error {
			if err != nil || info.IsDir() {
				return nil
			}
			raw, err := os.ReadFile(p)
			if err != nil {
				return nil
			}
			h.Write([]byte(filepath.ToSlash(p)))
			h.Write(raw)
			return nil
		})
		a.assetVer = hex.EncodeToString(h.Sum(nil))[:10]
	})
	return a.assetVer
}

// adminData 返回后台模板的基础数据。
func (a *App) adminData(c *gin.Context) gin.H {
	me := a.CurrentUser(c)
	var notifUnread int64
	if me != nil {
		a.db.Model(&Notification{}).Where("user_id = ? AND read = ?", me.ID, false).Count(&notifUnread)
	}
	return gin.H{
		"site":          a.SiteSettings(),
		"user":          me,
		"notifUnread":   notifUnread,
		"csrf":          a.csrf(c),
		"flash":         a.flash(c),
		"year":          time.Now().Year(),
		"active":        "",
		"title":         "",
		"asset_version": a.assetVersion(),
		"theme_css":     a.themeCSSURL(),
		"path":          c.Request.URL.Path,
		"lang":          langOf(c),
		"languages":     languages,
		"t":             uiDict(langOf(c)),
		// 顶栏全局搜索框回填用；非搜索页为空串。
		"q": "",
	}
}

// publicData 返回前台模板的基础数据。
func (a *App) publicData(c *gin.Context) gin.H {
	// 侧栏聚合数据走进程内缓存（30 秒，写操作会整体失效）。
	side := a.frontSidebarData()
	recent, popular, replies := side.Recent, side.Popular, side.Replies
	cats := side.Categories
	postTags := side.Tags

	var navItems []MenuItem
	a.db.Where("visible = ?", true).Order("sort_order asc, id asc").Find(&navItems)
	navTree := buildMenuTree(navItems)
	for _, node := range navTree {
		node.Open = menuActive(c.Request.URL.Path, node.URL)
		for _, child := range node.Children {
			if menuActive(c.Request.URL.Path, child.URL) {
				node.Open = true
			}
		}
	}

	var notifUnread, msgUnread int64
	if me := a.CurrentUser(c); me != nil {
		a.db.Model(&Notification{}).Where("user_id = ? AND read = ?", me.ID, false).Count(&notifUnread)
		a.db.Model(&Message{}).Where("recipient_id = ? AND read_at IS NULL", me.ID).Count(&msgUnread)
	}

	return gin.H{
		"site":           a.SiteSettings(),
		"user":           a.CurrentUser(c),
		"notifUnread":    notifUnread,
		"msgUnread":      msgUnread,
		"csrf":           a.csrf(c),
		"flash":          a.flash(c),
		"year":           time.Now().Year(),
		"active":         "",
		"title":          "",
		"path":           c.Request.URL.Path,
		"navItems":       navTree,
		"asset_version":  a.assetVersion(),
		"lang":           langOf(c),
		"languages":      languages,
		"theme_css":      a.themeCSSURL(),
		"navCategories":  cats,
		"postTags":       postTags,
		"slides":         a.heroSlides(),
		"announcements":  a.visibleAnnouncements(),
		"recentPosts":    recent,
		"popularPosts":   popular,
		"latestComments": replies,
		"frontStats": gin.H{
			"posts":      side.Posts,
			"views":      side.Views,
			"comments":   side.Comments,
			"categories": len(cats),
		},
	}
}

func (a *App) adminRender(c *gin.Context, status int, name string, data gin.H) {
	base := a.adminData(c)
	for k, v := range data {
		base[k] = v
	}
	a.render(c, status, name, base)
}

func (a *App) publicRender(c *gin.Context, status int, name string, data gin.H) {
	base := a.publicData(c)
	for k, v := range data {
		base[k] = v
	}
	// 按页面类型挑选右栏模块顺序（商城、社区各有自己的模块集合）。
	pageType := "home"
	switch {
	case strings.HasPrefix(name, "front/shop"), strings.HasPrefix(name, "front/cart"):
		pageType = "shop"
	case strings.HasPrefix(name, "front/community"):
		pageType = "community"
	}
	if p, ok := base["post"].(*Post); ok && p != nil {
		if p.Type == TypePage {
			pageType = "page"
		} else {
			pageType = "post"
		}
	} else if act, _ := base["active"].(string); act == "category" || act == "tag" || act == "search" {
		pageType = "archive"
	}
	if site, ok := base["site"].(SiteSettings); ok {
		base["sidebarModules"] = parseSidebarLayout(pageType, site.SidebarLayouts[pageType])
	}
	base["pageType"] = pageType
	// 模板名去掉 front/ 前缀后作为页面标识（home / single / community …），
	// 供前端 CSS 按页面定制（例如只在首页吸附右栏）。
	base["pageKey"] = strings.TrimPrefix(name, "front/")

	// 未显式提供 SEO 的页面（社区、登录等）回落到站点级默认值。
	if _, ok := base["seo"]; !ok {
		base["seo"] = a.seoSite(c, "", "")
	}
	a.render(c, status, name, base)
}

// SetFlash 写入一次性提示，通常随后重定向。
func (a *App) SetFlash(c *gin.Context, kind, message string) {
	raw, err := json.Marshal(Flash{Kind: kind, Message: message})
	if err != nil {
		return
	}
	http.SetCookie(c.Writer, &http.Cookie{
		Name:     flashCookie,
		Value:    base64.RawURLEncoding.EncodeToString(raw),
		Path:     "/",
		MaxAge:   60,
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		Secure:   requestSecure(c),
	})
}

func (a *App) consumeFlash(c *gin.Context) *Flash {
	value, err := c.Cookie(flashCookie)
	if err != nil || value == "" {
		return nil
	}
	http.SetCookie(c.Writer, &http.Cookie{Name: flashCookie, Value: "", Path: "/", MaxAge: -1, HttpOnly: true})
	raw, err := base64.RawURLEncoding.DecodeString(value)
	if err != nil {
		return nil
	}
	var f Flash
	if err := json.Unmarshal(raw, &f); err != nil {
		return nil
	}
	return &f
}

func (a *App) flash(c *gin.Context) *Flash {
	v, ok := c.Get("cms_flash")
	if !ok {
		return nil
	}
	f, _ := v.(*Flash)
	return f
}

// flashMiddleware 在请求开始时消费掉上一条提示。
func (a *App) flashMiddleware() gin.HandlerFunc {
	return func(c *gin.Context) {
		if f := a.consumeFlash(c); f != nil {
			c.Set("cms_flash", f)
		}
		c.Next()
	}
}

// requestSecure 判断当前请求是否走 HTTPS：直连 TLS，或反向代理声明了
// X-Forwarded-Proto: https。放在 Nginx 后面时后者才让 Cookie 带上 Secure。
func requestSecure(c *gin.Context) bool {
	if c.Request.TLS != nil {
		return true
	}
	proto := strings.TrimSpace(c.GetHeader("X-Forwarded-Proto"))
	if i := strings.IndexByte(proto, ','); i >= 0 {
		proto = proto[:i]
	}
	return strings.EqualFold(strings.TrimSpace(proto), "https")
}

// csrfMiddleware 采用 double-submit cookie：Cookie 与表单值必须一致。
// 支付网关的异步通知来自外部服务器，没有本站 Cookie，靠签名校验，跳过 CSRF。
func (a *App) csrfMiddleware() gin.HandlerFunc {
	return func(c *gin.Context) {
		if strings.HasPrefix(c.Request.URL.Path, "/pay/notify/") {
			c.Next()
			return
		}
		token, err := c.Cookie(csrfCookie)
		if err != nil || len(token) < 32 {
			token = randomHex(16)
			http.SetCookie(c.Writer, &http.Cookie{
				Name:     csrfCookie,
				Value:    token,
				Path:     "/",
				MaxAge:   7 * 24 * 3600,
				HttpOnly: true,
				SameSite: http.SameSiteLaxMode,
				Secure:   requestSecure(c),
			})
		}
		c.Set("cms_csrf", token)

		switch c.Request.Method {
		case http.MethodPost, http.MethodPut, http.MethodPatch, http.MethodDelete:
			sent := c.PostForm(csrfField)
			if sent == "" {
				sent = c.GetHeader("X-CSRF-Token")
			}
			if sent == "" || sent != token {
				c.AbortWithStatusJSON(http.StatusForbidden, gin.H{"error": "CSRF 校验失败，请刷新页面后重试"})
				return
			}
		}
		c.Next()
	}
}

// csrf 返回隐藏域 HTML，模板里直接写 {{.csrf}} 即可。
func (a *App) csrf(c *gin.Context) template.HTML {
	token := ""
	if v, ok := c.Get("cms_csrf"); ok {
		if s, ok := v.(string); ok {
			token = s
		}
	}
	return template.HTML(`<input type="hidden" name="` + csrfField + `" value="` + template.HTMLEscapeString(token) + `">`)
}

// Paginator 保存分页状态并生成链接。
type Paginator struct {
	Page       int
	PerPage    int
	Total      int
	TotalPages int
	Base       string
}

func (p Paginator) HasPrev() bool { return p.Page > 1 }
func (p Paginator) HasNext() bool { return p.Page < p.TotalPages }
func (p Paginator) PrevURL() string {
	if !p.HasPrev() {
		return "#"
	}
	return p.URL(p.Page - 1)
}
func (p Paginator) NextURL() string {
	if !p.HasNext() {
		return "#"
	}
	return p.URL(p.Page + 1)
}
func (p Paginator) URL(n int) string {
	if n < 1 {
		n = 1
	}
	sep := "?"
	if strings.Contains(p.Base, "?") {
		sep = "&"
	}
	return fmt.Sprintf("%s%spage=%d", p.Base, sep, n)
}

// Pages 生成页码序列，0 表示省略号。
func (p Paginator) Pages() []int {
	tp := p.TotalPages
	if tp <= 1 {
		return nil
	}
	cur := p.Page
	out := []int{1}
	add := func(n int) {
		if n < 1 || n > tp {
			return
		}
		if len(out) > 0 && out[len(out)-1] == n {
			return
		}
		out = append(out, n)
	}
	if cur > 3 {
		out = append(out, 0)
	}
	for i := cur - 1; i <= cur+1; i++ {
		add(i)
	}
	if cur < tp-2 {
		out = append(out, 0)
	}
	add(tp)
	return out
}

// paginate 根据当前请求构造分页器（自动剔除 page 参数）。
func (a *App) paginate(c *gin.Context, page, perPage, total int) Paginator {
	if perPage < 1 {
		perPage = 10
	}
	if page < 1 {
		page = 1
	}
	totalPages := (total + perPage - 1) / perPage
	if totalPages < 1 {
		totalPages = 1
	}
	if page > totalPages {
		page = totalPages
	}
	q := c.Request.URL.Query()
	q.Del("page")
	base := c.Request.URL.Path
	if enc := q.Encode(); enc != "" {
		base += "?" + enc
	}
	return Paginator{Page: page, PerPage: perPage, Total: total, TotalPages: totalPages, Base: base}
}

func atoiDefault(s string, def int) int {
	n, err := strconv.Atoi(strings.TrimSpace(s))
	if err != nil {
		return def
	}
	return n
}

func roleName(role string) string {
	switch role {
	case RoleAdmin:
		return "管理员"
	case RoleEditor:
		return "编辑"
	case RoleAuthor:
		return "作者"
	}
	return role
}

func statusName(status string) string {
	switch status {
	case StatusPublish:
		return "已发布"
	case StatusDraft:
		return "草稿"
	case StatusScheduled:
		return "定时发布"
	case StatusTrash:
		return "回收站"
	}
	return status
}

func humanTime(t time.Time) string {
	if t.IsZero() {
		return ""
	}
	d := time.Since(t)
	switch {
	case d < time.Minute:
		return "刚刚"
	case d < time.Hour:
		return fmt.Sprintf("%d 分钟前", int(d.Minutes()))
	case d < 24*time.Hour:
		return fmt.Sprintf("%d 小时前", int(d.Hours()))
	case d < 30*24*time.Hour:
		return fmt.Sprintf("%d 天前", int(d.Hours()/24))
	}
	return t.Format("2006-01-02")
}

func formatBytes(n int64) string {
	const unit = 1024
	if n < unit {
		return fmt.Sprintf("%d B", n)
	}
	div, exp := int64(unit), 0
	for v := n / unit; v >= unit; v /= unit {
		div *= unit
		exp++
	}
	return fmt.Sprintf("%.1f %cB", float64(n)/float64(div), "KMGT"[exp])
}

func truncateRunes(s string, n int) string {
	s = strings.TrimSpace(s)
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n]) + "…"
}

// initialRune 取首个字符，用于没有封面图时的占位块。
func initialRune(s string) string {
	s = strings.TrimSpace(s)
	if s == "" {
		return "·"
	}
	r := []rune(s)
	return strings.ToUpper(string(r[0]))
}

// menuActive 判断当前请求路径是否命中菜单项链接。
func menuActive(current, target string) bool {
	if target == "" {
		return false
	}
	if u, err := url.Parse(target); err == nil && u.Path != "" {
		target = u.Path
	}
	current = strings.TrimRight(current, "/")
	target = strings.TrimRight(target, "/")
	if current == "" {
		current = "/"
	}
	if target == "" {
		target = "/"
	}
	return current == target
}
