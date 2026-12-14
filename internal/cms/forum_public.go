package cms

import (
	"fmt"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
)

var usernamePattern = regexp.MustCompile(`^[a-zA-Z0-9_]{3,20}$`)

// communityBase 给社区页面补充公共数据（标签、排行、统计、热门问题）。
func (a *App) communityBase(data gin.H) gin.H {
	data["tags"] = a.topTags(14)
	data["ranks"] = a.authorRanks(8)
	data["stats"] = a.communityStats()
	data["hotQuestions"] = a.hotQuestions(5)
	return data
}

// hotQuestions 返回浏览最多的几个开放问题，给社区页侧栏用。
func (a *App) hotQuestions(limit int) []Question {
	if limit <= 0 {
		return nil
	}
	var qs []Question
	a.db.Where("status = ?", StatusOpen).
		Order("views desc, answer_count desc, last_activity_at desc, id desc").
		Limit(limit).
		Find(&qs)
	return qs
}

// communityHome 社区首页：问题列表 + 标签 + 排行。
func (a *App) communityHome(c *gin.Context) {
	site := a.SiteSettings()
	if !site.CommunityEnabled {
		a.publicNotFound(c)
		return
	}
	f := questionFilter{
		Sort:    c.Query("sort"),
		TagSlug: c.Query("tag"),
		Query:   strings.TrimSpace(c.Query("q")),
		Page:    atoiDefault(c.Query("page"), 1),
		PerPage: site.CommunityPerPage,
	}
	if f.PerPage < 5 || f.PerPage > 50 {
		f.PerPage = 15
	}
	questions, total := a.forumQuestionList(f)
	data := gin.H{
		"title":      "社区",
		"active":     "community",
		"questions":  questions,
		"total":      total,
		"pagination": a.paginate(c, f.Page, f.PerPage, int(total)),
		"sort":       f.Sort,
		"query":      f.Query,
		"tagSlug":    f.TagSlug,
	}
	a.publicRender(c, http.StatusOK, "front/community", a.communityBase(data))
}

// communityAskGet 打开提问页。
func (a *App) communityAskGet(c *gin.Context) {
	if !a.SiteSettings().CommunityEnabled {
		a.publicNotFound(c)
		return
	}
	u := a.CurrentUser(c)
	a.publicRender(c, http.StatusOK, "front/community_ask", gin.H{
		"title":  "提问",
		"active": "community",
		"user":   u,
		"tags":   a.topTags(20),
	})
}

// communityAskPost 创建问题。
func (a *App) communityAskPost(c *gin.Context) {
	u := a.CurrentUser(c)
	if u == nil {
		a.SetFlash(c, "error", "请先登录后再提问")
		c.Redirect(http.StatusFound, "/login?next=/community/ask")
		return
	}
	site := a.SiteSettings()
	if !site.CommunityEnabled {
		a.publicNotFound(c)
		return
	}

	title := strings.TrimSpace(c.PostForm("title"))
	content := strings.TrimSpace(c.PostForm("content"))
	tagNames := splitTerms(c.PostForm("tags"))

	renderErr := func(msg string) {
		a.publicRender(c, http.StatusBadRequest, "front/community_ask", gin.H{
			"title":  "提问",
			"active": "community",
			"error":  msg,
			"form":   gin.H{"title": title, "content": content, "tags": c.PostForm("tags")},
			"tags":   a.topTags(20),
		})
	}

	if n := len([]rune(title)); n < 6 || n > 120 {
		renderErr("标题请控制在 6 到 120 个字之间")
		return
	}
	if n := len([]rune(content)); n < 10 {
		renderErr("正文至少写 10 个字，把问题描述清楚更容易被回答")
		return
	}
	if len([]rune(content)) > 20000 {
		renderErr("正文太长了，请精简到 2 万字以内")
		return
	}

	title, blocked := a.filterUserText(title)
	if blocked {
		renderErr("标题包含不允许发布的词汇")
		return
	}
	content, blocked, words := a.filterUserTextWords(content)
	if blocked {
		renderErr("正文包含不允许发布的词汇")
		return
	}

	now := time.Now()
	q := Question{
		Title:          title,
		Content:        content,
		AuthorID:       u.ID,
		Status:         StatusOpen,
		LastActivityAt: now,
		IP:             normalizeIP(c.ClientIP()),
	}
	if site.CommunityReview {
		q.Status = StatusPending
	}
	q.Region = a.geo.region(q.IP)
	if err := a.db.Create(&q).Error; err != nil {
		renderErr("发布失败，请稍后重试")
		return
	}
	if tags := a.ensureForumTags(tagNames); len(tags) > 0 {
		a.db.Model(&q).Association("Tags").Replace(tags)
	}
	// 启用 Meilisearch 时同步问题；待审问题只会在审核通过后写入索引。
	a.syncQuestionSearchIndex(q.ID)
	a.recordSensitiveHits(u.ID, "question", q.ID, words)
	if site.CommunityReview {
		a.SetFlash(c, "success", "问题已提交，等待管理员审核")
	} else {
		a.notifyMentions(u, content, q.Title, q.URL())
		a.SetFlash(c, "success", "问题已发布")
	}
	c.Redirect(http.StatusFound, q.URL())
}

// communityQuestion 问题详情：回答、评论、采纳状态。
func (a *App) communityQuestion(c *gin.Context) {
	id := parseUint(c.Param("id"))
	if id == 0 {
		a.publicNotFound(c)
		return
	}
	var q Question
	if err := a.db.Preload("Author").Preload("Tags").First(&q, id).Error; err != nil {
		a.publicNotFound(c)
		return
	}
	u := a.CurrentUser(c)
	staff := a.can(u, RoleAuthor)
	isAuthor := u != nil && u.ID == q.AuthorID
	if q.Status == StatusHidden && !staff {
		a.publicNotFound(c)
		return
	}
	if (q.Status == StatusPending || q.Status == StatusRejected) && !isAuthor && !staff {
		a.publicNotFound(c)
		return
	}

	if q.Status == StatusOpen || q.Status == StatusClosed {
		a.db.Model(&Question{}).Where("id = ?", q.ID).UpdateColumn("views", q.Views+1)
		q.Views++
	}

	var answers []Answer
	a.db.Preload("Author").
		Where("question_id = ? AND status = ?", q.ID, StatusApproved).
		Order("accepted desc, created_at asc").Find(&answers)

	// 问题下的讨论只属于提问者，其他用户看不到；管理员保留查看权限用于处理举报。
	comments := map[string][]ForumComment{}
	if isAuthor || staff {
		var list []ForumComment
		a.db.Preload("Author").
			Where("target_type = ? AND target_id = ? AND author_id = ? AND status IN ?", TargetQuestion, q.ID, q.AuthorID, []string{StatusApproved, StatusPending}).
			Order("created_at asc").Find(&list)
		if len(list) > 0 {
			comments["question"] = list
		}
	}
	// 一次查回全部回答的评论，避免按回答逐条查询（N+1）。
	answerIDs := make([]uint, 0, len(answers))
	for _, ans := range answers {
		answerIDs = append(answerIDs, ans.ID)
	}
	if len(answerIDs) > 0 {
		var all []ForumComment
		a.db.Preload("Author").
			Where("target_type = ? AND target_id IN ? AND status = ?", TargetAnswer, answerIDs, StatusApproved).
			Order("created_at asc").Find(&all)
		for _, cm := range all {
			key := "answer-" + strconv.FormatUint(uint64(cm.TargetID), 10)
			comments[key] = append(comments[key], cm)
		}
	}

	acceptedID := uint(0)
	for _, ans := range answers {
		if ans.Accepted {
			acceptedID = ans.ID
			break
		}
	}

	currentID := uint(0)
	if u != nil {
		currentID = u.ID
	}

	rejectReason := ""
	var questionAppeal *ModerationAppeal
	if q.Status == StatusRejected {
		rejectReason = a.moderationRejectReason(TargetQuestion, q.ID)
		questionAppeal = a.moderationAppealFor(TargetQuestion, q.ID)
	}

	data := gin.H{
		"title":            q.Title,
		"active":           "community",
		"question":         q,
		"answers":          answers,
		"comments":         comments,
		"commentTotal":     len(comments["question"]),
		"acceptedID":       acceptedID,
		"followed":         a.isFollowing(q.ID, currentID),
		"canAccept":        u != nil && (u.ID == q.AuthorID || staff),
		"canModerate":      staff,
		"canInteract":      q.Status == StatusOpen || q.Status == StatusClosed,
		"canSeeDiscussion": isAuthor || staff,
		"discussionOwner":  isAuthor,
		"rejectReason":     rejectReason,
		"questionAppeal":   questionAppeal,
		"canAppeal":        isAuthor && q.Status == StatusRejected && questionAppeal == nil,
		"jsonLD":           a.jsonLDScript(questionJSONLD(q, answers, a.SiteSettings())),
		"breadcrumbName":   "社区",
	}
	a.publicRender(c, http.StatusOK, "front/community_question", a.communityBase(data))
}

// communityAnswerPost 发表回答。
func (a *App) communityAnswerPost(c *gin.Context) {
	u := a.CurrentUser(c)
	if u == nil {
		a.SetFlash(c, "error", "请先登录后再回答")
		c.Redirect(http.StatusFound, "/login?next=/community")
		return
	}
	id := parseUint(c.Param("id"))
	var q Question
	if err := a.db.First(&q, id).Error; err != nil {
		a.publicNotFound(c)
		return
	}
	if q.Status != StatusOpen {
		a.SetFlash(c, "error", "该问题已关闭，不能再回答")
		c.Redirect(http.StatusFound, q.URL())
		return
	}
	content := strings.TrimSpace(c.PostForm("content"))
	if n := len([]rune(content)); n < 10 {
		a.SetFlash(c, "error", "回答至少写 10 个字")
		c.Redirect(http.StatusFound, q.URL())
		return
	}
	if len([]rune(content)) > 20000 {
		a.SetFlash(c, "error", "回答太长了，请精简到 2 万字以内")
		c.Redirect(http.StatusFound, q.URL())
		return
	}
	content, blocked, words := a.filterUserTextWords(content)
	if blocked {
		a.SetFlash(c, "error", "回答包含不允许发布的词汇")
		c.Redirect(http.StatusFound, q.URL())
		return
	}
	site := a.SiteSettings()
	status := StatusApproved
	if site.CommunityReview {
		status = StatusPending
	}
	ans := Answer{
		QuestionID: q.ID,
		AuthorID:   u.ID,
		Content:    content,
		Status:     status,
		IP:         normalizeIP(c.ClientIP()),
	}
	ans.Region = a.geo.region(ans.IP)
	if err := a.db.Create(&ans).Error; err != nil {
		a.SetFlash(c, "error", "回答失败，请稍后重试")
		c.Redirect(http.StatusFound, q.URL())
		return
	}
	a.recordSensitiveHits(u.ID, "answer", ans.ID, words)
	if site.CommunityReview {
		a.SetFlash(c, "success", "回答已提交，等待管理员审核")
		c.Redirect(http.StatusFound, q.URL())
		return
	}
	a.touchQuestion(q.ID)
	a.notify(q.AuthorID, u.ID, "answer", "你的问题「"+q.Title+"」有新的回答", content, questionLink(q, fmt.Sprintf("answer-%d", ans.ID)))
	for _, uid := range a.followIDs(q.ID) {
		a.notify(uid, u.ID, "answer", "你关注的问题「"+q.Title+"」有新的回答", content, questionLink(q, fmt.Sprintf("answer-%d", ans.ID)))
	}
	a.notifyMentions(u, content, q.Title, questionLink(q, fmt.Sprintf("answer-%d", ans.ID)))
	a.SetFlash(c, "success", "回答已发布")
	c.Redirect(http.StatusFound, fmt.Sprintf("%s#answer-%d", q.URL(), ans.ID))
}

// communityCommentPost 对问题或回答发表评论。
func (a *App) communityCommentPost(c *gin.Context) {
	u := a.CurrentUser(c)
	if u == nil {
		a.SetFlash(c, "error", "请先登录后再评论")
		c.Redirect(http.StatusFound, "/login")
		return
	}
	targetType := c.PostForm("target_type")
	targetID := parseUint(c.PostForm("target_id"))
	if targetType != TargetQuestion && targetType != TargetAnswer {
		a.SetFlash(c, "error", "评论目标不存在")
		c.Redirect(http.StatusFound, "/community")
		return
	}
	content := strings.TrimSpace(c.PostForm("content"))
	if n := len([]rune(content)); n < 2 || n > 2000 {
		a.SetFlash(c, "error", "评论请控制在 2 到 2000 个字之间")
		c.Redirect(http.StatusFound, "/community")
		return
	}
	content, blocked, words := a.filterUserTextWords(content)
	if blocked {
		a.SetFlash(c, "error", "评论包含不允许发布的词汇")
		c.Redirect(http.StatusFound, "/community")
		return
	}

	questionID := uint(0)
	targetAuthorID := uint(0)
	targetTitle := ""
	switch targetType {
	case TargetQuestion:
		var q Question
		if err := a.db.First(&q, targetID).Error; err != nil {
			a.SetFlash(c, "error", "问题不存在")
			c.Redirect(http.StatusFound, "/community")
			return
		}
		if u.ID != q.AuthorID {
			a.SetFlash(c, "error", "只有提问者可以补充讨论")
			c.Redirect(http.StatusFound, q.URL())
			return
		}
		questionID = q.ID
		targetAuthorID = q.AuthorID
		targetTitle = q.Title
	case TargetAnswer:
		var ans Answer
		if err := a.db.First(&ans, targetID).Error; err != nil {
			a.SetFlash(c, "error", "回答不存在")
			c.Redirect(http.StatusFound, "/community")
			return
		}
		questionID = ans.QuestionID
		targetAuthorID = ans.AuthorID
		targetTitle = truncateRunes(ans.Content, 40)
	}

	site := a.SiteSettings()
	status := StatusApproved
	if site.CommunityReview {
		status = StatusPending
	}
	cm := ForumComment{
		TargetType: targetType,
		TargetID:   targetID,
		AuthorID:   u.ID,
		Content:    content,
		Status:     status,
		IP:         normalizeIP(c.ClientIP()),
	}
	cm.Region = a.geo.region(cm.IP)
	if err := a.db.Create(&cm).Error; err != nil {
		a.SetFlash(c, "error", "评论失败，请稍后重试")
		c.Redirect(http.StatusFound, "/community")
		return
	}
	a.recordSensitiveHits(u.ID, "comment", cm.ID, words)
	back := c.PostForm("back")
	if !isLocalPath(back) {
		back = fmt.Sprintf("/community/q/%d", questionID)
	}
	if site.CommunityReview {
		a.SetFlash(c, "success", "评论已提交，等待管理员审核")
		c.Redirect(http.StatusFound, back)
		return
	}
	link := fmt.Sprintf("/community/q/%d", questionID)
	if targetType == TargetAnswer {
		a.touchQuestion(questionID)
		link = fmt.Sprintf("/community/q/%d#answer-%d", questionID, targetID)
		a.notify(targetAuthorID, u.ID, "comment", "「"+targetTitle+"」有新的评论", content, link)
		a.notifyMentions(u, content, targetTitle, link)
	}
	a.SetFlash(c, "success", "评论已发布")
	c.Redirect(http.StatusFound, back)
}

// communityAccept 采纳答案，只能由提问者或管理员操作。
func (a *App) communityAccept(c *gin.Context) {
	u := a.CurrentUser(c)
	if u == nil {
		c.Redirect(http.StatusFound, "/login")
		return
	}
	qid := parseUint(c.Param("id"))
	aid := parseUint(c.Param("aid"))
	var q Question
	if err := a.db.First(&q, qid).Error; err != nil {
		a.publicNotFound(c)
		return
	}
	if u.ID != q.AuthorID && !a.can(u, RoleAuthor) {
		a.SetFlash(c, "error", "只有提问者或管理员可以采纳答案")
		c.Redirect(http.StatusFound, q.URL())
		return
	}
	var ans Answer
	if err := a.db.First(&ans, aid).Error; err != nil || ans.QuestionID != q.ID {
		a.SetFlash(c, "error", "回答不存在")
		c.Redirect(http.StatusFound, q.URL())
		return
	}
	a.db.Model(&Answer{}).Where("question_id = ?", q.ID).Update("accepted", false)
	a.db.Model(&Answer{}).Where("id = ?", ans.ID).Update("accepted", true)
	a.notify(ans.AuthorID, u.ID, "accept", "你的回答被采纳了：「"+q.Title+"」", ans.Content, questionLink(q, fmt.Sprintf("answer-%d", ans.ID)))
	a.SetFlash(c, "success", "已采纳该回答")
	c.Redirect(http.StatusFound, q.URL())
}

// communityTags 标签列表。
func (a *App) communityTags(c *gin.Context) {
	a.publicRender(c, http.StatusOK, "front/community_tags", a.communityBase(gin.H{
		"title":   "社区标签",
		"active":  "community",
		"allTags": a.topTags(100),
	}))
}

// communityUserRank 用户排行。
func (a *App) communityUserRank(c *gin.Context) {
	a.publicRender(c, http.StatusOK, "front/community_users", a.communityBase(gin.H{
		"title":   "社区排行",
		"active":  "community",
		"ranking": a.authorRanks(50),
	}))
}

// communityTagPage 单标签下的问题列表。
func (a *App) communityTagPage(c *gin.Context) {
	slug := c.Param("slug")
	var tag ForumTag
	if err := a.db.Where("slug = ?", slug).First(&tag).Error; err != nil {
		a.publicNotFound(c)
		return
	}
	site := a.SiteSettings()
	f := questionFilter{
		TagSlug: slug,
		Sort:    c.Query("sort"),
		Page:    atoiDefault(c.Query("page"), 1),
		PerPage: site.CommunityPerPage,
	}
	if f.PerPage < 5 || f.PerPage > 50 {
		f.PerPage = 15
	}
	questions, total := a.forumQuestionList(f)
	a.publicRender(c, http.StatusOK, "front/community", a.communityBase(gin.H{
		"title":      tag.Name,
		"active":     "community",
		"questions":  questions,
		"total":      total,
		"pagination": a.paginate(c, f.Page, f.PerPage, int(total)),
		"sort":       f.Sort,
		"tagObj":     tag,
	}))
}

// ---- 前台登录 / 注册 ----

func (a *App) registerPage(c *gin.Context) {
	if a.CurrentUser(c) != nil {
		c.Redirect(http.StatusFound, "/community")
		return
	}
	a.publicRender(c, http.StatusOK, "front/auth_register", gin.H{
		"title":  "注册",
		"active": "community",
	})
}

func (a *App) registerPost(c *gin.Context) {
	site := a.SiteSettings()
	if !site.CommunityEnabled {
		a.SetFlash(c, "error", "社区暂未开放注册")
		c.Redirect(http.StatusFound, "/community")
		return
	}
	username := strings.TrimSpace(c.PostForm("username"))
	email := strings.TrimSpace(c.PostForm("email"))
	password := c.PostForm("password")
	confirm := c.PostForm("password_confirm")

	renderErr := func(msg string) {
		a.publicRender(c, http.StatusBadRequest, "front/auth_register", gin.H{
			"title":  "注册",
			"active": "community",
			"error":  msg,
			"form":   gin.H{"username": username, "email": email},
		})
	}
	if !usernamePattern.MatchString(username) {
		renderErr("用户名需为 3-20 位字母、数字或下划线")
		return
	}
	if !strings.Contains(email, "@") || len(email) > 190 {
		renderErr("请填写有效的邮箱地址")
		return
	}
	if len([]rune(password)) < minPasswordLength {
		renderErr(fmt.Sprintf("密码至少 %d 位", minPasswordLength))
		return
	}
	if password != confirm {
		renderErr("两次输入的密码不一致")
		return
	}
	var count int64
	a.db.Model(&User{}).Where("username = ? OR email = ?", username, email).Count(&count)
	if count > 0 {
		renderErr("用户名或邮箱已被注册")
		return
	}
	hash, err := hashPassword(password)
	if err != nil {
		renderErr("注册失败，请稍后重试")
		return
	}
	u := User{
		Username:     username,
		Email:        email,
		PasswordHash: hash,
		DisplayName:  username,
		Role:         RoleMember,
	}
	if err := a.db.Create(&u).Error; err != nil {
		renderErr("注册失败，请稍后重试")
		return
	}
	if err := a.startSession(c, u.ID, false); err != nil {
		renderErr("注册成功，但登录失败，请手动登录")
		return
	}
	a.mergeGuestCart(c, u.ID)
	a.SetFlash(c, "success", "欢迎加入社区，"+u.Name())
	c.Redirect(http.StatusFound, "/community")
}

func (a *App) frontLoginPage(c *gin.Context) {
	if a.CurrentUser(c) != nil {
		c.Redirect(http.StatusFound, "/community")
		return
	}
	a.publicRender(c, http.StatusOK, "front/auth_login", gin.H{
		"title":  "登录",
		"active": "community",
		"next":   c.Query("next"),
	})
}

func (a *App) frontLoginPost(c *gin.Context) {
	if pending := strings.TrimSpace(c.PostForm("pending")); pending != "" {
		a.frontTwoFactor(c, pending)
		return
	}
	next := c.PostForm("next")
	if !isLocalPath(next) || strings.HasPrefix(next, "/admin") {
		next = "/community"
	}
	ip := c.ClientIP()
	if a.limiter.blocked(ip) {
		a.publicRender(c, http.StatusTooManyRequests, "front/auth_login", gin.H{
			"title":  "登录",
			"active": "community",
			"error":  "登录尝试过于频繁，请稍后再试",
			"next":   next,
		})
		return
	}
	login := strings.TrimSpace(c.PostForm("username"))
	password := c.PostForm("password")
	var u User
	err := a.db.Where("username = ? OR email = ?", login, login).First(&u).Error
	if err != nil || !checkPassword(u.PasswordHash, password) {
		uid := uint(0)
		if err == nil {
			uid = u.ID
		}
		a.recordLogin(c, uid, login, "password", false, "password")
		a.limiter.fail(ip)
		a.publicRender(c, http.StatusUnauthorized, "front/auth_login", gin.H{
			"title":  "登录",
			"active": "community",
			"error":  "用户名或密码不正确",
			"login":  login,
			"next":   next,
		})
		return
	}
	a.limiter.reset(ip)
	if u.TwoFactorEnabled {
		a.publicRender(c, http.StatusOK, "front/auth_login", gin.H{
			"title":   "两步验证",
			"active":  "community",
			"next":    next,
			"twofa":   true,
			"pending": a.signPendingLogin(u.ID, true, next),
			"login":   login,
		})
		return
	}
	a.finishFrontLogin(c, &u, next, "password")
}

// finishFrontLogin 建会话、合并游客购物车、写审计日志并跳转。
func (a *App) finishFrontLogin(c *gin.Context, u *User, next, method string) {
	if err := a.startSession(c, u.ID, true); err != nil {
		a.recordLogin(c, u.ID, u.Username, method, false, "session")
		a.publicRender(c, http.StatusInternalServerError, "front/auth_login", gin.H{
			"title":  "登录",
			"active": "community",
			"error":  "登录失败，请稍后重试",
			"next":   next,
		})
		return
	}
	a.mergeGuestCart(c, u.ID)
	a.maybeAlertNewLogin(c, u)
	a.recordLogin(c, u.ID, u.Username, method, true, "ok")
	a.SetFlash(c, "success", "欢迎回来，"+u.Name())
	c.Redirect(http.StatusFound, next)
}

// frontTwoFactor 校验前台登录的两步验证码。
func (a *App) frontTwoFactor(c *gin.Context, token string) {
	uid, _, next, _, err := a.parsePendingLogin(token)
	if !isLocalPath(next) || strings.HasPrefix(next, "/admin") {
		next = "/community"
	}
	fail := func(status int, msg string) {
		a.publicRender(c, status, "front/auth_login", gin.H{
			"title":   "两步验证",
			"active":  "community",
			"next":    next,
			"error":   msg,
			"twofa":   true,
			"pending": token,
		})
	}
	if err != nil {
		fail(http.StatusBadRequest, err.Error())
		return
	}
	ip := c.ClientIP()
	if a.limiter.blocked(ip) {
		fail(http.StatusTooManyRequests, "登录尝试过于频繁，请稍后再试")
		return
	}
	var u User
	if err := a.db.First(&u, uid).Error; err != nil {
		fail(http.StatusBadRequest, "账号不存在，请重新登录")
		return
	}
	if !u.TwoFactorEnabled {
		a.limiter.reset(ip)
		a.finishFrontLogin(c, &u, next, "password")
		return
	}
	failUser := func(status int, msg string) {
		data := gin.H{
			"title":   "两步验证",
			"active":  "community",
			"next":    next,
			"error":   msg,
			"twofa":   true,
			"pending": token,
		}
		if u.RecoveryEmailVerified && strings.TrimSpace(u.RecoveryEmail) != "" {
			data["recoveryEmail"] = maskEmail(u.RecoveryEmail)
		}
		a.publicRender(c, status, "front/auth_login", data)
	}
	code := strings.TrimSpace(c.PostForm("code"))
	if !verifyTOTP(u.TwoFactorSecret, code, time.Now()) {
		if used, _ := a.consumeRecoveryCode(u.ID, code); used {
			a.limiter.reset(ip)
			a.finishFrontLogin(c, &u, next, "recovery")
			return
		}
		if used := a.consumeLoginEmailCode(&u, code); used {
			a.limiter.reset(ip)
			a.finishFrontLogin(c, &u, next, "email-recovery")
			return
		}
		reason := "totp"
		if len(normalizeRecoveryCode(code)) == 8 {
			reason = "recovery"
		} else if u.LoginCodeHash != "" && len(code) == 6 {
			reason = "email-code"
		}
		a.limiter.fail(ip)
		a.recordLogin(c, u.ID, u.Username, "2fa", false, reason)
		failUser(http.StatusUnauthorized, "验证码或恢复码不正确，请重试")
		return
	}
	a.limiter.reset(ip)
	a.finishFrontLogin(c, &u, next, "2fa")
}

func (a *App) frontLogout(c *gin.Context) {
	if s := a.CurrentSession(c); s != nil {
		a.db.Delete(&Session{}, s.ID)
	}
	clearSessionCookie(c)
	a.SetFlash(c, "success", "已退出登录")
	c.Redirect(http.StatusFound, "/community")
}
