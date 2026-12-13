package cms

import "testing"

func TestRecordViewBatchesUntilFlush(t *testing.T) {
	a := newTestApp(t)
	u := User{Username: "views-" + randomHex(3), Email: randomHex(3) + "@example.com", Role: RoleAuthor}
	if err := a.db.Create(&u).Error; err != nil {
		t.Fatalf("创建作者失败: %v", err)
	}
	p := Post{Title: "浏览计数", Slug: "views-batch-" + randomHex(4), Type: TypePost, Status: StatusPublish, AuthorID: u.ID}
	if err := a.db.Create(&p).Error; err != nil {
		t.Fatalf("创建文章失败: %v", err)
	}

	if got := a.recordView(p.ID); got != 1 {
		t.Fatalf("第一次浏览显示增量 = %d，期望 1", got)
	}
	if got := a.recordView(p.ID); got != 2 {
		t.Fatalf("第二次浏览显示增量 = %d，期望 2", got)
	}

	var stored Post
	if err := a.db.First(&stored, p.ID).Error; err != nil {
		t.Fatalf("读取文章失败: %v", err)
	}
	if stored.Views != 0 {
		t.Fatalf("未达阈值不应落库，views = %d", stored.Views)
	}

	a.flushViewsNow()
	if err := a.db.First(&stored, p.ID).Error; err != nil {
		t.Fatalf("读取文章失败: %v", err)
	}
	if stored.Views != 2 {
		t.Fatalf("落库后 views = %d，期望 2", stored.Views)
	}
}
