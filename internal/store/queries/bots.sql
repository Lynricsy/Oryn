-- Bots (M41): the global assistant is the primary bot; its main conversation speaks only through tell_owner.

-- name: GetPrimaryBot :one
SELECT * FROM bots WHERE is_primary = 1;

-- Replaces the identity as a whole (name, title, duties, persona, avatar).
-- name: UpdateBotIdentity :exec
UPDATE bots SET name = sqlc.narg(name), title = sqlc.narg(title), duties = @duties, persona = @persona,
    avatar_icon = sqlc.narg(avatar_icon), avatar_image = sqlc.narg(avatar_image),
    avatar_character = sqlc.narg(avatar_character), updated_at = @updated_at
WHERE id = @id;

-- name: SetBotEffort :exec
UPDATE bots SET effort = sqlc.narg(effort), updated_at = @updated_at WHERE id = @id;

-- ---------- bots (M44: the primary bot plus special bots) ----------

-- name: GetBot :one
SELECT * FROM bots WHERE id = @id;

-- name: GetBotByShortID :one
SELECT * FROM bots WHERE short_id = CAST(@short_id AS TEXT);

-- The primary bot first, then special bots by creation; archived ones only when asked.
-- name: ListBots :many
SELECT * FROM bots
WHERE CAST(@include_archived AS BOOLEAN) OR archived_at IS NULL
ORDER BY is_primary DESC, created_at, id;

-- name: CountActiveSpecialBots :one
SELECT COUNT(*) FROM bots WHERE is_primary = 0 AND archived_at IS NULL;

-- A special bot (is_primary = 0). created_by: owner | bot:<id>; computer_binding: shared | none | <orb id>.
-- name: InsertBot :exec
INSERT INTO bots (id, name, title, duties, persona, avatar_icon, avatar_image, avatar_character, effort, is_primary, speech_since,
                  created_at, updated_at, created_by, computer_binding, short_id, first_run)
VALUES (@id, sqlc.narg(name), sqlc.narg(title), @duties, @persona, sqlc.narg(avatar_icon), sqlc.narg(avatar_image), sqlc.narg(avatar_character),
        sqlc.narg(effort), 0, @speech_since, @created_at, @updated_at, @created_by, @computer_binding, CAST(@short_id AS TEXT), @first_run);

-- M49: ends the bot's first run; 0 rows = not in its first run (already ended, or never had one).
-- name: EndBotFirstRun :execrows
UPDATE bots SET first_run = 0, updated_at = @updated_at WHERE id = @id AND first_run = 1;

-- The primary bot cannot be archived; 0 rows = not found, primary, or already archived.
-- name: ArchiveBot :execrows
UPDATE bots SET archived_at = CAST(@archived_at AS INTEGER), updated_at = CAST(@archived_at AS INTEGER)
WHERE id = @id AND is_primary = 0 AND archived_at IS NULL;

-- name: UnarchiveBot :execrows
UPDATE bots SET archived_at = NULL, updated_at = @updated_at
WHERE id = @id AND is_primary = 0 AND archived_at IS NOT NULL;

-- The bot's main conversation notes.
-- name: GetBotNotes :one
SELECT main_notes, main_notes_updated_at FROM bots WHERE id = @id;

-- name: SetBotNotes :execrows
UPDATE bots SET main_notes = @main_notes, main_notes_updated_at = CAST(@main_notes_updated_at AS INTEGER) WHERE id = @id;

-- name: SetBotComputerBinding :execrows
UPDATE bots SET computer_binding = @computer_binding, updated_at = @updated_at WHERE id = @id;

-- ---------- main messages ----------

-- Idempotent: the partial unique indexes (tool call, fallback turn) turn a repeat into a no-op.
-- name: InsertMainMessage :execrows
INSERT INTO main_messages (id, thread_id, bot_id, text, source, tool_call_id, anchor_entry_id, turn_key, created_at, class)
VALUES (@id, @thread_id, @bot_id, @text, @source, sqlc.narg(tool_call_id), sqlc.narg(anchor_entry_id), sqlc.narg(turn_key), @created_at,
        @class)
ON CONFLICT DO NOTHING;

-- name: GetMainMessageByToolCall :one
SELECT * FROM main_messages WHERE thread_id = @thread_id AND tool_call_id = @tool_call_id AND source = 'tool';

-- Newest first, before an optional (created_at, id) cursor.
-- name: ListMainMessages :many
SELECT * FROM main_messages
WHERE thread_id = @thread_id
  AND (CAST(sqlc.narg(before_at) AS INTEGER) IS NULL OR created_at < CAST(sqlc.narg(before_at) AS INTEGER)
       OR (created_at = CAST(sqlc.narg(before_at) AS INTEGER) AND id < CAST(sqlc.narg(before_id) AS TEXT)))
ORDER BY created_at DESC, id DESC
LIMIT @limit;

-- Messages since a point in time, oldest first (one turn chain: promise check, push).
-- name: ListMainMessagesSince :many
SELECT * FROM main_messages WHERE thread_id = @thread_id AND created_at >= @since ORDER BY created_at, id;

-- What was actually delivered, keyed by where it shows up in the transcript: tell_owner calls by tool call id, fallback
-- messages by the assistant entry they anchor to. Everything else in the main conversation's assistant output is a draft.
-- name: ListMainSpeech :many
SELECT source, tool_call_id, anchor_entry_id, text FROM main_messages WHERE thread_id = @thread_id;

-- M55: handed to the notifier; bucket is the quota it used (NULL = agreed, not counted).
-- name: MarkMainMessagePushed :exec
UPDATE main_messages SET pushed_at = @pushed_at, bucket = sqlc.narg(bucket) WHERE id = @id;

-- name: SetMainMessageSeen :exec
UPDATE main_messages SET seen_at = @seen_at WHERE id = @id AND seen_at IS NULL;

-- name: MarkMainMessagesSeen :execrows
UPDATE main_messages SET seen_at = @seen_at WHERE thread_id = @thread_id AND seen_at IS NULL AND created_at <= @seen_at;

-- Pushes that used a quota bucket since a point in time, across all bots.
-- name: CountMainPushesSince :one
SELECT CAST(COALESCE(SUM(bucket = 'normal'), 0) AS INTEGER) AS normal,
       CAST(COALESCE(SUM(bucket = 'urgent'), 0) AS INTEGER) AS urgent
FROM main_messages WHERE bucket IS NOT NULL AND pushed_at >= @since;

-- name: CountUnseenMainMessages :one
SELECT COUNT(*) AS n, CAST(COALESCE(MIN(created_at), 0) AS INTEGER) AS oldest
FROM main_messages WHERE thread_id = @thread_id AND seen_at IS NULL;

-- ---------- bot skills ----------

-- name: MaxBotSkillVersion :one
SELECT CAST(COALESCE(MAX(version), 0) AS INTEGER) FROM bot_skills WHERE bot_id = @bot_id AND name = @name;

-- name: InsertBotSkillVersion :exec
INSERT INTO bot_skills (bot_id, name, version, description, content, created_by, created_at)
VALUES (@bot_id, @name, @version, @description, @content, @created_by, @created_at);

-- Drops the versions of one skill at or below @floor (the caller keeps the newest ones).
-- name: TrimBotSkillVersions :exec
DELETE FROM bot_skills WHERE bot_id = @bot_id AND name = @name AND version <= CAST(@floor AS INTEGER);

-- Current (newest, not deleted) version of every skill of a bot, by name.
-- name: ListCurrentBotSkills :many
SELECT s.* FROM bot_skills s
JOIN (SELECT b.name AS n, MAX(b.version) AS v FROM bot_skills b WHERE b.bot_id = @bot_id GROUP BY b.name) m
  ON m.n = s.name AND m.v = s.version
WHERE s.bot_id = @bot_id AND s.content <> ''
ORDER BY s.name;

-- name: GetBotSkillVersion :one
SELECT * FROM bot_skills WHERE bot_id = @bot_id AND name = @name AND version = @version;

-- Versions of one skill, newest first.
-- name: ListBotSkillVersions :many
SELECT * FROM bot_skills WHERE bot_id = @bot_id AND name = @name ORDER BY version DESC;

-- NULL = follow the global advisor.enabled in config.yml.
-- name: SetBotAdvisor :execrows
UPDATE bots SET advisor = sqlc.narg(advisor), updated_at = @updated_at WHERE id = @id;

-- NULL = follow the shared assistant settings.
-- name: SetBotModel :execrows
UPDATE bots SET model = sqlc.narg(model), updated_at = @updated_at WHERE id = @id;
