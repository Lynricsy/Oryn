-- +goose Up
-- 已受理的消息在送达之前连同正文落库：控制面重启后自动续投，或（无法确认有没有送达时）还给主人。
--   seq：受理顺序；state：queued 没写给 agent；written 写出了、没有应答；accepted agent 收下了、会话里还没出现；
--        held 搬迁期间暂持（正文在 threads.startup_frames）；done 送达或已由撤回接管；returned 没有送达，正文已还给主人。
--   frame / attachments：受理时的命令帧与附件 id，到终态即清空；origin / source / tag：谁发的、哪次投递。
--   resumes：控制面重启后为它叫醒过几次 orb；-1 = 主人在它送出之前停止了线程，重启后不再送。
--   stopped：写出之后又写过停止，那时还没在排队区或会话里认出它；agent 可能已把它作废，控制面重启后不能当作已经送达。
--   anchor / sha：写出那一刻的 threads.last_seq 与实际写出的正文的 sha256，据此在会话记录里认出它。
ALTER TABLE thread_sends ADD COLUMN seq INTEGER NOT NULL DEFAULT 0;
ALTER TABLE thread_sends ADD COLUMN state TEXT NOT NULL DEFAULT 'done' CHECK (state IN ('queued', 'written', 'accepted', 'held', 'done', 'returned'));
ALTER TABLE thread_sends ADD COLUMN frame BLOB;
ALTER TABLE thread_sends ADD COLUMN attachments TEXT NOT NULL DEFAULT '[]';
ALTER TABLE thread_sends ADD COLUMN origin INTEGER NOT NULL DEFAULT 0;
ALTER TABLE thread_sends ADD COLUMN source INTEGER NOT NULL DEFAULT 0;
ALTER TABLE thread_sends ADD COLUMN tag TEXT NOT NULL DEFAULT '';
ALTER TABLE thread_sends ADD COLUMN resumes INTEGER NOT NULL DEFAULT 0;
ALTER TABLE thread_sends ADD COLUMN stopped INTEGER NOT NULL DEFAULT 0;
ALTER TABLE thread_sends ADD COLUMN anchor INTEGER NOT NULL DEFAULT 0;
ALTER TABLE thread_sends ADD COLUMN sha TEXT NOT NULL DEFAULT '';
-- 撤回的是 thread_sends 里的哪一条（空 = 没有记录）：确认移走之后去图的那份回到那一条，与别的消息一样送达
ALTER TABLE recalled_messages ADD COLUMN send_key TEXT NOT NULL DEFAULT '';
CREATE INDEX thread_sends_open ON thread_sends (thread_id, seq) WHERE frame IS NOT NULL;

-- +goose Down
DROP INDEX thread_sends_open;
ALTER TABLE recalled_messages DROP COLUMN send_key;
ALTER TABLE thread_sends DROP COLUMN sha;
ALTER TABLE thread_sends DROP COLUMN anchor;
ALTER TABLE thread_sends DROP COLUMN stopped;
ALTER TABLE thread_sends DROP COLUMN resumes;
ALTER TABLE thread_sends DROP COLUMN tag;
ALTER TABLE thread_sends DROP COLUMN source;
ALTER TABLE thread_sends DROP COLUMN origin;
ALTER TABLE thread_sends DROP COLUMN attachments;
ALTER TABLE thread_sends DROP COLUMN frame;
ALTER TABLE thread_sends DROP COLUMN state;
ALTER TABLE thread_sends DROP COLUMN seq;
