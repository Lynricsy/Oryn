-- +goose Up
-- 一条线程一行。活动起点和收尾标记随线程状态提交，重启后不把上次的答复认作本次。
CREATE TABLE thread_results (
    thread_id TEXT PRIMARY KEY REFERENCES threads(id) ON DELETE CASCADE,
    outcome TEXT NOT NULL CHECK (outcome IN ('completed','stopped')),
    finished_at INTEGER NOT NULL,
    from_seq INTEGER NOT NULL,
    end_seq INTEGER NOT NULL,
    from_turn TEXT,
    to_turn TEXT,
    excerpt TEXT NOT NULL,
    changes_state TEXT NOT NULL CHECK (changes_state IN ('tracking','collecting','pending','ready','none')),
    changes TEXT,
    files TEXT,
    active_from INTEGER,
    active_after TEXT,
    collect_after TEXT,
    active_auto BOOLEAN NOT NULL DEFAULT 0,
    collect_at INTEGER,
    collect_from INTEGER,
    expected TEXT,
    stopped BOOLEAN NOT NULL DEFAULT 0,
    check_quiet BOOLEAN NOT NULL DEFAULT 0,
    CHECK (changes_state = 'collecting' OR (changes_state = 'ready') = (changes IS NOT NULL)),
    CHECK ((changes IS NULL) = (files IS NULL))
);

-- 线程多时只从未读的几十行查起，不扫描全部历史记录和文件清单。
CREATE INDEX threads_result_inbox ON threads(id)
WHERE kind='work' AND hidden=0 AND bot_only=0 AND archived_at IS NULL AND state='idle' AND unread=1;

-- 升级时没有活动起点。只给最近未读的补结论，不用最后一轮的快照冒充整次活动。
INSERT INTO thread_results(thread_id,outcome,finished_at,from_seq,end_seq,excerpt,changes_state,collect_at,collect_from,check_quiet)
SELECT id,'completed',0,0,0,'','collecting',state_changed_at,-1,1 FROM threads
WHERE kind='work' AND hidden=0 AND state='idle' AND unread=1 AND state_changed_at >= (unixepoch()-86400)*1000;

-- +goose Down
DROP INDEX threads_result_inbox;
DROP TABLE thread_results;
