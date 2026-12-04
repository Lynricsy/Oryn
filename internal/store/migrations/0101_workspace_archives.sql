-- +goose Up
-- M39：工作区归档（闲置回收的离盘保存；跨 provider 热换的中转）。文件在 data_dir/workspace-archives/<id>.oss。
CREATE TABLE workspace_archives (
    id              TEXT    PRIMARY KEY,                       -- wsa_<ULID>
    orb_id          TEXT    NOT NULL REFERENCES orbs (id),     -- 来源 orb；软删除后行仍在
    project_id      TEXT    REFERENCES projects (id) ON DELETE SET NULL,
    provider_id     TEXT    NOT NULL,                          -- 来源规格，恢复时优先沿用
    type            TEXT    NOT NULL,
    github_identity TEXT    NOT NULL DEFAULT '',               -- 同 orbs.github_identity
    automation      BOOLEAN NOT NULL DEFAULT 0,
    untrusted       BOOLEAN NOT NULL DEFAULT 0,                -- 来源 orb 的不可信标记（M38），恢复原样沿用
    -- JSON：{profileId: "bpf_…" | "" (显式无), profileMode, egressOverride}，导出时从来源 orb 读取；
    -- "" 与缺省都表示无 Profile，恢复绝不回落到项目默认
    desktop_state   BLOB    NOT NULL DEFAULT '{}',
    purpose         TEXT    NOT NULL CHECK (purpose IN ('reclaim', 'transfer')),
    state           TEXT    NOT NULL CHECK (state IN ('exporting', 'verifying', 'ready', 'failed', 'deleted')),
    size_bytes      INTEGER NOT NULL DEFAULT 0,                -- 密文字节数（总量上限按它算）
    content_sha256  TEXT,                                      -- 明文 tar 流的 sha256
    manifest        BLOB,                                      -- JSON：orbd 导出的 manifest，含源端 WorkspaceInspect
    error_code      TEXT,                                      -- quota_exceeded | export_failed | export_interrupted | verify_failed | no_sandbox | user_activity | …
    error           TEXT,
    started_at      INTEGER NOT NULL,
    ready_at        INTEGER,
    expires_at      INTEGER,                                   -- 保留时长 > 0 时 = 删盘时刻 + 保留时长；NULL = 跟随线程
    deleted_at      INTEGER
);
CREATE INDEX workspace_archives_orb   ON workspace_archives (orb_id, state);
CREATE INDEX workspace_archives_state ON workspace_archives (state, expires_at);

-- 回收后线程的 orb_id 为空，由它指向可恢复的归档
ALTER TABLE threads ADD COLUMN workspace_archive_id TEXT REFERENCES workspace_archives (id) ON DELETE SET NULL;
CREATE INDEX threads_workspace_archive ON threads (workspace_archive_id) WHERE workspace_archive_id IS NOT NULL;

-- transfer：本次导出的临时归档；restore：被恢复的归档
ALTER TABLE swap_ops ADD COLUMN archive_id TEXT REFERENCES workspace_archives (id);

-- 控制面直接建的验收沙箱（不属于任何线程）：agent | restore_check
ALTER TABLE sandboxes ADD COLUMN purpose TEXT NOT NULL DEFAULT 'agent' CHECK (purpose IN ('agent', 'restore_check'));

-- +goose Down
ALTER TABLE sandboxes DROP COLUMN purpose;
ALTER TABLE swap_ops DROP COLUMN archive_id;
DROP INDEX threads_workspace_archive;
ALTER TABLE threads DROP COLUMN workspace_archive_id;
DROP TABLE workspace_archives;
