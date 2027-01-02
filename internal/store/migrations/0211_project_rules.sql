-- +goose Up
-- 项目规矩：主人定的、这个项目的线程一直要照做的话。只有主人能让一条生效、改、停或删；agent 只能提议（state = proposed）。
-- 三张都是新表，不动旧表；降级只删它们。
CREATE TABLE project_rules (
    id          TEXT    PRIMARY KEY,                 -- prl_<ULID>
    project_id  TEXT    NOT NULL REFERENCES projects (id) ON DELETE CASCADE,
    text        TEXT    NOT NULL,                    -- 送给 agent 的那句话，一行
    topic       TEXT    NOT NULL DEFAULT '',         -- 什么时候用得上（「改界面时」）；空 = 一直
    scope       TEXT    NOT NULL CHECK (scope IN ('project', 'assistant', 'space')),
    space_id    TEXT,                                -- scope = space 时管哪个 Space；没有外键，Space 删了这条就谁也不管
    state       TEXT    NOT NULL CHECK (state IN ('proposed', 'active', 'paused', 'declined')),
    rev         INTEGER NOT NULL DEFAULT 1,          -- 每改一次加一，防止两处同时改互相覆盖
    phrases     TEXT    NOT NULL DEFAULT '[]',       -- JSON：派活的消息里怎么说算又交代了一遍
    proposed_by TEXT,                                -- 提议的对话；主人自己写的为空
    created_at  INTEGER NOT NULL,
    updated_at  INTEGER NOT NULL,
    decided_at  INTEGER,                             -- 主人第一次表态的时间
    CHECK ((scope = 'space') = (space_id IS NOT NULL))
);
CREATE INDEX project_rules_project ON project_rules (project_id, state, created_at);

-- 一条规矩从哪句话来。verified 只由控制面自己核对后写：真有这条主人亲手发的消息，或他真在那张卡上选了它。
CREATE TABLE project_rule_sources (
    id         TEXT    PRIMARY KEY,                  -- prs_<ULID>
    rule_id    TEXT    NOT NULL REFERENCES project_rules (id) ON DELETE CASCADE,
    kind       TEXT    NOT NULL CHECK (kind IN ('written', 'message', 'card', 'relay')),
    quote      TEXT    NOT NULL DEFAULT '',          -- 原话；只给主人看，不随规矩送进线程
    said_by    TEXT    NOT NULL DEFAULT '',          -- kind = relay 时是谁转述的
    thread_id  TEXT,                                 -- 说这句话的对话，没有外键：对话删了出处还在
    ref        TEXT    NOT NULL DEFAULT '',          -- 消息条目或卡片的 id
    said_at    INTEGER,
    verified   INTEGER NOT NULL DEFAULT 0 CHECK (verified IN (0, 1)),
    created_at INTEGER NOT NULL,
    CHECK (verified = 0 OR kind IN ('message', 'card'))
);
CREATE INDEX project_rule_sources_rule ON project_rule_sources (rule_id);

-- 派活的消息又交代了哪几条规矩。一条消息一行，没交代的也记，才算得出比例；正文不存。
CREATE TABLE project_rule_dispatches (
    thread_id  TEXT    NOT NULL,                     -- 收件的工作线程
    entry_id   TEXT    NOT NULL,                     -- 那条消息
    project_id TEXT    NOT NULL REFERENCES projects (id) ON DELETE CASCADE,
    from_kind  TEXT    NOT NULL CHECK (from_kind IN ('assistant', 'space')),
    from_space TEXT,
    hits       TEXT    NOT NULL DEFAULT '[]',        -- JSON：交代到的规矩 id
    sent_at    INTEGER NOT NULL,
    PRIMARY KEY (thread_id, entry_id)
) WITHOUT ROWID;
CREATE INDEX project_rule_dispatches_project ON project_rule_dispatches (project_id, sent_at);

-- +goose Down
DROP TABLE project_rule_dispatches;
DROP TABLE project_rule_sources;
DROP TABLE project_rules;
