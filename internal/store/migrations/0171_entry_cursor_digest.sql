-- +goose Up
-- 已入库部分（byte_offset 之前）的内容校验值，算法见 internal/sessiondigest；'' 表示不知道（本迁移之前入库、还没核对过）。
-- orbd 启动后据此认出自己没在运行时被重写过的会话文件。
ALTER TABLE entry_cursors ADD COLUMN digest TEXT NOT NULL DEFAULT '';

-- 0170 只标出 transcript_rev > 0 的线程；重置与 reset_done 当时都没落库、或守护进程没在运行时文件被重写的，没有留下任何记录。
-- 其余有条目的文件也各核对一次，核对通过时顺便得到校验值，之后随入库累加。
UPDATE entry_cursors SET state = 1
WHERE state = 0 AND byte_offset > 0
  AND EXISTS (SELECT 1 FROM entries e WHERE e.thread_id = entry_cursors.thread_id AND e.file = entry_cursors.file);

-- +goose Down
ALTER TABLE entry_cursors DROP COLUMN digest;
