package cms

import (
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
)

// 可选图标：模板按值渲染对应的内联 SVG。
var menuIcons = []struct {
	Value string
	Label string
}{
	{"home", "首页"},
	{"search", "搜索"},
	{"page", "页面"},
	{"feed", "订阅"},
	{"community", "社区"},
	{"link", "普通链接"},
}

func validMenuIcon(icon string) bool {
	for _, it := range menuIcons {
		if it.Value == icon {
			return true
		}
	}
	return false
}

// MenuNode 是菜单树的一层节点：Children 为空表示普通菜单项。
type MenuNode struct {
	MenuItem
	Children []*MenuNode
	Depth    int
	Open     bool
}

// buildMenuTree 把扁平列表按 ParentID 组装成两层树，同级保持传入顺序。
func buildMenuTree(items []MenuItem) []*MenuNode {
	nodes := make(map[uint]*MenuNode, len(items))
	roots := make([]*MenuNode, 0, len(items))
	for i := range items {
		node := &MenuNode{MenuItem: items[i]}
		nodes[items[i].ID] = node
	}
	for i := range items {
		node := nodes[items[i].ID]
		parentID := items[i].ParentID
		if parentID == nil || *parentID == 0 {
			roots = append(roots, node)
			continue
		}
		parent, ok := nodes[*parentID]
		if !ok || parent.ParentID != nil {
			// 父级不存在或父级本身是子菜单（只支持两级）：降级为顶层。
			roots = append(roots, node)
			continue
		}
		parent.Children = append(parent.Children, node)
	}
	for _, node := range roots {
		for _, child := range node.Children {
			child.Depth = 1
		}
	}
	return roots
}

func (a *App) adminMenus(c *gin.Context) {
	var items []MenuItem
	if err := a.db.Order("sort_order asc, id asc").Find(&items).Error; err != nil {
		a.SetFlash(c, "error", "读取菜单失败")
	}

	var editing *MenuItem
	if id := parseUint(c.Query("edit")); id > 0 {
		var m MenuItem
		if err := a.db.First(&m, id).Error; err == nil {
			editing = &m
		}
	}

	var parents []MenuItem
	for _, it := range items {
		if it.ParentID == nil {
			parents = append(parents, it)
		}
	}

	a.adminRender(c, http.StatusOK, "admin/menus", gin.H{
		"title":   "菜单",
		"active":  "menus",
		"tree":    buildMenuTree(items),
		"total":   len(items),
		"editing": editing,
		"parents": parents,
		"icons":   menuIcons,
	})
}

func (a *App) adminMenuSave(c *gin.Context) {
	id := parseUint(c.PostForm("id"))
	label := strings.TrimSpace(c.PostForm("label"))
	link := strings.TrimSpace(c.PostForm("url"))
	icon := c.PostForm("icon")
	sortOrder := atoiDefault(c.PostForm("sort_order"), 0)
	visible := c.PostForm("visible") == "1"
	blank := c.PostForm("blank") == "1"
	parentID := parseUint(c.PostForm("parent_id"))

	if !validMenuIcon(icon) {
		icon = "link"
	}

	if label == "" || link == "" {
		a.SetFlash(c, "error", "菜单名称和链接都不能为空")
		c.Redirect(http.StatusFound, backURL(c, "/admin/menus"))
		return
	}
	if !isLocalPath(link) && !strings.HasPrefix(link, "http://") && !strings.HasPrefix(link, "https://") && !strings.HasPrefix(link, "mailto:") {
		a.SetFlash(c, "error", "链接需要以 / 开头，或是完整的 http(s) 地址")
		c.Redirect(http.StatusFound, backURL(c, "/admin/menus"))
		return
	}

	if parentID > 0 {
		var parent MenuItem
		if err := a.db.First(&parent, parentID).Error; err != nil {
			a.SetFlash(c, "error", "上级菜单不存在")
			c.Redirect(http.StatusFound, backURL(c, "/admin/menus"))
			return
		}
		if parent.ParentID != nil {
			a.SetFlash(c, "error", "只支持两级菜单，上级本身不能是子菜单")
			c.Redirect(http.StatusFound, backURL(c, "/admin/menus"))
			return
		}
		if id > 0 && parent.ID == id {
			a.SetFlash(c, "error", "上级菜单不能是自己")
			c.Redirect(http.StatusFound, backURL(c, "/admin/menus"))
			return
		}
	}

	if id > 0 {
		var m MenuItem
		if err := a.db.First(&m, id).Error; err != nil {
			a.SetFlash(c, "error", "菜单项不存在")
			c.Redirect(http.StatusFound, "/admin/menus")
			return
		}

		// 带子菜单的项不能挂到别的菜单下面，否则会变成三级。
		var children int64
		a.db.Model(&MenuItem{}).Where("parent_id = ?", m.ID).Count(&children)
		if children > 0 && parentID > 0 {
			a.SetFlash(c, "error", "该项下面还有子菜单，不能移动为子菜单")
			c.Redirect(http.StatusFound, "/admin/menus?edit="+c.PostForm("id"))
			return
		}

		m.Label = label
		m.URL = link
		m.Icon = icon
		m.Visible = visible
		m.Blank = blank
		if parentID > 0 {
			m.ParentID = &parentID
		} else {
			m.ParentID = nil
		}
		if sortOrder > 0 {
			m.SortOrder = sortOrder
		}
		if err := a.db.Save(&m).Error; err != nil {
			a.SetFlash(c, "error", "保存失败："+err.Error())
			c.Redirect(http.StatusFound, "/admin/menus?edit="+c.PostForm("id"))
			return
		}
		a.SetFlash(c, "success", "菜单项已更新")
	} else {
		if sortOrder <= 0 {
			sortOrder = a.nextMenuSortOrder(parentID)
		}
		item := MenuItem{
			Label:     label,
			URL:       link,
			Icon:      icon,
			SortOrder: sortOrder,
			Visible:   visible,
			Blank:     blank,
		}
		if parentID > 0 {
			item.ParentID = &parentID
		}
		if err := a.db.Create(&item).Error; err != nil {
			a.SetFlash(c, "error", "新增失败："+err.Error())
			c.Redirect(http.StatusFound, "/admin/menus")
			return
		}
		a.SetFlash(c, "success", "已添加菜单项")
	}

	c.Redirect(http.StatusFound, "/admin/menus")
}

// nextMenuSortOrder 取同一层级最大排序值 + 10。
func (a *App) nextMenuSortOrder(parentID uint) int {
	q := a.db.Model(&MenuItem{})
	if parentID > 0 {
		q = q.Where("parent_id = ?", parentID)
	} else {
		q = q.Where("parent_id IS NULL")
	}
	var maxSort int
	q.Select("coalesce(max(sort_order), 0)").Scan(&maxSort)
	return maxSort + 10
}

func (a *App) adminMenuDelete(c *gin.Context) {
	id := parseUint(c.Param("id"))
	// 删除父级时，子菜单一并提升为顶层，避免留下孤儿节点。
	a.db.Model(&MenuItem{}).Where("parent_id = ?", id).Update("parent_id", nil)
	if err := a.db.Delete(&MenuItem{}, id).Error; err != nil {
		a.SetFlash(c, "error", "删除失败")
	} else {
		a.SetFlash(c, "success", "菜单项已删除")
	}
	c.Redirect(http.StatusFound, backURL(c, "/admin/menus"))
}

// adminMenuMove 在同级内上移/下移，交换后按 10 递增重新编号。
func (a *App) adminMenuMove(c *gin.Context) {
	id := parseUint(c.Param("id"))
	dir := c.Query("dir")

	var items []MenuItem
	if err := a.db.Order("sort_order asc, id asc").Find(&items).Error; err != nil {
		a.SetFlash(c, "error", "读取菜单失败")
		c.Redirect(http.StatusFound, "/admin/menus")
		return
	}

	idx := -1
	for i := range items {
		if items[i].ID == id {
			idx = i
			break
		}
	}
	if idx < 0 {
		c.Redirect(http.StatusFound, "/admin/menus")
		return
	}

	siblings := make([]int, 0, len(items))
	for i := range items {
		sameParent := (items[i].ParentID == nil && items[idx].ParentID == nil) ||
			(items[i].ParentID != nil && items[idx].ParentID != nil && *items[i].ParentID == *items[idx].ParentID)
		if sameParent {
			siblings = append(siblings, i)
		}
	}

	pos := -1
	for i, itemIdx := range siblings {
		if itemIdx == idx {
			pos = i
			break
		}
	}
	target := pos - 1
	if dir == "down" {
		target = pos + 1
	}
	if pos >= 0 && target >= 0 && target < len(siblings) {
		first, second := siblings[pos], siblings[target]
		items[first], items[second] = items[second], items[first]
		for i, itemIdx := range siblings {
			a.db.Model(&MenuItem{}).Where("id = ?", items[itemIdx].ID).Update("sort_order", (i+1)*10)
		}
	}

	c.Redirect(http.StatusFound, "/admin/menus")
}

type menuOrderItem struct {
	ID       uint `json:"id"`
	ParentID uint `json:"parent_id"`
}

// adminMenuReorder 接收拖拽后的顺序：数组按同级视觉顺序排列，parent_id 表示归组。
func (a *App) adminMenuReorder(c *gin.Context) {
	var payload []menuOrderItem
	if err := c.ShouldBindJSON(&payload); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"ok": false, "error": "参数格式不正确"})
		return
	}

	var all []MenuItem
	if err := a.db.Find(&all).Error; err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"ok": false, "error": "读取菜单失败"})
		return
	}
	byID := make(map[uint]MenuItem, len(all))
	for _, it := range all {
		byID[it.ID] = it
	}
	hasChildren := make(map[uint]bool, len(all))
	for _, it := range all {
		if it.ParentID != nil {
			hasChildren[*it.ParentID] = true
		}
	}

	seen := make(map[uint]bool, len(payload))
	counters := make(map[uint]int)
	for _, item := range payload {
		menu, ok := byID[item.ID]
		if !ok || seen[item.ID] {
			c.JSON(http.StatusBadRequest, gin.H{"ok": false, "error": "菜单项不存在或重复"})
			return
		}
		seen[item.ID] = true
		if item.ParentID == item.ID {
			c.JSON(http.StatusBadRequest, gin.H{"ok": false, "error": "上级菜单不能是自己"})
			return
		}
		if item.ParentID > 0 {
			parent, ok := byID[item.ParentID]
			if !ok {
				c.JSON(http.StatusBadRequest, gin.H{"ok": false, "error": "上级菜单不存在"})
				return
			}
			if parent.ParentID != nil {
				c.JSON(http.StatusBadRequest, gin.H{"ok": false, "error": "只支持两级菜单"})
				return
			}
			if hasChildren[item.ID] {
				c.JSON(http.StatusBadRequest, gin.H{"ok": false, "error": "含有子菜单的项不能移到其他菜单下"})
				return
			}
		}
		counters[item.ParentID]++
		var parent *uint
		if item.ParentID > 0 {
			pid := item.ParentID
			parent = &pid
		}
		if err := a.db.Model(&MenuItem{}).Where("id = ?", menu.ID).Updates(map[string]any{
			"parent_id":  parent,
			"sort_order": counters[item.ParentID] * 10,
		}).Error; err != nil {
			c.JSON(http.StatusInternalServerError, gin.H{"ok": false, "error": "保存失败"})
			return
		}
	}

	c.JSON(http.StatusOK, gin.H{"ok": true})
}
