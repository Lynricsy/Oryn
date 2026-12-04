-- M8: browser profiles, per-orb desktop mirror and profile binding, profile audit events.
-- Lease = browser_profiles.holder_orb_id/holder_screen/held_at; fence is bumped every time the lease changes hands
-- (NULL -> screen, or takeover). Saves must present the fence obtained with the lease.
-- M45: the mirror and binding are per screen (orb_desktops keyed by (orb_id, screen)); the lease holder is a screen
-- of an orb. 'main' is the original :1 display.

-- name: CreateBrowserProfile :exec
INSERT INTO browser_profiles (id, name, avatar_color, created_at, updated_at)
VALUES (@id, @name, sqlc.narg(avatar_color), @now, @now);

-- name: GetBrowserProfile :one
SELECT * FROM browser_profiles WHERE id = @id;

-- name: GetBrowserProfileByName :one
SELECT * FROM browser_profiles WHERE name = @name;

-- name: GetBrowserProfileByHolder :one
SELECT * FROM browser_profiles WHERE holder_orb_id = CAST(@orb_id AS TEXT) AND holder_screen = CAST(@screen AS TEXT);

-- name: ListBrowserProfiles :many
SELECT * FROM browser_profiles ORDER BY name, id;

-- name: CountBrowserProfiles :one
SELECT COUNT(*) FROM browser_profiles;

-- M36: every field is optional (NULL = keep). avatar_color '' clears it back to automatic (NULL);
-- proxy_id '' clears the binding (direct).
-- name: UpdateBrowserProfileMeta :execrows
UPDATE browser_profiles
SET name             = COALESCE(sqlc.narg(name), name),
    avatar_color     = CASE WHEN CAST(sqlc.narg(avatar_color) AS TEXT) IS NULL THEN avatar_color
                            WHEN CAST(sqlc.narg(avatar_color) AS TEXT) = '' THEN NULL
                            ELSE CAST(sqlc.narg(avatar_color) AS TEXT) END,
    agent_selectable = COALESCE(sqlc.narg(agent_selectable), agent_selectable),
    proxy_id         = CASE WHEN CAST(sqlc.narg(proxy_id) AS TEXT) IS NULL THEN proxy_id
                            WHEN CAST(sqlc.narg(proxy_id) AS TEXT) = '' THEN NULL
                            ELSE CAST(sqlc.narg(proxy_id) AS TEXT) END,
    updated_at       = @now
WHERE id = @id;

-- Only when nobody holds the exclusive lease (0 rows + profile exists = profile_in_use).
-- name: DeleteBrowserProfile :execrows
DELETE FROM browser_profiles WHERE id = @id AND holder_orb_id IS NULL;

-- Take the exclusive lease (idempotent for the current holder). Returns the fence the holder must
-- present when saving; sql.ErrNoRows = held by another screen (of this or another orb). A new holder bumps the fence.
-- name: AcquireBrowserProfile :one
UPDATE browser_profiles
SET fence         = CASE WHEN holder_orb_id = CAST(@orb_id AS TEXT) AND holder_screen = CAST(@screen AS TEXT)
                         THEN fence ELSE fence + 1 END,
    held_at       = CASE WHEN holder_orb_id = CAST(@orb_id AS TEXT) AND holder_screen = CAST(@screen AS TEXT)
                         THEN held_at ELSE CAST(@now AS INTEGER) END,
    holder_orb_id = CAST(@orb_id AS TEXT),
    holder_screen = CAST(@screen AS TEXT)
WHERE id = @id AND (holder_orb_id IS NULL
                    OR (holder_orb_id = CAST(@orb_id AS TEXT) AND holder_screen = CAST(@screen AS TEXT)))
RETURNING fence;

-- Takeover: move the lease to (orb_id, screen) unconditionally, compare-and-swap on the fence read before the
-- pre-takeover save. Returns the new fence; sql.ErrNoRows = the lease changed meanwhile (re-read and retry).
-- name: StealBrowserProfile :one
UPDATE browser_profiles
SET holder_orb_id = CAST(@orb_id AS TEXT), holder_screen = CAST(@screen AS TEXT), held_at = CAST(@now AS INTEGER),
    fence = fence + 1, updated_at = CAST(@now AS INTEGER)
WHERE id = @id AND fence = @expected_fence
RETURNING fence;

-- Release whatever leases any screen of this orb holds (fence is kept; the next holder bumps it).
-- name: ReleaseBrowserProfileByOrb :execrows
UPDATE browser_profiles SET holder_orb_id = NULL, holder_screen = NULL, held_at = NULL
WHERE holder_orb_id = CAST(@orb_id AS TEXT);

-- M45: release the lease one screen of an orb holds (fence is kept).
-- name: ReleaseBrowserProfileByScreen :execrows
UPDATE browser_profiles SET holder_orb_id = NULL, holder_screen = NULL, held_at = NULL
WHERE holder_orb_id = CAST(@orb_id AS TEXT) AND holder_screen = CAST(@screen AS TEXT);

-- Commit a new revision; only the holder with the current fence may write.
-- sql.ErrNoRows = fenced (lease moved or re-acquired since): drop the new file, record profile.save_fenced.
-- site_count NULL = orbd reported no count; keep the previous one.
-- name: SaveBrowserProfileRevision :one
UPDATE browser_profiles
SET revision = revision + 1, size_bytes = @size_bytes, content_sha256 = CAST(@content_sha256 AS TEXT),
    saved_at = CAST(@now AS INTEGER), save_error = NULL, updated_at = CAST(@now AS INTEGER),
    site_count = COALESCE(sqlc.narg(site_count), site_count)
WHERE id = @id AND holder_orb_id = CAST(@orb_id AS TEXT) AND holder_screen = CAST(@screen AS TEXT) AND fence = @fence
RETURNING revision;

-- Site count reported with an export whose content matched the current revision (no new revision).
-- Same holder/fence rule as a save; 0 rows = fenced or unchanged.
-- name: SetBrowserProfileSiteCount :execrows
UPDATE browser_profiles SET site_count = @site_count
WHERE id = @id AND holder_orb_id = CAST(@orb_id AS TEXT) AND holder_screen = CAST(@screen AS TEXT) AND fence = @fence;

-- name: SetBrowserProfileSaveError :exec
UPDATE browser_profiles SET save_error = sqlc.narg(save_error), updated_at = @now WHERE id = @id;

-- name: ClearProjectsBrowserProfile :exec
UPDATE projects SET default_browser_profile_id = NULL WHERE default_browser_profile_id = CAST(@profile_id AS TEXT);

-- name: InsertBrowserProfileEvent :exec
INSERT INTO browser_profile_events (profile_id, orb_id, ts, event, detail)
VALUES (@profile_id, sqlc.narg(orb_id), @ts, @event, @detail);

-- name: ListBrowserProfileEvents :many
SELECT * FROM browser_profile_events WHERE profile_id = @profile_id ORDER BY id DESC LIMIT @lim;

-- Representative thread of an orb (earliest created) for holder display.
-- name: GetOrbRepresentativeThread :one
SELECT id, title, created_at FROM threads WHERE orb_id = CAST(@orb_id AS TEXT) ORDER BY created_at, id LIMIT 1;

-- name: GetOrbDesktop :one
SELECT * FROM orb_desktops WHERE orb_id = @orb_id AND screen = @screen;

-- M45: every screen row of an orb, main first.
-- name: ListOrbDesktops :many
SELECT * FROM orb_desktops WHERE orb_id = @orb_id ORDER BY screen <> 'main', screen;

-- M45: non-main screens that are up and idle since before `before` (ms), on ready orbs: candidates for the park
-- loop. Screens that never reported last_active_at are skipped.
-- name: ListIdleOrbScreens :many
SELECT d.orb_id, d.screen, d.last_active_at
FROM orb_desktops d JOIN orbs o ON o.id = d.orb_id
WHERE d.screen <> 'main' AND d.state = 'ready' AND d.last_active_at < CAST(@before AS INTEGER) AND o.state = 'ready'
ORDER BY d.last_active_at, d.orb_id, d.screen;

-- Bind a profile (or none) to a screen of an orb: resets local state, fence and any takeover record.
-- readonly_reason/readonly_at are set only for profile_mode = 'readonly' (reason 'requested').
-- name: UpsertOrbDesktopProfile :exec
INSERT INTO orb_desktops (orb_id, screen, profile_id, profile_mode, takeover, readonly_reason, readonly_at, updated_at)
VALUES (@orb_id, @screen, sqlc.narg(profile_id), @profile_mode, @takeover, sqlc.narg(readonly_reason), sqlc.narg(readonly_at), @now)
ON CONFLICT (orb_id, screen) DO UPDATE SET
    profile_id = excluded.profile_id, profile_mode = excluded.profile_mode, takeover = excluded.takeover,
    fence = 0, readonly_reason = excluded.readonly_reason, readonly_by = NULL, readonly_by_thread_id = NULL,
    readonly_at = excluded.readonly_at, local_rev = -1, profile_error = NULL, updated_at = excluded.updated_at;

-- Mirror of orbd's desktop.state for one screen (only the reported fields). control/apps/windows are JSON; NULL = not
-- reported (old orbd). A new row gets state 'ready'; state/last_active_at come from SetOrbDesktopActivity.
-- name: UpsertOrbDesktopState :exec
INSERT INTO orb_desktops (orb_id, screen, reported, display_ready, browser, dirty, control, apps, windows, updated_at)
VALUES (@orb_id, @screen, 1, @display_ready, @browser, @dirty, sqlc.narg(control), sqlc.narg(apps), sqlc.narg(windows), @now)
ON CONFLICT (orb_id, screen) DO UPDATE SET
    reported = 1, display_ready = excluded.display_ready, browser = excluded.browser,
    dirty = excluded.dirty, control = excluded.control, apps = excluded.apps, windows = excluded.windows,
    updated_at = excluded.updated_at;

-- M45: per-screen state (starting | ready | parked | failed) and last activity (ms; NULL = keep) from desktop.state
-- screens[]; run after UpsertOrbDesktopState in the same transaction. Old orbd never reports them (main stays 'ready').
-- name: SetOrbDesktopActivity :execrows
UPDATE orb_desktops
SET state = @state, last_active_at = COALESCE(sqlc.narg(last_active_at), last_active_at)
WHERE orb_id = @orb_id AND screen = @screen;

-- Mirror of the state snapshot in an orbd local-API reply (browser/control/apps/windows routes). Same as
-- UpsertOrbDesktopState but leaves apps/windows untouched: those come only from desktop.state notifications,
-- so a late HTTP reply cannot roll the window list back.
-- name: UpsertOrbDesktopReply :exec
INSERT INTO orb_desktops (orb_id, screen, reported, display_ready, browser, dirty, control, updated_at)
VALUES (@orb_id, @screen, 1, @display_ready, @browser, @dirty, sqlc.narg(control), @now)
ON CONFLICT (orb_id, screen) DO UPDATE SET
    reported = 1, display_ready = excluded.display_ready, browser = excluded.browser,
    dirty = excluded.dirty, control = excluded.control, updated_at = excluded.updated_at;

-- Result of a sync/checkin: local revision, load error, fence held (0 when not holding); clears takeover.
-- name: SetOrbDesktopLocal :exec
UPDATE orb_desktops
SET local_rev = @local_rev, profile_error = sqlc.narg(profile_error), fence = @fence, takeover = 0, updated_at = @now
WHERE orb_id = @orb_id AND screen = @screen;

-- Demote the previous holder to a read-only user after a takeover (same transaction as StealBrowserProfile).
-- name: DemoteOrbDesktopReadonly :execrows
UPDATE orb_desktops
SET profile_mode = 'readonly', takeover = 0, fence = 0, readonly_reason = 'taken_over',
    readonly_by = sqlc.narg(readonly_by), readonly_by_thread_id = sqlc.narg(readonly_by_thread_id),
    readonly_at = CAST(@now AS INTEGER), updated_at = CAST(@now AS INTEGER)
WHERE orb_id = @orb_id AND screen = @screen AND profile_id = CAST(@profile_id AS TEXT);

-- Read-only users (screens) of profiles (all profiles when profile_id is NULL), excluding deleted orbs.
-- name: ListBrowserProfileReaders :many
SELECT d.orb_id, d.screen, d.profile_id, d.readonly_reason, d.readonly_at
FROM orb_desktops d JOIN orbs o ON o.id = d.orb_id
WHERE d.profile_mode = 'readonly' AND d.profile_id IS NOT NULL
  AND (CAST(sqlc.narg(profile_id) AS TEXT) IS NULL OR d.profile_id = CAST(sqlc.narg(profile_id) AS TEXT))
  AND o.state NOT IN ('deleting', 'deleted')
ORDER BY d.profile_id, d.readonly_at, d.orb_id, d.screen;

-- M36: orbs with a screen bound to a profile (exclusive or read-only), excluding deleted orbs.
-- name: ListOrbDesktopsByProfile :many
SELECT DISTINCT d.orb_id
FROM orb_desktops d JOIN orbs o ON o.id = d.orb_id
WHERE d.profile_id = CAST(@profile_id AS TEXT) AND o.state NOT IN ('deleting', 'deleted')
ORDER BY d.orb_id;

-- M36: orbs whose effective egress is the proxy: an override naming it, or no override (follow the
-- profile) with a bound profile whose proxy_id is it, on any screen. Excludes deleted orbs.
-- name: ListOrbDesktopsUsingProxy :many
SELECT DISTINCT d.orb_id
FROM orb_desktops d
JOIN orbs o ON o.id = d.orb_id
LEFT JOIN browser_profiles p ON p.id = d.profile_id
WHERE o.state NOT IN ('deleting', 'deleted')
  AND (d.proxy_override = CAST(@proxy_id AS TEXT)
       OR (d.proxy_override IS NULL AND p.proxy_id = CAST(@proxy_id AS TEXT)))
ORDER BY d.orb_id;

-- M36: temporary egress override; NULL = follow the profile, '' = direct, bpx_<id> = that proxy.
-- name: SetOrbDesktopProxyOverride :exec
INSERT INTO orb_desktops (orb_id, screen, proxy_override, updated_at)
VALUES (@orb_id, @screen, sqlc.narg(proxy_override), @now)
ON CONFLICT (orb_id, screen) DO UPDATE SET proxy_override = excluded.proxy_override, updated_at = excluded.updated_at;

-- M36: forwarder state reported by orbd (OrbDesktopProxyState JSON); NULL = not reported.
-- name: SetOrbDesktopProxyState :exec
INSERT INTO orb_desktops (orb_id, screen, proxy_state, updated_at)
VALUES (@orb_id, @screen, sqlc.narg(proxy_state), @now)
ON CONFLICT (orb_id, screen) DO UPDATE SET proxy_state = excluded.proxy_state, updated_at = excluded.updated_at;

-- Every screen row of the orb.
-- name: DeleteOrbDesktop :exec
DELETE FROM orb_desktops WHERE orb_id = @orb_id;
