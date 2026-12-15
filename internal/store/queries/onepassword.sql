-- 1Password account used by the control plane (single row, id = 1).
-- secret_key_enc / password_enc are sealed with the master key (AAD onepassword/secret_key, onepassword/password).

-- name: GetOnePasswordAccount :one
SELECT * FROM onepassword_account WHERE id = 1;

-- name: UpsertOnePasswordAccount :exec
INSERT INTO onepassword_account (id, address, email, secret_key_enc, password_enc, created_at, updated_at)
VALUES (1, @address, @email, @secret_key_enc, @password_enc, @now, @now)
ON CONFLICT(id) DO UPDATE SET
    address = excluded.address,
    email = excluded.email,
    secret_key_enc = excluded.secret_key_enc,
    password_enc = excluded.password_enc,
    updated_at = excluded.updated_at;

-- name: DeleteOnePasswordAccount :exec
DELETE FROM onepassword_account WHERE id = 1;
