package cms

import (
	"net/http"
	"regexp"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"
)

// adminForumQuestions 后台问题列表。
func (a *App) adminForumQuestions(c *gin.Context) {
	status := c.DefaultQuery("status", "all")
	f := questionFilter{
		Status:        status,
		Query:         strings.TrimSpace(c.Query("q")),
		Page:          atoiDefault(c.Query("page"), 1),
		PerPage:       20,
		IncludeHidden: true,
	}
	questions, total := a.forumQuestionList(f)

	var counts map[string]int64
	counts = map[string]int64{}
	var rows []struct {
		Status string
		C      int64
	}
	a.db.Model(&Question{}).Select("status, count(*) as c").Group("status").Scan(&rows)
	counts["all"] = 0
	for _, r := range rows {
		counts[r.Status] = r.C
		counts["all"] += r.C
	}

	a.adminRender(c, http.StatusOK, "admin/forum_questions", gin.H{
		"title":      "社区问题",
		"active":     "forum-questions",
		"questions":  questions,
		"total":      total,
		"status":     status,
		"query":      f.Query,
		"counts":     counts,
		"pagination": a.paginate(c, f.Page, f.PerPage, int(total)),
	})
}

// adminForumQuestion 后台问题详情：回答与评论一起审核。
func (a *App) adminForumQuestion(c *gin.Context) {
	id := parseUint(c.Param("id"))
	var q Question
	if err := a.db.Preload("Author").Preload("Tags").First(&q, id).Error; err != nil {
		a.adminRender(c, http.StatusNotFound, "admin/error", gin.H{"title": "问题不存在", "message": "该问题可能已被删除。"})
		return
	}
	var answers []Answer
	a.db.Preload("Author").Where("question_id = ?", q.ID).Order("created_at asc").Find(&answers)

	comments := map[string][]ForumComment{}
	targets := []struct {
		key    string
		typ    string
		target uint
	}{{"question", TargetQuestion, q.ID}}
	for _, ans := range answers {
		targets = append(targets, struct {
			key    string
			typ    string
			target uint
		}{"answer-" + strconv.FormatUint(uint64(ans.ID), 10), TargetAnswer, ans.ID})
	}
	var all []ForumComment
	a.db.Preload("Author").Where("target_type IN ?", []string{TargetQuestion, TargetAnswer}).
		Order("created_at asc").Find(&all)
	for _, cm := range all {
		key := "question"
		if cm.TargetType == TargetAnswer {
			key = "answer-" + strconv.FormatUint(uint64(cm.TargetID), 10)
		}
		comments[key] = append(comments[key], cm)
	}

	a.adminRender(c, http.StatusOK, "admin/forum_question", gin.H{
		"title":    "问题详情",
		"active":   "forum-questions",
		"question": q,
		"answers":  answers,
		"comments": comments,
	})
}

// adminQuestionAction 隐藏 / 恢复 / 关闭 / 删除问题。
func (a *App) adminQuestionAction(c *gin.Context) {
	id := parseUint(c.Param("id"))
	action := c.PostForm("action")
	var q Question
	if err := a.db.First(&q, id).Error; err != nil {
		a.SetFlash(c, "error", "问题不存在")
		c.Redirect(http.StatusFound, "/admin/forum/questions")
		return
	}
	switch action {
	case "hide":
		a.db.Model(&q).Update("status", StatusHidden)
		a.SetFlash(c, "success", "问题已隐藏")
	case "show":
		a.db.Model(&q).Update("status", StatusOpen)
		a.SetFlash(c, "success", "问题已恢复")
	case "close":
		a.db.Model(&q).Update("status", StatusClosed)
		a.SetFlash(c, "success", "问题已关闭")
	case "open":
		a.db.Model(&q).Update("status", StatusOpen)
		a.SetFlash(c, "success", "问题已重新开放")
	case "delete":
		var answers []Answer
		a.db.Where("question_id = ?", q.ID).Find(&answers)
		ids := []uint{q.ID}
		for _, ans := range answers {
			ids = append(ids, ans.ID)
			a.db.Where("target_type = ? AND target_id = ?", TargetAnswer, ans.ID).Delete(&ForumComment{})
		}
		a.db.Where("target_type = ? AND target_id = ?", TargetQuestion, q.ID).Delete(&ForumComment{})
		a.db.Where("question_id = ?", q.ID).Delete(&Answer{})
		a.db.Exec("DELETE FROM question_tags WHERE question_id = ?", q.ID)
		a.db.Delete(&Question{}, q.ID)
		a.SetFlash(c, "success", "问题及其回答、评论已删除")
	default:
		a.SetFlash(c, "error", "未知操作")
	}
	// 隐藏/恢复/关闭/重新开放/删除后同步外部搜索（删除与隐藏会移除文档）。
	a.syncQuestionSearchIndex(q.ID)
	c.Redirect(http.StatusFound, "/admin/forum/questions")
}

// adminAnswerAction 隐藏 / 删除回答。
func (a *App) adminAnswerAction(c *gin.Context) {
	id := parseUint(c.Param("id"))
	var ans Answer
	if err := a.db.First(&ans, id).Error; err != nil {
		a.SetFlash(c, "error", "回答不存在")
		c.Redirect(http.StatusFound, "/admin/forum/questions")
		return
	}
	switch c.PostForm("action") {
	case "hide":
		a.db.Model(&ans).Update("status", StatusHidden)
		a.SetFlash(c, "success", "回答已隐藏")
	case "show":
		a.db.Model(&ans).Update("status", StatusApproved)
		a.SetFlash(c, "success", "回答已恢复")
	case "delete":
		a.db.Where("target_type = ? AND target_id = ?", TargetAnswer, ans.ID).Delete(&ForumComment{})
		a.db.Delete(&ans)
		a.SetFlash(c, "success", "回答已删除")
	}
	a.touchQuestion(ans.QuestionID)
	back := c.PostForm("back")
	if !isLocalPath(back) {
		back = "/admin/forum/questions/" + strconv.FormatUint(uint64(ans.QuestionID), 10)
	}
	c.Redirect(http.StatusFound, back)
}

// adminForumCommentAction 隐藏 / 删除问答评论。
func (a *App) adminForumCommentAction(c *gin.Context) {
	id := parseUint(c.Param("id"))
	var cm ForumComment
	if err := a.db.First(&cm, id).Error; err != nil {
		a.SetFlash(c, "error", "评论不存在")
		c.Redirect(http.StatusFound, "/admin/forum/questions")
		return
	}
	switch c.PostForm("action") {
	case "hide":
		a.db.Model(&cm).Update("status", StatusHidden)
		a.SetFlash(c, "success", "评论已隐藏")
	case "show":
		a.db.Model(&cm).Update("status", StatusApproved)
		a.SetFlash(c, "success", "评论已恢复")
	case "delete":
		a.db.Delete(&cm)
		a.SetFlash(c, "success", "评论已删除")
	}
	if cm.TargetType == TargetQuestion {
		a.touchQuestion(cm.TargetID)
	} else {
		var ans Answer
		if err := a.db.First(&ans, cm.TargetID).Error; err == nil {
			a.touchQuestion(ans.QuestionID)
		}
	}
	back := c.PostForm("back")
	if !isLocalPath(back) {
		back = "/admin/forum/questions"
	}
	c.Redirect(http.StatusFound, back)
}

// adminForumTags 标签管理。
func (a *App) adminForumTags(c *gin.Context) {
	var tags []tagCount
	a.db.Table("forum_tags").
		Select("forum_tags.*, count(question_tags.question_id) AS count").
		Joins("LEFT JOIN question_tags ON question_tags.forum_tag_id = forum_tags.id").
		Group("forum_tags.id").
		Order("count desc, forum_tags.name asc").Scan(&tags)

	var editing *ForumTag
	if id := parseUint(c.Query("edit")); id > 0 {
		var t ForumTag
		if err := a.db.First(&t, id).Error; err == nil {
			editing = &t
		}
	}
	a.adminRender(c, http.StatusOK, "admin/forum_tags", gin.H{
		"title":   "社区标签",
		"active":  "forum-tags",
		"tags":    tags,
		"editing": editing,
	})
}

// adminForumTagSave 新增或修改标签。
func (a *App) adminForumTagSave(c *gin.Context) {
	id := parseUint(c.PostForm("id"))
	name := strings.TrimSpace(c.PostForm("name"))
	desc := strings.TrimSpace(c.PostForm("description"))
	if name == "" {
		a.SetFlash(c, "error", "标签名不能为空")
		c.Redirect(http.StatusFound, "/admin/forum/tags")
		return
	}
	var dup int64
	q := a.db.Model(&ForumTag{}).Where("name = ?", name)
	if id > 0 {
		q = q.Where("id <> ?", id)
	}
	q.Count(&dup)
	if dup > 0 {
		a.SetFlash(c, "error", "该标签已存在")
		c.Redirect(http.StatusFound, "/admin/forum/tags")
		return
	}
	if id > 0 {
		var t ForumTag
		if err := a.db.First(&t, id).Error; err != nil {
			a.SetFlash(c, "error", "标签不存在")
			c.Redirect(http.StatusFound, "/admin/forum/tags")
			return
		}
		t.Name = name
		t.Description = truncateRunes(desc, 120)
		if t.Slug == "" {
			t.Slug = a.uniqueTagSlug(name, id)
		}
		a.db.Save(&t)
		a.SetFlash(c, "success", "标签已更新")
	} else {
		t := ForumTag{Name: name, Slug: a.uniqueTagSlug(name, 0), Description: truncateRunes(desc, 120)}
		if err := a.db.Create(&t).Error; err != nil {
			a.SetFlash(c, "error", "保存失败："+err.Error())
		} else {
			a.SetFlash(c, "success", "标签已创建")
		}
	}
	c.Redirect(http.StatusFound, "/admin/forum/tags")
}

// adminForumTagDelete 删除标签（只解除关联，不删问题）。
func (a *App) adminForumTagDelete(c *gin.Context) {
	id := parseUint(c.Param("id"))
	var t ForumTag
	if err := a.db.First(&t, id).Error; err != nil {
		a.SetFlash(c, "error", "标签不存在")
		c.Redirect(http.StatusFound, "/admin/forum/tags")
		return
	}
	a.db.Exec("DELETE FROM question_tags WHERE forum_tag_id = ?", t.ID)
	a.db.Delete(&t)
	a.SetFlash(c, "success", "标签已删除")
	c.Redirect(http.StatusFound, "/admin/forum/tags")
}

// adminForumWords 敏感词管理。
func (a *App) adminForumWords(c *gin.Context) {
	var words []SensitiveWord
	a.db.Order("id desc").Find(&words)
	site := a.SiteSettings()
	a.adminRender(c, http.StatusOK, "admin/forum_words", gin.H{
		"title":          "敏感词",
		"active":         "forum-words",
		"words":          words,
		"enabled":        site.SensitiveEnabled,
		"action":         site.SensitiveAction,
		"whitelist":      site.SensitiveWhitelist,
		"sensitiveCount": len(words),
	})
}

// adminForumWordSave 批量添加敏感词，一行一个，也可用逗号分隔。
func (a *App) adminForumWordSave(c *gin.Context) {
	raw := c.PostForm("words")
	parts := strings.FieldsFunc(raw, func(r rune) bool {
		return r == '\n' || r == '\r' || r == ',' || r == '，' || r == ';' || r == '；' || r == '\t'
	})
	added, skipped := 0, 0
	for _, p := range parts {
		w := strings.TrimSpace(p)
		if w == "" {
			continue
		}
		isRegex := false
		if len(w) > 3 && strings.EqualFold(w[:3], "re:") {
			isRegex = true
			w = strings.TrimSpace(w[3:])
		}
		if w == "" {
			skipped++
			continue
		}
		if isRegex {
			if len([]rune(w)) > 120 {
				skipped++
				continue
			}
			if _, err := regexp.Compile("(?i)" + w); err != nil {
				skipped++
				continue
			}
		} else if len([]rune(w)) > 30 {
			skipped++
			continue
		}
		var count int64
		a.db.Model(&SensitiveWord{}).Where("word = ?", w).Count(&count)
		if count > 0 {
			skipped++
			continue
		}
		if err := a.db.Create(&SensitiveWord{Word: w, IsRegex: isRegex}).Error; err != nil {
			skipped++
			continue
		}
		added++
	}
	a.invalidateSensitiveWords()
	msg := "已添加 " + strconv.Itoa(added) + " 个敏感词"
	if skipped > 0 {
		msg += "，跳过 " + strconv.Itoa(skipped) + " 个（重复、过长或正则无效）"
	}
	a.SetFlash(c, "success", msg)
	c.Redirect(http.StatusFound, "/admin/forum/words")
}

// adminForumWordDelete 删除敏感词。
func (a *App) adminForumWordDelete(c *gin.Context) {
	id := parseUint(c.Param("id"))
	if err := a.db.Delete(&SensitiveWord{}, id).Error; err != nil {
		a.SetFlash(c, "error", "删除失败")
	} else {
		a.invalidateSensitiveWords()
		a.SetFlash(c, "success", "敏感词已删除")
	}
	c.Redirect(http.StatusFound, "/admin/forum/words")
}

// adminForumWordsPolicy 保存敏感词过滤策略。
func (a *App) adminForumWordsPolicy(c *gin.Context) {
	enabled := c.DefaultPostForm("enabled", "0")
	if enabled != "1" {
		enabled = "0"
	}
	action := c.DefaultPostForm("action", "mask")
	if action != "block" {
		action = "mask"
	}
	kv := map[string]string{
		"sensitive_words_enabled": enabled,
		"sensitive_words_action":  action,
	}
	if raw, ok := c.GetPostForm("sensitive_whitelist"); ok {
		kv["sensitive_whitelist"] = truncateRunes(strings.TrimSpace(raw), 5000)
	}
	_ = a.saveSettings(kv)
	a.invalidateSensitiveWords()
	a.SetFlash(c, "success", "过滤策略已保存")
	c.Redirect(http.StatusFound, "/admin/forum/words")
}
