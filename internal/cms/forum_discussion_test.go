package cms

import (
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"
)

// TestQuestionDiscussionOnlyForAuthor 校验问题下的讨论只对提问者可见、可发布。
func TestQuestionDiscussionOnlyForAuthor(t *testing.T) {
	a := moderationTestApp(t)
	author, authorSess := moderationCreateUser(t, a, "disc_author", RoleMember)
	_, otherSess := moderationCreateUser(t, a, "disc_other", RoleMember)

	q := Question{
		Title:          "讨论区只给提问者看的测试问题",
		Content:        "这个问题用于验证讨论区的可见性与发布权限。",
		AuthorID:       author.ID,
		Status:         StatusOpen,
		LastActivityAt: time.Now(),
	}
	if err := a.db.Create(&q).Error; err != nil {
		t.Fatalf("创建问题失败: %v", err)
	}
	qPath := "/community/q/" + strconv.FormatUint(uint64(q.ID), 10)
	note := "这是一条只给提问者自己看的补充说明。"

	// 游客和其他登录用户都看不到讨论区。
	for _, sess := range []*Session{nil, otherSess} {
		body := moderationRequest(a, http.MethodGet, qPath, sess, nil).Body.String()
		if strings.Contains(body, `id="discussion"`) {
			t.Fatal("非提问者页面不应出现讨论区")
		}
	}

	// 其他用户直接提交也会被拒绝。
	if w := moderationRequest(a, http.MethodPost, "/community/comment", otherSess, url.Values{
		"target_type": {TargetQuestion},
		"target_id":   {strconv.FormatUint(uint64(q.ID), 10)},
		"content":     {note},
	}); w.Code != http.StatusFound {
		t.Fatalf("非提问者提交讨论返回 %d，期望 302", w.Code)
	}
	var count int64
	a.db.Model(&ForumComment{}).Where("target_type = ? AND target_id = ?", TargetQuestion, q.ID).Count(&count)
	if count != 0 {
		t.Fatalf("非提问者写入了 %d 条讨论，期望 0", count)
	}

	// 提问者可以发布，并且能在自己的页面看到。
	if w := moderationRequest(a, http.MethodPost, "/community/comment", authorSess, url.Values{
		"target_type": {TargetQuestion},
		"target_id":   {strconv.FormatUint(uint64(q.ID), 10)},
		"content":     {note},
	}); w.Code != http.StatusFound {
		t.Fatalf("提问者提交讨论返回 %d，期望 302", w.Code)
	}
	a.db.Model(&ForumComment{}).Where("target_type = ? AND target_id = ?", TargetQuestion, q.ID).Count(&count)
	if count != 1 {
		t.Fatalf("提问者的讨论条数为 %d，期望 1", count)
	}
	authorPage := moderationRequest(a, http.MethodGet, qPath, authorSess, nil).Body.String()
	if !strings.Contains(authorPage, note) || !strings.Contains(authorPage, `action="/community/comment"`) {
		t.Fatal("提问者页面没有显示自己发布的内容或发布表单")
	}

	// 开启审核后，提问者仍能看到自己待审的讨论，其他人依旧看不到。
	moderationSetReview(t, a, true)
	pendingNote := "这是一条待审核、只有提问者能先看到的补充说明。"
	if w := moderationRequest(a, http.MethodPost, "/community/comment", authorSess, url.Values{
		"target_type": {TargetQuestion},
		"target_id":   {strconv.FormatUint(uint64(q.ID), 10)},
		"content":     {pendingNote},
	}); w.Code != http.StatusFound {
		t.Fatalf("提问者提交待审讨论返回 %d，期望 302", w.Code)
	}
	authorPage = moderationRequest(a, http.MethodGet, qPath, authorSess, nil).Body.String()
	if !strings.Contains(authorPage, pendingNote) || !strings.Contains(authorPage, "审核中") {
		t.Fatal("提问者页面没有显示自己待审的讨论")
	}
	if body := moderationRequest(a, http.MethodGet, qPath, otherSess, nil).Body.String(); strings.Contains(body, pendingNote) {
		t.Fatal("其他用户不应看到待审讨论")
	}
}
