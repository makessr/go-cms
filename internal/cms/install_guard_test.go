package cms

import (
	"crypto/tls"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
)

// 安装向导页面在数据库打开之前就要能访问。浏览器里残留一个 cms_session
// Cookie（同一主机换端口、或重装前的老站点）时，会话中间件不能去查库。
func TestSessionMiddlewareWithoutDatabase(t *testing.T) {
	gin.SetMode(gin.TestMode)
	a := &App{}

	r := gin.New()
	r.Use(a.sessionMiddleware())
	r.GET("/install", func(c *gin.Context) { c.String(http.StatusOK, "install") })

	req := httptest.NewRequest(http.MethodGet, "/install", nil)
	req.AddCookie(&http.Cookie{Name: sessionCookie, Value: "stale-token"})
	w := httptest.NewRecorder()
	r.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("带旧 Cookie 打开安装页得到 %d，期望 200", w.Code)
	}
	if body := w.Body.String(); body != "install" {
		t.Fatalf("安装页响应被替换：%q", body)
	}
}

// 安装提交前必须真实检查目录可写：把上传目录指向一个已存在的文件
// （Windows 下 os.Chmod 不可靠，用「路径是文件」制造失败），应停在
// 安装页、返回中文错误、保留已填字段，且不写 config.json。
func TestInstallGuardRejectsUnwritableDir(t *testing.T) {
	gin.SetMode(gin.TestMode)
	a := newTestApp(t)
	a.setInstalled(false)
	chdirModuleRoot(t)
	if err := a.loadTemplates(); err != nil {
		t.Fatalf("加载模板失败: %v", err)
	}

	if err := checkInstallDirWritable(t.TempDir()); err != nil {
		t.Fatalf("可写的临时目录不应报错: %v", err)
	}
	blocked := filepath.Join(t.TempDir(), "uploads")
	if err := os.WriteFile(blocked, []byte("not a dir"), 0o644); err != nil {
		t.Fatalf("准备占位文件失败: %v", err)
	}
	a.cfg.UploadDir = blocked

	engine := gin.New()
	engine.POST("/install", a.installSubmit)
	form := url.Values{
		"driver":             {DriverMySQL},
		"mysql_host":         {"127.0.0.1"},
		"mysql_port":         {"3306"},
		"mysql_user":         {"gocms"},
		"mysql_name":         {"gocms"},
		"site_title":         {"我的站点"},
		"admin_user":         {"adminx"},
		"admin_pass":         {"admin12345"},
		"admin_pass_confirm": {"admin12345"},
	}
	req := httptest.NewRequest(http.MethodPost, "/install", strings.NewReader(form.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.RemoteAddr = "127.0.0.1:5555"
	w := httptest.NewRecorder()
	engine.ServeHTTP(w, req)

	if w.Code != http.StatusOK {
		t.Fatalf("目录不可写时应停留在安装页（200），得到 %d", w.Code)
	}
	body := w.Body.String()
	if !strings.Contains(body, "目录不可写") || !strings.Contains(body, blocked) {
		t.Fatalf("缺少「目录不可写：<路径>」中文提示，响应：%s", body)
	}
	if !strings.Contains(body, `value="adminx"`) {
		t.Fatal("出错后应保留已填的管理员账号")
	}
	if _, err := os.Stat(filepath.Join(a.cfg.DataDir, "config.json")); !os.IsNotExist(err) {
		t.Fatalf("目录检查失败时不应写 config.json，Stat 错误 = %v", err)
	}
}

// 模板目录必须存在且至少有一个 .html，否则安装后所有页面都会渲染失败。
func TestInstallGuardTemplateDir(t *testing.T) {
	empty := t.TempDir()
	if err := checkInstallTemplates(empty); err == nil {
		t.Fatal("空模板目录应报错")
	}
	if err := os.WriteFile(filepath.Join(empty, "layout.html"), []byte("x"), 0o644); err != nil {
		t.Fatalf("写入模板文件失败: %v", err)
	}
	if err := checkInstallTemplates(empty); err != nil {
		t.Fatalf("含 .html 的模板目录不应报错: %v", err)
	}
	if err := checkInstallTemplates(filepath.Join(empty, "missing")); err == nil {
		t.Fatal("不存在的模板目录应报错")
	}
}

// 公网地址走纯 HTTP 时给出明文传输警告；本机 / 内网 / HTTPS 不提示。
func TestInstallGuardHTTPWarning(t *testing.T) {
	gin.SetMode(gin.TestMode)
	mk := func(host, remote string, secure bool, proto string) *gin.Context {
		req := httptest.NewRequest(http.MethodGet, "/install", nil)
		req.Host = host
		req.RemoteAddr = remote
		if secure {
			req.TLS = &tls.ConnectionState{}
		}
		if proto != "" {
			req.Header.Set("X-Forwarded-Proto", proto)
		}
		w := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(w)
		c.Request = req
		return c
	}

	cases := []struct {
		name   string
		host   string
		remote string
		secure bool
		proto  string
		want   bool
	}{
		{"公网域名 HTTP", "example.com", "203.0.113.9:5555", false, "", true},
		{"公网域名带端口", "example.com:8080", "203.0.113.9:5555", false, "", true},
		{"公网 IP HTTP", "203.0.113.9:80", "203.0.113.9:5555", false, "", true},
		{"反代声明 http", "example.com", "203.0.113.9:5555", false, "http", true},
		{"localhost 无端口", "localhost", "127.0.0.1:5555", false, "", false},
		{"localhost 带端口", "localhost:8080", "127.0.0.1:5555", false, "", false},
		{"127.0.0.1", "127.0.0.1:8080", "127.0.0.1:5555", false, "", false},
		{"IPv6 回环", "[::1]:8080", "[::1]:5555", false, "", false},
		{"内网 192.168", "192.168.1.10:8080", "192.168.1.10:5555", false, "", false},
		{"内网 10.x", "10.0.0.5:8080", "10.0.0.5:5555", false, "", false},
		{"直连 TLS 公网", "example.com", "203.0.113.9:5555", true, "", false},
		{"反代声明 https", "example.com", "203.0.113.9:5555", false, "https", false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := installHTTPSWarning(mk(tc.host, tc.remote, tc.secure, tc.proto))
			if tc.want {
				if got != installHTTPWarningText {
					t.Fatalf("应提示明文传输警告，得到 %q", got)
				}
				return
			}
			if got != "" {
				t.Fatalf("不应提示警告，得到 %q", got)
			}
		})
	}
}

// 安装页要把警告渲染出来：公网 HTTP 访问显示，本机访问不显示。
func TestInstallGuardPageShowsHTTPWarning(t *testing.T) {
	gin.SetMode(gin.TestMode)
	a := newTestApp(t)
	a.setInstalled(false)
	chdirModuleRoot(t)
	if err := a.loadTemplates(); err != nil {
		t.Fatalf("加载模板失败: %v", err)
	}
	token := a.installToken()

	engine := gin.New()
	engine.GET("/install", a.installPage)
	fetch := func(host, remote string) string {
		req := httptest.NewRequest(http.MethodGet, "/install?token="+token, nil)
		req.Host = host
		req.RemoteAddr = remote
		w := httptest.NewRecorder()
		engine.ServeHTTP(w, req)
		if w.Code != http.StatusOK {
			t.Fatalf("Host=%s 打开安装页得到 %d，期望 200", host, w.Code)
		}
		return w.Body.String()
	}

	if body := fetch("example.com", "203.0.113.9:5555"); !strings.Contains(body, installHTTPWarningText) {
		t.Fatal("公网 HTTP 访问安装页应显示明文传输警告")
	}
	if body := fetch("localhost:8080", "127.0.0.1:5555"); strings.Contains(body, installHTTPWarningText) {
		t.Fatal("本机访问安装页不应显示明文传输警告")
	}
}
