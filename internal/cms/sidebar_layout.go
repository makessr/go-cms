package cms

import (
	"sort"
	"strconv"
	"strings"
)

// sidebarModuleKeys 是右栏可用模块的固定集合与默认顺序。
var sidebarModuleKeys = []string{"announce", "stats", "hot", "replies", "subscribe"}

// defaultSidebarLayout 返回「公告 → 概览 → 热门 → 回复 → 订阅」。
func defaultSidebarLayout() string {
	parts := make([]string, 0, len(sidebarModuleKeys))
	for i, key := range sidebarModuleKeys {
		parts = append(parts, key+":"+strconv.Itoa(i+1))
	}
	return strings.Join(parts, ",")
}

// parseSidebarLayout 把「key:order,key:order」解析成按顺序排列的模块 key 列表。
// raw 为空表示沿用默认；raw 为 "none" 表示该页面类型不显示任何模块。
func parseSidebarLayout(raw string) []string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		raw = defaultSidebarLayout()
	}
	if raw == "none" {
		return nil
	}

	type entry struct {
		key   string
		order int
		pos   int
	}
	known := make(map[string]int, len(sidebarModuleKeys))
	for i, key := range sidebarModuleKeys {
		known[key] = i
	}
	seen := make(map[string]bool, len(sidebarModuleKeys))
	entries := make([]entry, 0, len(sidebarModuleKeys))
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
	"announce":  "站点公告",
	"stats":     "站点概览",
	"hot":       "热门阅读",
	"replies":   "最新回复",
	"subscribe": "订阅卡片",
}

// sidebarLayoutForms 为设置页准备四类页面的右栏配置。
func (a *App) sidebarLayoutForms() []sidebarLayoutForm {
	site := a.SiteSettings()
	defs := []struct {
		key, label, hint string
	}{
		{"home", "首页", "站点首页与分页列表"},
		{"post", "文章页", "单篇文章的详情页"},
		{"page", "独立页面", "例如「关于本站」"},
		{"archive", "分类 / 标签 / 搜索", "归档类列表页"},
	}
	forms := make([]sidebarLayoutForm, 0, len(defs))
	for _, d := range defs {
		parsed := parseSidebarLayout(site.SidebarLayouts[d.key])
		// 已启用的模块按存储顺序排前面，未启用的按固定顺序接在后面；
		// ↑↓ 只改这一份顺序号，提交时由 sidebarLayoutValue 重新解析。
		mods := make([]sidebarLayoutModule, 0, len(sidebarModuleKeys))
		seen := make(map[string]bool, len(sidebarModuleKeys))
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
		for _, key := range sidebarModuleKeys {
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
