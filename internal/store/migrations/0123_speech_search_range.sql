-- +goose Up
-- 分开两种互斥的来源，让兜底按条目 ID 查找、工具按 seq 范围查找，避免每次发言扫描整条主线的正文。
-- 范围仍按现存最大 seq 减 500（不是最后 500 行，也不是 threads.last_seq）。不改索引内容或已有数据。
DROP TRIGGER search_main_messages_ai;
-- +goose StatementBegin
CREATE TRIGGER search_main_messages_ai AFTER INSERT ON main_messages
BEGIN
    DELETE FROM search_docs WHERE thread_id = NEW.thread_id AND seq IN (
        SELECT seq FROM entries WHERE NEW.source = 'fallback' AND thread_id = NEW.thread_id AND entry_id = NEW.anchor_entry_id
        UNION ALL
        SELECT seq FROM entries WHERE NEW.source = 'tool' AND thread_id = NEW.thread_id
            AND seq > (SELECT COALESCE(MAX(seq), 0) - 500 FROM entries WHERE thread_id = NEW.thread_id)
            AND instr(CAST(payload AS TEXT), NEW.tool_call_id) > 0);
    INSERT OR IGNORE INTO search_docs (thread_id, seq, entry_id, ts, role)
    SELECT thread_id, seq, entry_id, ts, role FROM search_source WHERE thread_id = NEW.thread_id AND seq IN (
        SELECT seq FROM entries WHERE NEW.source = 'fallback' AND thread_id = NEW.thread_id AND entry_id = NEW.anchor_entry_id
        UNION ALL
        SELECT seq FROM entries WHERE NEW.source = 'tool' AND thread_id = NEW.thread_id
            AND seq > (SELECT COALESCE(MAX(seq), 0) - 500 FROM entries WHERE thread_id = NEW.thread_id)
            AND instr(CAST(payload AS TEXT), NEW.tool_call_id) > 0);
    INSERT INTO search_fts (rowid, body)
    SELECT d.id, s.body FROM search_docs d
    JOIN search_source s ON s.thread_id = d.thread_id AND s.seq = d.seq
    WHERE d.thread_id = NEW.thread_id AND d.seq IN (
        SELECT seq FROM entries WHERE NEW.source = 'fallback' AND thread_id = NEW.thread_id AND entry_id = NEW.anchor_entry_id
        UNION ALL
        SELECT seq FROM entries WHERE NEW.source = 'tool' AND thread_id = NEW.thread_id
            AND seq > (SELECT COALESCE(MAX(seq), 0) - 500 FROM entries WHERE thread_id = NEW.thread_id)
            AND instr(CAST(payload AS TEXT), NEW.tool_call_id) > 0)
      AND NOT EXISTS (SELECT 1 FROM search_fts f WHERE f.rowid = d.id);
END;
-- +goose StatementEnd

-- +goose Down
DROP TRIGGER search_main_messages_ai;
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
