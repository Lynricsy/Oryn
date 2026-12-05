-- Bot import ledger (M47): one row per import source, pointing at the bot that source merges into.

-- No row = never imported.
-- name: GetBotImport :one
SELECT * FROM bot_imports WHERE source_key = @source_key;

-- Records an import: the first time inserts; later imports replace the bot, generation and digests and keep created_at.
-- name: UpsertBotImport :exec
INSERT INTO bot_imports (source_key, bot_id, generation, digests, created_at, updated_at)
VALUES (@source_key, @bot_id, @generation, @digests, @now, @now)
ON CONFLICT (source_key) DO UPDATE SET
    bot_id = excluded.bot_id,
    generation = excluded.generation,
    digests = excluded.digests,
    updated_at = excluded.updated_at;

-- Import sources that point at a bot.
-- name: ListBotImportsByBot :many
SELECT * FROM bot_imports WHERE bot_id = @bot_id ORDER BY source_key;
