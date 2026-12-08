package cms

import (
	"context"
	"net/http"
	"time"

	"github.com/gin-gonic/gin"
)

// processStart 用于计算运行时长；放在包级，测试与生产都不需要额外状态。
var processStart = time.Now()

// healthz 是给进程守护/负载均衡用的存活+就绪探针：
// 数据库 ping 不通返回 503，避免把请求打到一个连不上库的实例上。
func (a *App) healthz(c *gin.Context) {
	status := "ok"
	code := http.StatusOK

	ctx, cancel := context.WithTimeout(c.Request.Context(), 2*time.Second)
	defer cancel()

	if sqlDB, err := a.db.DB(); err != nil {
		status, code = "degraded", http.StatusServiceUnavailable
	} else if err := sqlDB.PingContext(ctx); err != nil {
		status, code = "degraded", http.StatusServiceUnavailable
	}

	c.JSON(code, gin.H{
		"status":         status,
		"version":        Version,
		"uptime_seconds": int64(time.Since(processStart).Seconds()),
		"requests_total": a.metrics.totalRequests(),
		"time":           time.Now().UTC().Format(time.RFC3339),
	})
}
