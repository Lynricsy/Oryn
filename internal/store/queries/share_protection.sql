-- Known secrets and per-share protection state for the public share guard (internal/share/guard.go).

-- name: GetShareProtectionSince :one
SELECT since FROM share_protection WHERE id = 1;

-- name: ListAllChatSecretValues :many
SELECT id, scope, project_id, value_enc, updated_at FROM chat_secrets ORDER BY id;

-- name: ListRetiredSecretValues :many
SELECT * FROM retired_secret_values ORDER BY id;

-- name: DeleteRetiredSecretValue :exec
DELETE FROM retired_secret_values WHERE id = @id;

-- Same value again: keep the earliest known_from; prints made with a lost server key are replaced.
-- name: UpsertSecretFingerprint :exec
INSERT INTO secret_fingerprints (value_mac, key_id, prints, known_from, retired_at)
VALUES (@value_mac, @key_id, @prints, @known_from, @retired_at)
ON CONFLICT (value_mac) DO UPDATE SET known_from = min(known_from, excluded.known_from),
    retired_at = excluded.retired_at, key_id = excluded.key_id, prints = excluded.prints;

-- name: ListSecretFingerprints :many
SELECT * FROM secret_fingerprints ORDER BY id;

-- name: ListSharesToCheck :many
SELECT sqlc.embed(s), t.last_seq, t.transcript_rev FROM thread_shares s JOIN threads t ON t.id = s.thread_id
WHERE s.revoked_at IS NULL ORDER BY s.id;

-- name: SetShareChecked :exec
UPDATE thread_shares SET checked_seq = @checked_seq, masked = @masked, exposed = max(exposed, CAST(@exposed AS INTEGER)) WHERE id = @id;

-- name: SetShareNotified :execrows
UPDATE thread_shares SET notified = @level WHERE id = @id AND notified < @level;

-- name: AddShareOpens :exec
UPDATE thread_shares SET opens = opens + @n, last_open_at = CAST(@at AS INTEGER) WHERE id = @id;

-- name: InsertShareAllowed :exec
INSERT OR IGNORE INTO thread_share_allowed (share_id, mac) VALUES (@share_id, @mac);

-- name: ListShareAllowed :many
SELECT mac FROM thread_share_allowed WHERE share_id = @share_id;

-- name: DeleteShareAllowed :exec
DELETE FROM thread_share_allowed WHERE share_id = @share_id;

-- allow_pending values are named in internal/share/guard.go.
-- name: SetShareAllowConfirmed :exec
UPDATE thread_shares SET findings = @findings, allow_pending = 2 WHERE id = @id;

-- name: SetShareAllowTold :exec
UPDATE thread_shares SET allow_pending = 3 WHERE id = @id AND allow_pending <> 2;

-- name: GetSecretByID :one
SELECT * FROM secrets WHERE id = @id;
