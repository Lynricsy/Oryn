-- +goose Up
-- 主人记忆的增量提取进度（JSON，NULL = 没有可复用的进度）：已定稿的块数、从哪个 seq 起重建尾部，以及当时活动分支前缀、
-- 转录版本与块头的签名。签名仍相符时只读、只重建定稿块之后的条目，不再每次从序号 0 读整个长线程。
ALTER TABLE owner_memory_sources ADD COLUMN progress TEXT;

-- +goose Down
ALTER TABLE owner_memory_sources DROP COLUMN progress;
