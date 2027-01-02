-- M39 workspace archives (migration 0096): the off-disk copy of an idle orb's workspace (purpose reclaim) and the
-- relay of a cross-provider move (purpose transfer). Live = exporting / verifying / ready. State changes are guarded
-- by the expected current state so a concurrent abort, a restarted control plane or a release never gets overwritten.

-- name: CreateWorkspaceArchive :exec
INSERT INTO workspace_archives (id, orb_id, project_id, provider_id, type, github_identity, automation, untrusted,
                                desktop_state, purpose, state, started_at)
VALUES (@id, @orb_id, sqlc.narg(project_id), @provider_id, @type, @github_identity, @automation, @untrusted,
        @desktop_state, @purpose, 'exporting', @started_at);

-- name: GetWorkspaceArchive :one
SELECT * FROM workspace_archives WHERE id = @id;

-- workspace_only: 1 for legacy archives (including NULL manifests), 0 for full archives,
-- -1 for malformed JSON. Only extract the version from a valid manifest.
-- name: GetThreadArchive :one
SELECT id, orb_id, state, size_bytes, ready_at, expires_at,
       CAST(CASE WHEN NOT json_valid(CAST(manifest AS TEXT)) THEN -1
                 ELSE COALESCE(json_extract(CAST(manifest AS TEXT), '$.version'), 1) = 1 END AS INTEGER) AS workspace_only
FROM workspace_archives
WHERE id = @id AND deleted_at IS NULL;

-- name: ListThreadArchives :many
SELECT id, orb_id, state, size_bytes, ready_at, expires_at,
       CAST(CASE WHEN NOT json_valid(CAST(manifest AS TEXT)) THEN -1
                 ELSE COALESCE(json_extract(CAST(manifest AS TEXT), '$.version'), 1) = 1 END AS INTEGER) AS workspace_only
FROM workspace_archives
WHERE id IN (SELECT value FROM json_each(CAST(@ids AS TEXT))) AND deleted_at IS NULL;

-- Pick the latest move before checking its kind: a transfer supersedes an older restore.
-- name: ListThreadRestores :many
SELECT a.id AS archive_id, s.stage, s.finished_at, s.error_code, s.error
FROM workspace_archives a JOIN swap_ops s ON s.id = (
    SELECT op.id FROM swap_ops op WHERE op.archive_id = a.id ORDER BY op.created_at DESC, op.id DESC LIMIT 1
)
WHERE a.state = 'ready' AND s.kind = 'restore'
  AND a.id IN (SELECT value FROM json_each(CAST(@ids AS TEXT)));

-- name: ListArchivesByState :many
SELECT * FROM workspace_archives WHERE state = @state ORDER BY started_at, id;

-- The orb's archive still in progress (exporting / verifying): one at a time per orb.
-- name: GetActiveArchiveByOrb :one
SELECT * FROM workspace_archives
WHERE orb_id = @orb_id AND state IN ('exporting', 'verifying')
ORDER BY started_at DESC LIMIT 1;

-- Whether the orb must stay quiet for its workspace: 'source' while it is being saved (an archive in progress, or a
-- cross-provider move past the quiesce that has not ended), 'target' while it waits for a saved workspace to be
-- imported, '' otherwise. A held orb gets no resume, no services and no agent.
-- name: OrbWorkspaceHold :one
SELECT CAST(CASE
    WHEN EXISTS (SELECT 1 FROM workspace_archives a WHERE a.orb_id = @orb_id AND a.state IN ('exporting', 'verifying'))
      OR EXISTS (SELECT 1 FROM swap_ops s WHERE s.from_orb_id = @orb_id AND s.kind = 'transfer'
                 AND s.finished_at IS NULL AND s.stage != 'quiesce') THEN 'source'
    WHEN EXISTS (SELECT 1 FROM swap_ops s WHERE s.to_orb_id = @orb_id AND s.kind IN ('transfer', 'restore', 'renew')
                 AND s.finished_at IS NULL AND s.stage IN ('create_orb', 'import')) THEN 'target'
    ELSE '' END AS TEXT);

-- Records the finished export (ciphertext size, plaintext sha256, orbd manifest) and moves on to @state
-- (reclaim to verifying, transfer to ready). 0 rows = the export was aborted meanwhile.
-- name: SetWorkspaceArchiveExported :execrows
UPDATE workspace_archives
SET state = @state, size_bytes = @size_bytes, content_sha256 = @content_sha256, manifest = @manifest,
    ready_at = CASE WHEN @state = 'ready' THEN CAST(@now AS INTEGER) ELSE ready_at END
WHERE id = @id AND state = 'exporting';

-- Reclaim's delete-the-disk commit: verifying to ready, with the expiry (NULL = follows the threads).
-- name: MarkWorkspaceArchiveReady :execrows
UPDATE workspace_archives SET state = 'ready', ready_at = CAST(@now AS INTEGER), expires_at = sqlc.narg(expires_at)
WHERE id = @id AND state = 'verifying';

-- Fails an archive still in progress, recording why.
-- name: FailWorkspaceArchive :execrows
UPDATE workspace_archives SET state = 'failed', error_code = CAST(@error_code AS TEXT), error = sqlc.narg(error),
       details = sqlc.narg(details)
WHERE id = @id AND state IN ('exporting', 'verifying');

-- Soft-deletes an archive (its file is removed by the caller); the row stays for audit.
-- name: SetWorkspaceArchiveDeleted :execrows
UPDATE workspace_archives SET state = 'deleted', deleted_at = CAST(@now AS INTEGER)
WHERE id = @id AND state != 'deleted';

-- Bytes the archive store holds or is about to hold (the total cap counts these).
-- name: SumArchiveBytes :one
SELECT CAST(COALESCE(SUM(size_bytes), 0) AS INTEGER) FROM workspace_archives WHERE state IN ('exporting', 'verifying', 'ready');

-- name: CountThreadsByArchive :one
SELECT COUNT(*) FROM threads WHERE workspace_archive_id = CAST(@archive_id AS TEXT);

-- Reclaim's delete-the-disk commit: every thread of the orb (archived ones included) points at the archive.
-- name: AttachArchiveToOrbThreads :execrows
UPDATE threads SET workspace_archive_id = CAST(@archive_id AS TEXT) WHERE orb_id = CAST(@orb_id AS TEXT);

-- Release of an archive: its threads lose the reference and stay read-only. The archive row is soft-deleted, so the
-- foreign key's ON DELETE SET NULL never fires; this runs in the same transaction as SetWorkspaceArchiveDeleted.
-- name: ClearThreadsArchive :execrows
UPDATE threads SET workspace_archive_id = NULL WHERE workspace_archive_id = CAST(@archive_id AS TEXT);

-- Ready archives past their retention (expires_at NULL = follows the threads, never listed).
-- name: ListExpiredArchives :many
SELECT * FROM workspace_archives
WHERE state = 'ready' AND expires_at IS NOT NULL AND expires_at <= CAST(@now AS INTEGER)
ORDER BY expires_at, id;

-- Reclaim candidates: stopped orbs whose last activity (newest message of any of their threads, archived ones included;
-- the orb's last agent activity; its creation) is at or before @before, oldest first. Excluded: runners, boxes, the
-- assistant's computer, coordinator orbs, sandboxes, pool / prebuild orbs, orbs that never reached ready, orbs without
-- threads or with a non-work thread, orbs taking part in an unfinished move, orbs with an archive in progress and
-- orbs whose reclaim failed after @retry_before (one cut short because the orb was used or orynd restarted does not count).
-- name: ListReclaimCandidates :many
SELECT id, last_activity FROM (
    SELECT o.id,
           CAST(MAX(COALESCE((SELECT MAX(t.last_message_at) FROM threads t WHERE t.orb_id = o.id), 0),
                    COALESCE(o.last_agent_activity_at, 0), o.created_at) AS INTEGER) AS last_activity
    FROM orbs o
    WHERE o.state = 'stopped' AND o.deleted_at IS NULL
      AND o.kind != 'runner' AND o.box = 0 AND o.computer = 0 AND o.coordinator = 0
      AND o.sandbox_network IS NULL AND o.pool_state IS NULL
      AND EXISTS (SELECT 1 FROM orb_events e WHERE e.orb_id = o.id AND e.to_state = 'ready')
      AND EXISTS (SELECT 1 FROM threads t WHERE t.orb_id = o.id)
      AND NOT EXISTS (SELECT 1 FROM threads t WHERE t.orb_id = o.id AND t.kind != 'work')
      AND NOT EXISTS (SELECT 1 FROM swap_ops s WHERE s.finished_at IS NULL AND (s.from_orb_id = o.id OR s.to_orb_id = o.id))
      AND NOT EXISTS (SELECT 1 FROM workspace_archives a WHERE a.orb_id = o.id AND a.state IN ('exporting', 'verifying'))
      AND NOT EXISTS (SELECT 1 FROM workspace_archives a WHERE a.orb_id = o.id AND a.purpose = 'reclaim' AND a.state = 'failed'
                      AND a.error_code NOT IN ('user_activity', 'export_interrupted') AND a.started_at > CAST(@retry_before AS INTEGER))
) WHERE last_activity <= CAST(@before AS INTEGER)
ORDER BY last_activity, id;

-- The last activity of one orb (same formula and exclusions as ListReclaimCandidates, but any live state: the expiry
-- banner shows before the orb has stopped). No row = the orb is never reclaimed.
-- name: OrbReclaimAt :one
SELECT CAST(MAX(COALESCE((SELECT MAX(t.last_message_at) FROM threads t WHERE t.orb_id = o.id), 0),
                COALESCE(o.last_agent_activity_at, 0), o.created_at) AS INTEGER) AS last_activity
FROM orbs o
WHERE o.id = @orb_id AND o.state NOT IN ('deleting', 'deleted') AND o.deleted_at IS NULL AND o.lost_at IS NULL
  AND o.kind != 'runner' AND o.box = 0 AND o.computer = 0 AND o.coordinator = 0
  AND o.sandbox_network IS NULL AND o.pool_state IS NULL
  AND EXISTS (SELECT 1 FROM orb_events e WHERE e.orb_id = o.id AND e.to_state = 'ready')
  AND EXISTS (SELECT 1 FROM threads t WHERE t.orb_id = o.id)
  AND NOT EXISTS (SELECT 1 FROM threads t WHERE t.orb_id = o.id AND t.kind != 'work')
  AND NOT EXISTS (SELECT 1 FROM swap_ops s WHERE s.finished_at IS NULL AND (s.from_orb_id = o.id OR s.to_orb_id = o.id))
  AND NOT EXISTS (SELECT 1 FROM workspace_archives a WHERE a.orb_id = o.id AND a.state IN ('exporting', 'verifying'));

-- Restore's rebind: every thread still parked on the archive moves to the new orb and drops the reference. The row
-- count must equal CountThreadsByArchive read earlier in the same transaction (concurrent deletes shrink both).
-- name: RebindArchivedThreadsCAS :execrows
UPDATE threads SET orb_id = CAST(@to_orb AS TEXT), workspace_archive_id = NULL, updated_at = @updated_at
WHERE orb_id IS NULL AND workspace_archive_id = CAST(@archive_id AS TEXT);

-- The archive store's usage (Usage / the total cap): live archives and their bytes.
-- name: WorkspaceArchiveUsage :one
SELECT CAST(COUNT(*) AS INTEGER) AS count, CAST(COALESCE(SUM(size_bytes), 0) AS INTEGER) AS total_bytes
FROM workspace_archives WHERE state IN ('exporting', 'verifying', 'ready');

-- Why an orb is still kept: its latest reclaim attempt, if that failed for a reason other than the owner using the orb or
-- the control plane restarting.
-- name: GetReclaimBlock :one
SELECT * FROM (
    SELECT * FROM workspace_archives WHERE orb_id = CAST(@orb_id AS TEXT) AND purpose = 'reclaim'
    ORDER BY started_at DESC, id DESC LIMIT 1
) WHERE state = 'failed' AND error_code NOT IN ('user_activity', 'export_interrupted');

-- Keep the archive id so a corrupt restore source can be reported once.
-- name: ListOrbRestoreSources :many
SELECT a.id, CAST(CASE WHEN NOT json_valid(CAST(a.manifest AS TEXT)) THEN -1
                       ELSE COALESCE(json_extract(CAST(a.manifest AS TEXT), '$.version'), 1) = 1 END AS INTEGER) AS workspace_only
FROM swap_ops s JOIN workspace_archives a ON a.id = s.archive_id
WHERE s.to_orb_id = CAST(@orb_id AS TEXT) AND s.kind = 'restore' AND s.stage = 'done';

-- The newest failed archives (Usage's lastFailures), newest first.
-- name: ListRecentArchiveFailures :many
SELECT * FROM workspace_archives WHERE state = 'failed' ORDER BY started_at DESC, id DESC LIMIT @limit;

-- The retention changed (opsconf): ready reclaim archives expire at ready_at + @retention_ms; 0 = NULL (follows the
-- threads). Transfer archives are transient relays and never expire by time.
-- name: SetReclaimArchiveExpiry :execrows
UPDATE workspace_archives
SET expires_at = CASE WHEN CAST(@retention_ms AS INTEGER) > 0 THEN ready_at + CAST(@retention_ms AS INTEGER) ELSE NULL END
WHERE state = 'ready' AND purpose = 'reclaim' AND ready_at IS NOT NULL;
