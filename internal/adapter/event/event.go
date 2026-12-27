// Package event は、ポイントのもとになる注文、配達、取消、返品のイベントを受ける。
package event

import (
	"context"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgtype"
	fulfillmentv1 "github.com/tsutsumi389/nakamise-contracts/gen/go/nakamise/fulfillment/v1"
	orderv1 "github.com/tsutsumi389/nakamise-contracts/gen/go/nakamise/order/v1"
	"github.com/tsutsumi389/nakamise-service-kit/event"

	"github.com/tsutsumi389/nakamise-promotion/internal/adapter/postgres"
	"github.com/tsutsumi389/nakamise-promotion/internal/adapter/postgres/sqlcgen"
	"github.com/tsutsumi389/nakamise-promotion/internal/usecase"
)

func Subscribe(s *event.Subscriber) {
	event.On(s, func(ctx context.Context, tx pgx.Tx, _ event.Meta, e *orderv1.OrderConfirmed) error {
		for _, so := range e.GetSellerOrders() {
			if err := sqlcgen.New(tx).ConfirmEarning(ctx, sqlcgen.ConfirmEarningParams{
				SellerOrderID: so.GetId(), OrderID: e.GetOrderId(), Buyer: e.GetBuyerSubject(),
				CashYen: so.GetTotalYen() - so.GetMallDiscountYen() - so.GetPoints(),
			}); err != nil {
				return err
			}
		}
		return nil
	})
	event.On(s, func(ctx context.Context, tx pgx.Tx, m event.Meta, e *fulfillmentv1.ShipmentDelivered) error {
		return sqlcgen.New(tx).DeliverEarning(ctx, sqlcgen.DeliverEarningParams{
			SellerOrderID: e.GetSellerOrderId(), OrderID: e.GetOrderId(), DeliveredAt: pgtype.Timestamptz{Time: m.OccurredAt, Valid: true},
		})
	})
	event.On(s, func(ctx context.Context, tx pgx.Tx, m event.Meta, e *orderv1.SellerOrderCanceled) error {
		if err := sqlcgen.New(tx).CancelEarning(ctx, sqlcgen.CancelEarningParams{SellerOrderID: e.GetSellerOrderId(), OrderID: e.GetOrderId()}); err != nil {
			return err
		}
		return usecase.SellerOrderCanceled(ctx, postgres.WithTx(tx), e.GetOrderId(), m.ShopID, e.GetPoints(), m.OccurredAt)
	})
	event.On(s, func(ctx context.Context, tx pgx.Tx, m event.Meta, e *orderv1.ReturnCompleted) error {
		return usecase.ReturnCompleted(ctx, postgres.WithTx(tx), e.GetOrderId(), e.GetSellerOrderId(), e.GetRefundYen(), e.GetPoints(), m.OccurredAt)
	})
}
