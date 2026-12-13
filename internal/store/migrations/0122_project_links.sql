-- +goose Up
-- M53：关联项目（多仓库线程）。
-- project_links：项目 A 可以挂载项目 B 的仓库，按方向分别存；删任一项目级联删除。
--   mount_name：挂载目录名 ~/workspace/linked/<mount_name>，规则 ^[a-z0-9][a-z0-9._-]{0,39}$（服务层校验）。
--   auto_mount：A 的新线程缺省挂载 B。
CREATE TABLE project_links (
    project_id        TEXT    NOT NULL REFERENCES projects (id) ON DELETE CASCADE,
    linked_project_id TEXT    NOT NULL REFERENCES projects (id) ON DELETE CASCADE,
    mount_name        TEXT    NOT NULL,
    auto_mount        BOOLEAN NOT NULL DEFAULT 0,
    note              TEXT    NOT NULL DEFAULT '',
    created_at        INTEGER NOT NULL,
    updated_at        INTEGER NOT NULL,
    PRIMARY KEY (project_id, linked_project_id),
    UNIQUE (project_id, mount_name),
    CHECK (project_id <> linked_project_id)
) WITHOUT ROWID;
CREATE INDEX project_links_linked ON project_links (linked_project_id);

-- orb_repos：一台 orb 上挂载的关联仓库（磁盘、出站策略、setup 都按 orb）。orb 是软删除，行随之保留供恢复时读取；
-- 不提供卸载，行只增不删（项目被删除时级联删除）。state：pending 待克隆 / ready 已检出 / failed 克隆失败（error 写原因）。
CREATE TABLE orb_repos (
    orb_id     TEXT    NOT NULL REFERENCES orbs (id) ON DELETE CASCADE,
    project_id TEXT    NOT NULL REFERENCES projects (id) ON DELETE CASCADE,
    mount_name TEXT    NOT NULL,
    state      TEXT    NOT NULL DEFAULT 'pending' CHECK (state IN ('pending', 'ready', 'failed')),
    error      TEXT,
    created_at INTEGER NOT NULL,
    PRIMARY KEY (orb_id, project_id),
    UNIQUE (orb_id, mount_name)
) WITHOUT ROWID;
CREATE INDEX orb_repos_project ON orb_repos (project_id);

-- thread_work_states 改为一线程每个仓库（主项目与各关联项目）一行，主键 (thread_id, project_id)。
-- 没有别的表引用它，直接重建；现有行归线程的项目，没有项目的线程的行丢弃。
CREATE TABLE thread_work_states_new (
    thread_id             TEXT    NOT NULL REFERENCES threads (id) ON DELETE CASCADE,
    project_id            TEXT    NOT NULL REFERENCES projects (id) ON DELETE CASCADE,
    head                  TEXT,
    uncommitted           INTEGER NOT NULL,
    uncommitted_truncated INTEGER NOT NULL DEFAULT 0,
    boundary              TEXT,
    commits               TEXT    NOT NULL DEFAULT '[]',
    commits_truncated     INTEGER NOT NULL DEFAULT 0,
    sampled_at            INTEGER NOT NULL,
    state                 TEXT    NOT NULL DEFAULT 'unverified' CHECK (state IN ('pushed', 'unpushed', 'pending', 'unverified')),
    unpushed              INTEGER,
    checked_at            INTEGER,
    PRIMARY KEY (thread_id, project_id)
);
INSERT INTO thread_work_states_new (thread_id, project_id, head, uncommitted, uncommitted_truncated, boundary, commits,
    commits_truncated, sampled_at, state, unpushed, checked_at)
SELECT w.thread_id, t.project_id, w.head, w.uncommitted, w.uncommitted_truncated, w.boundary, w.commits,
    w.commits_truncated, w.sampled_at, w.state, w.unpushed, w.checked_at
FROM thread_work_states w JOIN threads t ON t.id = w.thread_id
WHERE t.project_id IS NOT NULL;
DROP TABLE thread_work_states;
ALTER TABLE thread_work_states_new RENAME TO thread_work_states;

-- +goose Down
CREATE TABLE thread_work_states_old (
    thread_id             TEXT    PRIMARY KEY REFERENCES threads (id) ON DELETE CASCADE,
    head                  TEXT,
    uncommitted           INTEGER NOT NULL,
    uncommitted_truncated INTEGER NOT NULL DEFAULT 0,
    boundary              TEXT,
    commits               TEXT    NOT NULL DEFAULT '[]',
    commits_truncated     INTEGER NOT NULL DEFAULT 0,
    sampled_at            INTEGER NOT NULL,
    state                 TEXT    NOT NULL DEFAULT 'unverified' CHECK (state IN ('pushed', 'unpushed', 'pending', 'unverified')),
    unpushed              INTEGER,
    checked_at            INTEGER
);
INSERT INTO thread_work_states_old (thread_id, head, uncommitted, uncommitted_truncated, boundary, commits,
    commits_truncated, sampled_at, state, unpushed, checked_at)
SELECT w.thread_id, w.head, w.uncommitted, w.uncommitted_truncated, w.boundary, w.commits,
    w.commits_truncated, w.sampled_at, w.state, w.unpushed, w.checked_at
FROM thread_work_states w JOIN threads t ON t.id = w.thread_id AND t.project_id = w.project_id;
DROP TABLE thread_work_states;
ALTER TABLE thread_work_states_old RENAME TO thread_work_states;
DROP TABLE orb_repos;
DROP TABLE project_links;
