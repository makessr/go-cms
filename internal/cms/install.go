package cms

import (
	"crypto/subtle"
	"fmt"
	"log"
	"net"
	"net/http"
	"strconv"
	"strings"
	"sync"

	"github.com/gin-gonic/gin"
)

// installTokenKey 是安装令牌在 settings 表里的键名。
const installTokenKey = "install_token"

// installTokenMemory 在数据库尚未打开（安装前）时保存进程内的安装令牌。
// 安装向导必须在连库之前防住公网访问，此时没有 settings 表可写，只能在
// 进程内存里生成并打印到服务端日志。
var installTokenMemory struct {
	mu    sync.Mutex
	value string
}

// installToken 返回安装向导的一次性令牌，供 router.go 接线（页面展示/校验）。
// 数据库可用时优先读 settings；没有则生成 16 字节随机值，打印到服务端日志
// 并尽力写回 settings。令牌只对能看到本机日志或数据库的管理员可见。
func (a *App) installToken() string {
	if a.db != nil {
		if v := strings.TrimSpace(a.setting(installTokenKey, "")); v != "" {
			return v
		}
	}
	installTokenMemory.mu.Lock()
	defer installTokenMemory.mu.Unlock()
	if installTokenMemory.value != "" {
		return installTokenMemory.value
	}
	installTokenMemory.value = randomHex(16)
	log.Printf("安装令牌（首次安装访问 /install 时使用）：%s", installTokenMemory.value)
	if a.db != nil {
		if err := a.saveSettings(map[string]string{installTokenKey: installTokenMemory.value}); err != nil {
			log.Printf("保存安装令牌到 settings 失败: %v", err)
		}
	}
	return installTokenMemory.value
}

// installLocalRequest 判断请求是否来自本机（回环地址）。
// 只解析 RemoteAddr，不看 X-Forwarded-For 等代理头：那些头可被客户端伪造，
// 用它们判本机会让安装令牌形同虚设。
func installLocalRequest(c *gin.Context) bool {
	addr := strings.TrimSpace(c.Request.RemoteAddr)
	host := addr
	if h, _, err := net.SplitHostPort(addr); err == nil {
		host = h
	}
	ip := net.ParseIP(strings.Trim(host, "[]"))
	return ip != nil && ip.IsLoopback()
}

// installRequestAllowed 校验安装向导访问者：本机直连放行，否则必须携带
// 正确的安装令牌（query 参数 token 或表单字段 token）。
func (a *App) installRequestAllowed(c *gin.Context) bool {
	if installLocalRequest(c) {
		return true
	}
	token := strings.TrimSpace(c.Query("token"))
	if token == "" {
		token = strings.TrimSpace(c.PostForm("token"))
	}
	if token == "" {
		return false
	}
	// 常量时间比较，避免按比较耗时逐位猜令牌。
	return subtle.ConstantTimeCompare([]byte(token), []byte(a.installToken())) == 1
}

// denyInstall 返回统一的 403 文案：不区分「令牌错误」与「未提供」，
// 避免给暴力猜令牌提供反馈。
func denyInstall(c *gin.Context) {
	c.String(http.StatusForbidden, "安装向导仅允许本机访问，或在 URL 后附加正确的安装令牌（?token=...）。")
}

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
		"csrf":         a.csrf(c),
		"Drivers":      dbDrivers,
		"Form":         f,
		"SiteTitle":    siteTitle,
		"AdminUser":    adminUser,
		"AdminMail":    adminMail,
		"Demo":         demo,
		"Error":        errMsg,
		"Notice":       notice,
		"Warning":      installHTTPSWarning(c),
		"InstallToken": a.installToken(),
	}
}

// installPage 渲染安装向导。
func (a *App) installPage(c *gin.Context) {
	// 已安装后安装向导整体关闭，统一 404，避免暴露安装入口。
	if a.Installed() {
		a.publicNotFound(c)
		return
	}
	if !a.installRequestAllowed(c) {
		denyInstall(c)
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
	if a.Installed() {
		a.publicNotFound(c)
		return
	}
	if !a.installRequestAllowed(c) {
		denyInstall(c)
		return
	}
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
		a.publicNotFound(c)
		return
	}
	if !a.installRequestAllowed(c) {
		denyInstall(c)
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
	// 写配置、建库之前先真实检查运行目录与模板：权限问题要在这里给出中文提示，
	// 而不是等 migrate 或写 config.json 时抛出难懂的系统错误。
	for _, dir := range installWritableDirs(a.cfg) {
		if err := checkInstallDirWritable(dir); err != nil {
			log.Printf("安装前检查目录 %s 失败: %v", dir, err)
			a.renderInstallForm(c, f, siteTitle, adminUser, adminMail, demo,
				fmt.Sprintf("目录不可写：%s（请检查运行用户权限）", dir), "")
			return
		}
	}
	if err := checkInstallTemplates(installTemplatesRoot); err != nil {
		log.Printf("安装前检查模板目录失败: %v", err)
		a.renderInstallForm(c, f, siteTitle, adminUser, adminMail, demo,
			fmt.Sprintf("模板目录不可用：%s（请确认目录存在且至少包含一个 .html 模板）", installTemplatesRoot), "")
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
	// 「是否已安装」以数据库为准：把 installed=1 和一次性令牌留在 settings 里，
	// 之后重启即使运行配置丢失，也不会重新暴露安装向导。写失败只记日志，
	// 本次进程仍按已安装处理，避免出现「表已建好却停在安装页」的死循环。
	if err := a.saveSettings(map[string]string{"installed": "1", installTokenKey: a.installToken()}); err != nil {
		log.Printf("写入安装标记失败（本次仍按已安装处理）: %v", err)
	}
	a.setInstalled(true)
	a.SetFlash(c, "success", "安装完成，请使用刚刚设置的管理员账号登录。")
	c.Redirect(http.StatusFound, "/admin/login")
}

// renderInstallForm 重新渲染安装页并带上提示。
func (a *App) renderInstallForm(c *gin.Context, f dbForm, siteTitle, adminUser, adminMail string, demo int, errMsg, notice string) {
	a.render(c, http.StatusOK, "install/install", a.installView(c, f, siteTitle, adminUser, adminMail, demo, errMsg, notice))
}
