package usecase

import (
	"context"
	"time"
	"uuid"

	"github.com/tsutsumi389/nakamise-service-kit/authn"

	"github.com/tsutsumi389/nakamise-promotion/internal/domain"
)

const roleAdmin = "admin"

// Coupons はクーポンを作り、止め、一覧を返す。
type Coupons struct{ Store Store }

func (u Coupons) Create(ctx context.Context, c domain.Coupon) (*domain.Coupon, error) {
	if err := requireOwner(ctx, c.ShopID); err != nil {
		return nil, err
	}
	c.ID = uuid.NewV7().String()
	res, err := domain.NewCoupon(c, time.Now())
	if err != nil {
		return nil, err
	}
	return res, u.Store.InTx(ctx, func(tx Tx) error {
		if err := tx.AddCoupon(ctx, res); err != nil {
			return err
		}
		return tx.Audit(ctx, res, "coupon.create")
	})
}

func (u Coupons) Stop(ctx context.Context, shopID, id string) (c *domain.Coupon, err error) {
	if err := requireOwner(ctx, shopID); err != nil {
		return nil, err
	}
	err = u.Store.InTx(ctx, func(tx Tx) error {
		if c, err = tx.StopCoupon(ctx, shopID, id); err != nil {
			return err
		}
		return tx.Audit(ctx, c, "coupon.stop")
	})
	return c, err
}

func (u Coupons) List(ctx context.Context, shopID, before string, limit int) ([]*domain.Coupon, error) {
	var err error
	if shopID == "" {
		err = authn.RequireKind(ctx, authn.KindStaff)
	} else {
		err = authn.RequireShop(ctx, shopID)
	}
	if err != nil {
		return nil, err
	}
	return u.Store.ListCoupons(ctx, shopID, before, limit)
}

// Available は、いま使えるクーポンのうち、一覧に載せるものを返す。
func (u Coupons) Available(ctx context.Context, shopIDs []string) ([]*domain.Coupon, error) {
	return u.Store.AvailableCoupons(ctx, append([]string{""}, shopIDs...), time.Now())
}

// requireOwner は、クーポンを出す店舗か、モールのクーポンを扱う運営であることを確かめる。
func requireOwner(ctx context.Context, shopID string) error {
	if shopID == "" {
		return authn.RequireStaffRole(ctx, roleAdmin)
	}
	return authn.RequireSeller(ctx, shopID)
}
