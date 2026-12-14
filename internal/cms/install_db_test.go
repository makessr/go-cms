package cms

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
)

// 安装向导只提供 MySQL 与 PostgreSQL；SQLite 仅保留在本地构建、测试与旧站点兼容路径。
func TestInstallWizardDropsSQLite(t *testing.T) {
	if len(dbDrivers) != 2 {
		t.Fatalf("安装向导应只提供 2 个数据库选项，得到 %d", len(dbDrivers))
	}
	values := []string{dbDrivers[0].Value, dbDrivers[1].Value}
	if values[0] != DriverMySQL || values[1] != DriverPostgres {
		t.Fatalf("安装向导数据库选项 = %v，期望 [mysql postgres]", values)
	}
	if validDriver(DriverSQLite) {
		t.Fatal("SQLite 不应被安装向导接受")
	}

	a := newTestApp(t)
	f, _, _, _, _ := a.installDefaults()
	if f.Driver != DriverMySQL || f.Port != "3306" {
		t.Fatalf("安装默认值 = %+v，期望 MySQL 3306", f)
	}

	gin.SetMode(gin.TestMode)
	req := httptest.NewRequest(http.MethodPost, "/install", strings.NewReader(url.Values{
		"driver":      {DriverSQLite},
		"sqlite_path": {filepath.Join(t.TempDir(), "cms.db")},
	}.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	w := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(w)
	c.Request = req
	got, _, _, _, _ := installForm(c)
	if got.Driver != DriverSQLite || validDriver(got.Driver) {
		t.Fatalf("表单里的 sqlite 驱动应被保留并判为不支持，得到 %+v", got)
	}

	req = httptest.NewRequest(http.MethodPost, "/install", strings.NewReader(url.Values{}.Encode()))
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	w = httptest.NewRecorder()
	c, _ = gin.CreateTestContext(w)
	c.Request = req
	got, _, _, _, _ = installForm(c)
	if got.Driver != DriverMySQL {
		t.Fatalf("未提交 driver 时应默认 MySQL，得到 %q", got.Driver)
	}
}

// 安装页不再渲染 SQLite 选项与字段，默认选中 MySQL。
func TestInstallPageHidesSQLite(t *testing.T) {
	gin.SetMode(gin.TestMode)
	a := newTestApp(t)
	a.setInstalled(false)
	chdirModuleRoot(t)
	if err := a.loadTemplates(); err != nil {
		t.Fatalf("加载模板失败: %v", err)
	}

	engine := gin.New()
	engine.GET("/install", a.installPage)
	req := httptest.NewRequest(http.MethodGet, "/install?token="+a.installToken(), nil)
	req.Host = "localhost:8080"
	req.RemoteAddr = "127.0.0.1:5555"
	w := httptest.NewRecorder()
	engine.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("打开安装页得到 %d，期望 200", w.Code)
	}
	body := w.Body.String()
	if strings.Contains(strings.ToLower(body), "sqlite") {
		t.Fatal("安装页不应再出现 SQLite")
	}
	for _, want := range []string{`name="driver" value="mysql" checked`, `data-driver="mysql"`, `name="driver" value="postgres"`, `data-driver="postgres"`, "MySQL / MariaDB", "PostgreSQL"} {
		if !strings.Contains(body, want) {
			t.Fatalf("安装页缺少 %q", want)
		}
	}
}

// 直接提交 driver=sqlite（含测试连接）应给出中文错误，不写配置文件。
func TestInstallRejectsSQLiteSubmit(t *testing.T) {
	gin.SetMode(gin.TestMode)
	a := newTestApp(t)
	a.setInstalled(false)
	chdirModuleRoot(t)
	if err := a.loadTemplates(); err != nil {
		t.Fatalf("加载模板失败: %v", err)
	}

	engine := gin.New()
	engine.POST("/install", a.installSubmit)
	engine.POST("/install/test", a.installTest)
	form := url.Values{
		"driver":             {DriverSQLite},
		"sqlite_path":        {filepath.Join(t.TempDir(), "cms.db")},
		"admin_user":         {"adminx"},
		"admin_pass":         {"admin12345"},
		"admin_pass_confirm": {"admin12345"},
	}
	post := func(path string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(form.Encode()))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		req.RemoteAddr = "127.0.0.1:5555"
		w := httptest.NewRecorder()
		engine.ServeHTTP(w, req)
		return w
	}

	for _, path := range []string{"/install", "/install/test"} {
		w := post(path)
		if w.Code != http.StatusOK {
			t.Fatalf("%s 应停留在安装页（200），得到 %d", path, w.Code)
		}
		if !strings.Contains(w.Body.String(), "请选择支持的数据库类型") {
			t.Fatalf("%s 缺少不支持驱动的中文提示", path)
		}
	}
	if _, err := os.Stat(filepath.Join(a.cfg.DataDir, "config.json")); !os.IsNotExist(err) {
		t.Fatalf("拒绝 SQLite 时不应写 config.json，Stat 错误 = %v", err)
	}
}
