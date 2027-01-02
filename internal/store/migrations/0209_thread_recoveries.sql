-- +goose Up
-- 只记当前一轮的恢复意图。失败原文仍在 entries，额度账号和凭据不复制到这里。
CREATE TABLE thread_recoveries (
    thread_id TEXT PRIMARY KEY REFERENCES threads(id) ON DELETE CASCADE,
    id TEXT NOT NULL,
    revision INTEGER NOT NULL DEFAULT 1,
    file TEXT NOT NULL,
    entry_id TEXT NOT NULL,
    provider TEXT NOT NULL,
    model TEXT NOT NULL,
    role TEXT,
    phase TEXT NOT NULL CHECK(phase IN ('checking','waiting','queued','resuming','stopped')),
    reason TEXT NOT NULL,
    since INTEGER NOT NULL,
    window_label TEXT,
    window_ms INTEGER,
    window_scope TEXT,
    resume_at INTEGER,
    check_at INTEGER,
    -- 调度时间独立于展示时间：同一窗口还要排队、退避和核实投递。
    due_at INTEGER,
    attempt INTEGER NOT NULL DEFAULT 0,
    sent_at INTEGER,
    resent_at INTEGER,
    -- 写出后看见回合活动就不再补发。首个模型请求成功后才允许同组扩至三条。
    progress TEXT NOT NULL DEFAULT 'none' CHECK(progress IN ('none','started','answered')),
    serial BOOLEAN NOT NULL DEFAULT 0,
    wake_attempts INTEGER NOT NULL DEFAULT 0,
    wake_reason TEXT,
    CHECK(phase <> 'stopped' OR due_at IS NULL),
    CHECK(resent_at IS NULL OR sent_at IS NOT NULL)
);
CREATE INDEX thread_recoveries_due ON thread_recoveries(due_at,since,thread_id,provider,phase,window_scope,serial) WHERE due_at IS NOT NULL;
CREATE INDEX thread_recoveries_group ON thread_recoveries(provider,phase,window_scope,resume_at,serial,progress) WHERE due_at IS NOT NULL;

-- +goose Down
DROP TABLE thread_recoveries;
