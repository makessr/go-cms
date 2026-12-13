package cms

import (
	"strconv"
	"sync"
	"time"
)

// cacheStore 是一个带「代」的进程内 TTL 缓存。
//
// 写操作（后台 POST、评论提交等）会调用 Bump 让所有旧键立刻失效，
// 因此不需要在每处写逻辑里精确删除缓存项。
type cacheStore struct {
	mu    sync.RWMutex
	gen   uint64
	items map[string]cacheItem
}

type cacheItem struct {
	value any
	exp   time.Time
}

// newCacheStore 创建空缓存。
func newCacheStore() *cacheStore {
	return &cacheStore{items: make(map[string]cacheItem)}
}

// Generation 返回当前代号，用于拼进缓存键。
func (c *cacheStore) Generation() uint64 {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return c.gen
}

// Get 读取缓存；过期或不存在返回 false。
func (c *cacheStore) Get(key string) (any, bool) {
	c.mu.RLock()
	item, ok := c.items[key]
	c.mu.RUnlock()
	if !ok || time.Now().After(item.exp) {
		return nil, false
	}
	return item.value, true
}

// Set 写入缓存并设置存活时间。
func (c *cacheStore) Set(key string, value any, ttl time.Duration) {
	c.mu.Lock()
	c.items[key] = cacheItem{value: value, exp: time.Now().Add(ttl)}
	c.mu.Unlock()
}

// Bump 让所有旧代缓存失效，并顺手清理过期项。
func (c *cacheStore) Bump() {
	c.mu.Lock()
	c.gen++
	if len(c.items) > 256 {
		now := time.Now()
		for k, item := range c.items {
			if now.After(item.exp) {
				delete(c.items, k)
			}
		}
	}
	c.mu.Unlock()
}

// Size 返回当前缓存键数量，便于观察与测试。
func (c *cacheStore) Size() int {
	c.mu.RLock()
	defer c.mu.RUnlock()
	return len(c.items)
}

// frontSidebar 是前台右侧栏与概览统计的聚合数据。
type frontSidebar struct {
	Recent     []Post
	Popular    []Post
	Replies    []Comment
	Posts      int64
	Views      int64
	Comments   int64
	Categories []categoryLink
	Tags       []tagLink
}

// frontSidebarData 返回侧栏聚合数据，命中缓存时跳过数据库查询。
func (a *App) frontSidebarData() frontSidebar {
	key := "front:sidebar:" + strconv.FormatUint(a.cache.Generation(), 10)
	if v, ok := a.cache.Get(key); ok {
		if data, castOK := v.(frontSidebar); castOK {
			return data
		}
	}

	var data frontSidebar
	a.db.Preload("Author").Preload("Category").
		Where("type = ? AND status = ?", TypePost, StatusPublish).
		Order("published_at desc, id desc").Limit(5).Find(&data.Recent)
	a.db.Preload("Category").
		Where("type = ? AND status = ?", TypePost, StatusPublish).
		Order("views desc, published_at desc").Limit(5).Find(&data.Popular)
	a.db.Preload("Post").Preload("User").
		Where("status = ?", StatusApproved).
		Order("created_at desc").Limit(4).Find(&data.Replies)
	data.Categories = a.categoriesWithCounts()
	data.Tags = a.contentTagsWithCounts(12)

	type postStat struct {
		Posts int64
		Views int64
	}
	var stat postStat
	a.db.Model(&Post{}).Select("count(*) as posts, coalesce(sum(views), 0) as views").
		Where("type = ? AND status = ?", TypePost, StatusPublish).Scan(&stat)
	data.Posts, data.Views = stat.Posts, stat.Views

	var comments int64
	a.db.Model(&Comment{}).Where("status = ?", StatusApproved).Count(&comments)
	data.Comments = comments

	a.cache.Set(key, data, 30*time.Second)
	return data
}
