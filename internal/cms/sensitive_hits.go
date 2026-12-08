package cms

import (
	"encoding/csv"
	"fmt"
	"io"
	"log"
	"net/http"
	"strconv"
	"time"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

// hitAction 归一化筛选参数：只认 mask、block，其余都当作 all。
func hitAction(raw string) string {
	if raw == "mask" || raw == "block" {
		return raw
	}
	return "all"
}

// hitQuery 是所有命中查询的公共过滤条件。
func (a *App) hitQuery(action string) *gorm.DB {
	q := a.db.Model(&SensitiveHit{})
	if action == "mask" || action == "block" {
		q = q.Where("action = ?", action)
	}
	return q
}

// hitWordStat 是聚合后的命中词统计。
type hitWordStat struct {
	Word  string
	Count int64
}

// hitKindStat 是聚合后的来源统计。
type hitKindStat struct {
	Kind  string
	Label string
	Count int64
}

// hitWordStats 返回命中最多的词，用于判断词库是否该补充同义写法。
func (a *App) hitWordStats(action string, limit int) []hitWordStat {
	stats := []hitWordStat{}
	a.hitQuery(action).Select("word, count(*) as count").
		Group("word").Order("count desc, word asc").Limit(limit).Scan(&stats)
	return stats
}

// hitKindStats 返回命中来源分布。
func (a *App) hitKindStats(action string) []hitKindStat {
	var rows []struct {
		Kind  string
		Count int64
	}
	a.hitQuery(action).Select("kind, count(*) as count").Group("kind").Order("count desc").Scan(&rows)
	out := make([]hitKindStat, 0, len(rows))
	for _, r := range rows {
		out = append(out, hitKindStat{Kind: r.Kind, Label: hitKindLabel(r.Kind), Count: r.Count})
	}
	return out
}

// hitUserCount 返回命中过的成员数量（去重）。
func (a *App) hitUserCount(action string) int64 {
	var n int64
	a.hitQuery(action).Distinct("user_id").Count(&n)
	return n
}

// writeHitsCSV 导出命中记录；开头写 UTF-8 BOM，Excel 直接打开中文才不会乱码。
func (a *App) writeHitsCSV(w io.Writer, action string) (int, error) {
	if _, err := io.WriteString(w, "\ufeff"); err != nil {
		return 0, err
	}
	cw := csv.NewWriter(w)
	if err := cw.Write([]string{"时间", "成员", "来源", "目标 ID", "命中词", "处置"}); err != nil {
		return 0, err
	}
	var hits []SensitiveHit
	if err := a.hitQuery(action).Order("created_at desc, id desc").Limit(10000).Find(&hits).Error; err != nil {
		return 0, err
	}
	ids := make([]uint, 0, len(hits))
	seen := map[uint]bool{}
	for _, h := range hits {
		if !seen[h.UserID] {
			seen[h.UserID] = true
			ids = append(ids, h.UserID)
		}
	}
	names := map[uint]string{}
	if len(ids) > 0 {
		var users []User
		if err := a.db.Select("id", "username", "display_name").Where("id IN ?", ids).Find(&users).Error; err == nil {
			for _, u := range users {
				names[u.ID] = u.Name()
			}
		}
	}
	for _, h := range hits {
		who := names[h.UserID]
		if who == "" {
			who = "已注销"
		}
		actionLabel := "打码"
		if h.Action == "block" {
			actionLabel = "拒绝"
		}
		if err := cw.Write([]string{
			csvCell(h.CreatedAt.Format("2006-01-02 15:04:05")),
			csvCell(who),
			csvCell(hitKindLabel(h.Kind)),
			csvCell(strconv.FormatUint(uint64(h.TargetID), 10)),
			csvCell(h.Word),
			csvCell(actionLabel),
		}); err != nil {
			return 0, err
		}
	}
	cw.Flush()
	return len(hits), cw.Error()
}

// csvCell 防止表格软件把命中词当成公式执行（CSV 注入）。
func csvCell(s string) string {
	if s == "" {
		return s
	}
	switch s[0] {
	case '=', '+', '-', '@', '\t', '\r':
		return "'" + s
	}
	return s
}

// adminForumHitsExport 导出 CSV，沿用列表页的处置筛选。
func (a *App) adminForumHitsExport(c *gin.Context) {
	action := hitAction(c.Query("action"))
	c.Header("Content-Type", "text/csv; charset=utf-8")
	c.Header("Content-Disposition", fmt.Sprintf("attachment; filename=\"sensitive-hits-%s.csv\"", time.Now().Format("20060102-150405")))
	n, err := a.writeHitsCSV(c.Writer, action)
	if err != nil {
		logErrorf("导出敏感词命中失败: %v", err)
		return
	}
	log.Printf("已导出 %d 条敏感词命中记录", n)
}

// recordSensitiveHits 把一次命中的敏感词写入日志表，便于运营回看。
func (a *App) recordSensitiveHits(userID uint, kind string, targetID uint, words []string) {
	if len(words) == 0 {
		return
	}
	action := a.SiteSettings().SensitiveAction
	now := time.Now()
	for _, w := range words {
		_ = a.db.Create(&SensitiveHit{
			UserID:    userID,
			Kind:      kind,
			TargetID:  targetID,
			Word:      truncateRunes(w, 120),
			Action:    action,
			CreatedAt: now,
		}).Error
	}
}

// adminForumHits 展示敏感词命中日志。
func (a *App) adminForumHits(c *gin.Context) {
	status := hitAction(c.Query("action"))
	page := atoiDefault(c.Query("page"), 1)
	perPage := 20

	filtered := func() *gorm.DB {
		return a.hitQuery(status)
	}

	var total int64
	filtered().Count(&total)
	pagination := a.paginate(c, page, perPage, int(total))

	var hits []SensitiveHit
	filtered().Order("created_at desc, id desc").
		Offset((pagination.Page - 1) * perPage).Limit(perPage).
		Find(&hits)

	userIDs := make([]uint, 0, len(hits))
	seen := map[uint]bool{}
	for _, h := range hits {
		if !seen[h.UserID] {
			seen[h.UserID] = true
			userIDs = append(userIDs, h.UserID)
		}
	}
	users := map[uint]User{}
	if len(userIDs) > 0 {
		var list []User
		if err := a.db.Select("id", "username", "display_name").Where("id IN ?", userIDs).Find(&list).Error; err == nil {
			for _, u := range list {
				users[u.ID] = u
			}
		}
	}

	counts := map[string]int64{}
	var rows []struct {
		Action string
		Count  int64
	}
	a.db.Model(&SensitiveHit{}).Select("action, count(*) as count").Group("action").Scan(&rows)
	for _, r := range rows {
		counts[r.Action] = r.Count
	}
	var allCount int64
	a.db.Model(&SensitiveHit{}).Count(&allCount)

	type hitRow struct {
		SensitiveHit
		KindLabel string
		Link      string
		User      User
	}
	rows2 := make([]hitRow, 0, len(hits))
	for _, h := range hits {
		row := hitRow{SensitiveHit: h, KindLabel: hitKindLabel(h.Kind), Link: a.hitLink(h)}
		if u, ok := users[h.UserID]; ok {
			row.User = u
		}
		rows2 = append(rows2, row)
	}

	a.adminRender(c, http.StatusOK, "admin/forum_hits", gin.H{
		"title":      "敏感词命中",
		"active":     "forum-hits",
		"hits":       rows2,
		"status":     status,
		"counts":     counts,
		"allCount":   allCount,
		"pagination": pagination,
		"topWords":   a.hitWordStats(status, 12),
		"kindStats":  a.hitKindStats(status),
		"userCount":  a.hitUserCount(status),
		"exportURL":  "/admin/forum/hits/export.csv?action=" + status,
	})
}

// adminForumHitDelete 删除一条命中记录。
func (a *App) adminForumHitDelete(c *gin.Context) {
	id := parseUint(c.Param("id"))
	a.db.Delete(&SensitiveHit{}, id)
	a.SetFlash(c, "success", "记录已删除")
	c.Redirect(http.StatusFound, backURL(c, "/admin/forum/hits"))
}

// adminForumHitsClear 清空全部命中记录。
func (a *App) adminForumHitsClear(c *gin.Context) {
	a.db.Where("1 = 1").Delete(&SensitiveHit{})
	a.SetFlash(c, "success", "命中记录已清空")
	c.Redirect(http.StatusFound, "/admin/forum/hits")
}

// hitKindLabel 把命中来源翻译成中文。
func hitKindLabel(kind string) string {
	switch kind {
	case "question":
		return "问题"
	case "answer":
		return "回答"
	case "comment":
		return "评论"
	case "message":
		return "私信"
	}
	return kind
}

// hitLink 返回命中内容的站内链接，内容已删除时返回空串。
func (a *App) hitLink(h SensitiveHit) string {
	switch h.Kind {
	case "question":
		var q Question
		if err := a.db.Select("id").First(&q, h.TargetID).Error; err == nil {
			return "/community/q/" + strconv.FormatUint(uint64(q.ID), 10)
		}
	case "answer":
		var ans Answer
		if err := a.db.Select("id", "question_id").First(&ans, h.TargetID).Error; err == nil {
			return "/community/q/" + strconv.FormatUint(uint64(ans.QuestionID), 10) + "#answer-" + strconv.FormatUint(uint64(ans.ID), 10)
		}
	case "comment":
		var cm ForumComment
		if err := a.db.First(&cm, h.TargetID).Error; err == nil {
			if cm.TargetType == TargetQuestion {
				return "/community/q/" + strconv.FormatUint(uint64(cm.TargetID), 10) + "#comments"
			}
			var ans Answer
			if err := a.db.Select("id", "question_id").First(&ans, cm.TargetID).Error; err == nil {
				return "/community/q/" + strconv.FormatUint(uint64(ans.QuestionID), 10) + "#answer-" + strconv.FormatUint(uint64(ans.ID), 10)
			}
		}
	}
	return ""
}
