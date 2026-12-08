package cms

import (
	"net"
	"os"
	"strings"
	"sync"

	"github.com/lionsoul2014/ip2region/binding/golang/xdb"
)

// geoService 用离线 ip2region 库把 IP 转成「归属地」，例如 广东、北京、香港。
// 没有库文件时静默降级：region 返回空串，页面不显示归属地。
type geoService struct {
	searcher *xdb.Searcher
	mu       sync.RWMutex
	cache    map[string]string
}

// openGeoService 依次尝试给定路径，命中第一个可用的 .xdb 文件。
func openGeoService(paths ...string) *geoService {
	for _, p := range paths {
		if p == "" {
			continue
		}
		if _, err := os.Stat(p); err != nil {
			continue
		}
		content, err := xdb.LoadContentFromFile(p)
		if err != nil {
			continue
		}
		searcher, err := xdb.NewWithBuffer(xdb.IPv4, content)
		if err != nil {
			continue
		}
		return &geoService{searcher: searcher, cache: map[string]string{}}
	}
	return nil
}

// region 返回 IP 的归属地简称；内网、非法 IP 或库缺失时返回空串。
func (g *geoService) region(ip string) string {
	ip = normalizeIP(ip)
	if g == nil || g.searcher == nil || ip == "" {
		return ""
	}
	if isPrivateIP(ip) {
		return "内网"
	}
	g.mu.RLock()
	if v, ok := g.cache[ip]; ok {
		g.mu.RUnlock()
		return v
	}
	g.mu.RUnlock()

	raw, err := g.searcher.Search(ip)
	if err != nil {
		return ""
	}
	out := shortenRegion(raw)

	g.mu.Lock()
	if len(g.cache) > 4096 {
		g.cache = map[string]string{}
	}
	g.cache[ip] = out
	g.mu.Unlock()
	return out
}

// normalizeIP 把 ::1 之类的本地写法收敛成 IPv4 形式，去掉端口与 IPv6 方括号。
func normalizeIP(ip string) string {
	ip = strings.TrimSpace(ip)
	if ip == "" {
		return ""
	}
	if host, _, err := net.SplitHostPort(ip); err == nil {
		ip = host
	}
	ip = strings.Trim(ip, "[]")
	if ip == "::1" || ip == "::" {
		return "127.0.0.1"
	}
	return ip
}

func isPrivateIP(ip string) bool {
	parsed := net.ParseIP(ip)
	if parsed == nil {
		return true
	}
	return parsed.IsLoopback() || parsed.IsPrivate() || parsed.IsUnspecified() ||
		parsed.IsLinkLocalUnicast() || parsed.IsLinkLocalMulticast()
}

// shortenRegion 把 "中国|0|广东省|深圳市|电信" 收敛成 "广东"。
func shortenRegion(raw string) string {
	parts := strings.Split(raw, "|")
	if len(parts) < 3 {
		return ""
	}
	province := strings.TrimSpace(parts[2])
	if province == "" || province == "0" {
		// 境外地址第三段为 0，退化成国家名。
		country := strings.TrimSpace(parts[0])
		if country == "中国" || country == "0" {
			return ""
		}
		return country
	}
	for _, suffix := range []string{"壮族自治区", "回族自治区", "维吾尔自治区", "特别行政区", "自治区", "省", "市"} {
		if strings.HasSuffix(province, suffix) && len([]rune(province)) > len([]rune(suffix)) {
			province = strings.TrimSuffix(province, suffix)
			break
		}
	}
	runes := []rune(province)
	if len(runes) > 8 {
		province = string(runes[:8])
	}
	return province
}
