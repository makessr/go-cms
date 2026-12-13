package cms

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
)

// adminGetAsRole 用指定角色登录后访问后台地址，返回状态码。
func adminGetAsRole(t *testing.T, a *App, role, path string) int {
	t.Helper()
	return adminRequestAsRole(t, a, role, path).Code
}

// adminRequestAsRole 同 adminGetAsRole，但返回完整响应体，供需要检查页面的用例使用。
func adminRequestAsRole(t *testing.T, a *App, role, path string) *httptest.ResponseRecorder {
	t.Helper()
	u := User{
		Username:    role + "-" + randomHex(3),
		DisplayName: role,
		Email:       randomHex(3) + "@example.com",
		Role:        role,
	}
	if err := a.db.Create(&u).Error; err != nil {
		t.Fatalf("创建 %s 失败: %v", role, err)
	}
	token := role + "-session-" + randomHex(8)
	if err := a.db.Create(&Session{Token: token, UserID: u.ID, ExpiresAt: time.Now().Add(time.Hour)}).Error; err != nil {
		t.Fatalf("创建会话失败: %v", err)
	}
	req := httptest.NewRequest(http.MethodGet, path, nil)
	req.AddCookie(&http.Cookie{Name: sessionCookie, Value: token})
	w := httptest.NewRecorder()
	a.router.ServeHTTP(w, req)
	return w
}

// 商品、订单、优惠券、报表涉及价格与收货信息，作者/编辑不应能进。
func TestShopAdminRoutesForbidNonAdmin(t *testing.T) {
	a := newTestApp(t)
	setupShopRouter(t, a)

	paths := []string{"/admin/shop", "/admin/orders", "/admin/coupons", "/admin/reports"}
	for _, path := range paths {
		if code := adminGetAsRole(t, a, RoleAuthor, path); code != http.StatusForbidden {
			t.Fatalf("作者访问 %s 状态码 = %d，期望 403", path, code)
		}
		if code := adminGetAsRole(t, a, RoleAdmin, path); code == http.StatusForbidden {
			t.Fatalf("管理员访问 %s 被 403 拒绝", path)
		}
	}
}

// 写请求失败（校验失败、无权限）不应清空全站缓存。
func TestCacheBustOnlyOnSuccessfulWrite(t *testing.T) {
	a := newTestApp(t)
	gin.SetMode(gin.TestMode)

	r := gin.New()
	r.Use(a.cacheBustMiddleware())
	r.GET("/read", func(c *gin.Context) { c.String(http.StatusOK, "ok") })
	r.POST("/fail", func(c *gin.Context) { c.String(http.StatusForbidden, "no") })
	r.POST("/ok", func(c *gin.Context) { c.String(http.StatusOK, "ok") })

	before := a.cache.Generation()
	r.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/read", nil))
	r.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/fail", nil))
	if got := a.cache.Generation(); got != before {
		t.Fatalf("失败写请求不应清缓存，代号 %d → %d", before, got)
	}
	r.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/ok", nil))
	if got := a.cache.Generation(); got != before+1 {
		t.Fatalf("成功写请求应清缓存，代号 %d → %d", before, got)
	}
}

// 设置页必须能渲染出「可信反向代理」字段，否则该配置只能改数据库。
func TestAdminSettingsRendersTrustedProxiesField(t *testing.T) {
	a := newTestApp(t)
	setupShopRouter(t, a)
	body := adminRequestAsRole(t, a, RoleAdmin, "/admin/settings").Body.String()
	if !strings.Contains(body, "可信反向代理") || !strings.Contains(body, `name="trusted_proxies"`) {
		t.Fatalf("设置页没有渲染可信代理字段")
	}
}
