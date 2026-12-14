package cms

import (
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"

	"github.com/gin-gonic/gin"
)

// installTemplatesRoot 是安装校验用的模板根目录，与 loadTemplates 里的
// themeRoots 保持一致（安装阶段还没有数据库，只加载内置模板）。
const installTemplatesRoot = "templates"

// installHTTPWarningText 是公网 HTTP 访问安装向导时的非阻塞提醒。
const installHTTPWarningText = "当前通过 HTTP 安装，登录密码与令牌会以明文传输，建议先配好 HTTPS 再上线"

// installWritableDirs 返回安装流程必须可写的目录，取自实际运行配置：
// config.json 与默认 SQLite 数据库都写在 DataDir，上传文件写在 UploadDir。
func installWritableDirs(cfg Config) []string {
	dirs := []string{cfg.DataDir}
	if cfg.UploadDir != "" && filepath.Clean(cfg.UploadDir) != filepath.Clean(cfg.DataDir) {
		dirs = append(dirs, cfg.UploadDir)
	}
	return dirs
}

// checkInstallDirWritable 真实检查目录可写：创建目录，写入临时文件后删除。
// 只判断目录是否存在挡不住「目录在、但运行用户没有写权限」，必须实际写一次。
func checkInstallDirWritable(dir string) error {
	if strings.TrimSpace(dir) == "" {
		return fmt.Errorf("目录路径为空")
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	f, err := os.CreateTemp(dir, ".install-write-test-*")
	if err != nil {
		return err
	}
	name := f.Name()
	defer func() { _ = os.Remove(name) }()
	if _, err := f.WriteString("gocms install writable check\n"); err != nil {
		_ = f.Close()
		return err
	}
	return f.Close()
}

// checkInstallTemplates 要求模板根目录存在且至少包含一个 .html 文件，
// 否则安装完成后的页面会全部渲染失败。
func checkInstallTemplates(root string) error {
	info, err := os.Stat(root)
	if err != nil {
		return err
	}
	if !info.IsDir() {
		return fmt.Errorf("不是目录")
	}
	found := false
	err = filepath.WalkDir(root, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		if strings.EqualFold(filepath.Ext(path), ".html") {
			found = true
			return filepath.SkipAll
		}
		return nil
	})
	if err != nil {
		return err
	}
	if !found {
		return fmt.Errorf("目录下没有 .html 模板文件")
	}
	return nil
}

// installHTTPSWarning 返回安装页顶部要展示的明文传输警告，无需提示时返回空串。
// 只有「公网地址 + 明文 HTTP」才提示：本机回环、内网 IP 不提示；已直连 TLS，
// 或反向代理声明了 X-Forwarded-Proto: https（与 requestSecure 同规则）也不提示。
// 该提示只提醒、不阻止安装。
func installHTTPSWarning(c *gin.Context) string {
	if requestSecure(c) {
		return ""
	}
	if !installHostPublic(c.Request.Host) {
		return ""
	}
	return installHTTPWarningText
}

// installHostPublic 判断安装请求的 Host 是否指向公网地址。
// 域名无法判定为内网，按公网处理；IP 用 IsLoopback / IsPrivate 判断，
// 与「本机 / 内网」的直觉一致。Host 可能带端口，也可能没有。
func installHostPublic(hostport string) bool {
	host := strings.TrimSpace(hostport)
	if host == "" {
		return false
	}
	if h, _, err := net.SplitHostPort(host); err == nil {
		host = h
	}
	host = strings.Trim(strings.TrimSpace(host), "[]")
	if host == "" {
		return false
	}
	if strings.EqualFold(host, "localhost") || strings.HasSuffix(strings.ToLower(host), ".localhost") {
		return false
	}
	ip := net.ParseIP(host)
	if ip == nil {
		return true
	}
	return !ip.IsLoopback() && !ip.IsPrivate()
}
