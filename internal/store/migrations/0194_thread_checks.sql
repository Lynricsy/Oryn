-- +goose Up
-- 「换人查」：一个线程做完后，由另一个模型在一次性的环境里检查。
-- check_only = 1 的 orb 是检查环境：里面只有改动的副本，不能写主人的其他东西，查完就删。
ALTER TABLE orbs ADD COLUMN check_only BOOLEAN NOT NULL DEFAULT 0;

-- 一行是一遍检查。state：
--   preparing 正在开环境、放改动；running 已把任务交给检查的 agent；
--   passed 没问题；changes 要改（见 verdict）；failed 没查成（原因见 reason），不能当成通过；canceled 主人不查了
CREATE TABLE thread_checks (
    id              TEXT    PRIMARY KEY,
    thread_id       TEXT    NOT NULL REFERENCES threads(id) ON DELETE CASCADE,
    state           TEXT    NOT NULL CHECK (state IN ('preparing', 'running', 'passed', 'changes', 'failed', 'canceled')),
    -- failed：env 环境没开成；agent 检查的 agent 出错；quota 额度用完；timeout 超时；silent 没给出结论；same 查的和做的是同一个模型。
    -- canceled：void 查到一半又改了，这一遍作废；空 = 主人不查了
    reason          TEXT    NOT NULL DEFAULT '' CHECK (reason IN ('', 'env', 'agent', 'quota', 'timeout', 'silent', 'same', 'void')),
    -- 给人看的一句原因，failed 时才有
    detail          TEXT    NOT NULL DEFAULT '',
    role            TEXT    NOT NULL DEFAULT '',
    model           TEXT    NOT NULL DEFAULT '',
    thinking_level  TEXT    NOT NULL DEFAULT '',
    focus           TEXT    NOT NULL DEFAULT '',
    -- 查的是哪一份：做的那边当时的 HEAD 与工作区快照；没有仓库时为空
    head            TEXT    NOT NULL DEFAULT '',
    snapshot        TEXT    NOT NULL DEFAULT '',
    -- 检查环境；删掉后清空
    orb_id          TEXT,
    -- 检查的对话（隐藏线程），留着给人看过程
    check_thread_id TEXT    REFERENCES threads(id) ON DELETE SET NULL,
    -- 开环境试过几次；控制面中途重启时换一台重来
    attempts        INTEGER NOT NULL DEFAULT 0,
    -- 结论没写清楚时催过一次
    asked           INTEGER NOT NULL DEFAULT 0,
    verdict         TEXT    NOT NULL DEFAULT '',
    created_at      INTEGER NOT NULL,
    -- 环境就绪、任务交出去的时刻
    ready_at        INTEGER,
    finished_at     INTEGER
);
CREATE INDEX thread_checks_thread ON thread_checks (thread_id, created_at);
CREATE UNIQUE INDEX thread_checks_active ON thread_checks (thread_id) WHERE state IN ('preparing', 'running');
CREATE UNIQUE INDEX thread_checks_agent ON thread_checks (check_thread_id) WHERE check_thread_id IS NOT NULL;

-- +goose Down
DROP TABLE thread_checks;
ALTER TABLE orbs DROP COLUMN check_only;
