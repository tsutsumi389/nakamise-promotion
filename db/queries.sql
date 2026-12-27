-- name: InsertCoupon :one
INSERT INTO coupons (id, shop_id, code, name, amount_yen, percent, max_discount_yen, min_purchase_yen, starts_at, ends_at, usage_limit, per_member_limit, listed)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13)
ON CONFLICT (code) DO NOTHING RETURNING *;

-- name: ListCoupons :many
SELECT * FROM coupons WHERE shop_id = $1 AND id < sqlc.arg(before) ORDER BY id DESC LIMIT sqlc.arg(max_rows);

-- name: ListAvailableCoupons :many
SELECT * FROM coupons
WHERE shop_id = ANY(sqlc.arg(shop_ids)::text[]) AND listed AND NOT stopped AND starts_at <= sqlc.arg(now) AND ends_at > sqlc.arg(now)
    AND (usage_limit = 0 OR used_count < usage_limit)
ORDER BY ends_at, id LIMIT 100;

-- name: StopCoupon :one
UPDATE coupons SET stopped = true WHERE shop_id = $1 AND id = $2 RETURNING *;

-- name: FindCoupon :one
SELECT * FROM coupons WHERE code = $1;

-- name: LockCoupon :one
SELECT * FROM coupons WHERE code = $1 FOR UPDATE;

-- name: GetCouponName :one
SELECT name FROM coupons WHERE id = $1;

-- name: AddCouponUse :exec
UPDATE coupons SET used_count = used_count + sqlc.arg(delta) WHERE id = $1;

-- name: CountMemberUses :one
SELECT count(*) FROM holds WHERE buyer = $1 AND coupon_id = $2 AND coupon_active;

-- 1人のポイントとクーポンの変更を、1つずつ行う。
-- name: LockMember :exec
SELECT pg_advisory_xact_lock(hashtextextended(sqlc.arg(buyer)::text, 0));

-- name: GetHold :one
SELECT * FROM holds WHERE order_id = $1;

-- name: ListHoldShops :many
SELECT * FROM hold_shops WHERE order_id = $1 ORDER BY position;

-- name: InsertHold :exec
INSERT INTO holds (order_id, buyer, coupon_id, status, coupon_active, expires_at) VALUES ($1, $2, $3, 'held', $4, $5);

-- name: InsertHoldShop :exec
INSERT INTO hold_shops (order_id, position, shop_id, discount_yen, mall_discount_yen, points) VALUES ($1, $2, $3, $4, $5, $6);

-- name: InsertHoldLot :exec
INSERT INTO hold_lots (order_id, lot_id, points) VALUES ($1, $2, $3);

-- name: SetHold :exec
UPDATE holds SET status = $2, coupon_active = $3 WHERE order_id = $1;

-- name: CancelHoldShop :exec
UPDATE hold_shops SET canceled = true WHERE order_id = $1 AND shop_id = $2;

-- name: RestoreLots :exec
UPDATE lots l SET remaining = l.remaining + h.points FROM hold_lots h WHERE h.lot_id = l.id AND h.order_id = $1;

-- name: DeleteUsedEntry :exec
DELETE FROM entries WHERE buyer = $1 AND order_id = $2 AND kind = 'used';

-- name: ListExpiredHolds :many
SELECT order_id FROM holds WHERE status = 'held' AND expires_at <= $1 ORDER BY expires_at LIMIT 100;

-- name: ListLots :many
SELECT * FROM lots WHERE buyer = $1 AND remaining > 0 AND expires_at > sqlc.arg(now) ORDER BY expires_at, id;

-- name: InsertLot :exec
INSERT INTO lots (id, buyer, remaining, expires_at) VALUES ($1, $2, $3, $4);

-- name: TakeLot :exec
UPDATE lots SET remaining = remaining - sqlc.arg(points) WHERE id = $1;

-- name: ListMembersWithExpiredLots :many
SELECT DISTINCT buyer FROM lots WHERE remaining > 0 AND expires_at <= $1 LIMIT 100;

-- name: ExpireLots :many
WITH expired AS (SELECT l.id, l.remaining, l.expires_at FROM lots l WHERE l.buyer = $1 AND l.remaining > 0 AND l.expires_at <= sqlc.arg(now))
UPDATE lots SET remaining = 0 FROM expired WHERE lots.id = expired.id RETURNING expired.remaining, expired.expires_at;

-- name: InsertEntry :exec
INSERT INTO entries (id, buyer, kind, points, order_id, occurred_at) VALUES ($1, $2, $3, $4, $5, $6);

-- name: ListEntries :many
SELECT * FROM entries WHERE buyer = $1 AND id < sqlc.arg(before) ORDER BY id DESC LIMIT sqlc.arg(max_rows);

-- name: ConfirmEarning :exec
INSERT INTO earnings (seller_order_id, order_id, buyer, cash_yen) VALUES ($1, $2, $3, $4)
ON CONFLICT (seller_order_id) DO UPDATE SET buyer = excluded.buyer, cash_yen = excluded.cash_yen;

-- name: DeliverEarning :exec
INSERT INTO earnings (seller_order_id, order_id, delivered_at) VALUES ($1, $2, $3)
ON CONFLICT (seller_order_id) DO UPDATE SET delivered_at = excluded.delivered_at;

-- name: CancelEarning :exec
INSERT INTO earnings (seller_order_id, order_id, canceled) VALUES ($1, $2, true)
ON CONFLICT (seller_order_id) DO UPDATE SET canceled = true;

-- name: RefundEarning :one
INSERT INTO earnings (seller_order_id, order_id, refunded_yen) VALUES ($1, $2, $3)
ON CONFLICT (seller_order_id) DO UPDATE SET refunded_yen = earnings.refunded_yen + excluded.refunded_yen
RETURNING *;

-- name: ListEarningsToGrant :many
SELECT seller_order_id FROM earnings
WHERE granted IS NULL AND NOT canceled AND buyer <> '' AND delivered_at <= sqlc.arg(delivered_by)::timestamptz
ORDER BY delivered_at LIMIT 100;

-- name: LockEarning :one
SELECT * FROM earnings WHERE seller_order_id = $1 FOR UPDATE;

-- name: SetGranted :exec
UPDATE earnings SET granted = sqlc.arg(granted)::bigint WHERE seller_order_id = $1;
