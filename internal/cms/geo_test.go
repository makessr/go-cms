package cms

import "testing"

func TestShortenRegion(t *testing.T) {
	cases := []struct {
		raw  string
		want string
	}{
		{"中国|0|广东省|深圳市|电信", "广东"},
		{"中国|0|北京|北京市|联通", "北京"},
		{"中国|0|内蒙古自治区|呼和浩特市|移动", "内蒙古"},
		{"中国|0|新疆维吾尔自治区|乌鲁木齐市|电信", "新疆"},
		{"中国|0|香港特别行政区|香港|电讯盈科", "香港"},
		{"美国|0|0|0|0", "美国"},
		{"", ""},
		{"bad", ""},
	}
	for _, c := range cases {
		if got := shortenRegion(c.raw); got != c.want {
			t.Errorf("shortenRegion(%q) = %q, want %q", c.raw, got, c.want)
		}
	}
}

func TestShortenRegionTruncatesLongNames(t *testing.T) {
	got := shortenRegion("中国|0|某个特别长的省级行政区名称|某市|某运营商")
	if n := len([]rune(got)); n > 8 {
		t.Fatalf("shortenRegion 未截断：%q（%d 字）", got, n)
	}
}

func TestNormalizeIP(t *testing.T) {
	cases := map[string]string{
		"127.0.0.1:8080": "127.0.0.1",
		"[::1]:80":       "127.0.0.1",
		"::1":            "127.0.0.1",
		"  8.8.8.8 ":     "8.8.8.8",
		"":               "",
	}
	for in, want := range cases {
		if got := normalizeIP(in); got != want {
			t.Errorf("normalizeIP(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestIsPrivateIP(t *testing.T) {
	private := []string{"127.0.0.1", "10.1.2.3", "192.168.1.1", "172.16.0.1", "::1", "not-an-ip"}
	for _, ip := range private {
		if !isPrivateIP(ip) {
			t.Errorf("isPrivateIP(%q) 应为 true", ip)
		}
	}
	public := []string{"8.8.8.8", "1.1.1.1", "114.114.114.114"}
	for _, ip := range public {
		if isPrivateIP(ip) {
			t.Errorf("isPrivateIP(%q) 应为 false", ip)
		}
	}
}

func TestGeoServiceRegionWithoutDatabase(t *testing.T) {
	g := openGeoService("/nonexistent/ip2region.xdb")
	if g != nil {
		t.Fatalf("缺失数据库时应返回 nil，得到 %#v", g)
	}
	if got := g.region("8.8.8.8"); got != "" {
		t.Fatalf("nil geoService 应返回空字符串，得到 %q", got)
	}
}

func TestUsernamePattern(t *testing.T) {
	ok := []string{"abc", "a_b_1", "testuser1", "ABCDEFGHIJKLMNOPQRST"}
	bad := []string{"ab", "带中文", "a b", "a-b", "a.b", "abc!def", "abcdefghijklmnopqrstu"}
	for _, s := range ok {
		if !usernamePattern.MatchString(s) {
			t.Errorf("usernamePattern 应接受 %q", s)
		}
	}
	for _, s := range bad {
		if usernamePattern.MatchString(s) {
			t.Errorf("usernamePattern 应拒绝 %q", s)
		}
	}
}
