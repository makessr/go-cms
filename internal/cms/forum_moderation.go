package cms

import (
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
)

// moderationItem 是审核队列、申诉列表和「我的内容」共用的展示项。
type moderationItem struct {
	TargetType   string
	TargetID     uint
	KindLabel    string
	Summary      string
	Context      string
	Link         string
	AuthorID     uint
	AuthorName   string
	CreatedAt    time.Time
	Status       string
	RejectReason string
	Appeal       *ModerationAppeal
}

func moderationKey(targetType string, targetID uint) string {
	return fmt.Sprintf("%s:%d", targetType, targetID)
}

// StatusLabel 返回内容状态的展示文案。
func (m moderationItem) StatusLabel() string {
	switch m.Status {
	case StatusPending:
		return "审核中"
	case StatusRejected:
		return "未通过"
	case StatusOpen, StatusClosed, StatusApproved:
		return "已发布"
	case StatusHidden:
		return "已隐藏"
	}
	return m.Status
}

// AppealStatusLabel 返回申诉状态的展示文案。
func (m moderationItem) AppealStatusLabel() string {
	if m.Appeal == nil {
		return ""
	}
	switch m.Appeal.Status {
	case AppealPending:
		return "申诉中"
	case AppealUpheld:
		return "维持原判"
	case AppealRevoked:
		return "已撤销"
	}
	return m.Appeal.Status
}

// StatusLabel 返回申诉状态的展示文案。
func (m ModerationAppeal) StatusLabel() string {
	switch m.Status {
	case AppealPending:
		return "申诉中"
	case AppealUpheld:
		return "维持原判"
	case AppealRevoked:
		return "已撤销"
	}
	return m.Status
}

func moderationKindLabel(targetType string) string {
	switch targetType {
	case TargetQuestion:
		return "提问"
	case TargetAnswer:
		return "回答"
	case TargetComment:
		return "评论"
	}
	return targetType
}

// moderationItems 按状态（以及可选作者）批量取待审内容。
func (a *App) moderationItems(statuses []string, authorID uint, limit int) []moderationItem {
	if len(statuses) == 0 {
		return nil
	}
	if limit <= 0 || limit > 200 {
		limit = 100
	}
	items := make([]moderationItem, 0, limit)

	var questions []Question
	q := a.db.Preload("Author").Where("status IN ?", statuses)
	if authorID > 0 {
		q = q.Where("author_id = ?", authorID)
	}
	q.Order("created_at desc").Limit(limit).Find(&questions)
	for _, row := range questions {
		items = append(items, moderationItem{
			TargetType: TargetQuestion,
			TargetID:   row.ID,
			KindLabel:  moderationKindLabel(TargetQuestion),
			Summary:    truncateRunes(row.Content, 160),
			Context:    row.Title,
			Link:       row.URL(),
			AuthorID:   row.AuthorID,
			AuthorName: row.Author.Name(),
			CreatedAt:  row.CreatedAt,
			Status:     row.Status,
		})
	}

	var answers []Answer
	aq := a.db.Preload("Author").Where("status IN ?", statuses)
	if authorID > 0 {
		aq = aq.Where("author_id = ?", authorID)
	}
	aq.Order("created_at desc").Limit(limit).Find(&answers)
	qIDs := make([]uint, 0, len(answers))
	for _, row := range answers {
		qIDs = append(qIDs, row.QuestionID)
	}
	qMap := a.questionsByID(qIDs)
	for _, row := range answers {
		link := ""
		context := ""
		if question, ok := qMap[row.QuestionID]; ok {
			link = questionLink(question, fmt.Sprintf("answer-%d", row.ID))
			context = question.Title
		}
		items = append(items, moderationItem{
			TargetType: TargetAnswer,
			TargetID:   row.ID,
			KindLabel:  moderationKindLabel(TargetAnswer),
			Summary:    truncateRunes(row.Content, 160),
			Context:    context,
			Link:       link,
			AuthorID:   row.AuthorID,
			AuthorName: row.Author.Name(),
			CreatedAt:  row.CreatedAt,
			Status:     row.Status,
		})
	}

	var comments []ForumComment
	cm := a.db.Preload("Author").Where("status IN ?", statuses)
	if authorID > 0 {
		cm = cm.Where("author_id = ?", authorID)
	}
	cm.Order("created_at desc").Limit(limit).Find(&comments)
	contexts := a.commentContexts(comments)
	for _, row := range comments {
		ctx := contexts[row.ID]
		items = append(items, moderationItem{
			TargetType: TargetComment,
			TargetID:   row.ID,
			KindLabel:  moderationKindLabel(TargetComment),
			Summary:    truncateRunes(row.Content, 160),
			Context:    ctx.Label,
			Link:       ctx.Link,
			AuthorID:   row.AuthorID,
			AuthorName: row.Author.Name(),
			CreatedAt:  row.CreatedAt,
			Status:     row.Status,
		})
	}
	return items
}

// questionsByID 批量取问题，避免逐条查询。
func (a *App) questionsByID(ids []uint) map[uint]Question {
	out := map[uint]Question{}
	if len(ids) == 0 {
		return out
	}
	var rows []Question
	a.db.Where("id IN ?", ids).Find(&rows)
	for _, row := range rows {
		out[row.ID] = row
	}
	return out
}

type commentContext struct {
	Label string
	Link  string
}

// commentContexts 批量补出评论所在的问题/回答目标。
func (a *App) commentContexts(comments []ForumComment) map[uint]commentContext {
	out := map[uint]commentContext{}
	if len(comments) == 0 {
		return out
	}
	var questionIDs, answerIDs []uint
	for _, cm := range comments {
		switch cm.TargetType {
		case TargetQuestion:
			questionIDs = append(questionIDs, cm.TargetID)
		case TargetAnswer:
			answerIDs = append(answerIDs, cm.TargetID)
		}
	}
	answers := map[uint]Answer{}
	if len(answerIDs) > 0 {
		var rows []Answer
		a.db.Where("id IN ?", answerIDs).Find(&rows)
		for _, row := range rows {
			answers[row.ID] = row
			questionIDs = append(questionIDs, row.QuestionID)
		}
	}
	qMap := a.questionsByID(questionIDs)
	for _, cm := range comments {
		switch cm.TargetType {
		case TargetQuestion:
			question, ok := qMap[cm.TargetID]
			if !ok {
				out[cm.ID] = commentContext{Label: "提问（已删除）"}
				continue
			}
			out[cm.ID] = commentContext{Label: "提问：" + truncateRunes(question.Title, 40), Link: question.URL()}
		case TargetAnswer:
			answer, ok := answers[cm.TargetID]
			if !ok {
				out[cm.ID] = commentContext{Label: "回答（已删除）"}
				continue
			}
			ctx := commentContext{Label: "回答：" + truncateRunes(answer.Content, 40)}
			if question, found := qMap[answer.QuestionID]; found {
				ctx.Link = questionLink(question, fmt.Sprintf("answer-%d", answer.ID))
			}
			out[cm.ID] = ctx
		}
	}
	return out
}

// appendModerationMeta 给条目补上最近的拒绝原因和申诉记录。
func (a *App) appendModerationMeta(items []moderationItem) []moderationItem {
	if len(items) == 0 {
		return items
	}
	reasons := a.latestRejectReasons()
	appeals := a.appealsForItems(items)
	for i := range items {
		key := moderationKey(items[i].TargetType, items[i].TargetID)
		items[i].RejectReason = reasons[key]
		items[i].Appeal = appeals[key]
	}
	return items
}

// latestRejectReasons 取每种内容最近一次拒绝原因。
func (a *App) latestRejectReasons() map[string]string {
	out := map[string]string{}
	var logs []ModerationLog
	a.db.Where("action = ?", "reject").Order("created_at desc, id desc").Limit(500).Find(&logs)
	for _, row := range logs {
		key := moderationKey(row.TargetType, row.TargetID)
		if _, ok := out[key]; !ok {
			out[key] = row.Reason
		}
	}
	return out
}

// appealsForItems 批量取条目对应的申诉。
func (a *App) appealsForItems(items []moderationItem) map[string]*ModerationAppeal {
	out := map[string]*ModerationAppeal{}
	byType := map[string][]uint{}
	for _, item := range items {
		byType[item.TargetType] = append(byType[item.TargetType], item.TargetID)
	}
	for targetType, ids := range byType {
		var rows []ModerationAppeal
		a.db.Where("target_type = ? AND target_id IN ?", targetType, ids).Find(&rows)
		for i := range rows {
			row := rows[i]
			out[moderationKey(row.TargetType, row.TargetID)] = &row
		}
	}
	return out
}

// moderationRejectReason 取单条内容最近一次拒绝原因。
func (a *App) moderationRejectReason(targetType string, targetID uint) string {
	var row ModerationLog
	if err := a.db.Where("target_type = ? AND target_id = ? AND action = ?", targetType, targetID, "reject").
		Order("created_at desc, id desc").First(&row).Error; err != nil {
		return ""
	}
	return row.Reason
}

// moderationAppealFor 取单条内容的申诉。
func (a *App) moderationAppealFor(targetType string, targetID uint) *ModerationAppeal {
	var row ModerationAppeal
	if err := a.db.Where("target_type = ? AND target_id = ?", targetType, targetID).First(&row).Error; err != nil {
		return nil
	}
	return &row
}

// moderationTarget 取一条待处理内容，用于审核和申诉校验。
type moderationTarget struct {
	Model    any
	AuthorID uint
	Status   string
	Link     string
	Label    string
}

func (a *App) moderationTarget(kind string, id uint) (moderationTarget, bool) {
	switch kind {
	case TargetQuestion:
		var q Question
		if err := a.db.First(&q, id).Error; err != nil {
			return moderationTarget{}, false
		}
		return moderationTarget{Model: &q, AuthorID: q.AuthorID, Status: q.Status, Link: q.URL(), Label: "提问"}, true
	case TargetAnswer:
		var ans Answer
		if err := a.db.First(&ans, id).Error; err != nil {
			return moderationTarget{}, false
		}
		link := ""
		var q Question
		if err := a.db.First(&q, ans.QuestionID).Error; err == nil {
			link = questionLink(q, fmt.Sprintf("answer-%d", ans.ID))
		}
		return moderationTarget{Model: &ans, AuthorID: ans.AuthorID, Status: ans.Status, Link: link, Label: "回答"}, true
	case TargetComment:
		var cm ForumComment
		if err := a.db.First(&cm, id).Error; err != nil {
			return moderationTarget{}, false
		}
		ctx := a.commentContexts([]ForumComment{cm})[cm.ID]
		return moderationTarget{Model: &cm, AuthorID: cm.AuthorID, Status: cm.Status, Link: ctx.Link, Label: "评论"}, true
	}
	return moderationTarget{}, false
}

// moderationItemFor 取单条内容的展示项，供申诉列表使用。
func (a *App) moderationItemFor(kind string, id uint) (moderationItem, bool) {
	target, ok := a.moderationTarget(kind, id)
	if !ok {
		return moderationItem{}, false
	}
	item := moderationItem{
		TargetType: kind,
		TargetID:   id,
		KindLabel:  moderationKindLabel(kind),
		Link:       target.Link,
		AuthorID:   target.AuthorID,
		Status:     target.Status,
	}
	switch row := target.Model.(type) {
	case *Question:
		item.Summary = truncateRunes(row.Content, 160)
		item.Context = row.Title
		item.CreatedAt = row.CreatedAt
		var author User
		if err := a.db.First(&author, row.AuthorID).Error; err == nil {
			item.AuthorName = author.Name()
		}
	case *Answer:
		item.Summary = truncateRunes(row.Content, 160)
		item.CreatedAt = row.CreatedAt
		var author User
		if err := a.db.First(&author, row.AuthorID).Error; err == nil {
			item.AuthorName = author.Name()
		}
	case *ForumComment:
		item.Summary = truncateRunes(row.Content, 160)
		item.CreatedAt = row.CreatedAt
		item.Context = a.commentContexts([]ForumComment{*row})[row.ID].Label
		var author User
		if err := a.db.First(&author, row.AuthorID).Error; err == nil {
			item.AuthorName = author.Name()
		}
	}
	return item, true
}

// pendingModerationItems 返回后台待审队列。
func (a *App) pendingModerationItems() []moderationItem {
	return a.appendModerationMeta(a.moderationItems([]string{StatusPending}, 0, 100))
}

// moderationAppealItems 返回申诉列表，待处理在前，已处理的保留在下方供回看。
func (a *App) moderationAppealItems(limit int) []moderationItem {
	if limit <= 0 || limit > 100 {
		limit = 50
	}
	var appeals []ModerationAppeal
	a.db.Order("CASE WHEN status = 'pending' THEN 0 ELSE 1 END").
		Order("created_at desc").Limit(limit).Find(&appeals)
	items := make([]moderationItem, 0, len(appeals))
	for i := range appeals {
		appeal := appeals[i]
		item, ok := a.moderationItemFor(appeal.TargetType, appeal.TargetID)
		if !ok {
			item = moderationItem{
				TargetType: appeal.TargetType,
				TargetID:   appeal.TargetID,
				KindLabel:  moderationKindLabel(appeal.TargetType),
				Summary:    "（内容已删除）",
				AuthorID:   appeal.AuthorID,
				Status:     StatusRejected,
			}
		}
		item.Appeal = &appeal
		if item.RejectReason == "" {
			item.RejectReason = a.moderationRejectReason(appeal.TargetType, appeal.TargetID)
		}
		items = append(items, item)
	}
	return items
}

// adminModeration 后台审核队列：待审内容 + 待处理申诉。
func (a *App) adminModeration(c *gin.Context) {
	items := a.pendingModerationItems()
	appeals := a.moderationAppealItems(50)
	var pendingCount, appealCount int64
	a.db.Model(&Question{}).Where("status = ?", StatusPending).Count(&pendingCount)
	var answerPending, commentPending int64
	a.db.Model(&Answer{}).Where("status = ?", StatusPending).Count(&answerPending)
	a.db.Model(&ForumComment{}).Where("status = ?", StatusPending).Count(&commentPending)
	pendingCount += answerPending + commentPending
	a.db.Model(&ModerationAppeal{}).Where("status = ?", AppealPending).Count(&appealCount)

	a.adminRender(c, http.StatusOK, "admin/forum_moderation", gin.H{
		"title":        "内容审核",
		"active":       "forum-moderation",
		"items":        items,
		"appeals":      appeals,
		"pendingCount": pendingCount,
		"appealCount":  appealCount,
	})
}

// adminModerationAction 批准或拒绝一条待审内容，并记录审计信息。
func (a *App) adminModerationAction(c *gin.Context) {
	kind := c.Param("kind")
	id := parseUint(c.Param("id"))
	action := c.PostForm("action")
	back := backURL(c, "/admin/forum/moderation")
	if action != "approve" && action != "reject" {
		a.SetFlash(c, "error", "未知的审核操作")
		c.Redirect(http.StatusFound, back)
		return
	}
	target, ok := a.moderationTarget(kind, id)
	if !ok {
		a.SetFlash(c, "error", "内容不存在或已被删除")
		c.Redirect(http.StatusFound, back)
		return
	}
	if target.Status != StatusPending {
		a.SetFlash(c, "error", "这条内容已经处理过了")
		c.Redirect(http.StatusFound, back)
		return
	}

	newStatus := StatusApproved
	if action == "reject" {
		newStatus = StatusRejected
	} else if kind == TargetQuestion {
		newStatus = StatusOpen
	}
	reason := truncateRunes(strings.TrimSpace(c.PostForm("reason")), 500)
	res := a.db.Model(target.Model).Where("status = ?", StatusPending).Update("status", newStatus)
	if res.Error != nil || res.RowsAffected == 0 {
		a.SetFlash(c, "error", "审核失败，请刷新后重试")
		c.Redirect(http.StatusFound, back)
		return
	}
	// 问题审核通过后进入索引，被拒绝则移除；回答的审核不影响问题文档内容。
	if kind == TargetQuestion {
		a.syncQuestionSearchIndex(id)
	}

	u := a.CurrentUser(c)
	a.db.Create(&ModerationLog{
		TargetType: kind,
		TargetID:   id,
		Action:     action,
		ActorID:    u.ID,
		Reason:     reason,
	})

	if action == "reject" {
		body := "内容未通过审核。"
		if reason != "" {
			body = "拒绝原因：" + reason
		}
		a.notify(target.AuthorID, u.ID, "review", "你的"+target.Label+"未通过审核", body, "/community/mine")
	} else {
		link := target.Link
		if link == "" {
			link = "/community/mine"
		}
		a.notify(target.AuthorID, u.ID, "review", "你的"+target.Label+"已通过审核", "内容已公开显示。", link)
	}
	if action == "reject" {
		a.SetFlash(c, "success", "已拒绝并通知作者")
	} else {
		a.SetFlash(c, "success", "已批准并公开")
	}
	c.Redirect(http.StatusFound, back)
}

// adminAppealAction 处理申诉：维持拒绝（uphold）或撤销拒绝（revoke）。
func (a *App) adminAppealAction(c *gin.Context) {
	id := parseUint(c.Param("id"))
	action := c.PostForm("action")
	back := backURL(c, "/admin/forum/moderation")
	if action != "uphold" && action != "revoke" {
		a.SetFlash(c, "error", "未知的申诉操作")
		c.Redirect(http.StatusFound, back)
		return
	}
	var appeal ModerationAppeal
	if err := a.db.First(&appeal, id).Error; err != nil {
		a.SetFlash(c, "error", "申诉不存在")
		c.Redirect(http.StatusFound, back)
		return
	}
	if appeal.Status != AppealPending {
		a.SetFlash(c, "error", "这条申诉已经处理过了")
		c.Redirect(http.StatusFound, back)
		return
	}

	u := a.CurrentUser(c)
	status := AppealUpheld
	if action == "revoke" {
		status = AppealRevoked
	}
	now := time.Now()
	res := a.db.Model(&ModerationAppeal{}).Where("id = ? AND status = ?", appeal.ID, AppealPending).
		Updates(map[string]any{"status": status, "reviewed_by": u.ID, "reviewed_at": now})
	if res.Error != nil || res.RowsAffected == 0 {
		a.SetFlash(c, "error", "处理申诉失败，请刷新后重试")
		c.Redirect(http.StatusFound, back)
		return
	}

	if action == "revoke" {
		if target, ok := a.moderationTarget(appeal.TargetType, appeal.TargetID); ok {
			newStatus := StatusApproved
			if appeal.TargetType == TargetQuestion {
				newStatus = StatusOpen
			}
			a.db.Model(target.Model).Where("status = ?", StatusRejected).Update("status", newStatus)
		}
		// 申诉撤销后问题恢复公开，重新写入外部搜索索引。
		if appeal.TargetType == TargetQuestion {
			a.syncQuestionSearchIndex(appeal.TargetID)
		}
	}
	a.db.Create(&ModerationLog{
		TargetType: appeal.TargetType,
		TargetID:   appeal.TargetID,
		Action:     action,
		ActorID:    u.ID,
		Reason:     truncateRunes(strings.TrimSpace(c.PostForm("reason")), 500),
	})

	if action == "revoke" {
		a.notify(appeal.AuthorID, u.ID, "review", "你的申诉已通过", "被拒绝的内容已恢复公开。", "/community/mine")
		a.SetFlash(c, "success", "已撤销拒绝，内容恢复公开")
	} else {
		a.notify(appeal.AuthorID, u.ID, "review", "你的申诉未通过", "管理员维持原审核结果。", "/community/mine")
		a.SetFlash(c, "success", "已维持原审核结果")
	}
	c.Redirect(http.StatusFound, back)
}

// communityMine 展示当前用户审核中、被拒绝的内容和申诉入口。
func (a *App) communityMine(c *gin.Context) {
	site := a.SiteSettings()
	if !site.CommunityEnabled {
		a.publicNotFound(c)
		return
	}
	u := a.CurrentUser(c)
	if u == nil {
		c.Redirect(http.StatusFound, "/login?next=/community/mine")
		return
	}
	items := a.appendModerationMeta(a.moderationItems([]string{StatusPending, StatusRejected}, u.ID, 80))
	a.publicRender(c, http.StatusOK, "front/community_mine", a.communityBase(gin.H{
		"title":  "我的社区内容",
		"active": "community",
		"user":   u,
		"items":  items,
	}))
}

// communityAppealPost 作者对被拒绝的内容提交一次申诉。
func (a *App) communityAppealPost(c *gin.Context) {
	site := a.SiteSettings()
	if !site.CommunityEnabled {
		a.publicNotFound(c)
		return
	}
	u := a.CurrentUser(c)
	if u == nil {
		a.SetFlash(c, "error", "请先登录后再申诉")
		c.Redirect(http.StatusFound, "/login?next=/community/mine")
		return
	}
	targetType := c.PostForm("target_type")
	targetID := parseUint(c.PostForm("target_id"))
	if targetType != TargetQuestion && targetType != TargetAnswer && targetType != TargetComment {
		a.SetFlash(c, "error", "申诉目标不存在")
		c.Redirect(http.StatusFound, "/community/mine")
		return
	}
	reason := strings.TrimSpace(c.PostForm("reason"))
	if n := len([]rune(reason)); n < 10 || n > 500 {
		a.SetFlash(c, "error", "申诉说明请控制在 10 到 500 个字之间")
		c.Redirect(http.StatusFound, "/community/mine")
		return
	}
	target, ok := a.moderationTarget(targetType, targetID)
	if !ok {
		a.SetFlash(c, "error", "内容不存在或已被删除")
		c.Redirect(http.StatusFound, "/community/mine")
		return
	}
	if target.AuthorID != u.ID {
		a.SetFlash(c, "error", "只能对自己的内容提交申诉")
		c.Redirect(http.StatusFound, "/community/mine")
		return
	}
	if target.Status != StatusRejected {
		a.SetFlash(c, "error", "只有未通过审核的内容可以申诉")
		c.Redirect(http.StatusFound, "/community/mine")
		return
	}
	var count int64
	a.db.Model(&ModerationAppeal{}).Where("target_type = ? AND target_id = ?", targetType, targetID).Count(&count)
	if count > 0 {
		a.SetFlash(c, "error", "这条内容已经提交过申诉，请等待处理")
		c.Redirect(http.StatusFound, "/community/mine")
		return
	}
	appeal := ModerationAppeal{
		TargetType: targetType,
		TargetID:   targetID,
		AuthorID:   u.ID,
		Reason:     truncateRunes(reason, 500),
		Status:     AppealPending,
	}
	if err := a.db.Create(&appeal).Error; err != nil {
		a.SetFlash(c, "error", "申诉提交失败，请稍后重试")
		c.Redirect(http.StatusFound, "/community/mine")
		return
	}
	a.SetFlash(c, "success", "申诉已提交，请等待管理员处理")
	c.Redirect(http.StatusFound, "/community/mine")
}
