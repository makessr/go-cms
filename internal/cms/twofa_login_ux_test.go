package cms

import (
	"net/http"
	"strings"
	"testing"
)

// 开启两步验证后，密码登录应停在「第 2 步」验证码页，而不是直接进入后台。
func TestTwoFactorLoginShowsSecondStep(t *testing.T) {
	a, u, _ := newRecoveryTestApp(t)
	enable2FA(t, a, u)

	w := loginAdminFromIP(t, a, "10.9.9.9", u.Username, "SuperSecret1")
	if w.Code != http.StatusOK {
		t.Fatalf("密码正确时应返回验证码页 200，实际 %d", w.Code)
	}
	body := w.Body.String()
	if !strings.Contains(body, "第 2 步 / 共 2 步") {
		t.Fatal("验证码页应标出「第 2 步 / 共 2 步」")
	}
	if !strings.Contains(body, `name="pending"`) {
		t.Fatal("验证码页应携带 pending 令牌")
	}
	if strings.Contains(body, `name="password"`) {
		t.Fatal("第二步不应再显示密码框")
	}
	if strings.Contains(body, `name="username"`) {
		t.Fatal("第二步不应再显示用户名框")
	}
}

// 后台用户列表应展示每个账号的两步验证状态。
func TestAdminUserListShowsTwoFactorStatus(t *testing.T) {
	a, u, sess := newRecoveryTestApp(t)
	enable2FA(t, a, u)

	w := getWithSession(t, a, "/admin/users", sess.Token)
	if w.Code != http.StatusOK {
		t.Fatalf("用户列表应 200，实际 %d", w.Code)
	}
	body := w.Body.String()
	if !strings.Contains(body, "两步验证") {
		t.Fatal("用户列表应有「两步验证」列")
	}
	if !strings.Contains(body, "已开启") {
		t.Fatal("开启了 2FA 的账号应显示「已开启」")
	}
}

// 管理员未开启两步验证时，仪表盘给出开启提醒；开启后提醒消失。
func TestDashboardRemindsAdminWithoutTwoFactor(t *testing.T) {
	a, u, sess := newRecoveryTestApp(t)

	body := getWithSession(t, a, "/admin", sess.Token).Body.String()
	if !strings.Contains(body, "建议前往") || !strings.Contains(body, "开启两步验证") {
		t.Fatal("未开启 2FA 的管理员应在仪表盘看到提醒")
	}

	enable2FA(t, a, u)
	body = getWithSession(t, a, "/admin", sess.Token).Body.String()
	if strings.Contains(body, "建议前往") {
		t.Fatal("开启 2FA 后提醒应消失")
	}
}
