package cms

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
)

func moderationTestApp(t *testing.T) *App {
	t.Helper()
	a := newTestApp(t)
	chdirModuleRoot(t)
	if err := a.loadTemplates(); err != nil {
		t.Fatalf("加载模板失败: %v", err)
	}
	a.router = a.buildRouter()
	gin.SetMode(gin.TestMode)
	return a
}

func moderationCreateUser(t *testing.T, a *App, username, role string) (User, *Session) {
	t.Helper()
	u := User{
		Username:    username,
		Email:       username + "@example.com",
		DisplayName: username,
		Role:        role,
	}
	if err := a.db.Create(&u).Error; err != nil {
		t.Fatalf("创建用户失败: %v", err)
	}
	sess := &Session{Token: "tok-" + randomHex(12), UserID: u.ID, ExpiresAt: time.Now().Add(24 * time.Hour)}
	if err := a.db.Create(sess).Error; err != nil {
		t.Fatalf("创建会话失败: %v", err)
	}
	return u, sess
}

func moderationAdminSession(t *testing.T, a *App) *Session {
	t.Helper()
	var admin User
	if err := a.db.Where("username = ?", "admin").First(&admin).Error; err != nil {
		t.Fatalf("找不到初始管理员: %v", err)
	}
	sess := &Session{Token: "tok-" + randomHex(12), UserID: admin.ID, ExpiresAt: time.Now().Add(24 * time.Hour)}
	if err := a.db.Create(sess).Error; err != nil {
		t.Fatalf("创建管理员会话失败: %v", err)
	}
	return sess
}

func moderationRequest(a *App, method, path string, sess *Session, form url.Values) *httptest.ResponseRecorder {
	token := strings.Repeat("z", 40)
	if form == nil {
		form = url.Values{}
	}
	form.Set(csrfField, token)
	var body *strings.Reader
	if method == http.MethodGet {
		body = strings.NewReader("")
	} else {
		body = strings.NewReader(form.Encode())
	}
	req := httptest.NewRequest(method, path, body)
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.AddCookie(&http.Cookie{Name: csrfCookie, Value: token})
	if sess != nil {
		req.AddCookie(&http.Cookie{Name: sessionCookie, Value: sess.Token})
	}
	w := httptest.NewRecorder()
	a.router.ServeHTTP(w, req)
	return w
}

func moderationSetReview(t *testing.T, a *App, on bool) {
	t.Helper()
	value := "0"
	if on {
		value = "1"
	}
	if err := a.saveSettings(map[string]string{"community_review": value}); err != nil {
		t.Fatalf("保存审核设置失败: %v", err)
	}
}

func moderationAsk(t *testing.T, a *App, sess *Session, title string) Question {
	t.Helper()
	w := moderationRequest(a, http.MethodPost, "/community/ask", sess, url.Values{
		"title":   {title},
		"content": {"这是一段足够长的正文，用来验证社区审核流程是否按预期工作。"},
	})
	if w.Code != http.StatusFound {
		t.Fatalf("提问返回 %d，期望 302: %s", w.Code, w.Body.String())
	}
	var q Question
	if err := a.db.Where("title = ?", title).First(&q).Error; err != nil {
		t.Fatalf("未找到刚创建的问题: %v", err)
	}
	return q
}

func TestCommunityReviewOffPublishesDirectly(t *testing.T) {
	a := moderationTestApp(t)
	moderationSetReview(t, a, false)
	_, sess := moderationCreateUser(t, a, "review_off_member", RoleMember)

	q := moderationAsk(t, a, sess, "审核关闭时直接发布的问题")
	if q.Status != StatusOpen {
		t.Fatalf("开关关闭时状态为 %q，期望 %q", q.Status, StatusOpen)
	}
	body := moderationRequest(a, http.MethodGet, "/community", nil, nil).Body.String()
	if !strings.Contains(body, q.Title) {
		t.Fatal("开关关闭时公开列表没有显示新问题")
	}
}

func TestCommunityReviewHoldsPendingContent(t *testing.T) {
	a := moderationTestApp(t)
	moderationSetReview(t, a, true)
	_, sess := moderationCreateUser(t, a, "review_on_member", RoleMember)

	q := moderationAsk(t, a, sess, "审核开启时进入待审的问题")
	if q.Status != StatusPending {
		t.Fatalf("开关开启时状态为 %q，期望 %q", q.Status, StatusPending)
	}

	if body := moderationRequest(a, http.MethodGet, "/community", nil, nil).Body.String(); strings.Contains(body, q.Title) {
		t.Fatal("待审问题不应出现在公开列表")
	}
	qPath := "/community/q/" + strconv.FormatUint(uint64(q.ID), 10)
	if w := moderationRequest(a, http.MethodGet, qPath, nil, nil); w.Code != http.StatusNotFound {
		t.Fatalf("游客访问待审问题返回 %d，期望 404", w.Code)
	}
	authorPage := moderationRequest(a, http.MethodGet, qPath, sess, nil)
	if authorPage.Code != http.StatusOK {
		t.Fatalf("作者访问待审问题返回 %d，期望 200", authorPage.Code)
	}
	if !strings.Contains(authorPage.Body.String(), "审核中") {
		t.Fatal("作者页面没有显示「审核中」")
	}
	if !strings.Contains(authorPage.Body.String(), q.Title) {
		t.Fatal("作者页面没有显示自己的待审问题")
	}

	// 回答与评论同样先进入待审，公开详情不显示。
	open := Question{
		Title:          "已经公开的问题",
		Content:        "这个问题用于验证回答和评论的审核状态。",
		AuthorID:       q.AuthorID,
		Status:         StatusOpen,
		LastActivityAt: time.Now(),
	}
	if err := a.db.Create(&open).Error; err != nil {
		t.Fatalf("创建公开问题失败: %v", err)
	}
	answerText := "这是一条足够长的待审回答，用来确认公开页面不会显示它。"
	if w := moderationRequest(a, http.MethodPost, "/community/q/"+strconv.FormatUint(uint64(open.ID), 10)+"/answer", sess, url.Values{"content": {answerText}}); w.Code != http.StatusFound {
		t.Fatalf("回答返回 %d，期望 302", w.Code)
	}
	var ans Answer
	if err := a.db.Where("question_id = ?", open.ID).First(&ans).Error; err != nil {
		t.Fatalf("未找到回答: %v", err)
	}
	if ans.Status != StatusPending {
		t.Fatalf("审核开启时回答状态为 %q，期望 %q", ans.Status, StatusPending)
	}

	commentText := "这是一条待审评论，公开页面不应该出现。"
	if w := moderationRequest(a, http.MethodPost, "/community/comment", sess, url.Values{
		"target_type": {TargetQuestion},
		"target_id":   {strconv.FormatUint(uint64(open.ID), 10)},
		"content":     {commentText},
	}); w.Code != http.StatusFound {
		t.Fatalf("评论返回 %d，期望 302", w.Code)
	}
	var cm ForumComment
	if err := a.db.Where("target_id = ?", open.ID).First(&cm).Error; err != nil {
		t.Fatalf("未找到评论: %v", err)
	}
	if cm.Status != StatusPending {
		t.Fatalf("审核开启时评论状态为 %q，期望 %q", cm.Status, StatusPending)
	}
	publicDetail := moderationRequest(a, http.MethodGet, "/community/q/"+strconv.FormatUint(uint64(open.ID), 10), nil, nil).Body.String()
	if strings.Contains(publicDetail, answerText) || strings.Contains(publicDetail, commentText) {
		t.Fatal("公开详情不应显示待审回答或评论")
	}
}

func TestCommunityModerationApprovePublishes(t *testing.T) {
	a := moderationTestApp(t)
	moderationSetReview(t, a, true)
	_, sess := moderationCreateUser(t, a, "review_approve_member", RoleMember)
	q := moderationAsk(t, a, sess, "等待批准后公开的问题")
	adminSess := moderationAdminSession(t, a)

	path := "/admin/forum/moderation/question/" + strconv.FormatUint(uint64(q.ID), 10)
	w := moderationRequest(a, http.MethodPost, path, adminSess, url.Values{
		"action": {"approve"},
		"back":   {"/admin/forum/moderation"},
	})
	if w.Code != http.StatusFound {
		t.Fatalf("批准返回 %d，期望 302", w.Code)
	}
	var got Question
	if err := a.db.First(&got, q.ID).Error; err != nil {
		t.Fatalf("读取问题失败: %v", err)
	}
	if got.Status != StatusOpen {
		t.Fatalf("批准后状态为 %q，期望 %q", got.Status, StatusOpen)
	}
	body := moderationRequest(a, http.MethodGet, "/community", nil, nil).Body.String()
	if !strings.Contains(body, q.Title) {
		t.Fatal("批准后公开列表没有显示问题")
	}
	var logs int64
	a.db.Model(&ModerationLog{}).Where("target_type = ? AND target_id = ? AND action = ?", TargetQuestion, q.ID, "approve").Count(&logs)
	if logs != 1 {
		t.Fatalf("审核日志条数为 %d，期望 1", logs)
	}
}

func TestCommunityModerationRejectAndAuthorAppeals(t *testing.T) {
	a := moderationTestApp(t)
	moderationSetReview(t, a, true)
	_, sess := moderationCreateUser(t, a, "review_appeal_member", RoleMember)
	q := moderationAsk(t, a, sess, "被拒绝后可以申诉的问题")
	adminSess := moderationAdminSession(t, a)

	path := "/admin/forum/moderation/question/" + strconv.FormatUint(uint64(q.ID), 10)
	if w := moderationRequest(a, http.MethodPost, path, adminSess, url.Values{
		"action": {"reject"},
		"reason": {"内容不完整，需要补充复现步骤"},
	}); w.Code != http.StatusFound {
		t.Fatalf("拒绝返回 %d，期望 302", w.Code)
	}
	var rejected Question
	if err := a.db.First(&rejected, q.ID).Error; err != nil {
		t.Fatalf("读取问题失败: %v", err)
	}
	if rejected.Status != StatusRejected {
		t.Fatalf("拒绝后状态为 %q，期望 %q", rejected.Status, StatusRejected)
	}
	if body := moderationRequest(a, http.MethodGet, "/community", nil, nil).Body.String(); strings.Contains(body, q.Title) {
		t.Fatal("被拒绝的问题不应出现在公开列表")
	}
	qPath := "/community/q/" + strconv.FormatUint(uint64(q.ID), 10)
	if w := moderationRequest(a, http.MethodGet, qPath, nil, nil); w.Code != http.StatusNotFound {
		t.Fatalf("游客访问被拒绝的问题返回 %d，期望 404", w.Code)
	}
	if body := moderationRequest(a, http.MethodGet, qPath, sess, nil).Body.String(); !strings.Contains(body, "未通过审核") {
		t.Fatal("作者页面没有显示「未通过审核」")
	}
	mine := moderationRequest(a, http.MethodGet, "/community/mine", sess, nil).Body.String()
	if !strings.Contains(mine, "未通过审核") || !strings.Contains(mine, "内容不完整") {
		t.Fatal("「我的内容」没有显示拒绝状态或原因")
	}

	const appealReason = "补充了完整的复现步骤，请管理员重新审核这条内容。"
	if w := moderationRequest(a, http.MethodPost, "/community/appeal", sess, url.Values{
		"target_type": {TargetQuestion},
		"target_id":   {strconv.FormatUint(uint64(q.ID), 10)},
		"reason":      {appealReason},
	}); w.Code != http.StatusFound {
		t.Fatalf("申诉返回 %d，期望 302", w.Code)
	}
	var appeal ModerationAppeal
	if err := a.db.Where("target_type = ? AND target_id = ?", TargetQuestion, q.ID).First(&appeal).Error; err != nil {
		t.Fatalf("未找到申诉记录: %v", err)
	}
	if appeal.Status != AppealPending || appeal.AuthorID != q.AuthorID {
		t.Fatalf("申诉状态/作者不对: status=%q author=%d", appeal.Status, appeal.AuthorID)
	}
	if body := moderationRequest(a, http.MethodGet, "/community/mine", sess, nil).Body.String(); !strings.Contains(body, "申诉中") {
		t.Fatal("「我的内容」没有显示「申诉中」")
	}
	if body := moderationRequest(a, http.MethodGet, "/admin/forum/moderation", adminSess, nil).Body.String(); !strings.Contains(body, appealReason) {
		t.Fatal("后台审核页没有显示申诉说明")
	}

	// 后台撤销拒绝后，内容恢复公开。
	if w := moderationRequest(a, http.MethodPost, "/admin/forum/appeals/"+strconv.FormatUint(uint64(appeal.ID), 10), adminSess, url.Values{
		"action": {"revoke"},
	}); w.Code != http.StatusFound {
		t.Fatalf("撤销申诉返回 %d，期望 302", w.Code)
	}
	var got Question
	if err := a.db.First(&got, q.ID).Error; err != nil {
		t.Fatalf("读取问题失败: %v", err)
	}
	if got.Status != StatusOpen {
		t.Fatalf("撤销拒绝后问题状态为 %q，期望 %q", got.Status, StatusOpen)
	}
	if err := a.db.First(&appeal, appeal.ID).Error; err != nil {
		t.Fatalf("读取申诉失败: %v", err)
	}
	if appeal.Status != AppealRevoked {
		t.Fatalf("撤销后申诉状态为 %q，期望 %q", appeal.Status, AppealRevoked)
	}
	if body := moderationRequest(a, http.MethodGet, "/admin/forum/moderation", adminSess, nil).Body.String(); !strings.Contains(body, "已撤销") {
		t.Fatal("后台审核页没有保留已撤销的申诉记录")
	}
}

func TestCommunityAppealRejectsNonAuthor(t *testing.T) {
	a := moderationTestApp(t)
	moderationSetReview(t, a, true)
	_, sess := moderationCreateUser(t, a, "review_owner_member", RoleMember)
	_, otherSess := moderationCreateUser(t, a, "review_other_member", RoleMember)
	q := moderationAsk(t, a, sess, "只能由作者本人申诉的问题")
	adminSess := moderationAdminSession(t, a)

	path := "/admin/forum/moderation/question/" + strconv.FormatUint(uint64(q.ID), 10)
	if w := moderationRequest(a, http.MethodPost, path, adminSess, url.Values{
		"action": {"reject"},
		"reason": {"不符合社区规范"},
	}); w.Code != http.StatusFound {
		t.Fatalf("拒绝返回 %d，期望 302", w.Code)
	}

	if w := moderationRequest(a, http.MethodPost, "/community/appeal", otherSess, url.Values{
		"target_type": {TargetQuestion},
		"target_id":   {strconv.FormatUint(uint64(q.ID), 10)},
		"reason":      {"我不是作者，但我想试一下能不能申诉成功。"},
	}); w.Code != http.StatusFound {
		t.Fatalf("非作者申诉返回 %d，期望 302", w.Code)
	}
	var count int64
	a.db.Model(&ModerationAppeal{}).Where("target_type = ? AND target_id = ?", TargetQuestion, q.ID).Count(&count)
	if count != 0 {
		t.Fatalf("非作者申诉写入了 %d 条记录，期望 0", count)
	}

	// 作者本人可以申诉，且只能提交一次。
	form := url.Values{
		"target_type": {TargetQuestion},
		"target_id":   {strconv.FormatUint(uint64(q.ID), 10)},
		"reason":      {"我是作者，补充说明后再次申请审核这条内容。"},
	}
	if w := moderationRequest(a, http.MethodPost, "/community/appeal", sess, form); w.Code != http.StatusFound {
		t.Fatalf("作者申诉返回 %d，期望 302", w.Code)
	}
	if w := moderationRequest(a, http.MethodPost, "/community/appeal", sess, form); w.Code != http.StatusFound {
		t.Fatalf("重复申诉返回 %d，期望 302", w.Code)
	}
	a.db.Model(&ModerationAppeal{}).Where("target_type = ? AND target_id = ?", TargetQuestion, q.ID).Count(&count)
	if count != 1 {
		t.Fatalf("申诉条数为 %d，期望 1", count)
	}
}
