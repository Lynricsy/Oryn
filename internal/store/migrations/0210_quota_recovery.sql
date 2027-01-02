-- +goose Up
-- 额度恢复后是否自动继续，默认关闭。
ALTER TABLE owner ADD COLUMN quota_recovery INTEGER NOT NULL DEFAULT 0 CHECK (quota_recovery IN (0, 1));

-- +goose Down
ALTER TABLE owner DROP COLUMN quota_recovery;
