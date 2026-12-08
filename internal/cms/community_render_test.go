package cms

import (
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
)

// TestCommunityPagesRender 用真实模板渲染社区各页面，防止模板字段名与结构体不一致导致的 500。
func TestCommunityPagesRender(t *testing.T) {
	a := newTestApp(t)
	chdirModuleRoot(t)
	if err := a.loadTemplates(); err != nil {
		t.Fatalf("加载模板失败: %v", err)
	}
	a.router = a.buildRouter()
	gin.SetMode(gin.TestMode)

	u := User{Username: "ivan", DisplayName: "Ivan", Email: "ivan@example.com", Role: RoleEditor, Avatar: "/uploads/ivan.webp"}
	if err := a.db.Create(&u).Error; err != nil {
		t.Fatal(err)
	}
	q := Question{
		Title:          "社区页面的模板字段怎么排查？",
		Content:        "想确认成员榜、贡献榜和问答页都能正常渲染。",
		AuthorID:       u.ID,
		Status:         StatusOpen,
		LastActivityAt: time.Now(),
	}
	if err := a.db.Create(&q).Error; err != nil {
		t.Fatal(err)
	}
	answer := Answer{
		QuestionID: q.ID,
		AuthorID:   u.ID,
		Content:    "用 httptest 跑一遍 buildRouter 的 GET 请求就能发现字段名不对。",
		Status:     StatusApproved,
	}
	if err := a.db.Create(&answer).Error; err != nil {
		t.Fatal(err)
	}
	if err := a.db.Create(&ForumComment{
		TargetType: "answer",
		TargetID:   answer.ID,
		AuthorID:   u.ID,
		Content:    "补充：模板字段名要和结构体保持一致。",
		Status:     StatusApproved,
	}).Error; err != nil {
		t.Fatal(err)
	}

	for _, path := range []string{"/community", "/community/tags", "/community/users", "/community/q/" + strconv.Itoa(int(q.ID))} {
		w := httptest.NewRecorder()
		a.router.ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))
		if w.Code != http.StatusOK {
			t.Fatalf("%s 状态 = %d：%s", path, w.Code, truncateRunes(w.Body.String(), 300))
		}
		if !strings.Contains(w.Body.String(), "Ivan") {
			t.Fatalf("%s 没有渲染出成员名字", path)
		}
	}
}
