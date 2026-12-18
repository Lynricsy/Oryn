-- +goose Up
-- 主线上的视图（render_ui / render_html）自己就是一次投递：落 main_messages（正文为视图标题），口径与 tell_owner 相同，
-- 主人可以按标题搜到。其余口径与 0106 相同；search_main_messages_ai 按 tool_call_id 找条目再从视图取正文，不必重建。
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
                     WHERE json_extract(c.value, '$.type') = 'toolCall' AND json_extract(c.value, '$.name') = 'tell_owner')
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
