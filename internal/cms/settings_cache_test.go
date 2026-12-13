package cms

import "testing"

// 写配置后必须立刻能读到新值，不能等 60 秒 TTL 过期。
func TestSettingsSnapshotInvalidatedOnSave(t *testing.T) {
	a := newTestApp(t)

	_ = a.setting("site_title", "") // 先预热快照
	if err := a.saveSettings(map[string]string{"site_title": "新标题"}); err != nil {
		t.Fatalf("保存配置失败: %v", err)
	}
	if got := a.setting("site_title", ""); got != "新标题" {
		t.Fatalf("保存后读到 = %q，期望新值", got)
	}
	if got := a.settingsMap()["site_title"]; got != "新标题" {
		t.Fatalf("整表快照读到 = %q，期望新值", got)
	}
}

// 后台设置页保存前会校验可信代理，避免拼写错误静默落库。
func TestValidateTrustedProxies(t *testing.T) {
	valid := []string{"", "127.0.0.1", "127.0.0.1,::1", "10.0.0.0/8, 192.168.1.1", "2001:db8::/32"}
	for _, raw := range valid {
		if err := validateTrustedProxies(raw); err != nil {
			t.Fatalf("%q 应合法: %v", raw, err)
		}
	}
	for _, raw := range []string{"not-an-ip", "127.0.0.1,oops", "10.0.0.0/33"} {
		if err := validateTrustedProxies(raw); err == nil {
			t.Fatalf("%q 应被拒绝", raw)
		}
	}
}
