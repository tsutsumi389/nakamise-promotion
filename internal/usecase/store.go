// Package usecase は、操作と定期処理を1ファイルに1つずつ持つ。
package usecase

import (
	"context"
	"time"

	"github.com/tsutsumi389/nakamise-promotion/internal/domain"
)

// Store はクーポンとポイントの保存先。実装は adapter/postgres にある。
type Store interface {
	Reader
	InTx(ctx context.Context, fn func(Tx) error) error
	ListCoupons(ctx context.Context, shopID, before string, limit int) ([]*domain.Coupon, error)
	// AvailableCoupons は、いま使えて一覧に載せるクーポンを返す。モールのものは店舗IDを空で表す。
	AvailableCoupons(ctx context.Context, shopIDs []string, now time.Time) ([]*domain.Coupon, error)
	ListEntries(ctx context.Context, buyer, before string, limit int) ([]domain.Entry, error)

	ExpiredHolds(ctx context.Context, now time.Time) ([]string, error)
	EarningsToGrant(ctx context.Context, deliveredBy time.Time) ([]string, error)
	MembersWithExpiredPoints(ctx context.Context, now time.Time) ([]string, error)
}

// Reader は、値引きの計算に使う読み取り。
type Reader interface {
	// Coupon はコードのクーポンを返す。なければ nil を返す。Tx の中では占有する。
	Coupon(ctx context.Context, code string) (*domain.Coupon, error)
	MemberUses(ctx context.Context, buyer, couponID string) (int64, error)
	Wallet(ctx context.Context, buyer string, now time.Time) (domain.Wallet, error)
}

// Tx はトランザクションの中でできること。
type Tx interface {
	Reader
	AddCoupon(ctx context.Context, c *domain.Coupon) error
	StopCoupon(ctx context.Context, shopID, id string) (*domain.Coupon, error)
	AddCouponUse(ctx context.Context, couponID string, delta int64) error

	// LockMember は、会員のポイントと押さえた値引きの変更を1つずつにする。
	LockMember(ctx context.Context, buyer string) error
	// Hold は、注文の押さえた値引きを返す。なければ nil を返す。
	Hold(ctx context.Context, orderID string) (*domain.Hold, error)
	CouponName(ctx context.Context, couponID string) (string, error)
	AddHold(ctx context.Context, h *domain.Hold, taken []domain.Lot) error
	SaveHold(ctx context.Context, h *domain.Hold) error
	// RestorePoints は、押さえたポイントを元の期限のまま戻し、使った記録を消す。
	RestorePoints(ctx context.Context, h *domain.Hold) error

	AddLot(ctx context.Context, buyer string, l domain.Lot) error
	TakeLots(ctx context.Context, taken []domain.Lot) error
	// ExpireLots は、期限の過ぎたポイントを消して、消した分を返す。
	ExpireLots(ctx context.Context, buyer string, now time.Time) ([]domain.Lot, error)
	AddEntry(ctx context.Context, e domain.Entry) error

	LockEarning(ctx context.Context, sellerOrderID string) (*domain.Earning, error)
	// RefundEarning は返金した額を加えて、加えた後のものを返す。
	RefundEarning(ctx context.Context, sellerOrderID, orderID string, yen int64) (*domain.Earning, error)
	SetGranted(ctx context.Context, sellerOrderID string, points int64) error

	// Audit は、クーポンの操作を記録する。
	Audit(ctx context.Context, c *domain.Coupon, action string) error
}
