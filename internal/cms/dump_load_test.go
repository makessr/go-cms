package cms

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"gorm.io/gorm"
)

// newDumpTestApp 建一个独立的 SQLite 应用：与 New 一样走连接、迁移、种子，
// 但不需要模板与路由，适合在测试里同时持有源库和目标库。
func newDumpTestApp(t *testing.T, tag string) *App {
	t.Helper()
	dir := filepath.Join(t.TempDir(), tag)
	if err := os.MkdirAll(filepath.Join(dir, "uploads"), 0o755); err != nil {
		t.Fatalf("创建测试目录失败: %v", err)
	}
	a := &App{
		cfg: Config{
			DataDir:   dir,
			UploadDir: filepath.Join(dir, "uploads"),
			SeedUser:  "admin",
			SeedPass:  "admin123",
			SeedEmail: "admin@example.com",
		},
		md:      newMarkdown(),
		limiter: newLoginLimiter(6, time.Minute),
		cache:   newCacheStore(),
	}
	if err := a.connectDatabase(DriverSQLite, filepath.Join(dir, "cms.db"), 0); err != nil {
		t.Fatalf("连接测试库失败: %v", err)
	}
	t.Cleanup(func() {
		if sqlDB, err := a.db.DB(); err == nil {
			_ = sqlDB.Close()
		}
	})
	return a
}

// dumpFixture 记录造数的关键字段，供导入后逐项比对。
type dumpFixture struct {
	adminID          uint
	extraUserID      uint
	parentCatID      uint
	childCatID       uint
	lateParentCatID  uint
	movingChildCatID uint
	tagIDs           []uint
	postID           uint
	commentID        uint
	product1ID       uint
	orderID          uint
	orderItemIDs     []uint
	questionID       uint
	answerID         uint
	emailUnsubID     uint
	publishedAt      time.Time
	paidAt           time.Time
	verifyExpires    time.Time
	adminPassHash    string
	extraPassHash    string
	twoFactorToken   string
}

// createDumpFixture 在源库里写入一组带外键关联和典型字段的数据。
func createDumpFixture(t *testing.T, a *App) dumpFixture {
	t.Helper()
	var fx dumpFixture

	var admin User
	if err := a.db.Where("username = ?", "admin").First(&admin).Error; err != nil {
		t.Fatalf("找不到种子管理员: %v", err)
	}
	fx.adminID = admin.ID
	fx.adminPassHash = admin.PasswordHash

	fx.publishedAt = time.Date(2024, 5, 6, 7, 8, 9, 123456789, time.UTC)
	fx.paidAt = time.Date(2024, 6, 7, 8, 9, 10, 987654321, time.UTC)
	fx.verifyExpires = time.Date(2024, 7, 8, 9, 10, 11, 0, time.UTC)
	fx.twoFactorToken = "JBSWY3DPEHPK3PXP"

	// 第二个用户：带两步验证、备用邮箱等 json:"-" 字段，验证敏感列不丢。
	extra := User{
		Username:              "migrator",
		Email:                 "migrator@example.com",
		PasswordHash:          "hash-migrator-2fa",
		DisplayName:           "迁移用户",
		Role:                  RoleAuthor,
		Avatar:                "/uploads/avatar.png",
		Bio:                   "用于 dump/load 测试",
		TwoFactorSecret:       fx.twoFactorToken,
		TwoFactorEnabled:      true,
		RecoveryEmail:         "backup@example.com",
		RecoveryEmailVerified: true,
		VerifyCodeHash:        "verify-hash",
		VerifyCodeExpiresAt:   &fx.verifyExpires,
	}
	if err := a.db.Create(&extra).Error; err != nil {
		t.Fatalf("创建测试用户失败: %v", err)
	}
	fx.extraUserID = extra.ID
	fx.extraPassHash = extra.PasswordHash

	// 两级分类，覆盖自引用外键。
	parent := Category{Name: "迁移分类", Slug: "migrate-cat", Description: "父分类"}
	if err := a.db.Create(&parent).Error; err != nil {
		t.Fatalf("创建父分类失败: %v", err)
	}
	fx.parentCatID = parent.ID
	child := Category{Name: "迁移子分类", Slug: "migrate-child-cat", ParentID: &parent.ID}
	if err := a.db.Create(&child).Error; err != nil {
		t.Fatalf("创建子分类失败: %v", err)
	}
	fx.childCatID = child.ID

	// 制造“先建子分类、后把父级改成更晚创建的分类”的数据：按 id 排序会把
	// 子行排到父行前面，dump 需要按外键依赖重排（MySQL 逐行检查外键）。
	moving := Category{Name: "迁移移动子分类", Slug: "migrate-moving-child"}
	if err := a.db.Create(&moving).Error; err != nil {
		t.Fatalf("创建待移动分类失败: %v", err)
	}
	lateParent := Category{Name: "迁移后建父分类", Slug: "migrate-late-parent"}
	if err := a.db.Create(&lateParent).Error; err != nil {
		t.Fatalf("创建后建父分类失败: %v", err)
	}
	if err := a.db.Model(&moving).Update("parent_id", lateParent.ID).Error; err != nil {
		t.Fatalf("调整分类父级失败: %v", err)
	}
	if moving.ID >= lateParent.ID {
		t.Fatalf("测试前置条件不成立：待移动分类 id=%d 应小于后建父分类 id=%d", moving.ID, lateParent.ID)
	}
	fx.movingChildCatID = moving.ID
	fx.lateParentCatID = lateParent.ID

	tags := []Tag{{Name: "迁移标签A", Slug: "migrate-tag-a"}, {Name: "迁移标签B", Slug: "migrate-tag-b"}}
	if err := a.db.Create(&tags).Error; err != nil {
		t.Fatalf("创建标签失败: %v", err)
	}
	fx.tagIDs = []uint{tags[0].ID, tags[1].ID}

	post := Post{
		Title:         "迁移测试文章",
		Slug:          "migrate-post",
		Content:       "# 标题\n\n正文内容，含 `代码` 与标点。\n",
		Format:        FormatMarkdown,
		Excerpt:       "摘要",
		Type:          TypePost,
		Status:        StatusPublish,
		AuthorID:      admin.ID,
		CategoryID:    &child.ID,
		FeaturedImage: "/uploads/cover.png",
		CommentStatus: "open",
		NoIndex:       true,
		Views:         4321,
		PublishedAt:   &fx.publishedAt,
	}
	if err := a.db.Create(&post).Error; err != nil {
		t.Fatalf("创建文章失败: %v", err)
	}
	fx.postID = post.ID
	if err := a.db.Model(&post).Association("Tags").Replace(tags); err != nil {
		t.Fatalf("关联文章标签失败: %v", err)
	}

	comment := Comment{
		PostID:      post.ID,
		UserID:      &admin.ID,
		AuthorName:  "管理员",
		AuthorEmail: admin.Email,
		Content:     "迁移测试评论",
		Status:      StatusApproved,
	}
	if err := a.db.Create(&comment).Error; err != nil {
		t.Fatalf("创建评论失败: %v", err)
	}
	fx.commentID = comment.ID

	// 社区问题 + 两个论坛标签 + 回答，覆盖 question_tags 连接表。
	forumTags := []ForumTag{{Name: "迁移社区标签A", Slug: "migrate-forum-tag-a"}, {Name: "迁移社区标签B", Slug: "migrate-forum-tag-b"}}
	if err := a.db.Create(&forumTags).Error; err != nil {
		t.Fatalf("创建社区标签失败: %v", err)
	}
	question := Question{
		Title:          "迁移测试问题",
		Content:        "问题正文",
		AuthorID:       admin.ID,
		Status:         "open",
		Views:          88,
		LastActivityAt: fx.publishedAt,
	}
	if err := a.db.Create(&question).Error; err != nil {
		t.Fatalf("创建问题失败: %v", err)
	}
	fx.questionID = question.ID
	if err := a.db.Model(&question).Association("Tags").Replace(forumTags); err != nil {
		t.Fatalf("关联社区标签失败: %v", err)
	}
	answer := Answer{QuestionID: question.ID, AuthorID: extra.ID, Content: "回答正文", Accepted: true, Status: StatusApproved}
	if err := a.db.Create(&answer).Error; err != nil {
		t.Fatalf("创建回答失败: %v", err)
	}
	fx.answerID = answer.ID

	// 商品、订单与订单明细，覆盖金额/布尔/时间字段。
	products := []Product{
		{
			Title: "迁移商品一", Slug: "migrate-product-1", Summary: "摘要",
			Description: "商品详情", Format: FormatMarkdown, Price: 9900,
			Cover: "/uploads/p1.png", Kind: ProductPhysical, Stock: 7,
			Status: ProductPublish, SortOrder: 3,
		},
		{
			Title: "迁移商品二", Slug: "migrate-product-2", Price: 500,
			Kind: ProductVirtual, Stock: -1, Status: ProductPublish,
		},
	}
	if err := a.db.Create(&products).Error; err != nil {
		t.Fatalf("创建商品失败: %v", err)
	}
	product1, product2 := products[0], products[1]
	fx.product1ID = product1.ID

	order := Order{
		OrderNo:     "MIG-1001",
		ProductID:   product1.ID,
		UserID:      admin.ID,
		Title:       product1.Title,
		UnitPrice:   9900,
		Quantity:    2,
		Total:       19300,
		ShippingFee: 500,
		CouponCode:  "MIG10",
		Discount:    1000,
		Contact:     "张三",
		Phone:       "13800000000",
		Address:     "测试地址 1 号",
		Note:        "加急",
		Status:      OrderPaid,
		AdminNote:   "已确认",
		Carrier:     "顺丰",
		TrackingNo:  "SF123456789",
		ShippedAt:   &fx.paidAt,
		Provider:    "hupijiao",
		PayChannel:  "alipay",
		TradeNo:     "TRADE-8899",
		PaidAt:      &fx.paidAt,
		// 布尔与金额类字段：导入后必须一致。
		StockRestored: true,
	}
	if err := a.db.Create(&order).Error; err != nil {
		t.Fatalf("创建订单失败: %v", err)
	}
	fx.orderID = order.ID
	items := []OrderItem{
		{OrderID: order.ID, ProductID: product1.ID, Title: product1.Title, UnitPrice: 9900, Quantity: 2, Subtotal: 19800},
		{OrderID: order.ID, ProductID: product2.ID, Title: product2.Title, UnitPrice: 500, Quantity: 1, Subtotal: 500},
	}
	if err := a.db.Create(&items).Error; err != nil {
		t.Fatalf("创建订单明细失败: %v", err)
	}
	for _, it := range items {
		fx.orderItemIDs = append(fx.orderItemIDs, it.ID)
	}

	cart := CartItem{UserID: admin.ID, ProductID: product1.ID, Quantity: 1}
	if err := a.db.Create(&cart).Error; err != nil {
		t.Fatalf("创建购物车条目失败: %v", err)
	}
	coupon := Coupon{Code: "MIG10", Kind: "amount", Value: 1000, Enabled: true}
	if err := a.db.Create(&coupon).Error; err != nil {
		t.Fatalf("创建优惠券失败: %v", err)
	}

	unsub := EmailUnsubscribe{UserID: extra.ID, Reason: "too_many", Detail: "邮件太多"}
	if err := a.db.Create(&unsub).Error; err != nil {
		t.Fatalf("创建退订记录失败: %v", err)
	}
	fx.emailUnsubID = unsub.ID

	login := LoginLog{UserID: extra.ID, Username: extra.Username, IP: "127.0.0.1", Method: "password", Success: false, Reason: "bad_code", CreatedAt: fx.publishedAt}
	if err := a.db.Create(&login).Error; err != nil {
		t.Fatalf("创建登录日志失败: %v", err)
	}

	revision := PostRevision{PostID: post.ID, Title: "旧标题", Content: "旧内容", Format: FormatMarkdown, Status: StatusDraft, EditorID: admin.ID, Note: "自动保存"}
	if err := a.db.Create(&revision).Error; err != nil {
		t.Fatalf("创建历史版本失败: %v", err)
	}
	draft := AutosaveDraft{PostID: post.ID, Title: "草稿标题", Content: "草稿内容", Format: FormatMarkdown}
	if err := a.db.Create(&draft).Error; err != nil {
		t.Fatalf("创建自动保存草稿失败: %v", err)
	}

	return fx
}

// dumpToBytes 把应用所在的库导出到内存。
func dumpToBytes(t *testing.T, a *App) []byte {
	t.Helper()
	var buf bytes.Buffer
	counts, err := DumpData(a.db, &buf)
	if err != nil {
		t.Fatalf("DumpData 失败: %v", err)
	}
	if len(counts) != len(dumpTableSpecs) {
		t.Fatalf("导出表数量 = %d, want %d", len(counts), len(dumpTableSpecs))
	}
	return buf.Bytes()
}

// countAllTables 统计清单里每张表的行数。
func countAllTables(t *testing.T, db *gorm.DB) map[string]int64 {
	t.Helper()
	out := make(map[string]int64, len(dumpTableSpecs))
	for _, spec := range dumpTableSpecs {
		var n int64
		if err := db.Model(spec.model).Count(&n).Error; err != nil {
			t.Fatalf("统计表 %s 失败: %v", spec.table, err)
		}
		out[spec.table] = n
	}
	return out
}

// parsedDump 是测试里解析出来的 dump 文件。
type parsedDump struct {
	Format        string `json:"format"`
	FormatVersion int    `json:"format_version"`
	SchemaVersion int    `json:"schema_version"`
	CreatedAt     string `json:"created_at"`
	Tables        []struct {
		Model string                       `json:"model"`
		Rows  []map[string]json.RawMessage `json:"rows"`
	} `json:"tables"`
}

func parseDump(t *testing.T, raw []byte) parsedDump {
	t.Helper()
	var doc parsedDump
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatalf("dump 不是合法 JSON: %v", err)
	}
	return doc
}

// TestDumpLoadRoundTrip 覆盖完整链路：导出 → 非空目标拒绝 → --force 导入 → 逐项比对。
func TestDumpLoadRoundTrip(t *testing.T) {
	src := newDumpTestApp(t, "src")
	fx := createDumpFixture(t, src)
	srcCounts := countAllTables(t, src.db)
	raw := dumpToBytes(t, src)

	doc := parseDump(t, raw)
	if doc.Format != DumpFormat || doc.FormatVersion != DumpFormatVersion || doc.SchemaVersion != SchemaVersion {
		t.Fatalf("dump 头不对: %+v", doc)
	}
	if _, err := time.Parse(time.RFC3339, doc.CreatedAt); err != nil {
		t.Fatalf("created_at 不是 RFC3339: %q, %v", doc.CreatedAt, err)
	}
	if len(doc.Tables) != len(dumpTableSpecs) {
		t.Fatalf("dump 表数量 = %d, want %d", len(doc.Tables), len(dumpTableSpecs))
	}
	// 表顺序必须父表在前：products 在 orders 前，orders 在 order_items 前。
	order := make(map[string]int, len(doc.Tables))
	for i, table := range doc.Tables {
		order[table.Model] = i
	}
	for _, pair := range [][2]string{
		{"users", "posts"}, {"posts", "post_tags"}, {"tags", "post_tags"},
		{"categories", "posts"}, {"products", "orders"}, {"orders", "order_items"},
		{"questions", "answers"}, {"forum_tags", "question_tags"},
		{"settings", "schema_migrations"},
	} {
		if order[pair[0]] > order[pair[1]] {
			t.Fatalf("表顺序错误：%s 应在 %s 之前", pair[0], pair[1])
		}
	}
	// 自引用分类：先建的子分类把父级改成后创建的分类后，按 id 排序会出现子行在前；
	// 导出时必须把父行提前，否则 MySQL 逐行外键检查会拒绝导入。
	catRows := doc.Tables[order["categories"]].Rows
	catRowIndex := func(id uint) int {
		for i, row := range catRows {
			var rowID uint
			if err := json.Unmarshal(row["id"], &rowID); err != nil {
				t.Fatalf("解析分类 id 失败: %v", err)
			}
			if rowID == id {
				return i
			}
		}
		return -1
	}
	lateIdx, movingIdx := catRowIndex(fx.lateParentCatID), catRowIndex(fx.movingChildCatID)
	if lateIdx < 0 || movingIdx < 0 {
		t.Fatalf("dump 里找不到分类行：父行=%d 子行=%d", lateIdx, movingIdx)
	}
	if lateIdx > movingIdx {
		t.Fatalf("自引用分类应父行在前：父行下标 %d，子行下标 %d", lateIdx, movingIdx)
	}

	// 敏感列（json:"-"）必须落进 dump 文件。
	dumpHasSensitiveColumns(t, doc)

	// 同一库两次 dump 除 created_at 外完全一致。
	raw2 := dumpToBytes(t, src)
	var m1, m2 map[string]json.RawMessage
	if err := json.Unmarshal(raw, &m1); err != nil {
		t.Fatalf("解析 dump 失败: %v", err)
	}
	if err := json.Unmarshal(raw2, &m2); err != nil {
		t.Fatalf("解析 dump 失败: %v", err)
	}
	delete(m1, "created_at")
	delete(m2, "created_at")
	if !bytes.Equal(m1["tables"], m2["tables"]) {
		t.Fatal("同一库两次 dump 的 tables 不一致，dump 不可重放")
	}
	if string(m1["format"]) != string(m2["format"]) || string(m1["schema_version"]) != string(m2["schema_version"]) {
		t.Fatal("两次 dump 的格式/结构版本不一致")
	}

	// 目标库 New 后会写入种子数据，属于“非空库”，无 --force 必须拒绝。
	dst := newDumpTestApp(t, "dst")
	dstBefore := countAllTables(t, dst.db)
	if dstBefore["users"] == 0 || dstBefore["settings"] == 0 {
		t.Fatalf("目标库应当已有种子数据: %+v", dstBefore)
	}
	if _, err := LoadData(dst.db, bytes.NewReader(raw), false); !errors.Is(err, ErrDBNotEmpty) {
		t.Fatalf("非空目标应返回 ErrDBNotEmpty，got %v", err)
	}
	if after := countAllTables(t, dst.db); after["users"] != dstBefore["users"] || after["posts"] != dstBefore["posts"] {
		t.Fatal("被拒绝的导入不应修改目标库")
	}

	counts, err := LoadData(dst.db, bytes.NewReader(raw), true)
	if err != nil {
		t.Fatalf("--force 导入失败: %v", err)
	}
	if len(counts) != len(dumpTableSpecs) {
		t.Fatalf("导入表数量 = %d, want %d", len(counts), len(dumpTableSpecs))
	}
	for table, want := range srcCounts {
		if got := int64(counts[table]); got != want {
			t.Fatalf("表 %s 导入行数 = %d, want %d", table, got, want)
		}
	}
	if after := countAllTables(t, dst.db); !sameCounts(after, srcCounts) {
		t.Fatalf("导入后目标库行数不一致:\n got=%v\nwant=%v", after, srcCounts)
	}

	// 外键与关联：文章的分类/标签、订单的明细/商品/用户都必须保留。
	var gotPost Post
	if err := dst.db.Preload("Tags").Preload("Category").Where("slug = ?", "migrate-post").First(&gotPost).Error; err != nil {
		t.Fatalf("目标库找不到迁移文章: %v", err)
	}
	if gotPost.ID != fx.postID || gotPost.Title != "迁移测试文章" || gotPost.AuthorID != fx.adminID {
		t.Fatalf("文章主键/标题/作者不一致: %+v", gotPost)
	}
	if gotPost.CategoryID == nil || *gotPost.CategoryID != fx.childCatID || gotPost.Category == nil || gotPost.Category.ParentID == nil || *gotPost.Category.ParentID != fx.parentCatID {
		t.Fatalf("文章分类外键不一致: %+v", gotPost)
	}
	if !gotPost.NoIndex || gotPost.Views != 4321 || gotPost.Format != FormatMarkdown || gotPost.Status != StatusPublish {
		t.Fatalf("文章布尔/数值字段不一致: no_index=%v views=%d format=%q status=%q", gotPost.NoIndex, gotPost.Views, gotPost.Format, gotPost.Status)
	}
	if gotPost.PublishedAt == nil || !gotPost.PublishedAt.Equal(fx.publishedAt) {
		t.Fatalf("发布时间不一致: %v, want %v", gotPost.PublishedAt, fx.publishedAt)
	}
	if len(gotPost.Tags) != 2 {
		t.Fatalf("文章标签数 = %d, want 2", len(gotPost.Tags))
	}
	tagSlugs := map[string]bool{}
	for _, tg := range gotPost.Tags {
		tagSlugs[tg.Slug] = true
	}
	if !tagSlugs["migrate-tag-a"] || !tagSlugs["migrate-tag-b"] {
		t.Fatalf("文章标签外键丢失: %+v", tagSlugs)
	}

	var gotOrder Order
	if err := dst.db.Preload("Items").Preload("Product").Preload("User").Where("order_no = ?", "MIG-1001").First(&gotOrder).Error; err != nil {
		t.Fatalf("目标库找不到迁移订单: %v", err)
	}
	if gotOrder.ID != fx.orderID || gotOrder.ProductID != fx.product1ID || gotOrder.UserID != fx.adminID {
		t.Fatalf("订单主键/外键不一致: %+v", gotOrder)
	}
	if gotOrder.Total != 19300 || gotOrder.ShippingFee != 500 || gotOrder.Discount != 1000 || gotOrder.UnitPrice != 9900 || gotOrder.Quantity != 2 {
		t.Fatalf("订单金额字段不一致: total=%d ship=%d discount=%d unit=%d qty=%d",
			gotOrder.Total, gotOrder.ShippingFee, gotOrder.Discount, gotOrder.UnitPrice, gotOrder.Quantity)
	}
	if !gotOrder.StockRestored || gotOrder.Status != OrderPaid || gotOrder.Carrier != "顺丰" {
		t.Fatalf("订单布尔/状态字段不一致: stock_restored=%v status=%q carrier=%q", gotOrder.StockRestored, gotOrder.Status, gotOrder.Carrier)
	}
	if gotOrder.PaidAt == nil || !gotOrder.PaidAt.Equal(fx.paidAt) {
		t.Fatalf("支付时间不一致: %v, want %v", gotOrder.PaidAt, fx.paidAt)
	}
	if len(gotOrder.Items) != len(fx.orderItemIDs) {
		t.Fatalf("订单明细数 = %d, want %d", len(gotOrder.Items), len(fx.orderItemIDs))
	}
	var itemSum int64
	for _, it := range gotOrder.Items {
		if it.OrderID != gotOrder.ID {
			t.Fatalf("订单明细外键不一致: %+v", it)
		}
		itemSum += it.Subtotal
	}
	if itemSum != 19800+500 {
		t.Fatalf("订单明细金额之和 = %d, want %d", itemSum, 19800+500)
	}

	// 评论、退订记录的外键也要保留。
	var gotComment Comment
	if err := dst.db.Where("post_id = ? AND content = ?", fx.postID, "迁移测试评论").First(&gotComment).Error; err != nil {
		t.Fatalf("目标库找不到评论: %v", err)
	}
	if gotComment.ID != fx.commentID || gotComment.UserID == nil || *gotComment.UserID != fx.adminID {
		t.Fatalf("评论外键不一致: %+v", gotComment)
	}

	var gotUnsub EmailUnsubscribe
	if err := dst.db.Where("user_id = ?", fx.extraUserID).First(&gotUnsub).Error; err != nil {
		t.Fatalf("目标库找不到退订记录: %v", err)
	}
	if gotUnsub.ID != fx.emailUnsubID || gotUnsub.Reason != "too_many" || gotUnsub.Detail != "邮件太多" {
		t.Fatalf("退订记录不一致: %+v", gotUnsub)
	}

	// 自引用分类的父级关系在导入后也必须正确。
	var gotMoving Category
	if err := dst.db.Where("slug = ?", "migrate-moving-child").First(&gotMoving).Error; err != nil {
		t.Fatalf("目标库找不到被移动的分类: %v", err)
	}
	if gotMoving.ID != fx.movingChildCatID || gotMoving.ParentID == nil || *gotMoving.ParentID != fx.lateParentCatID {
		t.Fatalf("自引用分类父级不一致: %+v", gotMoving)
	}

	// json:"-" 的敏感字段：密码哈希、TOTP 密钥、备用邮箱、验证码过期时间。
	var gotUser User
	if err := dst.db.Where("username = ?", "migrator").First(&gotUser).Error; err != nil {
		t.Fatalf("目标库找不到迁移用户: %v", err)
	}
	if gotUser.ID != fx.extraUserID || gotUser.PasswordHash != fx.extraPassHash || gotUser.PasswordHash != "hash-migrator-2fa" {
		t.Fatalf("用户主键/密码哈希不一致: id=%d hash=%q", gotUser.ID, gotUser.PasswordHash)
	}
	if gotUser.TwoFactorSecret != fx.twoFactorToken || !gotUser.TwoFactorEnabled {
		t.Fatalf("两步验证字段丢失: secret=%q enabled=%v", gotUser.TwoFactorSecret, gotUser.TwoFactorEnabled)
	}
	if gotUser.RecoveryEmail != "backup@example.com" || !gotUser.RecoveryEmailVerified {
		t.Fatalf("备用邮箱字段丢失: %q / %v", gotUser.RecoveryEmail, gotUser.RecoveryEmailVerified)
	}
	if gotUser.VerifyCodeExpiresAt == nil || !gotUser.VerifyCodeExpiresAt.Equal(fx.verifyExpires) {
		t.Fatalf("验证码过期时间不一致: %v, want %v", gotUser.VerifyCodeExpiresAt, fx.verifyExpires)
	}

	// 社区问题通过连接表恢复出两个标签。
	var gotQuestion Question
	if err := dst.db.Preload("Tags").Where("title = ?", "迁移测试问题").First(&gotQuestion).Error; err != nil {
		t.Fatalf("目标库找不到问题: %v", err)
	}
	if gotQuestion.ID != fx.questionID || len(gotQuestion.Tags) != 2 {
		t.Fatalf("问题/社区标签不一致: id=%d tags=%d", gotQuestion.ID, len(gotQuestion.Tags))
	}
	var gotAnswer Answer
	if err := dst.db.Where("question_id = ?", fx.questionID).First(&gotAnswer).Error; err != nil {
		t.Fatalf("目标库找不到回答: %v", err)
	}
	if gotAnswer.ID != fx.answerID || !gotAnswer.Accepted || gotAnswer.AuthorID != fx.extraUserID {
		t.Fatalf("回答字段不一致: %+v", gotAnswer)
	}

	// settings 里的结构版本随数据带入。
	var versionRow Setting
	if err := dst.db.Where(&Setting{Key: "schema_version"}).First(&versionRow).Error; err != nil {
		t.Fatalf("目标库缺少 schema_version: %v", err)
	}
	if versionRow.Value != strconv.Itoa(SchemaVersion) {
		t.Fatalf("schema_version = %q, want %d", versionRow.Value, SchemaVersion)
	}

	// SQLite 外键完整性检查必须无违规。
	assertNoForeignKeyViolations(t, dst.db, "导入后")

	// 重复导入同一份 dump 应当幂等。
	if _, err := LoadData(dst.db, bytes.NewReader(raw), true); err != nil {
		t.Fatalf("重复导入失败: %v", err)
	}
	if after := countAllTables(t, dst.db); !sameCounts(after, srcCounts) {
		t.Fatalf("重复导入后行数不一致:\n got=%v\nwant=%v", after, srcCounts)
	}
}

// dumpHasSensitiveColumns 检查 json:"-" 的列确实出现在 dump 的行数据里。
func dumpHasSensitiveColumns(t *testing.T, doc parsedDump) {
	t.Helper()
	var usersRows []map[string]json.RawMessage
	for _, table := range doc.Tables {
		if table.Model == "users" {
			usersRows = table.Rows
		}
	}
	if len(usersRows) == 0 {
		t.Fatal("dump 里没有 users 行")
	}
	hasHash, hasSecret := false, false
	for _, row := range usersRows {
		for _, col := range []string{"password_hash", "two_factor_secret", "recovery_email"} {
			if _, ok := row[col]; !ok {
				t.Fatalf("dump 用户行缺少列 %q，json 标签会丢敏感数据", col)
			}
		}
		if raw, ok := row["password_hash"]; ok {
			var s string
			if err := json.Unmarshal(raw, &s); err == nil && s != "" {
				hasHash = true
			}
		}
		if raw, ok := row["two_factor_secret"]; ok {
			var s string
			if err := json.Unmarshal(raw, &s); err == nil && s != "" {
				hasSecret = true
			}
		}
	}
	if !hasHash || !hasSecret {
		t.Fatal("dump 的用户行里密码哈希/两步验证密钥为空")
	}
}

// TestLoadForceOverwrites 验证 --force 会清空目标库里的旧数据。
func TestLoadForceOverwrites(t *testing.T) {
	src := newDumpTestApp(t, "src2")
	createDumpFixture(t, src)
	srcCounts := countAllTables(t, src.db)
	raw := dumpToBytes(t, src)

	dst := newDumpTestApp(t, "dst2")
	if err := dst.db.Create(&Tag{Name: "目标库独有", Slug: "dst-only-tag"}).Error; err != nil {
		t.Fatalf("写入目标库独有数据失败: %v", err)
	}
	before := countAllTables(t, dst.db)
	if _, err := LoadData(dst.db, bytes.NewReader(raw), false); !errors.Is(err, ErrDBNotEmpty) {
		t.Fatalf("非空目标应返回 ErrDBNotEmpty，got %v", err)
	}
	if _, err := LoadData(dst.db, bytes.NewReader(raw), true); err != nil {
		t.Fatalf("--force 导入失败: %v", err)
	}
	var leftover int64
	if err := dst.db.Model(&Tag{}).Where("slug = ?", "dst-only-tag").Count(&leftover).Error; err != nil {
		t.Fatalf("统计目标库独有标签失败: %v", err)
	}
	if leftover != 0 {
		t.Fatal("--force 没清空目标库的旧数据")
	}
	if after := countAllTables(t, dst.db); !sameCounts(after, srcCounts) {
		t.Fatalf("覆盖后行数不一致:\n got=%v\nwant=%v\n前=%v", after, srcCounts, before)
	}
}

// TestLoadRejectsInvalidDump 校验格式、结构版本与损坏文件的处理。
func TestLoadRejectsInvalidDump(t *testing.T) {
	src := newDumpTestApp(t, "src3")
	createDumpFixture(t, src)
	raw := dumpToBytes(t, src)

	dst := newDumpTestApp(t, "dst3")

	current := []byte(fmt.Sprintf(`"schema_version":%d`, SchemaVersion))
	higher := bytes.Replace(raw, current, []byte(fmt.Sprintf(`"schema_version":%d`, SchemaVersion+1)), 1)
	if _, err := LoadData(dst.db, bytes.NewReader(higher), true); err == nil || !strings.Contains(err.Error(), "高于") {
		t.Fatalf("更高结构版本应拒绝并提示升级，got %v", err)
	}

	lower := bytes.Replace(raw, current, []byte(fmt.Sprintf(`"schema_version":%d`, SchemaVersion-1)), 1)
	if _, err := LoadData(dst.db, bytes.NewReader(lower), true); err == nil || !strings.Contains(err.Error(), "低于") || !strings.Contains(err.Error(), "migrate") {
		t.Fatalf("更低结构版本应提示先 migrate，got %v", err)
	}

	badFormat := bytes.Replace(raw, []byte(`"format":"gocms-dump"`), []byte(`"format":"other-dump"`), 1)
	if _, err := LoadData(dst.db, bytes.NewReader(badFormat), true); err == nil || !strings.Contains(err.Error(), "不是 GoCMS dump") {
		t.Fatalf("格式不符应拒绝，got %v", err)
	}

	badVersion := bytes.Replace(raw, []byte(`"format_version":1`), []byte(`"format_version":9`), 1)
	if _, err := LoadData(dst.db, bytes.NewReader(badVersion), true); err == nil || !strings.Contains(err.Error(), "格式版本") {
		t.Fatalf("格式版本不符应拒绝，got %v", err)
	}

	truncated := raw[:len(raw)/2]
	if _, err := LoadData(dst.db, bytes.NewReader(truncated), true); err == nil {
		t.Fatal("截断的 dump 应当报错")
	}

	// 被拒绝的导入不能留下半套数据。
	after := countAllTables(t, dst.db)
	if after["users"] == 0 && after["settings"] == 0 {
		t.Fatal("目标库种子数据不应被失败的导入清空")
	}
}

// TestDumpDetectsMissingTable 验证 dump 前的表清单兜底检查。
func TestDumpDetectsMissingTable(t *testing.T) {
	a := newDumpTestApp(t, "src4")
	if err := a.db.Migrator().DropTable("cart_items"); err != nil {
		t.Fatalf("删除测试表失败: %v", err)
	}
	var buf bytes.Buffer
	_, err := DumpData(a.db, &buf)
	if err == nil || !strings.Contains(err.Error(), "cart_items") {
		t.Fatalf("缺表时应报错并指出表名，got %v", err)
	}
}

// sameCounts 比较两张表的行数快照。
func sameCounts(got, want map[string]int64) bool {
	if len(got) != len(want) {
		return false
	}
	for table, wantN := range want {
		if got[table] != wantN {
			return false
		}
	}
	return true
}

// assertNoForeignKeyViolations 用 SQLite 的 foreign_key_check 校验外键完整性。
func assertNoForeignKeyViolations(t *testing.T, db *gorm.DB, stage string) {
	t.Helper()
	rows, err := db.Raw("PRAGMA foreign_key_check").Rows()
	if err != nil {
		t.Fatalf("%s 执行外键检查失败: %v", stage, err)
	}
	defer rows.Close()
	var violations []string
	for rows.Next() {
		var table, parent string
		var rowid, fkid int64
		if err := rows.Scan(&table, &rowid, &parent, &fkid); err != nil {
			t.Fatalf("%s 读取外键检查结果失败: %v", stage, err)
		}
		violations = append(violations, table+"->"+parent)
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("%s 外键检查失败: %v", stage, err)
	}
	if len(violations) > 0 {
		t.Fatalf("%s 存在外键违规: %v", stage, violations)
	}
}

// TestDumpNormalizesZeroTimePointer 验证未设置的 *time.Time 不会以零日期写入 dump：
// MySQL 严格模式拒绝零日期，换库导入时会失败。
func TestDumpNormalizesZeroTimePointer(t *testing.T) {
	src := newDumpTestApp(t, "zero-time-src")
	zero := time.Time{}
	u := User{
		Username: "zero-time", Email: "zero@example.com", PasswordHash: "hash-zero",
		DisplayName: "零时间用户", Role: RoleAuthor,
		VerifyCodeExpiresAt: &zero, LoginCodeExpiresAt: &zero,
	}
	if err := src.db.Create(&u).Error; err != nil {
		t.Fatalf("创建测试用户失败: %v", err)
	}
	raw := dumpToBytes(t, src)
	if bytes.Contains(raw, []byte("0001-01-01")) {
		t.Fatal("dump 中仍出现零日期，MySQL 严格模式无法导入")
	}
	doc := parseDump(t, raw)
	found := false
	for _, tbl := range doc.Tables {
		if tbl.Model != "users" {
			continue
		}
		for _, row := range tbl.Rows {
			if string(row["username"]) != `"zero-time"` {
				continue
			}
			found = true
			for _, col := range []string{"verify_code_expires_at", "login_code_expires_at"} {
				if string(row[col]) != "null" {
					t.Fatalf("dump 中 %s = %s, want null", col, row[col])
				}
			}
		}
	}
	if !found {
		t.Fatal("dump 中找不到测试用户")
	}

	dst := newDumpTestApp(t, "zero-time-dst")
	if _, err := LoadData(dst.db, bytes.NewReader(raw), true); err != nil {
		t.Fatalf("导入失败: %v", err)
	}
	var got User
	if err := dst.db.Where("username = ?", "zero-time").First(&got).Error; err != nil {
		t.Fatalf("导入后找不到测试用户: %v", err)
	}
	if got.VerifyCodeExpiresAt != nil || got.LoginCodeExpiresAt != nil {
		t.Fatalf("导入后过期时间应为 nil: verify=%v login=%v", got.VerifyCodeExpiresAt, got.LoginCodeExpiresAt)
	}
}
