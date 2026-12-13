-- +goose Up
-- Bots 付款后端的开关（单行）。凭据由各自的 CLI 在专用 HOME 下管理。
CREATE TABLE payment_settings (
    id             INTEGER PRIMARY KEY CHECK (id = 1),
    alipay_enabled INTEGER NOT NULL DEFAULT 0 CHECK (alipay_enabled IN (0,1)),
    link_enabled   INTEGER NOT NULL DEFAULT 0 CHECK (link_enabled IN (0,1)),
    updated_at     INTEGER NOT NULL DEFAULT 0
);

-- +goose Down
DROP TABLE payment_settings;
