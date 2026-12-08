package cms

import (
	"fmt"
	"log/slog"
	"math"
	"net/http"
	"os"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
)

const (
	// requestIDHeader 是请求标识的透传/回写头。
	requestIDHeader = "X-Request-ID"
	// requestIDKey 是 Gin 上下文里保存请求标识的键。
	requestIDKey = "request_id"
	// metricsRecent5xxLimit 是后台页保留的最近 5xx 条数。
	metricsRecent5xxLimit = 50
	// metricsLatencyWindow 是平均 / P95 延迟使用的滑动窗口（最近若干条请求）。
	metricsLatencyWindow = 1000
)

// accessLogger 输出单行 JSON，便于日志系统按字段检索；默认写 stderr，与标准日志一致。
var accessLogger = slog.New(slog.NewJSONHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelInfo}))

// requestError 是一条 5xx 观测记录。
type requestError struct {
	Time       time.Time
	RequestID  string
	Method     string
	Path       string
	Status     int
	DurationMS float64
}

// metricsSnapshot 是后台页与 /healthz 读取的汇总快照。
type metricsSnapshot struct {
	UptimeSeconds int64
	Total         uint64
	Status2xx     uint64
	Status3xx     uint64
	Status4xx     uint64
	Status5xx     uint64
	Pct2xx        float64
	Pct3xx        float64
	Pct4xx        float64
	Pct5xx        float64
	AvgLatencyMS  float64
	P95LatencyMS  float64
	SampleCount   int
	// Recent5xx 按时间倒序（最新在前）。
	Recent5xx []requestError
}

// metricsStore 是进程内、无外部依赖的请求指标。所有方法都做了 nil 保护：
// 测试里直接 &App{} 构建的实例没有指标存储时按空数据展示，不影响业务。
type metricsStore struct {
	mu        sync.Mutex
	startedAt time.Time
	total     uint64
	status2xx uint64
	status3xx uint64
	status4xx uint64
	status5xx uint64

	durations []float64 // 环形的最近耗时（毫秒）
	durNext   int
	durCount  int

	recent5xx []requestError // 按时间正序，最多 metricsRecent5xxLimit 条
}

func newMetricsStore() *metricsStore {
	return &metricsStore{
		startedAt: time.Now(),
		durations: make([]float64, metricsLatencyWindow),
	}
}

// observe 记录一次请求。rec.DurationMS 由调用方按实际耗时填入。
func (m *metricsStore) observe(status int, rec requestError) {
	if m == nil {
		return
	}
	m.mu.Lock()
	defer m.mu.Unlock()

	m.total++
	switch status / 100 {
	case 2:
		m.status2xx++
	case 3:
		m.status3xx++
	case 4:
		m.status4xx++
	case 5:
		m.status5xx++
	}

	if len(m.durations) != metricsLatencyWindow {
		m.durations = make([]float64, metricsLatencyWindow)
		m.durNext = 0
		m.durCount = 0
	}
	m.durations[m.durNext] = rec.DurationMS
	m.durNext = (m.durNext + 1) % metricsLatencyWindow
	if m.durCount < metricsLatencyWindow {
		m.durCount++
	}

	if status >= http.StatusInternalServerError {
		m.recent5xx = append(m.recent5xx, rec)
		if len(m.recent5xx) > metricsRecent5xxLimit {
			m.recent5xx = m.recent5xx[len(m.recent5xx)-metricsRecent5xxLimit:]
		}
	}
}

// snapshot 返回一份互不影响的汇总数据。
func (m *metricsStore) snapshot() metricsSnapshot {
	if m == nil {
		return metricsSnapshot{}
	}

	m.mu.Lock()
	defer m.mu.Unlock()

	snap := metricsSnapshot{
		Total:     m.total,
		Status2xx: m.status2xx,
		Status3xx: m.status3xx,
		Status4xx: m.status4xx,
		Status5xx: m.status5xx,
	}
	if !m.startedAt.IsZero() {
		snap.UptimeSeconds = int64(time.Since(m.startedAt).Seconds())
	}
	if snap.Total > 0 {
		total := float64(snap.Total)
		snap.Pct2xx = float64(snap.Status2xx) / total * 100
		snap.Pct3xx = float64(snap.Status3xx) / total * 100
		snap.Pct4xx = float64(snap.Status4xx) / total * 100
		snap.Pct5xx = float64(snap.Status5xx) / total * 100
	}

	snap.SampleCount = m.durCount
	if m.durCount > 0 {
		values := make([]float64, 0, m.durCount)
		if m.durCount < metricsLatencyWindow {
			values = append(values, m.durations[:m.durCount]...)
		} else {
			values = append(values, m.durations...)
		}
		var sum float64
		for _, v := range values {
			sum += v
		}
		snap.AvgLatencyMS = sum / float64(len(values))

		sort.Float64s(values)
		idx := int(math.Ceil(0.95*float64(len(values)))) - 1
		if idx < 0 {
			idx = 0
		}
		snap.P95LatencyMS = values[idx]
	}

	for i := len(m.recent5xx) - 1; i >= 0; i-- {
		snap.Recent5xx = append(snap.Recent5xx, m.recent5xx[i])
	}
	return snap
}

// totalRequests 供 /healthz 使用。
func (m *metricsStore) totalRequests() uint64 {
	if m == nil {
		return 0
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.total
}

// observabilityMiddleware 负责请求 ID、指标计数与 5xx 结构化日志。
// 它必须注册在 gin.Recovery 之外：panic 被 Recovery 转成 500 后，这里仍能记到真实状态码。
func (a *App) observabilityMiddleware() gin.HandlerFunc {
	return func(c *gin.Context) {
		start := time.Now()
		method := c.Request.Method
		path := c.Request.URL.Path // 只取路径，绝不记录查询串
		ip := c.ClientIP()

		rid := normalizeRequestID(c.GetHeader(requestIDHeader))
		if rid == "" {
			rid = randomHex(16)
		}
		c.Set(requestIDKey, rid)
		c.Header(requestIDHeader, rid)

		defer func() {
			status := c.Writer.Status()
			durationMS := math.Round(float64(time.Since(start).Microseconds())/1000*100) / 100

			a.metrics.observe(status, requestError{
				Time:       start,
				RequestID:  rid,
				Method:     method,
				Path:       truncateRunes(path, 300),
				Status:     status,
				DurationMS: durationMS,
			})

			if status >= http.StatusInternalServerError {
				accessLogger.Error("http_request_5xx",
					"request_id", rid,
					"method", method,
					"path", path,
					"status", status,
					"duration_ms", durationMS,
					"ip", ip,
				)
			}
		}()

		c.Next()
	}
}

// normalizeRequestID 只接受常见的可打印 ASCII 标识，避免把奇怪的头内容写进日志或响应头。
// 不合法时返回空字符串，由调用方生成新 ID。
func normalizeRequestID(v string) string {
	v = strings.TrimSpace(v)
	if v == "" || len(v) > 128 {
		return ""
	}
	for i := 0; i < len(v); i++ {
		ch := v[i]
		switch {
		case ch >= 'a' && ch <= 'z':
		case ch >= 'A' && ch <= 'Z':
		case ch >= '0' && ch <= '9':
		case ch == '-', ch == '_', ch == '.':
		default:
			return ""
		}
	}
	return v
}

// adminMetrics 渲染后台运行指标页。
func (a *App) adminMetrics(c *gin.Context) {
	snap := a.metrics.snapshot()
	a.adminRender(c, http.StatusOK, "admin/metrics", gin.H{
		"title":   "运行指标",
		"active":  "metrics",
		"metrics": snap,
		"uptime":  formatUptime(snap.UptimeSeconds),
	})
}

// formatUptime 把秒数转成适合页面展示的中文时长。
func formatUptime(seconds int64) string {
	if seconds < 0 {
		seconds = 0
	}
	days := seconds / 86400
	hours := (seconds % 86400) / 3600
	minutes := (seconds % 3600) / 60
	secs := seconds % 60
	switch {
	case days > 0:
		return fmt.Sprintf("%d 天 %d 小时", days, hours)
	case hours > 0:
		return fmt.Sprintf("%d 小时 %d 分钟", hours, minutes)
	case minutes > 0:
		return fmt.Sprintf("%d 分钟 %d 秒", minutes, secs)
	default:
		return fmt.Sprintf("%d 秒", secs)
	}
}
