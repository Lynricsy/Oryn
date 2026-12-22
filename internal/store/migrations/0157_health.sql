-- +goose Up
-- M57 健康数据：主人的同意（独立于 AI 数据共享同意，缺省没有）与手机同步来的每日汇总。按设备分开存：iPhone 与 iPad 各有
-- 自己的 HealthKit 库，一台设备重传时只替换自己的行。撤回同意时两张表清空。
ALTER TABLE owner ADD COLUMN health_consent_at INTEGER;

CREATE TABLE health_days (
    device_id  TEXT NOT NULL,
    day        TEXT NOT NULL, -- 手机时区的本地日期 YYYY-MM-DD
    metric     TEXT NOT NULL,
    value      REAL NOT NULL,
    min_value  REAL,
    max_value  REAL,
    detail     TEXT,          -- sleep / workouts 的明细 JSON
    updated_at INTEGER NOT NULL,
    PRIMARY KEY (day, metric, device_id)
) WITHOUT ROWID;

CREATE TABLE health_syncs (
    device_id TEXT PRIMARY KEY,
    timezone  TEXT NOT NULL,
    synced_at INTEGER NOT NULL
);

-- 健康卡片（health_card）在主线上与视图一样自己就是一次投递，标题可以搜到。其余口径与 0140 相同。
DROP VIEW search_source;
CREATE VIEW search_source AS
SELECT thread_id, seq, entry_id, ts, role, body FROM (
    SELECT thread_id, seq, entry_id, ts, role,
           CASE WHEN NOT (role = 'assistant' AND spoken)
               THEN text_body
               WHEN entry_id IN (SELECT m.anchor_entry_id FROM main_messages m
                                 WHERE m.thread_id = x.thread_id AND m.source = 'fallback')
               THEN (SELECT m.text FROM main_messages m
                     WHERE m.thread_id = x.thread_id AND m.source = 'fallback' AND m.anchor_entry_id = x.entry_id)
               -- content 为字符串时没有工具调用：草稿，body 为空（不进索引）
               WHEN json_type(p, '$.message.content') = 'array'
               THEN (SELECT group_concat(m.text, char(10))
                     FROM json_each(p, '$.message.content') c
                     JOIN main_messages m ON m.thread_id = x.thread_id AND m.source = 'tool'
                                          AND m.tool_call_id = json_extract(c.value, '$.id')
                     WHERE json_extract(c.value, '$.type') = 'toolCall' AND json_extract(c.value, '$.name') IN ('tell_owner', 'render_ui', 'render_html', 'health_card'))
           END AS body
    FROM (
        SELECT thread_id, seq, entry_id, ts, p, spoken,
               json_extract(p, '$.message.role') AS role,
               CASE json_type(p, '$.message.content')
                   WHEN 'text' THEN json_extract(p, '$.message.content')
                   WHEN 'array' THEN (
                       SELECT group_concat(json_extract(c.value, '$.text'), char(10))
                       FROM json_each(p, '$.message.content') c
                       WHERE json_extract(c.value, '$.type') = 'text' AND json_type(c.value, '$.text') = 'text')
               END AS text_body
        FROM (
            SELECT e.thread_id, e.seq, e.entry_id, COALESCE(e.ts, 0) AS ts,
                   CASE WHEN json_valid(CAST(e.payload AS TEXT)) THEN CAST(e.payload AS TEXT) ELSE '{}' END AS p,
                   COALESCE(t.main = 1 AND e.ts >= (SELECT b.speech_since FROM bots b
                                                    WHERE b.id = t.bot_id OR (t.bot_id IS NULL AND b.is_primary = 1)), 0) AS spoken
            FROM entries e JOIN threads t ON t.id = e.thread_id
            WHERE e.type = 'message' AND e.stale = 0 AND instr(e.file, '/') = 0
        )
    ) x
)
WHERE role IN ('user', 'assistant') AND body IS NOT NULL AND trim(body) <> '';

-- +goose Down
DROP VIEW search_source;
CREATE VIEW search_source AS
SELECT thread_id, seq, entry_id, ts, role, body FROM (
    SELECT thread_id, seq, entry_id, ts, role,
           CASE WHEN NOT (role = 'assistant' AND spoken)
               THEN text_body
               WHEN entry_id IN (SELECT m.anchor_entry_id FROM main_messages m
                                 WHERE m.thread_id = x.thread_id AND m.source = 'fallback')
               THEN (SELECT m.text FROM main_messages m
                     WHERE m.thread_id = x.thread_id AND m.source = 'fallback' AND m.anchor_entry_id = x.entry_id)
               -- content 为字符串时没有工具调用：草稿，body 为空（不进索引）
               WHEN json_type(p, '$.message.content') = 'array'
               THEN (SELECT group_concat(m.text, char(10))
                     FROM json_each(p, '$.message.content') c
                     JOIN main_messages m ON m.thread_id = x.thread_id AND m.source = 'tool'
                                          AND m.tool_call_id = json_extract(c.value, '$.id')
                     WHERE json_extract(c.value, '$.type') = 'toolCall' AND json_extract(c.value, '$.name') IN ('tell_owner', 'render_ui', 'render_html'))
           END AS body
    FROM (
        SELECT thread_id, seq, entry_id, ts, p, spoken,
               json_extract(p, '$.message.role') AS role,
               CASE json_type(p, '$.message.content')
                   WHEN 'text' THEN json_extract(p, '$.message.content')
                   WHEN 'array' THEN (
                       SELECT group_concat(json_extract(c.value, '$.text'), char(10))
                       FROM json_each(p, '$.message.content') c
                       WHERE json_extract(c.value, '$.type') = 'text' AND json_type(c.value, '$.text') = 'text')
               END AS text_body
        FROM (
            SELECT e.thread_id, e.seq, e.entry_id, COALESCE(e.ts, 0) AS ts,
                   CASE WHEN json_valid(CAST(e.payload AS TEXT)) THEN CAST(e.payload AS TEXT) ELSE '{}' END AS p,
                   COALESCE(t.main = 1 AND e.ts >= (SELECT b.speech_since FROM bots b
                                                    WHERE b.id = t.bot_id OR (t.bot_id IS NULL AND b.is_primary = 1)), 0) AS spoken
            FROM entries e JOIN threads t ON t.id = e.thread_id
            WHERE e.type = 'message' AND e.stale = 0 AND instr(e.file, '/') = 0
        )
    ) x
)
WHERE role IN ('user', 'assistant') AND body IS NOT NULL AND trim(body) <> '';
DROP TABLE health_syncs;
DROP TABLE health_days;
ALTER TABLE owner DROP COLUMN health_consent_at;
