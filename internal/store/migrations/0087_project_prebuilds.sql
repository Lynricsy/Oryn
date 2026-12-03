-- +goose Up
-- M35：项目快照后台预构建的状态，键同 project_snapshots（项目、provider、类型）。持久化是为了让重启后
-- min_interval 与失败退避不清零。
CREATE TABLE project_prebuilds (
    project_id    TEXT    NOT NULL REFERENCES projects (id) ON DELETE CASCADE,
    provider_id   TEXT    NOT NULL REFERENCES providers (id) ON DELETE CASCADE,
    type          TEXT    NOT NULL,
    target_sha    TEXT    NOT NULL DEFAULT '',  -- 最近一次观察到的基线提交
    seen_at       INTEGER,                      -- target_sha 首次被观察到的时间（debounce 的起点）
    started_at    INTEGER,                      -- 最近一次开建的时间（min_interval 的起点）
    started_sha   TEXT,                         -- 最近一次开建时的目标提交（失败退避记在它上面）
    orb_id        TEXT,                         -- 进行中的构建 orb；NULL = 没有在建
    failed_sha    TEXT,                         -- 最近一次失败的目标提交
    backoff_until INTEGER,                      -- failed_sha 的退避截止时间
    last_error    TEXT,
    fast_hash     TEXT,                         -- 从基础镜像构建、setup 短于 min_setup 未发布时的配置哈希
    fast_sha      TEXT,                         -- 同上，当时的基线提交
    PRIMARY KEY (project_id, provider_id, type)
);
CREATE INDEX project_prebuilds_orb ON project_prebuilds (orb_id) WHERE orb_id IS NOT NULL;

-- +goose Down
DROP TABLE project_prebuilds;
