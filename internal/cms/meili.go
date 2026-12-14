package cms

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

// 外部搜索：Meilisearch 集成。
//
// 设计约束：
//   - 只用标准库 net/http 调 Meilisearch HTTP API，不引入 SDK 或新依赖；
//   - Meilisearch 是可选外部服务：未启用、未配置、不可达或返回非 2xx 时，
//     查询自动回退到内置搜索（SQLite FTS5 / LIKE），不向访客抛 500；
//   - 写入/删除文档只在后台保存主流程之后尽力同步，失败仅记录日志。
const (
	// SearchEngineBuiltin 使用内置搜索（SQLite 上为 FTS5，其它数据库回退 LIKE）。
	SearchEngineBuiltin = "builtin"
	// SearchEngineMeili 使用外部 Meilisearch。
	SearchEngineMeili = "meilisearch"

	// meiliDefaultPrefix 是索引名前缀的默认值。
	meiliDefaultPrefix = "gocms"
	// meiliTimeout 单次 Meilisearch 请求的超时；外部服务慢或不可达时不能拖住主流程。
	meiliTimeout = 5 * time.Second
	// meiliSearchLimit 单次搜索最多向 Meilisearch 请求的命中数。
	meiliSearchLimit = 100
	// meiliBatchSize 批量写入文档时每批的条数。
	meiliBatchSize = 100
	// meiliMaxContentRunes 写入索引的正文字数上限，避免超长文章把请求体撑得过大。
	meiliMaxContentRunes = 50000
	// meiliMaxExcerptRunes 写入索引的摘要字数上限。
	meiliMaxExcerptRunes = 200

	// meiliPostType / meiliQuestionType 是文档 type 字段的取值。
	meiliPostType     = "post"
	meiliQuestionType = "question"

	// 搜索过滤条件：只返回已发布内容，与写入侧的双保险（写入时也只写已发布内容）。
	meiliPostFilter     = `type = "post" AND status = "publish"`
	meiliQuestionFilter = `type = "question" AND (status = "open" OR status = "closed")`
)

var (
	// ErrMeiliNotEnabled 表示当前搜索引擎不是 Meilisearch。
	ErrMeiliNotEnabled = errors.New("当前搜索引擎为内置搜索（search_engine=builtin），未启用 Meilisearch")
	// ErrMeiliNotConfigured 表示已启用 Meilisearch 但还没填写服务地址。
	ErrMeiliNotConfigured = errors.New("尚未配置 Meilisearch 服务地址（meili_url），请先在后台「设置 → 搜索」中填写并保存")
	// ErrMeiliInvalidURL 表示 Meilisearch 地址不是合法的 http/https 地址。
	ErrMeiliInvalidURL = errors.New("Meilisearch 服务地址必须是 http:// 或 https:// 开头的有效地址")
)

// meiliHTTPClient 是访问 Meilisearch 的共享客户端，测试可通过替换 Transport 或直接
// 指向 httptest 假服务来控制行为。
var meiliHTTPClient = &http.Client{Timeout: meiliTimeout}

// meiliConfig 是一次 Meilisearch 访问所需的配置快照。
type meiliConfig struct {
	BaseURL string
	APIKey  string
	Prefix  string
}

func (c meiliConfig) postsIndex() string     { return c.Prefix + "_posts" }
func (c meiliConfig) questionsIndex() string { return c.Prefix + "_questions" }

// searchEngine 读取当前搜索引擎；未知值一律按内置搜索处理。
func (a *App) searchEngine() string {
	if strings.EqualFold(strings.TrimSpace(a.setting("search_engine", SearchEngineBuiltin)), SearchEngineMeili) {
		return SearchEngineMeili
	}
	return SearchEngineBuiltin
}

// validateMeiliURL 校验 Meilisearch 服务地址；留空表示尚未配置，返回 nil。
func validateMeiliURL(raw string) error {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.Hostname() == "" {
		return ErrMeiliInvalidURL
	}
	if u.RawQuery != "" || u.Fragment != "" {
		return ErrMeiliInvalidURL
	}
	return nil
}

// normalizeMeiliPrefix 把索引前缀收敛到 Meilisearch 索引 UID 允许的字符
// （字母、数字、下划线、连字符）；空值或非法字符全部剔除后回落到 gocms。
func normalizeMeiliPrefix(raw string) string {
	var b strings.Builder
	for _, r := range strings.TrimSpace(raw) {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '_' || r == '-' {
			b.WriteRune(r)
		}
	}
	s := strings.Trim(b.String(), "_-")
	if s == "" {
		return meiliDefaultPrefix
	}
	if len(s) > 40 {
		s = s[:40]
	}
	return s
}

// meiliConfig 读取并校验当前 Meilisearch 配置；未启用或未配置时返回明确错误，
// 供查询回退和 CLI/后台重建给出中文提示。
func (a *App) meiliConfig() (meiliConfig, error) {
	if a.searchEngine() != SearchEngineMeili {
		return meiliConfig{}, ErrMeiliNotEnabled
	}
	rawURL := strings.TrimSpace(a.setting("meili_url", ""))
	if rawURL == "" {
		return meiliConfig{}, ErrMeiliNotConfigured
	}
	if err := validateMeiliURL(rawURL); err != nil {
		return meiliConfig{}, err
	}
	return meiliConfig{
		BaseURL: strings.TrimRight(rawURL, "/"),
		APIKey:  strings.TrimSpace(a.setting("meili_api_key", "")),
		Prefix:  normalizeMeiliPrefix(a.setting("meili_index_prefix", meiliDefaultPrefix)),
	}, nil
}

// meiliDo 发起一次 Meilisearch HTTP 请求并返回响应体；非 2xx 返回带状态码与响应
// 片段的错误。请求带 JSON 体时自动设置 Content-Type；配置了密钥时带 Bearer 头。
func (a *App) meiliDo(ctx context.Context, cfg meiliConfig, method, path string, payload any) ([]byte, error) {
	var body io.Reader
	if payload != nil {
		raw, err := json.Marshal(payload)
		if err != nil {
			return nil, fmt.Errorf("序列化 Meilisearch 请求失败: %w", err)
		}
		body = bytes.NewReader(raw)
	}
	if ctx == nil {
		ctx = context.Background()
	}
	req, err := http.NewRequestWithContext(ctx, method, cfg.BaseURL+path, body)
	if err != nil {
		return nil, err
	}
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if cfg.APIKey != "" {
		req.Header.Set("Authorization", "Bearer "+cfg.APIKey)
	}
	resp, err := meiliHTTPClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		msg := truncateRunes(strings.TrimSpace(string(raw)), 200)
		if msg == "" {
			msg = http.StatusText(resp.StatusCode)
		}
		return nil, fmt.Errorf("Meilisearch 返回 HTTP %d：%s", resp.StatusCode, msg)
	}
	return raw, nil
}

// meiliSearchRequest 是 POST /indexes/{uid}/search 的请求体。
type meiliSearchRequest struct {
	Q      string `json:"q"`
	Limit  int    `json:"limit"`
	Filter string `json:"filter,omitempty"`
}

// meiliSearchResponse 只解析命中文档的 id，其余字段（title 等）用不上。
type meiliSearchResponse struct {
	Hits []struct {
		ID json.RawMessage `json:"id"`
	} `json:"hits"`
}

// meiliSearchIDs 查询指定索引，返回命中文档的 id（保持 Meilisearch 相关度顺序）。
func (a *App) meiliSearchIDs(ctx context.Context, cfg meiliConfig, index, filter, q string) ([]uint, error) {
	raw, err := a.meiliDo(ctx, cfg, http.MethodPost, "/indexes/"+url.PathEscape(index)+"/search", meiliSearchRequest{
		Q:      q,
		Limit:  meiliSearchLimit,
		Filter: filter,
	})
	if err != nil {
		return nil, err
	}
	var resp meiliSearchResponse
	if err := json.Unmarshal(raw, &resp); err != nil {
		return nil, fmt.Errorf("解析 Meilisearch 搜索响应失败: %w", err)
	}
	ids := make([]uint, 0, len(resp.Hits))
	for _, hit := range resp.Hits {
		id, err := parseMeiliDocumentID(hit.ID)
		if err != nil {
			continue // 单条脏数据不影响其它命中
		}
		ids = append(ids, id)
	}
	return ids, nil
}

// parseMeiliDocumentID 兼容数字与字符串两种文档 id 表示。
func parseMeiliDocumentID(raw json.RawMessage) (uint, error) {
	s := strings.Trim(strings.TrimSpace(string(raw)), `"`)
	if s == "" {
		return 0, errors.New("空文档 id")
	}
	n, err := strconv.ParseUint(s, 10, 64)
	if err != nil {
		return 0, err
	}
	return uint(n), nil
}

// meiliPostSearchIDs 返回 Meilisearch 命中的文章 id；ok=false 表示调用方应回退到
// 内置搜索。失败只记录一次日志，绝不向上返回错误（前台搜索不能因此 500）。
func (a *App) meiliPostSearchIDs(ctx context.Context, q string) ([]uint, bool) {
	if a.searchEngine() != SearchEngineMeili {
		return nil, false
	}
	cfg, err := a.meiliConfig()
	if err != nil {
		logErrorf("Meilisearch 文章搜索不可用，回退到内置搜索: %v", err)
		return nil, false
	}
	ids, err := a.meiliSearchIDs(ctx, cfg, cfg.postsIndex(), meiliPostFilter, q)
	if err != nil {
		logErrorf("Meilisearch 文章搜索失败，回退到内置搜索: %v", err)
		return nil, false
	}
	return ids, true
}

// meiliQuestionSearchIDs 返回 Meilisearch 命中的问答 id；ok=false 表示回退内置搜索。
func (a *App) meiliQuestionSearchIDs(ctx context.Context, q string) ([]uint, bool) {
	if a.searchEngine() != SearchEngineMeili {
		return nil, false
	}
	cfg, err := a.meiliConfig()
	if err != nil {
		logErrorf("Meilisearch 问答搜索不可用，回退到内置搜索: %v", err)
		return nil, false
	}
	ids, err := a.meiliSearchIDs(ctx, cfg, cfg.questionsIndex(), meiliQuestionFilter, q)
	if err != nil {
		logErrorf("Meilisearch 问答搜索失败，回退到内置搜索: %v", err)
		return nil, false
	}
	return ids, true
}

// meiliDocument 是写入 Meilisearch 的统一文档结构；type 区分文章与问答，查询时
// 用 filterableAttributes 里的 status/type 过滤，模板所需字段（title/url/excerpt）
// 都保留，方便以后直接把 Meilisearch 命中结果渲染成卡片。
type meiliDocument struct {
	ID          uint     `json:"id"`
	Type        string   `json:"type"`
	Title       string   `json:"title"`
	Slug        string   `json:"slug,omitempty"`
	Excerpt     string   `json:"excerpt"`
	Content     string   `json:"content"`
	Tags        []string `json:"tags"`
	Status      string   `json:"status"`
	URL         string   `json:"url"`
	Author      string   `json:"author,omitempty"`
	Category    string   `json:"category,omitempty"`
	PublishedAt int64    `json:"published_at,omitempty"`
}

// meiliPostDocument 把文章转成可索引文档；正文按文章格式（Markdown/HTML）转纯文本。
func meiliPostDocument(p Post) meiliDocument {
	tags := make([]string, 0, len(p.Tags))
	for _, t := range p.Tags {
		if name := strings.TrimSpace(t.Name); name != "" {
			tags = append(tags, name)
		}
	}
	text := plainTextOf(p)
	excerpt := strings.TrimSpace(stripHTMLTags(p.Excerpt))
	if excerpt == "" {
		excerpt = truncateRunes(text, meiliMaxExcerptRunes)
	}
	doc := meiliDocument{
		ID:      p.ID,
		Type:    meiliPostType,
		Title:   strings.TrimSpace(p.Title),
		Slug:    p.Slug,
		Excerpt: excerpt,
		Content: truncateRunes(text, meiliMaxContentRunes),
		Tags:    tags,
		Status:  p.Status,
		URL:     p.URL(),
		Author:  displayNameOf(p.Author),
	}
	if p.Category != nil {
		doc.Category = strings.TrimSpace(p.Category.Name)
	}
	if p.PublishedAt != nil {
		doc.PublishedAt = p.PublishedAt.Unix()
	}
	return doc
}

// meiliQuestionDocument 把问答转成可索引文档；问题正文是 Markdown，先粗粒度去标记。
func meiliQuestionDocument(q Question) meiliDocument {
	tags := make([]string, 0, len(q.Tags))
	for _, t := range q.Tags {
		if name := strings.TrimSpace(t.Name); name != "" {
			tags = append(tags, name)
		}
	}
	text := strings.Join(strings.Fields(stripMarkdown(q.Content)), " ")
	if text == "" {
		text = strings.TrimSpace(q.Title)
	}
	return meiliDocument{
		ID:      q.ID,
		Type:    meiliQuestionType,
		Title:   strings.TrimSpace(q.Title),
		Excerpt: truncateRunes(text, meiliMaxExcerptRunes),
		Content: truncateRunes(text, meiliMaxContentRunes),
		Tags:    tags,
		Status:  q.Status,
		URL:     q.URL(),
		Author:  displayNameOf(q.Author),
	}
}

// displayNameOf 优先返回显示名，其次用户名，用于索引里的 author 字段。
func displayNameOf(u User) string {
	if name := strings.TrimSpace(u.DisplayName); name != "" {
		return name
	}
	return strings.TrimSpace(u.Username)
}

// meiliUpsertDocuments 把文档批量写入（新增或覆盖）指定索引。
func (a *App) meiliUpsertDocuments(ctx context.Context, cfg meiliConfig, index string, docs []meiliDocument) error {
	path := "/indexes/" + url.PathEscape(index) + "/documents"
	for start := 0; start < len(docs); start += meiliBatchSize {
		end := start + meiliBatchSize
		if end > len(docs) {
			end = len(docs)
		}
		if _, err := a.meiliDo(ctx, cfg, http.MethodPost, path, docs[start:end]); err != nil {
			return err
		}
	}
	return nil
}

// meiliDeleteDocument 从指定索引删除单个文档；文档本来就不存在时 Meilisearch 也会
// 返回成功任务，因此删除是幂等的。
func (a *App) meiliDeleteDocument(ctx context.Context, cfg meiliConfig, index string, id uint) error {
	path := "/indexes/" + url.PathEscape(index) + "/documents/" + strconv.FormatUint(uint64(id), 10)
	_, err := a.meiliDo(ctx, cfg, http.MethodDelete, path, nil)
	return err
}

// meiliEnsureIndex 尽力创建索引并写入 searchableAttributes / filterableAttributes。
// Meilisearch 的 PATCH settings 在索引不存在时会顺带创建索引，因此这里只做尽力而为：
// 任一步失败都只记日志，真正的可用性由后续文档写入是否成功决定。
func (a *App) meiliEnsureIndex(ctx context.Context, cfg meiliConfig, index string, searchable, filterable []string) {
	// 显式建索引；已存在时接口会返回错误（index_already_exists），忽略即可。
	if _, err := a.meiliDo(ctx, cfg, http.MethodPost, "/indexes", map[string]any{
		"uid":        index,
		"primaryKey": "id",
	}); err != nil {
		logErrorf("Meilisearch 创建索引 %s 未成功（若已存在可忽略）: %v", index, err)
	}
	if _, err := a.meiliDo(ctx, cfg, http.MethodPatch, "/indexes/"+url.PathEscape(index)+"/settings", map[string]any{
		"searchableAttributes": searchable,
		"filterableAttributes": filterable,
	}); err != nil {
		logErrorf("Meilisearch 更新索引 %s 设置未成功（索引不存在时设置接口会自动建索引）: %v", index, err)
	}
}

// syncPostSearchIndex 把单篇文章同步到 Meilisearch：仅已发布的文章写文档，其余
// （草稿、定时、回收站、页面、已删除）一律删除文档。失败只记日志，不影响后台保存。
func (a *App) syncPostSearchIndex(id uint) {
	if id == 0 || a.searchEngine() != SearchEngineMeili {
		return
	}
	cfg, err := a.meiliConfig()
	if err != nil {
		logErrorf("Meilisearch 同步文章 #%d 跳过: %v", id, err)
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), meiliTimeout)
	defer cancel()

	var p Post
	err = a.db.Preload("Author").Preload("Tags").Preload("Category").First(&p, id).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		// 文章已被删除：从索引里移除，避免残留旧文档。
		if derr := a.meiliDeleteDocument(ctx, cfg, cfg.postsIndex(), id); derr != nil {
			logErrorf("Meilisearch 删除文章 #%d 文档失败: %v", id, derr)
		}
		return
	}
	if err != nil {
		logErrorf("Meilisearch 同步文章 #%d 读取失败: %v", id, err)
		return
	}
	if p.Type != TypePost || p.Status != StatusPublish {
		if derr := a.meiliDeleteDocument(ctx, cfg, cfg.postsIndex(), id); derr != nil {
			logErrorf("Meilisearch 删除文章 #%d 文档失败: %v", id, derr)
		}
		return
	}
	if err := a.meiliUpsertDocuments(ctx, cfg, cfg.postsIndex(), []meiliDocument{meiliPostDocument(p)}); err != nil {
		logErrorf("Meilisearch 同步文章 #%d 失败: %v", id, err)
	}
}

// syncQuestionSearchIndex 把单个问答同步到 Meilisearch：只有 open/closed 的问题写
// 文档，待审、隐藏、驳回、已删除一律删除文档。失败只记日志，不影响主流程。
func (a *App) syncQuestionSearchIndex(id uint) {
	if id == 0 || a.searchEngine() != SearchEngineMeili {
		return
	}
	cfg, err := a.meiliConfig()
	if err != nil {
		logErrorf("Meilisearch 同步问答 #%d 跳过: %v", id, err)
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), meiliTimeout)
	defer cancel()

	var q Question
	err = a.db.Preload("Author").Preload("Tags").First(&q, id).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		if derr := a.meiliDeleteDocument(ctx, cfg, cfg.questionsIndex(), id); derr != nil {
			logErrorf("Meilisearch 删除问答 #%d 文档失败: %v", id, derr)
		}
		return
	}
	if err != nil {
		logErrorf("Meilisearch 同步问答 #%d 读取失败: %v", id, err)
		return
	}
	if q.Status != StatusOpen && q.Status != StatusClosed {
		if derr := a.meiliDeleteDocument(ctx, cfg, cfg.questionsIndex(), id); derr != nil {
			logErrorf("Meilisearch 删除问答 #%d 文档失败: %v", id, derr)
		}
		return
	}
	if err := a.meiliUpsertDocuments(ctx, cfg, cfg.questionsIndex(), []meiliDocument{meiliQuestionDocument(q)}); err != nil {
		logErrorf("Meilisearch 同步问答 #%d 失败: %v", id, err)
	}
}

// meiliReindexResult 记录一次全量重建写入的文档数。
type meiliReindexResult struct {
	Posts     int
	Questions int
}

// ReindexMeiliSearch 全量重建 Meilisearch 索引：清空两个索引后把已发布文章与
// open/closed 问答重新推入。未启用或未配置时返回中文错误，供 CLI 以非零退出、
// 后台以错误提示呈现。索引创建与设置尽力而为，文档写入失败会返回错误。
func (a *App) ReindexMeiliSearch(ctx context.Context) (meiliReindexResult, error) {
	cfg, err := a.meiliConfig()
	if err != nil {
		return meiliReindexResult{}, err
	}
	if ctx == nil {
		ctx = context.Background()
	}

	// 先把数据读出来：数据库读取失败时不要先清空索引。
	var posts []Post
	if err := a.db.Preload("Author").Preload("Tags").Preload("Category").
		Where("type = ? AND status = ?", TypePost, StatusPublish).
		Order("id asc").Find(&posts).Error; err != nil {
		return meiliReindexResult{}, fmt.Errorf("读取已发布文章失败: %w", err)
	}
	var questions []Question
	if err := a.db.Preload("Author").Preload("Tags").
		Where("status IN ?", []string{StatusOpen, StatusClosed}).
		Order("id asc").Find(&questions).Error; err != nil {
		return meiliReindexResult{}, fmt.Errorf("读取已发布问答失败: %w", err)
	}

	// 索引与设置尽力而为；清空旧文档同样尽力而为（索引还不存在时可能 404，可忽略）。
	a.meiliEnsureIndex(ctx, cfg, cfg.postsIndex(),
		[]string{"title", "excerpt", "content", "tags"},
		[]string{"status", "type", "category"})
	a.meiliEnsureIndex(ctx, cfg, cfg.questionsIndex(),
		[]string{"title", "excerpt", "content", "tags"},
		[]string{"status", "type"})
	for _, index := range []string{cfg.postsIndex(), cfg.questionsIndex()} {
		if _, err := a.meiliDo(ctx, cfg, http.MethodDelete, "/indexes/"+url.PathEscape(index)+"/documents", nil); err != nil {
			logErrorf("Meilisearch 清空索引 %s 旧文档未成功（若索引刚创建可忽略）: %v", index, err)
		}
	}

	postDocs := make([]meiliDocument, 0, len(posts))
	for _, p := range posts {
		postDocs = append(postDocs, meiliPostDocument(p))
	}
	if err := a.meiliUpsertDocuments(ctx, cfg, cfg.postsIndex(), postDocs); err != nil {
		return meiliReindexResult{}, fmt.Errorf("写入文章索引失败: %w", err)
	}

	questionDocs := make([]meiliDocument, 0, len(questions))
	for _, q := range questions {
		questionDocs = append(questionDocs, meiliQuestionDocument(q))
	}
	if err := a.meiliUpsertDocuments(ctx, cfg, cfg.questionsIndex(), questionDocs); err != nil {
		return meiliReindexResult{}, fmt.Errorf("写入问答索引失败: %w", err)
	}

	return meiliReindexResult{Posts: len(postDocs), Questions: len(questionDocs)}, nil
}

// searchSettingsFromRequest 只提取表单里实际提交的搜索相关字段，用于「重建搜索索引」
// 按钮：用户在设置页填了 URL/密钥后直接点重建，先保存这几项，又不会因为只提交了部分
// 字段而把其它配置清空。未提交的字段不会出现在返回值里。
func searchSettingsFromRequest(c *gin.Context) map[string]string {
	kv := map[string]string{}
	if raw, ok := c.GetPostForm("search_engine"); ok {
		engine := strings.ToLower(strings.TrimSpace(raw))
		if engine != SearchEngineMeili {
			engine = SearchEngineBuiltin
		}
		kv["search_engine"] = engine
	}
	if raw, ok := c.GetPostForm("meili_url"); ok {
		kv["meili_url"] = strings.TrimRight(strings.TrimSpace(raw), "/")
	}
	if raw, ok := c.GetPostForm("meili_index_prefix"); ok {
		kv["meili_index_prefix"] = normalizeMeiliPrefix(raw)
	}
	if raw, ok := c.GetPostForm("meili_api_key"); ok && strings.TrimSpace(raw) != "" && strings.TrimSpace(raw) != "********" {
		kv["meili_api_key"] = strings.TrimSpace(raw)
	}
	return kv
}
