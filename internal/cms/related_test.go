package cms

import (
	"testing"
	"time"
)

func mkRelatedPost(t *testing.T, a *App, owner User, title string, cat *uint, tags []Tag, at time.Time, status string, kind string) Post {
	t.Helper()
	p := Post{
		Type: kind, Title: title, Slug: "rel-" + randomHex(5), Content: "正文",
		Status: status, AuthorID: owner.ID, CategoryID: cat, Tags: tags, PublishedAt: stamp(at),
	}
	if err := a.db.Create(&p).Error; err != nil {
		t.Fatalf("创建内容失败: %v", err)
	}
	return p
}

func TestRelatedPostsPrefersCategoryThenTag(t *testing.T) {
	a := newTestApp(t)
	owner := User{Username: "rel" + randomHex(3), DisplayName: "作者", Email: randomHex(4) + "@example.com", Role: RoleAdmin}
	if err := a.db.Create(&owner).Error; err != nil {
		t.Fatalf("创建用户失败: %v", err)
	}
	catA := Category{Name: "设计", Slug: "design-" + randomHex(3)}
	catB := Category{Name: "技术", Slug: "tech-" + randomHex(3)}
	if err := a.db.Create(&catA).Error; err != nil {
		t.Fatalf("创建分类失败: %v", err)
	}
	if err := a.db.Create(&catB).Error; err != nil {
		t.Fatalf("创建分类失败: %v", err)
	}
	tagX := Tag{Name: "Go", Slug: "go-" + randomHex(3)}
	if err := a.db.Create(&tagX).Error; err != nil {
		t.Fatalf("创建标签失败: %v", err)
	}

	now := time.Now()
	cur := mkRelatedPost(t, a, owner, "当前文章", &catA.ID, []Tag{tagX}, now, StatusPublish, TypePost)
	sameNew := mkRelatedPost(t, a, owner, "同类较新", &catA.ID, nil, now.Add(-time.Hour), StatusPublish, TypePost)
	sameOld := mkRelatedPost(t, a, owner, "同类较旧", &catA.ID, nil, now.Add(-2*time.Hour), StatusPublish, TypePost)
	tagged := mkRelatedPost(t, a, owner, "跨类同标签", &catB.ID, []Tag{tagX}, now.Add(-3*time.Hour), StatusPublish, TypePost)
	mkRelatedPost(t, a, owner, "跨类无标签", &catB.ID, nil, now.Add(-4*time.Hour), StatusPublish, TypePost)
	mkRelatedPost(t, a, owner, "同类草稿", &catA.ID, nil, now.Add(-30*time.Minute), StatusDraft, TypePost)
	mkRelatedPost(t, a, owner, "同类页面", &catA.ID, nil, now.Add(-10*time.Minute), StatusPublish, TypePage)

	var loaded Post
	if err := a.db.Preload("Tags").First(&loaded, cur.ID).Error; err != nil {
		t.Fatalf("读取当前文章失败: %v", err)
	}

	got := a.relatedPosts(&loaded, 3)
	if len(got) != 3 {
		t.Fatalf("相关阅读应有 3 篇，实际 %d 篇", len(got))
	}
	if got[0].ID != sameNew.ID || got[1].ID != sameOld.ID {
		t.Fatalf("同分类文章应排在最前，实际 %v, %v", got[0].Title, got[1].Title)
	}
	if got[2].ID != tagged.ID {
		t.Fatalf("第 3 篇应是同标签文章，实际 %q", got[2].Title)
	}
	for _, p := range got {
		if p.ID == cur.ID {
			t.Fatal("相关阅读不应包含当前文章")
		}
		if p.Status != StatusPublish || p.Type != TypePost {
			t.Fatalf("相关阅读混入了草稿或页面: %q", p.Title)
		}
	}
}

func TestRelatedPostsFallsBackForUncategorized(t *testing.T) {
	a := newTestApp(t)
	owner := User{Username: "rel0" + randomHex(3), DisplayName: "作者", Email: randomHex(4) + "@example.com", Role: RoleAdmin}
	if err := a.db.Create(&owner).Error; err != nil {
		t.Fatalf("创建用户失败: %v", err)
	}
	tag := Tag{Name: "排版", Slug: "typo-" + randomHex(3)}
	if err := a.db.Create(&tag).Error; err != nil {
		t.Fatalf("创建标签失败: %v", err)
	}

	now := time.Now().Add(48 * time.Hour) // 排到种子内容前面，断言顺序不受安装示例影响
	cur := mkRelatedPost(t, a, owner, "未分类当前", nil, []Tag{tag}, now, StatusPublish, TypePost)
	tagged := mkRelatedPost(t, a, owner, "同标签文章", nil, []Tag{tag}, now.Add(-time.Hour), StatusPublish, TypePost)
	recent := mkRelatedPost(t, a, owner, "最新的文章", nil, nil, now.Add(-2*time.Hour), StatusPublish, TypePost)

	var loaded Post
	if err := a.db.Preload("Tags").First(&loaded, cur.ID).Error; err != nil {
		t.Fatalf("读取当前文章失败: %v", err)
	}

	got := a.relatedPosts(&loaded, 3)
	if len(got) < 2 {
		t.Fatalf("应至少回退到 2 篇候选，实际 %d 篇", len(got))
	}
	if got[0].ID != tagged.ID || got[1].ID != recent.ID {
		t.Fatalf("应先是同标签、再按时间补最新，实际 %q, %q", got[0].Title, got[1].Title)
	}
}

func TestRelatedPostsWithoutAnyCandidate(t *testing.T) {
	a := newTestApp(t)
	// 清掉安装时写入的示例内容，构造「站内只有一篇文章」的场景。
	for _, table := range []string{"comments", "post_revisions", "post_tags", "posts"} {
		if err := a.db.Exec("DELETE FROM " + table).Error; err != nil {
			t.Fatalf("清空 %s 失败: %v", table, err)
		}
	}
	owner := User{Username: "rel1" + randomHex(3), DisplayName: "作者", Email: randomHex(4) + "@example.com", Role: RoleAdmin}
	if err := a.db.Create(&owner).Error; err != nil {
		t.Fatalf("创建用户失败: %v", err)
	}
	cur := mkRelatedPost(t, a, owner, "唯一一篇", nil, nil, time.Now(), StatusPublish, TypePost)

	got := a.relatedPosts(&cur, 3)
	if len(got) != 0 {
		t.Fatalf("没有候选时不应返回内容，实际 %d 篇", len(got))
	}
}
