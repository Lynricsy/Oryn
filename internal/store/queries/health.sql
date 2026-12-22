-- M57: health data synced from the owner's iPhone (daily summaries only) and the owner's consent to it.

-- name: GetOwnerHealthConsent :one
SELECT health_consent_at FROM owner WHERE id = 1;

-- name: SetOwnerHealthConsent :execrows
UPDATE owner SET health_consent_at = @consented_at WHERE id = 1;

-- name: InsertHealthDay :exec
INSERT INTO health_days (device_id, day, metric, value, min_value, max_value, detail, updated_at)
VALUES (@device_id, @day, @metric, @value, @min_value, @max_value, @detail, @updated_at);

-- name: DeleteHealthDays :exec
DELETE FROM health_days WHERE device_id = @device_id AND day >= @from_day AND day <= @to_day;

-- name: ListHealthDays :many
SELECT * FROM health_days WHERE day >= @from_day AND day <= @to_day
ORDER BY day, metric, updated_at DESC, device_id;

-- name: ListHealthMetrics :many
SELECT DISTINCT metric FROM health_days ORDER BY metric;

-- name: UpsertHealthSync :exec
INSERT INTO health_syncs (device_id, timezone, synced_at) VALUES (@device_id, @timezone, @synced_at)
ON CONFLICT (device_id) DO UPDATE SET timezone = excluded.timezone, synced_at = excluded.synced_at;

-- name: GetLatestHealthSync :one
SELECT * FROM health_syncs ORDER BY synced_at DESC, device_id LIMIT 1;

-- name: ClearHealthDays :exec
DELETE FROM health_days;

-- name: ClearHealthSyncs :exec
DELETE FROM health_syncs;
