-- Space notes (0149): the owner's text and the coordinator's text, each with its own revision. No row = both empty.

-- name: GetSpaceNotes :one
SELECT * FROM space_notes WHERE space_id = @space_id;

-- name: EnsureSpaceNotes :exec
INSERT INTO space_notes (space_id) VALUES (@space_id) ON CONFLICT (space_id) DO NOTHING;

-- 0 rows = the text changed since base_revision was read.
-- name: SetSpaceOwnerNotes :execrows
UPDATE space_notes SET owner_notes = @owner_notes, owner_revision = owner_revision + 1, owner_updated_at = @updated_at
WHERE space_id = @space_id AND owner_revision = @base_revision;

-- 0 rows = the text changed since base_revision was read.
-- name: SetSpaceAgentNotes :execrows
UPDATE space_notes SET notes = @notes, notes_revision = notes_revision + 1, notes_updated_at = @updated_at
WHERE space_id = @space_id AND notes_revision = @base_revision;
