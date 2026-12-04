-- +goose Up
-- M38 第 3a 节：不可信 orb 的凭据边界。
-- orbs.untrusted：令牌线程、webhook 运行及其子线程的 orb；快照派生（fork copy、热换、恢复）沿用来源的值。
-- setup 与出站代理只认这一列：不可信 orb 默认拿不到任何主人凭据，不认领预热池、不选用也不发布项目快照。
ALTER TABLE orbs ADD COLUMN untrusted BOOLEAN NOT NULL DEFAULT 0;
-- projects.untrusted_credentials：本项目显式允许不可信 orb 使用的主人凭据，JSON 数组 [{kind, name}]，
-- kind ∈ env | project_env | git_host | proxy_secret | mcp | memory；默认空数组 = 什么都不给。
ALTER TABLE projects ADD COLUMN untrusted_credentials TEXT NOT NULL DEFAULT '[]';

-- +goose Down
ALTER TABLE projects DROP COLUMN untrusted_credentials;
ALTER TABLE orbs DROP COLUMN untrusted;
