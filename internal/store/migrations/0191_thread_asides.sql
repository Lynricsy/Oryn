-- +goose Up
-- 旁问：agent 工作时主人发的、先在旁边回答的消息。消息本身照常走 thread_sends（send_key 是它的键），送达或还给主人之后那边的正文就清掉；
-- 这里留着网页卡片要一直显示的内容：问了什么、答了什么、有没有转给主任务。与会话条目同样存原文，只给主人看，不进分享与导出。
--   core_id：Core 给这条旁问的 id；after_seq：发出时线程的最大 seq，卡片排在它后面
--   status：running 在答；done 答完；failed 没答完
--   handling：none 没有转给主任务；sending / sent 模型整理出的要求（request）正在转、已转；original 没答完，原话转给了主任务；
--             returned 退回了输入框；steered 主人改成了引导
CREATE TABLE thread_asides (
    id         TEXT    PRIMARY KEY,
    thread_id  TEXT    NOT NULL REFERENCES threads(id) ON DELETE CASCADE,
    send_key   TEXT    NOT NULL,
    core_id    TEXT    NOT NULL,
    after_seq  INTEGER NOT NULL,
    question   TEXT    NOT NULL,
    answer     TEXT    NOT NULL DEFAULT '',
    request    TEXT    NOT NULL DEFAULT '',
    status     TEXT    NOT NULL DEFAULT 'running' CHECK (status IN ('running', 'done', 'failed')),
    handling   TEXT    NOT NULL DEFAULT 'none' CHECK (handling IN ('none', 'sending', 'sent', 'original', 'returned', 'steered')),
    created_at INTEGER NOT NULL,
    UNIQUE (thread_id, send_key)
);

-- +goose Down
DROP TABLE thread_asides;
