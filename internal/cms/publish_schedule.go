package cms

import (
	"time"
)

// 定时发布的检查间隔。一分钟精度对博客足够，也避免频繁写库。
const publishTick = time.Minute

// startPublishScheduler 启动定时发布检查。每 publishTick 扫一次到点的 scheduled 内容。
func (a *App) startPublishScheduler() {
	a.publishOnce.Do(func() { go a.publishLoop() })
}

func (a *App) publishLoop() {
	ticker := time.NewTicker(publishTick)
	defer ticker.Stop()
	for range ticker.C {
		if !a.Installed() {
			continue
		}
		n, err := a.publishDuePosts(time.Now())
		if err != nil {
			logErrorf("定时发布失败: %v", err)
			continue
		}
		if n > 0 {
			// 和后台写请求一样让前台缓存整体失效，避免取到旧的列表。
			a.cache.Bump()
		}
	}
}

// publishDuePosts 把到点的定时内容改成已发布，返回改动条数。
// 只动 status=scheduled 且发布时间已到的行，草稿、回收站和未到点的内容不受影响。
// 启用 Meilisearch 时，发布成功的文章会尽力同步到外部索引。
func (a *App) publishDuePosts(now time.Time) (int64, error) {
	// 先取出待发布 id，更新后逐篇同步外部搜索（仅在启用 Meilisearch 时产生请求）。
	var ids []uint
	if err := a.db.Model(&Post{}).
		Where("status = ? AND published_at IS NOT NULL AND published_at <= ?", StatusScheduled, now).
		Pluck("id", &ids).Error; err != nil {
		return 0, err
	}
	if len(ids) == 0 {
		return 0, nil
	}
	res := a.db.Model(&Post{}).
		Where("id IN ? AND status = ?", ids, StatusScheduled).
		Updates(map[string]any{"status": StatusPublish, "updated_at": now})
	if res.Error == nil {
		for _, id := range ids {
			a.syncPostSearchIndex(id)
		}
	}
	return res.RowsAffected, res.Error
}
