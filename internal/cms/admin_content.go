package cms

import (
	"fmt"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
)

func (a *App) adminMediaList(c *gin.Context) {
	const perPage = 24

	q := strings.TrimSpace(c.Query("q"))
	kind := strings.TrimSpace(c.Query("kind"))
	if kind != "image" && kind != "file" {
		kind = ""
	}
	var conds []string
	var args []any
	if q != "" {
		like := "%" + escapeLike(q) + "%"
		conds = append(conds, "(original_name LIKE ? ESCAPE '\\' OR file_name LIKE ? ESCAPE '\\')")
		args = append(args, like, like)
	}
	if kind == "image" {
		conds = append(conds, "mime_type LIKE ?")
		args = append(args, "image/%")
	} else if kind == "file" {
		conds = append(conds, "mime_type NOT LIKE ?")
		args = append(args, "image/%")
	}
	countQ := a.db.Model(&Media{})
	listQ := a.db.Model(&Media{})
	sizeQ := a.db.Model(&Media{})
	if len(conds) > 0 {
		where := strings.Join(conds, " AND ")
		countQ = countQ.Where(where, args...)
		listQ = listQ.Where(where, args...)
		sizeQ = sizeQ.Where(where, args...)
	}

	var total int64
	countQ.Count(&total)
	pager := a.paginate(c, atoiDefault(c.Query("page"), 1), perPage, int(total))

	var items []Media
	listQ.Order("created_at desc").Limit(perPage).Offset((pager.Page - 1) * perPage).Find(&items)

	var totalSize int64
	sizeQ.Select("COALESCE(SUM(size), 0)").Scan(&totalSize)

	driver := a.setting("storage_driver", "local")
	if driver == "" {
		driver = "local"
	}
	var pending int64
	a.db.Model(&Media{}).
		Where("storage IS NULL OR storage = '' OR storage <> ?", driver).
		Count(&pending)
	driverLabel := driver
	if driver == "s3" {
		driverLabel = "S3 协议"
	} else if driver == "oss" {
		driverLabel = "阿里云 OSS"
	} else if driver == "qiniu" {
		driverLabel = "七牛云"
	} else {
		driverLabel = "本地磁盘"
	}

	a.adminRender(c, http.StatusOK, "admin/media", gin.H{
		"title":          "媒体库",
		"active":         "media",
		"media":          items,
		"pagination":     pager,
		"total":          total,
		"totalSize":      totalSize,
		"q":              q,
		"kind":           kind,
		"storageName":    driverLabel,
		"pendingMigrate": pending,
	})
}

func (a *App) adminMediaUpload(c *gin.Context) {
	form, err := c.MultipartForm()
	if err != nil {
		a.SetFlash(c, "error", "上传失败：无法解析表单")
		c.Redirect(http.StatusFound, "/admin/media")
		return
	}
	files := form.File["files"]
	if len(files) == 0 {
		a.SetFlash(c, "error", "请选择要上传的文件")
		c.Redirect(http.StatusFound, "/admin/media")
		return
	}

	user := a.CurrentUser(c)
	okCount := 0
	var problems []string
	for _, fh := range files {
		media, err := a.saveUpload(fh, user.ID)
		if err != nil {
			problems = append(problems, err.Error())
			continue
		}
		if err := a.db.Create(media).Error; err != nil {
			a.deleteMediaFile(media)
			problems = append(problems, "写入数据库失败："+err.Error())
			continue
		}
		okCount++
	}

	if okCount > 0 {
		a.SetFlash(c, "success", fmt.Sprintf("成功上传 %d 个文件", okCount))
	}
	if len(problems) > 0 {
		msg := strings.Join(problems, "；")
		if len([]rune(msg)) > 180 {
			msg = truncateRunes(msg, 180)
		}
		a.SetFlash(c, "error", msg)
	}
	c.Redirect(http.StatusFound, "/admin/media")
}

func (a *App) adminUploadAPI(c *gin.Context) {
	user := a.CurrentUser(c)
	fh, err := c.FormFile("file")
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"ok": false, "error": "没有收到文件"})
		return
	}
	media, err := a.saveUpload(fh, user.ID)
	if err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"ok": false, "error": err.Error()})
		return
	}
	if err := a.db.Create(media).Error; err != nil {
		_ = a.deleteMediaFile(media)
		c.JSON(http.StatusInternalServerError, gin.H{"ok": false, "error": "写入数据库失败"})
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"ok":     true,
		"url":    media.URL,
		"name":   media.OriginalName,
		"mime":   media.MimeType,
		"size":   media.Size,
		"width":  media.Width,
		"height": media.Height,
	})
}

// adminMediaAPI 供编辑器「从媒体库选择」弹窗使用：分页返回媒体文件 JSON。
func (a *App) adminMediaAPI(c *gin.Context) {
	const perPage = 24
	page := atoiDefault(c.Query("page"), 1)
	if page < 1 {
		page = 1
	}

	q := a.db.Model(&Media{})
	if c.Query("type") == "image" {
		q = q.Where("mime_type LIKE ?", "image/%")
	}

	var total int64
	if err := q.Count(&total).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"ok": false, "error": "读取媒体库失败"})
		return
	}

	var rows []Media
	q.Order("created_at desc, id desc").Offset((page - 1) * perPage).Limit(perPage).Find(&rows)

	type item struct {
		ID      uint   `json:"id"`
		URL     string `json:"url"`
		Name    string `json:"name"`
		Mime    string `json:"mime"`
		Size    int64  `json:"size"`
		Width   int    `json:"width"`
		Height  int    `json:"height"`
		Created string `json:"created"`
		IsImage bool   `json:"isImage"`
	}
	items := make([]item, 0, len(rows))
	for _, m := range rows {
		items = append(items, item{
			ID:      m.ID,
			URL:     m.URL,
			Name:    m.OriginalName,
			Mime:    m.MimeType,
			Size:    m.Size,
			Width:   m.Width,
			Height:  m.Height,
			Created: m.CreatedAt.Format("2006-01-02"),
			IsImage: m.IsImage(),
		})
	}

	totalPages := int((total + perPage - 1) / perPage)
	c.JSON(http.StatusOK, gin.H{
		"ok":         true,
		"items":      items,
		"total":      total,
		"page":       page,
		"perPage":    perPage,
		"totalPages": totalPages,
	})
}

func (a *App) adminMediaDelete(c *gin.Context) {
	id := parseUint(c.Param("id"))
	var m Media
	if err := a.db.First(&m, id).Error; err != nil {
		a.SetFlash(c, "error", "文件不存在")
		c.Redirect(http.StatusFound, "/admin/media")
		return
	}
	if err := a.deleteMediaFile(&m); err != nil {
		a.SetFlash(c, "error", "记录已删除，但对象存储中的文件未删除："+err.Error())
	}
	if err := a.db.Delete(&Media{}, m.ID).Error; err != nil {
		a.SetFlash(c, "error", "删除失败："+err.Error())
	} else {
		a.SetFlash(c, "success", "已删除「"+m.OriginalName+"」")
	}
	c.Redirect(http.StatusFound, backURL(c, "/admin/media"))
}

// adminMediaBatchDelete 删除选中的多个文件。
func (a *App) adminMediaBatchDelete(c *gin.Context) {
	raw := c.PostFormArray("ids")
	if len(raw) == 0 {
		a.SetFlash(c, "error", "没有选中任何文件")
		c.Redirect(http.StatusFound, "/admin/media")
		return
	}
	ids := make([]uint, 0, len(raw))
	for _, item := range raw {
		if id := parseUint(item); id > 0 {
			ids = append(ids, id)
		}
	}
	if len(ids) == 0 {
		a.SetFlash(c, "error", "没有选中任何文件")
		c.Redirect(http.StatusFound, "/admin/media")
		return
	}

	var files []Media
	a.db.Where("id IN ?", ids).Find(&files)
	removed, orphan := 0, 0
	for i := range files {
		if err := a.deleteMediaFile(&files[i]); err != nil {
			orphan++
		}
		if err := a.db.Delete(&Media{}, files[i].ID).Error; err == nil {
			removed++
		}
	}

	message := fmt.Sprintf("已删除 %d 个文件", removed)
	if orphan > 0 {
		message += fmt.Sprintf("，其中 %d 个对象存储中的文件未删除", orphan)
	}
	a.SetFlash(c, "success", message)
	c.Redirect(http.StatusFound, backURL(c, "/admin/media"))
}

// adminMediaReplace 用新文件替换已有文件，保持记录与地址不变（同类型时）。
func (a *App) adminMediaReplace(c *gin.Context) {
	id := parseUint(c.Param("id"))
	var m Media
	if err := a.db.First(&m, id).Error; err != nil {
		a.SetFlash(c, "error", "文件不存在")
		c.Redirect(http.StatusFound, "/admin/media")
		return
	}
	fh, err := c.FormFile("file")
	if err != nil {
		a.SetFlash(c, "error", "请选择要替换的文件")
		c.Redirect(http.StatusFound, backURL(c, "/admin/media"))
		return
	}
	changed, err := a.replaceMedia(&m, fh)
	if err != nil {
		a.SetFlash(c, "error", "替换失败："+err.Error())
		c.Redirect(http.StatusFound, backURL(c, "/admin/media"))
		return
	}
	if err := a.db.Save(&m).Error; err != nil {
		a.SetFlash(c, "error", "保存失败："+err.Error())
		c.Redirect(http.StatusFound, backURL(c, "/admin/media"))
		return
	}
	if changed {
		a.SetFlash(c, "success", "已替换「"+m.OriginalName+"」，文件类型变化，地址已更新为 "+m.URL)
	} else {
		a.SetFlash(c, "success", "已替换「"+m.OriginalName+"」，原地址保持不变")
	}
	c.Redirect(http.StatusFound, backURL(c, "/admin/media"))
}

func (a *App) adminCommentsList(c *gin.Context) {
	status := c.DefaultQuery("status", "all")
	const perPage = 20

	query := a.db.Model(&Comment{})
	if status != "" && status != "all" {
		query = query.Where("status = ?", status)
	}
	var total int64
	query.Count(&total)
	pager := a.paginate(c, atoiDefault(c.Query("page"), 1), perPage, int(total))

	var comments []Comment
	q := a.db.Preload("Post")
	if status != "" && status != "all" {
		q = q.Where("status = ?", status)
	}
	q.Order("created_at desc").Limit(perPage).Offset((pager.Page - 1) * perPage).Find(&comments)

	type statusCount struct {
		Status string
		Cnt    int64
	}
	var rows []statusCount
	a.db.Model(&Comment{}).Select("status, count(*) as cnt").Group("status").Scan(&rows)
	counts := map[string]int64{"all": 0}
	for _, r := range rows {
		counts[r.Status] = r.Cnt
		counts["all"] += r.Cnt
	}

	a.adminRender(c, http.StatusOK, "admin/comments", gin.H{
		"title":      "评论",
		"active":     "comments",
		"comments":   comments,
		"pagination": pager,
		"counts":     counts,
		"status":     status,
	})
}

func (a *App) adminCommentAction(c *gin.Context) {
	id := parseUint(c.Param("id"))
	action := c.PostForm("action")

	var cm Comment
	if err := a.db.First(&cm, id).Error; err != nil {
		a.SetFlash(c, "error", "评论不存在")
		c.Redirect(http.StatusFound, "/admin/comments")
		return
	}

	before := cm.Status
	switch action {
	case "approve":
		cm.Status = StatusApproved
		a.db.Save(&cm)
		a.notifyCommentModeration(&cm, before)
		a.SetFlash(c, "success", "评论已批准")
	case "pending":
		cm.Status = StatusPending
		a.db.Save(&cm)
		a.SetFlash(c, "success", "评论已转为待审核")
	case "spam":
		cm.Status = StatusSpam
		a.db.Save(&cm)
		a.notifyCommentModeration(&cm, before)
		a.SetFlash(c, "success", "评论已标记为垃圾")
	case "trash":
		cm.Status = StatusTrash
		a.db.Save(&cm)
		a.notifyCommentModeration(&cm, before)
		a.SetFlash(c, "success", "评论已移入回收站")
	case "delete":
		if err := a.db.Delete(&Comment{}, cm.ID).Error; err != nil {
			a.SetFlash(c, "error", "删除失败："+err.Error())
		} else {
			a.SetFlash(c, "success", "评论已永久删除")
		}
	default:
		a.SetFlash(c, "error", "未知操作")
	}
	c.Redirect(http.StatusFound, backURL(c, "/admin/comments"))
}

// notifyCommentModeration 把审核结果通知给评论作者，并在评论被批准时补发文章作者提醒。
// 评论作者可能是游客（没有账号），这种情况直接跳过。
func (a *App) notifyCommentModeration(cm *Comment, before string) {
	if cm.UserID == nil || *cm.UserID == 0 || cm.Status == before {
		return
	}
	var p Post
	link := ""
	if err := a.db.First(&p, cm.PostID).Error; err == nil {
		link = p.URL() + "#comments"
	}
	subject := ""
	switch cm.Status {
	case StatusApproved:
		subject = "你的评论已通过审核"
	case StatusSpam:
		subject = "你的评论被标记为垃圾内容"
	case StatusTrash:
		subject = "你的评论已移入回收站"
	default:
		return
	}
	a.notify(*cm.UserID, 0, "review", subject, cm.Content, link)
	if cm.Status == StatusApproved && before == StatusPending {
		a.notify(p.AuthorID, *cm.UserID, "comment", "「"+p.Title+"」有新的评论", cm.Content, link)
	}
}

func (a *App) adminCategories(c *gin.Context) { a.adminTerms(c, "category") }
func (a *App) adminTags(c *gin.Context)       { a.adminTerms(c, "tag") }

func (a *App) adminTerms(c *gin.Context, kind string) {
	if kind == "category" {
		var cats []Category
		a.db.Preload("Parent").Order("name asc").Find(&cats)

		type row struct {
			CategoryID uint
			Cnt        int64
		}
		var rows []row
		a.db.Model(&Post{}).Select("category_id, count(*) as cnt").
			Where("category_id IS NOT NULL").Group("category_id").Scan(&rows)
		counts := make(map[uint]int64, len(rows))
		for _, r := range rows {
			counts[r.CategoryID] = r.Cnt
		}

		var editing *Category
		if id := parseUint(c.Query("edit")); id > 0 {
			var cat Category
			if err := a.db.First(&cat, id).Error; err == nil {
				editing = &cat
			}
		}

		a.adminRender(c, http.StatusOK, "admin/terms", gin.H{
			"title":      "分类",
			"active":     "categories",
			"kind":       "category",
			"categories": cats,
			"counts":     counts,
			"editing":    editing,
		})
		return
	}

	var tags []Tag
	a.db.Order("name asc").Find(&tags)

	type row struct {
		TagID uint
		Cnt   int64
	}
	var rows []row
	a.db.Table("post_tags").Select("tag_id, count(*) as cnt").Group("tag_id").Scan(&rows)
	counts := make(map[uint]int64, len(rows))
	for _, r := range rows {
		counts[r.TagID] = r.Cnt
	}

	var editing *Tag
	if id := parseUint(c.Query("edit")); id > 0 {
		var tag Tag
		if err := a.db.First(&tag, id).Error; err == nil {
			editing = &tag
		}
	}

	a.adminRender(c, http.StatusOK, "admin/terms", gin.H{
		"title":   "标签",
		"active":  "tags",
		"kind":    "tag",
		"tags":    tags,
		"counts":  counts,
		"editing": editing,
	})
}

func (a *App) adminTermSave(c *gin.Context) {
	kind := c.PostForm("kind")
	id := parseUint(c.PostForm("id"))
	name := strings.TrimSpace(c.PostForm("name"))
	back := "/admin/categories"
	if kind == "tag" {
		back = "/admin/tags"
	}
	if name == "" {
		a.SetFlash(c, "error", "名称不能为空")
		c.Redirect(http.StatusFound, back)
		return
	}

	base := slugify(c.PostForm("slug"))
	if base == "" {
		base = slugify(name)
	}

	if kind == "category" {
		var cat Category
		if id > 0 {
			if err := a.db.First(&cat, id).Error; err != nil {
				a.SetFlash(c, "error", "分类不存在")
				c.Redirect(http.StatusFound, back)
				return
			}
		}
		cat.Name = name
		cat.Description = strings.TrimSpace(c.PostForm("description"))
		cat.ParentID = parseUintPtr(c.PostForm("parent_id"))
		if cat.ParentID != nil && *cat.ParentID == cat.ID {
			cat.ParentID = nil
		}
		if base != "" {
			cat.Slug = a.uniqueTermSlug(cat.ID, base, true)
		} else if cat.ID == 0 {
			cat.Slug = a.uniqueTermSlug(0, "", true)
		}
		if err := a.db.Save(&cat).Error; err != nil {
			a.SetFlash(c, "error", "保存失败："+err.Error())
		} else {
			a.SetFlash(c, "success", "分类已保存")
		}
	} else {
		var tag Tag
		if id > 0 {
			if err := a.db.First(&tag, id).Error; err != nil {
				a.SetFlash(c, "error", "标签不存在")
				c.Redirect(http.StatusFound, back)
				return
			}
		}
		tag.Name = name
		if base != "" {
			tag.Slug = a.uniqueTermSlug(tag.ID, base, false)
		} else if tag.ID == 0 {
			tag.Slug = a.uniqueTermSlug(0, "", false)
		}
		if err := a.db.Save(&tag).Error; err != nil {
			a.SetFlash(c, "error", "保存失败："+err.Error())
		} else {
			a.SetFlash(c, "success", "标签已保存")
		}
	}
	c.Redirect(http.StatusFound, back)
}

func (a *App) adminTermDelete(c *gin.Context) {
	kind := c.PostForm("kind")
	id := parseUint(c.Param("id"))
	back := "/admin/categories"
	if kind == "tag" {
		back = "/admin/tags"
	}
	if id == 0 {
		a.SetFlash(c, "error", "参数错误")
		c.Redirect(http.StatusFound, back)
		return
	}

	if kind == "category" {
		// 文章退回未分类，子分类提升为顶级。
		a.db.Model(&Post{}).Where("category_id = ?", id).Update("category_id", nil)
		a.db.Model(&Category{}).Where("parent_id = ?", id).Update("parent_id", nil)
		if err := a.db.Delete(&Category{}, id).Error; err != nil {
			a.SetFlash(c, "error", "删除失败："+err.Error())
		} else {
			a.SetFlash(c, "success", "分类已删除")
		}
	} else {
		a.db.Exec("DELETE FROM post_tags WHERE tag_id = ?", id)
		if err := a.db.Delete(&Tag{}, id).Error; err != nil {
			a.SetFlash(c, "error", "删除失败："+err.Error())
		} else {
			a.SetFlash(c, "success", "标签已删除")
		}
	}
	c.Redirect(http.StatusFound, back)
}
