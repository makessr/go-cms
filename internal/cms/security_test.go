package cms

import (
	"crypto/tls"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
)

// TestRequestSecure 覆盖「Nginx 终止 HTTPS」的场景：请求本身没有 TLS，
// 但带 X-Forwarded-Proto: https 时也要认为走的是 HTTPS。
func TestRequestSecure(t *testing.T) {
	gin.SetMode(gin.TestMode)

	makeCtx := func(tlsOn bool, proto string) *gin.Context {
		c, _ := gin.CreateTestContext(httptest.NewRecorder())
		req := httptest.NewRequest("GET", "/", nil)
		if tlsOn {
			req.TLS = &tls.ConnectionState{}
		}
		if proto != "" {
			req.Header.Set("X-Forwarded-Proto", proto)
		}
		c.Request = req
		return c
	}

	cases := []struct {
		name  string
		tlsOn bool
		proto string
		want  bool
	}{
		{"直连 TLS", true, "", true},
		{"纯 HTTP", false, "", false},
		{"反代声明 https", false, "https", true},
		{"反代声明大写 HTTPS", false, "HTTPS", true},
		{"反代链路取第一个", false, "https, http", true},
		{"反代声明 http", false, "http", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := requestSecure(makeCtx(tc.tlsOn, tc.proto)); got != tc.want {
				t.Fatalf("requestSecure = %v, want %v", got, tc.want)
			}
		})
	}
}
