package cms

import (
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
)

func newFormContext(t *testing.T, body string) *gin.Context {
	t.Helper()
	gin.SetMode(gin.TestMode)
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	req := httptest.NewRequest("POST", "/admin/settings", strings.NewReader(body))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	c.Request = req
	return c
}

func TestSettingsKVFromFormStorageFields(t *testing.T) {
	app := &App{}
	body := "site_title=拾光笔记&posts_per_page=12&storage_driver=s3" +
		"&storage_endpoint=acc.r2.cloudflarestorage.com&storage_region=auto" +
		"&storage_bucket=bucket&storage_access_key=AK&storage_secret_key=SK" +
		"&storage_public_base=https://cdn.example.com/&storage_path_style=1"
	kv := app.settingsKVFromForm(newFormContext(t, body))

	if kv["site_title"] != "拾光笔记" {
		t.Fatalf("站点标题解析错误: %q", kv["site_title"])
	}
	if kv["posts_per_page"] != "12" {
		t.Fatalf("每页文章数解析错误: %q", kv["posts_per_page"])
	}
	if kv["storage_driver"] != "s3" || kv["storage_bucket"] != "bucket" || kv["storage_access_key"] != "AK" {
		t.Fatalf("存储字段解析错误: %#v", kv)
	}
	if kv["storage_secret_key"] != "SK" {
		t.Fatalf("SecretKey 解析错误: %q", kv["storage_secret_key"])
	}
	if kv["storage_public_base"] != "https://cdn.example.com" {
		t.Fatalf("公开域名应去掉结尾斜杠: %q", kv["storage_public_base"])
	}
	if kv["storage_path_style"] != "1" {
		t.Fatalf("Path-Style 应为 1: %q", kv["storage_path_style"])
	}
}

func TestSettingsKVFromFormKeepsSecretWhenBlank(t *testing.T) {
	app := &App{}
	kv := app.settingsKVFromForm(newFormContext(t, "site_title=x&storage_driver=local&storage_secret_key="))
	if _, ok := kv["storage_secret_key"]; ok {
		t.Fatal("SecretKey 留空时不应出现在更新键里（应保持原值）")
	}

	kv2 := app.settingsKVFromForm(newFormContext(t, "site_title=x&storage_driver=bogus"))
	if kv2["storage_driver"] != "local" {
		t.Fatalf("非法驱动应回落到 local: %q", kv2["storage_driver"])
	}
}

func TestSettingsKVFromFormWidgetFields(t *testing.T) {
	app := &App{}
	body := "sidebar_hot_title=+推荐+&sidebar_hot_content=%3Cp%3Ehi%3C%2Fp%3E" +
		"&sidebar_stats_title=+档案+&sidebar_replies_enabled=1"
	kv := app.settingsKVFromForm(newFormContext(t, body))

	if kv["sidebar_hot_title"] != "推荐" {
		t.Fatalf("热门标题应去掉首尾空白: %q", kv["sidebar_hot_title"])
	}
	if kv["sidebar_hot_content"] != "<p>hi</p>" {
		t.Fatalf("自定义正文解析错误: %q", kv["sidebar_hot_content"])
	}
	if kv["sidebar_stats_title"] != "档案" {
		t.Fatalf("概览标题解析错误: %q", kv["sidebar_stats_title"])
	}
	if kv["sidebar_subscribe_title"] != "" || kv["sidebar_subscribe_content"] != "" {
		t.Fatalf("未提交的小部件应保存为空: %#v", kv)
	}
	if kv["sidebar_replies_enabled"] != "1" {
		t.Fatalf("小部件开关解析错误: %q", kv["sidebar_replies_enabled"])
	}
}

func TestSettingsKVFromFormBrandFields(t *testing.T) {
	app := &App{}
	body := "site_title=T&site_logo=/uploads/logo.webp&site_favicon=https://cdn.example.com/fav.png" +
		"&theme_content_width=1080"
	kv := app.settingsKVFromForm(newFormContext(t, body))
	if kv["site_logo"] != "/uploads/logo.webp" {
		t.Fatalf("Logo 解析错误: %q", kv["site_logo"])
	}
	if kv["site_favicon"] != "https://cdn.example.com/fav.png" {
		t.Fatalf("favicon 解析错误: %q", kv["site_favicon"])
	}
	if kv["theme_content_width"] != "1080" {
		t.Fatalf("页面宽度解析错误: %q", kv["theme_content_width"])
	}

	bad := app.settingsKVFromForm(newFormContext(t, "site_title=T&site_logo=javascript:alert(1)&theme_content_width=9999"))
	if bad["site_logo"] != "" {
		t.Fatalf("非法 Logo 应清空: %q", bad["site_logo"])
	}
	if bad["theme_content_width"] != "1200" {
		t.Fatalf("超范围宽度应回落 1200: %q", bad["theme_content_width"])
	}
}

func TestLocalAssetURL(t *testing.T) {
	cases := map[string]string{
		"":                             "",
		" /uploads/a.webp ":            "/uploads/a.webp",
		"https://cdn.example.com/a.js": "https://cdn.example.com/a.js",
		"http://example.com/x.png":     "http://example.com/x.png",
		"javascript:alert(1)":          "",
		"ftp://example.com/a.png":      "",
	}
	for in, want := range cases {
		if got := localAssetURL(in); got != want {
			t.Fatalf("localAssetURL(%q)=%q, 期望 %q", in, got, want)
		}
	}
}

func TestSettingsKVFromFormAnnounceAndFloat(t *testing.T) {
	app := &App{}
	body := "announce_enabled=1&announce_title=维护通知" +
		"&float_buttons_enabled=1&float1_label=社区&float1_url=%2Fcommunity&float2_label=订阅&float2_url=%2Ffeed.xml&float3_label=&float3_url="
	kv := app.settingsKVFromForm(newFormContext(t, body))

	if kv["announce_enabled"] != "1" || kv["announce_title"] != "维护通知" {
		t.Fatalf("announce basic fields wrong: %v", kv)
	}
	if kv["float1_label"] != "社区" || kv["float1_url"] != "/community" {
		t.Fatalf("float1 wrong: %q %q", kv["float1_label"], kv["float1_url"])
	}
	if kv["float3_url"] != "" {
		t.Fatalf("float3 should be empty: %q", kv["float3_url"])
	}

	m := map[string]string{
		"float1_label": "社区", "float1_url": "/community",
		"float2_url":   "/feed.xml",
		"float3_label": "空", "float3_url": "",
	}
	links := app.floatLinks(m)
	if len(links) != 2 {
		t.Fatalf("expected 2 links, got %d: %v", len(links), links)
	}
	if links[1].Label != "链接 2" {
		t.Fatalf("missing label fallback, got %q", links[1].Label)
	}
}

func TestSettingsKVFromFormCheckboxWithHiddenInput(t *testing.T) {
	app := &App{}
	// 浏览器会按 DOM 顺序同时提交隐藏域 0 与勾选的 1
	body := "announce_enabled=0&announce_enabled=1&sidebar_stats_enabled=0&sidebar_stats_enabled=1&comments_enabled=0"
	kv := app.settingsKVFromForm(newFormContext(t, body))

	if kv["announce_enabled"] != "1" {
		t.Fatalf("checked box should win, got %q", kv["announce_enabled"])
	}
	if kv["sidebar_stats_enabled"] != "1" {
		t.Fatalf("sidebar stats should stay on, got %q", kv["sidebar_stats_enabled"])
	}
	if kv["comments_enabled"] != "0" {
		t.Fatalf("unchecked box should be 0, got %q", kv["comments_enabled"])
	}
}
