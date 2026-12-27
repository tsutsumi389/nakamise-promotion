// Package domain は、クーポンとポイントの業務ルールを持つ。標準ライブラリだけを使う。
package domain

import (
	"errors"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"
)

// MinPayment は、値引きの後に残す、カードで支払う額の下限。決済代行会社は、これより小さい額を扱えない。
const MinPayment = 100

const (
	maxPercent = 90
	maxYen     = 100_000_000
	maxUses    = 1_000_000_000
)

var (
	ErrCodeTaken      = errors.New("このコードはすでに使われています")
	ErrCouponNotFound = errors.New("クーポンが見つかりません")
)

// Invalid は、クーポンの内容の誤り。
type Invalid string

func (e Invalid) Error() string { return string(e) }

// Coupon は1つのクーポン。値引きは、出した店舗かモールが負担する。
type Coupon struct {
	ID     string
	ShopID string // モールのクーポンでは空
	Code   string
	Name   string
	// Amount か Percent のどちらかを使う。
	Amount      int64
	Percent     int64
	MaxDiscount int64 // 0 なら上限なし
	MinPurchase int64
	StartsAt    time.Time
	EndsAt      time.Time
	UsageLimit  int64 // 0 なら限らない
	PerMember   int64
	Listed      bool
	Stopped     bool
	Used        int64
	CreatedAt   time.Time
}

var codeForm = regexp.MustCompile(`^[A-Z0-9]{4,20}$`)

// NormalizeCode は、お客さまが入力したコードを、保存している形に揃える。
func NormalizeCode(s string) string { return strings.ToUpper(strings.TrimSpace(s)) }

// NewCoupon は内容を確かめて、クーポンを作る。
func NewCoupon(c Coupon, now time.Time) (*Coupon, error) {
	c.Code, c.Name = NormalizeCode(c.Code), strings.TrimSpace(c.Name)
	n := utf8.RuneCountInString(c.Name)
	switch {
	case !codeForm.MatchString(c.Code):
		return nil, Invalid("コードは、4から20文字の英字と数字にしてください")
	case n < 1 || n > 50:
		return nil, Invalid("名前は1から50文字にしてください")
	case (c.Amount != 0) == (c.Percent != 0):
		return nil, Invalid("値引きの額か割合の、どちらかを入れてください")
	case c.Amount < 0 || c.Amount > maxYen || c.MinPurchase < 0 || c.MinPurchase > maxYen || c.MaxDiscount < 0 || c.MaxDiscount > maxYen:
		return nil, Invalid("金額が正しくありません")
	case c.Percent < 0 || c.Percent > maxPercent:
		return nil, Invalid("割合は1から90%にしてください")
	case c.Amount != 0 && c.MaxDiscount != 0:
		return nil, Invalid("値引きの上限は、割合のときだけ決められます")
	case c.MinPurchase-c.discount(c.MinPurchase) < MinPayment:
		return nil, Invalid("使える買い上げの額は、値引きの後に100円以上が残るようにしてください")
	case !c.EndsAt.After(c.StartsAt) || !c.EndsAt.After(now):
		return nil, Invalid("使える期間が正しくありません")
	case c.UsageLimit < 0 || c.UsageLimit > maxUses || c.PerMember < 1 || c.PerMember > maxUses:
		return nil, Invalid("使える回数が正しくありません")
	}
	return &c, nil
}

// discount は、対象の商品の合計に対する値引きを返す。1円に満たない分は切り捨てる。
func (c *Coupon) discount(items int64) int64 {
	if c.Amount > 0 {
		return c.Amount
	}
	d := items * c.Percent / 100
	if c.MaxDiscount > 0 {
		d = min(d, c.MaxDiscount)
	}
	return d
}

// Issue は、クーポンを使えない理由。
type Issue string

const (
	IssueNone        Issue = ""
	IssueNotFound    Issue = "not_found"
	IssueMinPurchase Issue = "min_purchase"
	IssueUsedUp      Issue = "used_up"
)

// issue は、このクーポンを使えるかを確かめる。memberUses は、この会員が使った回数。
func (c *Coupon) issue(items, memberUses int64, now time.Time) Issue {
	switch {
	case c.Stopped || now.Before(c.StartsAt) || !now.Before(c.EndsAt):
		return IssueNotFound
	case (c.UsageLimit > 0 && c.Used >= c.UsageLimit) || memberUses >= c.PerMember:
		return IssueUsedUp
	case items == 0 || items < c.MinPurchase:
		return IssueMinPurchase
	}
	return IssueNone
}
