-- +goose Up
CREATE TABLE coupons (
    id               uuid PRIMARY KEY,
    -- モールのクーポンでは空
    shop_id          text NOT NULL,
    code             text NOT NULL UNIQUE,
    name             text NOT NULL,
    -- 値引きは、額か割合のどちらか
    amount_yen       bigint NOT NULL,
    percent          integer NOT NULL,
    -- 0 なら上限なし
    max_discount_yen bigint NOT NULL,
    min_purchase_yen bigint NOT NULL,
    starts_at        timestamptz NOT NULL,
    ends_at          timestamptz NOT NULL,
    -- 0 なら限らない
    usage_limit      bigint NOT NULL,
    per_member_limit bigint NOT NULL,
    listed           boolean NOT NULL,
    stopped          boolean NOT NULL DEFAULT false,
    used_count       bigint NOT NULL DEFAULT 0 CHECK (used_count >= 0),
    created_at       timestamptz NOT NULL DEFAULT now(),
    CHECK ((amount_yen > 0) <> (percent > 0)),
    CHECK (usage_limit = 0 OR used_count <= usage_limit)
);
CREATE INDEX coupons_shop ON coupons (shop_id, id);

-- 注文のために押さえた、クーポンとポイント。
CREATE TABLE holds (
    order_id      uuid PRIMARY KEY,
    buyer         text NOT NULL,
    coupon_id     uuid REFERENCES coupons,
    status        text NOT NULL CHECK (status IN ('held', 'confirmed', 'released')),
    -- クーポンの使った回数に数えているか。取消で戻すと false
    coupon_active boolean NOT NULL,
    expires_at    timestamptz NOT NULL
);
CREATE INDEX holds_member ON holds (buyer, coupon_id) WHERE coupon_active;
CREATE INDEX holds_expiring ON holds (expires_at) WHERE status = 'held';

CREATE TABLE hold_shops (
    order_id          uuid NOT NULL REFERENCES holds,
    position          integer NOT NULL,
    shop_id           text NOT NULL,
    discount_yen      bigint NOT NULL CHECK (discount_yen >= 0),
    mall_discount_yen bigint NOT NULL CHECK (mall_discount_yen >= 0),
    points            bigint NOT NULL CHECK (points >= 0),
    canceled          boolean NOT NULL DEFAULT false,
    PRIMARY KEY (order_id, shop_id)
);

-- 期限ごとのポイント。期限の近いものから使う。
CREATE TABLE lots (
    id         uuid PRIMARY KEY,
    buyer      text NOT NULL,
    remaining  bigint NOT NULL CHECK (remaining >= 0),
    expires_at timestamptz NOT NULL
);
CREATE INDEX lots_buyer ON lots (buyer, expires_at) WHERE remaining > 0;
CREATE INDEX lots_expiring ON lots (expires_at) WHERE remaining > 0;

-- 注文で使ったポイントの出どころ。注文が成立しなかったときに、元の期限のまま戻す。
CREATE TABLE hold_lots (
    order_id uuid NOT NULL REFERENCES holds,
    lot_id   uuid NOT NULL REFERENCES lots,
    points   bigint NOT NULL CHECK (points > 0),
    PRIMARY KEY (order_id, lot_id)
);

-- お客さまに見せる、ポイントの増減。
CREATE TABLE entries (
    id          uuid PRIMARY KEY,
    buyer       text NOT NULL,
    kind        text NOT NULL CHECK (kind IN ('earned', 'used', 'returned', 'expired', 'corrected')),
    points      bigint NOT NULL CHECK (points <> 0),
    -- 期限切れでは空
    order_id    text NOT NULL,
    occurred_at timestamptz NOT NULL
);
CREATE INDEX entries_buyer ON entries (buyer, id);

-- 店舗別注文ごとの、もらえるポイントのもと。どのイベントが先に届いてもよいように、届いた分から埋める。
CREATE TABLE earnings (
    seller_order_id uuid PRIMARY KEY,
    order_id        text NOT NULL,
    -- 成立のイベントが届くまで空
    buyer           text NOT NULL DEFAULT '',
    -- カードで支払った額
    cash_yen        bigint NOT NULL DEFAULT 0,
    refunded_yen    bigint NOT NULL DEFAULT 0,
    delivered_at    timestamptz,
    canceled        boolean NOT NULL DEFAULT false,
    -- 渡すまで NULL
    granted         bigint
);
CREATE INDEX earnings_waiting ON earnings (delivered_at) WHERE granted IS NULL AND NOT canceled;

-- +goose Down
DROP TABLE earnings, entries, hold_lots, lots, hold_shops, holds, coupons;
