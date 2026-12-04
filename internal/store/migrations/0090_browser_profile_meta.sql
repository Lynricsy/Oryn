-- +goose Up
-- M36：Profile 头像色、站点数（近似）、是否允许 orb 内 agent 选用。
ALTER TABLE browser_profiles ADD COLUMN avatar_color     TEXT;                       -- red|orange|yellow|green|teal|blue|purple|pink；NULL = 按 id 自动
ALTER TABLE browser_profiles ADD COLUMN site_count       INTEGER;                    -- 最近一次独占保存时持久 Cookie 的 eTLD+1 数；NULL = 未知
ALTER TABLE browser_profiles ADD COLUMN agent_selectable INTEGER NOT NULL DEFAULT 0; -- 1 = orb 内 `oryn profile use` 可选

-- +goose Down
ALTER TABLE browser_profiles DROP COLUMN agent_selectable;
ALTER TABLE browser_profiles DROP COLUMN site_count;
ALTER TABLE browser_profiles DROP COLUMN avatar_color;
