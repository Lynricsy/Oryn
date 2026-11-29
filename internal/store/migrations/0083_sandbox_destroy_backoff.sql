-- +goose Up
-- 沙箱销毁重试的持久化退避（D5）：provider 侧清理持续失败时（如 tap 清理出错，删除任务用尽重试把沙箱 orb 标成 failed），
-- 对账不再每轮重新提交删除；第 n 次重试之后至少等 30s·2^n（上限 1 小时）。进程重启不清零。
ALTER TABLE sandboxes ADD COLUMN destroy_attempts INTEGER NOT NULL DEFAULT 0;
ALTER TABLE sandboxes ADD COLUMN destroy_retry_at INTEGER;

-- +goose Down
ALTER TABLE sandboxes DROP COLUMN destroy_retry_at;
ALTER TABLE sandboxes DROP COLUMN destroy_attempts;
