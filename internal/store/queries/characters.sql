-- name: InsertCharacter :exec
INSERT INTO characters (id, current, created_at, updated_at) VALUES (@id, 1, @now, @now);

-- name: InsertCharacterVersion :exec
INSERT INTO character_versions (character_id, version, pack, created_at) VALUES (@character_id, @version, @pack, @created_at);

-- name: LastCharacterVersion :one
SELECT CAST(COALESCE(MAX(version), 0) AS INTEGER) FROM character_versions WHERE character_id = @character_id;

-- Switches a live character to one of its versions.
-- name: UseCharacterVersion :execrows
UPDATE characters SET current = @version, updated_at = @now
WHERE id = @id AND deleted_at IS NULL
  AND EXISTS (SELECT 1 FROM character_versions AS v WHERE v.character_id = characters.id AND v.version = @version);

-- name: GetCharacter :one
SELECT sqlc.embed(c), v.pack FROM characters AS c
JOIN character_versions AS v ON v.character_id = c.id AND v.version = c.current
WHERE c.id = @id;

-- name: ListCharacters :many
SELECT sqlc.embed(c), v.pack FROM characters AS c
JOIN character_versions AS v ON v.character_id = c.id AND v.version = c.current
WHERE (c.deleted_at IS NOT NULL) = CAST(@deleted AS BOOLEAN)
ORDER BY c.created_at, c.id;

-- name: ListCharacterVersions :many
SELECT * FROM character_versions WHERE character_id = @character_id ORDER BY version DESC;

-- name: TrashCharacter :execrows
UPDATE characters SET deleted_at = CAST(@now AS INTEGER), worn_by = @worn_by, updated_at = @now
WHERE id = @id AND deleted_at IS NULL;

-- name: UntrashCharacter :execrows
UPDATE characters SET deleted_at = NULL, worn_by = '[]', updated_at = @now WHERE id = @id AND deleted_at IS NOT NULL;

-- name: ListExpiredCharacters :many
SELECT id FROM characters WHERE deleted_at IS NOT NULL AND deleted_at < CAST(@before AS INTEGER);

-- name: PurgeCharacter :execrows
DELETE FROM characters WHERE id = @id AND deleted_at IS NOT NULL AND deleted_at < CAST(@before AS INTEGER);

-- name: ListBotsWearing :many
SELECT id FROM bots WHERE avatar_character = CAST(@character_id AS TEXT) ORDER BY id;

-- name: SetWornStill :exec
UPDATE bots SET avatar_image = CAST(@still AS TEXT), updated_at = @now WHERE avatar_character = CAST(@character_id AS TEXT);

-- name: TakeOffCharacter :exec
UPDATE bots SET avatar_character = NULL, avatar_image = NULL, updated_at = @now
WHERE avatar_character = CAST(@character_id AS TEXT);

-- Gives a restored character back to a bot that has not picked another avatar since.
-- name: PutCharacterBackOn :execrows
UPDATE bots SET avatar_character = CAST(@character_id AS TEXT), avatar_image = CAST(@still AS TEXT), updated_at = @now
WHERE id = @id AND avatar_character IS NULL AND avatar_image IS NULL AND avatar_icon IS NULL;

-- A bot that picks another avatar gives up getting deleted characters back.
-- name: ForgetWornCharacters :exec
UPDATE characters SET worn_by = json_remove(worn_by, (SELECT fullkey FROM json_each(characters.worn_by) WHERE value = CAST(@bot_id AS TEXT)))
WHERE deleted_at IS NOT NULL AND EXISTS (SELECT 1 FROM json_each(characters.worn_by) WHERE value = CAST(@bot_id AS TEXT));
