-- +goose Up
-- 忘掉线程的分界：之后这个线程只有「分界之后受理、又被 agent 读到的第一条消息」起的内容才写进记忆。Core 每次自动写入都发整段会话，
-- 没有分界的话忘掉的旧对话会整段写回来。没有行 = 从没忘掉过，照原样写。
-- scope：agent = 项目记忆（经记忆网关写入），owner = 助手记忆（orynd 自己扫描）。
-- held：分界那一刻已受理、还没读到的消息的键：它们属于旧内容，读到了也不放行。
-- by：owner = 主人忘掉的；upgrade = 升级时统一设的（更早的版本不记忘掉过谁）；fork = 随原线程一起设的。
CREATE TABLE memory_cuts (
    id         TEXT    PRIMARY KEY, -- 也是分界之后新 document 名字的后缀
    thread_id  TEXT    NOT NULL REFERENCES threads (id) ON DELETE CASCADE,
    scope      TEXT    NOT NULL CHECK (scope IN ('agent', 'owner')),
    held       TEXT    NOT NULL DEFAULT '[]',
    by         TEXT    NOT NULL DEFAULT 'owner',
    created_at INTEGER NOT NULL,
    UNIQUE (thread_id, scope)
);
-- 分界之后读到的消息，逐条记：回退或编辑重发后较早的那条可能已不在会话里。
-- msg_at 是消息自己的时间（agent 所在环境的时钟），与会话条目里的精确相等，只用来认出是哪一条；anchor 是写出它时线程的末条序号。
-- seq、at 是认出的会话条目的序号与时间；0 = 条目还没同步过来。
CREATE TABLE memory_cut_opens (
    cut_id TEXT    NOT NULL REFERENCES memory_cuts (id) ON DELETE CASCADE,
    msg_at INTEGER NOT NULL,
    anchor INTEGER NOT NULL,
    seq    INTEGER NOT NULL DEFAULT 0,
    at     INTEGER NOT NULL DEFAULT 0,
    PRIMARY KEY (cut_id, msg_at)
) WITHOUT ROWID;
-- 主人单独删掉的事实：Core 没收到回执时会把同一条（id 不变）再发一次，据此不再写回来。
CREATE TABLE memory_deleted_facts (
    document_id TEXT    PRIMARY KEY,
    created_at  INTEGER NOT NULL
) WITHOUT ROWID;
-- 配置过记忆的安装：已有对话的线程一律设分界，已有的记忆不动。
INSERT INTO memory_cuts (id, thread_id, scope, held, by, created_at)
SELECT 'mct_' || lower(hex(randomblob(16))), t.id, 'agent',
    (SELECT json_group_array(s.key) FROM thread_sends s WHERE s.thread_id = t.id AND s.state NOT IN ('done', 'returned')),
    'upgrade', unixepoch()
FROM threads t
WHERE t.kind = 'work' AND t.last_seq > 0
  AND EXISTS (SELECT 1 FROM memory_settings m WHERE m.hindsight_url IS NOT NULL);

-- +goose Down
DROP TABLE memory_deleted_facts;
DROP TABLE memory_cut_opens;
DROP TABLE memory_cuts;
