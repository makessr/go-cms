package cms

import (
	"net/http"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
)

// Announcement 是站点公告：后台可维护多条，前台右栏按发布时间倒序展示。
type Announcement struct {
	ID          uint      `gorm:"primaryKey"`
	Title       string    `gorm:"size:200;not null"`
	Body        string    `gorm:"type:text"`
	Link        string    `gorm:"size:300"`
	Visible     bool      `gorm:"not null"`
	PublishedAt time.Time `gorm:"index"`
	CreatedAt   time.Time
	UpdatedAt   time.Time
}

// announcementLimit 限制前台一次最多展示的公告条数。
const announcementLimit = 5

// visibleAnnouncements 返回前台要展示的公告：可见且已到发布时间。
func (a *App) visibleAnnouncements() []Announcement {
	items := make([]Announcement, 0, announcementLimit)
	a.db.Where("visible = ? AND published_at <= ?", true, time.Now()).
		Order("published_at desc, id desc").Limit(announcementLimit).Find(&items)
	return items
}

// migrateLegacyAnnouncement 把旧版单条公告（announce_content / announce_link）搬进新表，只执行一次。
// 用 announce_migrated 标记，避免用户清空公告后重启又被旧设置补回来。
func (a *App) migrateLegacyAnnouncement() error {
	if a.setting("announce_migrated", "0") == "1" {
		return nil
	}
	title := strings.TrimSpace(a.setting("announce_title", ""))
	body := strings.TrimSpace(a.setting("announce_content", ""))
	link := strings.TrimSpace(a.setting("announce_link", ""))
	if body != "" || link != "" {
		if title == "" {
			title = "站点公告"
		}
		item := Announcement{Title: title, Body: body, Link: link, Visible: true, PublishedAt: time.Now()}
		if err := a.db.Create(&item).Error; err != nil {
			return err
		}
	}
	a.saveSettings(map[string]string{
		"announce_content":  "",
		"announce_link":     "",
		"announce_migrated": "1",
	})
	return nil
}

func (a *App) adminAnnouncements(c *gin.Context) {
	items := make([]Announcement, 0, 32)
	a.db.Order("published_at desc, id desc").Limit(200).Find(&items)
	a.adminRender(c, http.StatusOK, "admin/announcements", gin.H{
		"title":         "公告",
		"active":        "announcements",
		"announcements": items,
	})
}

func (a *App) adminAnnouncementNew(c *gin.Context) {
	a.adminRender(c, http.StatusOK, "admin/announcement_form", gin.H{
		"title":     "新建公告",
		"active":    "announcements",
		"isNew":     true,
		"ann":       &Announcement{Visible: true, PublishedAt: time.Now()},
		"published": time.Now().Format("2006-01-02T15:04"),
	})
}

func (a *App) adminAnnouncementEdit(c *gin.Context) {
	id := parseUint(c.Param("id"))
	ann := &Announcement{}
	if id == 0 || a.db.First(ann, id).Error != nil {
		a.SetFlash(c, "error", "公告不存在")
		c.Redirect(http.StatusFound, "/admin/announcements")
		return
	}
	a.adminRender(c, http.StatusOK, "admin/announcement_form", gin.H{
		"title":     "编辑公告",
		"active":    "announcements",
		"isNew":     false,
		"ann":       ann,
		"published": ann.PublishedAt.Format("2006-01-02T15:04"),
	})
}

func (a *App) adminAnnouncementSave(c *gin.Context) {
	id := parseUint(c.PostForm("id"))
	isNew := id == 0

	ann := &Announcement{}
	if !isNew && a.db.First(ann, id).Error != nil {
		a.SetFlash(c, "error", "公告不存在")
		c.Redirect(http.StatusFound, "/admin/announcements")
		return
	}

	ann.Title = truncateRunes(strings.TrimSpace(c.PostForm("title")), 200)
	ann.Body = truncateRunes(strings.TrimSpace(c.PostForm("body")), 20000)
	ann.Link = localAssetURL(strings.TrimSpace(c.PostForm("link")))
	ann.Visible = formFlag(c, "visible") == "1"
	ann.PublishedAt = parseLocalDateTime(c.PostForm("published_at"))
	if ann.PublishedAt.IsZero() {
		ann.PublishedAt = time.Now()
	}

	if ann.Title == "" {
		a.adminRender(c, http.StatusBadRequest, "admin/announcement_form", gin.H{
			"title":     "编辑公告",
			"active":    "announcements",
			"isNew":     isNew,
			"ann":       ann,
			"published": ann.PublishedAt.Format("2006-01-02T15:04"),
			"error":     "标题必须填写。",
		})
		return
	}

	if isNew {
		if err := a.db.Create(ann).Error; err != nil {
			a.SetFlash(c, "error", "保存公告失败："+err.Error())
			c.Redirect(http.StatusFound, "/admin/announcements")
			return
		}
	} else if err := a.db.Save(ann).Error; err != nil {
		a.SetFlash(c, "error", "保存公告失败："+err.Error())
		c.Redirect(http.StatusFound, "/admin/announcements")
		return
	}
	a.SetFlash(c, "success", "公告已保存")
	c.Redirect(http.StatusFound, "/admin/announcements")
}

func (a *App) adminAnnouncementDelete(c *gin.Context) {
	id := parseUint(c.Param("id"))
	if id > 0 {
		a.db.Delete(&Announcement{}, id)
	}
	a.SetFlash(c, "success", "公告已删除")
	c.Redirect(http.StatusFound, "/admin/announcements")
}

// parseLocalDateTime 解析 datetime-local（也接受日期或空格分隔的旧格式），失败返回零值。
func parseLocalDateTime(raw string) time.Time {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return time.Time{}
	}
	for _, layout := range []string{"2006-01-02T15:04", "2006-01-02 15:04", "2006-01-02T15:04:05", "2006-01-02"} {
		if t, err := time.ParseInLocation(layout, raw, time.Local); err == nil {
			return t
		}
	}
	return time.Time{}
}
