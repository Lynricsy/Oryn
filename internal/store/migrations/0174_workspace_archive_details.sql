-- +goose Up
-- 保存被拒绝的原因（JSON，openapi WorkspaceArchiveReport 的 issues / issueCount / bytes）：哪些内容不能完整保存、orb 里的
-- 内容有多大。失败没有这些细节时为 NULL。
ALTER TABLE workspace_archives ADD COLUMN details TEXT;

-- +goose Down
ALTER TABLE workspace_archives DROP COLUMN details;
