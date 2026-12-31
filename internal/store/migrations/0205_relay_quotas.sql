-- +goose Up
-- 反代的订阅额度：每个 models.yml 供应商一行，只在主人设置过或查过之后才有。
-- url / 令牌只用于单独地址与 sub2api，令牌存在 secrets 表（quota/<供应商>/token）；bindings 只存主人选过的；reading 是最近一次读到的数。
-- probed 是上次去取时的配置（地址、密钥版本），变了才重新认一遍来源。
CREATE TABLE relay_quotas (
  provider TEXT PRIMARY KEY,
  base_url TEXT NOT NULL,
  mode TEXT NOT NULL DEFAULT 'auto' CHECK (mode IN ('auto', 'url', 'sub2api', 'off')),
  url TEXT NOT NULL DEFAULT '',
  bindings TEXT NOT NULL DEFAULT '{}',
  probed TEXT NOT NULL DEFAULT '',
  tried_at INTEGER NOT NULL DEFAULT 0,
  reading TEXT NOT NULL DEFAULT ''
);

-- +goose Down
DROP TABLE relay_quotas;
