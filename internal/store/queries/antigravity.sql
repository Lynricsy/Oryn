-- M50: Antigravity subscription provider settings and account state (single row, id = 1).
-- Every writer is an upsert, so callers need not create the row first; EnsureAntigravitySettings only materialises defaults.

-- name: GetAntigravitySettings :one
SELECT * FROM antigravity_settings WHERE id = 1;

-- name: EnsureAntigravitySettings :exec
INSERT INTO antigravity_settings (id, updated_at) VALUES (1, @updated_at)
ON CONFLICT (id) DO NOTHING;

-- name: UpdateAntigravitySettings :exec
INSERT INTO antigravity_settings (id, enabled, risk_ack_at, cloak, system_placement, cloak_rules, updated_at)
VALUES (1, @enabled, sqlc.narg(risk_ack_at), @cloak, @system_placement, @cloak_rules, @updated_at)
ON CONFLICT (id) DO UPDATE SET
    enabled = excluded.enabled, risk_ack_at = excluded.risk_ack_at, cloak = excluded.cloak,
    system_placement = excluded.system_placement, cloak_rules = excluded.cloak_rules,
    updated_at = excluded.updated_at;

-- name: SetAntigravityAccount :exec
INSERT INTO antigravity_settings (id, account_state, account_email, account_detail, updated_at)
VALUES (1, @account_state, sqlc.narg(account_email), sqlc.narg(account_detail), @updated_at)
ON CONFLICT (id) DO UPDATE SET
    account_state = excluded.account_state, account_email = excluded.account_email,
    account_detail = excluded.account_detail, updated_at = excluded.updated_at;

-- name: SetAntigravityRoster :exec
INSERT INTO antigravity_settings (id, roster, roster_at, updated_at)
VALUES (1, @roster, sqlc.narg(roster_at), @updated_at)
ON CONFLICT (id) DO UPDATE SET
    roster = excluded.roster, roster_at = excluded.roster_at, updated_at = excluded.updated_at;

-- name: SetAntigravityAgyVersion :exec
INSERT INTO antigravity_settings (id, agy_version, updated_at)
VALUES (1, sqlc.narg(agy_version), @updated_at)
ON CONFLICT (id) DO UPDATE SET
    agy_version = excluded.agy_version, updated_at = excluded.updated_at;
