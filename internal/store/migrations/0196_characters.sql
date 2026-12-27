-- +goose Up
-- 自己做的角色。current 是现在用的那一版；deleted_at 非空 = 在「最近删除」里。
-- worn_by 是删除那一刻正在用它的 Bot（id 的 JSON 数组），恢复时还给仍是默认头像的那几个。
CREATE TABLE characters (
    id         TEXT PRIMARY KEY,
    current    INTEGER NOT NULL,
    worn_by    TEXT NOT NULL DEFAULT '[]',
    created_at INTEGER NOT NULL,
    updated_at INTEGER NOT NULL,
    deleted_at INTEGER
);
-- 每一版的角色包（JSON）；里面的图片写成 sha256，文件在 <data_dir>/characters/<角色 id>/<sha256>，各版共用没变的。
CREATE TABLE character_versions (
    character_id TEXT    NOT NULL REFERENCES characters (id) ON DELETE CASCADE,
    version      INTEGER NOT NULL,
    pack         TEXT    NOT NULL,
    created_at   INTEGER NOT NULL,
    PRIMARY KEY (character_id, version)
) WITHOUT ROWID;

-- +goose Down
DROP TABLE character_versions;
DROP TABLE characters;
