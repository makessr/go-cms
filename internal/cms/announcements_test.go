package cms

import (
	"testing"
	"time"
)

func TestVisibleAnnouncementsFiltersAndOrders(t *testing.T) {
	app := newTestApp(t)
	now := time.Now()
	rows := []Announcement{
		{Title: "旧的", Visible: true, PublishedAt: now.Add(-2 * time.Hour)},
		{Title: "新的", Visible: true, PublishedAt: now.Add(-1 * time.Hour)},
		{Title: "隐藏", Visible: false, PublishedAt: now.Add(-3 * time.Hour)},
		{Title: "还没到点", Visible: true, PublishedAt: now.Add(2 * time.Hour)},
	}
	for i := range rows {
		if err := app.db.Create(&rows[i]).Error; err != nil {
			t.Fatalf("写入公告失败: %v", err)
		}
	}

	got := app.visibleAnnouncements()
	if len(got) != 2 {
		t.Fatalf("期望 2 条可见公告，实际 %d 条: %+v", len(got), got)
	}
	if got[0].Title != "新的" || got[1].Title != "旧的" {
		t.Fatalf("公告应按发布时间倒序: %q, %q", got[0].Title, got[1].Title)
	}
}

func TestVisibleAnnouncementsLimit(t *testing.T) {
	app := newTestApp(t)
	now := time.Now()
	for i := 0; i < announcementLimit+3; i++ {
		app.db.Create(&Announcement{Title: "公告", Visible: true, PublishedAt: now.Add(-time.Duration(i) * time.Minute)})
	}
	if got := len(app.visibleAnnouncements()); got != announcementLimit {
		t.Fatalf("最多返回 %d 条，实际 %d 条", announcementLimit, got)
	}
}

func TestMigrateLegacyAnnouncementRunsOnce(t *testing.T) {
	app := newTestApp(t)
	app.saveSettings(map[string]string{
		"announce_migrated": "0",
		"announce_title":    "老公告",
		"announce_content":  "<p>周六维护</p>",
		"announce_link":     "/archives/notice",
	})

	if err := app.migrateLegacyAnnouncement(); err != nil {
		t.Fatalf("首次迁移失败: %v", err)
	}
	var count int64
	app.db.Model(&Announcement{}).Count(&count)
	if count != 1 {
		t.Fatalf("期望迁移出 1 条公告，实际 %d 条", count)
	}

	var ann Announcement
	app.db.First(&ann)
	if ann.Title != "老公告" || ann.Body != "<p>周六维护</p>" || ann.Link != "/archives/notice" || !ann.Visible {
		t.Fatalf("迁移内容不对: %+v", ann)
	}
	if app.setting("announce_content", "") != "" {
		t.Fatalf("迁移后应清空旧的 announce_content")
	}

	// 再跑一次不应重复创建，即使用户删光了公告。
	app.db.Where("1 = 1").Delete(&Announcement{})
	if err := app.migrateLegacyAnnouncement(); err != nil {
		t.Fatalf("第二次迁移失败: %v", err)
	}
	app.db.Model(&Announcement{}).Count(&count)
	if count != 0 {
		t.Fatalf("迁移只应执行一次，实际又创建了 %d 条", count)
	}
}

func TestMigrateLegacyAnnouncementWithoutContent(t *testing.T) {
	app := newTestApp(t)
	if err := app.migrateLegacyAnnouncement(); err != nil {
		t.Fatalf("空站点迁移失败: %v", err)
	}
	var count int64
	app.db.Model(&Announcement{}).Count(&count)
	if count != 0 {
		t.Fatalf("没有旧公告时不应创建记录，实际 %d 条", count)
	}
	if app.setting("announce_migrated", "") != "1" {
		t.Fatalf("迁移后应写入 announce_migrated 标记")
	}
}

func TestParseLocalDateTime(t *testing.T) {
	cases := map[string]bool{
		"2026-12-06T11:30": true,
		"2026-12-06 11:30": true,
		"2026-12-06":       true,
		"":                 false,
		"明天":               false,
		"2026-13-45T99:99": false,
	}
	for in, ok := range cases {
		got := parseLocalDateTime(in)
		if ok && got.IsZero() {
			t.Fatalf("parseLocalDateTime(%q) 应有结果", in)
		}
		if !ok && !got.IsZero() {
			t.Fatalf("parseLocalDateTime(%q) 应为零值，实际 %v", in, got)
		}
	}
}

func TestSidebarLayoutFormsFollowStoredOrder(t *testing.T) {
	app := newTestApp(t)
	app.saveSettings(map[string]string{"sidebar_layout_home": "subscribe:1,hot:2,stats:3"})

	forms := app.sidebarLayoutForms()
	var home *sidebarLayoutForm
	for i := range forms {
		if forms[i].Type == "home" {
			home = &forms[i]
		}
	}
	if home == nil {
		t.Fatal("缺少首页配置")
	}
	keys := make([]string, 0, len(home.Modules))
	for _, m := range home.Modules {
		keys = append(keys, m.Key)
	}
	if keys[0] != "subscribe" || keys[1] != "hot" || keys[2] != "stats" {
		t.Fatalf("设置页行顺序应跟着存储顺序，实际 %v", keys)
	}
}
