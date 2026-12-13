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

// newNotifyUser 建一个测试用户并写入一条有效会话，返回用户与会话 token。
func newNotifyUser(t *testing.T, a *App, role string) (*User, string) {
	t.Helper()
	u := &User{
		Username:    "u-" + randomHex(5),
		DisplayName: "用户" + randomHex(2),
		Email:       randomHex(5) + "@example.com",
		Role:        role,
	}
	if err := a.db.Create(u).Error; err != nil {
		t.Fatalf("创建用户失败: %v", err)
	}
	token := "sess-" + randomHex(8)
	if err := a.db.Create(&Session{Token: token, UserID: u.ID, ExpiresAt: time.Now().Add(time.Hour)}).Error; err != nil {
		t.Fatalf("创建会话失败: %v", err)
	}
	return u, token
}

// postAs 带会话提交表单，返回响应。
func postAs(t *testing.T, a *App, path, token string, form url.Values) *httptest.ResponseRecorder {
	t.Helper()
	csrfRec := httptest.NewRecorder()
	a.router.ServeHTTP(csrfRec, httptest.NewRequest(http.MethodGet, "/", nil))
	csrf := csrfCookieFrom(csrfRec)
	if csrf == "" {
		t.Fatal("前台页面应下发 CSRF cookie")
	}
	form.Set("_csrf", csrf)
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.AddCookie(&http.Cookie{Name: csrfCookie, Value: csrf})
	if token != "" {
		req.AddCookie(&http.Cookie{Name: sessionCookie, Value: token})
	}
	w := httptest.NewRecorder()
	a.router.ServeHTTP(w, req)
	return w
}

// newOpenPost 建一篇已发布且开放评论的文章。
func newOpenPost(t *testing.T, a *App, authorID uint) Post {
	t.Helper()
	p := Post{
		Title:         "通知中心测试文章 " + randomHex(3),
		Slug:          "notify-post-" + randomHex(6),
		Content:       "正文内容。",
		Format:        FormatMarkdown,
		Status:        StatusPublish,
		CommentStatus: "open",
		AuthorID:      authorID,
	}
	if err := a.db.Create(&p).Error; err != nil {
		t.Fatalf("创建文章失败: %v", err)
	}
	return p
}

// setupAdminRouter 加载真实模板并构建路由（后台操作需要 CSRF 页面）。
func setupAdminRouter(t *testing.T, a *App) {
	t.Helper()
	chdirModuleRoot(t)
	if err := a.loadTemplates(); err != nil {
		t.Fatalf("加载模板失败: %v", err)
	}
	gin.SetMode(gin.TestMode)
	a.router = a.buildRouter()
}

func TestArticleCommentNotifiesPostAuthor(t *testing.T) {
	a := newTestApp(t)
	gin.SetMode(gin.TestMode)
	a.router = a.buildRouter()
	// 关闭审核，评论直接通过，走「发布即通知」的路径。
	if err := a.saveSettings(map[string]string{"comments_enabled": "1", "comment_moderation": "0"}); err != nil {
		t.Fatalf("保存设置失败: %v", err)
	}
	author, _ := newNotifyUser(t, a, RoleMember)
	commenter, token := newNotifyUser(t, a, RoleMember)
	p := newOpenPost(t, a, author.ID)

	w := postAs(t, a, "/comments", token, url.Values{
		"post_id": {strconv.FormatUint(uint64(p.ID), 10)},
		"content": {"@admin 这篇写得不错"},
	})
	if w.Code != http.StatusFound {
		t.Fatalf("提交评论状态码 = %d", w.Code)
	}

	var n Notification
	if err := a.db.Where("user_id = ? AND kind = ?", author.ID, "comment").First(&n).Error; err != nil {
		t.Fatalf("文章作者应收到评论通知: %v", err)
	}
	if !strings.Contains(n.Subject, p.Title) || !strings.Contains(n.Link, "#comments") {
		t.Fatalf("评论通知内容不对: %+v", n)
	}
	if n.ActorID != commenter.ID {
		t.Fatalf("评论通知的触发者应为评论者: actor=%d want %d", n.ActorID, commenter.ID)
	}
	var self int64
	a.db.Model(&Notification{}).Where("user_id = ? AND kind = ?", commenter.ID, "comment").Count(&self)
	if self != 0 {
		t.Fatalf("评论者不应给自己发评论通知")
	}
}

func TestCommentModerationNotifiesCommenterAndAuthor(t *testing.T) {
	a := newTestApp(t)
	setupAdminRouter(t, a)
	author, _ := newNotifyUser(t, a, RoleMember)
	commenter, token := newNotifyUser(t, a, RoleMember)
	p := newOpenPost(t, a, author.ID)

	// 默认开启审核：评论先进入待审核，不产生通知。
	postAs(t, a, "/comments", token, url.Values{
		"post_id": {strconv.FormatUint(uint64(p.ID), 10)},
		"content": {"等待审核的评论"},
	})
	var cm Comment
	if err := a.db.Where("post_id = ?", p.ID).First(&cm).Error; err != nil {
		t.Fatalf("评论应已创建: %v", err)
	}
	if cm.Status != StatusPending {
		t.Fatalf("开启审核后评论应为待审核，实际 %q", cm.Status)
	}
	var before int64
	a.db.Model(&Notification{}).Where("user_id = ?", commenter.ID).Count(&before)
	if before != 0 {
		t.Fatalf("待审核期间不应产生通知")
	}

	w := adminPost(t, a, "/admin/comments/action/"+strconv.FormatUint(uint64(cm.ID), 10), url.Values{"action": {"approve"}})
	if w.Code != http.StatusFound {
		t.Fatalf("审核操作状态码 = %d", w.Code)
	}

	var review Notification
	if err := a.db.Where("user_id = ? AND kind = ?", commenter.ID, "review").First(&review).Error; err != nil {
		t.Fatalf("评论作者应收到审核结果通知: %v", err)
	}
	if !strings.Contains(review.Subject, "通过审核") {
		t.Fatalf("审核通知文案不对: %q", review.Subject)
	}

	var authorGot int64
	a.db.Model(&Notification{}).Where("user_id = ? AND kind = ?", author.ID, "comment").Count(&authorGot)
	if authorGot != 1 {
		t.Fatalf("审核通过后应补发文章作者评论通知，实际 %d 条", authorGot)
	}
}

func TestReportResolutionNotifiesReporterAndAuthor(t *testing.T) {
	a := newTestApp(t)
	setupAdminRouter(t, a)
	author, _ := newNotifyUser(t, a, RoleMember)
	reporter, _ := newNotifyUser(t, a, RoleMember)

	q := Question{
		Title:          "被举报的问题 " + randomHex(3),
		Content:        "问题内容。",
		AuthorID:       author.ID,
		Status:         StatusOpen,
		LastActivityAt: time.Now(),
	}
	if err := a.db.Create(&q).Error; err != nil {
		t.Fatalf("创建问题失败: %v", err)
	}
	rep := Report{
		TargetType: TargetQuestion,
		TargetID:   q.ID,
		Reason:     "垃圾广告",
		ReporterID: reporter.ID,
		Status:     "open",
	}
	if err := a.db.Create(&rep).Error; err != nil {
		t.Fatalf("创建举报失败: %v", err)
	}

	w := adminPost(t, a, "/admin/forum/reports/"+strconv.FormatUint(uint64(rep.ID), 10), url.Values{"action": {"resolved"}})
	if w.Code != http.StatusFound {
		t.Fatalf("处理举报状态码 = %d", w.Code)
	}

	var toReporter Notification
	if err := a.db.Where("user_id = ? AND kind = ?", reporter.ID, "report").First(&toReporter).Error; err != nil {
		t.Fatalf("举报人应收到处理结果通知: %v", err)
	}
	if !strings.Contains(toReporter.Subject, "已处理") {
		t.Fatalf("举报通知文案不对: %q", toReporter.Subject)
	}
	var toAuthor Notification
	if err := a.db.Where("user_id = ? AND kind = ?", author.ID, "review").First(&toAuthor).Error; err != nil {
		t.Fatalf("被举报内容的作者应收到通知: %v", err)
	}
	if !strings.Contains(toAuthor.Subject, "被处理") {
		t.Fatalf("被举报通知文案不对: %q", toAuthor.Subject)
	}
}

func TestOrderStatusNotifiesBuyer(t *testing.T) {
	a := newTestApp(t)
	setupAdminRouter(t, a)
	buyer, _ := newNotifyUser(t, a, RoleMember)
	prod := Product{
		Title:  "通知测试商品",
		Slug:   "notify-product-" + randomHex(5),
		Price:  12900,
		Stock:  3,
		Status: ProductPublish,
		Kind:   ProductPhysical,
	}
	if err := a.db.Create(&prod).Error; err != nil {
		t.Fatalf("创建商品失败: %v", err)
	}
	o := Order{
		OrderNo:   "NT" + randomHex(8),
		ProductID: prod.ID,
		UserID:    buyer.ID,
		Title:     prod.Title,
		UnitPrice: prod.Price,
		Quantity:  1,
		Total:     prod.Price,
		Status:    OrderPending,
		Contact:   "测试买家",
		Phone:     "13800000000",
	}
	if err := a.db.Create(&o).Error; err != nil {
		t.Fatalf("创建订单失败: %v", err)
	}

	w := adminPost(t, a, "/admin/orders/"+strconv.FormatUint(uint64(o.ID), 10)+"/status", url.Values{"status": {OrderPaid}})
	if w.Code != http.StatusFound {
		t.Fatalf("改订单状态码 = %d", w.Code)
	}

	var n Notification
	if err := a.db.Where("user_id = ? AND kind = ?", buyer.ID, "order").First(&n).Error; err != nil {
		t.Fatalf("买家应收到订单状态通知: %v", err)
	}
	if !strings.Contains(n.Subject, o.OrderNo) || !strings.Contains(n.Link, "/orders/"+o.OrderNo) {
		t.Fatalf("订单通知内容不对: %+v", n)
	}
}

func TestCompletePayNotifiesBuyer(t *testing.T) {
	a := newTestApp(t)
	buyer, _ := newNotifyUser(t, a, RoleMember)
	prod := Product{
		Title:  "支付通知商品",
		Slug:   "notify-pay-" + randomHex(5),
		Price:  9900,
		Stock:  2,
		Status: ProductPublish,
		Kind:   ProductPhysical,
	}
	if err := a.db.Create(&prod).Error; err != nil {
		t.Fatalf("创建商品失败: %v", err)
	}
	o := Order{
		OrderNo:   "NP" + randomHex(8),
		ProductID: prod.ID,
		UserID:    buyer.ID,
		Title:     prod.Title,
		UnitPrice: prod.Price,
		Quantity:  1,
		Total:     prod.Price,
		Status:    OrderPending,
	}
	if err := a.db.Create(&o).Error; err != nil {
		t.Fatalf("创建订单失败: %v", err)
	}

	changed, err := a.completePay("epay", o.OrderNo, "T20261209001", "alipay", "99.00")
	if err != nil || !changed {
		t.Fatalf("completePay = %v, %v；期望首次成功", changed, err)
	}
	var n Notification
	if err := a.db.Where("user_id = ? AND kind = ?", buyer.ID, "order").First(&n).Error; err != nil {
		t.Fatalf("支付到账后买家应收到通知: %v", err)
	}
	if !strings.Contains(n.Subject, "已付款") {
		t.Fatalf("支付通知文案不对: %q", n.Subject)
	}
	// 重复通知不应再发第二条。
	changed, err = a.completePay("epay", o.OrderNo, "T20261209001", "alipay", "99.00")
	if err != nil || changed {
		t.Fatalf("重复通知应幂等: changed=%v err=%v", changed, err)
	}
	var count int64
	a.db.Model(&Notification{}).Where("user_id = ? AND kind = ?", buyer.ID, "order").Count(&count)
	if count != 1 {
		t.Fatalf("重复回调不应重复通知，实际 %d 条", count)
	}
}

// 打开通知中心后未读数应清零，避免侧栏「通知」角标一直挂着。
func TestNotificationsPageMarksAllRead(t *testing.T) {
	a := newTestApp(t)
	setupAdminRouter(t, a)
	me, token := newNotifyUser(t, a, RoleMember)
	other, _ := newNotifyUser(t, a, RoleMember)

	for i := 0; i < 3; i++ {
		if err := a.db.Create(&Notification{
			UserID:  me.ID,
			Kind:    "comment",
			Subject: "未读通知 " + strconv.Itoa(i),
		}).Error; err != nil {
			t.Fatalf("写入通知失败: %v", err)
		}
	}
	if err := a.db.Create(&Notification{
		UserID:  other.ID,
		Kind:    "comment",
		Subject: "别人的未读通知",
	}).Error; err != nil {
		t.Fatalf("写入他人通知失败: %v", err)
	}

	req := httptest.NewRequest(http.MethodGet, "/notifications", nil)
	req.AddCookie(&http.Cookie{Name: sessionCookie, Value: token})
	w := httptest.NewRecorder()
	a.router.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("通知页状态码 = %d", w.Code)
	}

	var mine, others int64
	a.db.Model(&Notification{}).Where("user_id = ? AND read = ?", me.ID, false).Count(&mine)
	a.db.Model(&Notification{}).Where("user_id = ? AND read = ?", other.ID, false).Count(&others)
	if mine != 0 {
		t.Fatalf("打开通知页后本人未读应为 0，实际 %d", mine)
	}
	if others != 1 {
		t.Fatalf("不应改动他人通知，实际未读 %d", others)
	}
}
