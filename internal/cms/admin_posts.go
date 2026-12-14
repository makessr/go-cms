package cms

import (
	"fmt"
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

// allCategories 返回按名称排序的全部分类。
func (a *App) allCategories() []Category {
	var cats []Category
	a.db.Order("name asc").Find(&cats)
	return cats
}

func (a *App) adminPostsList(c *gin.Context) {
	typ := c.DefaultQuery("type", TypePost)
	if typ != TypePost && typ != TypePage {
		typ = TypePost
	}
	status := c.DefaultQuery("status", "all")
	search := strings.TrimSpace(c.Query("s"))
	const perPage = 20

	base := func() *gorm.DB {
		q := a.db.Model(&Post{}).Where("type = ?", typ)
		if status != "" && status != "all" {
			q = q.Where("status = ?", status)
		}
		if search != "" {
			if cond, phrase, ok := a.ftsMatchCondition(postFTS, search); ok {
				q = q.Where(cond, phrase)
			} else {
				like := "%" + escapeLike(search) + "%"
				q = q.Where("(title LIKE ? ESCAPE '\\' OR content LIKE ? ESCAPE '\\')", like, like)
			}
		}
		return q
	}

	var total int64
	if err := base().Count(&total).Error; err != nil {
		a.adminRender(c, http.StatusInternalServerError, "admin/error", gin.H{"title": "出错了", "message": err.Error()})
		return
	}
	pager := a.paginate(c, atoiDefault(c.Query("page"), 1), perPage, int(total))

	var posts []Post
	if err := base().
		Preload("Author").Preload("Category").
		Order("updated_at desc").
		Limit(perPage).Offset((pager.Page - 1) * perPage).
		Find(&posts).Error; err != nil {
		a.adminRender(c, http.StatusInternalServerError, "admin/error", gin.H{"title": "出错了", "message": err.Error()})
		return
	}

	type statusCount struct {
		Status string
		Cnt    int64
	}
	var rows []statusCount
	a.db.Model(&Post{}).Select("status, count(*) as cnt").Where("type = ?", typ).Group("status").Scan(&rows)
	counts := map[string]int64{"all": 0}
	for _, r := range rows {
		counts[r.Status] = r.Cnt
		counts["all"] += r.Cnt
	}

	active := "posts"
	title := "文章"
	if typ == TypePage {
		active = "pages"
		title = "页面"
	}
	a.adminRender(c, http.StatusOK, "admin/posts", gin.H{
		"title":      title,
		"active":     active,
		"posts":      posts,
		"pagination": pager,
		"counts":     counts,
		"status":     status,
		"search":     search,
		"postType":   typ,
	})
}

func (a *App) adminPostNew(c *gin.Context) {
	typ := c.DefaultQuery("type", TypePost)
	if typ != TypePage {
		typ = TypePost
	}
	user := a.CurrentUser(c)
	p := &Post{Type: typ, Status: StatusDraft, CommentStatus: "open", AuthorID: user.ID}
	a.renderPostForm(c, http.StatusOK, p, true, "")
}

func (a *App) adminPostEdit(c *gin.Context) {
	id := parseUint(c.Param("id"))
	var p Post
	if err := a.db.Preload("Tags").Preload("Category").First(&p, id).Error; err != nil {
		a.SetFlash(c, "error", "内容不存在或已被删除")
		c.Redirect(http.StatusFound, "/admin/posts")
		return
	}
	if !a.canEditPost(a.CurrentUser(c), &p) {
		a.adminRender(c, http.StatusForbidden, "admin/forbidden", gin.H{"title": "没有权限"})
		return
	}
	a.renderPostForm(c, http.StatusOK, &p, false, "")
}

func (a *App) renderPostForm(c *gin.Context, status int, p *Post, isNew bool, errMsg string) {
	cats := a.allCategories()
	tagNames := make([]string, 0, len(p.Tags))
	for _, t := range p.Tags {
		tagNames = append(tagNames, t.Name)
	}

	var draft AutosaveDraft
	if !isNew && p.ID != 0 {
		a.db.Where("post_id = ?", p.ID).First(&draft)
	}

	active := "posts"
	title := "编辑文章"
	if p.Type == TypePage {
		active = "pages"
		title = "编辑页面"
	}
	if isNew {
		if p.Type == TypePage {
			title = "新建页面"
		} else {
			title = "写文章"
		}
	}

	a.adminRender(c, status, "admin/post_form", gin.H{
		"title":       title,
		"active":      active,
		"post":        p,
		"isNew":       isNew,
		"categories":  cats,
		"tagText":     strings.Join(tagNames, ", "),
		"error":       errMsg,
		"postType":    p.Type,
		"statusLabel": statusName(p.Status),
		"autosave":    draft,
		"hasDraft":    draft.ID != 0,
	})
}

func (a *App) adminPostSave(c *gin.Context) {
	user := a.CurrentUser(c)
	id := parseUint(c.PostForm("id"))
	var p Post
	isNew := id == 0
	if !isNew {
		if err := a.db.First(&p, id).Error; err != nil {
			a.SetFlash(c, "error", "内容不存在或已被删除")
			c.Redirect(http.StatusFound, "/admin/posts")
			return
		}
		if !a.canEditPost(user, &p) {
			a.adminRender(c, http.StatusForbidden, "admin/forbidden", gin.H{"title": "没有权限"})
			return
		}
	}

	typ := c.PostForm("type")
	if typ != TypePage {
		typ = TypePost
	}
	title := strings.TrimSpace(c.PostForm("title"))
	content := c.PostForm("content")
	excerpt := strings.TrimSpace(c.PostForm("excerpt"))
	status := c.PostForm("status")
	if status != StatusPublish && status != StatusDraft && status != StatusScheduled {
		status = StatusDraft
	}
	commentStatus := c.PostForm("comment_status")
	if commentStatus != "closed" {
		commentStatus = "open"
	}
	slugInput := strings.TrimSpace(c.PostForm("slug"))

	var publishedAt *time.Time
	if raw := strings.TrimSpace(c.PostForm("published_at")); raw != "" {
		if t, err := time.ParseInLocation("2006-01-02T15:04", raw, time.Local); err == nil {
			publishedAt = &t
		}
	}

	// 把提交值放回对象，校验失败时可以原样回填。
	p.Type = typ
	p.Title = title
	p.Format = normalizePostFormat(c.PostForm("format"))
	if p.Format == FormatHTML {
		// 富文本内容先清洗再入库，避免脏 HTML 流到前台。
		p.Content = sanitizeHTML(content)
	} else {
		p.Content = content
	}
	p.Excerpt = excerpt
	p.Status = status
	p.CommentStatus = commentStatus
	if publishedAt != nil {
		p.PublishedAt = publishedAt
	}
	p.FeaturedImage = strings.TrimSpace(c.PostForm("featured_image"))
	p.CategoryID = parseUintPtr(c.PostForm("category_id"))

	// SEO 字段：留空表示回落到自动生成。
	p.MetaTitle = strings.TrimSpace(c.PostForm("meta_title"))
	p.MetaDescription = strings.TrimSpace(c.PostForm("meta_description"))
	p.OGImage = strings.TrimSpace(c.PostForm("og_image"))
	p.CanonicalURL = strings.TrimSpace(c.PostForm("canonical_url"))
	p.NoIndex = c.PostForm("no_index") == "1"

	if title == "" {
		a.renderPostForm(c, http.StatusBadRequest, &p, isNew, "标题不能为空。")
		return
	}

	if status == StatusScheduled {
		if p.PublishedAt == nil {
			a.renderPostForm(c, http.StatusBadRequest, &p, isNew, "定时发布需要填写发布时间。")
			return
		}
		if !p.PublishedAt.After(time.Now()) {
			// 选的时间已经过去，直接按立即发布处理，避免存成一条永远不触发的定时。
			status = StatusPublish
			p.Status = StatusPublish
		}
	}

	base := slugify(slugInput)
	if base == "" {
		if !isNew && p.Slug != "" {
			base = p.Slug // 编辑时留空表示不修改地址
		} else {
			base = slugBase(title)
		}
	}
	if typ == TypePage && reservedPageSlug(base) {
		a.renderPostForm(c, http.StatusBadRequest, &p, isNew, "「"+base+"」是站点保留路径，页面的地址请换一个。")
		return
	}

	p.Slug = a.uniquePostSlug(p.ID, base)

	if isNew {
		p.AuthorID = user.ID
	}
	if status == StatusPublish && p.PublishedAt == nil {
		now := time.Now()
		p.PublishedAt = &now
	}

	if err := a.db.Save(&p).Error; err != nil {
		a.renderPostForm(c, http.StatusInternalServerError, &p, isNew, "保存失败："+err.Error())
		return
	}

	tags, err := a.ensureTags(splitTerms(c.PostForm("tags")))
	if err != nil {
		a.renderPostForm(c, http.StatusInternalServerError, &p, isNew, "标签保存失败："+err.Error())
		return
	}
	if err := a.db.Model(&p).Association("Tags").Replace(tags); err != nil {
		a.renderPostForm(c, http.StatusInternalServerError, &p, isNew, "标签关联失败："+err.Error())
		return
	}
	p.Tags = tags

	// 保存成功后留一份版本快照，并清掉该文章的自动保存草稿。
	a.createRevision(&p, user.ID, "手动保存")
	a.db.Where("post_id = ?", p.ID).Delete(&AutosaveDraft{})
	// 启用 Meilisearch 时尽力同步索引（仅已发布文章写入，草稿/页面/下架会删除文档）。
	a.syncPostSearchIndex(p.ID)

	a.SetFlash(c, "success", "「"+p.Title+"」已保存")
	c.Redirect(http.StatusFound, fmt.Sprintf("/admin/posts/edit/%d", p.ID))
}

func (a *App) adminPostAction(c *gin.Context) {
	id := parseUint(c.Param("id"))
	action := c.PostForm("action")
	var p Post
	if err := a.db.First(&p, id).Error; err != nil {
		a.SetFlash(c, "error", "内容不存在")
		c.Redirect(http.StatusFound, "/admin/posts")
		return
	}
	if !a.canEditPost(a.CurrentUser(c), &p) {
		a.adminRender(c, http.StatusForbidden, "admin/forbidden", gin.H{"title": "没有权限"})
		return
	}

	fallback := "/admin/posts"
	if p.Type == TypePage {
		fallback = "/admin/posts?type=page"
	}

	switch action {
	case "trash":
		p.Status = StatusTrash
		a.db.Save(&p)
		a.SetFlash(c, "success", "已移入回收站")
	case "restore":
		p.Status = StatusDraft
		a.db.Save(&p)
		a.SetFlash(c, "success", "已恢复为草稿")
	case "publish":
		now := time.Now()
		p.Status = StatusPublish
		if p.PublishedAt == nil {
			p.PublishedAt = &now
		}
		a.db.Save(&p)
		a.SetFlash(c, "success", "已发布")
	case "delete":
		if err := a.deletePostCascade(p.ID); err != nil {
			a.SetFlash(c, "error", "删除失败："+err.Error())
			break
		}
		a.SetFlash(c, "success", "已永久删除")
	default:
		a.SetFlash(c, "error", "未知操作")
	}
	// 发布/下架/回收站/恢复/永久删除后同步外部搜索；删除后查不到记录即移除文档。
	a.syncPostSearchIndex(id)

	c.Redirect(http.StatusFound, backURL(c, fallback))
}

func (a *App) adminQuickDraft(c *gin.Context) {
	title := strings.TrimSpace(c.PostForm("title"))
	if title == "" {
		title = "无标题草稿"
	}
	user := a.CurrentUser(c)
	p := Post{
		Title:         title,
		Type:          TypePost,
		Status:        StatusDraft,
		AuthorID:      user.ID,
		CommentStatus: "open",
	}
	p.Slug = a.uniquePostSlug(0, slugBase(title))
	if err := a.db.Create(&p).Error; err != nil {
		a.SetFlash(c, "error", "创建草稿失败："+err.Error())
		c.Redirect(http.StatusFound, "/admin")
		return
	}
	a.syncPostSearchIndex(p.ID)
	c.Redirect(http.StatusFound, fmt.Sprintf("/admin/posts/edit/%d", p.ID))
}

// createRevision 记录一次文章快照，失败只记日志，不影响主流程。
func (a *App) createRevision(p *Post, editorID uint, note string) {
	rev := PostRevision{
		PostID:   p.ID,
		Title:    p.Title,
		Content:  p.Content,
		Excerpt:  p.Excerpt,
		Format:   p.Format,
		Status:   p.Status,
		EditorID: editorID,
		Note:     note,
	}
	if err := a.db.Create(&rev).Error; err != nil {
		log.Printf("写入文章版本失败: %v", err)
	}
}

// deletePostCascade 永久删除文章及其评论、标签关联、版本记录。
func (a *App) deletePostCascade(id uint) error {
	a.db.Where("post_id = ?", id).Delete(&Comment{})
	a.db.Exec("DELETE FROM post_tags WHERE post_id = ?", id)
	a.db.Where("post_id = ?", id).Delete(&PostRevision{})
	a.db.Where("post_id = ?", id).Delete(&AutosaveDraft{})
	return a.db.Delete(&Post{}, id).Error
}

// adminPostsBulk 批量发布 / 转草稿 / 回收站 / 恢复 / 删除。
func (a *App) adminPostsBulk(c *gin.Context) {
	user := a.CurrentUser(c)
	action := c.PostForm("bulk_action")
	ids := c.PostFormArray("ids")
	if len(ids) == 0 {
		a.SetFlash(c, "error", "没有选择任何内容")
		c.Redirect(http.StatusFound, backURL(c, "/admin/posts"))
		return
	}

	done := 0
	for _, raw := range ids {
		id := parseUint(raw)
		if id == 0 {
			continue
		}
		var p Post
		if err := a.db.First(&p, id).Error; err != nil {
			continue
		}
		if !a.canEditPost(user, &p) {
			continue
		}
		switch action {
		case "publish":
			now := time.Now()
			p.Status = StatusPublish
			if p.PublishedAt == nil {
				p.PublishedAt = &now
			}
			if p.CommentStatus == "" {
				p.CommentStatus = "open"
			}
			if err := a.db.Save(&p).Error; err != nil {
				continue
			}
		case "draft":
			p.Status = StatusDraft
			if err := a.db.Save(&p).Error; err != nil {
				continue
			}
		case "trash":
			p.Status = StatusTrash
			if err := a.db.Save(&p).Error; err != nil {
				continue
			}
		case "restore":
			p.Status = StatusDraft
			if err := a.db.Save(&p).Error; err != nil {
				continue
			}
		case "delete":
			if err := a.deletePostCascade(p.ID); err != nil {
				continue
			}
		default:
			a.SetFlash(c, "error", "未知的批量操作")
			c.Redirect(http.StatusFound, backURL(c, "/admin/posts"))
			return
		}
		a.syncPostSearchIndex(p.ID)
		done++
	}

	var msg string
	switch action {
	case "publish":
		msg = fmt.Sprintf("已发布 %d 篇", done)
	case "draft":
		msg = fmt.Sprintf("已转为草稿 %d 篇", done)
	case "trash":
		msg = fmt.Sprintf("已移入回收站 %d 篇", done)
	case "restore":
		msg = fmt.Sprintf("已恢复 %d 篇", done)
	case "delete":
		msg = fmt.Sprintf("已永久删除 %d 篇", done)
	default:
		msg = fmt.Sprintf("已处理 %d 篇", done)
	}
	if done == 0 {
		a.SetFlash(c, "error", "没有可处理的内容（可能没有权限）")
	} else {
		a.SetFlash(c, "success", msg)
	}
	c.Redirect(http.StatusFound, backURL(c, "/admin/posts"))
}

// adminPostRevisions 展示文章的历史版本与自动保存草稿。
func (a *App) adminPostRevisions(c *gin.Context) {
	id := parseUint(c.Param("id"))
	var p Post
	if err := a.db.First(&p, id).Error; err != nil {
		a.SetFlash(c, "error", "内容不存在")
		c.Redirect(http.StatusFound, "/admin/posts")
		return
	}
	if !a.canEditPost(a.CurrentUser(c), &p) {
		a.adminRender(c, http.StatusForbidden, "admin/forbidden", gin.H{"title": "没有权限"})
		return
	}

	var revisions []PostRevision
	a.db.Where("post_id = ?", p.ID).Order("created_at desc, id desc").Limit(60).Find(&revisions)

	// 编辑者名字
	editorIDs := make([]uint, 0, len(revisions))
	seen := map[uint]bool{}
	for _, r := range revisions {
		if r.EditorID != 0 && !seen[r.EditorID] {
			seen[r.EditorID] = true
			editorIDs = append(editorIDs, r.EditorID)
		}
	}
	names := map[uint]string{}
	if len(editorIDs) > 0 {
		var users []User
		a.db.Where("id IN ?", editorIDs).Find(&users)
		for _, u := range users {
			names[u.ID] = u.Name()
		}
	}

	var draft AutosaveDraft
	a.db.Where("post_id = ?", p.ID).First(&draft)

	title := "版本历史"
	if p.Type == TypePage {
		title = "页面版本历史"
	}

	a.adminRender(c, http.StatusOK, "admin/revisions", gin.H{
		"title":     title,
		"active":    "posts",
		"post":      p,
		"revisions": revisions,
		"names":     names,
		"autosave":  draft,
		"hasDraft":  draft.ID != 0,
	})
}

// adminPostRestore 把某个历史版本写回文章。
func (a *App) adminPostRestore(c *gin.Context) {
	user := a.CurrentUser(c)
	revID := parseUint(c.Param("id"))
	var rev PostRevision
	if err := a.db.First(&rev, revID).Error; err != nil {
		a.SetFlash(c, "error", "版本不存在")
		c.Redirect(http.StatusFound, "/admin/posts")
		return
	}
	var p Post
	if err := a.db.First(&p, rev.PostID).Error; err != nil {
		a.SetFlash(c, "error", "内容不存在")
		c.Redirect(http.StatusFound, "/admin/posts")
		return
	}
	if !a.canEditPost(user, &p) {
		a.adminRender(c, http.StatusForbidden, "admin/forbidden", gin.H{"title": "没有权限"})
		return
	}

	// 先给当前状态留一份快照，恢复错了还能退回来。
	a.createRevision(&p, user.ID, "恢复前快照")

	p.Title = rev.Title
	p.Content = rev.Content
	p.Excerpt = rev.Excerpt
	p.Format = rev.Format
	p.Status = rev.Status
	if p.Status == StatusPublish && p.PublishedAt == nil {
		now := time.Now()
		p.PublishedAt = &now
	}
	if err := a.db.Save(&p).Error; err != nil {
		a.SetFlash(c, "error", "恢复失败："+err.Error())
		c.Redirect(http.StatusFound, fmt.Sprintf("/admin/posts/revisions/%d", p.ID))
		return
	}
	a.syncPostSearchIndex(p.ID)
	a.SetFlash(c, "success", "已恢复为该版本，当前状态已留档")
	c.Redirect(http.StatusFound, fmt.Sprintf("/admin/posts/revisions/%d", p.ID))
}

// adminPostAutosave 编辑器定时/输入停止后的草稿保存。
func (a *App) adminPostAutosave(c *gin.Context) {
	user := a.CurrentUser(c)
	id := parseUint(c.PostForm("id"))
	if id == 0 {
		c.JSON(http.StatusBadRequest, gin.H{"ok": false, "error": "新文章需要先手动保存一次"})
		return
	}
	var p Post
	if err := a.db.First(&p, id).Error; err != nil {
		c.JSON(http.StatusNotFound, gin.H{"ok": false, "error": "内容不存在"})
		return
	}
	if !a.canEditPost(user, &p) {
		c.JSON(http.StatusForbidden, gin.H{"ok": false, "error": "没有权限"})
		return
	}

	title := strings.TrimSpace(c.PostForm("title"))
	if title == "" {
		title = p.Title
	}
	content := c.PostForm("content")
	format := normalizePostFormat(c.PostForm("format"))
	if format == FormatHTML {
		content = sanitizeHTML(content)
	}
	draft := AutosaveDraft{
		PostID:    p.ID,
		Title:     truncateRunes(title, 255),
		Content:   content,
		Excerpt:   strings.TrimSpace(c.PostForm("excerpt")),
		Format:    format,
		UpdatedAt: time.Now(),
	}

	tx := a.db.Where("post_id = ?", draft.PostID).Delete(&AutosaveDraft{})
	if tx.Error != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"ok": false, "error": "自动保存失败"})
		return
	}
	if err := a.db.Create(&draft).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"ok": false, "error": "自动保存失败"})
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"ok":      true,
		"savedAt": draft.UpdatedAt.Format("15:04:05"),
	})
}
