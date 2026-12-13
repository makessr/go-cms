package cms

import (
	"net/http"
	"path/filepath"
	"strings"

	"github.com/gin-gonic/gin"
)

// frontProfileSettingsPage 展示前台资料设置，注册会员都可以上传或移除头像。
func (a *App) frontProfileSettingsPage(c *gin.Context) {
	u := a.CurrentUser(c)
	if u == nil {
		c.Redirect(http.StatusFound, "/login?next=/settings/profile")
		return
	}
	fresh, err := a.refreshUser(u.ID)
	if err != nil {
		fresh = u
	}
	a.publicRender(c, http.StatusOK, "front/profile_settings", gin.H{
		"title":        "资料设置",
		"active":       "",
		"settingsUser": fresh,
	})
}

// frontProfileAvatarSave 保存会员上传的头像，或按 remove_avatar 清除头像。
// 任何一步失败都保留原头像，并通过 flash 提示原因。
func (a *App) frontProfileAvatarSave(c *gin.Context) {
	u := a.CurrentUser(c)
	if u == nil {
		c.Redirect(http.StatusFound, "/login?next=/settings/profile")
		return
	}

	if strings.TrimSpace(c.PostForm("remove_avatar")) != "" {
		if err := a.db.Model(&User{}).Where("id = ?", u.ID).Update("avatar", "").Error; err != nil {
			a.flashResult(c, false, "移除头像失败，请稍后再试。")
		} else {
			a.flashResult(c, true, "头像已移除")
		}
		c.Redirect(http.StatusFound, "/settings/profile")
		return
	}

	fh, err := c.FormFile("avatar_file")
	if err != nil || fh == nil || fh.Size == 0 {
		a.flashResult(c, false, "请选择要上传的图片。")
		c.Redirect(http.StatusFound, "/settings/profile")
		return
	}

	ext := strings.ToLower(filepath.Ext(fh.Filename))
	if !allowedUploadExt[ext] || ext == ".pdf" {
		a.flashResult(c, false, "头像只支持 JPG、PNG、GIF、WebP 图片。")
		c.Redirect(http.StatusFound, "/settings/profile")
		return
	}

	m, err := a.saveUpload(fh, u.ID)
	if err != nil {
		a.flashResult(c, false, "头像上传失败："+err.Error())
		c.Redirect(http.StatusFound, "/settings/profile")
		return
	}
	if err := a.db.Create(m).Error; err != nil {
		a.flashResult(c, false, "头像保存失败，请稍后再试。")
		c.Redirect(http.StatusFound, "/settings/profile")
		return
	}
	if err := a.db.Model(&User{}).Where("id = ?", u.ID).Update("avatar", m.URL).Error; err != nil {
		a.flashResult(c, false, "头像保存失败，请稍后再试。")
		c.Redirect(http.StatusFound, "/settings/profile")
		return
	}
	a.flashResult(c, true, "头像已更新")
	c.Redirect(http.StatusFound, "/settings/profile")
}
