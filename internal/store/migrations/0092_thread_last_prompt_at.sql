-- +goose Up
-- 线程最后一次收到提示（主会话里 role=user 的消息）的时刻，侧栏按它排序：agent 的回复与工具调用只推进
-- last_message_at，不推进它，线程不会在 agent 干活时反复重排。从未收到提示时 NULL（客户端回落到 created_at）。
ALTER TABLE threads ADD COLUMN last_prompt_at INTEGER;
-- 存量线程取已记下的最后一个回合时刻（turns 只记主会话里的 user 消息；fork 拷来的历史记在源线程名下）
UPDATE threads SET last_prompt_at = (SELECT MAX(ts) FROM turns WHERE turns.thread_id = threads.id);

-- +goose Down
ALTER TABLE threads DROP COLUMN last_prompt_at;
