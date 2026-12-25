-- +goose Up
-- Space 协调对话的通知档位，只由主人改。all = 每个回合结束都通知；important = 主人发起的回合、提问卡、出错与协调者的
-- 主动通知才通知，线程回报、定时与别的 agent 触发的回合只留未读点；off = 都不推送。已有的 Space 用默认档。
ALTER TABLE spaces ADD COLUMN notify_level TEXT NOT NULL DEFAULT 'important' CHECK (notify_level IN ('all', 'important', 'off'));

-- +goose Down
ALTER TABLE spaces DROP COLUMN notify_level;
