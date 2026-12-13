-- name: EnsurePaymentSettings :exec
INSERT INTO payment_settings (id) VALUES (1) ON CONFLICT(id) DO NOTHING;

-- name: GetPaymentSettings :one
SELECT * FROM payment_settings WHERE id = 1;

-- name: UpdatePaymentSettings :exec
UPDATE payment_settings SET alipay_enabled = ?, link_enabled = ?, updated_at = ? WHERE id = 1;
