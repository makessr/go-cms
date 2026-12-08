package cms

import (
	"fmt"
	"net/http"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"
)

// installGateMiddleware 在尚未安装时把除安装页与静态资源外的请求导到 /install。
func (a *App) installGateMiddleware() gin.HandlerFunc {
	return func(c *gin.Context) {
		if a.Installed() {
			c.Next()
			return
		}
		path := c.Request.URL.Path
		if strings.HasPrefix(path, "/install") || strings.HasPrefix(path, "/static/") || strings.HasPrefix(path, "/uploads/") {
			c.Next()
			return
		}
		c.Redirect(http.StatusFound, "/install")
		c.Abort()
	}
}

// installDefaults 返回安装向导的默认值。
func (a *App) installDefaults() (dbForm, string, string, string, int) {
	path := a.cfg.DBPath
	if path == "" {
		path = "data/cms.db"
	}
	return dbForm{
			Driver: DriverSQLite,
			Path:   path,
			Host:   "127.0.0.1",
			Port:   "3306",
			User:   "root",
			Name:   "gocms",
			SSL:    "disable",
		},
		"我的 CMS 站点",
		a.cfg.SeedUser,
		a.cfg.SeedEmail,
		200
}

// installView 组装安装页模板数据。
func (a *App) installView(c *gin.Context, f dbForm, siteTitle, adminUser, adminMail string, demo int, errMsg, notice string) gin.H {
	if demo < 0 {
		demo = 0
	}
	return gin.H{
		"csrf":      a.csrf(c),
		"Drivers":   dbDrivers,
		"Form":      f,
		"SiteTitle": siteTitle,
		"AdminUser": adminUser,
		"AdminMail": adminMail,
		"Demo":      demo,
		"Error":     errMsg,
		"Notice":    notice,
	}
}

// installPage 渲染安装向导。
func (a *App) installPage(c *gin.Context) {
	if a.Installed() {
		c.Redirect(http.StatusFound, "/admin")
		return
	}
	f, title, user, mail, demo := a.installDefaults()
	a.render(c, http.StatusOK, "install/install", a.installView(c, f, title, user, mail, demo, c.Query("error"), ""))
}

// installForm 从表单里取出数据库与管理员信息。
func installForm(c *gin.Context) (dbForm, string, string, string, int) {
	f := dbForm{Driver: strings.TrimSpace(c.PostForm("driver"))}
	if f.Driver == "" {
		f.Driver = DriverSQLite
	}
	switch f.Driver {
	case DriverMySQL:
		f.Host = strings.TrimSpace(c.PostForm("mysql_host"))
		f.Port = strings.TrimSpace(c.PostForm("mysql_port"))
		f.User = strings.TrimSpace(c.PostForm("mysql_user"))
		f.Pass = c.PostForm("mysql_pass")
		f.Name = strings.TrimSpace(c.PostForm("mysql_name"))
	case DriverPostgres:
		f.Host = strings.TrimSpace(c.PostForm("pg_host"))
		f.Port = strings.TrimSpace(c.PostForm("pg_port"))
		f.User = strings.TrimSpace(c.PostForm("pg_user"))
		f.Pass = c.PostForm("pg_pass")
		f.Name = strings.TrimSpace(c.PostForm("pg_name"))
		f.SSL = strings.TrimSpace(c.PostForm("pg_ssl"))
	default:
		f.Path = strings.TrimSpace(c.PostForm("sqlite_path"))
	}
	siteTitle := strings.TrimSpace(c.PostForm("site_title"))
	adminUser := strings.TrimSpace(c.PostForm("admin_user"))
	adminMail := strings.TrimSpace(c.PostForm("admin_mail"))
	demo, _ := strconv.Atoi(c.PostForm("demo"))
	if demo > 2000 {
		demo = 2000
	}
	return f, siteTitle, adminUser, adminMail, demo
}

// installTest 只在表单里填写的连接参数上尝试连接，不写任何配置。
func (a *App) installTest(c *gin.Context) {
	f, title, user, mail, demo := installForm(c)
	dsn, err := buildDSN(f)
	if err != nil {
		a.renderInstallForm(c, f, title, user, mail, demo, err.Error(), "")
		return
	}
	db, err := openDB(f.Driver, dsn)
	if err != nil {
		a.renderInstallForm(c, f, title, user, mail, demo, fmt.Sprintf("连接失败：%v", err), "")
		return
	}
	sqlDB, err := db.DB()
	if err != nil {
		a.renderInstallForm(c, f, title, user, mail, demo, fmt.Sprintf("连接失败：%v", err), "")
		return
	}
	defer sqlDB.Close()
	if err := sqlDB.Ping(); err != nil {
		a.renderInstallForm(c, f, title, user, mail, demo, fmt.Sprintf("连接失败：%v", err), "")
		return
	}
	a.renderInstallForm(c, f, title, user, mail, demo, "", "连接成功，可以继续安装。")
}

// installSubmit 写入配置、建表并初始化管理员与示例内容。
func (a *App) installSubmit(c *gin.Context) {
	if a.Installed() {
		c.Redirect(http.StatusFound, "/admin")
		return
	}
	f, siteTitle, adminUser, adminMail, demo := installForm(c)
	if !validDriver(f.Driver) {
		a.renderInstallForm(c, f, siteTitle, adminUser, adminMail, demo, "请选择支持的数据库类型", "")
		return
	}
	if len(adminUser) < 3 {
		a.renderInstallForm(c, f, siteTitle, adminUser, adminMail, demo, "管理员账号至少 3 个字符", "")
		return
	}
	pass := c.PostForm("admin_pass")
	if len(pass) < minPasswordLength {
		a.renderInstallForm(c, f, siteTitle, adminUser, adminMail, demo, "管理员密码至少 8 位", "")
		return
	}
	if pass != c.PostForm("admin_pass_confirm") {
		a.renderInstallForm(c, f, siteTitle, adminUser, adminMail, demo, "两次输入的密码不一致", "")
		return
	}
	dsn, err := buildDSN(f)
	if err != nil {
		a.renderInstallForm(c, f, siteTitle, adminUser, adminMail, demo, err.Error(), "")
		return
	}

	a.installMu.Lock()
	defer a.installMu.Unlock()

	db, err := openDB(f.Driver, dsn)
	if err != nil {
		a.renderInstallForm(c, f, siteTitle, adminUser, adminMail, demo, fmt.Sprintf("连接数据库失败：%v", err), "")
		return
	}
	a.db = db
	a.cfg.Driver = f.Driver
	a.cfg.DSN = dsn
	a.cfg.SeedUser = adminUser
	a.cfg.SeedPass = pass
	a.cfg.SeedEmail = adminMail

	if err := a.migrate(); err != nil {
		a.db = nil
		a.renderInstallForm(c, f, siteTitle, adminUser, adminMail, demo, fmt.Sprintf("建表失败：%v", err), "")
		return
	}
	if err := a.seed(); err != nil {
		a.db = nil
		a.renderInstallForm(c, f, siteTitle, adminUser, adminMail, demo, fmt.Sprintf("初始化数据失败：%v", err), "")
		return
	}
	if siteTitle != "" {
		a.saveSettings(map[string]string{"site_title": siteTitle})
	}
	if demo > 0 {
		if _, err := a.generateDemoPosts(demo); err != nil {
			a.renderInstallForm(c, f, siteTitle, adminUser, adminMail, demo, fmt.Sprintf("生成示例文章失败：%v", err), "")
			return
		}
	}
	if err := saveRuntimeConfig(a.cfg.DataDir, f.Driver, dsn); err != nil {
		a.renderInstallForm(c, f, siteTitle, adminUser, adminMail, demo, fmt.Sprintf("写入配置文件失败：%v", err), "")
		return
	}
	SetPostPrefix(a.SiteSettings().PermalinkPrefix)
	a.setInstalled(true)
	a.SetFlash(c, "success", "安装完成，请使用刚刚设置的管理员账号登录。")
	c.Redirect(http.StatusFound, "/admin/login")
}

// renderInstallForm 重新渲染安装页并带上提示。
func (a *App) renderInstallForm(c *gin.Context, f dbForm, siteTitle, adminUser, adminMail string, demo int, errMsg, notice string) {
	a.render(c, http.StatusOK, "install/install", a.installView(c, f, siteTitle, adminUser, adminMail, demo, errMsg, notice))
}
