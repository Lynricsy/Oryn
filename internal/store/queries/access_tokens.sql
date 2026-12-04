-- M38: scoped access tokens (oat_..., only the hash is stored) and the external thread API. See docs/plan-m38.md.

-- ---------- tokens ----------

-- name: CreateAccessToken :exec
INSERT INTO access_tokens (id, name, token_hash, hint, scopes, project_scoped, created_at, expires_at)
VALUES (@id, @name, @token_hash, @hint, @scopes, @project_scoped, @created_at, CAST(@expires_at AS INTEGER));

-- name: AddAccessTokenProject :exec
INSERT INTO access_token_projects (token_id, project_id) VALUES (@token_id, @project_id);

-- name: GetAccessToken :one
SELECT * FROM access_tokens WHERE id = @id;

-- name: GetAccessTokenByHash :one
SELECT * FROM access_tokens WHERE token_hash = @token_hash;

-- Revoked and expired tokens included; newest first.
-- name: ListAccessTokens :many
SELECT * FROM access_tokens ORDER BY created_at DESC, id DESC;

-- name: ListAccessTokenProjects :many
SELECT project_id FROM access_token_projects WHERE token_id = @token_id ORDER BY project_id;

-- Tokens that still authenticate (not revoked, not expired); the 50-token cap counts these.
-- name: CountActiveAccessTokens :one
SELECT COUNT(*) FROM access_tokens WHERE revoked_at IS NULL AND expires_at > CAST(@now AS INTEGER);

-- Only touches a live row: revoking twice changes nothing (and the caller writes no second audit row).
-- name: RevokeAccessToken :execrows
UPDATE access_tokens SET revoked_at = CAST(@revoked_at AS INTEGER) WHERE id = @id AND revoked_at IS NULL;

-- name: TouchAccessToken :exec
UPDATE access_tokens SET last_used_at = CAST(@last_used_at AS INTEGER) WHERE id = @id;

-- Audit throttle for denied requests: 1 row affected = this request writes the `denied` audit row.
-- name: MarkAccessTokenDenied :execrows
UPDATE access_tokens SET last_denied_at = CAST(@now AS INTEGER)
WHERE id = @id AND (last_denied_at IS NULL OR last_denied_at < CAST(@since AS INTEGER));

-- ---------- threads created by a token ----------

-- name: InsertAccessTokenThread :exec
INSERT INTO access_token_threads (thread_id, token_id, created_at) VALUES (@thread_id, @token_id, @created_at);

-- name: GetAccessTokenThread :one
SELECT * FROM access_token_threads WHERE thread_id = @thread_id;

-- name: CountAccessTokenThreadsSince :one
SELECT COUNT(*) FROM access_token_threads WHERE token_id = @token_id AND created_at >= @since;

-- Oldest thread in the hourly window (0 when none): Retry-After for thread_quota_exceeded.
-- name: OldestAccessTokenThreadSince :one
SELECT CAST(COALESCE(MIN(created_at), 0) AS INTEGER) FROM access_token_threads WHERE token_id = @token_id AND created_at >= @since;

-- ---------- audit ----------

-- name: InsertAccessTokenAudit :exec
INSERT INTO access_token_audit (at, token_id, token_name, action, thread_id, project_id, ip, status, code, detail, ok)
VALUES (@at, @token_id, @token_name, @action, sqlc.narg(thread_id), sqlc.narg(project_id), @ip, @status,
        sqlc.narg(code), @detail, @ok);

-- token_id NULL = all tokens. Newest first; page with @before = an id (exclusive).
-- name: ListAccessTokenAudit :many
SELECT * FROM access_token_audit
WHERE (CAST(sqlc.narg(token_id) AS TEXT) IS NULL OR token_id = CAST(sqlc.narg(token_id) AS TEXT))
  AND id < @before
ORDER BY id DESC
LIMIT @limit;

-- name: DeleteAccessTokenAuditBefore :exec
DELETE FROM access_token_audit WHERE at < @before;
