package usecase

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/tsutsumi389/nakamise-promotion/internal/domain"
)

// Sweep は、時間がたつと起きることを進める。複数台で動かしてもよい。
type Sweep struct {
	Store Store
	// EarnAfter は、配達からポイントを渡すまでの長さ。返品を受け付ける期間に合わせる。
	EarnAfter time.Duration
	Interval  time.Duration
	Log       *slog.Logger
}

// Run は ctx が終わるまで続ける。
func (u Sweep) Run(ctx context.Context) error {
	for {
		if err := u.Once(ctx, time.Now()); err != nil && ctx.Err() == nil {
			u.Log.ErrorContext(ctx, "処理できないクーポンかポイントがありました。後でやり直します", "error", err)
		}
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(u.Interval):
		}
	}
}

// Once は、期限の過ぎた値引きを戻し、ポイントを渡し、期限の過ぎたポイントを消す。1件で失敗しても、残りは進める。
func (u Sweep) Once(ctx context.Context, now time.Time) error {
	holds, err := u.Store.ExpiredHolds(ctx, now)
	errs := []error{err, u.each(ctx, holds, func(tx Tx, orderID string) error {
		h, err := lockHold(ctx, tx, orderID)
		if err != nil || h == nil || h.Status != domain.Held {
			return err
		}
		return release(ctx, tx, h)
	})}
	earnings, err := u.Store.EarningsToGrant(ctx, now.Add(-u.EarnAfter))
	errs = append(errs, err, u.each(ctx, earnings, func(tx Tx, id string) error {
		e, err := tx.LockEarning(ctx, id)
		if err != nil || e.Done || e.Canceled {
			return err
		}
		if err := give(ctx, tx, e.Buyer, domain.EntryEarned, e.Due(), e.OrderID, now); err != nil {
			return err
		}
		return tx.SetGranted(ctx, id, e.Due())
	}))
	members, err := u.Store.MembersWithExpiredPoints(ctx, now)
	return errors.Join(append(errs, err, u.each(ctx, members, func(tx Tx, buyer string) error {
		if err := tx.LockMember(ctx, buyer); err != nil {
			return err
		}
		lots, err := tx.ExpireLots(ctx, buyer, now)
		if err != nil {
			return err
		}
		for _, l := range lots {
			if err := tx.AddEntry(ctx, entry(buyer, domain.EntryExpired, -l.Remaining, "", l.ExpiresAt)); err != nil {
				return err
			}
		}
		return nil
	}))...)
}

func (u Sweep) each(ctx context.Context, ids []string, fn func(Tx, string) error) error {
	var errs []error
	for _, id := range ids {
		errs = append(errs, u.Store.InTx(ctx, func(tx Tx) error { return fn(tx, id) }))
	}
	return errors.Join(errs...)
}
