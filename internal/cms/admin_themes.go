package cms

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"
)

// themeInfo 是 themes/<名称>/theme.json 的内容，缺省时用目录名兜底。
type themeInfo struct {
	Name        string `json:"name"`
	Label       string `json:"label"`
	Description string `json:"description"`
	Version     string `json:"version"`
	Author      string `json:"author"`
}

// availableThemes 扫描 themes 目录，并始终包含内置的 default。
func availableThemes() []themeInfo {
	themes := []themeInfo{{
		Name:        "default",
		Label:       "默认主题",
		Description: "三栏卡片流，浅色底、蓝色主色，内置暗色模式。",
		Version:     "1.0.0",
		Author:      "内置",
	}}

	entries, err := os.ReadDir("themes")
	if err != nil {
		return themes
	}
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		name := entry.Name()
		info := themeInfo{Name: name, Label: name}
		raw, err := os.ReadFile(filepath.Join("themes", name, "theme.json"))
		if err == nil {
			var parsed themeInfo
			if json.Unmarshal(raw, &parsed) == nil {
				parsed.Name = name
				if parsed.Label == "" {
					parsed.Label = name
				}
				info = parsed
			}
		}
		themes = append(themes, info)
	}
	sort.SliceStable(themes, func(i, j int) bool {
		if themes[i].Name == "default" {
			return true
		}
		if themes[j].Name == "default" {
			return false
		}
		return themes[i].Name < themes[j].Name
	})
	return themes
}

// adminThemes 展示主题列表与外观设置。
func (a *App) adminThemes(c *gin.Context) {
	site := a.SiteSettings()
	a.adminRender(c, http.StatusOK, "admin/themes", gin.H{
		"title":   "主题",
		"active":  "themes",
		"themes":  availableThemes(),
		"current": site.Theme,
	})
}

// adminThemeActivate 切换主题并立即重新加载模板。
func (a *App) adminThemeActivate(c *gin.Context) {
	name := strings.TrimSpace(c.PostForm("theme"))
	if name == "" {
		name = "default"
	}
	valid := false
	for _, t := range availableThemes() {
		if t.Name == name {
			valid = true
			break
		}
	}
	if !valid {
		a.SetFlash(c, "error", "主题不存在："+name)
		c.Redirect(http.StatusFound, "/admin/themes")
		return
	}
	if err := a.saveSettings(map[string]string{"theme_name": name}); err != nil {
		a.SetFlash(c, "error", "保存失败："+err.Error())
		c.Redirect(http.StatusFound, "/admin/themes")
		return
	}
	if err := a.loadTemplates(); err != nil {
		a.SetFlash(c, "error", "主题模板解析失败，已切回默认："+err.Error())
		_ = a.saveSettings(map[string]string{"theme_name": "default"})
		_ = a.loadTemplates()
		c.Redirect(http.StatusFound, "/admin/themes")
		return
	}
	a.SetFlash(c, "success", "已切换到主题「"+name+"」")
	c.Redirect(http.StatusFound, "/admin/themes")
}

// adminThemeAppearance 保存主色、圆角与内容宽度。
func (a *App) adminThemeAppearance(c *gin.Context) {
	accent := strings.TrimSpace(c.PostForm("accent"))
	if accent == "" {
		accent = "#3a6df0"
	}
	if !strings.HasPrefix(accent, "#") || (len(accent) != 4 && len(accent) != 7) {
		a.SetFlash(c, "error", "主色需要写成 #rgb 或 #rrggbb")
		c.Redirect(http.StatusFound, "/admin/themes")
		return
	}
	radius := atoiDefault(c.PostForm("radius"), 12)
	if radius < 0 || radius > 28 {
		radius = 12
	}
	kv := map[string]string{
		"theme_accent": accent,
		"theme_radius": strconv.Itoa(radius),
	}
	// 内容宽度改由「设置 → 站点标识」管理；表单未提交时不覆盖。
	if raw, ok := c.GetPostForm("content_width"); ok && strings.TrimSpace(raw) != "" {
		width := atoiDefault(raw, 1200)
		if width >= 960 && width <= 1600 {
			kv["theme_content_width"] = strconv.Itoa(width)
		}
	}
	err := a.saveSettings(kv)
	if err != nil {
		a.SetFlash(c, "error", "保存失败："+err.Error())
		c.Redirect(http.StatusFound, "/admin/themes")
		return
	}
	a.SetFlash(c, "success", "外观设置已保存")
	c.Redirect(http.StatusFound, "/admin/themes")
}
