-- M49 (0113): earlier texts of a bot's main-conversation notes (bots.Service.SetNotes).

-- name: InsertBotNotesVersion :exec
INSERT INTO bot_notes_versions (bot_id, text, notes_updated_at, saved_at, actor, thread_id)
VALUES (@bot_id, @text, sqlc.narg(notes_updated_at), @saved_at, @actor, sqlc.narg(thread_id));

-- Keep the newest 10 versions of a bot.
-- name: PruneBotNotesVersions :exec
DELETE FROM bot_notes_versions
WHERE bot_notes_versions.bot_id = @bot_id
  AND bot_notes_versions.id NOT IN (SELECT v.id FROM bot_notes_versions v WHERE v.bot_id = @bot_id ORDER BY v.id DESC LIMIT 10);

-- name: ListBotNotesVersions :many
SELECT * FROM bot_notes_versions WHERE bot_id = @bot_id ORDER BY id DESC;

-- name: GetBotNotesVersion :one
SELECT * FROM bot_notes_versions WHERE id = @id AND bot_id = @bot_id;
