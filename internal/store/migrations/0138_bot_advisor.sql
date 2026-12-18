-- +goose Up
-- 按 Bot 开关顾问（omp advisor：第二个模型旁听每个回合并插入建议）：NULL = 跟随全局 config.yml 的 advisor.enabled，
-- 0 = 关，1 = 开。控制面在这个 Bot 的对话启动时以 set_setting（runtime）覆盖 advisor.enabled。
ALTER TABLE bots ADD COLUMN advisor INTEGER CHECK (advisor IN (0, 1));

-- +goose Down
ALTER TABLE bots DROP COLUMN advisor;
