-- +goose Up
-- 线程仓库的推送状态：orb 上采样的本地事实（线程回到 idle 后写入）＋控制面用项目仓库核对出的结论。
-- 一线程一行，线程删除时级联删除；项目没有仓库或线程不在仓库里时没有行。
CREATE TABLE thread_work_states (
    thread_id             TEXT    PRIMARY KEY REFERENCES threads (id) ON DELETE CASCADE,
    head                  TEXT,                                    -- 采样时的 HEAD；NULL = HEAD 未出生
    uncommitted           INTEGER NOT NULL,                        -- 相对 HEAD 有改动的文件数（含未跟踪）
    uncommitted_truncated INTEGER NOT NULL DEFAULT 0,
    boundary              TEXT,                                    -- 采样时的基线 merge-base；NULL = 没有基线或只是近似
    commits               TEXT    NOT NULL DEFAULT '[]',           -- boundary..HEAD 的提交 sha（JSON 数组，新的在前）
    commits_truncated     INTEGER NOT NULL DEFAULT 0,
    sampled_at            INTEGER NOT NULL,
    state                 TEXT    NOT NULL DEFAULT 'unverified' CHECK (state IN ('pushed', 'unpushed', 'pending', 'unverified')),
    unpushed              INTEGER,                                 -- 精确的未推送提交数；算不出时 NULL
    checked_at            INTEGER                                  -- 判断所依据的项目仓库读数时间；unverified 时 NULL
);

-- +goose Down
DROP TABLE thread_work_states;
