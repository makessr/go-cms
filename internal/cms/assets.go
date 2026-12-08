package cms

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strings"

	"github.com/gin-gonic/gin"
)

// 静态资源统一走这里，而不是 gin 的 r.Static：
//   - 带版本号的地址（?v=内容指纹）可以放心 immutable 缓存一年；
//   - 每个文件带 ETag，浏览器再次访问时能拿到 304 而不是重传。
func (a *App) serveStatic(c *gin.Context) {
	a.serveFile(c, "static", true)
}

func (a *App) serveUploads(c *gin.Context) {
	// 上传文件名是随机串，内容不会变，可以缓存一个月。
	a.serveFile(c, a.cfg.UploadDir, false)
}

func (a *App) serveFile(c *gin.Context, root string, versioned bool) {
	rel := c.Param("filepath")
	clean := path.Clean("/" + rel)
	if clean == "/" || clean == "/.." || strings.HasPrefix(clean, "/../") {
		c.Status(http.StatusNotFound)
		return
	}
	base, err := filepath.Abs(root)
	if err != nil {
		c.Status(http.StatusNotFound)
		return
	}
	full := filepath.Join(base, filepath.FromSlash(strings.TrimPrefix(clean, "/")))
	if full != base && !strings.HasPrefix(full, base+string(os.PathSeparator)) {
		c.Status(http.StatusNotFound)
		return
	}
	info, err := os.Stat(full)
	if err != nil || info.IsDir() {
		c.Status(http.StatusNotFound)
		return
	}

	etag := fileETag(info)
	c.Header("ETag", etag)
	switch {
	case versioned && c.Query("v") != "":
		c.Header("Cache-Control", "public, max-age=31536000, immutable")
	case !versioned:
		c.Header("Cache-Control", "public, max-age=2592000")
	default:
		c.Header("Cache-Control", "public, max-age=3600")
	}
	if etagMatch(c.GetHeader("If-None-Match"), etag) {
		c.Status(http.StatusNotModified)
		return
	}
	http.ServeFile(c.Writer, c.Request, full)
}

// serveThemeCSS 返回当前主题的额外样式，同样带 ETag 与内容指纹。
func (a *App) serveThemeCSS(c *gin.Context) {
	p := a.themeCSSPath()
	if p == "" {
		c.Status(http.StatusNotFound)
		return
	}
	info, err := os.Stat(p)
	if err != nil || info.IsDir() {
		c.Status(http.StatusNotFound)
		return
	}
	etag := fileETag(info)
	c.Header("ETag", etag)
	if c.Query("v") != "" {
		c.Header("Cache-Control", "public, max-age=31536000, immutable")
	} else {
		c.Header("Cache-Control", "no-cache")
	}
	if etagMatch(c.GetHeader("If-None-Match"), etag) {
		c.Status(http.StatusNotModified)
		return
	}
	http.ServeFile(c.Writer, c.Request, p)
}

// fileETag 用文件大小 + 修改时间做弱 ETag，避免每次请求都读一遍内容。
func fileETag(info os.FileInfo) string {
	return fmt.Sprintf(`W/"%x-%x"`, info.Size(), info.ModTime().UnixNano())
}

// etagMatch 按 RFC 9110 处理 If-None-Match：逗号分隔、弱比较。
func etagMatch(header, etag string) bool {
	if header == "" {
		return false
	}
	want := strings.TrimPrefix(strings.TrimSpace(etag), "W/")
	for _, part := range strings.Split(header, ",") {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		if part == "*" {
			return true
		}
		if strings.TrimPrefix(part, "W/") == want {
			return true
		}
	}
	return false
}

// themeVersion 给主题样式做内容指纹。按「路径 + 大小 + 修改时间」缓存，
// 换主题或改样式都会拿到新地址，浏览器不会继续用旧 CSS。
func (a *App) themeVersion(p string) string {
	info, err := os.Stat(p)
	if err != nil {
		return "0"
	}
	key := fmt.Sprintf("%s|%d|%d", p, info.Size(), info.ModTime().UnixNano())
	a.themeMu.Lock()
	defer a.themeMu.Unlock()
	if v, ok := a.themeVer[key]; ok {
		return v
	}
	raw, err := os.ReadFile(p)
	if err != nil {
		return "0"
	}
	sum := sha256.Sum256(raw)
	v := hex.EncodeToString(sum[:])[:10]
	if a.themeVer == nil {
		a.themeVer = make(map[string]string)
	}
	a.themeVer[key] = v
	return v
}
