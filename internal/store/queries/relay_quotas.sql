-- name: ListRelayQuotas :many
SELECT * FROM relay_quotas ORDER BY provider;

-- name: GetRelayQuota :one
SELECT * FROM relay_quotas WHERE provider = @provider;

-- name: UpsertRelayQuotaSettings :exec
INSERT INTO relay_quotas (provider, base_url, mode, url, bindings)
VALUES (@provider, @base_url, @mode, @url, @bindings)
ON CONFLICT (provider) DO UPDATE SET base_url = excluded.base_url, mode = excluded.mode, url = excluded.url,
  bindings = excluded.bindings, probed = '', tried_at = 0;

-- name: UpsertRelayQuotaReading :exec
INSERT INTO relay_quotas (provider, base_url, probed, tried_at, reading)
VALUES (@provider, @base_url, @probed, @tried_at, @reading)
ON CONFLICT (provider) DO UPDATE SET base_url = excluded.base_url, probed = excluded.probed, tried_at = excluded.tried_at,
  reading = excluded.reading;

-- name: RenameRelayQuota :exec
UPDATE relay_quotas SET provider = @new_provider WHERE provider = @provider;

-- name: DeleteRelayQuota :exec
DELETE FROM relay_quotas WHERE provider = @provider;
