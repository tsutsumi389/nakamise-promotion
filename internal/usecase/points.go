package usecase

import (
	"context"
	"time"
	"uuid"

	"github.com/tsutsumi389/nakamise-service-kit/authn"

	"github.com/tsutsumi389/nakamise-promotion/internal/domain"
)

// Points は、会員に自分のポイントを見せる。
type Points struct{ Store Store }

func (u Points) Wallet(ctx context.Context) (domain.Wallet, error) {
	me, err := member(ctx)
	if err != nil {
		return nil, err
	}
	return u.Store.Wallet(ctx, me, time.Now())
}

func (u Points) Entries(ctx context.Context, before string, limit int) ([]domain.Entry, error) {
	me, err := member(ctx)
	if err != nil {
		return nil, err
	}
	return u.Store.ListEntries(ctx, me, before, limit)
}

func member(ctx context.Context) (string, error) {
	if err := authn.RequireKind(ctx, authn.KindMember); err != nil {
		return "", err
	}
	p, _ := authn.FromContext(ctx)
	return p.Subject, nil
}

// SellerOrderCanceled は、取り消した店舗の分のポイントとクーポンを戻す。
func SellerOrderCanceled(ctx context.Context, tx Tx, orderID, shopID string, points int64, at time.Time) error {
	h, err := lockHold(ctx, tx, orderID)
	if err != nil || h == nil {
		return err
	}
	if h.Cancel(shopID) {
		if err := tx.AddCouponUse(ctx, h.CouponID, -1); err != nil {
			return err
		}
	}
	if err := tx.SaveHold(ctx, h); err != nil {
		return err
	}
	return give(ctx, tx, h.Buyer, domain.EntryReturned, points, orderID, at)
}

// ReturnCompleted は、返品した分のポイントを戻す。すでに渡したポイントのうち、返金した額の分は減らす。
func ReturnCompleted(ctx context.Context, tx Tx, orderID, sellerOrderID string, refundYen, points int64, at time.Time) error {
	if points > 0 {
		h, err := lockHold(ctx, tx, orderID)
		if err != nil {
			return err
		}
		if h == nil {
			return domain.ErrNotHeld
		}
		if err := give(ctx, tx, h.Buyer, domain.EntryReturned, points, orderID, at); err != nil {
			return err
		}
	}
	if refundYen == 0 {
		return nil
	}
	e, err := tx.RefundEarning(ctx, sellerOrderID, orderID, refundYen)
	if err != nil || !e.Done || e.Granted <= e.Due() {
		return err
	}
	if err := tx.LockMember(ctx, e.Buyer); err != nil {
		return err
	}
	w, err := tx.Wallet(ctx, e.Buyer, time.Now())
	if err != nil {
		return err
	}
	// もう使われていたら、残っている分だけを減らす。
	taken := w.Take(e.Granted - e.Due())
	if n := domain.Wallet(taken).Balance(); n > 0 {
		if err := tx.TakeLots(ctx, taken); err != nil {
			return err
		}
		if err := tx.AddEntry(ctx, entry(e.Buyer, domain.EntryCorrected, -n, orderID, at)); err != nil {
			return err
		}
	}
	return tx.SetGranted(ctx, sellerOrderID, e.Due())
}

// give は、いまから1年使えるポイントを渡す。
func give(ctx context.Context, tx Tx, buyer string, kind domain.EntryKind, points int64, orderID string, at time.Time) error {
	if points == 0 {
		return nil
	}
	if err := tx.AddLot(ctx, buyer, domain.Lot{ID: uuid.NewV7().String(), Remaining: points, ExpiresAt: at.Add(domain.Validity)}); err != nil {
		return err
	}
	return tx.AddEntry(ctx, entry(buyer, kind, points, orderID, at))
}
