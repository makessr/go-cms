package cms

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// 外部搜索（Meilisearch）集成测试：全部用 httptest 假服务，不依赖真实 Meilisearch。

const (
	meiliTestKey    = "meili-test-key"
	meiliTestPrefix = "demo"
)

// fakeMeiliCall 记录假 Meilisearch 收到的一次请求。
type fakeMeiliCall struct {
	Method string
	Path   string
	Query  string
	Auth   string
	Body   []byte
}

// fakeMeili 是可记录请求、配置命中与故障状态的假 Meilisearch 服务：
// POST /indexes 与文档写入类请求返回 202；POST /indexes/{uid}/search 返回配置好的 hits。
type fakeMeili struct {
	t          *testing.T
	srv        *httptest.Server
	mu         sync.Mutex
	calls      []fakeMeiliCall
	hits       map[string][]uint
	failStatus int
}

func newFakeMeili(t *testing.T) *fakeMeili {
	t.Helper()
	f := &fakeMeili{t: t, hits: map[string][]uint{}}
	f.srv = httptest.NewServer(http.HandlerFunc(f.handle))
	t.Cleanup(f.srv.Close)
	return f
}

func (f *fakeMeili) URL() string { return f.srv.URL }

// setHits 设置某个索引的搜索命中 id（按给定顺序返回）。
func (f *fakeMeili) setHits(index string, ids ...uint) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.hits["/indexes/"+index+"/search"] = append([]uint(nil), ids...)
}

// setFail 让后续请求都返回指定 HTTP 状态码；0 表示恢复正常。
func (f *fakeMeili) setFail(status int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.failStatus = status
}

func (f *fakeMeili) resetCalls() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = nil
}

// find 返回方法与路径都精确匹配的全部请求。
func (f *fakeMeili) find(method, path string) []fakeMeiliCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []fakeMeiliCall
	for _, c := range f.calls {
		if c.Method == method && c.Path == path {
			out = append(out, c)
		}
	}
	return out
}

func (f *fakeMeili) handle(w http.ResponseWriter, r *http.Request) {
	raw, _ := io.ReadAll(r.Body)
	f.mu.Lock()
	f.calls = append(f.calls, fakeMeiliCall{
		Method: r.Method,
		Path:   r.URL.Path,
		Query:  r.URL.RawQuery,
		Auth:   r.Header.Get("Authorization"),
		Body:   raw,
	})
	status := f.failStatus
	hits := append([]uint(nil), f.hits[r.URL.Path]...)
	f.mu.Unlock()

	w.Header().Set("Content-Type", "application/json")
	if status != 0 {
		w.WriteHeader(status)
		_, _ = w.Write([]byte(`{"message":"fake meilisearch failure"}`))
		return
	}
	if strings.HasSuffix(r.URL.Path, "/search") {
		type fakeHit struct {
			ID uint `json:"id"`
		}
		list := make([]fakeHit, 0, len(hits))
		for _, id := range hits {
			list = append(list, fakeHit{ID: id})
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"hits": list})
		return
	}
	w.WriteHeader(http.StatusAccepted)
	_, _ = w.Write([]byte(`{"taskUid":1,"indexUid":"fake","status":"enqueued"}`))
}

// saveMeiliTestSettings 通过 saveSettings 写入测试用 Meilisearch 配置（会失效设置缓存）。
func saveMeiliTestSettings(t *testing.T, a *App, f *fakeMeili) {
	t.Helper()
	if err := a.saveSettings(map[string]string{
		"search_engine":      SearchEngineMeili,
		"meili_url":          f.URL(),
		"meili_api_key":      meiliTestKey,
		"meili_index_prefix": meiliTestPrefix,
	}); err != nil {
		t.Fatalf("保存搜索设置失败: %v", err)
	}
}

func postActionPath(id uint) string {
	return "/admin/posts/action/" + strconv.FormatUint(uint64(id), 10)
}

func questionAdminPath(id uint) string {
	return "/admin/forum/questions/" + strconv.FormatUint(uint64(id), 10)
}

func meiliTestHasTag(tags []string, want string) bool {
	for _, tag := range tags {
		if tag == want {
			return true
		}
	}
	return false
}

// TestMeiliPostSearchSendsExpectedRequest 验证文章搜索走 Meilisearch：路径、Bearer 头、
// 请求体参数正确，返回结构与现有模板兼容，且命中的草稿会被数据库二次过滤掉。
func TestMeiliPostSearchSendsExpectedRequest(t *testing.T) {
	a := moderationTestApp(t)
	fake := newFakeMeili(t)
	saveMeiliTestSettings(t, a, fake)

	published := newPublishedPost(t, a, "meili-post", "Meilisearch 集成指南", "正文介绍如何接入 Meilisearch 外部搜索。")
	draft := Post{
		Title:    "DRAFT-LEAK-TOKEN 草稿不应被搜到",
		Slug:     "meili-draft-token",
		Content:  "草稿里也写了 Meilisearch。",
		Format:   FormatMarkdown,
		Type:     TypePost,
		Status:   StatusDraft,
		AuthorID: published.AuthorID,
	}
	if err := a.db.Create(&draft).Error; err != nil {
		t.Fatalf("创建草稿失败: %v", err)
	}
	fake.setHits("demo_posts", published.ID, draft.ID)

	w := serveTestRequest(a.router, "/search?q="+url.QueryEscape("Meilisearch"), nil)
	if w.Code != http.StatusOK {
		t.Fatalf("搜索页返回 %d：%s", w.Code, truncateRunes(w.Body.String(), 300))
	}
	body := w.Body.String()
	if !strings.Contains(body, published.Title) {
		t.Fatalf("搜索结果应包含 Meilisearch 命中的文章标题 %q", published.Title)
	}
	if strings.Contains(body, "DRAFT-LEAK-TOKEN") {
		t.Fatal("草稿不应出现在搜索结果中")
	}

	calls := fake.find(http.MethodPost, "/indexes/demo_posts/search")
	if len(calls) != 1 {
		t.Fatalf("应只发起 1 次 Meilisearch 文章搜索，实际 %d", len(calls))
	}
	call := calls[0]
	if call.Auth != "Bearer "+meiliTestKey {
		t.Fatalf("Authorization = %q，期望 %q", call.Auth, "Bearer "+meiliTestKey)
	}
	if call.Query != "" {
		t.Fatalf("搜索参数应放在 JSON 请求体里，实际查询串 = %q", call.Query)
	}
	var req meiliSearchRequest
	if err := json.Unmarshal(call.Body, &req); err != nil {
		t.Fatalf("搜索请求体不是合法 JSON: %v（%s）", err, call.Body)
	}
	if req.Q != "Meilisearch" {
		t.Fatalf("q = %q，期望 %q", req.Q, "Meilisearch")
	}
	if req.Limit != meiliSearchLimit {
		t.Fatalf("limit = %d，期望 %d", req.Limit, meiliSearchLimit)
	}
	if req.Filter != meiliPostFilter {
		t.Fatalf("filter = %q，期望 %q", req.Filter, meiliPostFilter)
	}
}

// TestMeiliQuestionSearchSendsExpectedRequest 验证问答搜索走 Meilisearch，且待审问题
// 即使出现在命中里也会被数据库过滤掉。
func TestMeiliQuestionSearchSendsExpectedRequest(t *testing.T) {
	a := moderationTestApp(t)
	fake := newFakeMeili(t)
	saveMeiliTestSettings(t, a, fake)

	var admin User
	if err := a.db.Where("username = ?", "admin").First(&admin).Error; err != nil {
		t.Fatalf("读取管理员失败: %v", err)
	}
	open := Question{
		Title:          "Meilisearch 问答接入",
		Content:        "问答正文介绍 Meilisearch 的搜索用法。",
		AuthorID:       admin.ID,
		Status:         StatusOpen,
		LastActivityAt: time.Now(),
	}
	pending := Question{
		Title:          "PENDING-LEAK-TOKEN 待审问题",
		Content:        "待审内容也提到了 Meilisearch。",
		AuthorID:       admin.ID,
		Status:         StatusPending,
		LastActivityAt: time.Now(),
	}
	for _, q := range []*Question{&open, &pending} {
		if err := a.db.Create(q).Error; err != nil {
			t.Fatalf("创建问题失败: %v", err)
		}
	}
	fake.setHits("demo_questions", open.ID, pending.ID)

	w := serveTestRequest(a.router, "/community?q="+url.QueryEscape("Meilisearch"), nil)
	if w.Code != http.StatusOK {
		t.Fatalf("社区搜索页返回 %d：%s", w.Code, truncateRunes(w.Body.String(), 300))
	}
	body := w.Body.String()
	if !strings.Contains(body, open.Title) {
		t.Fatalf("问答搜索结果应包含 Meilisearch 命中的问题标题 %q", open.Title)
	}
	if strings.Contains(body, "PENDING-LEAK-TOKEN") {
		t.Fatal("待审问题不应出现在社区搜索结果中")
	}

	calls := fake.find(http.MethodPost, "/indexes/demo_questions/search")
	if len(calls) != 1 {
		t.Fatalf("应只发起 1 次 Meilisearch 问答搜索，实际 %d", len(calls))
	}
	call := calls[0]
	if call.Auth != "Bearer "+meiliTestKey {
		t.Fatalf("Authorization = %q，期望 %q", call.Auth, "Bearer "+meiliTestKey)
	}
	var req meiliSearchRequest
	if err := json.Unmarshal(call.Body, &req); err != nil {
		t.Fatalf("搜索请求体不是合法 JSON: %v（%s）", err, call.Body)
	}
	if req.Q != "Meilisearch" {
		t.Fatalf("q = %q，期望 %q", req.Q, "Meilisearch")
	}
	if req.Limit != meiliSearchLimit {
		t.Fatalf("limit = %d，期望 %d", req.Limit, meiliSearchLimit)
	}
	if req.Filter != meiliQuestionFilter {
		t.Fatalf("filter = %q，期望 %q", req.Filter, meiliQuestionFilter)
	}
}

// TestMeiliPostSyncLifecycle 验证文章在保存、下架（回收站）、重新发布、删除时的
// 文档 upsert/delete 行为，以及草稿只删除不写入。
func TestMeiliPostSyncLifecycle(t *testing.T) {
	a := moderationTestApp(t)
	fake := newFakeMeili(t)
	saveMeiliTestSettings(t, a, fake)
	_, adminToken := newNotifyUser(t, a, RoleAdmin)

	w := postAs(t, a, "/admin/posts/save", adminToken, url.Values{
		"title":   {"Meilisearch 同步生命周期"},
		"content": {"# 标题\n\n这是用于同步测试的正文内容，包含 **加粗** 与 `行内代码`。"},
		"status":  {StatusPublish},
		"type":    {TypePost},
		"format":  {FormatMarkdown},
		"excerpt": {"用于同步测试的摘要"},
		"tags":    {"Go, Meilisearch"},
	})
	if w.Code != http.StatusFound {
		t.Fatalf("保存文章应 302，实际 %d：%s", w.Code, truncateRunes(w.Body.String(), 300))
	}
	var p Post
	if err := a.db.Where("title = ?", "Meilisearch 同步生命周期").First(&p).Error; err != nil {
		t.Fatalf("未找到保存的文章: %v", err)
	}

	docsPath := "/indexes/demo_posts/documents"
	docPath := docsPath + "/" + strconv.FormatUint(uint64(p.ID), 10)
	upserts := fake.find(http.MethodPost, docsPath)
	if len(upserts) != 1 {
		t.Fatalf("发布文章后应有 1 次文档写入，实际 %d", len(upserts))
	}
	if upserts[0].Auth != "Bearer "+meiliTestKey {
		t.Fatalf("写入文档 Authorization = %q", upserts[0].Auth)
	}
	var docs []meiliDocument
	if err := json.Unmarshal(upserts[0].Body, &docs); err != nil {
		t.Fatalf("写入文档请求体不是合法 JSON: %v", err)
	}
	if len(docs) != 1 {
		t.Fatalf("应写入 1 篇文档，实际 %d", len(docs))
	}
	doc := docs[0]
	if doc.ID != p.ID || doc.Type != meiliPostType || doc.Title != p.Title || doc.Slug != p.Slug {
		t.Fatalf("文档基础字段不符: %+v", doc)
	}
	if doc.Status != StatusPublish || doc.URL != p.URL() {
		t.Fatalf("文档状态/链接不符: status=%q url=%q", doc.Status, doc.URL)
	}
	if !meiliTestHasTag(doc.Tags, "Go") || !meiliTestHasTag(doc.Tags, "Meilisearch") {
		t.Fatalf("文档标签 = %v，应包含 Go 与 Meilisearch", doc.Tags)
	}
	if !strings.Contains(doc.Content, "正文内容") || strings.Contains(doc.Content, "**") {
		t.Fatalf("文档正文应为纯文本且包含正文，实际 %q", doc.Content)
	}
	if doc.Excerpt != "用于同步测试的摘要" {
		t.Fatalf("文档摘要 = %q", doc.Excerpt)
	}

	// 移入回收站（下架）→ 删除文档。
	w = postAs(t, a, postActionPath(p.ID), adminToken, url.Values{"action": {"trash"}})
	if w.Code != http.StatusFound {
		t.Fatalf("下架应 302，实际 %d", w.Code)
	}
	if got := fake.find(http.MethodDelete, docPath); len(got) != 1 {
		t.Fatalf("下架后应删除文档 1 次，实际 %d", len(got))
	}

	// 重新发布 → 再次写入文档。
	w = postAs(t, a, postActionPath(p.ID), adminToken, url.Values{"action": {"publish"}})
	if w.Code != http.StatusFound {
		t.Fatalf("重新发布应 302，实际 %d", w.Code)
	}
	if got := fake.find(http.MethodPost, docsPath); len(got) != 2 {
		t.Fatalf("重新发布后应再次写入文档，累计 %d 次", len(got))
	}

	// 永久删除 → 再次删除文档。
	w = postAs(t, a, postActionPath(p.ID), adminToken, url.Values{"action": {"delete"}})
	if w.Code != http.StatusFound {
		t.Fatalf("永久删除应 302，实际 %d", w.Code)
	}
	if got := fake.find(http.MethodDelete, docPath); len(got) != 2 {
		t.Fatalf("永久删除后应再次删除文档，累计 %d 次", len(got))
	}

	// 保存草稿：只应清理文档，不应写入。
	w = postAs(t, a, "/admin/posts/save", adminToken, url.Values{
		"title":   {"Meili 草稿不同步"},
		"content": {"草稿正文"},
		"status":  {StatusDraft},
		"type":    {TypePost},
		"format":  {FormatMarkdown},
	})
	if w.Code != http.StatusFound {
		t.Fatalf("保存草稿应 302，实际 %d", w.Code)
	}
	var draft Post
	if err := a.db.Where("title = ?", "Meili 草稿不同步").First(&draft).Error; err != nil {
		t.Fatalf("未找到草稿: %v", err)
	}
	if got := fake.find(http.MethodDelete, docsPath+"/"+strconv.FormatUint(uint64(draft.ID), 10)); len(got) != 1 {
		t.Fatalf("草稿应触发删除文档 1 次，实际 %d", len(got))
	}
	if got := fake.find(http.MethodPost, docsPath); len(got) != 2 {
		t.Fatalf("草稿不应写入文档，累计写入 %d 次", len(got))
	}
}

// TestMeiliSyncFailureDoesNotBreakSave 验证 Meilisearch 返回 500 时文章保存与提问
// 仍然成功，错误只记录日志。
func TestMeiliSyncFailureDoesNotBreakSave(t *testing.T) {
	a := moderationTestApp(t)
	fake := newFakeMeili(t)
	saveMeiliTestSettings(t, a, fake)
	_, adminToken := newNotifyUser(t, a, RoleAdmin)
	_, memberToken := newNotifyUser(t, a, RoleMember)
	fake.setFail(http.StatusInternalServerError)

	w := postAs(t, a, "/admin/posts/save", adminToken, url.Values{
		"title":   {"Meili 同步失败仍保存"},
		"content": {"正文"},
		"status":  {StatusPublish},
		"type":    {TypePost},
		"format":  {FormatMarkdown},
	})
	if w.Code != http.StatusFound {
		t.Fatalf("Meilisearch 失败时保存文章仍应 302，实际 %d：%s", w.Code, truncateRunes(w.Body.String(), 300))
	}
	if got := fake.find(http.MethodPost, "/indexes/demo_posts/documents"); len(got) != 1 {
		t.Fatalf("应尝试写入 Meilisearch 1 次，实际 %d", len(got))
	}
	var p Post
	if err := a.db.Where("title = ?", "Meili 同步失败仍保存").First(&p).Error; err != nil {
		t.Fatalf("同步失败不应影响文章入库: %v", err)
	}

	w = postAs(t, a, "/community/ask", memberToken, url.Values{
		"title":   {"同步失败仍可提问"},
		"content": {"这是一段足够长的提问正文，用于验证 Meilisearch 同步失败不会影响提问入库。"},
	})
	if w.Code != http.StatusFound {
		t.Fatalf("Meilisearch 失败时提问仍应 302，实际 %d：%s", w.Code, truncateRunes(w.Body.String(), 300))
	}
	var q Question
	if err := a.db.Where("title = ?", "同步失败仍可提问").First(&q).Error; err != nil {
		t.Fatalf("同步失败不应影响问题入库: %v", err)
	}
}

// TestMeiliQuestionSyncLifecycle 验证问答在待审、审核通过、隐藏、恢复、删除时的
// 文档写入/删除行为。
func TestMeiliQuestionSyncLifecycle(t *testing.T) {
	a := moderationTestApp(t)
	fake := newFakeMeili(t)
	saveMeiliTestSettings(t, a, fake)
	if err := a.saveSettings(map[string]string{"community_review": "1"}); err != nil {
		t.Fatalf("开启社区审核失败: %v", err)
	}
	_, memberToken := newNotifyUser(t, a, RoleMember)
	_, adminToken := newNotifyUser(t, a, RoleAdmin)

	w := postAs(t, a, "/community/ask", memberToken, url.Values{
		"title":   {"Meilisearch 问答同步"},
		"content": {"这是用于验证问答同步的正文内容，长度足够。"},
	})
	if w.Code != http.StatusFound {
		t.Fatalf("提问应 302，实际 %d：%s", w.Code, truncateRunes(w.Body.String(), 300))
	}
	var q Question
	if err := a.db.Where("title = ?", "Meilisearch 问答同步").First(&q).Error; err != nil {
		t.Fatalf("未找到问题: %v", err)
	}
	if q.Status != StatusPending {
		t.Fatalf("审核开启时新问题应为待审，实际 %q", q.Status)
	}

	docsPath := "/indexes/demo_questions/documents"
	docPath := docsPath + "/" + strconv.FormatUint(uint64(q.ID), 10)
	if got := fake.find(http.MethodDelete, docPath); len(got) != 1 {
		t.Fatalf("待审问题应触发删除文档 1 次，实际 %d", len(got))
	}
	if got := fake.find(http.MethodPost, docsPath); len(got) != 0 {
		t.Fatalf("待审问题不应写入文档，实际 %d 次", len(got))
	}

	// 审核通过 → 写入文档。
	w = postAs(t, a, "/admin/forum/moderation/"+TargetQuestion+"/"+strconv.FormatUint(uint64(q.ID), 10), adminToken, url.Values{"action": {"approve"}})
	if w.Code != http.StatusFound {
		t.Fatalf("审核通过应 302，实际 %d：%s", w.Code, truncateRunes(w.Body.String(), 300))
	}
	upserts := fake.find(http.MethodPost, docsPath)
	if len(upserts) != 1 {
		t.Fatalf("审核通过后应写入文档 1 次，实际 %d", len(upserts))
	}
	var docs []meiliDocument
	if err := json.Unmarshal(upserts[0].Body, &docs); err != nil {
		t.Fatalf("写入文档请求体不是合法 JSON: %v", err)
	}
	if len(docs) != 1 {
		t.Fatalf("应写入 1 条问答文档，实际 %d", len(docs))
	}
	doc := docs[0]
	if doc.ID != q.ID || doc.Type != meiliQuestionType || doc.Title != q.Title || doc.Status != StatusOpen || doc.URL != q.URL() {
		t.Fatalf("问答文档字段不符: %+v", doc)
	}

	// 隐藏 → 删除文档。
	w = postAs(t, a, questionAdminPath(q.ID), adminToken, url.Values{"action": {"hide"}})
	if w.Code != http.StatusFound {
		t.Fatalf("隐藏问题应 302，实际 %d", w.Code)
	}
	if got := fake.find(http.MethodDelete, docPath); len(got) != 2 {
		t.Fatalf("隐藏后应删除文档，累计 %d 次", len(got))
	}

	// 恢复 → 再次写入文档。
	w = postAs(t, a, questionAdminPath(q.ID), adminToken, url.Values{"action": {"show"}})
	if w.Code != http.StatusFound {
		t.Fatalf("恢复问题应 302，实际 %d", w.Code)
	}
	if got := fake.find(http.MethodPost, docsPath); len(got) != 2 {
		t.Fatalf("恢复后应再次写入文档，累计 %d 次", len(got))
	}

	// 删除 → 再次删除文档。
	w = postAs(t, a, questionAdminPath(q.ID), adminToken, url.Values{"action": {"delete"}})
	if w.Code != http.StatusFound {
		t.Fatalf("删除问题应 302，实际 %d", w.Code)
	}
	if got := fake.find(http.MethodDelete, docPath); len(got) != 3 {
		t.Fatalf("删除后应再次删除文档，累计 %d 次", len(got))
	}
}

// TestMeiliReindexPushesPublishedContent 验证全量重建：创建索引、写 settings、清空旧
// 文档，并且只推送已发布文章与 open/closed 问答。
func TestMeiliReindexPushesPublishedContent(t *testing.T) {
	a := newTestApp(t)
	fake := newFakeMeili(t)
	saveMeiliTestSettings(t, a, fake)

	var admin User
	if err := a.db.Where("username = ?", "admin").First(&admin).Error; err != nil {
		t.Fatalf("读取管理员失败: %v", err)
	}
	published := newPublishedPost(t, a, "reindex-published", "重建索引的文章", "重建索引用的正文内容。")
	draft := Post{
		Title: "重建索引的草稿", Slug: "reindex-draft", Content: "草稿正文",
		Format: FormatMarkdown, Type: TypePost, Status: StatusDraft, AuthorID: admin.ID,
	}
	page := Post{
		Title: "重建索引的页面", Slug: "reindex-page", Content: "页面正文",
		Format: FormatMarkdown, Type: TypePage, Status: StatusPublish, AuthorID: admin.ID,
	}
	for _, p := range []*Post{&draft, &page} {
		if err := a.db.Create(p).Error; err != nil {
			t.Fatalf("创建测试内容失败: %v", err)
		}
	}
	now := time.Now()
	open := Question{Title: "重建索引的开放问题", Content: "开放问题正文", AuthorID: admin.ID, Status: StatusOpen, LastActivityAt: now}
	closed := Question{Title: "重建索引的已关闭问题", Content: "已关闭问题正文", AuthorID: admin.ID, Status: StatusClosed, LastActivityAt: now}
	pending := Question{Title: "重建索引的待审问题", Content: "待审问题正文", AuthorID: admin.ID, Status: StatusPending, LastActivityAt: now}
	hidden := Question{Title: "重建索引的隐藏问题", Content: "隐藏问题正文", AuthorID: admin.ID, Status: StatusHidden, LastActivityAt: now}
	for _, q := range []*Question{&open, &closed, &pending, &hidden} {
		if err := a.db.Create(q).Error; err != nil {
			t.Fatalf("创建测试问题失败: %v", err)
		}
	}

	res, err := a.ReindexMeiliSearch(context.Background())
	if err != nil {
		t.Fatalf("重建 Meilisearch 索引失败: %v", err)
	}
	// newTestApp 会种一篇示例文章（你好，世界！），因此已发布文章共 2 篇。
	if res.Posts != 2 || res.Questions != 2 {
		t.Fatalf("重建计数 = 文章 %d / 问答 %d，期望 2 / 2", res.Posts, res.Questions)
	}

	// 索引创建：两个索引都带主键 id。
	createCalls := fake.find(http.MethodPost, "/indexes")
	if len(createCalls) != 2 {
		t.Fatalf("应创建 2 个索引，实际 %d 次", len(createCalls))
	}
	created := map[string]bool{}
	for _, call := range createCalls {
		var body struct {
			UID        string `json:"uid"`
			PrimaryKey string `json:"primaryKey"`
		}
		if err := json.Unmarshal(call.Body, &body); err != nil {
			t.Fatalf("创建索引请求体不是合法 JSON: %v", err)
		}
		if body.PrimaryKey != "id" {
			t.Fatalf("索引 %s 的主键 = %q，期望 id", body.UID, body.PrimaryKey)
		}
		created[body.UID] = true
	}
	if !created["demo_posts"] || !created["demo_questions"] {
		t.Fatalf("应创建 demo_posts 与 demo_questions，实际 %v", created)
	}

	// 索引 settings：searchableAttributes / filterableAttributes 尽力配置。
	for _, index := range []string{"demo_posts", "demo_questions"} {
		calls := fake.find(http.MethodPatch, "/indexes/"+index+"/settings")
		if len(calls) != 1 {
			t.Fatalf("索引 %s 应更新 settings 1 次，实际 %d", index, len(calls))
		}
		var body struct {
			Searchable []string `json:"searchableAttributes"`
			Filterable []string `json:"filterableAttributes"`
		}
		if err := json.Unmarshal(calls[0].Body, &body); err != nil {
			t.Fatalf("settings 请求体不是合法 JSON: %v", err)
		}
		if !meiliTestHasTag(body.Searchable, "title") || !meiliTestHasTag(body.Searchable, "content") {
			t.Fatalf("索引 %s 的 searchableAttributes = %v，应包含 title/content", index, body.Searchable)
		}
		if !meiliTestHasTag(body.Filterable, "status") || !meiliTestHasTag(body.Filterable, "type") {
			t.Fatalf("索引 %s 的 filterableAttributes = %v，应包含 status/type", index, body.Filterable)
		}
	}

	// 重建前尽力清空旧文档。
	for _, index := range []string{"demo_posts", "demo_questions"} {
		if got := fake.find(http.MethodDelete, "/indexes/"+index+"/documents"); len(got) != 1 {
			t.Fatalf("索引 %s 应清空旧文档 1 次，实际 %d", index, len(got))
		}
	}

	// 文章文档：只含已发布文章（含示例文章），不含草稿与页面。
	postUpserts := fake.find(http.MethodPost, "/indexes/demo_posts/documents")
	if len(postUpserts) != 1 {
		t.Fatalf("应写入文章文档 1 次，实际 %d", len(postUpserts))
	}
	var postDocs []meiliDocument
	if err := json.Unmarshal(postUpserts[0].Body, &postDocs); err != nil {
		t.Fatalf("文章文档请求体不是合法 JSON: %v", err)
	}
	gotPosts := map[uint]string{}
	for _, d := range postDocs {
		if d.Type != meiliPostType {
			t.Fatalf("文章文档 type = %q，期望 %q", d.Type, meiliPostType)
		}
		gotPosts[d.ID] = d.Status
	}
	if len(gotPosts) != 2 || gotPosts[published.ID] != StatusPublish {
		t.Fatalf("文章文档应只包含两篇已发布文章（含 #%d），实际 %v", published.ID, gotPosts)
	}
	for _, excluded := range []uint{draft.ID, page.ID} {
		if _, ok := gotPosts[excluded]; ok {
			t.Fatalf("草稿/页面 #%d 不应写入文章索引", excluded)
		}
	}

	// 问答文档：只含 open/closed，不含待审与隐藏。
	questionUpserts := fake.find(http.MethodPost, "/indexes/demo_questions/documents")
	if len(questionUpserts) != 1 {
		t.Fatalf("应写入问答文档 1 次，实际 %d", len(questionUpserts))
	}
	var questionDocs []meiliDocument
	if err := json.Unmarshal(questionUpserts[0].Body, &questionDocs); err != nil {
		t.Fatalf("问答文档请求体不是合法 JSON: %v", err)
	}
	gotQuestions := map[uint]string{}
	for _, d := range questionDocs {
		if d.Type != meiliQuestionType {
			t.Fatalf("问答文档 type = %q，期望 %q", d.Type, meiliQuestionType)
		}
		gotQuestions[d.ID] = d.Status
	}
	if len(gotQuestions) != 2 || gotQuestions[open.ID] != StatusOpen || gotQuestions[closed.ID] != StatusClosed {
		t.Fatalf("问答文档应只包含 open/closed 两条，实际 %v", gotQuestions)
	}
	if _, ok := gotQuestions[pending.ID]; ok {
		t.Fatal("待审问题不应写入索引")
	}
	if _, ok := gotQuestions[hidden.ID]; ok {
		t.Fatal("隐藏问题不应写入索引")
	}
}

// TestMeiliReindexRequiresConfiguration 验证未启用、未配置、地址非法时重建会给出
// 明确的中文错误。
func TestMeiliReindexRequiresConfiguration(t *testing.T) {
	a := newTestApp(t)

	if _, err := a.ReindexMeiliSearch(context.Background()); !errors.Is(err, ErrMeiliNotEnabled) {
		t.Fatalf("默认配置下应返回 ErrMeiliNotEnabled，实际 %v", err)
	}
	if err := a.saveSettings(map[string]string{"search_engine": SearchEngineMeili}); err != nil {
		t.Fatalf("保存设置失败: %v", err)
	}
	if _, err := a.ReindexMeiliSearch(context.Background()); !errors.Is(err, ErrMeiliNotConfigured) {
		t.Fatalf("只启用不填地址应返回 ErrMeiliNotConfigured，实际 %v", err)
	}
	if err := a.saveSettings(map[string]string{"meili_url": "ftp://search.example.com"}); err != nil {
		t.Fatalf("保存设置失败: %v", err)
	}
	if _, err := a.ReindexMeiliSearch(context.Background()); !errors.Is(err, ErrMeiliInvalidURL) {
		t.Fatalf("非法地址应返回 ErrMeiliInvalidURL，实际 %v", err)
	}
}

// TestMeiliReindexButtonSavesSearchSettingsAndRebuilds 验证设置页「重建搜索索引」按钮：
// 只保存搜索字段、不影响其它设置，保存后缓存失效，并触发重建与成功提示。
func TestMeiliReindexButtonSavesSearchSettingsAndRebuilds(t *testing.T) {
	a := moderationTestApp(t)
	fake := newFakeMeili(t)
	_, adminToken := newNotifyUser(t, a, RoleAdmin)
	beforeTitle := a.setting("site_title", "")
	p := newPublishedPost(t, a, "meili-button", "按钮重建索引", "按钮重建用的正文内容。")
	var publishedCount int64
	if err := a.db.Model(&Post{}).Where("type = ? AND status = ?", TypePost, StatusPublish).Count(&publishedCount).Error; err != nil {
		t.Fatalf("统计已发布文章失败: %v", err)
	}

	w := postAs(t, a, "/admin/settings/reindex-search", adminToken, url.Values{
		"search_engine":      {SearchEngineMeili},
		"meili_url":          {fake.URL() + "/"},
		"meili_api_key":      {"button-key"},
		"meili_index_prefix": {"demo"},
	})
	if w.Code != http.StatusFound {
		t.Fatalf("重建索引按钮应 302，实际 %d：%s", w.Code, truncateRunes(w.Body.String(), 300))
	}
	if loc := w.Header().Get("Location"); loc != "/admin/settings" {
		t.Fatalf("重定向地址 = %q，期望 /admin/settings", loc)
	}
	if got := a.setting("search_engine", ""); got != SearchEngineMeili {
		t.Fatalf("search_engine = %q", got)
	}
	if got := a.setting("meili_url", ""); got != fake.URL() {
		t.Fatalf("meili_url = %q，期望去掉尾部斜杠后的 %q", got, fake.URL())
	}
	if got := a.setting("meili_api_key", ""); got != "button-key" {
		t.Fatalf("meili_api_key = %q", got)
	}
	if got := a.setting("meili_index_prefix", ""); got != "demo" {
		t.Fatalf("meili_index_prefix = %q", got)
	}
	if got := a.setting("site_title", ""); got != beforeTitle {
		t.Fatalf("只应保存搜索字段，site_title 被改成 %q", got)
	}
	if a.searchEngine() != SearchEngineMeili {
		t.Fatalf("保存搜索配置后设置缓存应失效，searchEngine = %q", a.searchEngine())
	}

	upserts := fake.find(http.MethodPost, "/indexes/demo_posts/documents")
	if len(upserts) != 1 {
		t.Fatalf("重建应写入文章文档 1 次，实际 %d", len(upserts))
	}
	if upserts[0].Auth != "Bearer button-key" {
		t.Fatalf("重建写入 Authorization = %q，期望使用刚保存的 key", upserts[0].Auth)
	}
	var docs []meiliDocument
	if err := json.Unmarshal(upserts[0].Body, &docs); err != nil {
		t.Fatalf("文章文档请求体不是合法 JSON: %v", err)
	}
	if len(docs) != int(publishedCount) {
		t.Fatalf("重建文档数 = %d，期望 %d", len(docs), publishedCount)
	}
	found := false
	for _, d := range docs {
		if d.ID == p.ID {
			found = true
		}
	}
	if !found {
		t.Fatalf("重建文档应包含文章 #%d，实际 %+v", p.ID, docs)
	}

	flash := decodeFlash(t, flashCookieValue(t, w))
	wantFlash := fmt.Sprintf("搜索索引已重建：文章 %d 篇，问答 0 条", publishedCount)
	if flash.Kind != "success" || !strings.Contains(flash.Message, wantFlash) {
		t.Fatalf("重建成功提示 = %+v，期望 kind=success 且含 %q", flash, wantFlash)
	}
}

// TestMeiliReindexButtonReportsConfigErrors 验证重建按钮在配置缺失/地址非法/未启用时
// 给出错误提示，且非法地址不会被保存。
func TestMeiliReindexButtonReportsConfigErrors(t *testing.T) {
	a := moderationTestApp(t)
	_, adminToken := newNotifyUser(t, a, RoleAdmin)

	w := postAs(t, a, "/admin/settings/reindex-search", adminToken, url.Values{
		"search_engine": {SearchEngineMeili},
	})
	if w.Code != http.StatusFound {
		t.Fatalf("重建索引按钮应 302，实际 %d", w.Code)
	}
	flash := decodeFlash(t, flashCookieValue(t, w))
	if flash.Kind != "error" || !strings.Contains(flash.Message, "尚未配置") {
		t.Fatalf("未填地址时提示 = %+v，期望 error 且说明尚未配置", flash)
	}
	if got := a.setting("search_engine", ""); got != SearchEngineMeili {
		t.Fatalf("搜索配置应先保存，search_engine = %q", got)
	}

	w = postAs(t, a, "/admin/settings/reindex-search", adminToken, url.Values{
		"search_engine": {SearchEngineMeili},
		"meili_url":     {"ftp://bad.example"},
	})
	flash = decodeFlash(t, flashCookieValue(t, w))
	if flash.Kind != "error" || !strings.Contains(flash.Message, "http://") {
		t.Fatalf("非法地址时提示 = %+v，期望 error 且说明地址格式", flash)
	}
	if got := a.setting("meili_url", ""); got != "" {
		t.Fatalf("非法地址不应保存，实际 meili_url = %q", got)
	}

	w = postAs(t, a, "/admin/settings/reindex-search", adminToken, url.Values{
		"search_engine": {SearchEngineBuiltin},
	})
	flash = decodeFlash(t, flashCookieValue(t, w))
	if flash.Kind != "error" || !strings.Contains(flash.Message, "未启用") {
		t.Fatalf("内置搜索时提示 = %+v，期望 error 且说明未启用", flash)
	}
	if got := a.setting("search_engine", ""); got != SearchEngineBuiltin {
		t.Fatalf("search_engine = %q，期望 builtin", got)
	}
}

// TestMeiliSearchFallsBackToBuiltinOnFailure 验证 Meilisearch 返回 500、未配置地址、
// 服务不可达时，文章搜索与问答搜索都自动回退到内置搜索，页面仍 200 且有结果。
func TestMeiliSearchFallsBackToBuiltinOnFailure(t *testing.T) {
	a := moderationTestApp(t)
	fake := newFakeMeili(t)
	saveMeiliTestSettings(t, a, fake)

	p := newPublishedPost(t, a, "meili-fallback", "回退搜索测试文章", "正文包含 fallbacktoken 用于验证内置搜索回退。")
	var admin User
	if err := a.db.Where("username = ?", "admin").First(&admin).Error; err != nil {
		t.Fatalf("读取管理员失败: %v", err)
	}
	q := Question{
		Title:          "回退问答测试",
		Content:        "问答正文包含 fallbackqtoken 用于验证回退。",
		AuthorID:       admin.ID,
		Status:         StatusOpen,
		LastActivityAt: time.Now(),
	}
	if err := a.db.Create(&q).Error; err != nil {
		t.Fatalf("创建问题失败: %v", err)
	}

	// 非 200：假服务返回 500。
	fake.setFail(http.StatusInternalServerError)
	w := serveTestRequest(a.router, "/search?q=fallbacktoken", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("Meilisearch 500 时文章搜索页应 200，实际 %d：%s", w.Code, truncateRunes(w.Body.String(), 300))
	}
	if !strings.Contains(w.Body.String(), p.Title) {
		t.Fatalf("应回退到内置搜索并命中文章 %q", p.Title)
	}
	if got := fake.find(http.MethodPost, "/indexes/demo_posts/search"); len(got) != 1 {
		t.Fatalf("应尝试 Meilisearch 文章搜索 1 次，实际 %d", len(got))
	}

	w = serveTestRequest(a.router, "/community?q=fallbackqtoken", nil)
	if w.Code != http.StatusOK {
		t.Fatalf("Meilisearch 500 时问答搜索页应 200，实际 %d：%s", w.Code, truncateRunes(w.Body.String(), 300))
	}
	if !strings.Contains(w.Body.String(), q.Title) {
		t.Fatalf("应回退到内置搜索并命中问题 %q", q.Title)
	}
	if got := fake.find(http.MethodPost, "/indexes/demo_questions/search"); len(got) != 1 {
		t.Fatalf("应尝试 Meilisearch 问答搜索 1 次，实际 %d", len(got))
	}

	// 已启用但未配置地址：不发起 Meilisearch 请求，直接走内置搜索。
	if err := a.saveSettings(map[string]string{"meili_url": ""}); err != nil {
		t.Fatalf("清空地址失败: %v", err)
	}
	fake.resetCalls()
	w = serveTestRequest(a.router, "/search?q=fallbacktoken", nil)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), p.Title) {
		t.Fatalf("未配置地址时应回退内置搜索并命中文章，状态 %d", w.Code)
	}
	if got := fake.find(http.MethodPost, "/indexes/demo_posts/search"); len(got) != 0 {
		t.Fatalf("未配置地址不应发起 Meilisearch 请求，实际 %d", len(got))
	}

	// 服务不可达：指向一个已经关闭的 httptest 服务。
	closed := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	closed.Close()
	if err := a.saveSettings(map[string]string{"meili_url": closed.URL}); err != nil {
		t.Fatalf("写入不可达地址失败: %v", err)
	}
	w = serveTestRequest(a.router, "/search?q=fallbacktoken", nil)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), p.Title) {
		t.Fatalf("Meilisearch 不可达时应回退内置搜索并命中文章，状态 %d", w.Code)
	}
}

// TestAdminSettingsSaveMeiliFields 验证设置页保存搜索字段：URL 归一、前缀归一、密钥
// 保存与留空不覆盖、非法 URL 整单拒绝、非法引擎回落 builtin、启用但未填地址给出提示。
func TestAdminSettingsSaveMeiliFields(t *testing.T) {
	a := moderationTestApp(t)
	fake := newFakeMeili(t)
	_, adminToken := newNotifyUser(t, a, RoleAdmin)

	form := func(overrides url.Values) url.Values {
		v := url.Values{
			"site_title":         {"Meili 设置测试"},
			"search_engine":      {SearchEngineMeili},
			"meili_url":          {fake.URL() + "/"},
			"meili_api_key":      {"secret-key-1"},
			"meili_index_prefix": {"demo prefix!"},
		}
		for k, vs := range overrides {
			v[k] = vs
		}
		return v
	}

	w := postAs(t, a, "/admin/settings", adminToken, form(nil))
	if w.Code != http.StatusFound {
		t.Fatalf("保存设置应 302，实际 %d：%s", w.Code, truncateRunes(w.Body.String(), 300))
	}
	if loc := w.Header().Get("Location"); loc != "/admin/settings" {
		t.Fatalf("重定向地址 = %q", loc)
	}
	if got := a.setting("search_engine", ""); got != SearchEngineMeili {
		t.Fatalf("search_engine = %q", got)
	}
	if got := a.setting("meili_url", ""); got != fake.URL() {
		t.Fatalf("meili_url = %q，期望去掉尾部斜杠后的 %q", got, fake.URL())
	}
	if got := a.setting("meili_api_key", ""); got != "secret-key-1" {
		t.Fatalf("meili_api_key = %q", got)
	}
	if got := a.setting("meili_index_prefix", ""); got != "demoprefix" {
		t.Fatalf("meili_index_prefix = %q，期望归一为 demoprefix", got)
	}
	if a.searchEngine() != SearchEngineMeili {
		t.Fatalf("保存后设置缓存应失效，searchEngine = %q", a.searchEngine())
	}
	if f := decodeFlash(t, flashCookieValue(t, w)); f.Kind != "success" {
		t.Fatalf("保存成功提示 = %+v，期望 kind=success", f)
	}

	// 密钥留空（浏览器回显空密码框）不覆盖已保存密钥。
	w = postAs(t, a, "/admin/settings", adminToken, form(url.Values{
		"meili_api_key":      {""},
		"meili_index_prefix": {"demo"},
	}))
	if w.Code != http.StatusFound {
		t.Fatalf("保存设置应 302，实际 %d", w.Code)
	}
	if got := a.setting("meili_api_key", ""); got != "secret-key-1" {
		t.Fatalf("密钥留空不应覆盖，实际 %q", got)
	}
	if got := a.setting("meili_index_prefix", ""); got != "demo" {
		t.Fatalf("meili_index_prefix = %q", got)
	}

	// 掩码占位值（********）同样不应覆盖已保存密钥。
	w = postAs(t, a, "/admin/settings", adminToken, form(url.Values{"meili_api_key": {"********"}}))
	if w.Code != http.StatusFound {
		t.Fatalf("保存设置应 302，实际 %d", w.Code)
	}
	if got := a.setting("meili_api_key", ""); got != "secret-key-1" {
		t.Fatalf("掩码占位值不应覆盖密钥，实际 %q", got)
	}

	// 非法 URL：整单拒绝，不保存任何字段（包括 site_title 与引擎）。
	w = postAs(t, a, "/admin/settings", adminToken, url.Values{
		"site_title":    {"不应保存的标题"},
		"search_engine": {SearchEngineBuiltin},
		"meili_url":     {"ftp://bad.example"},
	})
	if w.Code != http.StatusFound {
		t.Fatalf("非法地址保存应 302，实际 %d", w.Code)
	}
	if got := a.setting("meili_url", ""); got != fake.URL() {
		t.Fatalf("非法地址不应保存，实际 meili_url = %q", got)
	}
	if got := a.setting("site_title", ""); got != "Meili 设置测试" {
		t.Fatalf("非法地址应整单拒绝，site_title 被改成 %q", got)
	}
	if got := a.setting("search_engine", ""); got != SearchEngineMeili {
		t.Fatalf("非法地址应整单拒绝，search_engine 被改成 %q", got)
	}
	if f := decodeFlash(t, flashCookieValue(t, w)); f.Kind != "error" || !strings.Contains(f.Message, "http://") {
		t.Fatalf("非法地址提示 = %+v，期望 error 且说明地址格式", f)
	}

	// 非法引擎枚举：归一为 builtin 后正常保存。
	w = postAs(t, a, "/admin/settings", adminToken, form(url.Values{"search_engine": {"oracle"}}))
	if w.Code != http.StatusFound {
		t.Fatalf("保存设置应 302，实际 %d", w.Code)
	}
	if got := a.setting("search_engine", ""); got != SearchEngineBuiltin {
		t.Fatalf("非法 search_engine 应回落 builtin，实际 %q", got)
	}

	// 启用 Meilisearch 但未填地址：配置会保存，同时给出回退提示。
	w = postAs(t, a, "/admin/settings", adminToken, form(url.Values{
		"meili_url":  {""},
		"site_title": {"Meili 设置测试"},
	}))
	if w.Code != http.StatusFound {
		t.Fatalf("保存设置应 302，实际 %d", w.Code)
	}
	if got := a.setting("search_engine", ""); got != SearchEngineMeili {
		t.Fatalf("search_engine = %q，期望 meilisearch", got)
	}
	if got := a.setting("meili_url", ""); got != "" {
		t.Fatalf("meili_url = %q，期望留空", got)
	}
	if f := decodeFlash(t, flashCookieValue(t, w)); f.Kind != "error" || !strings.Contains(f.Message, "尚未填写") {
		t.Fatalf("启用但未填地址提示 = %+v，期望 error 且说明尚未填写", f)
	}
}

// TestMeiliURLAndPrefixValidation 覆盖地址校验与前缀归一的边界值。
func TestMeiliURLAndPrefixValidation(t *testing.T) {
	urls := []struct {
		in string
		ok bool
	}{
		{"", true},
		{"http://127.0.0.1:7700", true},
		{"https://search.example.com/prefix", true},
		{"ftp://search.example.com", false},
		{"search.example.com:7700", false},
		{"http://", false},
		{"http://search.example.com?x=1", false},
		{"http://search.example.com/#frag", false},
	}
	for _, c := range urls {
		err := validateMeiliURL(c.in)
		if (err == nil) != c.ok {
			t.Errorf("validateMeiliURL(%q) err = %v，期望 ok=%v", c.in, err, c.ok)
		}
	}

	prefixes := []struct {
		in, want string
	}{
		{"", "gocms"},
		{"   ", "gocms"},
		{"gocms", "gocms"},
		{"demo", "demo"},
		{"demo prefix!", "demoprefix"},
		{"__ops-1__", "ops-1"},
		{"中文", "gocms"},
		{strings.Repeat("a", 60), strings.Repeat("a", 40)},
	}
	for _, c := range prefixes {
		if got := normalizeMeiliPrefix(c.in); got != c.want {
			t.Errorf("normalizeMeiliPrefix(%q) = %q，期望 %q", c.in, got, c.want)
		}
	}
}
