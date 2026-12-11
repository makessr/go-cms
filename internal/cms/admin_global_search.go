package cms

import (
	"fmt"
	"net/http"
	"net/url"
	"strings"

	"github.com/gin-gonic/gin"
)

// globalSearchLimit 是全局搜索每类结果最多展示的条数。
const globalSearchLimit = 8

// globalSearchHit 是全局搜索里的一条结果。
type globalSearchHit struct {
	Title string
	Meta  string
	URL   string
}

// globalSearchGroup 是一类结果，比如「文章」「订单」。
type globalSearchGroup struct {
	Key       string
	Title     string
	Total     int64
	Hits      []globalSearchHit
	Truncated bool // 命中总数超过展示条数
}

// adminGlobalSearch 在后台顶栏搜索框里跨文章、页面、订单、商品、用户、媒体与评论查找。
// 各类结果只展示前 8 条，并给出命中总数，避免大站关键词过宽时拖慢页面。
func (a *App) adminGlobalSearch(c *gin.Context) {
	q := truncateRunes(strings.TrimSpace(c.Query("q")), 100)
	groups := make([]globalSearchGroup, 0, 7)
	var total int64
	if q != "" {
		like := "%" + escapeLike(q) + "%"
		groups = append(groups,
			a.searchPostGroup("posts", "文章", TypePost, like),
			a.searchPostGroup("pages", "页面", TypePage, like),
			a.searchOrderGroup(like),
			a.searchProductGroup(like),
			a.searchUserGroup(like),
			a.searchMediaGroup(like),
			a.searchCommentGroup(like),
		)
		for i := range groups {
			total += groups[i].Total
			groups[i].Truncated = groups[i].Total > int64(len(groups[i].Hits))
		}
	}
	a.adminRender(c, http.StatusOK, "admin/search", gin.H{
		"title":  "搜索",
		"active": "",
		"q":      q,
		"groups": groups,
		"total":  total,
	})
}

// searchPostGroup 搜索文章或页面（两者共用 posts 表，用 type 区分）。
func (a *App) searchPostGroup(key, title, typ, like string) globalSearchGroup {
	g := globalSearchGroup{Key: key, Title: title}
	cond := "(title LIKE ? ESCAPE '\\' OR slug LIKE ? ESCAPE '\\')"
	a.db.Model(&Post{}).Where("type = ?", typ).Where(cond, like, like).Count(&g.Total)
	var rows []Post
	a.db.Model(&Post{}).Where("type = ?", typ).Where(cond, like, like).
		Order("updated_at desc").Limit(globalSearchLimit).Find(&rows)
	for _, p := range rows {
		g.Hits = append(g.Hits, globalSearchHit{
			Title: p.Title,
			Meta:  statusName(p.Status) + " · /" + p.Slug,
			URL:   fmt.Sprintf("/admin/posts/edit/%d", p.ID),
		})
	}
	return g
}

// searchOrderGroup 搜索订单号、买家、电话与商品名。
func (a *App) searchOrderGroup(like string) globalSearchGroup {
	g := globalSearchGroup{Key: "orders", Title: "订单"}
	cond := "(order_no LIKE ? ESCAPE '\\' OR contact LIKE ? ESCAPE '\\' OR phone LIKE ? ESCAPE '\\' OR title LIKE ? ESCAPE '\\')"
	a.db.Model(&Order{}).Where(cond, like, like, like, like).Count(&g.Total)
	var rows []Order
	a.db.Model(&Order{}).Where(cond, like, like, like, like).
		Order("created_at desc").Limit(globalSearchLimit).Find(&rows)
	for _, o := range rows {
		meta := orderStatusName(o.Status) + " · " + formatMoney(o.Total)
		if o.Contact != "" {
			meta = o.Contact + " · " + meta
		}
		g.Hits = append(g.Hits, globalSearchHit{
			Title: o.OrderNo + " · " + o.Title,
			Meta:  meta,
			URL:   fmt.Sprintf("/admin/orders/%d", o.ID),
		})
	}
	return g
}

// searchProductGroup 搜索商品标题与副标题。
func (a *App) searchProductGroup(like string) globalSearchGroup {
	g := globalSearchGroup{Key: "products", Title: "商品"}
	cond := "(title LIKE ? ESCAPE '\\' OR slug LIKE ? ESCAPE '\\' OR summary LIKE ? ESCAPE '\\')"
	a.db.Model(&Product{}).Where(cond, like, like, like).Count(&g.Total)
	var rows []Product
	a.db.Model(&Product{}).Where(cond, like, like, like).
		Order("updated_at desc").Limit(globalSearchLimit).Find(&rows)
	for _, p := range rows {
		g.Hits = append(g.Hits, globalSearchHit{
			Title: p.Title,
			Meta:  statusName(p.Status) + " · " + formatMoney(p.Price) + " · 库存 " + fmt.Sprint(p.Stock),
			URL:   fmt.Sprintf("/admin/shop/edit/%d", p.ID),
		})
	}
	return g
}

// searchUserGroup 搜索用户名、昵称与邮箱。
func (a *App) searchUserGroup(like string) globalSearchGroup {
	g := globalSearchGroup{Key: "users", Title: "用户"}
	cond := "(username LIKE ? ESCAPE '\\' OR display_name LIKE ? ESCAPE '\\' OR email LIKE ? ESCAPE '\\')"
	a.db.Model(&User{}).Where(cond, like, like, like).Count(&g.Total)
	var rows []User
	a.db.Model(&User{}).Where(cond, like, like, like).
		Order("created_at desc").Limit(globalSearchLimit).Find(&rows)
	for _, u := range rows {
		g.Hits = append(g.Hits, globalSearchHit{
			Title: u.Name(),
			Meta:  roleTitle(u.Role) + " · " + u.Email,
			URL:   fmt.Sprintf("/admin/users/edit/%d", u.ID),
		})
	}
	return g
}

// searchMediaGroup 搜索文件名，点开后跳到媒体库并带上关键词。
func (a *App) searchMediaGroup(like string) globalSearchGroup {
	g := globalSearchGroup{Key: "media", Title: "媒体"}
	cond := "(original_name LIKE ? ESCAPE '\\' OR file_name LIKE ? ESCAPE '\\')"
	a.db.Model(&Media{}).Where(cond, like, like).Count(&g.Total)
	var rows []Media
	a.db.Model(&Media{}).Where(cond, like, like).
		Order("created_at desc").Limit(globalSearchLimit).Find(&rows)
	for _, m := range rows {
		name := m.OriginalName
		if name == "" {
			name = m.FileName
		}
		g.Hits = append(g.Hits, globalSearchHit{
			Title: name,
			Meta:  formatBytes(m.Size) + " · " + m.MimeType,
			URL:   "/admin/media?q=" + url.QueryEscape(name),
		})
	}
	return g
}

// searchCommentGroup 搜索评论内容与评论者昵称。
func (a *App) searchCommentGroup(like string) globalSearchGroup {
	g := globalSearchGroup{Key: "comments", Title: "评论"}
	cond := "(content LIKE ? ESCAPE '\\' OR author_name LIKE ? ESCAPE '\\')"
	a.db.Model(&Comment{}).Where(cond, like, like).Count(&g.Total)
	var rows []Comment
	a.db.Preload("Post").Where(cond, like, like).
		Order("created_at desc").Limit(globalSearchLimit).Find(&rows)
	for _, cm := range rows {
		meta := cm.AuthorName + " · " + commentStatusText(cm.Status)
		if cm.Post.Title != "" {
			meta = cm.Post.Title + " · " + meta
		}
		g.Hits = append(g.Hits, globalSearchHit{
			Title: truncateRunes(cm.Content, 60),
			Meta:  meta,
			URL:   "/admin/comments",
		})
	}
	return g
}

// commentStatusText 返回评论状态的中文名，供全局搜索展示。
func commentStatusText(status string) string {
	switch status {
	case StatusApproved:
		return "已批准"
	case StatusPending:
		return "待审核"
	case StatusSpam:
		return "垃圾"
	case StatusTrash:
		return "回收站"
	}
	return status
}
