-- +goose Up
-- 没推送的代码在控制面的留存（internal/keep）：每台 orb 的每个仓库一行，只保留最近一轮的样子。环境里不见了的仓库不删，记下
-- gone_at 由主人处理；同一路径又有了仓库时另起一行。
CREATE TABLE kept_repos (
    id          TEXT    PRIMARY KEY,                              -- kpr_<ULID>
    orb_id      TEXT    NOT NULL REFERENCES orbs (id) ON DELETE CASCADE,
    path        TEXT    NOT NULL,                                 -- 相对家目录
    tag         TEXT    NOT NULL,                                 -- orbd 给的标识，没变就不写
    meta        BLOB    NOT NULL,                                 -- OrbKeepRepo 的密文（提交说明、文件名）
    saved_at    INTEGER NOT NULL,
    restored_to TEXT,                                             -- 放回到了哪台 orb
    result      BLOB,                                             -- 最近一次放回的结果（KeptRestoreResult 的密文）
    gone_at     INTEGER                                           -- 从什么时候起环境里没有这个仓库
);
CREATE UNIQUE INDEX kept_repos_live ON kept_repos (orb_id, path) WHERE gone_at IS NULL;
CREATE INDEX kept_repos_orb ON kept_repos (orb_id);
-- 内容：n = 0 的 pack 是完整的一份，之后各轮只有增量；LFS 文件的本体各一条（oid 非空）。
CREATE TABLE kept_repo_packs (
    repo_id TEXT    NOT NULL REFERENCES kept_repos (id) ON DELETE CASCADE,
    n       INTEGER NOT NULL,
    oid     TEXT,
    blob_id TEXT    NOT NULL UNIQUE REFERENCES kept_blobs (id),
    PRIMARY KEY (repo_id, n)
) WITHOUT ROWID;
-- +goose StatementBegin
CREATE TRIGGER kept_repo_packs_orphan AFTER DELETE ON kept_repo_packs
BEGIN
    DELETE FROM kept_blobs WHERE id = OLD.blob_id;
END;
-- +goose StatementEnd
-- 最近一轮的代码没能存好的 orb；存好即删。
CREATE TABLE kept_code_pending (
    orb_id TEXT    PRIMARY KEY REFERENCES orbs (id) ON DELETE CASCADE,
    reason TEXT    NOT NULL,
    since  INTEGER NOT NULL
) WITHOUT ROWID;
ALTER TABLE projects ADD COLUMN keep_unpushed BOOLEAN NOT NULL DEFAULT 1 CHECK (keep_unpushed IN (0, 1));

-- +goose Down
ALTER TABLE projects DROP COLUMN keep_unpushed;
DROP TABLE kept_code_pending;
DROP TRIGGER kept_repo_packs_orphan;
DROP TABLE kept_repo_packs;
DROP TABLE kept_repos;
