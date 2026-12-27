package main

import (
	"net/http"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"uuid"

	"connectrpc.com/connect"
	"github.com/jackc/pgx/v5"
	fulfillmentv1 "github.com/tsutsumi389/nakamise-contracts/gen/go/nakamise/fulfillment/v1"
	orderv1 "github.com/tsutsumi389/nakamise-contracts/gen/go/nakamise/order/v1"
	promotionv1 "github.com/tsutsumi389/nakamise-contracts/gen/go/nakamise/promotion/v1"
	"github.com/tsutsumi389/nakamise-contracts/gen/go/nakamise/promotion/v1/promotionv1connect"
	"github.com/tsutsumi389/nakamise-service-kit/app"
	"github.com/tsutsumi389/nakamise-service-kit/authn"
	"github.com/tsutsumi389/nakamise-service-kit/event"
	"github.com/tsutsumi389/nakamise-service-kit/postgres"
	"github.com/tsutsumi389/nakamise-service-kit/testkit"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/tsutsumi389/nakamise-promotion/db"
)

const window = 14 * 24 * time.Hour

type client = promotionv1connect.PromotionServiceClient

type env struct {
	*testing.T
	app                        *app.App
	url                        string
	order, member, shop, admin client
	sent                       int
}

func start(t *testing.T) *env {
	e := &env{T: t}
	e.app, e.url = testkit.Serve(t, db.Migrations(), func(a *app.App) error { return setup(a, window, 20*time.Millisecond) })
	e.order = e.as(authn.Principal{Subject: "order", Kind: authn.KindService})
	e.member = e.as(authn.Principal{Subject: "m1", Kind: authn.KindMember})
	e.shop = e.as(authn.Principal{Subject: "s", Kind: authn.KindSeller, ShopIDs: []string{"a"}})
	e.admin = e.as(authn.Principal{Subject: "o", Kind: authn.KindStaff, Roles: []string{"admin"}})
	return e
}

func (e *env) as(p authn.Principal) client {
	return promotionv1connect.NewPromotionServiceClient(http.DefaultClient, e.url, testkit.As(p))
}

// publish は、他のサービスのイベントを届けて、処理が終わるまで待つ。
func (e *env) publish(shop string, at time.Time, m proto.Message) {
	e.Helper()
	e.sent++
	if err := postgres.InTx(e.Context(), e.app.DB, func(tx pgx.Tx) error {
		return event.NewOutbox("other").Add(e.Context(), tx, shop, at, m)
	}); err != nil {
		e.Fatal(err)
	}
	testkit.Eventually(e.T, "イベントの処理", func() bool {
		var n int
		return e.app.DB.QueryRow(e.Context(), `SELECT count(*) FROM kit.inbox`).Scan(&n) == nil && n == e.sent
	})
}

func newID() string { return uuid.NewV7().String() }

func (e *env) coupon(c client, shop, code string, change func(*promotionv1.CouponContent)) *promotionv1.Coupon {
	e.Helper()
	content := &promotionv1.CouponContent{
		Code: code, Name: code + "のクーポン", AmountYen: 500, MinPurchaseYen: 1000, StartsAt: timestamppb.New(time.Now().Add(-time.Hour)),
		EndsAt: timestamppb.New(time.Now().Add(time.Hour)), PerMemberLimit: 1, Listed: true,
	}
	change(content)
	r, err := c.CreateCoupon(e.Context(), connect.NewRequest(&promotionv1.CreateCouponRequest{ShopId: shop, Content: content}))
	if err != nil {
		e.Fatal(err)
	}
	return r.Msg.GetCoupon()
}

// input は、店舗 a と b で 2000 円ずつ買う注文。
func input(buyer, code string, points int64) *promotionv1.DiscountInput {
	return &promotionv1.DiscountInput{BuyerSubject: buyer, CouponCode: code, Points: points, Shops: []*promotionv1.DiscountShop{
		{ShopId: "a", ItemsTotalYen: 2000}, {ShopId: "b", ItemsTotalYen: 2000},
	}}
}

func (e *env) hold(order string, in *promotionv1.DiscountInput) (*promotionv1.Discount, error) {
	r, err := e.order.HoldDiscount(e.Context(), connect.NewRequest(&promotionv1.HoldDiscountRequest{OrderId: order, Input: in, TtlSeconds: 3600}))
	if err != nil {
		return nil, err
	}
	return r.Msg.GetDiscount(), nil
}

func (e *env) confirm(order string) error {
	_, err := e.order.ConfirmDiscount(e.Context(), connect.NewRequest(&promotionv1.ConfirmDiscountRequest{OrderId: order}))
	return err
}

func (e *env) release(order string) {
	e.Helper()
	if _, err := e.order.ReleaseDiscount(e.Context(), connect.NewRequest(&promotionv1.ReleaseDiscountRequest{OrderId: order})); err != nil {
		e.Fatal(err)
	}
}

func (e *env) balance() int64 {
	e.Helper()
	r, err := e.member.GetPoints(e.Context(), connect.NewRequest(&promotionv1.GetPointsRequest{}))
	if err != nil {
		e.Fatal(err)
	}
	return r.Msg.GetBalance()
}

func (e *env) wantBalance(want int64) {
	e.Helper()
	if got := e.balance(); got != want {
		e.Fatalf("ポイントが %d です。want %d", got, want)
	}
}

func (e *env) used(shop string) (n int64) {
	e.Helper()
	r, err := e.admin.ListCoupons(e.Context(), connect.NewRequest(&promotionv1.ListCouponsRequest{ShopId: shop}))
	if err != nil {
		e.Fatal(err)
	}
	for _, c := range r.Msg.GetCoupons() {
		n += c.GetUsedCount()
	}
	return n
}

func wantCode(t *testing.T, what string, err error, want connect.Code) {
	t.Helper()
	if err == nil || connect.CodeOf(err) != want {
		t.Fatalf("%s: got %v, want %v", what, err, want)
	}
}

// earn は、m1 が yen の買い物をして、届いてから days 日たったことにする。店舗別注文と注文のIDを返す。
func (e *env) earn(yen int64, days int) (sellerOrder, order string) {
	e.Helper()
	sellerOrder, order = newID(), newID()
	at := time.Now().Add(-time.Duration(days) * 24 * time.Hour)
	e.publish("a", at, &fulfillmentv1.ShipmentDelivered{SellerOrderId: sellerOrder, OrderId: order}) // 注文より先に届いてもよい
	e.publish("", at, &orderv1.OrderConfirmed{OrderId: order, BuyerSubject: "m1", SellerOrders: []*orderv1.SellerOrder{
		{Id: sellerOrder, ShopId: "a", TotalYen: yen + 700, MallDiscountYen: 500, Points: 200},
	}})
	return sellerOrder, order
}

// ポイントは、返品の期間が過ぎてから、カードで支払った額に対して渡す。後から返品すると減る。
func TestEarnPoints(t *testing.T) {
	e := start(t)
	so, order := e.earn(30_050, 15)
	testkit.Eventually(t, "ポイントが付く", func() bool { return e.balance() == 300 })
	waiting, waitingOrder := e.earn(10_000, 13)
	e.publish("a", time.Now(), &orderv1.ReturnCompleted{ReturnId: newID(), OrderId: order, SellerOrderId: so, RefundYen: 10_000})
	e.wantBalance(200)
	if _, err := e.hold(newID(), input("m1", "", 150)); err != nil {
		t.Fatal(err)
	}
	e.publish("a", time.Now(), &orderv1.ReturnCompleted{ReturnId: newID(), OrderId: order, SellerOrderId: so, RefundYen: 20_050})
	e.wantBalance(0) // 使った分は減らさない
	e.publish("a", time.Now(), &orderv1.SellerOrderCanceled{OrderId: waitingOrder, SellerOrderId: waiting, RefundYen: 10_000})
	if _, err := e.app.DB.Exec(t.Context(), `UPDATE earnings SET delivered_at = delivered_at - interval '2 days'`); err != nil {
		t.Fatal(err)
	}
	time.Sleep(100 * time.Millisecond)
	e.wantBalance(0)

	var kinds []promotionv1.PointEntryKind
	token := ""
	for {
		r, err := e.member.ListPointEntries(t.Context(), connect.NewRequest(&promotionv1.ListPointEntriesRequest{PageSize: 3, PageToken: token}))
		if err != nil {
			t.Fatal(err)
		}
		for _, p := range r.Msg.GetEntries() {
			kinds = append(kinds, p.GetKind())
		}
		if token = r.Msg.GetNextPageToken(); token == "" {
			break
		}
	}
	const earned, used, corrected = promotionv1.PointEntryKind_POINT_ENTRY_KIND_EARNED, promotionv1.PointEntryKind_POINT_ENTRY_KIND_USED, promotionv1.PointEntryKind_POINT_ENTRY_KIND_CORRECTED
	want := []promotionv1.PointEntryKind{corrected, used, corrected, earned}
	if len(kinds) != len(want) {
		t.Fatalf("got %v", kinds)
	}
	for i := range want {
		if kinds[i] != want[i] {
			t.Fatalf("got %v, want %v", kinds, want)
		}
	}
}

// 注文のために1回だけ押さえ、成立しなければ元に戻す。
func TestHoldAndRelease(t *testing.T) {
	e := start(t)
	e.earn(50_000, 15)
	testkit.Eventually(t, "ポイントが付く", func() bool { return e.balance() == 500 })
	e.coupon(e.admin, "", "MALL", func(*promotionv1.CouponContent) {})
	q, err := e.order.QuoteDiscount(t.Context(), connect.NewRequest(&promotionv1.QuoteDiscountRequest{Input: input("m1", "mall", 9999)}))
	if d := q.Msg.GetDiscount(); err != nil || d.GetMaxPoints() != 500 || d.GetPointsToEarn() != 30 || len(d.GetShops()) != 2 || d.GetShops()[0].GetMallDiscountYen() != 250 || d.GetShops()[0].GetPoints() != 250 {
		t.Fatalf("got %v %v", q, err)
	}
	e.wantBalance(500)

	first := newID()
	var wg sync.WaitGroup
	for range 4 {
		wg.Go(func() {
			if d, err := e.hold(first, input("m1", "MALL", 400)); err != nil || len(d.GetShops()) != 2 || d.GetCouponName() != "MALLのクーポン" {
				t.Errorf("got %v %v", d, err)
			}
		})
	}
	wg.Wait()
	e.wantBalance(100)
	_, err = e.hold(newID(), input("m1", "MALL", 0))
	wantCode(t, "1人の上限", err, connect.CodeFailedPrecondition)
	_, err = e.hold(newID(), input("m1", "", 101))
	wantCode(t, "足りないポイント", err, connect.CodeFailedPrecondition)
	if e.used("") != 1 {
		t.Fatalf("使った回数が %d です", e.used(""))
	}

	for range 2 {
		if err := e.confirm(first); err != nil {
			t.Fatal(err)
		}
	}
	for range 2 {
		e.release(first)
	}
	e.wantBalance(500)
	if e.used("") != 0 {
		t.Fatal("クーポンが戻っていません")
	}
	wantCode(t, "戻した後の確定", e.confirm(first), connect.CodeFailedPrecondition)
	_, err = e.hold(first, input("m1", "MALL", 400))
	wantCode(t, "戻した後の押さえ直し", err, connect.CodeFailedPrecondition)
	e.release(newID())
	wantCode(t, "押さえていない注文", e.confirm(newID()), connect.CodeFailedPrecondition)

	// 期限が過ぎると自動で戻す。確定したものは戻さない。
	kept, lost := newID(), newID()
	for _, id := range []string{kept, lost} {
		if _, err := e.hold(id, input("m1", "", 100)); err != nil {
			t.Fatal(err)
		}
	}
	if err := e.confirm(kept); err != nil {
		t.Fatal(err)
	}
	if _, err := e.app.DB.Exec(t.Context(), `UPDATE holds SET expires_at = now()`); err != nil {
		t.Fatal(err)
	}
	testkit.Eventually(t, "期限切れの戻し", func() bool { return e.balance() == 400 })
}

// 取り消した店舗の分だけを戻し、クーポンは、使った店舗がすべて取り消されたら戻す。
func TestCancelAndReturn(t *testing.T) {
	e := start(t)
	e.earn(50_000, 15)
	testkit.Eventually(t, "ポイントが付く", func() bool { return e.balance() == 500 })
	e.coupon(e.admin, "", "MALL", func(*promotionv1.CouponContent) {})
	order := newID()
	if _, err := e.hold(order, input("m1", "MALL", 500)); err != nil {
		t.Fatal(err)
	}
	if err := e.confirm(order); err != nil {
		t.Fatal(err)
	}
	cancel := func(shop string) {
		e.publish(shop, time.Now(), &orderv1.SellerOrderCanceled{OrderId: order, SellerOrderId: newID(), Points: 250})
	}
	cancel("a")
	e.wantBalance(250)
	if e.used("") != 1 {
		t.Fatal("まだ使っているクーポンが戻りました")
	}
	e.publish("b", time.Now(), &orderv1.ReturnCompleted{ReturnId: newID(), OrderId: order, SellerOrderId: newID(), Points: 100})
	e.wantBalance(350)
	cancel("b")
	if e.used("") != 0 {
		t.Fatal("クーポンが戻っていません")
	}

	if _, err := e.app.DB.Exec(t.Context(), `UPDATE lots SET expires_at = now()`); err != nil {
		t.Fatal(err)
	}
	testkit.Eventually(t, "期限切れの記録", func() bool {
		var n int64
		return e.app.DB.QueryRow(t.Context(), `SELECT coalesce(sum(points), 0) FROM entries`).Scan(&n) == nil && n == 0
	})
	e.wantBalance(0)
}

// 同時に使っても、決めた回数を超えない。
func TestUsageLimit(t *testing.T) {
	e := start(t)
	e.coupon(e.shop, "a", "FIRST3", func(c *promotionv1.CouponContent) { c.UsageLimit = 3 })
	var ok atomic.Int32
	var wg sync.WaitGroup
	for range 10 {
		wg.Go(func() {
			if _, err := e.hold(newID(), input(newID(), "FIRST3", 0)); err == nil {
				ok.Add(1)
			}
		})
	}
	wg.Wait()
	if ok.Load() != 3 || e.used("a") != 3 {
		t.Fatalf("%d 回使えました", ok.Load())
	}
}

func TestCouponsAndAccess(t *testing.T) {
	e := start(t)
	ctx := t.Context()
	guest := e.as(authn.Principal{Subject: "g", Kind: authn.KindGuest})
	reviewer := e.as(authn.Principal{Subject: "r", Kind: authn.KindStaff, Roles: []string{"product_reviewer"}})
	mine := e.coupon(e.shop, "a", "MINE", func(c *promotionv1.CouponContent) { c.UsageLimit = 5 })
	e.coupon(e.shop, "a", "SECRET", func(c *promotionv1.CouponContent) { c.Listed = false })
	e.coupon(e.admin, "", "EVERYONE", func(*promotionv1.CouponContent) {})
	available := func(shops ...string) int {
		t.Helper()
		r, err := guest.ListAvailableCoupons(ctx, connect.NewRequest(&promotionv1.ListAvailableCouponsRequest{ShopIds: shops}))
		if err != nil {
			t.Fatal(err)
		}
		return len(r.Msg.GetCoupons())
	}
	if available("a") != 2 || available("b") != 1 || available() != 1 {
		t.Fatal("使えるクーポンの一覧が正しくありません")
	}

	create := func(c client, shop, code string) error {
		content := proto.CloneOf(mine.GetContent())
		content.Code = code
		_, err := c.CreateCoupon(ctx, connect.NewRequest(&promotionv1.CreateCouponRequest{ShopId: shop, Content: content}))
		return err
	}
	wantCode(t, "同じコード", create(e.admin, "", "mine"), connect.CodeAlreadyExists)
	wantCode(t, "短いコード", create(e.shop, "a", "X"), connect.CodeInvalidArgument)
	wantCode(t, "他の店舗のクーポン", create(e.shop, "b", "OTHER"), connect.CodePermissionDenied)
	wantCode(t, "店舗がモールのクーポン", create(e.shop, "", "OTHER"), connect.CodePermissionDenied)
	wantCode(t, "役割のない運営", create(reviewer, "", "OTHER"), connect.CodePermissionDenied)
	wantCode(t, "運営が店舗のクーポン", create(e.admin, "a", "OTHER"), connect.CodePermissionDenied)

	stop := func(c client, shop string) error {
		_, err := c.StopCoupon(ctx, connect.NewRequest(&promotionv1.StopCouponRequest{ShopId: shop, CouponId: mine.GetId()}))
		return err
	}
	wantCode(t, "店舗を偽って止める", stop(e.admin, ""), connect.CodeNotFound)
	if err := stop(e.shop, "a"); err != nil || available("a") != 1 {
		t.Fatalf("止められません: %v", err)
	}

	_, err := e.shop.ListCoupons(ctx, connect.NewRequest(&promotionv1.ListCouponsRequest{ShopId: "b"}))
	wantCode(t, "他の店舗の一覧", err, connect.CodePermissionDenied)
	_, err = e.shop.GetPoints(ctx, connect.NewRequest(&promotionv1.GetPointsRequest{}))
	wantCode(t, "会員でない人のポイント", err, connect.CodePermissionDenied)
	_, err = e.member.QuoteDiscount(ctx, connect.NewRequest(&promotionv1.QuoteDiscountRequest{Input: input("m1", "", 0)}))
	wantCode(t, "会員が値引きを計算", err, connect.CodePermissionDenied)
	_, err = e.member.HoldDiscount(ctx, connect.NewRequest(&promotionv1.HoldDiscountRequest{OrderId: newID(), Input: input("m1", "", 0), TtlSeconds: 60}))
	wantCode(t, "会員が値引きを押さえる", err, connect.CodePermissionDenied)
	_, err = e.member.ConfirmDiscount(ctx, connect.NewRequest(&promotionv1.ConfirmDiscountRequest{OrderId: newID()}))
	wantCode(t, "会員が確定", err, connect.CodePermissionDenied)
	_, err = e.member.ReleaseDiscount(ctx, connect.NewRequest(&promotionv1.ReleaseDiscountRequest{OrderId: newID()}))
	wantCode(t, "会員が戻す", err, connect.CodePermissionDenied)
}
