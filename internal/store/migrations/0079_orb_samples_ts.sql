-- +goose Up
-- 保留期清理按 ts 删过期采样：只有 (orb_id, ts) 主键时每次都要扫整张表（50 台常在线 orb、15 秒采样、30 天保留约 864 万行），
-- 即使没有过期行也占住唯一的 SQLite 连接。按 ts 建索引后清理是范围查找，分批删除的每一批也只碰到要删的行。
CREATE INDEX orb_samples_ts ON orb_samples (ts);

-- +goose Down
DROP INDEX orb_samples_ts;
