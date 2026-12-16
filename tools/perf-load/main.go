// Command perf-load 是 GoCMS 的轻量压测工具，只依赖 Go 标准库。
//
// 用法示例：
//
//	go run ./tools/perf-load -base http://127.0.0.1:18091 -c 16 -d 8s / /archives/go "/search?q=Go"
//
// 每个目标依次压测：先预热，再统计。输出每个目标的 RPS、成功/失败数、
// 延迟分位数（p50/p90/p95/p99/max）和状态码分布。
package main

import (
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

type result struct {
	Target    string
	RPS       float64
	Requests  int64
	OK        int64
	Failed    int64
	P50MS     float64
	P90MS     float64
	P95MS     float64
	P99MS     float64
	MaxMS     float64
	Statuses  string
	DurationS float64
}

func main() {
	base := flag.String("base", "http://127.0.0.1:18091", "站点根地址")
	concurrency := flag.Int("c", 16, "并发连接数")
	duration := flag.Duration("d", 8*time.Second, "每个目标的统计时长")
	warmup := flag.Duration("warmup", 2*time.Second, "每个目标的预热时长")
	timeout := flag.Duration("timeout", 10*time.Second, "单请求超时")
	flag.Usage = func() {
		fmt.Fprintf(os.Stderr, "用法: perf-load [flags] <path> [path...]\n")
		flag.PrintDefaults()
	}
	flag.Parse()

	targets := flag.Args()
	if len(targets) == 0 {
		targets = []string{"/"}
	}

	client := &http.Client{
		Timeout: *timeout,
		Transport: &http.Transport{
			MaxIdleConns:        *concurrency * 2,
			MaxIdleConnsPerHost: *concurrency * 2,
			IdleConnTimeout:     30 * time.Second,
			DisableCompression:  true,
		},
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}

	baseURL := strings.TrimRight(*base, "/")
	fmt.Printf("base=%s concurrency=%d duration=%s warmup=%s\n\n", baseURL, *concurrency, *duration, *warmup)
	fmt.Println("| 页面 | 并发 | RPS | 成功 | 失败 | p50(ms) | p90(ms) | p95(ms) | p99(ms) | max(ms) | 状态码 |")
	fmt.Println("|---|---:|---:|---:|---:|---:|---:|---:|---:|---:|---|")

	for _, t := range targets {
		u := t
		if !strings.HasPrefix(u, "http://") && !strings.HasPrefix(u, "https://") {
			if !strings.HasPrefix(u, "/") {
				u = "/" + u
			}
			u = baseURL + u
		}
		r := run(client, u, *concurrency, *warmup, *duration)
		fmt.Printf("| %s | %d | %.1f | %d | %d | %.1f | %.1f | %.1f | %.1f | %.1f | %s |\n",
			t, *concurrency, r.RPS, r.OK, r.Failed, r.P50MS, r.P90MS, r.P95MS, r.P99MS, r.MaxMS, r.Statuses)
	}
}

func run(client *http.Client, u string, concurrency int, warmup, duration time.Duration) result {
	if warmup > 0 {
		runPhase(client, u, concurrency, warmup)
	}
	var (
		mu     sync.Mutex
		lat    = make([]float64, 0, 4096)
		status = make(map[int]int64)
		okN    atomic.Int64
		failN  atomic.Int64
	)
	start := time.Now()
	phase := func() {
		var wg sync.WaitGroup
		wg.Add(concurrency)
		for i := 0; i < concurrency; i++ {
			go func() {
				defer wg.Done()
				for time.Since(start) < duration {
					reqStart := time.Now()
					code, err := doGet(client, u)
					elapsed := float64(time.Since(reqStart).Microseconds()) / 1000.0
					mu.Lock()
					lat = append(lat, elapsed)
					if err != nil {
						failN.Add(1)
						status[0]++
					} else {
						okN.Add(1)
						status[code]++
					}
					mu.Unlock()
				}
			}()
		}
		wg.Wait()
	}
	// 重置计时，预热阶段不统计。
	start = time.Now()
	phase()
	total := time.Since(start).Seconds()

	sort.Float64s(lat)
	n := len(lat)
	res := result{
		Target:    u,
		Requests:  int64(n),
		OK:        okN.Load(),
		Failed:    failN.Load(),
		DurationS: total,
		Statuses:  formatStatus(status),
	}
	if total > 0 {
		res.RPS = float64(n) / total
	}
	if n > 0 {
		res.P50MS = pct(lat, 0.50)
		res.P90MS = pct(lat, 0.90)
		res.P95MS = pct(lat, 0.95)
		res.P99MS = pct(lat, 0.99)
		res.MaxMS = lat[n-1]
	}
	return res
}

// runPhase 以固定并发做预热请求。
func runPhase(client *http.Client, u string, concurrency int, d time.Duration) {
	var wg sync.WaitGroup
	deadline := time.Now().Add(d)
	wg.Add(concurrency)
	for i := 0; i < concurrency; i++ {
		go func() {
			defer wg.Done()
			for time.Now().Before(deadline) {
				_, _ = doGet(client, u)
			}
		}()
	}
	wg.Wait()
}

func doGet(client *http.Client, u string) (int, error) {
	resp, err := client.Get(u)
	if err != nil {
		return 0, err
	}
	_, _ = io.Copy(io.Discard, resp.Body)
	_ = resp.Body.Close()
	return resp.StatusCode, nil
}

// pct 返回最近秩分位数；lat 已升序。
func pct(lat []float64, p float64) float64 {
	if len(lat) == 0 {
		return 0
	}
	idx := int(float64(len(lat)-1) * p)
	if idx < 0 {
		idx = 0
	}
	if idx >= len(lat) {
		idx = len(lat) - 1
	}
	return lat[idx]
}

func formatStatus(m map[int]int64) string {
	if len(m) == 0 {
		return "-"
	}
	keys := make([]int, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Ints(keys)
	parts := make([]string, 0, len(keys))
	for _, k := range keys {
		if k == 0 {
			parts = append(parts, fmt.Sprintf("err=%d", m[k]))
			continue
		}
		parts = append(parts, fmt.Sprintf("%d=%d", k, m[k]))
	}
	return strings.Join(parts, " ")
}
