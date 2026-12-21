-- M43 MCP OAuth credentials (internal/mcpauth). Keep comments ASCII: sqlc miscomputes offsets after multibyte text.

-- name: GetMcpOAuthCredentialByKey :one
SELECT * FROM mcp_oauth_credentials WHERE route_key = @route_key;

-- name: GetMcpOAuthCredentialByID :one
SELECT * FROM mcp_oauth_credentials WHERE id = @id;

-- name: GetMcpOAuthCredentialByURL :one
SELECT * FROM mcp_oauth_credentials WHERE server_url = @server_url;

-- name: ListMcpOAuthCredentials :many
SELECT * FROM mcp_oauth_credentials ORDER BY server_url;

-- name: InsertMcpOAuthCredential :exec
INSERT INTO mcp_oauth_credentials (id, server_url, route_key, created_at, updated_at)
VALUES (@id, @server_url, @route_key, @now, @now)
ON CONFLICT (server_url) DO NOTHING;

-- name: SetMcpOAuthDiscovery :exec
UPDATE mcp_oauth_credentials
SET resource = @resource, issuer = @issuer, authorization_endpoint = @authorization_endpoint,
    token_endpoint = @token_endpoint, revocation_endpoint = @revocation_endpoint,
    token_auth_method = @token_auth_method, updated_at = @now
WHERE id = @id;

-- name: SetMcpOAuthClient :exec
UPDATE mcp_oauth_credentials
SET client_id = @client_id, client_secret_enc = @client_secret_enc, client_source = @client_source,
    redirect_uri = @redirect_uri, updated_at = @now
WHERE id = @id;

-- name: StoreMcpOAuthAuthorization :exec
UPDATE mcp_oauth_credentials
SET access_enc = @access_enc, refresh_enc = @refresh_enc, expires_at = @expires_at, scope = @scope,
    status = 'ok', connected_at = @connected_at, last_error = NULL, updated_at = @now
WHERE id = @id;

-- name: RotateMcpOAuthTokens :execrows
UPDATE mcp_oauth_credentials
SET access_enc = @access_enc, refresh_enc = @refresh_enc, expires_at = @expires_at, scope = @scope,
    last_error = NULL, updated_at = @now
WHERE id = @id AND connected_at = @connected_at AND access_enc = @prev_access_enc AND status = 'ok';

-- name: MarkMcpOAuthReauth :execrows
UPDATE mcp_oauth_credentials
SET status = 'reauth', last_error = @last_error, updated_at = @now
WHERE id = @id AND connected_at = @connected_at AND access_enc = @prev_access_enc AND status = 'ok';

-- name: SetMcpOAuthLastError :exec
UPDATE mcp_oauth_credentials SET last_error = @last_error, updated_at = @now WHERE id = @id;

-- name: ClearMcpOAuthTokens :exec
UPDATE mcp_oauth_credentials
SET access_enc = NULL, refresh_enc = NULL, expires_at = NULL, scope = '', status = 'pending',
    last_error = NULL, updated_at = @now
WHERE id = @id;

-- name: SetMcpOAuthCallbackMode :exec
UPDATE mcp_oauth_credentials SET callback_mode = @callback_mode, updated_at = @now WHERE id = @id;

-- name: InsertMcpOAuthState :exec
INSERT INTO mcp_oauth_states (state_hash, credential_id, verifier_enc, client_id, redirect_uri, expires_at,
    manual, issuer, iss_required)
VALUES (@state_hash, @credential_id, @verifier_enc, @client_id, @redirect_uri, @expires_at,
    @manual, @issuer, @iss_required);

-- name: GetMcpOAuthState :one
SELECT * FROM mcp_oauth_states WHERE state_hash = @state_hash;

-- name: ConsumeMcpOAuthState :execrows
DELETE FROM mcp_oauth_states WHERE state_hash = @state_hash;

-- name: DeleteExpiredMcpOAuthStates :exec
DELETE FROM mcp_oauth_states WHERE expires_at < @now;
