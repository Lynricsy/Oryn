-- +goose Up
-- M45：共享电脑上每个 Bot 一块屏幕。桌面镜像与 Profile 绑定从「每台 orb 一行」改为「每块屏一行」，
-- 浏览器 Profile 的独占租约持有者从 orb 改为 orb 上的一块屏。屏幕 id 为 ^[a-z0-9]{1,16}$，main 是原有的 :1，
-- 现有行与现有持有者全部归 main。

-- ---------- browser_profiles ----------
-- holder_screen：持有租约的屏；与 holder_orb_id 同时有值或同时为 NULL（取得 / 接管 / 释放的查询一起写）。
-- holder_orb_id 的外键 ON DELETE SET NULL 只清 orb，由触发器把 holder_screen 一并清掉。
ALTER TABLE browser_profiles ADD COLUMN holder_screen TEXT
    CHECK (holder_screen IS NULL OR (length(holder_screen) BETWEEN 1 AND 16 AND holder_screen NOT GLOB '*[^a-z0-9]*'));
UPDATE browser_profiles SET holder_screen = 'main' WHERE holder_orb_id IS NOT NULL;
DROP INDEX browser_profiles_holder;
CREATE UNIQUE INDEX browser_profiles_holder ON browser_profiles (holder_orb_id, holder_screen) WHERE holder_orb_id IS NOT NULL;

-- +goose StatementBegin
CREATE TRIGGER browser_profiles_holder_screen_clear AFTER UPDATE OF holder_orb_id ON browser_profiles
WHEN NEW.holder_orb_id IS NULL AND NEW.holder_screen IS NOT NULL
BEGIN
    UPDATE browser_profiles SET holder_screen = NULL WHERE id = NEW.id;
END;
-- +goose StatementEnd

-- ---------- orb_desktops ----------
-- 主键改为 (orb_id, screen)，SQLite 改不了主键，只能重建（没有别的表引用它）。新增：
-- state：orbd 上报的屏幕状态 starting | ready | parked | failed（旧 orbd 不报，main 视为 ready）；
-- last_active_at：orbd 上报的这块屏最近一次活动（毫秒），控制面的 park 循环按它挑空闲屏；NULL = 未上报。
CREATE TABLE orb_desktops_new (
    orb_id                TEXT    NOT NULL REFERENCES orbs(id) ON DELETE CASCADE,
    screen                TEXT    NOT NULL CHECK (length(screen) BETWEEN 1 AND 16 AND screen NOT GLOB '*[^a-z0-9]*'),
    profile_id            TEXT    REFERENCES browser_profiles(id) ON DELETE SET NULL,
    profile_mode          TEXT    NOT NULL DEFAULT 'exclusive',
    takeover              INTEGER NOT NULL DEFAULT 0,
    fence                 INTEGER NOT NULL DEFAULT 0,
    readonly_reason       TEXT,
    readonly_by           TEXT,
    readonly_by_thread_id TEXT,
    readonly_at           INTEGER,
    local_rev             INTEGER NOT NULL DEFAULT -1,
    profile_error         TEXT,
    reported              INTEGER NOT NULL DEFAULT 0,
    display_ready         INTEGER NOT NULL DEFAULT 0,
    browser               TEXT    NOT NULL DEFAULT 'stopped',
    dirty                 INTEGER NOT NULL DEFAULT 0,
    updated_at            INTEGER NOT NULL,
    control               TEXT,
    apps                  TEXT,
    windows               TEXT,
    proxy_override        TEXT,
    proxy_state           TEXT,
    state                 TEXT    NOT NULL DEFAULT 'ready' CHECK (state IN ('starting', 'ready', 'parked', 'failed')),
    last_active_at        INTEGER,
    PRIMARY KEY (orb_id, screen)
);
INSERT INTO orb_desktops_new (orb_id, screen, profile_id, profile_mode, takeover, fence, readonly_reason, readonly_by,
    readonly_by_thread_id, readonly_at, local_rev, profile_error, reported, display_ready, browser, dirty, updated_at,
    control, apps, windows, proxy_override, proxy_state)
SELECT orb_id, 'main', profile_id, profile_mode, takeover, fence, readonly_reason, readonly_by,
    readonly_by_thread_id, readonly_at, local_rev, profile_error, reported, display_ready, browser, dirty, updated_at,
    control, apps, windows, proxy_override, proxy_state
FROM orb_desktops;
DROP INDEX orb_desktops_profile;
DROP TABLE orb_desktops;
ALTER TABLE orb_desktops_new RENAME TO orb_desktops;
CREATE INDEX orb_desktops_profile ON orb_desktops (profile_id) WHERE profile_id IS NOT NULL;

-- +goose Down
-- 只保留 main：别的屏的绑定行删除，它们持有的租约释放（fence 不动，下一位持有者递增）。
UPDATE browser_profiles SET holder_orb_id = NULL, held_at = NULL
WHERE holder_orb_id IS NOT NULL AND holder_screen IS NOT NULL AND holder_screen <> 'main';

CREATE TABLE orb_desktops_old (
    orb_id                TEXT    PRIMARY KEY REFERENCES orbs(id) ON DELETE CASCADE,
    profile_id            TEXT    REFERENCES browser_profiles(id) ON DELETE SET NULL,
    profile_mode          TEXT    NOT NULL DEFAULT 'exclusive',
    takeover              INTEGER NOT NULL DEFAULT 0,
    fence                 INTEGER NOT NULL DEFAULT 0,
    readonly_reason       TEXT,
    readonly_by           TEXT,
    readonly_by_thread_id TEXT,
    readonly_at           INTEGER,
    local_rev             INTEGER NOT NULL DEFAULT -1,
    profile_error         TEXT,
    reported              INTEGER NOT NULL DEFAULT 0,
    display_ready         INTEGER NOT NULL DEFAULT 0,
    browser               TEXT    NOT NULL DEFAULT 'stopped',
    dirty                 INTEGER NOT NULL DEFAULT 0,
    updated_at            INTEGER NOT NULL,
    control               TEXT,
    apps                  TEXT,
    windows               TEXT,
    proxy_override        TEXT,
    proxy_state           TEXT
);
INSERT INTO orb_desktops_old (orb_id, profile_id, profile_mode, takeover, fence, readonly_reason, readonly_by,
    readonly_by_thread_id, readonly_at, local_rev, profile_error, reported, display_ready, browser, dirty, updated_at,
    control, apps, windows, proxy_override, proxy_state)
SELECT orb_id, profile_id, profile_mode, takeover, fence, readonly_reason, readonly_by,
    readonly_by_thread_id, readonly_at, local_rev, profile_error, reported, display_ready, browser, dirty, updated_at,
    control, apps, windows, proxy_override, proxy_state
FROM orb_desktops WHERE screen = 'main';
DROP INDEX orb_desktops_profile;
DROP TABLE orb_desktops;
ALTER TABLE orb_desktops_old RENAME TO orb_desktops;
CREATE INDEX orb_desktops_profile ON orb_desktops (profile_id) WHERE profile_id IS NOT NULL;

DROP TRIGGER browser_profiles_holder_screen_clear;
DROP INDEX browser_profiles_holder;
CREATE UNIQUE INDEX browser_profiles_holder ON browser_profiles (holder_orb_id) WHERE holder_orb_id IS NOT NULL;
ALTER TABLE browser_profiles DROP COLUMN holder_screen;
