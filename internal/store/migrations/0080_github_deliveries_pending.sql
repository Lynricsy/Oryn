-- +goose Up
-- 投递恢复只按 (received_at, guid) 游标分页领取 pending 投递的 guid：部分索引只含 pending 行，
-- 不必在 7 天保留期内的全部已处理投递里逐行过滤。
CREATE INDEX github_deliveries_pending ON github_deliveries (received_at, guid) WHERE outcome = 'pending';

-- +goose Down
DROP INDEX github_deliveries_pending;
