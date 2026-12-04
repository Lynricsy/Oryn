-- +goose Up
-- M37：orb 搬迁（热换 / 回滚；M39 增加跨 provider 与恢复）的持久化续作。
CREATE TABLE swap_ops (
    id               TEXT    PRIMARY KEY,                 -- swp_<ULID>
    kind             TEXT    NOT NULL,                    -- snapshot | rollback（M39：transfer | restore）；不加 CHECK，见前向兼容
    stage            TEXT    NOT NULL,                    -- quiesce | snapshot | create_orb | probe | rebind（M39：export | import）；终态 done | failed | cancelled
    from_orb_id      TEXT    REFERENCES orbs (id),        -- 被换下的 orb；软删除后行仍在
    to_orb_id        TEXT    REFERENCES orbs (id),        -- 新 orb；create_orb 阶段与 orb 同一事务写入
    snapshot_id      TEXT,                                -- kind = snapshot：受理时生成、先落库再入队
    target_provider  TEXT    NOT NULL,                    -- provider id
    target_type      TEXT    NOT NULL,
    requested_by     TEXT    NOT NULL,                    -- owner | assistant
    error_code       TEXT,
    error            TEXT,
    retain_until     INTEGER,                             -- done 后旧 orb 保留到此刻（毫秒）；NULL = 不保留
    from_released_at INTEGER,                             -- 旧 orb 已交给 DeleteUnused 的时刻
    created_at       INTEGER NOT NULL,
    updated_at       INTEGER NOT NULL,
    finished_at      INTEGER
);
-- 同一台 orb 同时至多一个未结束的搬迁（作为来源或目标）
CREATE UNIQUE INDEX swap_ops_active_from ON swap_ops (from_orb_id) WHERE finished_at IS NULL;
CREATE UNIQUE INDEX swap_ops_active_to   ON swap_ops (to_orb_id)   WHERE finished_at IS NULL AND to_orb_id IS NOT NULL;
CREATE INDEX swap_ops_retain ON swap_ops (retain_until) WHERE stage = 'done' AND from_released_at IS NULL;

-- 受理时这台 orb 上的线程（改绑的对象；也是旧 orb 重连豁免的依据）
CREATE TABLE swap_op_threads (
    op_id     TEXT NOT NULL REFERENCES swap_ops (id) ON DELETE CASCADE,
    thread_id TEXT NOT NULL,                              -- 不加外键：线程删除后保留，豁免照样成立
    PRIMARY KEY (op_id, thread_id)
);
CREATE INDEX swap_op_threads_thread ON swap_op_threads (thread_id);

-- 暂持输入（热换期间、M39 恢复期间）：startup_frames 里的 prompt 只有在主会话消息数 > startup_after 时才视为已送达
ALTER TABLE threads ADD COLUMN startup_after INTEGER NOT NULL DEFAULT 0;

-- +goose Down
ALTER TABLE threads DROP COLUMN startup_after;
DROP TABLE swap_op_threads;
DROP TABLE swap_ops;
