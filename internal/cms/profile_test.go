package cms

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
)

func TestRoleTitle(t *testing.T) {
	cases := map[string]string{
		RoleAdmin:  "站长",
		RoleEditor: "编辑",
		RoleAuthor: "作者",
		RoleMember: "普通用户",
		"":         "",
		"unknown":  "",
	}
	for role, want := range cases {
		if got := roleTitle(role); got != want {
			t.Errorf("roleTitle(%q) = %q, want %q", role, got, want)
		}
	}
}

func TestCleanAvatarURL(t *testing.T) {
	cases := map[string]string{
		"/uploads/a.webp":           "/uploads/a.webp",
		"https://cdn.example.com/a": "https://cdn.example.com/a",
		"http://cdn.example.com/a":  "http://cdn.example.com/a",
		"//evil.example.com/a":      "",
		"javascript:alert(1)":       "",
		"data:image/png;base64,xx":  "",
		"/uploads/../etc/passwd":    "/uploads/../etc/passwd",
		"":                          "",
	}
	for in, want := range cases {
		if got := cleanAvatarURL(in); got != want {
			t.Errorf("cleanAvatarURL(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestPublicUserProfilePage(t *testing.T) {
	a := newTestApp(t)
	chdirModuleRoot(t)
	if err := a.loadTemplates(); err != nil {
		t.Fatalf("加载模板失败: %v", err)
	}
	a.router = a.buildRouter()
	gin.SetMode(gin.TestMode)

	u := User{
		Username:    "grace",
		DisplayName: "Grace",
		Email:       "grace@example.com",
		Role:        RoleAuthor,
		Avatar:      "/uploads/grace.webp",
		Bio:         "写排版的人。",
	}
	if err := a.db.Create(&u).Error; err != nil {
		t.Fatal(err)
	}
	p := Post{
		Title:         "Grace 的第一篇文章",
		Slug:          "grace-post",
		Content:       "正文",
		Format:        FormatMarkdown,
		Type:          TypePost,
		Status:        StatusPublish,
		AuthorID:      u.ID,
		Excerpt:       "摘要",
		CommentStatus: "open",
		PublishedAt:   &time.Time{},
	}
	now := time.Now()
	p.PublishedAt = &now
	if err := a.db.Create(&p).Error; err != nil {
		t.Fatal(err)
	}

	w := httptest.NewRecorder()
	a.router.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/u/grace", nil))
	if w.Code != http.StatusOK {
		t.Fatalf("资料页状态 = %d：%s", w.Code, truncateRunes(w.Body.String(), 200))
	}
	body := w.Body.String()
	for _, part := range []string{"Grace", "@grace", "作者", "/uploads/grace.webp", "Grace 的第一篇文章", "写排版的人。"} {
		if !strings.Contains(body, part) {
			t.Fatalf("资料页缺少 %q", part)
		}
	}

	w = httptest.NewRecorder()
	a.router.ServeHTTP(w, httptest.NewRequest(http.MethodGet, "/u/ghost", nil))
	if w.Code != http.StatusNotFound {
		t.Fatalf("不存在的用户应 404，实际 %d", w.Code)
	}
}

func TestLoggedInCommentKeepsIdentity(t *testing.T) {
	a := newTestApp(t)
	chdirModuleRoot(t)
	if err := a.loadTemplates(); err != nil {
		t.Fatalf("加载模板失败: %v", err)
	}
	a.router = a.buildRouter()
	gin.SetMode(gin.TestMode)

	u := User{Username: "heidi", DisplayName: "Heidi", Email: "heidi@example.com", Role: RoleEditor}
	if err := a.db.Create(&u).Error; err != nil {
		t.Fatal(err)
	}
	sess := Session{Token: "test-session-token", UserID: u.ID, ExpiresAt: time.Now().Add(time.Hour)}
	if err := a.db.Create(&sess).Error; err != nil {
		t.Fatal(err)
	}

	var p Post
	if err := a.db.Where("slug = ?", "hello-world").First(&p).Error; err != nil {
		t.Fatalf("找不到 hello-world: %v", err)
	}

	// 先取 CSRF cookie。
	w := httptest.NewRecorder()
	a.router.ServeHTTP(w, httptest.NewRequest(http.MethodGet, p.URL(), nil))
	csrf := csrfCookieFrom(w)
	if csrf == "" {
		t.Fatal("页面应下发 CSRF cookie")
	}

	form := url.Values{}
	form.Set("_csrf", csrf)
	form.Set("post_id", "1")
	form.Set("content", "登录用户身份的评论")
	req := httptest.NewRequest(http.MethodPost, "/comments", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.AddCookie(&http.Cookie{Name: "cms_csrf", Value: csrf})
	req.AddCookie(&http.Cookie{Name: sessionCookie, Value: sess.Token})
	w = httptest.NewRecorder()
	a.router.ServeHTTP(w, req)
	if w.Code != http.StatusFound {
		t.Fatalf("提交评论应 302，实际 %d：%s", w.Code, truncateRunes(w.Body.String(), 200))
	}

	var cm Comment
	if err := a.db.Where("content = ?", "登录用户身份的评论").First(&cm).Error; err != nil {
		t.Fatalf("评论未写入: %v", err)
	}
	if cm.UserID == nil || *cm.UserID != u.ID {
		t.Fatalf("评论应关联用户 %d，实际 %v", u.ID, cm.UserID)
	}
	if cm.AuthorName != "Heidi" || cm.AuthorEmail != "heidi@example.com" {
		t.Fatalf("评论应使用账号资料，实际 %q / %q", cm.AuthorName, cm.AuthorEmail)
	}

	if err := a.db.Model(&cm).Update("status", StatusApproved).Error; err != nil {
		t.Fatal(err)
	}
	w = httptest.NewRecorder()
	a.router.ServeHTTP(w, httptest.NewRequest(http.MethodGet, p.URL(), nil))
	body := w.Body.String()
	if !strings.Contains(body, `href="/u/heidi"`) {
		t.Fatal("评论作者应链接到资料页")
	}
	if !strings.Contains(body, "编辑") {
		t.Fatal("评论应显示身份徽章")
	}
}
