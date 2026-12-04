-- +goose Up
-- issue #10：orb 样本带上可用核数（cpu.max / cpuset / vCPU 数）与未计入已用内存的可回收页缓存（MiB）。
-- 0 = 未知（旧 orbd 不上报、或本迁移之前的历史样本），读出时按缺失处理。
ALTER TABLE orb_samples ADD COLUMN cpu_limit_cores REAL NOT NULL DEFAULT 0;
ALTER TABLE orb_samples ADD COLUMN mem_cache_mb REAL NOT NULL DEFAULT 0;

-- +goose Down
ALTER TABLE orb_samples DROP COLUMN mem_cache_mb;
ALTER TABLE orb_samples DROP COLUMN cpu_limit_cores;
