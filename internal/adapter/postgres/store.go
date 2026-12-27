// Package postgres はクーポンとポイントを PostgreSQL に保存する。
package postgres

import (
	"context"
	"errors"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/tsutsumi389/nakamise-service-kit/audit"
	kitpg "github.com/tsutsumi389/nakamise-service-kit/postgres"

	"github.com/tsutsumi389/nakamise-promotion/internal/adapter/postgres/sqlcgen"
	"github.com/tsutsumi389/nakamise-promotion/internal/domain"
	"github.com/tsutsumi389/nakamise-promotion/internal/usecase"
)

// Store は usecase.Store の実装。
type Store struct {
	reader
	pool *pgxpool.Pool
}

func NewStore(pool *pgxpool.Pool) *Store {
	return &Store{reader: reader{q: sqlcgen.New(pool)}, pool: pool}
}

func (s *Store) InTx(ctx context.Context, fn func(usecase.Tx) error) error {
	return kitpg.InTx(ctx, s.pool, func(tx pgx.Tx) error { return fn(WithTx(tx)) })
}

// WithTx は、すでに始まっているトランザクションの中で使う usecase.Tx を返す。
func WithTx(tx pgx.Tx) usecase.Tx {
	return &txStore{reader: reader{q: sqlcgen.New(tx), lock: true}, tx: tx}
}

func (s *Store) ListCoupons(ctx context.Context, shopID, before string, limit int) ([]*domain.Coupon, error) {
	return coupons(s.q.ListCoupons(ctx, sqlcgen.ListCouponsParams{ShopID: shopID, Before: before, MaxRows: int32(limit)}))
}

func (s *Store) AvailableCoupons(ctx context.Context, shopIDs []string, now time.Time) ([]*domain.Coupon, error) {
	return coupons(s.q.ListAvailableCoupons(ctx, sqlcgen.ListAvailableCouponsParams{ShopIds: shopIDs, Now: now}))
}

func (s *Store) ListEntries(ctx context.Context, buyer, before string, limit int) ([]domain.Entry, error) {
	rows, err := s.q.ListEntries(ctx, sqlcgen.ListEntriesParams{Buyer: buyer, Before: before, MaxRows: int32(limit)})
	if err != nil {
		return nil, err
	}
	res := make([]domain.Entry, len(rows))
	for i, r := range rows {
		res[i] = domain.Entry{ID: r.ID, Buyer: r.Buyer, Kind: domain.EntryKind(r.Kind), Points: r.Points, OrderID: r.OrderID, At: r.OccurredAt}
	}
	return res, nil
}

func (s *Store) ExpiredHolds(ctx context.Context, now time.Time) ([]string, error) {
	return s.q.ListExpiredHolds(ctx, now)
}

func (s *Store) EarningsToGrant(ctx context.Context, deliveredBy time.Time) ([]string, error) {
	return s.q.ListEarningsToGrant(ctx, deliveredBy)
}

func (s *Store) MembersWithExpiredPoints(ctx context.Context, now time.Time) ([]string, error) {
	return s.q.ListMembersWithExpiredLots(ctx, now)
}

// reader は usecase.Reader の実装。
type reader struct {
	q    *sqlcgen.Queries
	lock bool
}

func (r reader) Coupon(ctx context.Context, code string) (*domain.Coupon, error) {
	find := r.q.FindCoupon
	if r.lock {
		find = r.q.LockCoupon
	}
	c, err := find(ctx, code)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return coupon(c), nil
}

func (r reader) MemberUses(ctx context.Context, buyer, couponID string) (int64, error) {
	id, err := optionalID(couponID)
	if err != nil {
		return 0, err
	}
	return r.q.CountMemberUses(ctx, sqlcgen.CountMemberUsesParams{Buyer: buyer, CouponID: id})
}

func (r reader) Wallet(ctx context.Context, buyer string, now time.Time) (domain.Wallet, error) {
	rows, err := r.q.ListLots(ctx, sqlcgen.ListLotsParams{Buyer: buyer, Now: now})
	if err != nil {
		return nil, err
	}
	w := make(domain.Wallet, len(rows))
	for i, l := range rows {
		w[i] = domain.Lot{ID: l.ID, Remaining: l.Remaining, ExpiresAt: l.ExpiresAt}
	}
	return w, nil
}

type txStore struct {
	reader
	tx pgx.Tx
}

func (t *txStore) AddCoupon(ctx context.Context, c *domain.Coupon) error {
	row, err := t.q.InsertCoupon(ctx, sqlcgen.InsertCouponParams{
		ID: c.ID, ShopID: c.ShopID, Code: c.Code, Name: c.Name, AmountYen: c.Amount, Percent: int32(c.Percent), MaxDiscountYen: c.MaxDiscount,
		MinPurchaseYen: c.MinPurchase, StartsAt: c.StartsAt, EndsAt: c.EndsAt, UsageLimit: c.UsageLimit, PerMemberLimit: c.PerMember, Listed: c.Listed,
	})
	if errors.Is(err, pgx.ErrNoRows) {
		return domain.ErrCodeTaken
	}
	if err != nil {
		return err
	}
	*c = *coupon(row)
	return nil
}

func (t *txStore) StopCoupon(ctx context.Context, shopID, id string) (*domain.Coupon, error) {
	row, err := t.q.StopCoupon(ctx, sqlcgen.StopCouponParams{ShopID: shopID, ID: id})
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, domain.ErrCouponNotFound
	}
	if err != nil {
		return nil, err
	}
	return coupon(row), nil
}

func (t *txStore) AddCouponUse(ctx context.Context, couponID string, delta int64) error {
	return t.q.AddCouponUse(ctx, sqlcgen.AddCouponUseParams{ID: couponID, Delta: delta})
}

func (t *txStore) LockMember(ctx context.Context, buyer string) error {
	return t.q.LockMember(ctx, buyer)
}

func (t *txStore) Hold(ctx context.Context, orderID string) (*domain.Hold, error) {
	r, err := t.q.GetHold(ctx, orderID)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	shops, err := t.q.ListHoldShops(ctx, orderID)
	if err != nil {
		return nil, err
	}
	h := &domain.Hold{OrderID: r.OrderID, Buyer: r.Buyer, CouponID: r.CouponID.String(), CouponActive: r.CouponActive, Status: domain.HoldStatus(r.Status), ExpiresAt: r.ExpiresAt}
	for _, s := range shops {
		h.Shops = append(h.Shops, domain.ShopDiscount{ShopID: s.ShopID, Shop: s.DiscountYen, Mall: s.MallDiscountYen, Points: s.Points, Canceled: s.Canceled})
	}
	return h, nil
}

func (t *txStore) CouponName(ctx context.Context, couponID string) (string, error) {
	return t.q.GetCouponName(ctx, couponID)
}

func (t *txStore) AddHold(ctx context.Context, h *domain.Hold, taken []domain.Lot) error {
	id, err := optionalID(h.CouponID)
	if err != nil {
		return err
	}
	if err := t.q.InsertHold(ctx, sqlcgen.InsertHoldParams{OrderID: h.OrderID, Buyer: h.Buyer, CouponID: id, CouponActive: h.CouponActive, ExpiresAt: h.ExpiresAt}); err != nil {
		return err
	}
	for i, s := range h.Shops {
		if err := t.q.InsertHoldShop(ctx, sqlcgen.InsertHoldShopParams{
			OrderID: h.OrderID, Position: int32(i), ShopID: s.ShopID, DiscountYen: s.Shop, MallDiscountYen: s.Mall, Points: s.Points,
		}); err != nil {
			return err
		}
	}
	for _, l := range taken {
		if err := t.q.InsertHoldLot(ctx, sqlcgen.InsertHoldLotParams{OrderID: h.OrderID, LotID: l.ID, Points: l.Remaining}); err != nil {
			return err
		}
	}
	return nil
}

func (t *txStore) SaveHold(ctx context.Context, h *domain.Hold) error {
	for _, s := range h.Shops {
		if s.Canceled {
			if err := t.q.CancelHoldShop(ctx, sqlcgen.CancelHoldShopParams{OrderID: h.OrderID, ShopID: s.ShopID}); err != nil {
				return err
			}
		}
	}
	return t.q.SetHold(ctx, sqlcgen.SetHoldParams{OrderID: h.OrderID, Status: string(h.Status), CouponActive: h.CouponActive})
}

func (t *txStore) RestorePoints(ctx context.Context, h *domain.Hold) error {
	if err := t.q.RestoreLots(ctx, h.OrderID); err != nil {
		return err
	}
	return t.q.DeleteUsedEntry(ctx, sqlcgen.DeleteUsedEntryParams{Buyer: h.Buyer, OrderID: h.OrderID})
}

func (t *txStore) AddLot(ctx context.Context, buyer string, l domain.Lot) error {
	return t.q.InsertLot(ctx, sqlcgen.InsertLotParams{ID: l.ID, Buyer: buyer, Remaining: l.Remaining, ExpiresAt: l.ExpiresAt})
}

func (t *txStore) TakeLots(ctx context.Context, taken []domain.Lot) error {
	for _, l := range taken {
		if err := t.q.TakeLot(ctx, sqlcgen.TakeLotParams{ID: l.ID, Points: l.Remaining}); err != nil {
			return err
		}
	}
	return nil
}

func (t *txStore) ExpireLots(ctx context.Context, buyer string, now time.Time) ([]domain.Lot, error) {
	rows, err := t.q.ExpireLots(ctx, sqlcgen.ExpireLotsParams{Buyer: buyer, Now: now})
	if err != nil {
		return nil, err
	}
	res := make([]domain.Lot, len(rows))
	for i, r := range rows {
		res[i] = domain.Lot{Remaining: r.Remaining, ExpiresAt: r.ExpiresAt}
	}
	return res, nil
}

func (t *txStore) AddEntry(ctx context.Context, e domain.Entry) error {
	return t.q.InsertEntry(ctx, sqlcgen.InsertEntryParams{ID: e.ID, Buyer: e.Buyer, Kind: string(e.Kind), Points: e.Points, OrderID: e.OrderID, OccurredAt: e.At})
}

func (t *txStore) LockEarning(ctx context.Context, sellerOrderID string) (*domain.Earning, error) {
	return earning(t.q.LockEarning(ctx, sellerOrderID))
}

func (t *txStore) RefundEarning(ctx context.Context, sellerOrderID, orderID string, yen int64) (*domain.Earning, error) {
	return earning(t.q.RefundEarning(ctx, sqlcgen.RefundEarningParams{SellerOrderID: sellerOrderID, OrderID: orderID, RefundedYen: yen}))
}

func (t *txStore) SetGranted(ctx context.Context, sellerOrderID string, points int64) error {
	return t.q.SetGranted(ctx, sqlcgen.SetGrantedParams{SellerOrderID: sellerOrderID, Granted: points})
}

func (t *txStore) Audit(ctx context.Context, c *domain.Coupon, action string) error {
	return audit.Record(ctx, t.tx, audit.Entry{ShopID: c.ShopID, Action: action, Target: c.ID, Detail: map[string]any{"code": c.Code, "amount_yen": c.Amount, "percent": c.Percent}})
}

func earning(r sqlcgen.Earning, err error) (*domain.Earning, error) {
	if err != nil {
		return nil, err
	}
	return &domain.Earning{
		SellerOrderID: r.SellerOrderID, OrderID: r.OrderID, Buyer: r.Buyer, Cash: r.CashYen, Refunded: r.RefundedYen,
		Granted: r.Granted.Int64, Done: r.Granted.Valid, Canceled: r.Canceled,
	}, nil
}

func coupons(rows []sqlcgen.Coupon, err error) ([]*domain.Coupon, error) {
	if err != nil {
		return nil, err
	}
	res := make([]*domain.Coupon, len(rows))
	for i, r := range rows {
		res[i] = coupon(r)
	}
	return res, nil
}

func coupon(r sqlcgen.Coupon) *domain.Coupon {
	return &domain.Coupon{
		ID: r.ID, ShopID: r.ShopID, Code: r.Code, Name: r.Name, Amount: r.AmountYen, Percent: int64(r.Percent), MaxDiscount: r.MaxDiscountYen,
		MinPurchase: r.MinPurchaseYen, StartsAt: r.StartsAt, EndsAt: r.EndsAt, UsageLimit: r.UsageLimit, PerMember: r.PerMemberLimit,
		Listed: r.Listed, Stopped: r.Stopped, Used: r.UsedCount, CreatedAt: r.CreatedAt,
	}
}

// optionalID は、空なら NULL にする。
func optionalID(s string) (id pgtype.UUID, err error) {
	if s != "" {
		err = id.Scan(s)
	}
	return id, err
}
