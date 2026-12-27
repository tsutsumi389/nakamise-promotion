package usecase

import (
	"context"
	"time"
	"uuid"

	"github.com/tsutsumi389/nakamise-service-kit/authn"

	"github.com/tsutsumi389/nakamise-promotion/internal/domain"
)

// Discounts は、注文の値引きを計算し、クーポンとポイントを押さえる。order だけが使う。
type Discounts struct{ Store Store }

// Quote は値引きを計算する。何も保存しない。
func (u Discounts) Quote(ctx context.Context, r domain.Request) (domain.Discount, error) {
	if err := authn.RequireKind(ctx, authn.KindService); err != nil {
		return domain.Discount{}, err
	}
	d, _, _, err := calculate(ctx, u.Store, r, time.Now())
	return d, err
}

// Hold は、クーポンとポイントを注文のために押さえる。同じ注文では、最初に押さえたものを返す。
func (u Discounts) Hold(ctx context.Context, orderID string, r domain.Request, ttl time.Duration) (d domain.Discount, err error) {
	if err := authn.RequireKind(ctx, authn.KindService); err != nil {
		return d, err
	}
	err = u.Store.InTx(ctx, func(tx Tx) error {
		if err := tx.LockMember(ctx, r.Buyer); err != nil {
			return err
		}
		h, err := tx.Hold(ctx, orderID)
		if err != nil {
			return err
		}
		if h != nil {
			if h.Status == domain.Released || h.Buyer != r.Buyer {
				return domain.ErrUnavailable
			}
			d.Shops = h.Shops
			if h.CouponID != "" {
				d.CouponName, err = tx.CouponName(ctx, h.CouponID)
			}
			return err
		}
		now := time.Now()
		var c *domain.Coupon
		var w domain.Wallet
		if d, c, w, err = calculate(ctx, tx, r, now); err != nil {
			return err
		}
		if d.Issue != domain.IssueNone || r.Points > d.MaxPoints {
			return domain.ErrUnavailable
		}
		h = &domain.Hold{OrderID: orderID, Buyer: r.Buyer, Status: domain.Held, ExpiresAt: now.Add(ttl), Shops: d.Shops}
		if c != nil {
			h.CouponID, h.CouponActive = c.ID, true
			if err := tx.AddCouponUse(ctx, c.ID, 1); err != nil {
				return err
			}
		}
		taken := w.Take(r.Points)
		if err := tx.TakeLots(ctx, taken); err != nil {
			return err
		}
		if err := tx.AddHold(ctx, h, taken); err != nil || r.Points == 0 {
			return err
		}
		return tx.AddEntry(ctx, entry(r.Buyer, domain.EntryUsed, -r.Points, orderID, now))
	})
	return d, err
}

// Confirm は押さえた期限をなくす。
func (u Discounts) Confirm(ctx context.Context, orderID string) error {
	return u.change(ctx, orderID, func(tx Tx, h *domain.Hold) error {
		if h == nil {
			return domain.ErrNotHeld
		}
		if h.Status == domain.Released {
			return domain.ErrUnavailable
		}
		h.Status = domain.Confirmed
		return tx.SaveHold(ctx, h)
	})
}

// Release は、成立しなかった注文の分を戻す。
func (u Discounts) Release(ctx context.Context, orderID string) error {
	return u.change(ctx, orderID, func(tx Tx, h *domain.Hold) error {
		if h == nil {
			return nil
		}
		return release(ctx, tx, h)
	})
}

func (u Discounts) change(ctx context.Context, orderID string, fn func(Tx, *domain.Hold) error) error {
	if err := authn.RequireKind(ctx, authn.KindService); err != nil {
		return err
	}
	return u.Store.InTx(ctx, func(tx Tx) error {
		h, err := lockHold(ctx, tx, orderID)
		if err != nil {
			return err
		}
		return fn(tx, h)
	})
}

// lockHold は、会員を占有してから、押さえた値引きを読み直す。
func lockHold(ctx context.Context, tx Tx, orderID string) (*domain.Hold, error) {
	h, err := tx.Hold(ctx, orderID)
	if err != nil || h == nil {
		return nil, err
	}
	if err := tx.LockMember(ctx, h.Buyer); err != nil {
		return nil, err
	}
	return tx.Hold(ctx, orderID)
}

func release(ctx context.Context, tx Tx, h *domain.Hold) error {
	if h.Status == domain.Released {
		return nil
	}
	if h.CouponActive {
		if err := tx.AddCouponUse(ctx, h.CouponID, -1); err != nil {
			return err
		}
	}
	h.Status, h.CouponActive = domain.Released, false
	if err := tx.RestorePoints(ctx, h); err != nil {
		return err
	}
	return tx.SaveHold(ctx, h)
}

func calculate(ctx context.Context, s Reader, r domain.Request, now time.Time) (d domain.Discount, c *domain.Coupon, w domain.Wallet, err error) {
	var uses int64
	if r.Code != "" {
		if c, err = s.Coupon(ctx, domain.NormalizeCode(r.Code)); err != nil {
			return d, nil, nil, err
		}
	}
	if c != nil {
		if uses, err = s.MemberUses(ctx, r.Buyer, c.ID); err != nil {
			return d, nil, nil, err
		}
	}
	if w, err = s.Wallet(ctx, r.Buyer, now); err != nil {
		return d, nil, nil, err
	}
	return domain.Calculate(r, c, uses, w.Balance(), now), c, w, nil
}

func entry(buyer string, kind domain.EntryKind, points int64, orderID string, at time.Time) domain.Entry {
	return domain.Entry{ID: uuid.NewV7().String(), Buyer: buyer, Kind: kind, Points: points, OrderID: orderID, At: at}
}
