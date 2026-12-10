package cms

import (
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"
)

// createFrontOrder 建一个属于指定买家的订单，用来测前台订单中心的取消与退款申请。
func createFrontOrder(t *testing.T, a *App, userID uint, status string, stock, qty int) (Product, Order) {
	t.Helper()
	p := Product{
		Title:  "前台订单商品-" + randomHex(3),
		Slug:   "front-order-" + randomHex(4),
		Price:  9900,
		Stock:  stock,
		Status: ProductPublish,
		Kind:   ProductPhysical,
	}
	if err := a.db.Create(&p).Error; err != nil {
		t.Fatalf("创建商品失败: %v", err)
	}
	o := Order{
		OrderNo:   newOrderNo() + randomHex(2),
		ProductID: p.ID,
		UserID:    userID,
		Title:     p.Title,
		UnitPrice: p.Price,
		Quantity:  qty,
		Total:     p.Price * int64(qty),
		Status:    status,
		Contact:   "测试买家",
		Phone:     "13800000000",
	}
	if status != OrderPending && status != OrderCanceled {
		now := time.Now()
		o.PaidAt = &now
	}
	if err := a.db.Create(&o).Error; err != nil {
		t.Fatalf("创建订单失败: %v", err)
	}
	return p, o
}

func TestFrontCancelPendingOrder(t *testing.T) {
	a, u, sess := newFrontSecurityApp(t)
	p, o := createFrontOrder(t, a, u.ID, OrderPending, 8, 2)

	w := frontPost(t, a, sess.Token, "/orders/"+o.OrderNo+"/cancel", url.Values{})
	if w.Code != http.StatusFound {
		t.Fatalf("取消订单后应跳转，got %d", w.Code)
	}
	var fresh Order
	if err := a.db.First(&fresh, o.ID).Error; err != nil {
		t.Fatal(err)
	}
	if fresh.Status != OrderCanceled {
		t.Fatalf("订单状态 = %s, want canceled", fresh.Status)
	}
	if !fresh.StockRestored {
		t.Fatal("取消后应标记库存已回补")
	}
	if got := reloadProductStock(t, a, p.ID); got != 10 {
		t.Fatalf("取消后库存 = %d, want 10", got)
	}

	// 已经取消的订单再取消一次，状态不变、库存不再加。
	frontPost(t, a, sess.Token, "/orders/"+o.OrderNo+"/cancel", url.Values{})
	if got := reloadProductStock(t, a, p.ID); got != 10 {
		t.Fatalf("重复取消后库存 = %d, want 10", got)
	}
	page := getWithSession(t, a, "/orders/"+o.OrderNo, sess.Token)
	if !strings.Contains(page.Body.String(), "这笔订单已取消") {
		t.Fatal("订单详情应提示订单已取消")
	}
}

func TestFrontCancelOrderRejectsOtherUserAndPaid(t *testing.T) {
	a, u, sess := newFrontSecurityApp(t)
	other := User{Username: "other-buyer", Email: "other@example.com", Role: RoleMember, PasswordHash: "x"}
	if err := a.db.Create(&other).Error; err != nil {
		t.Fatal(err)
	}
	_, otherOrder := createFrontOrder(t, a, other.ID, OrderPending, 8, 1)
	if w := frontPost(t, a, sess.Token, "/orders/"+otherOrder.OrderNo+"/cancel", url.Values{}); w.Code != http.StatusNotFound {
		t.Fatalf("取消他人订单应 404，got %d", w.Code)
	}

	_, paid := createFrontOrder(t, a, u.ID, OrderPaid, 8, 1)
	frontPost(t, a, sess.Token, "/orders/"+paid.OrderNo+"/cancel", url.Values{})
	var fresh Order
	a.db.First(&fresh, paid.ID)
	if fresh.Status != OrderPaid {
		t.Fatalf("已付款订单不能被买家取消，状态 = %s", fresh.Status)
	}
}

func TestFrontRefundRequest(t *testing.T) {
	a, u, sess := newFrontSecurityApp(t)
	_, o := createFrontOrder(t, a, u.ID, OrderPaid, 8, 1)

	w := frontPost(t, a, sess.Token, "/orders/"+o.OrderNo+"/refund-request", url.Values{"note": {"不想要了"}})
	if w.Code != http.StatusFound {
		t.Fatalf("提交退款申请后应跳转，got %d", w.Code)
	}
	var fresh Order
	if err := a.db.First(&fresh, o.ID).Error; err != nil {
		t.Fatal(err)
	}
	if fresh.RefundRequestedAt == nil || fresh.RefundRequestNote != "不想要了" {
		t.Fatalf("退款申请记录不完整: at=%v note=%q", fresh.RefundRequestedAt, fresh.RefundRequestNote)
	}
	if fresh.Status != OrderPaid {
		t.Fatalf("申请退款不应改变订单状态，got %s", fresh.Status)
	}

	// 详情页显示已申请提示；重复申请不覆盖首次记录。
	frontPost(t, a, sess.Token, "/orders/"+o.OrderNo+"/refund-request", url.Values{"note": {"第二次"}})
	a.db.First(&fresh, o.ID)
	if fresh.RefundRequestNote != "不想要了" {
		t.Fatalf("重复申请不应覆盖原因，got %q", fresh.RefundRequestNote)
	}
	page := getWithSession(t, a, "/orders/"+o.OrderNo, sess.Token)
	if !strings.Contains(page.Body.String(), "已提交退款申请") {
		t.Fatal("订单详情应提示已提交退款申请")
	}

	// 待付款订单不能申请退款。
	_, pending := createFrontOrder(t, a, u.ID, OrderPending, 8, 1)
	frontPost(t, a, sess.Token, "/orders/"+pending.OrderNo+"/refund-request", url.Values{})
	fresh = Order{}
	a.db.First(&fresh, pending.ID)
	if fresh.RefundRequestedAt != nil {
		t.Fatal("待付款订单不应记录退款申请")
	}
}
