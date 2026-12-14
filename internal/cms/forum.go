package cms

import (
	"context"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

// sensitiveCache 缓存敏感词正则，后台改动后置为失效。
type sensitiveCache struct {
	mu     sync.RWMutex
	loaded bool
	words  []string
	re     *regexp.Regexp
}

func (a *App) invalidateSensitiveWords() {
	a.sensitive.mu.Lock()
	a.sensitive.loaded = false
	a.sensitive.words = nil
	a.sensitive.re = nil
	a.sensitive.mu.Unlock()
}

// sensitiveMatcher 把普通词（转义）与正则词合并成一个不区分大小写的正则。
func (a *App) sensitiveMatcher() *regexp.Regexp {
	a.sensitive.mu.RLock()
	if a.sensitive.loaded {
		re := a.sensitive.re
		a.sensitive.mu.RUnlock()
		return re
	}
	a.sensitive.mu.RUnlock()

	var words []SensitiveWord
	a.db.Order("id asc").Find(&words)
	parts := make([]string, 0, len(words))
	compiled := make([]string, 0, len(words))
	for _, w := range words {
		s := strings.TrimSpace(w.Word)
		if s == "" {
			continue
		}
		if w.IsRegex {
			if _, err := regexp.Compile("(?i)" + s); err != nil {
				continue
			}
			parts = append(parts, "(?:"+s+")")
			compiled = append(compiled, s)
			continue
		}
		parts = append(parts, regexp.QuoteMeta(s))
		compiled = append(compiled, s)
	}
	var re *regexp.Regexp
	if len(parts) > 0 {
		re = regexp.MustCompile("(?i)(" + strings.Join(parts, "|") + ")")
	}

	a.sensitive.mu.Lock()
	a.sensitive.loaded = true
	a.sensitive.re = re
	a.sensitive.words = compiled
	a.sensitive.mu.Unlock()
	return re
}

// whitelistTerms 把设置里的白名单拆成词条，长的优先，避免短词先被替换。
func whitelistTerms(raw string) []string {
	parts := strings.FieldsFunc(raw, func(r rune) bool {
		return r == '\n' || r == '\r' || r == ',' || r == '，' || r == '、' || r == ';' || r == '；' || r == '\t'
	})
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if s := strings.TrimSpace(p); s != "" {
			out = append(out, s)
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		return len([]rune(out[i])) > len([]rune(out[j]))
	})
	return out
}

// guardWhitelist 先把白名单里的词替换成占位符，过滤完再还原，避免误伤。
func guardWhitelist(s string, terms []string) (string, func(string) string) {
	identity := func(v string) string { return v }
	if len(terms) == 0 {
		return s, identity
	}
	type pair struct{ token, word string }
	pairs := make([]pair, 0, len(terms))
	for i, word := range terms {
		token := "\uE000" + strconv.Itoa(i) + "\uE001"
		if !strings.Contains(s, word) {
			continue
		}
		s = strings.ReplaceAll(s, word, token)
		pairs = append(pairs, pair{token, word})
	}
	if len(pairs) == 0 {
		return s, identity
	}
	return s, func(v string) string {
		for _, p := range pairs {
			v = strings.ReplaceAll(v, p.token, p.word)
		}
		return v
	}
}

// maskSensitive 用等长星号替换命中片段，保持排版不乱。
func maskSensitive(s string, re *regexp.Regexp) string {
	return re.ReplaceAllStringFunc(s, func(m string) string {
		n := len([]rune(m))
		if n < 1 {
			n = 1
		}
		return strings.Repeat("*", n)
	})
}

// filterUserText 按站点设置过滤用户输入：mask 打码、block 直接拒绝。
// 返回处理后的文本与是否被拦截。
func (a *App) filterUserText(s string) (string, bool) {
	text, blocked, _ := a.filterUserTextWords(s)
	return text, blocked
}

// filterUserTextWords 在过滤的同时返回命中的敏感词，供命中日志使用。
func (a *App) filterUserTextWords(s string) (string, bool, []string) {
	site := a.SiteSettings()
	if !site.SensitiveEnabled {
		return s, false, nil
	}
	return applyFilterWords(s, a.sensitiveMatcher(), site.SensitiveWhitelist, site.SensitiveAction)
}

// applyFilterWords 与 applyFilter 相同，但额外返回命中的原始词（去重）。
func applyFilterWords(s string, re *regexp.Regexp, whitelistRaw, action string) (string, bool, []string) {
	if re == nil {
		return s, false, nil
	}
	guarded, restore := guardWhitelist(s, whitelistTerms(whitelistRaw))
	matches := re.FindAllString(guarded, -1)
	if len(matches) == 0 {
		return s, false, nil
	}
	seen := make(map[string]bool, len(matches))
	words := make([]string, 0, len(matches))
	for _, m := range matches {
		w := truncateRunes(restore(m), 120)
		if w == "" || seen[w] {
			continue
		}
		seen[w] = true
		words = append(words, w)
	}
	if action == "block" {
		return s, true, words
	}
	return restore(maskSensitive(guarded, re)), false, words
}

// applyFilter 是过滤的纯函数部分，便于单测：白名单先保护，再打码或拦截。
func applyFilter(s string, re *regexp.Regexp, whitelistRaw, action string) (string, bool) {
	if re == nil {
		return s, false
	}
	guarded, restore := guardWhitelist(s, whitelistTerms(whitelistRaw))
	if !re.MatchString(guarded) {
		return s, false
	}
	if action == "block" {
		return s, true
	}
	return restore(maskSensitive(guarded, re)), false
}

// questionFilter 描述一次问题列表查询。
type questionFilter struct {
	Status        string
	TagSlug       string
	Query         string
	Sort          string
	Page          int
	PerPage       int
	AuthorID      uint
	IncludeHidden bool
}

// forumQuestionList 按条件分页查询问题。
func (a *App) forumQuestionList(f questionFilter) ([]Question, int64) {
	if f.PerPage <= 0 {
		f.PerPage = 15
	}
	if f.Page <= 0 {
		f.Page = 1
	}
	// 外部搜索（Meilisearch）：只在公开搜索（非后台、非隐藏）时启用。先查一次拿命中 id，
	// build 闭包会被 Count 与列表查询各调用一次，不能在里面重复请求；命中 id 仍交给 DB
	// 按状态/标签/作者/未回答等条件二次过滤，失败自动回退内置 FTS/LIKE。
	var meiliIDs []uint
	useMeili := false
	if f.Query != "" && !f.IncludeHidden {
		if ids, ok := a.meiliQuestionSearchIDs(context.Background(), f.Query); ok {
			meiliIDs, useMeili = ids, true
		}
	}
	build := func() *gorm.DB {
		db := a.db.Model(&Question{})
		if f.AuthorID > 0 {
			db = db.Where("author_id = ?", f.AuthorID)
		}
		if f.IncludeHidden {
			if f.Status != "" && f.Status != "all" {
				db = db.Where("status = ?", f.Status)
			}
		} else {
			db = db.Where("status IN ?", []string{StatusOpen, StatusClosed})
		}
		if f.Query != "" {
			q := f.Query
			if len(q) > 64 {
				q = truncateRunes(q, 64)
			}
			switch {
			case useMeili && len(meiliIDs) == 0:
				db = db.Where("1 = 0")
			case useMeili:
				db = db.Where("id IN ?", meiliIDs)
			default:
				if cond, phrase, ok := a.ftsMatchCondition(questionFTS, q); ok {
					db = db.Where(cond, phrase)
				} else {
					like := "%" + escapeLike(q) + "%"
					db = db.Where("(title LIKE ? ESCAPE '\\' OR content LIKE ? ESCAPE '\\')", like, like)
				}
			}
		}
		if f.TagSlug != "" {
			db = db.Where("id IN (?)",
				a.db.Table("question_tags").
					Select("question_tags.question_id").
					Joins("JOIN forum_tags ON forum_tags.id = question_tags.forum_tag_id").
					Where("forum_tags.slug = ?", f.TagSlug))
		}
		return db
	}

	var total int64
	build().Count(&total)

	var qs []Question
	query := build().Preload("Author").Preload("Tags")
	switch f.Sort {
	case "hot":
		query = query.Order("answer_count desc, views desc, last_activity_at desc")
	case "unanswered":
		query = query.Where("answer_count = ?", 0).Order("last_activity_at desc")
	default:
		query = query.Order("last_activity_at desc, id desc")
	}
	query.Offset((f.Page - 1) * f.PerPage).Limit(f.PerPage).Find(&qs)
	return qs, total
}

// tagCount 带问题数的标签。
type tagCount struct {
	ForumTag
	Count int64
}

// topTags 返回使用次数最多的标签。
func (a *App) topTags(limit int) []tagCount {
	var tags []tagCount
	a.db.Table("forum_tags").
		Select("forum_tags.*, count(question_tags.question_id) AS count").
		Joins("LEFT JOIN question_tags ON question_tags.forum_tag_id = forum_tags.id").
		Group("forum_tags.id").
		Having("count > 0").
		Order("count desc, forum_tags.name asc").
		Limit(limit).Scan(&tags)
	return tags
}

// authorRanks 按「问题×2 + 回答×1 + 采纳×5」计算社区排行。
func (a *App) authorRanks(limit int) []AuthorRank {
	var qRows, aRows, accRows []struct {
		AuthorID uint
		C        int64
	}
	a.db.Model(&Question{}).Select("author_id, count(*) as c").
		Where("status IN ?", []string{StatusOpen, StatusClosed}).Group("author_id").Scan(&qRows)
	a.db.Model(&Answer{}).Select("author_id, count(*) as c").
		Where("status = ?", StatusApproved).Group("author_id").Scan(&aRows)
	a.db.Model(&Answer{}).Select("author_id, count(*) as c").
		Where("status = ? AND accepted = ?", StatusApproved, true).Group("author_id").Scan(&accRows)

	ranks := map[uint]*AuthorRank{}
	get := func(id uint) *AuthorRank {
		r, ok := ranks[id]
		if !ok {
			r = &AuthorRank{UserID: id}
			ranks[id] = r
		}
		return r
	}
	for _, row := range qRows {
		if row.AuthorID == 0 {
			continue
		}
		get(row.AuthorID).Questions = row.C
	}
	for _, row := range aRows {
		if row.AuthorID == 0 {
			continue
		}
		get(row.AuthorID).Answers = row.C
	}
	for _, row := range accRows {
		if row.AuthorID == 0 {
			continue
		}
		get(row.AuthorID).Accepted = row.C
	}
	if len(ranks) == 0 {
		return nil
	}

	ids := make([]uint, 0, len(ranks))
	for id := range ranks {
		ids = append(ids, id)
	}
	var users []User
	a.db.Where("id IN ?", ids).Find(&users)
	for _, u := range users {
		if r, ok := ranks[u.ID]; ok {
			r.Username = u.Username
			r.Name = u.Name()
			r.Role = u.Role
			r.Avatar = u.Avatar
		}
	}

	out := make([]AuthorRank, 0, len(ranks))
	for _, r := range ranks {
		if r.Name == "" {
			continue
		}
		r.Score = r.Questions*2 + r.Answers + r.Accepted*5
		out = append(out, *r)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Score != out[j].Score {
			return out[i].Score > out[j].Score
		}
		return out[i].Answers > out[j].Answers
	})
	if limit > 0 && len(out) > limit {
		out = out[:limit]
	}
	return out
}

// communityStats 汇总社区首页要展示的数字。
func (a *App) communityStats() gin.H {
	var stats struct {
		Questions int64
		Answers   int64
		Solved    int64
		Members   int64
		Today     int64
	}
	a.db.Model(&Question{}).Where("status IN ?", []string{StatusOpen, StatusClosed}).Count(&stats.Questions)
	a.db.Model(&Answer{}).Where("status = ?", StatusApproved).Count(&stats.Answers)
	a.db.Model(&Question{}).Where("status = ? AND answer_count > 0", StatusOpen).Count(&stats.Solved)
	a.db.Model(&User{}).Count(&stats.Members)
	today := time.Now().Format("2006-01-02")
	a.db.Model(&User{}).Where("strftime('%Y-%m-%d', created_at) = ?", today).Count(&stats.Today)
	return gin.H{
		"questions": stats.Questions,
		"answers":   stats.Answers,
		"solved":    stats.Solved,
		"members":   stats.Members,
		"today":     stats.Today,
	}
}

// registrationStats 返回最近 n 天每天的注册人数（按天补齐）。
// 按天分桶放在 Go 里做：MySQL 的 DATETIME 是不带时区的墙上时间，
// PostgreSQL 的 timestamptz 带时区，交给数据库分组会得到不同的“天”。
func (a *App) registrationStats(days int) []DayCount {
	if days <= 0 {
		days = 14
	}
	now := time.Now()
	since := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, now.Location()).
		AddDate(0, 0, -(days - 1))
	var stamps []time.Time
	a.db.Model(&User{}).Where("created_at >= ?", since).Pluck("created_at", &stamps)

	byDay := map[string]int64{}
	for _, stamp := range stamps {
		byDay[stamp.In(now.Location()).Format("2006-01-02")]++
	}
	out := make([]DayCount, 0, days)
	for i := 0; i < days; i++ {
		d := since.AddDate(0, 0, i).Format("2006-01-02")
		out = append(out, DayCount{Day: d, Count: byDay[d]})
	}
	return out
}

// ensureForumTags 按名称找出或创建标签。
func (a *App) ensureForumTags(names []string) []ForumTag {
	seen := map[string]bool{}
	tags := make([]ForumTag, 0, len(names))
	for _, raw := range names {
		name := strings.TrimSpace(raw)
		name = strings.TrimPrefix(name, "#")
		if name == "" || len([]rune(name)) > 20 || seen[strings.ToLower(name)] {
			continue
		}
		seen[strings.ToLower(name)] = true
		var tag ForumTag
		if err := a.db.Where("name = ?", name).First(&tag).Error; err != nil {
			tag = ForumTag{Name: name, Slug: a.uniqueTagSlug(name, 0)}
			a.db.Create(&tag)
		}
		tags = append(tags, tag)
		if len(tags) >= 5 {
			break
		}
	}
	return tags
}

// uniqueTagSlug 生成不重复的标签 slug。
func (a *App) uniqueTagSlug(name string, excludeID uint) string {
	base := slugBase(name)
	if base == "" {
		base = "tag"
	}
	candidate := base
	for i := 2; i < 100; i++ {
		var count int64
		q := a.db.Model(&ForumTag{}).Where("slug = ?", candidate)
		if excludeID > 0 {
			q = q.Where("id <> ?", excludeID)
		}
		q.Count(&count)
		if count == 0 {
			return candidate
		}
		candidate = base + "-" + strconv.Itoa(i)
	}
	return base + "-" + randomHex(4)
}

// touchQuestion 更新问题的回答数、评论数与最后活跃时间。
func (a *App) touchQuestion(id uint) {
	var answers, comments int64
	a.db.Model(&Answer{}).Where("question_id = ? AND status = ?", id, StatusApproved).Count(&answers)
	a.db.Model(&ForumComment{}).Where("target_type = ? AND target_id = ? AND status = ?", TargetQuestion, id, StatusApproved).Count(&comments)
	a.db.Model(&Question{}).Where("id = ?", id).Updates(map[string]any{
		"answer_count":     answers,
		"comment_count":    comments,
		"last_activity_at": time.Now(),
	})
}
