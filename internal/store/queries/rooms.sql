-- Rooms (M46): the owner and 2-6 bots talking in one room. Every member's room turn runs in its own main conversation;
-- the scheduling cursors live on room_members so orynd can resume dispatching after a restart.

-- ---------- rooms ----------

-- name: InsertRoom :exec
INSERT INTO rooms (id, short_id, name, topic, created_by, created_at, updated_at)
VALUES (@id, @short_id, @name, sqlc.narg(topic), @created_by, @now, @now);

-- name: GetRoom :one
SELECT * FROM rooms WHERE id = @id;

-- name: GetRoomByShortID :one
SELECT * FROM rooms WHERE short_id = @short_id;

-- Active rooms, or archived ones when asked; most recently active first.
-- name: ListRooms :many
SELECT * FROM rooms
WHERE (archived_at IS NOT NULL) = CAST(@archived AS BOOLEAN)
ORDER BY updated_at DESC, id DESC;

-- Replaces the name and topic as a whole.
-- name: UpdateRoom :execrows
UPDATE rooms SET name = @name, topic = sqlc.narg(topic), updated_at = @updated_at WHERE id = @id;

-- Archiving cancels the trigger in progress (nothing more is dispatched). 0 rows = not found or already archived.
-- name: ArchiveRoom :execrows
UPDATE rooms SET archived_at = CAST(@now AS INTEGER), updated_at = CAST(@now AS INTEGER), trigger_id = NULL
WHERE id = @id AND archived_at IS NULL;

-- name: UnarchiveRoom :execrows
UPDATE rooms SET archived_at = NULL, updated_at = @updated_at WHERE id = @id AND archived_at IS NOT NULL;

-- Active (not archived) rooms the bot is an active member of; most recently active first.
-- name: ListActiveRoomsForBot :many
SELECT r.* FROM rooms r JOIN room_members m ON m.room_id = r.id
WHERE m.bot_id = @bot_id AND m.inactive_reason IS NULL AND r.archived_at IS NULL
ORDER BY r.updated_at DESC, r.id DESC;

-- Moves the owner's read mark forward only, never past the last allocated seq. 0 rows = not found or no change.
-- name: AdvanceRoomOwnerRead :execrows
UPDATE rooms SET owner_read_seq = MIN(CAST(@seq AS INTEGER), seq)
WHERE id = @id AND owner_read_seq < MIN(CAST(@seq AS INTEGER), seq);

-- Rows after the owner's read mark that the owner did not write.
-- name: CountRoomUnread :one
SELECT COUNT(*) FROM room_messages m JOIN rooms r ON r.id = m.room_id
WHERE m.room_id = @room_id AND m.seq > r.owner_read_seq AND m.author_kind <> 'owner';

-- ---------- triggers ----------

-- An owner post opens a new trigger: the old budget is void. Pair with ResetRoomMembersForTrigger in the same transaction.
-- name: StartRoomTrigger :execrows
UPDATE rooms SET trigger_id = CAST(@trigger_id AS TEXT), trigger_posts = 0, trigger_dispatches = 0 WHERE id = @id;

-- Per-trigger member state: the owed-turn marker and the failure streak start over, and wakes the old trigger never
-- dispatched (budget spent, wave cap, given up) are dropped, so a new owner post only runs the members it addresses.
-- The lines stay unshown and reach the member with its next delivery.
-- name: ResetRoomMembersForTrigger :exec
UPDATE room_members SET owed = 0, failed_in_a_row = 0, woken_through = dispatched_through WHERE room_id = @room_id;

-- name: ClearRoomTrigger :execrows
UPDATE rooms SET trigger_id = NULL WHERE id = @id AND trigger_id IS NOT NULL;

-- Takes one post from the trigger budget. sql.ErrNoRows = no trigger in progress or the budget is spent.
-- name: TakeRoomTriggerPost :one
UPDATE rooms SET trigger_posts = trigger_posts + 1
WHERE id = @id AND trigger_id IS NOT NULL AND trigger_posts < CAST(@max_posts AS INTEGER)
RETURNING trigger_id, trigger_posts;

-- Takes one dispatch from the trigger budget. sql.ErrNoRows = no trigger in progress or the budget is spent.
-- name: TakeRoomTriggerDispatch :one
UPDATE rooms SET trigger_dispatches = trigger_dispatches + 1
WHERE id = @id AND trigger_id IS NOT NULL AND trigger_dispatches < CAST(@max_dispatches AS INTEGER)
RETURNING trigger_id, trigger_dispatches;

-- ---------- members ----------

-- name: ListRoomMembers :many
SELECT * FROM room_members WHERE room_id = @room_id ORDER BY joined_at, bot_id;

-- name: SetRoomMemberAutoReply :execrows
UPDATE room_members SET auto_reply = @auto_reply
WHERE room_id = @room_id AND bot_id = @bot_id AND inactive_reason IS NULL;

-- name: GetRoomMember :one
SELECT * FROM room_members WHERE room_id = @room_id AND bot_id = @bot_id;

-- The member whose room turn carries this delivery tag (turn-end settlement).
-- name: GetRoomMemberByRunningTag :one
SELECT * FROM room_members WHERE running_tag = CAST(@running_tag AS TEXT);

-- Joins the bot, or brings an inactive member back: wakes left over from before it left are dropped and the
-- per-trigger state starts over. joined_at keeps the first join.
-- name: JoinRoomMember :exec
INSERT INTO room_members (room_id, bot_id, joined_at) VALUES (@room_id, @bot_id, @now)
ON CONFLICT (room_id, bot_id) DO UPDATE SET
    inactive_reason = NULL, woken_through = room_members.dispatched_through, owed = 0, failed_in_a_row = 0
WHERE room_members.inactive_reason IS NOT NULL;

-- Removes a member (also one already away because its bot is archived, so unarchiving does not bring it back).
-- name: RemoveRoomMember :execrows
UPDATE room_members SET inactive_reason = 'removed'
WHERE room_id = @room_id AND bot_id = @bot_id AND inactive_reason IS NOT 'removed';

-- The bot was archived: every active membership goes away; returns the rooms touched.
-- name: MarkBotRoomMembersArchived :many
UPDATE room_members SET inactive_reason = 'bot_archived'
WHERE bot_id = @bot_id AND inactive_reason IS NULL
RETURNING room_id;

-- The bot was unarchived: memberships it lost to archiving come back (stale wakes dropped); returns the rooms touched.
-- name: RestoreBotRoomMembers :many
UPDATE room_members SET inactive_reason = NULL, woken_through = dispatched_through, owed = 0, failed_in_a_row = 0
WHERE bot_id = @bot_id AND inactive_reason = 'bot_archived'
RETURNING room_id;

-- Records that a line woke the member: woken_through only moves forward; woke_depth is the smallest depth among the
-- wakes not yet dispatched (a fresh wake when nothing was pending sets it outright).
-- name: WakeRoomMember :execrows
UPDATE room_members SET
    woke_depth = CASE WHEN woken_through <= dispatched_through THEN CAST(@depth AS INTEGER)
                      ELSE MIN(woke_depth, CAST(@depth AS INTEGER)) END,
    woken_through = MAX(woken_through, CAST(@seq AS INTEGER))
WHERE room_id = @room_id AND bot_id = @bot_id AND inactive_reason IS NULL;

-- Starts a room turn for a member that is not running one: dispatched and shown up to @through, board shown up to
-- @board_shown. 0 rows = inactive, or already running a room turn.
-- name: ClaimRoomMemberTurn :execrows
UPDATE room_members SET
    dispatched_through = CAST(@through AS INTEGER), shown_through = MAX(shown_through, CAST(@through AS INTEGER)),
    seen_through = MAX(seen_through, CAST(@through AS INTEGER)), running_tag = CAST(@running_tag AS TEXT), running_since = CAST(@now AS INTEGER),
    board_shown = MAX(board_shown, CAST(@board_shown AS INTEGER))
WHERE room_id = @room_id AND bot_id = @bot_id AND inactive_reason IS NULL AND running_tag IS NULL;

-- Writes every cursor of a member as a whole; read the row in the same transaction first (turn-end settlement,
-- retries, owed turns).
-- name: UpdateRoomMemberCursors :execrows
UPDATE room_members SET
    woken_through = @woken_through, woke_depth = @woke_depth, dispatched_through = @dispatched_through,
    shown_through = @shown_through, owed = @owed, failed_in_a_row = @failed_in_a_row,
    running_tag = sqlc.narg(running_tag), running_since = sqlc.narg(running_since), seen_through = @seen_through,
    board_shown = @board_shown
WHERE room_id = @room_id AND bot_id = @bot_id;

-- The member saw the room up to @seq (its own post, read_room); only moves forward.
-- name: AdvanceRoomMemberSeen :execrows
UPDATE room_members SET seen_through = CAST(@seq AS INTEGER)
WHERE room_id = @room_id AND bot_id = @bot_id AND seen_through < CAST(@seq AS INTEGER);

-- Members due a room turn: active, in an active room, woken past what was dispatched, and not running one.
-- All rooms when room_id is NULL (startup resume).
-- name: ListDueRoomMembers :many
SELECT m.* FROM room_members m JOIN rooms r ON r.id = m.room_id
WHERE (CAST(sqlc.narg(room_id) AS TEXT) IS NULL OR m.room_id = CAST(sqlc.narg(room_id) AS TEXT))
  AND r.archived_at IS NULL AND m.inactive_reason IS NULL AND m.running_tag IS NULL
  AND m.woken_through > m.dispatched_through
ORDER BY m.room_id, m.joined_at, m.bot_id;

-- Room turns running since before @before (the turn timeout).
-- name: ListStaleRoomMembers :many
SELECT * FROM room_members WHERE running_since IS NOT NULL AND running_since < CAST(@before AS INTEGER) ORDER BY running_since;

-- ---------- messages ----------

-- Allocates the next row number of the room; insert the row in the same transaction.
-- name: AllocRoomSeq :one
UPDATE rooms SET seq = seq + 1, updated_at = @now WHERE id = @id RETURNING seq;

-- name: InsertRoomMessage :exec
INSERT INTO room_messages (id, room_id, seq, author_kind, bot_id, kind, text, reply_to_seq, depth, trigger_id, audience,
                           card, confirmation_id, tool_call_id, turn_key, created_at)
VALUES (@id, @room_id, @seq, @author_kind, sqlc.narg(bot_id), @kind, @text, sqlc.narg(reply_to_seq), @depth,
        sqlc.narg(trigger_id), sqlc.narg(audience), sqlc.narg(card), sqlc.narg(confirmation_id), sqlc.narg(tool_call_id),
        sqlc.narg(turn_key), @created_at);

-- name: GetRoomMessageBySeq :one
SELECT * FROM room_messages WHERE room_id = @room_id AND seq = @seq;

-- say_in_room idempotency: look the call up before allocating a seq.
-- name: GetRoomMessageByToolCall :one
SELECT * FROM room_messages
WHERE room_id = @room_id AND bot_id = CAST(@bot_id AS TEXT) AND tool_call_id = CAST(@tool_call_id AS TEXT);

-- Newest first, before an optional seq cursor.
-- name: ListRoomMessages :many
SELECT * FROM room_messages
WHERE room_id = @room_id AND (CAST(sqlc.narg(before_seq) AS INTEGER) IS NULL OR seq < CAST(sqlc.narg(before_seq) AS INTEGER))
ORDER BY seq DESC
LIMIT @limit;

-- Rows after @after_seq, oldest first (delivery window, client catch-up).
-- name: ListRoomMessagesAfter :many
SELECT * FROM room_messages WHERE room_id = @room_id AND seq > @after_seq ORDER BY seq LIMIT @limit;

-- A bot's own recent rows in a room, newest first (the main brief's room section).
-- name: ListRoomPostsByBot :many
SELECT * FROM room_messages
WHERE room_id = @room_id AND bot_id = CAST(@bot_id AS TEXT) AND author_kind = 'bot' AND kind = 'text'
ORDER BY seq DESC
LIMIT @limit;

-- Posts a bot made in a room during one turn (the per-turn cap).
-- name: CountRoomPostsInTurn :one
SELECT COUNT(*) FROM room_messages
WHERE room_id = @room_id AND bot_id = CAST(@bot_id AS TEXT) AND author_kind = 'bot' AND kind = 'text'
  AND turn_key = CAST(@turn_key AS TEXT);

-- The judge's result lands on the row after it was written.
-- name: SetRoomMessageAudience :execrows
UPDATE room_messages SET audience = CAST(@audience AS TEXT) WHERE room_id = @room_id AND seq = @seq;

-- name: GetRoomCardByConfirmation :one
SELECT * FROM room_messages WHERE confirmation_id = CAST(@confirmation_id AS TEXT);

-- Syncs the card row's state with its confirmation; returns where it is so the change can be pushed.
-- name: SetRoomCardState :one
UPDATE room_messages SET card = json_set(card, '$.state', CAST(@state AS TEXT))
WHERE confirmation_id = CAST(@confirmation_id AS TEXT)
RETURNING room_id, seq;

-- ---------- board ----------

-- name: GetRoomBoardVersion :one
SELECT * FROM room_board_versions WHERE room_id = @room_id AND version = @version;

-- The versions kept for a room, newest first.
-- name: ListRoomBoardVersions :many
SELECT * FROM room_board_versions WHERE room_id = @room_id ORDER BY version DESC LIMIT @limit;

-- name: InsertRoomBoardVersion :exec
INSERT INTO room_board_versions (room_id, version, text, author_kind, bot_id, turn_key, restored_from, created_at)
VALUES (@room_id, @version, @text, @author_kind, sqlc.narg(bot_id), sqlc.narg(turn_key), sqlc.narg(restored_from), @created_at);

-- Moves the room to a new board version only if it is still at @base (optimistic concurrency). 0 rows = changed meanwhile.
-- name: SetRoomBoardVersion :execrows
UPDATE rooms SET board_version = CAST(@version AS INTEGER) WHERE id = @id AND board_version = CAST(@base AS INTEGER);

-- Drops the versions at or below @through (older than the kept window).
-- name: PruneRoomBoardVersions :exec
DELETE FROM room_board_versions WHERE room_id = @room_id AND version <= CAST(@through AS INTEGER);

-- Board rewrites a bot made in a room during one turn (the per-turn cap).
-- name: CountRoomBoardUpdatesInTurn :one
SELECT COUNT(*) FROM room_board_versions
WHERE room_id = @room_id AND bot_id = CAST(@bot_id AS TEXT) AND turn_key = CAST(@turn_key AS TEXT);

-- The member saw the board up to @version (it wrote that version itself); only moves forward.
-- name: AdvanceRoomMemberBoardShown :execrows
UPDATE room_members SET board_shown = CAST(@version AS INTEGER)
WHERE room_id = @room_id AND bot_id = @bot_id AND board_shown < CAST(@version AS INTEGER);

-- The bot's main conversation starts a new episode with an empty context: every board it saw is shown again.
-- name: ResetBotRoomBoardShown :exec
UPDATE room_members SET board_shown = 0 WHERE bot_id = @bot_id AND board_shown <> 0;
