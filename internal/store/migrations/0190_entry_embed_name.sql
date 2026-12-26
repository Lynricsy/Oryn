-- +goose Up
-- 快照取自哪个文件（文件名）：target 里的 %20 可能是编码过的空格，也可能名字里就有，只有 orbd 读文件时知道。
-- NULL = 这一列之前的快照、旧 orbd 上报的，或取自文件库的。
ALTER TABLE entry_embeds ADD COLUMN name TEXT;

-- +goose Down
ALTER TABLE entry_embeds DROP COLUMN name;
