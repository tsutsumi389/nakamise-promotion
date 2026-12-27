// Package rpc は、APIの要求と返答を業務の言葉に置き換える。
package rpc

import (
	"context"
	"errors"
	"time"
	"uuid"

	"connectrpc.com/connect"
	orderv1 "github.com/tsutsumi389/nakamise-contracts/gen/go/nakamise/order/v1"
	promotionv1 "github.com/tsutsumi389/nakamise-contracts/gen/go/nakamise/promotion/v1"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/tsutsumi389/nakamise-promotion/internal/domain"
	"github.com/tsutsumi389/nakamise-promotion/internal/usecase"
)

const (
	defaultPageSize = 50
	maxPageSize     = 100
	maxShops        = 50
	maxHold         = 24 * time.Hour
	maxYen          = 1_000_000_000_000
)

// Handler は PromotionService の実装。
type Handler struct {
	Coupons   usecase.Coupons
	Points    usecase.Points
	Discounts usecase.Discounts
}

func (h *Handler) ListAvailableCoupons(ctx context.Context, req *connect.Request[promotionv1.ListAvailableCouponsRequest]) (*connect.Response[promotionv1.ListAvailableCouponsResponse], error) {
	if len(req.Msg.GetShopIds()) > maxShops {
		return nil, invalid("店舗は50件までです")
	}
	list, err := h.Coupons.Available(ctx, req.Msg.GetShopIds())
	if err != nil {
		return nil, toError(err)
	}
	res := &promotionv1.ListAvailableCouponsResponse{}
	for _, c := range list {
		p := toProto(c)
		p.UsedCount = 0 // 使われた回数は、出した人だけに見せる
		p.Content.UsageLimit = 0
		res.Coupons = append(res.Coupons, p)
	}
	return connect.NewResponse(res), nil
}

func (h *Handler) GetPoints(ctx context.Context, _ *connect.Request[promotionv1.GetPointsRequest]) (*connect.Response[promotionv1.GetPointsResponse], error) {
	w, err := h.Points.Wallet(ctx)
	if err != nil {
		return nil, toError(err)
	}
	res := &promotionv1.GetPointsResponse{Balance: w.Balance()}
	if n, at := w.Expiring(); n > 0 {
		res.ExpiringPoints, res.ExpiresAt = n, timestamppb.New(at)
	}
	return connect.NewResponse(res), nil
}

func (h *Handler) ListPointEntries(ctx context.Context, req *connect.Request[promotionv1.ListPointEntriesRequest]) (*connect.Response[promotionv1.ListPointEntriesResponse], error) {
	before, size, err := page(req.Msg)
	if err != nil {
		return nil, err
	}
	list, err := h.Points.Entries(ctx, before, size+1)
	if err != nil {
		return nil, toError(err)
	}
	res := &promotionv1.ListPointEntriesResponse{}
	if len(list) > size {
		list = list[:size]
		res.NextPageToken = list[size-1].ID
	}
	for _, e := range list {
		res.Entries = append(res.Entries, &promotionv1.PointEntry{Id: e.ID, Kind: entryKinds[e.Kind], Points: e.Points, OrderId: e.OrderID, OccurredAt: timestamppb.New(e.At)})
	}
	return connect.NewResponse(res), nil
}

func (h *Handler) CreateCoupon(ctx context.Context, req *connect.Request[promotionv1.CreateCouponRequest]) (*connect.Response[promotionv1.CreateCouponResponse], error) {
	c := req.Msg.GetContent()
	if c.GetStartsAt().CheckValid() != nil || c.GetEndsAt().CheckValid() != nil {
		return nil, invalid("使える期間が正しくありません")
	}
	res, err := h.Coupons.Create(ctx, domain.Coupon{
		ShopID: req.Msg.GetShopId(), Code: c.GetCode(), Name: c.GetName(), Amount: c.GetAmountYen(), Percent: int64(c.GetPercent()), MaxDiscount: c.GetMaxDiscountYen(),
		MinPurchase: c.GetMinPurchaseYen(), StartsAt: c.GetStartsAt().AsTime(), EndsAt: c.GetEndsAt().AsTime(), UsageLimit: c.GetUsageLimit(), PerMember: c.GetPerMemberLimit(), Listed: c.GetListed(),
	})
	if err != nil {
		return nil, toError(err)
	}
	return connect.NewResponse(&promotionv1.CreateCouponResponse{Coupon: toProto(res)}), nil
}

func (h *Handler) ListCoupons(ctx context.Context, req *connect.Request[promotionv1.ListCouponsRequest]) (*connect.Response[promotionv1.ListCouponsResponse], error) {
	before, size, err := page(req.Msg)
	if err != nil {
		return nil, err
	}
	list, err := h.Coupons.List(ctx, req.Msg.GetShopId(), before, size+1)
	if err != nil {
		return nil, toError(err)
	}
	res := &promotionv1.ListCouponsResponse{}
	if len(list) > size {
		list = list[:size]
		res.NextPageToken = list[size-1].ID
	}
	for _, c := range list {
		res.Coupons = append(res.Coupons, toProto(c))
	}
	return connect.NewResponse(res), nil
}

func (h *Handler) StopCoupon(ctx context.Context, req *connect.Request[promotionv1.StopCouponRequest]) (*connect.Response[promotionv1.StopCouponResponse], error) {
	if !isID(req.Msg.GetCouponId()) {
		return nil, invalid("coupon_id が正しくありません")
	}
	c, err := h.Coupons.Stop(ctx, req.Msg.GetShopId(), req.Msg.GetCouponId())
	if err != nil {
		return nil, toError(err)
	}
	return connect.NewResponse(&promotionv1.StopCouponResponse{Coupon: toProto(c)}), nil
}

func (h *Handler) QuoteDiscount(ctx context.Context, req *connect.Request[promotionv1.QuoteDiscountRequest]) (*connect.Response[promotionv1.QuoteDiscountResponse], error) {
	in, err := input(req.Msg.GetInput())
	if err != nil {
		return nil, err
	}
	d, err := h.Discounts.Quote(ctx, in)
	if err != nil {
		return nil, toError(err)
	}
	return connect.NewResponse(&promotionv1.QuoteDiscountResponse{Discount: discount(d)}), nil
}

func (h *Handler) HoldDiscount(ctx context.Context, req *connect.Request[promotionv1.HoldDiscountRequest]) (*connect.Response[promotionv1.HoldDiscountResponse], error) {
	in, err := input(req.Msg.GetInput())
	if err != nil {
		return nil, err
	}
	ttl := time.Duration(req.Msg.GetTtlSeconds()) * time.Second
	if !isID(req.Msg.GetOrderId()) || ttl <= 0 || ttl > maxHold {
		return nil, invalid("order_id か ttl_seconds が正しくありません")
	}
	d, err := h.Discounts.Hold(ctx, req.Msg.GetOrderId(), in, ttl)
	if err != nil {
		return nil, toError(err)
	}
	return connect.NewResponse(&promotionv1.HoldDiscountResponse{Discount: discount(d)}), nil
}

func (h *Handler) ConfirmDiscount(ctx context.Context, req *connect.Request[promotionv1.ConfirmDiscountRequest]) (*connect.Response[promotionv1.ConfirmDiscountResponse], error) {
	if !isID(req.Msg.GetOrderId()) {
		return nil, invalid("order_id が正しくありません")
	}
	if err := h.Discounts.Confirm(ctx, req.Msg.GetOrderId()); err != nil {
		return nil, toError(err)
	}
	return connect.NewResponse(&promotionv1.ConfirmDiscountResponse{}), nil
}

func (h *Handler) ReleaseDiscount(ctx context.Context, req *connect.Request[promotionv1.ReleaseDiscountRequest]) (*connect.Response[promotionv1.ReleaseDiscountResponse], error) {
	if !isID(req.Msg.GetOrderId()) {
		return nil, invalid("order_id が正しくありません")
	}
	if err := h.Discounts.Release(ctx, req.Msg.GetOrderId()); err != nil {
		return nil, toError(err)
	}
	return connect.NewResponse(&promotionv1.ReleaseDiscountResponse{}), nil
}

func input(in *promotionv1.DiscountInput) (domain.Request, error) {
	r := domain.Request{Buyer: in.GetBuyerSubject(), Code: in.GetCouponCode(), Points: in.GetPoints()}
	if r.Buyer == "" || r.Points < 0 || len(in.GetShops()) == 0 || len(in.GetShops()) > maxShops {
		return r, invalid("注文の中身が正しくありません")
	}
	seen := map[string]bool{}
	for _, s := range in.GetShops() {
		if s.GetShopId() == "" || seen[s.GetShopId()] || s.GetItemsTotalYen() < 0 || s.GetItemsTotalYen() > maxYen || s.GetShippingFeeYen() < 0 || s.GetShippingFeeYen() > maxYen {
			return r, invalid("注文の中身が正しくありません")
		}
		seen[s.GetShopId()] = true
		r.Shops = append(r.Shops, domain.Shop{ID: s.GetShopId(), Items: s.GetItemsTotalYen(), Shipping: s.GetShippingFeeYen()})
	}
	return r, nil
}

func discount(d domain.Discount) *promotionv1.Discount {
	res := &promotionv1.Discount{CouponName: d.CouponName, CouponIssue: issues[d.Issue], PointsBalance: d.Balance, MaxPoints: d.MaxPoints, PointsToEarn: d.ToEarn}
	for _, s := range d.Shops {
		res.Shops = append(res.Shops, &promotionv1.ShopDiscount{ShopId: s.ShopID, DiscountYen: s.Shop, MallDiscountYen: s.Mall, Points: s.Points})
	}
	return res
}

func toProto(c *domain.Coupon) *promotionv1.Coupon {
	return &promotionv1.Coupon{
		Id: c.ID, ShopId: c.ShopID, Stopped: c.Stopped, UsedCount: c.Used, CreatedAt: timestamppb.New(c.CreatedAt),
		Content: &promotionv1.CouponContent{
			Code: c.Code, Name: c.Name, AmountYen: c.Amount, Percent: int32(c.Percent), MaxDiscountYen: c.MaxDiscount, MinPurchaseYen: c.MinPurchase,
			StartsAt: timestamppb.New(c.StartsAt), EndsAt: timestamppb.New(c.EndsAt), UsageLimit: c.UsageLimit, PerMemberLimit: c.PerMember, Listed: c.Listed,
		},
	}
}

var issues = map[domain.Issue]orderv1.CouponIssue{
	domain.IssueNotFound:    orderv1.CouponIssue_COUPON_ISSUE_NOT_FOUND,
	domain.IssueMinPurchase: orderv1.CouponIssue_COUPON_ISSUE_MIN_PURCHASE,
	domain.IssueUsedUp:      orderv1.CouponIssue_COUPON_ISSUE_USED_UP,
}

var entryKinds = map[domain.EntryKind]promotionv1.PointEntryKind{
	domain.EntryEarned:    promotionv1.PointEntryKind_POINT_ENTRY_KIND_EARNED,
	domain.EntryUsed:      promotionv1.PointEntryKind_POINT_ENTRY_KIND_USED,
	domain.EntryReturned:  promotionv1.PointEntryKind_POINT_ENTRY_KIND_RETURNED,
	domain.EntryExpired:   promotionv1.PointEntryKind_POINT_ENTRY_KIND_EXPIRED,
	domain.EntryCorrected: promotionv1.PointEntryKind_POINT_ENTRY_KIND_CORRECTED,
}

// page は、一覧の続きの位置と件数を返す。
func page(m interface {
	GetPageToken() string
	GetPageSize() int32
}) (before string, size int, err error) {
	before, size = m.GetPageToken(), int(m.GetPageSize())
	if before == "" {
		before = uuid.Max().String()
	} else if !isID(before) {
		return "", 0, invalid("page_token が正しくありません")
	}
	if size <= 0 {
		size = defaultPageSize
	}
	return before, min(size, maxPageSize), nil
}

func isID(id string) bool {
	u, err := uuid.Parse(id)
	return err == nil && u.String() == id
}

func invalid(msg string) error { return connect.NewError(connect.CodeInvalidArgument, errors.New(msg)) }

// toError は業務のエラーをAPIのエラーに変える。それ以外はそのまま返し、server が中身を隠す。
func toError(err error) error {
	var bad domain.Invalid
	switch {
	case errors.As(err, &bad):
		return connect.NewError(connect.CodeInvalidArgument, bad)
	case errors.Is(err, domain.ErrCodeTaken):
		return connect.NewError(connect.CodeAlreadyExists, domain.ErrCodeTaken)
	case errors.Is(err, domain.ErrCouponNotFound):
		return connect.NewError(connect.CodeNotFound, domain.ErrCouponNotFound)
	case errors.Is(err, domain.ErrUnavailable), errors.Is(err, domain.ErrNotHeld):
		return connect.NewError(connect.CodeFailedPrecondition, err)
	}
	return err
}
