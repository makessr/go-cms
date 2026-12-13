package cms

import (
	"sort"
	"strconv"
	"strings"
)

// sidebarModuleKeys 是右栏可用模块的固定集合与默认顺序（常规页面）。
var sidebarModuleKeys = []string{"announce", "stats", "hot", "replies", "subscribe", "post_tags"}

// shopSidebarModuleKeys / communitySidebarModuleKeys 是商城与社区页各自的模块集合。
var shopSidebarModuleKeys = []string{"hot_products", "cart", "announce", "subscribe"}

var communitySidebarModuleKeys = []string{"hot_questions", "stats", "tags", "ranking", "ask", "announce"}

// sidebarModuleKeysFor 返回某类页面可用的模块 key。
func sidebarModuleKeysFor(pageType string) []string {
	switch pageType {
	case "shop":
		return shopSidebarModuleKeys
	case "community":
		return communitySidebarModuleKeys
	}
	return sidebarModuleKeys
}

// defaultSidebarLayout 返回该类页面的默认顺序（模块全集按定义顺序编号）。
func defaultSidebarLayout(pageType string) string {
	keys := sidebarModuleKeysFor(pageType)
	parts := make([]string, 0, len(keys))
	for i, key := range keys {
		// 独立页面默认不挂标签云，需要时仍可在后台勾选。
		if pageType == "page" && key == "post_tags" {
			continue
		}
		parts = append(parts, key+":"+strconv.Itoa(i+1))
	}
	return strings.Join(parts, ",")
}

// parseSidebarLayout 把「key:order,key:order」解析成按顺序排列的模块 key 列表。
// raw 为空表示沿用默认；raw 为 "none" 表示该页面类型不显示任何模块。
func parseSidebarLayout(pageType, raw string) []string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		raw = defaultSidebarLayout(pageType)
	}
	if raw == "none" {
		return nil
	}

	type entry struct {
		key   string
		order int
		pos   int
	}
	keys := sidebarModuleKeysFor(pageType)
	known := make(map[string]int, len(keys))
	for i, key := range keys {
		known[key] = i
	}
	seen := make(map[string]bool, len(keys))
	entries := make([]entry, 0, len(keys))
	for _, part := range strings.Split(raw, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		key, orderText, ok := strings.Cut(part, ":")
		key = strings.TrimSpace(key)
		pos, valid := known[key]
		if !valid || seen[key] {
			continue
		}
		order := pos + 1
		if ok {
			if n, err := strconv.Atoi(strings.TrimSpace(orderText)); err == nil {
				order = n
			}
		}
		seen[key] = true
		entries = append(entries, entry{key: key, order: order, pos: pos})
	}
	sort.Slice(entries, func(i, j int) bool {
		if entries[i].order != entries[j].order {
			return entries[i].order < entries[j].order
		}
		return entries[i].pos < entries[j].pos
	})
	out := make([]string, 0, len(entries))
	for _, e := range entries {
		out = append(out, e.key)
	}
	return out
}

// sidebarLayoutModule 是管理界面里的一行：是否显示 + 排序号。
type sidebarLayoutModule struct {
	Key     string
	Label   string
	Enabled bool
	Order   int
}

// sidebarLayoutForm 是某一类页面的右栏配置。
type sidebarLayoutForm struct {
	Type    string
	Label   string
	Hint    string
	Modules []sidebarLayoutModule
}

var sidebarModuleLabels = map[string]string{
	"announce":      "站点公告",
	"stats":         "站点概览",
	"hot":           "热门阅读",
	"replies":       "最新回复",
	"subscribe":     "订阅卡片",
	"post_tags":     "标签",
	"hot_products":  "最热商品",
	"cart":          "购物车入口",
	"hot_questions": "最热帖子",
	"tags":          "热门标签",
	"ranking":       "贡献榜",
	"ask":           "提问卡片",
}

// sidebarLayoutForms 为设置页准备各类页面的右栏配置。
func (a *App) sidebarLayoutForms() []sidebarLayoutForm {
	site := a.SiteSettings()
	defs := []struct {
		key, label, hint string
	}{
		{"home", "首页", "站点首页与分页列表"},
		{"post", "文章页", "单篇文章的详情页"},
		{"page", "独立页面", "例如「关于本站」"},
		{"archive", "分类 / 标签 / 搜索", "归档类列表页"},
		{"shop", "商城", "商品列表、商品详情与购物车"},
		{"community", "社区", "问题列表与问题详情"},
	}
	forms := make([]sidebarLayoutForm, 0, len(defs))
	for _, d := range defs {
		keys := sidebarModuleKeysFor(d.key)
		parsed := parseSidebarLayout(d.key, site.SidebarLayouts[d.key])
		// 已启用的模块按存储顺序排前面，未启用的按固定顺序接在后面；
		// ↑↓ 只改这一份顺序号，提交时由 sidebarLayoutValue 重新解析。
		mods := make([]sidebarLayoutModule, 0, len(keys))
		seen := make(map[string]bool, len(keys))
		for _, key := range parsed {
			if seen[key] {
				continue
			}
			seen[key] = true
			mods = append(mods, sidebarLayoutModule{
				Key:     key,
				Label:   sidebarModuleLabels[key],
				Enabled: true,
				Order:   len(mods) + 1,
			})
		}
		for _, key := range keys {
			if seen[key] {
				continue
			}
			mods = append(mods, sidebarLayoutModule{
				Key:     key,
				Label:   sidebarModuleLabels[key],
				Enabled: false,
				Order:   len(mods) + 1,
			})
		}
		forms = append(forms, sidebarLayoutForm{Type: d.key, Label: d.label, Hint: d.hint, Modules: mods})
	}
	return forms
}
