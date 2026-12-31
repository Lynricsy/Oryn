-- +goose Up
-- 清理分支：从 GitHub 删掉已经合并的分支。一行一个分支，删之前先写好，删完补上结果；提交号与分支当时的样子留在行里，
-- 之后用它恢复。
CREATE TABLE branch_cleanups (
    id            INTEGER PRIMARY KEY AUTOINCREMENT,
    project_id    TEXT    NOT NULL REFERENCES projects (id) ON DELETE CASCADE,
    repo_id       TEXT    NOT NULL,             -- GitHub 仓库的不可变 id：改名不变，同一地址换了仓库就对不上
    run           TEXT    NOT NULL,             -- 同一次清理的行相同
    name          TEXT    NOT NULL,             -- 不含 refs/heads/
    sha           TEXT    NOT NULL,             -- 主人看到名单时的头提交，也是恢复用的
    branch        TEXT    NOT NULL,             -- 当时的 ProjectRepoBranch（JSON）
    no_thread     BOOLEAN NOT NULL DEFAULT 0,   -- 主人单独勾的：没有线程记录也删
    outcome       TEXT,                         -- NULL = 还没轮到
    detail        TEXT,                         -- GitHub 拒绝时的原话
    restored      TEXT,                         -- done，或没恢复成的原因；NULL = 没恢复过
    restore_detail TEXT,
    created_at    INTEGER NOT NULL,
    done_at       INTEGER
);
CREATE INDEX branch_cleanups_project ON branch_cleanups (project_id, id);
-- 线程停在哪个分支（采样时）；NULL = 还没采到，或 HEAD 不在分支上。旧行在线程下一次采样时补上。
ALTER TABLE thread_work_states ADD COLUMN branch TEXT;

-- +goose Down
ALTER TABLE thread_work_states DROP COLUMN branch;
DROP TABLE branch_cleanups;
