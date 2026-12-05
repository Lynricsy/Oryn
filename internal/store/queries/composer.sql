-- Composer (M47): saved phrases, learned habits, the last shown suggestions per scope, and the owner's switches.
-- Normalized keys, scores, capacity and pruning are computed by internal/composer; these queries only store them.

-- ---------- settings ----------

-- name: GetOwnerComposerSettings :one
SELECT composer_learning, composer_phrases_enabled FROM owner WHERE id = 1;

-- Replaces both switches. 0 rows = no owner yet.
-- name: SetOwnerComposerSettings :execrows
UPDATE owner SET composer_learning = @composer_learning, composer_phrases_enabled = @composer_phrases_enabled WHERE id = 1;

-- ---------- phrases ----------

-- name: ListComposerPhrases :many
SELECT * FROM composer_phrases ORDER BY position, id;

-- name: GetComposerPhrase :one
SELECT * FROM composer_phrases WHERE id = @id;

-- Duplicate check by normalized key; no row = no duplicate.
-- name: GetComposerPhraseByKey :one
SELECT * FROM composer_phrases WHERE key = @key;

-- name: CountComposerPhrases :one
SELECT COUNT(*) FROM composer_phrases;

-- Appends after the last phrase. A duplicate key fails on the UNIQUE constraint.
-- name: InsertComposerPhrase :one
INSERT INTO composer_phrases (id, text, key, position, created_at, updated_at)
SELECT @id, @text, @key, COALESCE(MAX(position) + 1, 0), @now, @now FROM composer_phrases
RETURNING *;

-- 0 rows = not found.
-- name: UpdateComposerPhraseText :execrows
UPDATE composer_phrases SET text = @text, key = @key, updated_at = @updated_at WHERE id = @id;

-- name: DeleteComposerPhrase :execrows
DELETE FROM composer_phrases WHERE id = @id;

-- One step of a reorder: run it for every phrase inside one transaction. 0 rows = not found.
-- name: SetComposerPhrasePosition :execrows
UPDATE composer_phrases SET position = @position, updated_at = @updated_at WHERE id = @id;

-- ---------- habits ----------

-- All habits of one scope; the service scores, filters and ranks them.
-- name: ListComposerHabits :many
SELECT * FROM composer_habits WHERE scope = @scope ORDER BY key;

-- Learns one more occurrence: a new key starts at count 1; a known key counts up and takes the latest wording.
-- last_seen_at never moves backwards (learning runs in asynchronous batches).
-- name: UpsertComposerHabit :exec
INSERT INTO composer_habits (scope, key, text, count, last_seen_at)
VALUES (@scope, @key, @text, 1, @seen_at)
ON CONFLICT (scope, key) DO UPDATE SET
    count = count + 1,
    text = excluded.text,
    last_seen_at = MAX(last_seen_at, excluded.last_seen_at);

-- Adds to the display / accept / ignore counters of the given keys in one scope. Returns the rows touched.
-- name: AddComposerHabitStats :execrows
UPDATE composer_habits SET shown = shown + @shown, taps = taps + @taps, ignores = ignores + @ignores
WHERE scope = @scope AND key IN (sqlc.slice('keys'));

-- Drops the given keys of one scope (capacity overflow, retired habits).
-- name: DeleteComposerHabits :execrows
DELETE FROM composer_habits WHERE scope = @scope AND key IN (sqlc.slice('keys'));

-- Hard expiry: habits not seen since the cutoff, across all scopes.
-- name: DeleteComposerHabitsSeenBefore :execrows
DELETE FROM composer_habits WHERE last_seen_at < @before;

-- Every scope whose name starts with the prefix (e.g. 'project:<id>' or 'bot:'). Compared literally, not as a pattern;
-- ids have a fixed length, so 'project:<id>' only matches that one project.
-- name: DeleteComposerHabitsByScopePrefix :execrows
DELETE FROM composer_habits WHERE substr(scope, 1, length(CAST(@prefix AS TEXT))) = CAST(@prefix AS TEXT);

-- name: ClearComposerHabits :execrows
DELETE FROM composer_habits;

-- ---------- pending ----------

-- Remembers the last suggestions shown in a scope (JSON array of texts), replacing the previous ones.
-- name: UpsertComposerPending :exec
INSERT INTO composer_pending (scope, shown, created_at) VALUES (@scope, @shown, @created_at)
ON CONFLICT (scope) DO UPDATE SET shown = excluded.shown, created_at = excluded.created_at;

-- Takes the pending suggestions of a scope and forgets them. No row = nothing pending.
-- name: TakeComposerPending :one
DELETE FROM composer_pending WHERE scope = @scope RETURNING shown, created_at;

-- name: ClearComposerPending :execrows
DELETE FROM composer_pending;
