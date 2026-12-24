-- +goose Up
-- 认领这个任务的那次请求的标识：provider 没收到应答时用同一个标识再来，拿回同一次认领。
ALTER TABLE jobs ADD COLUMN claim_key TEXT NOT NULL DEFAULT '';

-- +goose Down
ALTER TABLE jobs DROP COLUMN claim_key;
