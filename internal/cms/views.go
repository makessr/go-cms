package cms

import (
	"log"
	"time"

	"gorm.io/gorm"
)

const (
	// 攒够这么多浏览再落库：一次 GET 一次写会把 SQLite 的写锁拖成串行瓶颈。
	viewsFlushThreshold = 64
	// 低流量站点也要定期落库，避免重启丢掉未写入的浏览数。
	viewsFlushMaxAge = 2 * time.Minute
)

// recordView 累计一次浏览，返回页面应当叠加的增量（含尚未落库的部分）。
func (a *App) recordView(id uint) int {
	a.viewsMu.Lock()
	if a.viewsPending == nil {
		a.viewsPending = map[uint]int{}
	}
	a.viewsPending[id]++
	total := 0
	for _, n := range a.viewsPending {
		total += n
	}
	show := a.viewsPending[id]
	var flush map[uint]int
	if total >= viewsFlushThreshold || (!a.viewsDirtyAt.IsZero() && time.Since(a.viewsDirtyAt) > viewsFlushMaxAge) {
		flush = a.viewsPending
		a.viewsPending = map[uint]int{}
		a.viewsDirtyAt = time.Time{}
		show = 1
	} else if a.viewsDirtyAt.IsZero() {
		a.viewsDirtyAt = time.Now()
	}
	a.viewsMu.Unlock()

	a.flushViews(flush)
	return show
}

// flushViewsNow 立即把未落库的浏览数写入数据库（测试与关停时用）。
func (a *App) flushViewsNow() {
	a.viewsMu.Lock()
	pending := a.viewsPending
	a.viewsPending = nil
	a.viewsDirtyAt = time.Time{}
	a.viewsMu.Unlock()
	a.flushViews(pending)
}

func (a *App) flushViews(pending map[uint]int) {
	if len(pending) == 0 || a.db == nil {
		return
	}
	for id, n := range pending {
		if err := a.db.Model(&Post{}).Where("id = ?", id).
			UpdateColumn("views", gorm.Expr("views + ?", n)).Error; err != nil {
			log.Printf("浏览数落库失败 post=%d: %v", id, err)
		}
	}
}

// FlushViews 在进程退出前把未落库的浏览数写入数据库，避免重启丢失。
func (a *App) FlushViews() {
	a.flushViewsNow()
}
