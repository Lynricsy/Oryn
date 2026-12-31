-- +goose Up
-- 恢复扫描找的未完成状态除 pending 外还有 quota:* 与 replay:*，只含 pending 的 github_deliveries_pending 用不上，
-- 每 30 秒要把整张投递表连同正文读一遍。条件须与 ListPendingGithubDeliveryRefs 里的那一项一致，SQLite 才会选用这个索引。
CREATE INDEX github_deliveries_unfinished ON github_deliveries (received_at)
WHERE outcome = 'pending' OR outcome GLOB 'quota:*' OR outcome GLOB 'replay:*';

-- +goose Down
DROP INDEX github_deliveries_unfinished;
