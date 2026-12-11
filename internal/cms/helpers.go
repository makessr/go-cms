package cms

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"html"
	"image"
	_ "image/gif"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"log"
	"mime/multipart"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/gin-gonic/gin"
)

var (
	mdCodeFence  = regexp.MustCompile("(?s)```.*?```")
	mdImage      = regexp.MustCompile(`!\[[^\]]*\]\([^)]*\)`)
	mdLink       = regexp.MustCompile(`\[([^\]]*)\]\([^)]*\)`)
	mdHTMLTag    = regexp.MustCompile(`<[^>]*>`)
	mdHeading    = regexp.MustCompile(`(?m)^#{1,6}\s*`)
	mdQuote      = regexp.MustCompile(`(?m)^>\s?`)
	mdListItem   = regexp.MustCompile(`(?m)^\s*[-*+]\s+`)
	mdHorizontal = regexp.MustCompile(`(?m)^-{3,}\s*$`)
)

// slugify 把标题转成 URL 友好的 slug。保留各语言的字母和数字（中文标题会变成
// 中文地址，由浏览器负责百分号编码），其余字符折叠成单个连字符。
func slugify(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	var b strings.Builder
	dash := false
	for _, r := range s {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			b.WriteRune(r)
			dash = false
			continue
		}
		if !dash && b.Len() > 0 {
			b.WriteRune('-')
			dash = true
		}
	}
	return strings.Trim(b.String(), "-")
}

// slugBase 由标题生成 slug；空标题或只有一个字符时交给 uniquePostSlug 生成随机地址。
func slugBase(title string) string {
	base := slugify(title)
	if utf8.RuneCountInString(base) < 2 {
		return ""
	}
	return base
}

// pageReservedPaths 是独立页面的保留路径：页面挂在根路径下（/about），
// 这些地址已经被真实路由占用，再同名只会被路由抢先，所以保存时直接拒绝。
var pageReservedPaths = map[string]bool{
	"admin": true, "archives": true, "cart": true, "category": true,
	"community": true, "feed.xml": true, "install": true, "login": true,
	"logout": true, "messages": true, "notifications": true, "orders": true,
	"page": true, "pay": true, "register": true, "robots.txt": true,
	"search": true, "settings": true, "shop": true, "sitemap.xml": true,
	"static": true, "tag": true, "theme.css": true, "u": true,
	"unsubscribe": true, "uploads": true,
}

func reservedPageSlug(slug string) bool { return pageReservedPaths[slug] }

// randomHex 返回 n 字节的十六进制字符串（长度 2n）。
func randomHex(n int) string {
	buf := make([]byte, n)
	if _, err := rand.Read(buf); err != nil {
		return fmt.Sprintf("%d", os.Getpid())
	}
	return hex.EncodeToString(buf)
}

func (a *App) uniquePostSlug(id uint, base string) string {
	if base == "" {
		base = "post-" + randomHex(3)
	}
	slug := base
	for i := 2; i < 500; i++ {
		var count int64
		q := a.db.Model(&Post{}).Where("slug = ?", slug)
		if id > 0 {
			q = q.Where("id <> ?", id)
		}
		if err := q.Count(&count).Error; err != nil {
			return slug
		}
		if count == 0 {
			return slug
		}
		slug = fmt.Sprintf("%s-%d", base, i)
	}
	return base + "-" + randomHex(3)
}

func (a *App) uniqueTermSlug(id uint, base string, isCategory bool) string {
	if base == "" {
		base = "term-" + randomHex(3)
	}
	slug := base
	for i := 2; i < 500; i++ {
		var count int64
		var err error
		if isCategory {
			q := a.db.Model(&Category{}).Where("slug = ?", slug)
			if id > 0 {
				q = q.Where("id <> ?", id)
			}
			err = q.Count(&count).Error
		} else {
			q := a.db.Model(&Tag{}).Where("slug = ?", slug)
			if id > 0 {
				q = q.Where("id <> ?", id)
			}
			err = q.Count(&count).Error
		}
		if err != nil || count == 0 {
			return slug
		}
		slug = fmt.Sprintf("%s-%d", base, i)
	}
	return base + "-" + randomHex(3)
}

// splitTerms 按中英文逗号、顿号拆分标签输入。
func splitTerms(s string) []string {
	fields := strings.FieldsFunc(s, func(r rune) bool {
		return r == ',' || r == '，' || r == '、' || r == ';' || r == '；'
	})
	out := make([]string, 0, len(fields))
	seen := map[string]bool{}
	for _, f := range fields {
		f = strings.TrimSpace(f)
		if f == "" {
			continue
		}
		key := strings.ToLower(f)
		if seen[key] {
			continue
		}
		seen[key] = true
		out = append(out, f)
	}
	return out
}

// ensureTags 查找或创建标签。
func (a *App) ensureTags(names []string) ([]Tag, error) {
	tags := make([]Tag, 0, len(names))
	for _, name := range names {
		var tag Tag
		err := a.db.Where("name = ?", name).First(&tag).Error
		if err == nil {
			tags = append(tags, tag)
			continue
		}
		tag = Tag{Name: name, Slug: a.uniqueTermSlug(0, slugify(name), false)}
		if err := a.db.Create(&tag).Error; err != nil {
			return nil, err
		}
		tags = append(tags, tag)
	}
	return tags, nil
}

// normalizePostFormat 把表单里的正文格式收敛到两个合法值。
func normalizePostFormat(raw string) string {
	if strings.TrimSpace(raw) == FormatHTML {
		return FormatHTML
	}
	return FormatMarkdown
}

// stripHTMLTags 去掉 HTML 标签并把实体还原成文本，用于摘要与 SEO 描述。
func stripHTMLTags(source string) string {
	if source == "" {
		return ""
	}
	text := htmlTagPattern.ReplaceAllString(source, " ")
	text = html.UnescapeString(text)
	return strings.Join(strings.Fields(text), " ")
}

var htmlTagPattern = regexp.MustCompile(`(?s)<[^>]*>`)

// stripMarkdown 粗粒度去掉 Markdown 标记，用于生成摘要。
func stripMarkdown(s string) string {
	s = mdCodeFence.ReplaceAllString(s, " ")
	s = mdImage.ReplaceAllString(s, " ")
	s = mdLink.ReplaceAllString(s, "$1")
	s = mdHTMLTag.ReplaceAllString(s, " ")
	s = mdHeading.ReplaceAllString(s, "")
	s = mdQuote.ReplaceAllString(s, "")
	s = mdListItem.ReplaceAllString(s, "")
	s = mdHorizontal.ReplaceAllString(s, " ")
	s = strings.NewReplacer("*", "", "_", "", "`", "", "~", "", "#", "", "|", " ").Replace(s)
	return strings.Join(strings.Fields(s), " ")
}

func parseUint(s string) uint {
	n := 0
	for _, r := range strings.TrimSpace(s) {
		if r < '0' || r > '9' {
			return 0
		}
		n = n*10 + int(r-'0')
		if n > 1<<31 {
			return 0
		}
	}
	return uint(n)
}

func parseUintPtr(s string) *uint {
	v := parseUint(s)
	if v == 0 {
		return nil
	}
	return &v
}

// backURL 优先回到表单里携带的来源地址，其次 Referer，最后使用兜底地址。
func backURL(c *gin.Context, fallback string) string {
	candidate := c.PostForm("back")
	if candidate == "" {
		candidate = c.Query("back")
	}
	if isLocalPath(candidate) {
		return candidate
	}
	if ref := c.Request.Referer(); ref != "" {
		if u, err := url.Parse(ref); err == nil && isLocalPath(u.RequestURI()) {
			return u.RequestURI()
		}
	}
	return fallback
}

func isLocalPath(p string) bool {
	return strings.HasPrefix(p, "/") && !strings.HasPrefix(p, "//")
}

// 角色权限：administrator > editor > author > member。
func roleRank(role string) int {
	switch role {
	case RoleAdmin:
		return 100
	case RoleEditor:
		return 60
	case RoleAuthor:
		return 30
	case RoleMember:
		return 10
	}
	return 0
}

// roleTitle 返回角色的中文标识，用于评论、问答与个人资料上的身份徽章。
func roleTitle(role string) string {
	switch role {
	case RoleAdmin:
		return "站长"
	case RoleEditor:
		return "编辑"
	case RoleAuthor:
		return "作者"
	case RoleMember:
		return "普通用户"
	}
	return ""
}

// cleanAvatarURL 校验头像地址：允许站内路径（/uploads/…）或 http(s) 外链。
func cleanAvatarURL(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	if strings.HasPrefix(raw, "/") && !strings.HasPrefix(raw, "//") {
		return raw
	}
	if u, err := url.Parse(raw); err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Host != "" {
		return u.String()
	}
	return ""
}
func (a *App) can(user *User, minRole string) bool {
	if user == nil {
		return false
	}
	return roleRank(user.Role) >= roleRank(minRole)
}

// canEditPost 作者只能管理自己的内容，编辑及以上可以管理全部。
func (a *App) canEditPost(user *User, p *Post) bool {
	if user == nil {
		return false
	}
	if a.can(user, RoleEditor) {
		return true
	}
	return p.AuthorID == user.ID
}

var allowedUploadExt = map[string]bool{
	".jpg": true, ".jpeg": true, ".png": true, ".gif": true,
	".webp": true, ".pdf": true, ".svg": false,
}

const maxUploadSize = 10 << 20 // 10MB

// preparedUpload 是校验、转码之后的待写入文件。
type preparedUpload struct {
	data      []byte
	mimeType  string
	storedExt string
	width     int
	height    int
	original  string
}

// prepareUpload 读取、校验并（必要时）把图片转成 WebP。
// jpeg/png/单帧 gif 会转 WebP，动图 gif/pdf 原样保留。
func prepareUpload(fh *multipart.FileHeader) (*preparedUpload, error) {
	if fh.Size <= 0 || fh.Size > maxUploadSize {
		return nil, fmt.Errorf("文件 %s 大小超出限制（最大 10MB）", fh.Filename)
	}
	ext := strings.ToLower(filepath.Ext(fh.Filename))
	if !allowedUploadExt[ext] {
		return nil, fmt.Errorf("不支持的文件类型: %s", fh.Filename)
	}

	src, err := fh.Open()
	if err != nil {
		return nil, fmt.Errorf("读取上传文件失败: %w", err)
	}
	defer src.Close()

	data, err := io.ReadAll(io.LimitReader(src, maxUploadSize+1))
	if err != nil {
		return nil, fmt.Errorf("读取上传文件失败: %w", err)
	}
	if len(data) == 0 {
		return nil, fmt.Errorf("文件 %s 是空的", fh.Filename)
	}
	if int64(len(data)) > maxUploadSize {
		return nil, fmt.Errorf("文件 %s 大小超出限制（最大 10MB）", fh.Filename)
	}

	head := data
	if len(head) > 512 {
		head = head[:512]
	}
	out := &preparedUpload{
		data:      data,
		mimeType:  detectMime(head, ext),
		storedExt: ext,
		original:  filepath.Base(fh.Filename),
	}
	if canConvertImage(ext) {
		if converted, w, h, ok := convertImageToWebP(data, ext); ok {
			out.data = converted
			out.storedExt = ".webp"
			out.mimeType = "image/webp"
			out.width, out.height = w, h
		}
	}
	// 未转换的图片（动图 gif、webp）单独取一次尺寸。
	if out.width == 0 && strings.HasPrefix(out.mimeType, "image/") {
		if cfg, _, err := image.DecodeConfig(bytes.NewReader(out.data)); err == nil {
			out.width, out.height = cfg.Width, cfg.Height
		}
	}
	return out, nil
}

// saveUpload 把上传文件写入存储并生成媒体记录。
func (a *App) saveUpload(fh *multipart.FileHeader, uploaderID uint) (*Media, error) {
	prepared, err := prepareUpload(fh)
	if err != nil {
		return nil, err
	}

	store, err := a.newStorage()
	if err != nil {
		return nil, err
	}
	key := objectKey(prepared.storedExt)
	fileURL, err := store.Put(context.Background(), key, prepared.data, prepared.mimeType)
	if err != nil {
		return nil, fmt.Errorf("上传到存储失败: %w", err)
	}

	thumbURL := ""
	if prepared.storedExt == ".webp" {
		thumbURL = putThumbnail(store, key, prepared.data)
	}

	return &Media{
		FileName:     key,
		OriginalName: prepared.original,
		MimeType:     prepared.mimeType,
		Size:         int64(len(prepared.data)),
		Width:        prepared.width,
		Height:       prepared.height,
		URL:          fileURL,
		ThumbURL:     thumbURL,
		Storage:      store.Name(),
		UploaderID:   uploaderID,
	}, nil
}

// putThumbnail 生成并保存 <原名>-480.webp 缩略图，返回它的地址。
// 缩略图失败不影响上传，只记日志并返回空串，展示时会回退原图。
func putThumbnail(store Storage, key string, data []byte) string {
	thumb, width, height, ok := encodeThumbnail(data, thumbWidth)
	if !ok {
		log.Printf("生成缩略图失败（%s），列表将回退原图", key)
		return ""
	}
	thumbKey := thumbnailKey(key)
	thumbURL, err := store.Put(context.Background(), thumbKey, thumb, "image/webp")
	if err != nil {
		log.Printf("保存缩略图 %s（%dx%d）失败: %v", thumbKey, width, height, err)
		return ""
	}
	return thumbURL
}

// thumbURL 返回列表展示用的图片地址：有缩略图用缩略图，否则回退原图。
// 缩略图在上传时生成，命名规则是 <原名>-480.webp；老记录没有 ThumbURL，
// 直接按原图返回，不需要回填数据。
func (a *App) thumbURL(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" || a.db == nil {
		return raw
	}
	var m Media
	if err := a.db.Where("url = ?", raw).First(&m).Error; err != nil {
		return raw
	}
	if m.ThumbURL != "" {
		return m.ThumbURL
	}
	return raw
}

// replaceMedia 用新文件替换已有媒体记录：同类型文件复用原对象地址，
// 类型变了则写新对象并删除旧对象，保证已发布文章里的链接不失效。
// 返回 true 表示地址发生了变化。
func (a *App) replaceMedia(m *Media, fh *multipart.FileHeader) (bool, error) {
	prepared, err := prepareUpload(fh)
	if err != nil {
		return false, err
	}
	store, err := a.newStorage()
	if err != nil {
		return false, err
	}
	// 记录是在别的存储驱动上创建的，先把文件放回原驱动更稳妥；
	// 这里按当前驱动写入，并同步更新 Storage 字段。
	key := m.FileName
	if filepath.Ext(key) != prepared.storedExt {
		key = objectKey(prepared.storedExt)
	}
	oldThumbKey := ""
	if m.ThumbURL != "" {
		oldThumbKey = thumbnailKey(m.FileName)
	}
	fileURL, err := store.Put(context.Background(), key, prepared.data, prepared.mimeType)
	if err != nil {
		return false, fmt.Errorf("写入存储失败: %w", err)
	}
	thumbURL := ""
	if prepared.storedExt == ".webp" {
		thumbURL = putThumbnail(store, key, prepared.data)
	}
	if oldThumbKey != "" && (thumbURL == "" || oldThumbKey != thumbnailKey(key)) {
		// 缩略图没生成成功、或对象地址变了，旧图都不该再留着。
		if err := store.Delete(context.Background(), oldThumbKey); err != nil {
			log.Printf("删除旧缩略图 %s 失败: %v", oldThumbKey, err)
		}
	}

	changed := fileURL != m.URL || key != m.FileName
	m.FileName = key
	m.URL = fileURL
	m.ThumbURL = thumbURL
	m.OriginalName = prepared.original
	m.MimeType = prepared.mimeType
	m.Size = int64(len(prepared.data))
	m.Width = prepared.width
	m.Height = prepared.height
	m.Storage = store.Name()
	return changed, nil
}

func detectMime(head []byte, ext string) string {
	detected := "application/octet-stream"
	if len(head) > 0 {
		detected = http.DetectContentType(head)
	}
	if strings.HasPrefix(detected, "image/") || detected == "application/pdf" {
		return detected
	}
	// 某些 webp 文件头部无法被标准库识别，按扩展名兜底。
	switch ext {
	case ".webp":
		return "image/webp"
	case ".pdf":
		return "application/pdf"
	}
	return detected
}

func (a *App) deleteMediaFile(m *Media) error {
	if m == nil || m.FileName == "" {
		return nil
	}
	store, err := a.newStorage()
	if err != nil {
		return err
	}
	if m.Storage != "" && m.Storage != store.Name() {
		return fmt.Errorf("该文件存放在 %s，当前存储驱动是 %s，请到原存储中手动删除", m.Storage, store.Name())
	}
	if err := store.Delete(context.Background(), m.FileName); err != nil {
		return err
	}
	if m.ThumbURL != "" {
		thumbKey := thumbnailKey(m.FileName)
		if err := store.Delete(context.Background(), thumbKey); err != nil {
			log.Printf("删除缩略图 %s 失败: %v", thumbKey, err)
		}
	}
	return nil
}
