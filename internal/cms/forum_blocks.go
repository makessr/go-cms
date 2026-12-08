package cms

import (
	"net/http"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"
)

// blockedBy 判断 blocker 是否把 target 拉黑了。
func (a *App) blockedBy(blockerID, targetID uint) bool {
	if blockerID == 0 || targetID == 0 || blockerID == targetID {
		return false
	}
	var n int64
	a.db.Model(&MessageBlock{}).
		Where("user_id = ? AND blocked_id = ?", blockerID, targetID).
		Count(&n)
	return n > 0
}

// blockedIDs 返回当前用户拉黑的全部用户 ID。
func (a *App) blockedIDs(userID uint) map[uint]bool {
	out := map[uint]bool{}
	var rows []MessageBlock
	a.db.Where("user_id = ?", userID).Find(&rows)
	for _, r := range rows {
		out[r.BlockedID] = true
	}
	return out
}

// communityMessageBlock 拉黑某个用户：之后的私信双方都发不出去。
func (a *App) communityMessageBlock(c *gin.Context) {
	u := a.CurrentUser(c)
	if u == nil {
		c.Redirect(http.StatusFound, "/login")
		return
	}
	id := parseUint(c.Param("id"))
	if id == 0 || id == u.ID {
		a.SetFlash(c, "error", "不能拉黑自己")
		c.Redirect(http.StatusFound, "/messages")
		return
	}
	var other User
	if err := a.db.First(&other, id).Error; err != nil {
		a.SetFlash(c, "error", "用户不存在")
		c.Redirect(http.StatusFound, "/messages")
		return
	}
	var row MessageBlock
	if err := a.db.Where("user_id = ? AND blocked_id = ?", u.ID, id).First(&row).Error; err != nil {
		_ = a.db.Create(&MessageBlock{UserID: u.ID, BlockedID: id}).Error
	}
	a.SetFlash(c, "success", "已拉黑 "+other.Name()+"，对方的私信将不再显示。")
	c.Redirect(http.StatusFound, "/messages/"+strconv.FormatUint(uint64(id), 10))
}

// communityMessageUnblock 解除拉黑。
func (a *App) communityMessageUnblock(c *gin.Context) {
	u := a.CurrentUser(c)
	if u == nil {
		c.Redirect(http.StatusFound, "/login")
		return
	}
	id := parseUint(c.Param("id"))
	a.db.Where("user_id = ? AND blocked_id = ?", u.ID, id).Delete(&MessageBlock{})
	back := c.PostForm("back")
	if !isLocalPath(back) {
		back = "/messages/blocked"
	}
	a.SetFlash(c, "success", "已解除拉黑")
	c.Redirect(http.StatusFound, back)
}

// communityBlocked 列出黑名单。
func (a *App) communityBlocked(c *gin.Context) {
	u := a.CurrentUser(c)
	if u == nil {
		c.Redirect(http.StatusFound, "/login?next=/messages/blocked")
		return
	}
	var rows []MessageBlock
	a.db.Where("user_id = ?", u.ID).Order("created_at desc").Find(&rows)
	ids := make([]uint, 0, len(rows))
	for _, r := range rows {
		ids = append(ids, r.BlockedID)
	}
	users := map[uint]User{}
	if len(ids) > 0 {
		var list []User
		a.db.Where("id IN ?", ids).Find(&list)
		for _, item := range list {
			users[item.ID] = item
		}
	}
	a.publicRender(c, http.StatusOK, "front/messages_blocked", gin.H{
		"title":  "黑名单",
		"active": "",
		"blocks": rows,
		"users":  users,
	})
}

// searchConversations 按关键词在私信正文里搜索，返回命中的会话（按对方聚合）。
func (a *App) searchConversations(u User, keyword string) []conversation {
	var hits []Message
	a.db.Where("(sender_id = ? OR recipient_id = ?) AND body LIKE ?", u.ID, u.ID, "%"+keyword+"%").
		Order("created_at desc").Limit(120).Find(&hits)
	order := make([]uint, 0)
	byUser := map[uint]*conversation{}
	for _, m := range hits {
		other := m.SenderID
		mine := false
		if m.SenderID == u.ID {
			other = m.RecipientID
			mine = true
		}
		conv, ok := byUser[other]
		if !ok {
			conv = &conversation{Last: m, LastMine: mine, Snippet: truncateRunes(m.Body, 60)}
			byUser[other] = conv
			order = append(order, other)
		}
	}
	ids := make([]uint, 0, len(order))
	for _, id := range order {
		ids = append(ids, id)
	}
	users := map[uint]User{}
	if len(ids) > 0 {
		var rows []User
		a.db.Where("id IN ?", ids).Find(&rows)
		for _, user := range rows {
			users[user.ID] = user
		}
	}
	list := make([]conversation, 0, len(order))
	for _, id := range order {
		user, ok := users[id]
		if !ok {
			continue
		}
		conv := byUser[id]
		conv.User = user
		list = append(list, *conv)
	}
	return list
}

// messagesSearchURL 拼搜索地址，供模板使用。
func messagesSearchURL(keyword string) string {
	if keyword == "" {
		return "/messages"
	}
	return "/messages?q=" + strings.ReplaceAll(keyword, " ", "+")
}
