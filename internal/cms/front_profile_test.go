package cms

import (
	"bytes"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// newFrontProfileApp 建一个普通注册会员与会话的路由，用来测前台资料设置。
func newFrontProfileApp(t *testing.T) (*App, *User, string) {
	t.Helper()
	a := newTestApp(t)
	chdirModuleRoot(t)
	if err := a.loadTemplates(); err != nil {
		t.Fatalf("加载模板失败: %v", err)
	}
	a.router = a.buildRouter()

	u := User{Username: "avatar-member", DisplayName: "头像会员", Email: "avatar@example.com", Role: RoleMember}
	if err := a.db.Create(&u).Error; err != nil {
		t.Fatal(err)
	}
	token := "avatar-session-" + randomHex(6)
	sess := Session{Token: token, UserID: u.ID, ExpiresAt: time.Now().Add(time.Hour)}
	if err := a.db.Create(&sess).Error; err != nil {
		t.Fatal(err)
	}
	return a, &u, token
}

// frontAvatarCSRF 打开资料设置页并取回 CSRF 令牌。
func frontAvatarCSRF(t *testing.T, a *App, token string) string {
	t.Helper()
	w := getWithSession(t, a, "/settings/profile", token)
	if w.Code != http.StatusOK {
		t.Fatalf("资料设置页状态 = %d：%s", w.Code, truncateRunes(w.Body.String(), 200))
	}
	csrf := csrfCookieFrom(w)
	if csrf == "" {
		t.Fatal("资料设置页应下发 CSRF cookie")
	}
	return csrf
}

// postAvatarMultipart 用会员会话提交头像表单；remove 为真时提交移除按钮。
func postAvatarMultipart(t *testing.T, a *App, token, filename string, data []byte, remove bool) *httptest.ResponseRecorder {
	t.Helper()
	csrf := frontAvatarCSRF(t, a, token)

	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	if err := mw.WriteField("_csrf", csrf); err != nil {
		t.Fatal(err)
	}
	if remove {
		if err := mw.WriteField("remove_avatar", "1"); err != nil {
			t.Fatal(err)
		}
	} else {
		fw, err := mw.CreateFormFile("avatar_file", filename)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := fw.Write(data); err != nil {
			t.Fatal(err)
		}
	}
	if err := mw.Close(); err != nil {
		t.Fatal(err)
	}

	req := httptest.NewRequest(http.MethodPost, "/settings/profile/avatar", &buf)
	req.Header.Set("Content-Type", mw.FormDataContentType())
	req.AddCookie(&http.Cookie{Name: "cms_csrf", Value: csrf})
	req.AddCookie(&http.Cookie{Name: sessionCookie, Value: token})
	w := httptest.NewRecorder()
	a.router.ServeHTTP(w, req)
	return w
}

func TestFrontProfileSettingsRequiresLogin(t *testing.T) {
	a, _, _ := newFrontProfileApp(t)

	w := getWithSession(t, a, "/settings/profile", "")
	if w.Code != http.StatusFound {
		t.Fatalf("未登录应 302，实际 %d", w.Code)
	}
	if loc := w.Header().Get("Location"); !strings.Contains(loc, "/login?next=/settings/profile") {
		t.Fatalf("应跳转登录并带回跳地址，实际 %q", loc)
	}
}

func TestFrontProfileSettingsMemberUploadsAvatar(t *testing.T) {
	a, u, token := newFrontProfileApp(t)

	w := getWithSession(t, a, "/settings/profile", token)
	if w.Code != http.StatusOK {
		t.Fatalf("资料设置页状态 = %d：%s", w.Code, truncateRunes(w.Body.String(), 200))
	}
	body := w.Body.String()
	for _, part := range []string{"资料设置", `name="avatar_file"`, `class="file-pick"`, "上传头像", `href="/settings/profile"`} {
		if !strings.Contains(body, part) {
			t.Fatalf("资料设置页缺少 %q", part)
		}
	}

	w = getWithSession(t, a, "/u/avatar-member", token)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "编辑头像") {
		t.Fatalf("本人资料页应显示编辑头像入口，状态 %d", w.Code)
	}

	w = postAvatarMultipart(t, a, token, "me.png", buildPNG(t, 64, 64), false)
	if w.Code != http.StatusFound {
		t.Fatalf("上传头像应 302，实际 %d：%s", w.Code, truncateRunes(w.Body.String(), 200))
	}

	var got User
	if err := a.db.First(&got, u.ID).Error; err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(got.Avatar, "/uploads/") {
		t.Fatalf("会员头像应写入站内上传地址，实际 %q", got.Avatar)
	}

	w = getWithSession(t, a, "/settings/profile", token)
	if !strings.Contains(w.Body.String(), got.Avatar) {
		t.Fatalf("资料设置页应展示新头像 %q", got.Avatar)
	}
}

func TestFrontProfileAvatarRejectsNonImageAndKeepsOld(t *testing.T) {
	a, u, token := newFrontProfileApp(t)
	if err := a.db.Model(&User{}).Where("id = ?", u.ID).Update("avatar", "/uploads/old.webp").Error; err != nil {
		t.Fatal(err)
	}

	w := postAvatarMultipart(t, a, token, "resume.pdf", []byte("%PDF-1.4"), false)
	if w.Code != http.StatusFound {
		t.Fatalf("非法文件应 302 回原页，实际 %d", w.Code)
	}

	var got User
	if err := a.db.First(&got, u.ID).Error; err != nil {
		t.Fatal(err)
	}
	if got.Avatar != "/uploads/old.webp" {
		t.Fatalf("上传失败不应清空旧头像，实际 %q", got.Avatar)
	}
	var media int64
	a.db.Model(&Media{}).Count(&media)
	if media != 0 {
		t.Fatalf("非法头像不应产生媒体记录，实际 %d", media)
	}
}

func TestFrontProfileAvatarRemove(t *testing.T) {
	a, u, token := newFrontProfileApp(t)
	if err := a.db.Model(&User{}).Where("id = ?", u.ID).Update("avatar", "/uploads/old.webp").Error; err != nil {
		t.Fatal(err)
	}

	w := postAvatarMultipart(t, a, token, "", nil, true)
	if w.Code != http.StatusFound {
		t.Fatalf("移除头像应 302，实际 %d", w.Code)
	}

	var got User
	if err := a.db.First(&got, u.ID).Error; err != nil {
		t.Fatal(err)
	}
	if got.Avatar != "" {
		t.Fatalf("移除后头像应为空，实际 %q", got.Avatar)
	}
}
