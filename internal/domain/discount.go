package domain

import (
	"errors"
	"time"
)

var (
	ErrUnavailable = errors.New("クーポンかポイントを使えなくなりました")
	ErrNotHeld     = errors.New("この注文の値引きは押さえていません")
)

// Shop は、値引きを計算する注文のうち、1店舗の分。
type Shop struct {
	ID       string
	Items    int64 // 商品の合計
	Shipping int64
}

// ShopDiscount は、1店舗の分の値引き。
type ShopDiscount struct {
	ShopID   string
	Shop     int64 // 店舗の負担
	Mall     int64 // モールの負担
	Points   int64
	Canceled bool
}

// Request は、注文の中身と、使いたいクーポンとポイント。
type Request struct {
	Buyer  string
	Code   string
	Points int64
	Shops  []Shop
}

// Discount は計算した値引き。
type Discount struct {
	CouponName string
	Issue      Issue
	Shops      []ShopDiscount // 値引きのある店舗だけ
	Balance    int64
	MaxPoints  int64
	ToEarn     int64
}

// Calculate は値引きを計算する。c は Code のクーポンで、なければ nil。ポイントは、使える上限まで減らす。
func Calculate(r Request, c *Coupon, memberUses, balance int64, now time.Time) Discount {
	d := Discount{Balance: balance}
	res := make([]ShopDiscount, len(r.Shops))
	items := make([]int64, len(r.Shops)) // クーポンの対象になる額
	for i, s := range r.Shops {
		res[i].ShopID = s.ID
		if c != nil && (c.ShopID == "" || c.ShopID == s.ID) {
			items[i] = s.Items
		}
	}
	if c != nil {
		d.Issue = c.issue(sum(items), memberUses, now)
	} else if r.Code != "" {
		d.Issue = IssueNotFound
	}
	if c != nil && d.Issue == IssueNone {
		d.CouponName = c.Name
		for i, yen := range Split(c.discount(sum(items)), items) {
			if c.ShopID == "" {
				res[i].Mall = yen
			} else {
				res[i].Shop = yen
			}
		}
	}
	rest := make([]int64, len(r.Shops))
	for i, s := range r.Shops {
		rest[i] = s.Items + s.Shipping - res[i].Shop - res[i].Mall
	}
	d.MaxPoints = max(0, min(balance, sum(rest)-MinPayment))
	for i, p := range Split(min(r.Points, d.MaxPoints), rest) {
		res[i].Points = p
		d.ToEarn += Earned(rest[i] - p)
		if res[i].Shop+res[i].Mall+p > 0 {
			d.Shops = append(d.Shops, res[i])
		}
	}
	return d
}

// Split は amount を重みに比べて分ける。合計は amount に等しく、amount が重みの合計以下なら、どの分も重みを超えない。
func Split(amount int64, weights []int64) []int64 {
	res := make([]int64, len(weights))
	total := sum(weights)
	if total == 0 {
		return res
	}
	var acc, given int64
	for i, w := range weights {
		acc += w
		res[i] = amount*acc/total - given
		given += res[i]
	}
	return res
}

func sum(v []int64) (n int64) {
	for _, x := range v {
		n += x
	}
	return n
}

// HoldStatus は、押さえた値引きの状態。
type HoldStatus string

const (
	Held      HoldStatus = "held"
	Confirmed HoldStatus = "confirmed"
	Released  HoldStatus = "released"
)

// Hold は、注文のために押さえたクーポンとポイント。
type Hold struct {
	OrderID      string
	Buyer        string
	CouponID     string // 使わなければ空
	CouponActive bool   // クーポンの使った回数に数えている
	Status       HoldStatus
	ExpiresAt    time.Time
	Shops        []ShopDiscount
}

// Points は、使ったポイントの合計を返す。
func (h *Hold) Points() (n int64) {
	for _, s := range h.Shops {
		n += s.Points
	}
	return n
}

// Cancel は1店舗の分の取消を写す。クーポンを使った店舗がすべて取り消されたら、クーポンを使える回数に戻し、true を返す。
func (h *Hold) Cancel(shopID string) (couponBack bool) {
	used := false
	for i := range h.Shops {
		s := &h.Shops[i]
		s.Canceled = s.Canceled || s.ShopID == shopID
		used = used || (!s.Canceled && s.Shop+s.Mall > 0)
	}
	if h.CouponActive && !used {
		h.CouponActive = false
		return true
	}
	return false
}
