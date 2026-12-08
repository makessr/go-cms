package cms

import "testing"

func menuPtr(id uint) *uint { return &id }

func TestBuildMenuTreeGroupsChildren(t *testing.T) {
	items := []MenuItem{
		{ID: 1, Label: "首页", SortOrder: 10},
		{ID: 2, Label: "社区", SortOrder: 20},
		{ID: 3, Label: "社区指南", ParentID: menuPtr(2), SortOrder: 10},
		{ID: 4, Label: "活动", ParentID: menuPtr(2), SortOrder: 20},
		{ID: 5, Label: "关于", SortOrder: 30},
	}

	tree := buildMenuTree(items)
	if len(tree) != 3 {
		t.Fatalf("顶层数量 = %d，期望 3", len(tree))
	}
	if tree[1].Label != "社区" || len(tree[1].Children) != 2 {
		t.Fatalf("社区节点不正确：%+v", tree[1])
	}
	if tree[1].Children[0].Label != "社区指南" || tree[1].Children[1].Label != "活动" {
		t.Fatalf("子菜单顺序不正确：%+v", tree[1].Children)
	}
	for _, child := range tree[1].Children {
		if child.Depth != 1 {
			t.Fatalf("子菜单 Depth = %d，期望 1", child.Depth)
		}
	}
	if tree[0].Depth != 0 {
		t.Fatalf("顶层 Depth = %d，期望 0", tree[0].Depth)
	}
}

func TestBuildMenuTreePromotesOrphan(t *testing.T) {
	tree := buildMenuTree([]MenuItem{
		{ID: 1, Label: "首页"},
		{ID: 2, Label: "孤儿", ParentID: menuPtr(99)},
	})
	if len(tree) != 2 {
		t.Fatalf("父级缺失时应提升为顶层，实际 %d", len(tree))
	}
}

func TestBuildMenuTreeRejectsThirdLevel(t *testing.T) {
	items := []MenuItem{
		{ID: 1, Label: "社区"},
		{ID: 2, Label: "子项", ParentID: menuPtr(1)},
		{ID: 3, Label: "孙项", ParentID: menuPtr(2)},
	}
	tree := buildMenuTree(items)
	if len(tree[0].Children) != 1 {
		t.Fatalf("社区应只有 1 个子项，实际 %d", len(tree[0].Children))
	}
	if tree[0].Children[0].Label != "子项" {
		t.Fatalf("子项不匹配：%+v", tree[0].Children[0])
	}
	if len(tree) != 2 || tree[1].Label != "孙项" {
		t.Fatalf("第三级应被提升为顶层：%+v", tree)
	}
}

func TestMenuActiveMatchesLocalPath(t *testing.T) {
	cases := []struct {
		current, target string
		want            bool
	}{
		{"/community", "/community", true},
		{"/community/", "/community", true},
		{"/page/about", "/page/about/", true},
		{"/community/q/1", "/community", false},
		{"/archives/a", "https://example.com", false},
	}
	for _, c := range cases {
		if got := menuActive(c.current, c.target); got != c.want {
			t.Fatalf("menuActive(%q, %q) = %v, want %v", c.current, c.target, got, c.want)
		}
	}
}
