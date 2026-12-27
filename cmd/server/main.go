// server は promotion を起動する。
package main

import (
	"fmt"
	"net/http"
	"time"

	"connectrpc.com/connect"
	"github.com/tsutsumi389/nakamise-contracts/gen/go/nakamise/promotion/v1/promotionv1connect"
	"github.com/tsutsumi389/nakamise-service-kit/app"
	"github.com/tsutsumi389/nakamise-service-kit/config"
	kitevent "github.com/tsutsumi389/nakamise-service-kit/event"

	"github.com/tsutsumi389/nakamise-promotion/db"
	"github.com/tsutsumi389/nakamise-promotion/internal/adapter/event"
	"github.com/tsutsumi389/nakamise-promotion/internal/adapter/postgres"
	"github.com/tsutsumi389/nakamise-promotion/internal/adapter/rpc"
	"github.com/tsutsumi389/nakamise-promotion/internal/usecase"
)

func main() {
	app.Main("promotion", db.Migrations(), func(a *app.App) error {
		after, err := time.ParseDuration(config.Get("EARN_AFTER", "336h"))
		if err != nil || after < 0 {
			return fmt.Errorf("EARN_AFTER が正しくありません: %q", config.Get("EARN_AFTER", ""))
		}
		return setup(a, after, 5*time.Second)
	})
}

// setup はAPI、イベントの処理、定期処理を組み立てる。
func setup(a *app.App, earnAfter, interval time.Duration) error {
	store := postgres.NewStore(a.DB)
	h := &rpc.Handler{Coupons: usecase.Coupons{Store: store}, Points: usecase.Points{Store: store}, Discounts: usecase.Discounts{Store: store}}
	a.Server.Handle(func(opts ...connect.HandlerOption) (string, http.Handler) {
		return promotionv1connect.NewPromotionServiceHandler(h, opts...)
	})
	sub := kitevent.NewSubscriber(a.Name, a.DB, a.JS, a.Log)
	event.Subscribe(sub)
	a.Go(sub.Run)
	a.Go(usecase.Sweep{Store: store, EarnAfter: earnAfter, Interval: interval, Log: a.Log}.Run)
	return nil
}
