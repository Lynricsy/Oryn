-- +goose Up
-- 写给 agent 的带附件的消息（T28）。写出之前落盘：之后打码时据此撤回，控制面重启过也认得出哪张图是哪个附件，并如实告诉主人撤没撤回来。
-- 会话静止时删掉没有结果可报的；有结果的只留开头一小段正文，主人看过后清空。
CREATE TABLE sent_images (
    key        TEXT PRIMARY KEY,
    thread_id  TEXT NOT NULL REFERENCES threads (id) ON DELETE CASCADE,
    agent      TEXT NOT NULL DEFAULT '',            -- 空 = 主 agent；否则是子 agent 的 id
    proc       TEXT NOT NULL,                       -- 收下它的 Core 进程；'-' = 已经退出
    message    TEXT NOT NULL,
    refs       TEXT NOT NULL,                       -- JSON 数组：附件与内联图片的来源
    image_refs TEXT NOT NULL DEFAULT '[]',          -- JSON 数组：内联图片依次的来源，不明的为空串
    origin     INTEGER NOT NULL DEFAULT 0,
    source     INTEGER NOT NULL DEFAULT 0,
    queue_id   TEXT NOT NULL DEFAULT '',            -- Core 的队列 id，只在 proc 里有意义；空 = 还没见它排进去
    hashes     TEXT NOT NULL DEFAULT '[]',          -- JSON 数组：Core 转码之后各张内联图片的 sha256
    taken      INTEGER NOT NULL DEFAULT 0 CHECK (taken IN (0, 1)), -- 1 = 已经写进会话：模型读到了
    outcome    TEXT NOT NULL DEFAULT '' CHECK (outcome IN ('', 'pending', 'read', 'unknown', 'seen')),
                                                    -- pending = 打了码、正在撤回；read = 没遮的图已被读到；unknown = 无法确认；seen = 主人看过了
    created_at INTEGER NOT NULL
) WITHOUT ROWID;
CREATE INDEX sent_images_thread ON sent_images (thread_id, created_at);

-- +goose Down
DROP TABLE sent_images;
