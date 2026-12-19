-- ---------- M55 proactive delivery ----------

-- name: GetProactiveSettings :one
SELECT * FROM proactive_settings WHERE id = 1;

-- name: UpsertProactiveSettings :exec
INSERT INTO proactive_settings (id, normal_daily, urgent_daily, followup_daily, preferences, preferences_updated_at, updated_at)
VALUES (1, @normal_daily, @urgent_daily, @followup_daily, @preferences, sqlc.narg(preferences_updated_at), @updated_at)
ON CONFLICT (id) DO UPDATE SET normal_daily = excluded.normal_daily, urgent_daily = excluded.urgent_daily,
    followup_daily = excluded.followup_daily, preferences = excluded.preferences,
    preferences_updated_at = excluded.preferences_updated_at, updated_at = excluded.updated_at;

-- name: InsertProactivePrefsVersion :exec
INSERT INTO proactive_prefs_versions (text, prefs_updated_at, saved_at, actor, bot_id, thread_id)
VALUES (@text, sqlc.narg(prefs_updated_at), @saved_at, @actor, sqlc.narg(bot_id), sqlc.narg(thread_id));

-- Keeps the newest 10 versions.
-- name: PruneProactivePrefsVersions :exec
DELETE FROM proactive_prefs_versions WHERE id NOT IN (SELECT id FROM proactive_prefs_versions ORDER BY id DESC LIMIT 10);

-- name: ListProactivePrefsVersions :many
SELECT * FROM proactive_prefs_versions ORDER BY id DESC LIMIT 10;
