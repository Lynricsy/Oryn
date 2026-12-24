-- +goose Up
-- 把 orb 里改过的配置应用到全局或项目之后，留着应用前的内容，供主人撤回。撤回成功即删除这一行。
CREATE TABLE config_applies (
    id         TEXT    PRIMARY KEY,                                              -- cfa_<ULID>
    copy_id    TEXT    NOT NULL REFERENCES config_copies (id) ON DELETE CASCADE,
    project_id TEXT    REFERENCES projects (id) ON DELETE CASCADE,               -- NULL = 全局
    undo_enc   BLOB    NOT NULL,                                                 -- 以主密钥加密：每个文件应用前的内容与应用后的哈希
    created_at INTEGER NOT NULL
);
CREATE INDEX config_applies_copy ON config_applies (copy_id);
CREATE INDEX config_applies_project ON config_applies (project_id) WHERE project_id IS NOT NULL;

-- +goose Down
DROP TABLE config_applies;
