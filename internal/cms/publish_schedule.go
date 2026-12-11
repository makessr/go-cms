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
func (a *App) publishDuePosts(now time.Time) (int64, error) {
	res := a.db.Model(&Post{}).
		Where("status = ? AND published_at IS NOT NULL AND published_at <= ?", StatusScheduled, now).
		Updates(map[string]any{"status": StatusPublish, "updated_at": now})
	return res.RowsAffected, res.Error
}
