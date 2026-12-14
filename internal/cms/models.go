package cms

import (
	"strings"
	"time"
)

// 用户角色。权限由高到低：administrator > editor > author。
const (
	RoleAdmin  = "administrator"
	RoleEditor = "editor"
	RoleAuthor = "author"
)

// 内容状态 / 评论状态。
const (
	StatusPublish   = "publish"
	StatusDraft     = "draft"
	StatusTrash     = "trash"
	StatusScheduled = "scheduled" // 定时发布：到点前对外不可见，由 publishLoop 改成 publish
	StatusPending   = "pending"
	StatusApproved  = "approved"
	StatusSpam      = "spam"
)

// 内容类型。
const (
	TypePost = "post"
	TypePage = "page"

	// 正文格式：Markdown 或清洗后的 HTML（富文本编辑器写入）。
	FormatMarkdown = "markdown"
	FormatHTML     = "html"
)

// User 后台用户。
type User struct {
	ID           uint   `gorm:"primaryKey" json:"id"`
	Username     string `gorm:"size:60;uniqueIndex;not null" json:"username"`
	Email        string `gorm:"size:190;uniqueIndex;not null" json:"email"`
	PasswordHash string `gorm:"size:255" json:"-"`
	DisplayName  string `gorm:"size:100" json:"display_name"`
	Role         string `gorm:"size:20;index;default:author" json:"role"`
	Avatar       string `gorm:"size:300" json:"avatar"`
	Bio          string `gorm:"type:text" json:"bio"`
	// TwoFactorSecret 是 TOTP 密钥，只在开启流程里暂存；开启后长期保存。
	TwoFactorSecret  string `gorm:"size:64" json:"-"`
	TwoFactorEnabled bool   `gorm:"default:false" json:"-"`
	// RecoveryEmail 是备用邮箱，验证后用于验证器丢失时接收登录验证码。
	RecoveryEmail         string     `gorm:"size:190" json:"-"`
	RecoveryEmailVerified bool       `gorm:"default:false" json:"-"`
	VerifyCodeHash        string     `gorm:"size:64" json:"-"`
	VerifyCodeExpiresAt   *time.Time `json:"-"`
	LoginCodeHash         string     `gorm:"size:64" json:"-"`
	LoginCodeExpiresAt    *time.Time `json:"-"`
	CreatedAt             time.Time  `json:"created_at"`
	UpdatedAt             time.Time  `json:"updated_at"`
}

// LoginLog 记录一次登录尝试（密码阶段或两步验证阶段），用于安全审计。
type LoginLog struct {
	ID        uint      `gorm:"primaryKey" json:"id"`
	UserID    uint      `gorm:"index" json:"user_id"`
	Username  string    `gorm:"size:190;index" json:"username"`
	IP        string    `gorm:"size:64" json:"ip"`
	UserAgent string    `gorm:"size:255" json:"user_agent"`
	Method    string    `gorm:"size:20" json:"method"`
	Success   bool      `gorm:"index" json:"success"`
	Reason    string    `gorm:"size:100" json:"reason"`
	CreatedAt time.Time `gorm:"index" json:"created_at"`
}

// TwoFactorRecoveryCode 是一次性恢复码，只保存哈希；
// 验证器丢失时可在登录的第二阶段用它代替动态码。
type TwoFactorRecoveryCode struct {
	ID        uint       `gorm:"primaryKey"`
	UserID    uint       `gorm:"index;not null"`
	CodeHash  string     `gorm:"size:64;index;not null"`
	UsedAt    *time.Time `gorm:"index"`
	CreatedAt time.Time
}

// Name 返回展示名，为空时退回用户名。
func (u User) Name() string {
	if strings.TrimSpace(u.DisplayName) != "" {
		return u.DisplayName
	}
	return u.Username
}

// Initial 返回头像占位字符。
func (u User) Initial() string {
	name := u.Name()
	for _, r := range name {
		return strings.ToUpper(string(r))
	}
	return "U"
}

// Session 服务端会话，Cookie 中只保存随机令牌。
type Session struct {
	ID        uint      `gorm:"primaryKey"`
	Token     string    `gorm:"size:64;uniqueIndex;not null"`
	UserID    uint      `gorm:"index;not null"`
	User      User      `gorm:"foreignKey:UserID"`
	ExpiresAt time.Time `gorm:"index"`
	CreatedAt time.Time
}

// Category 分类，支持一级父子结构。
type Category struct {
	ID          uint   `gorm:"primaryKey"`
	Name        string `gorm:"size:100;not null"`
	Slug        string `gorm:"size:191;uniqueIndex;not null"`
	Description string `gorm:"type:text"`
	ParentID    *uint  `gorm:"index"`
	Parent      *Category
	CreatedAt   time.Time
	UpdatedAt   time.Time
}

// URL 返回分类归档地址。
func (c Category) URL() string { return "/category/" + c.Slug }

// Tag 标签。
type Tag struct {
	ID        uint   `gorm:"primaryKey"`
	Name      string `gorm:"size:100;not null"`
	Slug      string `gorm:"size:191;uniqueIndex;not null"`
	CreatedAt time.Time
	UpdatedAt time.Time
	Posts     []Post `gorm:"many2many:post_tags"`
}

// URL 返回标签归档地址。
func (t Tag) URL() string { return "/tag/" + t.Slug }

// Post 文章与页面共用一张表，用 Type 区分。
type Post struct {
	ID              uint       `gorm:"primaryKey"`
	Title           string     `gorm:"size:255;not null"`
	Slug            string     `gorm:"size:191;uniqueIndex;not null"`
	Content         string     `gorm:"type:text"`
	Format          string     `gorm:"size:10;not null;default:markdown"`
	Excerpt         string     `gorm:"type:text"`
	Type            string     `gorm:"size:20;index;default:post"`
	Status          string     `gorm:"size:20;index;default:draft"`
	AuthorID        uint       `gorm:"index;not null"`
	Author          User       `gorm:"foreignKey:AuthorID"`
	CategoryID      *uint      `gorm:"index"`
	Category        *Category  `gorm:"foreignKey:CategoryID"`
	Tags            []Tag      `gorm:"many2many:post_tags"`
	FeaturedImage   string     `gorm:"size:500"`
	CommentStatus   string     `gorm:"size:20;default:open"` // open | closed
	MetaTitle       string     `gorm:"size:255"`
	MetaDescription string     `gorm:"size:500"`
	OGImage         string     `gorm:"size:500"`
	CanonicalURL    string     `gorm:"size:500"`
	NoIndex         bool       `gorm:"default:false"`
	Views           int64      `gorm:"default:0"`
	PublishedAt     *time.Time `gorm:"index"`
	CreatedAt       time.Time
	UpdatedAt       time.Time
}

// PostRevision 保存文章的历史版本，便于回滚。
type PostRevision struct {
	ID        uint      `gorm:"primaryKey"`
	PostID    uint      `gorm:"index;not null"`
	Title     string    `gorm:"size:255"`
	Content   string    `gorm:"type:text"`
	Excerpt   string    `gorm:"type:text"`
	Format    string    `gorm:"size:10"`
	Status    string    `gorm:"size:20"`
	EditorID  uint      `gorm:"index"` // 0 表示系统（如自动保存）
	Note      string    `gorm:"size:60"`
	CreatedAt time.Time `gorm:"index"`
}

// AutosaveDraft 记录编辑器的草稿自动保存状态（每篇文章一条）。
type AutosaveDraft struct {
	ID        uint   `gorm:"primaryKey"`
	PostID    uint   `gorm:"uniqueIndex;not null"`
	Title     string `gorm:"size:255"`
	Content   string `gorm:"type:text"`
	Excerpt   string `gorm:"type:text"`
	Format    string `gorm:"size:10"`
	UpdatedAt time.Time
}

// postPrefix 是文章固定链接前缀，仅一个路径段（默认 archives）。
var postPrefix = "archives"

// SetPostPrefix 设置文章固定链接前缀；非法值回落到 archives。
func SetPostPrefix(prefix string) {
	prefix = strings.Trim(strings.TrimSpace(prefix), "/")
	if !validPrefix(prefix) || len(prefix) > 40 {
		prefix = "archives"
	}
	postPrefix = prefix
}

// validPrefix 只允许小写字母、数字与连字符。
func validPrefix(s string) bool {
	if s == "" {
		return false
	}
	for _, r := range s {
		if (r < 'a' || r > 'z') && (r < '0' || r > '9') && r != '-' {
			return false
		}
	}
	return true
}

// PostPrefix 返回当前文章固定链接前缀。
func PostPrefix() string { return postPrefix }

// URL 返回前台地址。独立页面直接挂在根路径下（/about），文章走固定链接前缀。
func (p Post) URL() string {
	if p.Type == TypePage {
		return "/" + p.Slug
	}
	return "/" + postPrefix + "/" + p.Slug
}

// Summary 返回摘要：优先使用手写摘要，否则截取正文。
func (p Post) Summary(n int) string {
	if s := strings.TrimSpace(p.Excerpt); s != "" {
		return s
	}
	text := p.Content
	if p.Format == FormatHTML {
		text = stripHTMLTags(p.Content)
	} else {
		text = stripMarkdown(p.Content)
	}
	return truncateRunes(text, n)
}

// IsPublished 判断内容是否对外可见。
func (p Post) IsPublished() bool {
	return p.Status == StatusPublish
}

// Comment 评论。
// Comment 文章评论。登录用户发表时记录 UserID，用于显示头像与身份标识。
type Comment struct {
	ID          uint   `gorm:"primaryKey"`
	PostID      uint   `gorm:"index;not null"`
	Post        Post   `gorm:"foreignKey:PostID"`
	ParentID    *uint  `gorm:"index"`
	UserID      *uint  `gorm:"index"`
	User        *User  `gorm:"foreignKey:UserID"`
	AuthorName  string `gorm:"size:100;not null"`
	AuthorEmail string `gorm:"size:190"`
	AuthorURL   string `gorm:"size:255"`
	Content     string `gorm:"type:text"`
	Status      string `gorm:"size:20;index;default:pending"`
	IP          string `gorm:"size:64"`
	UserAgent   string `gorm:"size:255"`
	CreatedAt   time.Time
	UpdatedAt   time.Time
}

// Initial 返回评论者头像占位字符。
func (c Comment) Initial() string {
	for _, r := range c.AuthorName {
		return strings.ToUpper(string(r))
	}
	return "U"
}

// Media 媒体库文件。
type Media struct {
	ID           uint   `gorm:"primaryKey"`
	FileName     string `gorm:"size:255;not null"` // 磁盘上的文件名
	OriginalName string `gorm:"size:255"`
	MimeType     string `gorm:"size:120"`
	Size         int64
	Width        int
	Height       int
	URL          string `gorm:"size:500;not null;index"` // 缩略图查找按 url 命中
	ThumbURL     string `gorm:"size:500"`                // 列表缩略图地址，空表示没有缩略图、展示时回退 URL
	Storage      string `gorm:"size:20"`                 // 存放的存储驱动：local/s3/oss/qiniu
	UploaderID   uint   `gorm:"index"`
	CreatedAt    time.Time
}

// IsImage 判断是否为可预览图片。
func (m Media) IsImage() bool { return strings.HasPrefix(m.MimeType, "image/") }

// Setting 站点配置键值对。
type Setting struct {
	Key   string `gorm:"primaryKey;size:100"`
	Value string `gorm:"type:text"`
}

// MenuItem 前台侧栏导航项，可在后台「外观 → 菜单」里增删排序。
// MailLog 记录邮件投递结果，便于在后台排查「为什么没收到邮件」。
type MailLog struct {
	ID        uint   `gorm:"primaryKey"`
	To        string `gorm:"size:200;index"`
	Subject   string `gorm:"size:300"`
	Kind      string `gorm:"size:20;index"` // digest / test / notification
	Status    string `gorm:"size:20;index"` // sent / failed
	Error     string `gorm:"type:text"`
	CreatedAt time.Time
}

// EmailUnsubscribe 记录成员最近一次通过退订链接退订邮件的原因，供运营分析退订动机。
// 一个成员只保留最新一条；Reason 为空表示「不告知」，Detail 仅在选择「其他」时保存。
type EmailUnsubscribe struct {
	ID        uint   `gorm:"primaryKey"`
	UserID    uint   `gorm:"uniqueIndex;not null"`
	Reason    string `gorm:"size:32"`
	Detail    string `gorm:"size:200"`
	CreatedAt time.Time
	UpdatedAt time.Time
}

func (EmailUnsubscribe) TableName() string { return "email_unsubscribes" }

type MenuItem struct {
	ID        uint   `gorm:"primaryKey"`
	Label     string `gorm:"size:60;not null"`
	URL       string `gorm:"size:500;not null"`
	Icon      string `gorm:"size:20"` // home / search / page / feed / community / link
	ParentID  *uint  `gorm:"index"`   // 仅两级：非空表示挂在某个顶层菜单下
	SortOrder int    `gorm:"default:0"`
	Visible   bool   `gorm:"default:true"`
	Blank     bool   `gorm:"default:false"` // 新窗口打开
	CreatedAt time.Time
	UpdatedAt time.Time
}
