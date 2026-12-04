-- M36: browser egress proxies. auth_enc = Box.Seal("browser-proxy/<id>", JSON{username,password}); never sent to an orb.
-- No foreign keys point here (0014 convention): references from browser_profiles.proxy_id and
-- orb_desktops.proxy_override are checked by code before a delete.

-- name: CreateBrowserProxy :exec
INSERT INTO browser_proxies (id, name, scheme, host, port, auth_enc, created_at, updated_at)
VALUES (@id, @name, @scheme, @host, @port, sqlc.narg(auth_enc), @now, @now);

-- name: GetBrowserProxy :one
SELECT * FROM browser_proxies WHERE id = @id;

-- name: ListBrowserProxies :many
SELECT * FROM browser_proxies ORDER BY name, id;

-- name: CountBrowserProxies :one
SELECT COUNT(*) FROM browser_proxies;

-- Full rewrite of the editable fields (the service merges the patch). reset_test = 1 clears the last
-- test result (the address or credentials changed, so it no longer describes this proxy).
-- name: UpdateBrowserProxy :execrows
UPDATE browser_proxies
SET name            = @name,
    scheme          = @scheme,
    host            = @host,
    port            = @port,
    auth_enc        = sqlc.narg(auth_enc),
    last_test_at    = CASE WHEN CAST(@reset_test AS INTEGER) = 1 THEN NULL ELSE last_test_at END,
    last_test_ip    = CASE WHEN CAST(@reset_test AS INTEGER) = 1 THEN NULL ELSE last_test_ip END,
    last_test_error = CASE WHEN CAST(@reset_test AS INTEGER) = 1 THEN NULL ELSE last_test_error END,
    updated_at      = @now
WHERE id = @id;

-- name: DeleteBrowserProxy :execrows
DELETE FROM browser_proxies WHERE id = @id;

-- Result of a connectivity test: exit IP on success, error code on failure.
-- name: SetBrowserProxyTest :execrows
UPDATE browser_proxies
SET last_test_at = @at, last_test_ip = sqlc.narg(ip), last_test_error = sqlc.narg(error)
WHERE id = @id;

-- name: CountProfilesByProxy :one
SELECT COUNT(*) FROM browser_profiles WHERE proxy_id = CAST(@proxy_id AS TEXT);

-- name: ListProfilesByProxy :many
SELECT id, name FROM browser_profiles WHERE proxy_id = CAST(@proxy_id AS TEXT) ORDER BY name, id;

-- Temporary overrides pointing at the proxy (one per screen), excluding deleted orbs.
-- name: CountOrbOverridesByProxy :one
SELECT COUNT(*)
FROM orb_desktops d JOIN orbs o ON o.id = d.orb_id
WHERE d.proxy_override = CAST(@proxy_id AS TEXT) AND o.state NOT IN ('deleting', 'deleted');

-- name: ListOrbOverridesByProxy :many
SELECT DISTINCT d.orb_id
FROM orb_desktops d JOIN orbs o ON o.id = d.orb_id
WHERE d.proxy_override = CAST(@proxy_id AS TEXT) AND o.state NOT IN ('deleting', 'deleted')
ORDER BY d.orb_id;
