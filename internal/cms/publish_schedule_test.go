package cms

import (
	"net/url"
	"strings"
	"testing"
	"time"
)

func TestPublishDuePostsPromotesScheduledOnly(t *testing.T) {
	a := newTestApp(t)
	owner := User{Username: "sched" + randomHex(3), DisplayName: "作者", Email: randomHex(4) + "@example.com", Role: RoleAdmin}
	if err := a.db.Create(&owner).Error; err != nil {
		t.Fatalf("创建用户失败: %v", err)
	}

	past := time.Now().Add(-time.Hour)
	future := time.Now().Add(time.Hour)
	mk := func(title, status string, at *time.Time) Post {
		p := Post{Type: TypePost, Title: title, Slug: "sched-" + randomHex(5), Content: "正文", Status: status, AuthorID: owner.ID, PublishedAt: at}
		if err := a.db.Create(&p).Error; err != nil {
			t.Fatalf("创建内容失败: %v", err)
		}
		return p
	}

	due := mk("到点", StatusScheduled, stamp(past))
	later := mk("未到点", StatusScheduled, stamp(future))
	draft := mk("草稿", StatusDraft, stamp(past))
	trashed := mk("回收站", StatusTrash, stamp(past))
	noTime := mk("没有时间", StatusScheduled, nil)

	n, err := a.publishDuePosts(time.Now())
	if err != nil {
		t.Fatalf("定时发布失败: %v", err)
	}
	if n != 1 {
		t.Fatalf("只应上线 1 条，实际 %d 条", n)
	}

	reload := func(id uint) Post {
		var p Post
		if err := a.db.First(&p, id).Error; err != nil {
			t.Fatalf("读取内容失败: %v", err)
		}
		return p
	}
	if got := reload(due.ID).Status; got != StatusPublish {
		t.Fatalf("到点的内容应变为已发布，实际 %q", got)
	}
	for _, tc := range []struct {
		name string
		id   uint
		want string
	}{
		{"未到点", later.ID, StatusScheduled},
		{"草稿", draft.ID, StatusDraft},
		{"回收站", trashed.ID, StatusTrash},
		{"没有时间", noTime.ID, StatusScheduled},
	} {
		if got := reload(tc.id).Status; got != tc.want {
			t.Fatalf("%s 的状态不该被改，want %q got %q", tc.name, tc.want, got)
		}
	}

	// 再跑一次不该重复计数。
	if n, err = a.publishDuePosts(time.Now()); err != nil || n != 0 {
		t.Fatalf("重复执行应无改动，n=%d err=%v", n, err)
	}
}

func TestAdminPostSaveScheduling(t *testing.T) {
	a := newTestApp(t)
	setupShopRouter(t, a)

	future := time.Now().Add(2 * time.Hour).Format("2006-01-02T15:04")
	form := url.Values{
		"type":         {"post"},
		"title":        {"定时稿"},
		"status":       {"scheduled"},
		"published_at": {future},
		"format":       {"markdown"},
		"content":      {"正文"},
		"slug":         {"sched-post"},
	}
	if w := adminPost(t, a, "/admin/posts/save", form); w.Code != 302 {
		t.Fatalf("定时保存应 302，实际 %d: %s", w.Code, w.Body.String())
	}
	var p Post
	if err := a.db.Where("title = ?", "定时稿").First(&p).Error; err != nil {
		t.Fatalf("定时稿未保存: %v", err)
	}
	if p.Status != StatusScheduled {
		t.Fatalf("状态应为 scheduled，实际 %q", p.Status)
	}
	if p.PublishedAt == nil || p.PublishedAt.Before(time.Now()) {
		t.Fatalf("发布时间应保留在未来，实际 %v", p.PublishedAt)
	}

	// 没填时间的定时发布应回表单并提示，而不是静默存成草稿。
	bad := url.Values{
		"type":    {"post"},
		"title":   {"定时稿无时间"},
		"status":  {"scheduled"},
		"format":  {"markdown"},
		"content": {"正文"},
	}
	w := adminPost(t, a, "/admin/posts/save", bad)
	if w.Code != 400 {
		t.Fatalf("缺时间的定时发布应 400，实际 %d", w.Code)
	}
	if !strings.Contains(w.Body.String(), "定时发布需要填写发布时间") {
		t.Fatalf("页面缺少提示文案")
	}

	// 时间已经过去则按立即发布处理。
	past := time.Now().Add(-2 * time.Hour).Format("2006-01-02T15:04")
	pastForm := url.Values{
		"type":         {"post"},
		"title":        {"过期定时稿"},
		"status":       {"scheduled"},
		"published_at": {past},
		"format":       {"markdown"},
		"content":      {"正文"},
	}
	if w := adminPost(t, a, "/admin/posts/save", pastForm); w.Code != 302 {
		t.Fatalf("过期定时应 302，实际 %d: %s", w.Code, w.Body.String())
	}
	var expired Post
	if err := a.db.Where("title = ?", "过期定时稿").First(&expired).Error; err != nil {
		t.Fatalf("过期定时稿未保存: %v", err)
	}
	if expired.Status != StatusPublish {
		t.Fatalf("时间已过应直接发布，实际 %q", expired.Status)
	}
}
