-- +goose Up
-- 机器确认不见了的 orb：状态仍是 failed，lost_at 非空时不再自动唤醒，等主人处理。lost_reason 是 provider 给的 `<原因>: <说明>`。
ALTER TABLE orbs ADD COLUMN lost_at INTEGER;
ALTER TABLE orbs ADD COLUMN lost_reason TEXT;
-- 从损坏的容器里救回来的 orb：原容器的名字与保留到什么时候（JobRescue 的 JSON）
ALTER TABLE orbs ADD COLUMN rescue TEXT;

-- +goose Down
ALTER TABLE orbs DROP COLUMN rescue;
ALTER TABLE orbs DROP COLUMN lost_reason;
ALTER TABLE orbs DROP COLUMN lost_at;
