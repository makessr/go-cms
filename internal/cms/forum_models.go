package cms

import (
	"strconv"
	"strings"
	"time"
)

// 社区相关常量的补充定义。
const (
	// RoleMember 是前台注册的普通成员，只能发问题、回答、评论。
	RoleMember = "member"

	// 问题状态。
	StatusOpen     = "open"
	StatusClosed   = "closed"
	StatusHidden   = "hidden"
	StatusRejected = "rejected"

	// 评论目标类型。
	TargetQuestion = "question"
	TargetAnswer   = "answer"
	TargetComment  = "comment"

	// 申诉状态。
	AppealPending = "pending"
	AppealUpheld  = "upheld"
	AppealRevoked = "revoked"
)

// Question 社区问题。
type Question struct {
	ID             uint       `gorm:"primaryKey" json:"id"`
	Title          string     `gorm:"size:200;not null" json:"title"`
	Content        string     `gorm:"type:text" json:"content"`
	AuthorID       uint       `gorm:"index;not null" json:"author_id"`
	Author         User       `gorm:"foreignKey:AuthorID" json:"author"`
	Tags           []ForumTag `gorm:"many2many:question_tags" json:"tags"`
	Status         string     `gorm:"size:20;index;default:open" json:"status"`
	Views          int        `gorm:"default:0" json:"views"`
	AnswerCount    int        `gorm:"default:0" json:"answer_count"`
	CommentCount   int        `gorm:"default:0" json:"comment_count"`
	LastActivityAt time.Time  `gorm:"index" json:"last_activity_at"`
	IP             string     `gorm:"size:64" json:"-"`
	Region         string     `gorm:"size:40" json:"region"`
	CreatedAt      time.Time  `json:"created_at"`
	UpdatedAt      time.Time  `json:"updated_at"`
}

// URL 返回问题详情地址。
func (q Question) URL() string { return "/community/q/" + strconv.FormatUint(uint64(q.ID), 10) }

// HasTag 判断问题是否带有指定名称的社区标签，模板里用来标记「社区指南」。
func (q Question) HasTag(name string) bool {
	for _, t := range q.Tags {
		if t.Name == name {
			return true
		}
	}
	return false
}

// Answer 问题的回答。
type Answer struct {
	ID         uint      `gorm:"primaryKey" json:"id"`
	QuestionID uint      `gorm:"index;not null" json:"question_id"`
	Question   Question  `gorm:"foreignKey:QuestionID" json:"-"`
	AuthorID   uint      `gorm:"index;not null" json:"author_id"`
	Author     User      `gorm:"foreignKey:AuthorID" json:"author"`
	Content    string    `gorm:"type:text" json:"content"`
	Accepted   bool      `gorm:"default:false" json:"accepted"`
	Status     string    `gorm:"size:20;index;default:approved" json:"status"`
	IP         string    `gorm:"size:64" json:"-"`
	Region     string    `gorm:"size:40" json:"region"`
	CreatedAt  time.Time `json:"created_at"`
	UpdatedAt  time.Time `json:"updated_at"`
}

// ForumComment 问题或回答下的评论。
type ForumComment struct {
	ID         uint      `gorm:"primaryKey" json:"id"`
	TargetType string    `gorm:"size:10;index;not null" json:"target_type"`
	TargetID   uint      `gorm:"index;not null" json:"target_id"`
	AuthorID   uint      `gorm:"index;not null" json:"author_id"`
	Author     User      `gorm:"foreignKey:AuthorID" json:"author"`
	Content    string    `gorm:"type:text" json:"content"`
	Status     string    `gorm:"size:20;index;default:approved" json:"status"`
	IP         string    `gorm:"size:64" json:"-"`
	Region     string    `gorm:"size:40" json:"region"`
	CreatedAt  time.Time `json:"created_at"`
	UpdatedAt  time.Time `json:"updated_at"`
}

// ForumTag 社区标签。
type ForumTag struct {
	ID          uint       `gorm:"primaryKey" json:"id"`
	Name        string     `gorm:"size:60;uniqueIndex;not null" json:"name"`
	Slug        string     `gorm:"size:80;uniqueIndex;not null" json:"slug"`
	Description string     `gorm:"size:255" json:"description"`
	Questions   []Question `gorm:"many2many:question_tags" json:"-"`
	CreatedAt   time.Time  `json:"created_at"`
}

// URL 返回标签聚合页地址。
func (t ForumTag) URL() string { return "/community/tag/" + t.Slug }

// SensitiveWord 需要拦截或打码的敏感词。
type SensitiveWord struct {
	ID        uint      `gorm:"primaryKey" json:"id"`
	Word      string    `gorm:"size:60;uniqueIndex;not null" json:"word"`
	IsRegex   bool      `gorm:"not null;default:false" json:"is_regex"`
	CreatedAt time.Time `json:"created_at"`
}

// AuthorRank 是用户排行的一行。
type AuthorRank struct {
	UserID    uint
	Username  string
	Name      string
	Role      string
	Avatar    string
	Region    string
	Questions int64
	Answers   int64
	Accepted  int64
	Score     int64
}

// DayCount 注册统计中的一天。
type DayCount struct {
	Day   string
	Count int64
}

// truncated 用于模板里截断问题正文。
func (q Question) Excerpt(n int) string {
	t := strings.TrimSpace(stripMarkdown(q.Content))
	if t == "" {
		return "（没有正文）"
	}
	return truncateRunes(t, n)
}

// AnswerExcerpt 截断回答正文。
func (ans Answer) Excerpt(n int) string {
	return truncateRunes(strings.TrimSpace(stripMarkdown(ans.Content)), n)
}

// AuthorName 返回问题作者名。
func (q Question) AuthorName() string {
	if q.Author.DisplayName != "" {
		return q.Author.DisplayName
	}
	return q.Author.Username
}

// QuestionFollow 问题关注：关注后有人回答会收到通知。
type QuestionFollow struct {
	ID         uint      `gorm:"primaryKey" json:"id"`
	QuestionID uint      `gorm:"uniqueIndex:idx_question_follow_user;not null" json:"question_id"`
	UserID     uint      `gorm:"uniqueIndex:idx_question_follow_user;index;not null" json:"user_id"`
	CreatedAt  time.Time `json:"created_at"`
}

// Notification 站内通知：回答、评论、@、采纳、举报等。
type Notification struct {
	ID        uint      `gorm:"primaryKey" json:"id"`
	UserID    uint      `gorm:"index;not null" json:"user_id"`
	ActorID   uint      `gorm:"index" json:"actor_id"`
	Kind      string    `gorm:"size:20;not null" json:"kind"`
	Subject   string    `gorm:"size:160" json:"subject"`
	Body      string    `gorm:"size:300" json:"body"`
	Link      string    `gorm:"size:300" json:"link"`
	Read      bool      `gorm:"not null;default:false" json:"read"`
	CreatedAt time.Time `gorm:"index" json:"created_at"`
}

// Message 私信：一对一会话，每条消息一行。
type Message struct {
	ID          uint       `gorm:"primaryKey" json:"id"`
	SenderID    uint       `gorm:"index;not null" json:"sender_id"`
	RecipientID uint       `gorm:"index;not null" json:"recipient_id"`
	Body        string     `gorm:"size:2000;not null" json:"body"`
	ReadAt      *time.Time `json:"read_at"`
	CreatedAt   time.Time  `gorm:"index" json:"created_at"`
}

// Report 举报：问题、回答或评论。
type Report struct {
	ID         uint       `gorm:"primaryKey" json:"id"`
	TargetType string     `gorm:"size:20;not null" json:"target_type"`
	TargetID   uint       `gorm:"not null" json:"target_id"`
	Reason     string     `gorm:"size:100" json:"reason"`
	Detail     string     `gorm:"size:500" json:"detail"`
	ReporterID uint       `gorm:"index" json:"reporter_id"`
	Status     string     `gorm:"size:20;not null;default:open" json:"status"`
	CreatedAt  time.Time  `gorm:"index" json:"created_at"`
	ResolvedAt *time.Time `json:"resolved_at"`
	ResolvedBy uint       `json:"resolved_by"`
}

// NotificationPreference 保存成员对各类站内通知与邮件的开关；缺失时按全部开启处理。
type NotificationPreference struct {
	ID      uint `gorm:"primaryKey"`
	UserID  uint `gorm:"uniqueIndex"`
	Answer  bool `gorm:"not null;default:true"`
	Comment bool `gorm:"not null;default:true"`
	Mention bool `gorm:"not null;default:true"`
	Accept  bool `gorm:"not null;default:true"`
	Message bool `gorm:"not null;default:true"`
	Email   bool `gorm:"not null;default:false"`
}

// SensitiveHit 记录一次敏感词命中，供运营回看。
type SensitiveHit struct {
	ID        uint      `gorm:"primaryKey" json:"id"`
	UserID    uint      `gorm:"index" json:"user_id"`
	Kind      string    `gorm:"size:20;index" json:"kind"`
	TargetID  uint      `json:"target_id"`
	Word      string    `gorm:"size:120" json:"word"`
	Action    string    `gorm:"size:10" json:"action"`
	CreatedAt time.Time `gorm:"index" json:"created_at"`
}

// MessageBlock 表示 UserID 拉黑了 BlockedID（单向）。
type MessageBlock struct {
	ID        uint `gorm:"primaryKey"`
	UserID    uint `gorm:"uniqueIndex:idx_message_block_pair"`
	BlockedID uint `gorm:"uniqueIndex:idx_message_block_pair"`
	CreatedAt time.Time
}

// ModerationAppeal 作者对被拒绝内容的一次申诉；同一内容只允许一条。
type ModerationAppeal struct {
	ID         uint       `gorm:"primaryKey" json:"id"`
	TargetType string     `gorm:"size:20;not null;uniqueIndex:idx_moderation_appeal_target" json:"target_type"`
	TargetID   uint       `gorm:"not null;uniqueIndex:idx_moderation_appeal_target" json:"target_id"`
	AuthorID   uint       `gorm:"index;not null" json:"author_id"`
	Author     User       `gorm:"foreignKey:AuthorID" json:"author"`
	Reason     string     `gorm:"size:500" json:"reason"`
	Status     string     `gorm:"size:20;index;default:pending" json:"status"`
	CreatedAt  time.Time  `gorm:"index" json:"created_at"`
	ReviewedBy uint       `json:"reviewed_by"`
	ReviewedAt *time.Time `json:"reviewed_at"`
}

// ModerationLog 记录一次审核动作，作为“谁、何时、做了什么”的审计信息。
type ModerationLog struct {
	ID         uint      `gorm:"primaryKey" json:"id"`
	TargetType string    `gorm:"size:20;index" json:"target_type"`
	TargetID   uint      `gorm:"index" json:"target_id"`
	Action     string    `gorm:"size:20;index" json:"action"`
	ActorID    uint      `gorm:"index" json:"actor_id"`
	Reason     string    `gorm:"size:500" json:"reason"`
	CreatedAt  time.Time `gorm:"index" json:"created_at"`
}
