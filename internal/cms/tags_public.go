package cms

import (
	"net/http"

	"github.com/gin-gonic/gin"
)

// tagLink 是前台标签云里的单个标签及已发布文章数。
type tagLink struct {
	Tag
	Count int64
}

// contentTagsWithCounts 返回已发布文章用过的标签，按文章数倒序、名称升序。
// limit <= 0 时返回全部标签。
func (a *App) contentTagsWithCounts(limit int) []tagLink {
	type row struct {
		ID   uint
		Name string
		Slug string
		Cnt  int64
	}

	q := a.db.Table("tags").
		Select("tags.id, tags.name, tags.slug, count(posts.id) as cnt").
		Joins("JOIN post_tags ON post_tags.tag_id = tags.id").
		Joins("JOIN posts ON posts.id = post_tags.post_id").
		Where("posts.type = ? AND posts.status = ?", TypePost, StatusPublish).
		Group("tags.id, tags.name, tags.slug").
		Order("cnt desc, tags.name asc")
	if limit > 0 {
		q = q.Limit(limit)
	}

	var rows []row
	q.Scan(&rows)

	out := make([]tagLink, 0, len(rows))
	for _, r := range rows {
		out = append(out, tagLink{
			Tag:   Tag{ID: r.ID, Name: r.Name, Slug: r.Slug},
			Count: r.Cnt,
		})
	}
	return out
}

// publicTags 是内容标签汇总页，只列已发布文章用过的标签。
func (a *App) publicTags(c *gin.Context) {
	a.publicRender(c, http.StatusOK, "front/tags", gin.H{
		"title":       "标签",
		"active":      "tags",
		"description": "按主题浏览文章，标签由作者添加。",
		"allTags":     a.contentTagsWithCounts(0),
	})
}
