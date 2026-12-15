-- +goose Up
-- 主线回合标题：Bot 主线的每个回合结束后，控制面在后台用 smol 角色给它写一个标题（动宾短语）与一句结果，供主线右栏的时间线
-- 使用（没有时前端回落到从转录派生的文字）。键是主线线程 + 开启回合的 user 条目 id。
-- status：pending = 已认领、正在生成；ok = 已生成；failed = 模型失败或超时（留空）。attempted_at 是最近一次认领的时间：
-- 每个 Bot 的每日上限按它计数；failed 与卡住的 pending 至少过一天才可能被「打开主线时的补生成」再认领一次（不重试风暴）。
-- model / latency_ms 是生成它的模型（`provider/id`）与耗时，作用量记录。
CREATE TABLE main_turn_titles (
    thread_id     TEXT    NOT NULL REFERENCES threads (id) ON DELETE CASCADE,
    turn_entry_id TEXT    NOT NULL,
    bot_id        TEXT    NOT NULL REFERENCES bots (id),
    turn_at       INTEGER NOT NULL,
    status        TEXT    NOT NULL CHECK (status IN ('pending', 'ok', 'failed')),
    title         TEXT    NOT NULL DEFAULT '',
    summary       TEXT    NOT NULL DEFAULT '',
    model         TEXT    NOT NULL DEFAULT '',
    latency_ms    INTEGER NOT NULL DEFAULT 0,
    attempted_at  INTEGER NOT NULL,
    updated_at    INTEGER NOT NULL,
    PRIMARY KEY (thread_id, turn_entry_id)
) WITHOUT ROWID;
CREATE INDEX main_turn_titles_bot ON main_turn_titles (bot_id, attempted_at);
CREATE INDEX main_turn_titles_turn ON main_turn_titles (thread_id, turn_at, turn_entry_id);

-- 全局助手设置：主线回合标题的开关（缺省开；没有设置行时同样按开）。
ALTER TABLE assistant_settings ADD COLUMN turn_titles INTEGER NOT NULL DEFAULT 1 CHECK (turn_titles IN (0, 1));

-- +goose Down
ALTER TABLE assistant_settings DROP COLUMN turn_titles;
DROP TABLE main_turn_titles;
