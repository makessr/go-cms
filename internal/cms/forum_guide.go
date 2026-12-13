package cms

import (
	"log"
	"net/http"

	"github.com/gin-gonic/gin"
)

// guideTagName 是「社区指南」使用的社区标签。指南本身仍是普通问题，
// 这样每篇教程都能被评论、收藏和搜索，不需要再维护一套内容模型。
const guideTagName = "使用帮助"

// guideEntry 是社区指南索引里的一篇教程。
type guideEntry struct {
	Question Question
	Minutes  int
}

// communityGuide 社区指南索引：按创建顺序列出「使用帮助」标签下的教程。
func (a *App) communityGuide(c *gin.Context) {
	if !a.SiteSettings().CommunityEnabled {
		a.publicNotFound(c)
		return
	}

	var qs []Question
	err := a.db.
		Joins("JOIN question_tags ON question_tags.question_id = questions.id").
		Joins("JOIN forum_tags ON forum_tags.id = question_tags.forum_tag_id").
		Where("forum_tags.name = ?", guideTagName).
		Where("questions.status IN ?", []string{StatusOpen, StatusClosed}).
		Preload("Author").
		Preload("Tags").
		Order("questions.id ASC").
		Find(&qs).Error
	if err != nil {
		log.Printf("读取社区指南失败: %v", err)
	}

	guides := make([]guideEntry, 0, len(qs))
	for _, q := range qs {
		minutes := len([]rune(q.Content))/400 + 1
		if minutes > 30 {
			minutes = 30
		}
		guides = append(guides, guideEntry{Question: q, Minutes: minutes})
	}

	a.publicRender(c, http.StatusOK, "front/community_guide", a.communityBase(gin.H{
		"title":    "社区指南",
		"active":   "community",
		"guides":   guides,
		"guideTag": guideTagName,
	}))
}
