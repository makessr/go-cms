package cms

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

// 商城侧栏按已付款订单的销量排，待付款订单不算；不足的名额用上架商品补齐，草稿不可见。
func TestHotProductsRankByPaidSales(t *testing.T) {
	a := newTestApp(t)
	u := User{Username: "buyer", DisplayName: "Buyer", Email: "buyer@example.com", Role: RoleMember}
	if err := a.db.Create(&u).Error; err != nil {
		t.Fatalf("创建用户失败: %v", err)
	}

	hot := Product{Title: "热销款", Slug: "hot-one", Price: 1000, Stock: -1, Status: ProductPublish}
	slow := Product{Title: "慢热款", Slug: "slow-two", Price: 2000, Stock: -1, Status: ProductPublish}
	draft := Product{Title: "草稿款", Slug: "draft-three", Price: 3000, Stock: -1, Status: ProductDraft}
	for _, p := range []*Product{&hot, &slow, &draft} {
		if err := a.db.Create(p).Error; err != nil {
			t.Fatalf("创建商品失败: %v", err)
		}
	}

	paid := Order{OrderNo: "T-PAID", ProductID: hot.ID, UserID: u.ID, Status: OrderPaid,
		Items: []OrderItem{{ProductID: hot.ID, Title: hot.Title, UnitPrice: hot.Price, Quantity: 3}}}
	pending := Order{OrderNo: "T-PENDING", ProductID: slow.ID, UserID: u.ID, Status: OrderPending,
		Items: []OrderItem{{ProductID: slow.ID, Title: slow.Title, UnitPrice: slow.Price, Quantity: 9}}}
	for _, o := range []*Order{&paid, &pending} {
		if err := a.db.Create(o).Error; err != nil {
			t.Fatalf("创建订单失败: %v", err)
		}
	}

	got := a.hotProducts(5)
	if len(got) != 2 {
		t.Fatalf("热销榜条数 = %d, want 2（草稿不应出现）", len(got))
	}
	if got[0].ID != hot.ID || got[0].Sold != 3 {
		t.Fatalf("榜首 = %d 销量 %d, want %d 销量 3", got[0].ID, got[0].Sold, hot.ID)
	}
	if got[1].ID != slow.ID || got[1].Sold != 0 {
		t.Fatalf("第二名 = %d 销量 %d, want %d 销量 0（待付款不计销量）", got[1].ID, got[1].Sold, slow.ID)
	}
}

// 社区侧栏只取开放中的问题，按浏览数排。
func TestHotQuestionsRankByViews(t *testing.T) {
	a := newTestApp(t)
	u := User{Username: "asker", DisplayName: "Asker", Email: "asker@example.com", Role: RoleMember}
	if err := a.db.Create(&u).Error; err != nil {
		t.Fatalf("创建用户失败: %v", err)
	}

	now := time.Now()
	low := Question{Title: "低热度问题", Content: "内容", AuthorID: u.ID, Status: StatusOpen, Views: 10, LastActivityAt: now}
	high := Question{Title: "高热度问题", Content: "内容", AuthorID: u.ID, Status: StatusOpen, Views: 99, LastActivityAt: now}
	closed := Question{Title: "已关闭问题", Content: "内容", AuthorID: u.ID, Status: StatusClosed, Views: 999, LastActivityAt: now}
	for _, q := range []*Question{&low, &high, &closed} {
		if err := a.db.Create(q).Error; err != nil {
			t.Fatalf("创建问题失败: %v", err)
		}
	}

	got := a.hotQuestions(5)
	if len(got) != 2 {
		t.Fatalf("热门帖子条数 = %d, want 2（已关闭不应出现）", len(got))
	}
	if got[0].ID != high.ID {
		t.Fatalf("榜首 = %q, want %q", got[0].Title, high.Title)
	}
}

// 商城和社区页面用各自的侧栏，不再出现通用的站点概览 / 热门阅读。
func TestShopAndCommunitySidebarsRender(t *testing.T) {
	a := newTestApp(t)
	chdirModuleRoot(t)
	if err := a.loadTemplates(); err != nil {
		t.Fatalf("加载模板失败: %v", err)
	}
	a.router = a.buildRouter()

	u := User{Username: "side", DisplayName: "Side", Email: "side@example.com", Role: RoleMember}
	if err := a.db.Create(&u).Error; err != nil {
		t.Fatalf("创建用户失败: %v", err)
	}
	p := Product{Title: "侧栏展示商品", Slug: "sidebar-product", Price: 1900, Stock: -1, Status: ProductPublish}
	if err := a.db.Create(&p).Error; err != nil {
		t.Fatalf("创建商品失败: %v", err)
	}
	q := Question{Title: "侧栏展示帖子", Content: "内容", AuthorID: u.ID, Status: StatusOpen, Views: 7, LastActivityAt: time.Now()}
	if err := a.db.Create(&q).Error; err != nil {
		t.Fatalf("创建问题失败: %v", err)
	}

	shop := getBody(t, a, "/shop")
	for _, want := range []string{"最热商品", "侧栏展示商品", `href="/cart"`} {
		if !strings.Contains(shop, want) {
			t.Fatalf("商城侧栏缺少 %q", want)
		}
	}
	if strings.Contains(shop, "热门阅读") {
		t.Fatal("商城侧栏不应出现「热门阅读」")
	}

	community := getBody(t, a, "/community")
	for _, want := range []string{"最热帖子", "侧栏展示帖子", "社区概览"} {
		if !strings.Contains(community, want) {
			t.Fatalf("社区侧栏缺少 %q", want)
		}
	}
	if strings.Contains(community, "热门阅读") {
		t.Fatal("社区侧栏不应出现「热门阅读」")
	}
}

func getBody(t *testing.T, a *App, path string) string {
	t.Helper()
	w := httptest.NewRecorder()
	a.router.ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))
	if w.Code != http.StatusOK {
		t.Fatalf("%s 状态码 = %d, want 200", path, w.Code)
	}
	return w.Body.String()
}

// 商城侧栏的模块开关、顺序和自定义标题都要在后台改完立即生效。
func TestShopSidebarHonoursSettings(t *testing.T) {
	a := newTestApp(t)
	chdirModuleRoot(t)
	if err := a.loadTemplates(); err != nil {
		t.Fatalf("加载模板失败: %v", err)
	}
	a.router = a.buildRouter()

	p := Product{Title: "侧栏商品", Slug: "sidebar-good", Price: 1200, Stock: -1, Status: ProductPublish}
	if err := a.db.Create(&p).Error; err != nil {
		t.Fatalf("创建商品失败: %v", err)
	}

	// 只留公告模块：最热商品整块消失。
	if err := a.saveSettings(map[string]string{"sidebar_layout_shop": "announce:1"}); err != nil {
		t.Fatalf("保存配置失败: %v", err)
	}
	if body := getBody(t, a, "/shop"); strings.Contains(body, "最热商品") {
		t.Fatal("关掉 hot_products 模块后仍渲染了最热商品")
	}

	// 打开模块并改标题：标题生效。
	if err := a.saveSettings(map[string]string{
		"sidebar_layout_shop":        "hot_products:1",
		"sidebar_hot_products_title": "店长推荐",
	}); err != nil {
		t.Fatalf("保存配置失败: %v", err)
	}
	body := getBody(t, a, "/shop")
	if !strings.Contains(body, "店长推荐") {
		t.Fatal("自定义标题没有生效")
	}

	// 小部件总开关关掉后，即使模块还在也不显示。
	if err := a.saveSettings(map[string]string{"sidebar_hot_products_enabled": "0"}); err != nil {
		t.Fatalf("保存配置失败: %v", err)
	}
	if body := getBody(t, a, "/shop"); strings.Contains(body, "店长推荐") {
		t.Fatal("小部件关闭后仍渲染了最热商品")
	}
}

// 商品详情说明要出现在主卡之外的独立卡片里。
func TestProductDescriptionRendersInOwnSection(t *testing.T) {
	a := newTestApp(t)
	chdirModuleRoot(t)
	if err := a.loadTemplates(); err != nil {
		t.Fatalf("加载模板失败: %v", err)
	}
	a.router = a.buildRouter()

	p := Product{
		Title:       "带说明的商品",
		Slug:        "with-desc",
		Price:       990,
		Stock:       -1,
		Status:      ProductPublish,
		Description: "这是一段商品详情。",
		Format:      "markdown",
	}
	if err := a.db.Create(&p).Error; err != nil {
		t.Fatalf("创建商品失败: %v", err)
	}

	body := getBody(t, a, "/shop/with-desc")
	if !strings.Contains(body, `class="product-section"`) {
		t.Fatal("商品详情没有独立卡片")
	}
	detailStart := strings.Index(body, `class="product-detail"`)
	detailEnd := strings.Index(body[detailStart:], "</article>")
	sectionStart := strings.Index(body, `class="product-section"`)
	if detailStart < 0 || detailEnd < 0 || sectionStart < 0 {
		t.Fatal("商品详情卡片结构不完整")
	}
	detailEnd += detailStart
	if seg := body[detailStart:detailEnd]; strings.Contains(seg, "这是一段商品详情。") {
		t.Fatal("商品说明仍在主卡里，没有移到下面的详情卡")
	}
	text := strings.Index(body[sectionStart:], "这是一段商品详情。")
	if text < 0 {
		t.Fatal("商品详情卡片里没有渲染正文")
	}
}
