-- +goose Up
-- M49：Bot 的首轮标志。1 = 主人第一个回合还没结束：主线的系统提示词带首轮规则段（coord/firstrun.go），主人回合结束、
-- 主线静止且没有待答卡时清成 0 并结束当前段。只有 Web「新建 Bot」（POST /bots）与模板创建写 1；create_bot 工具、旧助手
-- 导入、主 Bot 都不写。缺省 0、不回填：已有的 Bot 全部视为已上手。
ALTER TABLE bots ADD COLUMN first_run INTEGER NOT NULL DEFAULT 0 CHECK (first_run IN (0, 1));

-- +goose Down
ALTER TABLE bots DROP COLUMN first_run;
