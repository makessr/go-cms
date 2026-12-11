package cms

import (
	"testing"
	"time"
)

func stamp(t time.Time) *time.Time { return &t }

func TestAdjacentPostsSkipsDraftsAndPages(t *testing.T) {
	a := newTestApp(t)
	owner := User{Username: "adj" + randomHex(3), DisplayName: "作者", Email: randomHex(4) + "@example.com", Role: RoleAdmin}
	if err := a.db.Create(&owner).Error; err != nil {
		t.Fatalf("创建用户失败: %v", err)
	}

	base := time.Date(2026, 3, 1, 9, 0, 0, 0, time.UTC)
	mk := func(title, kind, status string, at *time.Time) Post {
		p := Post{
			Type: kind, Title: title, Slug: "adj-" + randomHex(5),
			Content: "正文", Status: status, AuthorID: owner.ID, PublishedAt: at,
		}
		if err := a.db.Create(&p).Error; err != nil {
			t.Fatalf("创建内容失败: %v", err)
		}
		return p
	}

	first := mk("最早", TypePost, StatusPublish, stamp(base))
	second := mk("中间", TypePost, StatusPublish, stamp(base.Add(time.Hour)))
	third := mk("最新", TypePost, StatusPublish, stamp(base.Add(2*time.Hour)))
	mk("草稿", TypePost, StatusDraft, stamp(base.Add(30*time.Minute)))
	mk("独立页面", TypePage, StatusPublish, stamp(base.Add(90*time.Minute)))

	// 中间这篇的上一篇/下一篇必须跨过草稿与独立页面。
	prev, next := a.adjacentPosts(&second)
	if prev == nil || prev.ID != first.ID {
		t.Fatalf("中间篇的上一篇应当是 %q，实际 %v", first.Title, prev)
	}
	if next == nil || next.ID != third.ID {
		t.Fatalf("中间篇的下一篇应当是 %q（跳过草稿和页面），实际 %v", third.Title, next)
	}

	// 第一条只可能往前为空或更早；往下必须正好是第二篇。
	prev, next = a.adjacentPosts(&first)
	if prev != nil && !prev.PublishedAt.Before(*first.PublishedAt) {
		t.Fatalf("第一篇的上一篇比它新: %q", prev.Title)
	}
	if next == nil || next.ID != second.ID {
		t.Fatalf("第一篇的下一篇应当是 %q，实际 %v", second.Title, next)
	}

	// 第三条往后可能是种子文章，但不会更早；往前必须正好是第二篇。
	prev, next = a.adjacentPosts(&third)
	if next != nil && !next.PublishedAt.After(*third.PublishedAt) {
		t.Fatalf("最后一篇的下一篇比它旧: %q", next.Title)
	}
	if prev == nil || prev.ID != second.ID {
		t.Fatalf("最后一篇的上一篇应当是 %q，实际 %v", second.Title, prev)
	}
}

func TestAdjacentPostsWithoutPublishedTime(t *testing.T) {
	a := newTestApp(t)
	owner := User{Username: "adj0" + randomHex(3), DisplayName: "作者", Email: randomHex(4) + "@example.com", Role: RoleAdmin}
	if err := a.db.Create(&owner).Error; err != nil {
		t.Fatalf("创建用户失败: %v", err)
	}
	p := Post{Type: TypePost, Title: "没有时间", Slug: "adj-none-" + randomHex(3), Content: "正文", Status: StatusPublish, AuthorID: owner.ID}
	if err := a.db.Create(&p).Error; err != nil {
		t.Fatalf("创建内容失败: %v", err)
	}
	if prev, next := a.adjacentPosts(&p); prev != nil || next != nil {
		t.Fatalf("没有发布时间时不应返回相邻文章，实际 prev=%v next=%v", prev, next)
	}
}
