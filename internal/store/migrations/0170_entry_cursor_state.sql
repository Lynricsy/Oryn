-- +goose Up
-- 复制游标的续传状态：
--   0 正常，从 byte_offset 续传；
--   1 待核对：下次连接时把 byte_offset 之前的内容与环境里的会话文件逐条比较一次，不一致才整文件重发；
--   2 重发未完成：entries.reset 已生效、entries.reset_done 尚未落库，下次连接时整文件重发。
ALTER TABLE entry_cursors ADD COLUMN state INTEGER NOT NULL DEFAULT 0;

-- 旧版控制面在 entries.reset 写库失败后仍从旧游标续传，留下旧内容并缺少新文件前面的部分；条数与游标看不出来。
-- 这些线程的 reset_done 照常把 transcript_rev 加一，所以只有它大于 0 的线程需要核对，每个文件核对一次。
-- 没有条目的文件（fork 产物等只推进了游标）不核对。
UPDATE entry_cursors SET state = 1
WHERE thread_id IN (SELECT id FROM threads WHERE transcript_rev > 0)
  AND EXISTS (SELECT 1 FROM entries e WHERE e.thread_id = entry_cursors.thread_id AND e.file = entry_cursors.file);

-- 仍有 stale 条目：重发到一半守护进程重启，或 reset_done 写库失败。
UPDATE entry_cursors SET state = 2
WHERE EXISTS (SELECT 1 FROM entries e WHERE e.thread_id = entry_cursors.thread_id AND e.file = entry_cursors.file AND e.stale = 1);

-- +goose Down
ALTER TABLE entry_cursors DROP COLUMN state;
