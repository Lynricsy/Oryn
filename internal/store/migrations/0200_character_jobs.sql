-- +goose Up
-- 制作角色的一次活：先出草稿，主人选中一张后拆图层、检查、装成角色；改一处也是一次。body（JSON）是做到哪一步的全部记录，
-- orynd 重启后照着接着做；图片在 <data_dir>/character-jobs/<id>/。
CREATE TABLE character_jobs (
    id           TEXT PRIMARY KEY,
    bot_id       TEXT    NOT NULL REFERENCES bots (id) ON DELETE CASCADE,
    -- 哪个对话里要求做的：做完了送消息到这里，花费也记在它名下。
    thread_id    TEXT    NOT NULL REFERENCES threads (id) ON DELETE CASCADE,
    state        TEXT    NOT NULL CHECK (state IN ('drafting', 'choosing', 'making', 'checking', 'stuck', 'done', 'failed', 'cancelled')),
    body         TEXT    NOT NULL,
    -- 改一处时开工就有；新角色做完才有。
    character_id TEXT    REFERENCES characters (id) ON DELETE SET NULL,
    version      INTEGER,
    -- 实际花了多少，和 usage_records 里的行同一次写入。unknown 是没拿到结果、不知道收没收费的次数。
    cost_usd     REAL    NOT NULL DEFAULT 0,
    images       INTEGER NOT NULL DEFAULT 0,
    unpriced     INTEGER NOT NULL DEFAULT 0,
    unknown      INTEGER NOT NULL DEFAULT 0,
    created_at   INTEGER NOT NULL,
    updated_at   INTEGER NOT NULL
);
CREATE INDEX character_jobs_character ON character_jobs (character_id);
CREATE INDEX character_jobs_state ON character_jobs (state);
-- 这一版是用哪些原图、按什么说明装出来的（JSON），改一处时从这里接着做；手工放进来的没有。
ALTER TABLE character_versions ADD COLUMN source TEXT;

-- +goose Down
ALTER TABLE character_versions DROP COLUMN source;
DROP TABLE character_jobs;
