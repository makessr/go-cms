package cms

import (
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
)

// publicUserProfile 展示社区成员/站长的公开资料页：头像、身份标识、简介与近期动态。
func (a *App) publicUserProfile(c *gin.Context) {
	username := strings.TrimSpace(c.Param("name"))
	if username == "" {
		a.publicNotFound(c)
		return
	}
	var u User
	if err := a.db.Where("username = ?", username).First(&u).Error; err != nil {
		a.publicNotFound(c)
		return
	}
	viewer := a.CurrentUser(c)

	var posts []Post
	a.db.Preload("Category").
		Where("author_id = ? AND type = ? AND status = ?", u.ID, TypePost, StatusPublish).
		Order("published_at desc").Limit(6).Find(&posts)

	var questions []Question
	a.db.Where("author_id = ? AND status <> ?", u.ID, StatusHidden).
		Order("created_at desc").Limit(6).Find(&questions)

	var postCount, questionCount, answerCount, forumCommentCount, blogCommentCount int64
	a.db.Model(&Post{}).Where("author_id = ? AND type = ? AND status = ?", u.ID, TypePost, StatusPublish).Count(&postCount)
	a.db.Model(&Question{}).Where("author_id = ? AND status <> ?", u.ID, StatusHidden).Count(&questionCount)
	a.db.Model(&Answer{}).Where("author_id = ? AND status = ?", u.ID, StatusApproved).Count(&answerCount)
	a.db.Model(&ForumComment{}).Where("author_id = ? AND status = ?", u.ID, StatusApproved).Count(&forumCommentCount)
	a.db.Model(&Comment{}).Where("user_id = ? AND status = ?", u.ID, StatusApproved).Count(&blogCommentCount)

	a.publicRender(c, http.StatusOK, "front/profile", gin.H{
		"title":     u.Name() + " · 个人资料",
		"active":    "community",
		"profile":   &u,
		"isSelf":    viewer != nil && viewer.ID == u.ID,
		"posts":     posts,
		"questions": questions,
		"counts": gin.H{
			"posts":     postCount,
			"questions": questionCount,
			"answers":   answerCount,
			"comments":  forumCommentCount + blogCommentCount,
		},
	})
}
