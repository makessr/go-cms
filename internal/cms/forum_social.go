package cms

import (
	"encoding/csv"
	"fmt"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

// mentionPattern 匹配 @用户名。
var mentionPattern = regexp.MustCompile(`@([a-zA-Z0-9_]{3,20})`)

// notify 写入一条站内通知。自己触发的事件不提醒自己。
func (a *App) notify(userID, actorID uint, kind, subject, body, link string) {
	if userID == 0 || userID == actorID {
		return
	}
	prefs := a.notificationPrefs(userID)
	if !prefs.allows(kind) {
		return
	}
	n := Notification{
		UserID:  userID,
		ActorID: actorID,
		Kind:    kind,
		Subject: truncateRunes(subject, 80),
		Body:    truncateRunes(body, 200),
		Link:    link,
	}
	_ = a.db.Create(&n).Error
	if prefs.Email {
		a.notifyEmailTo(userID, subject, body, link)
	}
}

// notifyEmailTo 把通知放进邮件合并队列；窗口期内的多条通知会合成一封。
func (a *App) notifyEmailTo(userID uint, subject, body, link string) {
	if !a.SiteSettings().NotifyEmail {
		return
	}
	var u User
	if err := a.db.Select("id", "email").First(&u, userID).Error; err != nil || strings.TrimSpace(u.Email) == "" {
		return
	}
	a.enqueueNotificationMail(userID, subject, body, link)
}

// notifyMentions 解析正文里的 @用户名 并提醒被提及的人。
func (a *App) notifyMentions(actor *User, content, subject, link string) {
	if actor == nil {
		return
	}
	seen := map[string]bool{}
	for _, m := range mentionPattern.FindAllStringSubmatch(content, -1) {
		name := m[1]
		if seen[name] {
			continue
		}
		seen[name] = true
		var u User
		if err := a.db.Where("username = ?", name).First(&u).Error; err != nil {
			continue
		}
		a.notify(u.ID, actor.ID, "mention", actor.Name()+" 在「"+subject+"」提到了你", content, link)
	}
}

// notifyStaff 提醒所有管理员，用于举报等需要后台处理的事件。
func (a *App) notifyStaff(actorID uint, subject, body, link string) {
	var admins []User
	a.db.Where("role = ?", RoleAdmin).Find(&admins)
	for _, u := range admins {
		a.notify(u.ID, actorID, "report", subject, body, link)
	}
}

// followIDs 返回关注了某个问题的用户 ID。
func (a *App) followIDs(questionID uint) []uint {
	var rows []QuestionFollow
	a.db.Where("question_id = ?", questionID).Find(&rows)
	out := make([]uint, 0, len(rows))
	for _, r := range rows {
		out = append(out, r.UserID)
	}
	return out
}

// isFollowing 判断用户是否关注了问题。
func (a *App) isFollowing(questionID, userID uint) bool {
	if userID == 0 {
		return false
	}
	var count int64
	a.db.Model(&QuestionFollow{}).Where("question_id = ? AND user_id = ?", questionID, userID).Count(&count)
	return count > 0
}

// questionLink 用于通知里的跳转地址。
func questionLink(q Question, anchor string) string {
	if anchor == "" {
		return q.URL()
	}
	return q.URL() + "#" + anchor
}

// communityToggleFollow 关注 / 取消关注问题。
func (a *App) communityToggleFollow(c *gin.Context) {
	u := a.CurrentUser(c)
	if u == nil {
		a.SetFlash(c, "error", "请先登录")
		c.Redirect(http.StatusFound, "/login")
		return
	}
	id := parseUint(c.Param("id"))
	var q Question
	if err := a.db.First(&q, id).Error; err != nil || q.Status == StatusHidden {
		a.publicNotFound(c)
		return
	}
	var follow QuestionFollow
	err := a.db.Where("question_id = ? AND user_id = ?", q.ID, u.ID).First(&follow).Error
	if err == nil {
		a.db.Delete(&follow)
		a.SetFlash(c, "success", "已取消关注")
	} else {
		if err := a.db.Create(&QuestionFollow{QuestionID: q.ID, UserID: u.ID}).Error; err != nil {
			a.SetFlash(c, "error", "关注失败，请稍后重试")
		} else {
			a.SetFlash(c, "success", "已关注，有新回答时会通知你")
		}
	}
	c.Redirect(http.StatusFound, q.URL())
}

// communityNotifications 通知列表。
func (a *App) communityNotifications(c *gin.Context) {
	u := a.CurrentUser(c)
	if u == nil {
		c.Redirect(http.StatusFound, "/login?next=/notifications")
		return
	}
	page := atoiDefault(c.Query("page"), 1)
	perPage := 20
	var total int64
	a.db.Model(&Notification{}).Where("user_id = ?", u.ID).Count(&total)
	pagination := a.paginate(c, page, perPage, int(total))
	offset := (pagination.Page - 1) * perPage
	var items []Notification
	a.db.Where("user_id = ?", u.ID).
		Order("created_at desc").Limit(perPage).Offset(offset).Find(&items)

	// 打开通知中心即视为已读：先取出列表，页面仍能高亮本次的未读条目，
	// 再统一标记，侧栏与后台顶栏的未读角标随之清零。
	a.db.Model(&Notification{}).Where("user_id = ? AND read = ?", u.ID, false).Update("read", true)

	ids := make([]uint, 0, len(items))
	for _, n := range items {
		if n.ActorID > 0 {
			ids = append(ids, n.ActorID)
		}
	}
	actors := map[uint]User{}
	if len(ids) > 0 {
		var users []User
		a.db.Where("id IN ?", ids).Find(&users)
		for _, user := range users {
			actors[user.ID] = user
		}
	}
	a.publicRender(c, http.StatusOK, "front/notifications", gin.H{
		"title":      "通知",
		"active":     "",
		"items":      items,
		"actors":     actors,
		"pagination": pagination,
		"total":      total,
	})
}

// communityNotificationsRead 全部标记为已读。
func (a *App) communityNotificationsRead(c *gin.Context) {
	u := a.CurrentUser(c)
	if u == nil {
		c.Status(http.StatusUnauthorized)
		return
	}
	a.db.Model(&Notification{}).Where("user_id = ? AND read = ?", u.ID, false).Update("read", true)
	a.SetFlash(c, "success", "已全部标记为已读")
	back := c.PostForm("back")
	if !isLocalPath(back) {
		back = "/notifications"
	}
	c.Redirect(http.StatusFound, back)
}

// conversation 私信会话列表项。
type conversation struct {
	User       User
	Last       Message
	Unread     int64
	LastMine   bool
	LastTime   time.Time
	LastSuffix string
	Snippet    string
}

// communityMessages 收件箱：按对话对象聚合。
func (a *App) communityMessages(c *gin.Context) {
	u := a.CurrentUser(c)
	if u == nil {
		c.Redirect(http.StatusFound, "/login?next=/messages")
		return
	}
	keyword := strings.TrimSpace(c.Query("q"))
	blocked := a.blockedIDs(u.ID)

	var list []conversation
	if keyword != "" {
		list = a.searchConversations(*u, keyword)
	} else {
		var messages []Message
		a.db.Where("sender_id = ? OR recipient_id = ?", u.ID, u.ID).
			Order("created_at desc").Limit(300).Find(&messages)

		order := make([]uint, 0)
		byUser := map[uint]*conversation{}
		for _, m := range messages {
			other := m.SenderID
			mine := false
			if m.SenderID == u.ID {
				other = m.RecipientID
				mine = true
			}
			conv, ok := byUser[other]
			if !ok {
				conv = &conversation{Last: m, LastMine: mine}
				byUser[other] = conv
				order = append(order, other)
			}
			if m.RecipientID == u.ID && m.ReadAt == nil {
				conv.Unread++
			}
		}
		ids := make([]uint, 0, len(order))
		for _, id := range order {
			ids = append(ids, id)
		}
		users := map[uint]User{}
		if len(ids) > 0 {
			var rows []User
			a.db.Where("id IN ?", ids).Find(&rows)
			for _, user := range rows {
				users[user.ID] = user
			}
		}
		list = make([]conversation, 0, len(order))
		for _, id := range order {
			user, ok := users[id]
			if !ok {
				continue
			}
			conv := byUser[id]
			conv.User = user
			list = append(list, *conv)
		}
	}

	shown := make([]conversation, 0, len(list))
	for _, conv := range list {
		if blocked[conv.User.ID] {
			continue
		}
		shown = append(shown, conv)
	}
	a.publicRender(c, http.StatusOK, "front/messages", gin.H{
		"title":      "私信",
		"active":     "",
		"convs":      shown,
		"q":          keyword,
		"blockCount": len(blocked),
	})
}

// communityMessageThread 与某个用户的私信会话。
func (a *App) communityMessageThread(c *gin.Context) {
	u := a.CurrentUser(c)
	if u == nil {
		c.Redirect(http.StatusFound, "/login")
		return
	}
	otherID := parseUint(c.Param("id"))
	var other User
	if err := a.db.First(&other, otherID).Error; err != nil || other.ID == u.ID {
		a.publicNotFound(c)
		return
	}
	var items []Message
	a.db.Where("(sender_id = ? AND recipient_id = ?) OR (sender_id = ? AND recipient_id = ?)",
		u.ID, other.ID, other.ID, u.ID).
		Order("created_at asc").Limit(200).Find(&items)

	// 打开会话时把对方发来的未读标记为已读。
	a.db.Model(&Message{}).
		Where("sender_id = ? AND recipient_id = ? AND read_at IS NULL", other.ID, u.ID).
		Update("read_at", time.Now())

	a.publicRender(c, http.StatusOK, "front/messages_thread", gin.H{
		"title":     "与 " + other.Name() + " 的私信",
		"active":    "",
		"other":     other,
		"items":     items,
		"me":        *u,
		"iBlocked":  a.blockedBy(u.ID, other.ID),
		"blockedMe": a.blockedBy(other.ID, u.ID),
	})
}

// communityMessageSend 发送私信。
func (a *App) communityMessageSend(c *gin.Context) {
	u := a.CurrentUser(c)
	if u == nil {
		c.Redirect(http.StatusFound, "/login")
		return
	}
	to := strings.TrimSpace(c.PostForm("to"))
	body := strings.TrimSpace(c.PostForm("body"))
	var other User
	if err := a.db.Where("username = ?", to).First(&other).Error; err != nil {
		a.SetFlash(c, "error", "收件人不存在")
		c.Redirect(http.StatusFound, "/messages")
		return
	}
	if other.ID == u.ID {
		a.SetFlash(c, "error", "不能给自己发私信")
		c.Redirect(http.StatusFound, "/messages")
		return
	}
	threadURL := "/messages/" + strconv.FormatUint(uint64(other.ID), 10)
	if a.blockedBy(u.ID, other.ID) {
		a.SetFlash(c, "error", "你已把对方加入黑名单，解除后才能发送私信")
		c.Redirect(http.StatusFound, threadURL)
		return
	}
	if a.blockedBy(other.ID, u.ID) {
		a.SetFlash(c, "error", "对方已将你加入黑名单，无法发送私信")
		c.Redirect(http.StatusFound, threadURL)
		return
	}
	if n := len([]rune(body)); n < 1 || n > 2000 {
		a.SetFlash(c, "error", "私信请控制在 1 到 2000 个字之间")
		c.Redirect(http.StatusFound, "/messages/"+strconv.FormatUint(uint64(other.ID), 10))
		return
	}
	body, blocked, words := a.filterUserTextWords(body)
	if blocked {
		a.SetFlash(c, "error", "私信包含不允许发布的词汇")
		c.Redirect(http.StatusFound, "/messages/"+strconv.FormatUint(uint64(other.ID), 10))
		return
	}
	msg := Message{SenderID: u.ID, RecipientID: other.ID, Body: body}
	if err := a.db.Create(&msg).Error; err != nil {
		a.SetFlash(c, "error", "发送失败，请稍后重试")
	} else {
		a.recordSensitiveHits(u.ID, "message", msg.ID, words)
		a.notify(other.ID, u.ID, "message", u.Name()+" 给你发了一条私信", body, "/messages/"+strconv.FormatUint(uint64(u.ID), 10))
	}
	c.Redirect(http.StatusFound, "/messages/"+strconv.FormatUint(uint64(other.ID), 10))
}

// communityReport 举报问题、回答或评论。
func (a *App) communityReport(c *gin.Context) {
	u := a.CurrentUser(c)
	if u == nil {
		a.SetFlash(c, "error", "请先登录后再举报")
		c.Redirect(http.StatusFound, "/login")
		return
	}
	targetType := c.PostForm("target_type")
	targetID := parseUint(c.PostForm("target_id"))
	reason := strings.TrimSpace(c.PostForm("reason"))
	detail := truncateRunes(strings.TrimSpace(c.PostForm("detail")), 300)
	if targetType != TargetQuestion && targetType != TargetAnswer && targetType != "comment" {
		a.SetFlash(c, "error", "举报目标不存在")
		c.Redirect(http.StatusFound, "/community")
		return
	}
	if reason == "" {
		reason = "其他"
	}
	existing := Report{}
	err := a.db.Where("target_type = ? AND target_id = ? AND reporter_id = ? AND status = ?",
		targetType, targetID, u.ID, "open").First(&existing).Error
	if err == nil {
		a.SetFlash(c, "success", "你已经举报过了，工作人员会尽快处理")
		c.Redirect(http.StatusFound, backURL(c, "/community"))
		return
	}
	rep := Report{TargetType: targetType, TargetID: targetID, Reason: reason, Detail: detail, ReporterID: u.ID, Status: "open"}
	if err := a.db.Create(&rep).Error; err != nil {
		a.SetFlash(c, "error", "举报提交失败，请稍后重试")
	} else {
		subject := "新的举报：" + reason
		body := "举报 " + targetType + " #" + strconv.FormatUint(uint64(targetID), 10)
		if detail != "" {
			body += "，" + detail
		}
		a.notifyStaff(u.ID, subject, body, "/admin/forum/reports")
		a.SetFlash(c, "success", "举报已提交，感谢反馈")
	}
	c.Redirect(http.StatusFound, backURL(c, "/community"))
}

// adminForumReportsExport 导出举报记录，便于存档或交给社区志愿者复核。
func (a *App) adminForumReportsExport(c *gin.Context) {
	status := c.Query("status")
	if status != "resolved" && status != "ignored" && status != "open" {
		status = "all"
	}
	q := a.db.Model(&Report{})
	if status != "all" {
		q = q.Where("status = ?", status)
	}
	var reports []Report
	if err := q.Order("created_at desc, id desc").Limit(50000).Find(&reports).Error; err != nil {
		c.String(http.StatusInternalServerError, "导出失败")
		return
	}
	reporterIDs := make([]uint, 0, len(reports))
	seen := map[uint]bool{}
	for _, r := range reports {
		if !seen[r.ReporterID] {
			seen[r.ReporterID] = true
			reporterIDs = append(reporterIDs, r.ReporterID)
		}
	}
	names := map[uint]string{}
	if len(reporterIDs) > 0 {
		var users []User
		a.db.Select("id", "username", "display_name").Where("id IN ?", reporterIDs).Find(&users)
		for _, u := range users {
			names[u.ID] = u.Name()
		}
	}

	c.Header("Content-Type", "text/csv; charset=utf-8")
	c.Header("Content-Disposition", fmt.Sprintf(`attachment; filename="reports-%s.csv"`, time.Now().Format("20060102-150405")))
	_, _ = c.Writer.Write([]byte{0xEF, 0xBB, 0xBF})
	w := csv.NewWriter(c.Writer)
	_ = w.Write([]string{"编号", "举报时间", "类型", "目标 ID", "原因", "补充说明", "举报人", "状态", "处理时间", "处理人 ID"})
	for _, r := range reports {
		who := names[r.ReporterID]
		if who == "" {
			who = "已注销"
		}
		resolved := ""
		if r.ResolvedAt != nil {
			resolved = r.ResolvedAt.Format("2006-01-02 15:04:05")
		}
		_ = w.Write([]string{
			strconv.FormatUint(uint64(r.ID), 10),
			r.CreatedAt.Format("2006-01-02 15:04:05"),
			csvCell(r.TargetType),
			strconv.FormatUint(uint64(r.TargetID), 10),
			csvCell(r.Reason),
			csvCell(r.Detail),
			csvCell(who),
			csvCell(r.Status),
			resolved,
			strconv.FormatUint(uint64(r.ResolvedBy), 10),
		})
	}
	w.Flush()
}

// normalizeReportStatus 校验举报筛选值；非法值退回待处理，「all」表示不过滤。
func normalizeReportStatus(raw string) string {
	switch raw {
	case "all", "open", "resolved", "ignored":
		return raw
	}
	return "open"
}

// adminForumReports 后台举报列表。
func (a *App) adminForumReports(c *gin.Context) {
	status := normalizeReportStatus(c.Query("status"))
	var counts []struct {
		Status string
		N      int64
	}
	a.db.Model(&Report{}).Select("status, count(*) as n").Group("status").Scan(&counts)
	countMap := map[string]int64{}
	var all int64
	for _, row := range counts {
		countMap[row.Status] = row.N
		all += row.N
	}

	query := a.db.Model(&Report{})
	if status != "all" {
		query = query.Where("status = ?", status)
	}
	var total int64
	query.Count(&total)
	perPage := 20
	pagination := a.paginate(c, atoiDefault(c.Query("page"), 1), perPage, int(total))
	offset := (pagination.Page - 1) * perPage
	var reports []Report
	q := a.db.Order("created_at desc").Limit(perPage).Offset(offset)
	if status != "all" {
		q = q.Where("status = ?", status)
	}
	q.Find(&reports)

	reporterIDs := make([]uint, 0, len(reports))
	for _, r := range reports {
		reporterIDs = append(reporterIDs, r.ReporterID)
	}
	reporters := map[uint]User{}
	if len(reporterIDs) > 0 {
		var users []User
		a.db.Where("id IN ?", reporterIDs).Find(&users)
		for _, user := range users {
			reporters[user.ID] = user
		}
	}
	targets := map[string]string{}
	links := map[string]string{}
	for _, r := range reports {
		key := r.TargetType + ":" + strconv.FormatUint(uint64(r.TargetID), 10)
		switch r.TargetType {
		case TargetQuestion:
			var qq Question
			if err := a.db.First(&qq, r.TargetID).Error; err == nil {
				targets[key] = qq.Title
				links[key] = qq.URL()
			}
		case TargetAnswer:
			var ans Answer
			if err := a.db.First(&ans, r.TargetID).Error; err == nil {
				targets[key] = truncateRunes(ans.Content, 60)
				links[key] = fmt.Sprintf("/community/q/%d#answer-%d", ans.QuestionID, ans.ID)
			}
		default:
			var cm ForumComment
			if err := a.db.First(&cm, r.TargetID).Error; err == nil {
				targets[key] = truncateRunes(cm.Content, 60)
				if cm.TargetType == TargetAnswer {
					var ans Answer
					if err := a.db.First(&ans, cm.TargetID).Error; err == nil {
						links[key] = fmt.Sprintf("/community/q/%d#answer-%d", ans.QuestionID, ans.ID)
					}
				} else {
					links[key] = fmt.Sprintf("/community/q/%d", cm.TargetID)
				}
			}
		}
	}
	a.adminRender(c, http.StatusOK, "admin/forum_reports", gin.H{
		"title":      "举报",
		"active":     "forum-reports",
		"reports":    reports,
		"reporters":  reporters,
		"targets":    targets,
		"links":      links,
		"counts":     countMap,
		"allCount":   all,
		"status":     status,
		"pagination": pagination,
	})
}

// adminReportAction 处理举报：resolved / ignored / delete。
func (a *App) adminReportAction(c *gin.Context) {
	u := a.CurrentUser(c)
	id := parseUint(c.Param("id"))
	action := c.PostForm("action")
	var rep Report
	if err := a.db.First(&rep, id).Error; err != nil {
		a.SetFlash(c, "error", "举报不存在")
		c.Redirect(http.StatusFound, "/admin/forum/reports")
		return
	}
	now := time.Now()
	before := rep.Status
	switch action {
	case "resolved", "ignored":
		rep.Status = action
		rep.ResolvedAt = &now
		if u != nil {
			rep.ResolvedBy = u.ID
		}
		if err := a.db.Save(&rep).Error; err != nil {
			a.SetFlash(c, "error", "操作失败")
		} else {
			if before != action {
				a.notifyReportResult(&rep, action)
			}
			a.SetFlash(c, "success", "举报已标记为"+map[string]string{"resolved": "已处理", "ignored": "已忽略"}[action])
		}
	case "delete":
		if err := a.db.Delete(&Report{}, id).Error; err != nil {
			a.SetFlash(c, "error", "删除失败")
		} else {
			a.SetFlash(c, "success", "举报记录已删除")
		}
	default:
		a.SetFlash(c, "error", "未知操作")
	}
	c.Redirect(http.StatusFound, backURL(c, "/admin/forum/reports?status=open"))
}

// notifyReportResult 通知举报人处理结果；举报成立时再提醒被举报内容的作者。
func (a *App) notifyReportResult(rep *Report, action string) {
	label := map[string]string{"resolved": "已处理", "ignored": "已忽略"}[action]
	if label == "" {
		return
	}
	target, ok := a.moderationTarget(rep.TargetType, rep.TargetID)
	link := "/community"
	if ok && target.Link != "" {
		link = target.Link
	}
	a.notify(rep.ReporterID, 0, "report", "你的举报"+label, "举报原因："+rep.Reason+"，处理结果："+label, link)
	if action == "resolved" && ok && target.AuthorID != 0 && target.AuthorID != rep.ReporterID {
		a.notify(target.AuthorID, 0, "review", "你的"+target.Label+"因举报被处理", "举报原因："+rep.Reason, link)
	}
}

var _ = gorm.ErrRecordNotFound
var _ = fmt.Sprintf
