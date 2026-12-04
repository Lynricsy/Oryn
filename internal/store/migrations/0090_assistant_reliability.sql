-- +goose Up
-- M36：全局助手的可靠性。
-- 1. host_tool_intents：助手有副作用的宿主工具「先写意图、再执行」。重启时仍为 pending 的行改记 interrupted，作为恢复提示的
--    来源（Core 恢复会话时把没等到结果的调用补成「No result provided」，模型看不出那一步其实可能已经生效）。
--    同一 (thread_id, call_key) 再来一次（链路重放）时不再执行：done 的回放存下的结果，pending 的回报仍在执行。
--    不设外键：对话删除后行按保留期清理。
CREATE TABLE host_tool_intents (
    id          TEXT    PRIMARY KEY,                     -- hti_<ULID>
    thread_id   TEXT    NOT NULL,                        -- 发起调用的助手对话
    call_key    TEXT    NOT NULL,                        -- 模型侧 toolCallId；缺失时为 host_tool_call 帧 id；都缺时为本行 id
    tool_name   TEXT    NOT NULL,                        -- oryn 的操作记为 oryn:<op>
    class       TEXT    NOT NULL CHECK (class IN ('redo', 'verify')),
    summary     TEXT    NOT NULL DEFAULT '',             -- 脱敏、截断的参数摘要
    boot_id     TEXT    NOT NULL,                        -- 写入时 orynd 进程的启动 id
    state       TEXT    NOT NULL CHECK (state IN ('pending', 'done', 'failed', 'interrupted')),
    started_at  INTEGER NOT NULL,
    finished_at INTEGER,
    result_hint TEXT,                                    -- 成功时的关键产物（如新线程 id）
    result      TEXT,                                    -- 链路重放时回放的结果（JSON；过大时为 NULL）
    noticed_at  INTEGER,                                 -- interrupted 行写进恢复提示的时间
    UNIQUE (thread_id, call_key)
);
CREATE INDEX host_tool_intents_unnoticed ON host_tool_intents (thread_id, started_at) WHERE state = 'interrupted' AND noticed_at IS NULL;
CREATE INDEX host_tool_intents_started ON host_tool_intents (started_at);

-- 2. thread_reports：终态回报按 omp 的应答消费。sent_at = 已投出、等应答；attempts / next_at = 投递失败后的退避。
ALTER TABLE thread_reports ADD COLUMN attempts INTEGER NOT NULL DEFAULT 0;
ALTER TABLE thread_reports ADD COLUMN next_at INTEGER;
ALTER TABLE thread_reports ADD COLUMN sent_at INTEGER;

-- +goose Down
ALTER TABLE thread_reports DROP COLUMN sent_at;
ALTER TABLE thread_reports DROP COLUMN next_at;
ALTER TABLE thread_reports DROP COLUMN attempts;
DROP INDEX host_tool_intents_started;
DROP INDEX host_tool_intents_unnoticed;
DROP TABLE host_tool_intents;
