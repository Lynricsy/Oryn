-- +goose Up
-- provider 任务增加 resize（不重启 orb，改它的 CPU 与内存）。SQLite 改不了 CHECK，照 0065 重建；索引取 0081 之后的全部。
CREATE TABLE jobs_keep (
    id TEXT, provider_id TEXT, orb_id TEXT, op TEXT, params TEXT, state TEXT, attempt INTEGER, claimed_at INTEGER,
    lease_until INTEGER, finished_at INTEGER, output TEXT, error TEXT, created_at INTEGER, claim_gen INTEGER, result TEXT, claim_key TEXT
);
INSERT INTO jobs_keep SELECT id, provider_id, orb_id, op, params, state, attempt, claimed_at, lease_until, finished_at,
    output, error, created_at, claim_gen, result, claim_key FROM jobs;
DROP TABLE jobs;
CREATE TABLE jobs (
    id          TEXT    PRIMARY KEY,
    provider_id TEXT    NOT NULL REFERENCES providers (id) ON DELETE CASCADE,
    orb_id      TEXT    REFERENCES orbs (id) ON DELETE CASCADE,
    op          TEXT    NOT NULL CHECK (op IN ('spawn', 'pause', 'snapshot', 'delete', 'delete_snapshot', 'set_network', 'resize')),
    params      TEXT    NOT NULL DEFAULT '{}',
    state       TEXT    NOT NULL DEFAULT 'queued' CHECK (state IN ('queued', 'claimed', 'succeeded', 'failed')),
    attempt     INTEGER NOT NULL DEFAULT 0,
    claimed_at  INTEGER,
    lease_until INTEGER,
    finished_at INTEGER,
    output      TEXT    NOT NULL DEFAULT '',
    error       TEXT,
    created_at  INTEGER NOT NULL,
    claim_gen   INTEGER NOT NULL DEFAULT 0,
    result      TEXT,
    claim_key   TEXT    NOT NULL DEFAULT ''
);
INSERT INTO jobs SELECT * FROM jobs_keep;
DROP TABLE jobs_keep;
CREATE INDEX jobs_provider_state_created ON jobs (provider_id, state, created_at);
CREATE INDEX jobs_state_lease_until ON jobs (state, lease_until);
CREATE INDEX jobs_orb_state_created ON jobs (orb_id, state, created_at, id);
CREATE INDEX jobs_orb_op_created ON jobs (orb_id, op, created_at, id);
CREATE INDEX jobs_finished_at ON jobs (finished_at) WHERE finished_at IS NOT NULL;
CREATE INDEX jobs_active ON jobs (provider_id, state) WHERE state IN ('queued', 'claimed');

-- agent 申请换配置：每次由主人批准，批准后就地生效，整台 orb 空闲且占用放得下时自动恢复。
CREATE TABLE orb_resizes (
    id          TEXT    PRIMARY KEY,                                      -- rsz_<ULID>
    orb_id      TEXT    NOT NULL REFERENCES orbs (id) ON DELETE CASCADE,
    thread_id   TEXT    NOT NULL,                                         -- 申请的线程；不加外键，线程删除后仍可恢复原配置
    from_type   TEXT    NOT NULL,                                         -- 恢复时回到的类型
    to_type     TEXT    NOT NULL,
    reason      TEXT    NOT NULL,                                         -- agent 写的理由，未经核实
    state       TEXT    NOT NULL,                                         -- pending | applying | applied；终态 declined | cancelled | failed | restored | superseded | swapped
    error       TEXT,                                                     -- failed 的原因；applied 时为上次没能恢复的原因
    created_at  INTEGER NOT NULL,
    decided_at  INTEGER,
    applied_at  INTEGER,
    finished_at INTEGER
);
-- 一台 orb 同时至多一条待批准（或正在生效）的申请，至多一条已生效、待恢复的
CREATE UNIQUE INDEX orb_resizes_open    ON orb_resizes (orb_id) WHERE state IN ('pending', 'applying');
CREATE UNIQUE INDEX orb_resizes_applied ON orb_resizes (orb_id) WHERE state = 'applied';
CREATE INDEX orb_resizes_orb ON orb_resizes (orb_id, created_at);

-- +goose Down
DROP TABLE orb_resizes;
DELETE FROM jobs WHERE op = 'resize';
CREATE TABLE jobs_keep (
    id TEXT, provider_id TEXT, orb_id TEXT, op TEXT, params TEXT, state TEXT, attempt INTEGER, claimed_at INTEGER,
    lease_until INTEGER, finished_at INTEGER, output TEXT, error TEXT, created_at INTEGER, claim_gen INTEGER, result TEXT, claim_key TEXT
);
INSERT INTO jobs_keep SELECT id, provider_id, orb_id, op, params, state, attempt, claimed_at, lease_until, finished_at,
    output, error, created_at, claim_gen, result, claim_key FROM jobs;
DROP TABLE jobs;
CREATE TABLE jobs (
    id          TEXT    PRIMARY KEY,
    provider_id TEXT    NOT NULL REFERENCES providers (id) ON DELETE CASCADE,
    orb_id      TEXT    REFERENCES orbs (id) ON DELETE CASCADE,
    op          TEXT    NOT NULL CHECK (op IN ('spawn', 'pause', 'snapshot', 'delete', 'delete_snapshot', 'set_network')),
    params      TEXT    NOT NULL DEFAULT '{}',
    state       TEXT    NOT NULL DEFAULT 'queued' CHECK (state IN ('queued', 'claimed', 'succeeded', 'failed')),
    attempt     INTEGER NOT NULL DEFAULT 0,
    claimed_at  INTEGER,
    lease_until INTEGER,
    finished_at INTEGER,
    output      TEXT    NOT NULL DEFAULT '',
    error       TEXT,
    created_at  INTEGER NOT NULL,
    claim_gen   INTEGER NOT NULL DEFAULT 0,
    result      TEXT,
    claim_key   TEXT    NOT NULL DEFAULT ''
);
INSERT INTO jobs SELECT * FROM jobs_keep;
DROP TABLE jobs_keep;
CREATE INDEX jobs_provider_state_created ON jobs (provider_id, state, created_at);
CREATE INDEX jobs_state_lease_until ON jobs (state, lease_until);
CREATE INDEX jobs_orb_state_created ON jobs (orb_id, state, created_at, id);
CREATE INDEX jobs_orb_op_created ON jobs (orb_id, op, created_at, id);
CREATE INDEX jobs_finished_at ON jobs (finished_at) WHERE finished_at IS NOT NULL;
CREATE INDEX jobs_active ON jobs (provider_id, state) WHERE state IN ('queued', 'claimed');
