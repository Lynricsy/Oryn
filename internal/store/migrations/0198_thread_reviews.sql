-- +goose Up
-- 「做完换人查」：一条线程一行，记着开没开、谁来查、这件事走到哪一步（见 internal/crosscheck/review.go）。
CREATE TABLE thread_reviews (
    thread_id       TEXT    PRIMARY KEY REFERENCES threads(id) ON DELETE CASCADE,
    -- 开着：主人每说一件事，做完都查。关着时已经在查的照样走完
    enabled         BOOLEAN NOT NULL,
    role            TEXT    NOT NULL DEFAULT '',
    -- 选下时 role 是另一个 role 的别名：那个 role；没有自己头像时显示它
    role_alias      TEXT    NOT NULL DEFAULT '',
    model           TEXT    NOT NULL DEFAULT '',
    thinking_level  TEXT    NOT NULL DEFAULT '',
    focus           TEXT    NOT NULL DEFAULT '',
    -- idle 还没有要查的事；working 在做；checking 在查；fixing 退回去在改；asking 等主人定；
    -- 结束：passed 没问题；accepted 主人收下了（还有没改的）；skipped 主人不查了；stopped 主人停了
    state           TEXT    NOT NULL DEFAULT 'idle'
                    CHECK (state IN ('idle', 'working', 'checking', 'fixing', 'asking', 'passed', 'accepted', 'skipped', 'stopped')),
    -- asking 的缘由：rounds 退回够次数了还没过；broke 做的那边断了；其余是没查成（同 thread_checks.reason，另有 unsupported）
    reason          TEXT    NOT NULL DEFAULT '',
    detail          TEXT    NOT NULL DEFAULT '',
    -- 第几件事；thread_checks.cycle 相同的是同一件
    cycle           INTEGER NOT NULL DEFAULT 0,
    -- 这件事退回过几次、最多退几次
    backs           INTEGER NOT NULL DEFAULT 0,
    allowed         INTEGER NOT NULL DEFAULT 2,
    -- 最近一遍检查列出的问题数
    items           INTEGER NOT NULL DEFAULT 0,
    -- 进入这一步时活动分支上最后一条消息的 seq：之后的才算这一步发生的
    mark            INTEGER NOT NULL DEFAULT 0,
    -- 这件事里每一段做和改：JSON [{at, end, model, role, alias, how}]
    works           TEXT    NOT NULL DEFAULT '[]',
    changed_at      INTEGER NOT NULL
);
ALTER TABLE thread_checks ADD COLUMN cycle INTEGER NOT NULL DEFAULT 0;
ALTER TABLE thread_checks ADD COLUMN role_alias TEXT NOT NULL DEFAULT '';

-- +goose Down
ALTER TABLE thread_checks DROP COLUMN role_alias;
ALTER TABLE thread_checks DROP COLUMN cycle;
DROP TABLE thread_reviews;
