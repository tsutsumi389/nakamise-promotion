package domain

import (
	"reflect"
	"testing"
	"time"
)

var now = time.Date(2026, 12, 27, 0, 0, 0, 0, time.UTC)

func coupon(shop string, change func(*Coupon)) *Coupon {
	c := &Coupon{ID: "c", ShopID: shop, Code: "SALE", Name: "値引き", StartsAt: now.Add(-time.Hour), EndsAt: now.Add(time.Hour), PerMember: 1}
	change(c)
	return c
}

func TestCalculate(t *testing.T) {
	shops := []Shop{{ID: "a", Items: 1000, Shipping: 500}, {ID: "b", Items: 2001}}
	for name, tc := range map[string]struct {
		req     Request
		coupon  *Coupon
		uses    int64
		balance int64
		want    Discount
	}{
		"何も使わない": {balance: 5, want: Discount{Balance: 5, MaxPoints: 5, ToEarn: 35}},
		"店舗のクーポンは、その店舗だけ": {
			coupon: coupon("b", func(c *Coupon) { c.Percent = 10 }),
			want:   Discount{CouponName: "値引き", ToEarn: 33, Shops: []ShopDiscount{{ShopID: "b", Shop: 200}}},
		},
		"モールのクーポンは、店舗に分ける": {
			coupon: coupon("", func(c *Coupon) { c.Amount = 1000 }),
			want:   Discount{CouponName: "値引き", ToEarn: 24, Shops: []ShopDiscount{{ShopID: "a", Mall: 333}, {ShopID: "b", Mall: 667}}},
		},
		"割合の上限": {
			coupon: coupon("b", func(c *Coupon) { c.Percent, c.MaxDiscount = 50, 300 }),
			want:   Discount{CouponName: "値引き", ToEarn: 32, Shops: []ShopDiscount{{ShopID: "b", Shop: 300}}},
		},
		"ポイントは、100円を残す": {
			req: Request{Points: 9999}, balance: 9000,
			want: Discount{Balance: 9000, MaxPoints: 3401, ToEarn: 0, Shops: []ShopDiscount{{ShopID: "a", Points: 1457}, {ShopID: "b", Points: 1944}}},
		},
		"買い上げが足りない":  {coupon: coupon("a", func(c *Coupon) { c.Amount, c.MinPurchase = 10, 1001 }), want: Discount{Issue: IssueMinPurchase, ToEarn: 35}},
		"対象の店舗がない":   {coupon: coupon("z", func(c *Coupon) { c.Amount = 10 }), want: Discount{Issue: IssueMinPurchase, ToEarn: 35}},
		"1人の上限":      {coupon: coupon("", func(c *Coupon) { c.Amount = 10 }), uses: 1, want: Discount{Issue: IssueUsedUp, ToEarn: 35}},
		"全体の上限":      {coupon: coupon("", func(c *Coupon) { c.Amount, c.UsageLimit, c.Used = 10, 3, 3 }), want: Discount{Issue: IssueUsedUp, ToEarn: 35}},
		"期間の外":       {coupon: coupon("", func(c *Coupon) { c.Amount, c.EndsAt = 10, now }), want: Discount{Issue: IssueNotFound, ToEarn: 35}},
		"止めた":        {coupon: coupon("", func(c *Coupon) { c.Amount, c.Stopped = 10, true }), want: Discount{Issue: IssueNotFound, ToEarn: 35}},
		"知らないコード":    {req: Request{Code: "NONE"}, want: Discount{Issue: IssueNotFound, ToEarn: 35}},
		"持っていないポイント": {req: Request{Points: 3}, want: Discount{ToEarn: 35}},
	} {
		t.Run(name, func(t *testing.T) {
			tc.req.Shops = shops
			if got := Calculate(tc.req, tc.coupon, tc.uses, tc.balance, now); !reflect.DeepEqual(got, tc.want) {
				t.Errorf("got  %+v\nwant %+v", got, tc.want)
			}
		})
	}
}

// 分けた合計は元の額に等しく、どの分も重みを超えない。
func TestSplit(t *testing.T) {
	for _, weights := range [][]int64{{1, 1, 1}, {0, 7, 0, 3}, {999, 1, 1000}, {5}} {
		total := sum(weights)
		for amount := range total + 1 {
			got := Split(amount, weights)
			if sum(got) != amount {
				t.Fatalf("%v を %d で分けた合計が合いません: %v", weights, amount, got)
			}
			for i := range got {
				if got[i] < 0 || got[i] > weights[i] {
					t.Fatalf("%v を %d で分けると、重みを超えます: %v", weights, amount, got)
				}
			}
		}
	}
}

func TestNewCoupon(t *testing.T) {
	ok := func(c *Coupon) { c.Code, c.Amount, c.MinPurchase = " sale10 ", 500, 600 }
	c, err := NewCoupon(*coupon("a", ok), now)
	if err != nil || c.Code != "SALE10" {
		t.Fatalf("got %v %v", c, err)
	}
	for name, change := range map[string]func(*Coupon){
		"コード":          func(c *Coupon) { c.Code = "日本語コード" },
		"名前":           func(c *Coupon) { c.Name = " " },
		"値引きがない":       func(c *Coupon) { c.Amount = 0 },
		"両方の値引き":       func(c *Coupon) { c.Percent = 10 },
		"残りが100円未満":    func(c *Coupon) { c.MinPurchase = 599 },
		"割合で残りが100円未満": func(c *Coupon) { c.Amount, c.Percent, c.MinPurchase = 0, 90, 990 },
		"大きい割合":        func(c *Coupon) { c.Amount, c.Percent, c.MinPurchase = 0, 91, 10000 },
		"負の額":          func(c *Coupon) { c.Amount = -1 },
		"終わった期間":       func(c *Coupon) { c.EndsAt = now },
		"逆の期間":         func(c *Coupon) { c.StartsAt = c.EndsAt },
		"1人0回":         func(c *Coupon) { c.PerMember = 0 },
	} {
		if _, err := NewCoupon(*coupon("a", func(c *Coupon) { ok(c); change(c) }), now); err == nil {
			t.Errorf("%s: 作れてしまいます", name)
		}
	}
}

func TestHoldCancel(t *testing.T) {
	h := &Hold{CouponActive: true, Shops: []ShopDiscount{{ShopID: "a", Mall: 1}, {ShopID: "b", Mall: 1}, {ShopID: "c", Points: 5}}}
	for _, step := range []struct {
		shop string
		want bool
	}{{"a", false}, {"a", false}, {"b", true}, {"c", false}} {
		if got := h.Cancel(step.shop); got != step.want {
			t.Fatalf("%s の取消: got %v", step.shop, got)
		}
	}
}

func TestWallet(t *testing.T) {
	day := 24 * time.Hour
	w := Wallet{{ID: "1", Remaining: 3, ExpiresAt: now}, {ID: "2", Remaining: 4, ExpiresAt: now.Add(time.Hour)}, {ID: "3", Remaining: 5, ExpiresAt: now.Add(day)}}
	if n, at := w.Expiring(); n != 7 || !at.Equal(now) || w.Balance() != 12 {
		t.Fatalf("got %d %v", n, at)
	}
	if got := w.Take(5); len(got) != 2 || got[0].Remaining != 3 || got[1].Remaining != 2 {
		t.Fatalf("got %v", got)
	}
	if got := w.Take(100); Wallet(got).Balance() != 12 {
		t.Fatalf("got %v", got)
	}
}
