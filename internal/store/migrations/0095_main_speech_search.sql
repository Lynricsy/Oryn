-- +goose Up
-- M41：主线（threads.main = 1）在主 Bot 的 speech_since 及之后只有发给主人的话进索引，正文取落库的那份（main_messages）：
-- assistant 条目里的 tell_owner 调用按调用 id 对上 source = tool 的消息；兜底消息按 anchor_entry_id 对上它锚定的条目。
-- 被拒绝的 tell_owner（没有落库）与其余 assistant 正文是幕后草稿，不进索引。之前的条目、其它线程与 user 消息口径不变
-- （transcript.Speech 是同一口径的 Go 版）。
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
                   COALESCE(t.main = 1 AND e.ts >= (SELECT b.speech_since FROM bots b WHERE b.is_primary = 1), 0) AS spoken
            FROM entries e JOIN threads t ON t.id = e.thread_id
            WHERE e.type = 'message' AND e.stale = 0 AND instr(e.file, '/') = 0
        )
    ) x
)
WHERE role IN ('user', 'assistant') AND body IS NOT NULL AND trim(body) <> '';

-- 主线消息通常晚于承载它的条目落库（tell_owner 在 assistant 消息写完后才执行；兜底在回合结束约 3 秒后）：落库时按新口径
-- 重建对应的条目。tell_owner 的条目在该线程最近 500 条里按调用 id 找（更晚才入库的条目由入库触发器按新口径建）。
-- +goose StatementBegin
CREATE TRIGGER search_main_messages_ai AFTER INSERT ON main_messages
BEGIN
    DELETE FROM search_docs WHERE thread_id = NEW.thread_id AND seq IN (
        SELECT e.seq FROM entries e WHERE e.thread_id = NEW.thread_id AND (
            (NEW.source = 'fallback' AND e.entry_id = NEW.anchor_entry_id)
            OR (NEW.source = 'tool' AND instr(CAST(e.payload AS TEXT), NEW.tool_call_id) > 0
                AND e.seq > (SELECT COALESCE(MAX(seq), 0) - 500 FROM entries WHERE thread_id = NEW.thread_id))));
    INSERT OR IGNORE INTO search_docs (thread_id, seq, entry_id, ts, role)
    SELECT thread_id, seq, entry_id, ts, role FROM search_source WHERE thread_id = NEW.thread_id AND seq IN (
        SELECT e.seq FROM entries e WHERE e.thread_id = NEW.thread_id AND (
            (NEW.source = 'fallback' AND e.entry_id = NEW.anchor_entry_id)
            OR (NEW.source = 'tool' AND instr(CAST(e.payload AS TEXT), NEW.tool_call_id) > 0
                AND e.seq > (SELECT COALESCE(MAX(seq), 0) - 500 FROM entries WHERE thread_id = NEW.thread_id))));
    INSERT INTO search_fts (rowid, body)
    SELECT d.id, s.body FROM search_docs d
    JOIN search_source s ON s.thread_id = d.thread_id AND s.seq = d.seq
    WHERE d.thread_id = NEW.thread_id AND d.seq IN (
        SELECT e.seq FROM entries e WHERE e.thread_id = NEW.thread_id AND (
            (NEW.source = 'fallback' AND e.entry_id = NEW.anchor_entry_id)
            OR (NEW.source = 'tool' AND instr(CAST(e.payload AS TEXT), NEW.tool_call_id) > 0
                AND e.seq > (SELECT COALESCE(MAX(seq), 0) - 500 FROM entries WHERE thread_id = NEW.thread_id))))
      AND NOT EXISTS (SELECT 1 FROM search_fts f WHERE f.rowid = d.id);
END;
-- +goose StatementEnd

-- 按旧口径已入索引的主线新条目（0094 之后写入的）按新口径重建。
DELETE FROM search_docs
WHERE thread_id IN (SELECT id FROM threads WHERE main = 1)
  AND ts >= (SELECT speech_since FROM bots WHERE is_primary = 1);
INSERT OR IGNORE INTO search_docs (thread_id, seq, entry_id, ts, role)
SELECT thread_id, seq, entry_id, ts, role FROM search_source
WHERE thread_id IN (SELECT id FROM threads WHERE main = 1)
  AND ts >= (SELECT speech_since FROM bots WHERE is_primary = 1);
INSERT INTO search_fts (rowid, body)
SELECT d.id, s.body FROM search_docs d
JOIN search_source s ON s.thread_id = d.thread_id AND s.seq = d.seq
WHERE d.thread_id IN (SELECT id FROM threads WHERE main = 1)
  AND d.ts >= (SELECT speech_since FROM bots WHERE is_primary = 1)
  AND NOT EXISTS (SELECT 1 FROM search_fts f WHERE f.rowid = d.id);

-- +goose Down
DROP TRIGGER search_main_messages_ai;
DROP VIEW search_source;
CREATE VIEW search_source AS
SELECT thread_id, seq, entry_id, ts, role, body FROM (
    SELECT thread_id, seq, entry_id, ts,
           json_extract(p, '$.message.role') AS role,
           CASE json_type(p, '$.message.content')
               WHEN 'text' THEN json_extract(p, '$.message.content')
               WHEN 'array' THEN (
                   SELECT group_concat(json_extract(c.value, '$.text'), char(10))
                   FROM json_each(p, '$.message.content') c
                   WHERE json_extract(c.value, '$.type') = 'text' AND json_type(c.value, '$.text') = 'text')
           END AS body
    FROM (
        SELECT thread_id, seq, entry_id, COALESCE(ts, 0) AS ts,
               CASE WHEN json_valid(CAST(payload AS TEXT)) THEN CAST(payload AS TEXT) ELSE '{}' END AS p
        FROM entries
        WHERE type = 'message' AND stale = 0 AND instr(file, '/') = 0
    )
)
WHERE role IN ('user', 'assistant') AND body IS NOT NULL AND trim(body) <> '';
