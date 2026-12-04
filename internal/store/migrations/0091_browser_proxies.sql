-- +goose Up
-- M36：浏览器出口代理。凭据 auth_enc = Box.Seal("browser-proxy/<id>", JSON{username,password})，永远不进 orb。
CREATE TABLE browser_proxies (
    id               TEXT    PRIMARY KEY,                 -- bpx_<ULID>
    name             TEXT    NOT NULL UNIQUE,             -- 1–40 字符，规则同 Profile 名
    scheme           TEXT    NOT NULL CHECK (scheme IN ('http', 'https', 'socks5h')),
    host             TEXT    NOT NULL,
    port             INTEGER NOT NULL CHECK (port BETWEEN 1 AND 65535),
    auth_enc         BLOB,                                -- NULL = 无凭据
    last_test_at     INTEGER,
    last_test_ip     TEXT,
    last_test_error  TEXT,                                -- 错误码
    created_at       INTEGER NOT NULL,
    updated_at       INTEGER NOT NULL
);
-- 不建外键（便于回滚，同 0014 的约定）；删除代理前由代码检查引用
ALTER TABLE browser_profiles ADD COLUMN proxy_id TEXT;     -- NULL = 直连
ALTER TABLE orb_desktops     ADD COLUMN proxy_override TEXT; -- NULL = 跟随 Profile；'' = 直连；bpx_… = 该代理
ALTER TABLE orb_desktops     ADD COLUMN proxy_state TEXT;    -- orbd 上报的转发器状态（OrbDesktopProxyState 的 JSON）；NULL = 未上报

-- +goose Down
ALTER TABLE orb_desktops     DROP COLUMN proxy_state;
ALTER TABLE orb_desktops     DROP COLUMN proxy_override;
ALTER TABLE browser_profiles DROP COLUMN proxy_id;
DROP TABLE browser_proxies;
