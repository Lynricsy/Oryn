-- M49 C3: work items (internal/workitems; link views and the close guard in coord/workitem_view.go).

-- Hands out the next item number (inside the write transaction); numbers are never reused.
-- name: NextWorkItemNumber :one
UPDATE work_item_counter SET last = last + 1 WHERE id = 1 RETURNING last;

-- name: InsertWorkItem :exec
INSERT INTO work_items (id, number, bot_id, title, description, done_means, status, wait_note, version, created_by,
    origin_thread_id, created_at, updated_at, last_activity_at, icon)
VALUES (@id, @number, @bot_id, @title, @description, @done_means, @status, sqlc.narg(wait_note), 1, @created_by,
    sqlc.narg(origin_thread_id), @created_at, @updated_at, @last_activity_at, @icon);

-- name: GetWorkItem :one
SELECT * FROM work_items WHERE id = @id;

-- name: GetWorkItemByNumber :one
SELECT * FROM work_items WHERE number = @number;

-- Items newest number first; @status_class is open | closed | all, empty @bot_id = every bot, @before 0 = from the top.
-- name: ListWorkItems :many
SELECT * FROM work_items
WHERE (CAST(@bot_id AS TEXT) = '' OR bot_id = CAST(@bot_id AS TEXT))
  AND (CAST(@status_class AS TEXT) = 'all'
    OR (CAST(@status_class AS TEXT) = 'open' AND status IN ('planned', 'working', 'waiting'))
    OR (CAST(@status_class AS TEXT) = 'closed' AND status IN ('done', 'canceled')))
  AND (CAST(@before AS INTEGER) = 0 OR number < CAST(@before AS INTEGER))
ORDER BY number DESC
LIMIT @lim;

-- Writes back the mutable columns; compare-and-swap on version (0 rows = someone else wrote first).
-- name: UpdateWorkItemCAS :execrows
UPDATE work_items SET title = @title, description = @description, done_means = @done_means, status = @status,
    wait_note = sqlc.narg(wait_note), close_note = sqlc.narg(close_note), version = version + 1,
    last_event_id = @last_event_id, others_last_event_id = @others_last_event_id, updated_at = @updated_at,
    last_activity_at = @last_activity_at, closed_at = sqlc.narg(closed_at)
WHERE id = @id AND version = @version;

-- Points a newly made item at its first events (no version bump: the item is still version 1).
-- name: SetWorkItemEventIDs :exec
UPDATE work_items SET last_event_id = @last_event_id, others_last_event_id = @others_last_event_id WHERE id = @id;

-- name: InsertWorkItemEvent :one
INSERT INTO work_item_events (item_id, kind, actor_kind, actor_bot_id, actor_thread_id, data, mail, created_at)
VALUES (@item_id, @kind, @actor_kind, sqlc.narg(actor_bot_id), sqlc.narg(actor_thread_id), @data, sqlc.narg(mail), @created_at)
RETURNING id;

-- Stamps the events of one write (still action = 0) with its first event id.
-- name: SetWorkItemEventAction :exec
UPDATE work_item_events SET action = @action WHERE item_id = @item_id AND action = 0;

-- name: ListWorkItemEvents :many
SELECT * FROM work_item_events WHERE item_id = @item_id AND id > @after ORDER BY id LIMIT @lim;

-- The newest events of an item, newest first.
-- name: ListRecentWorkItemEvents :many
SELECT * FROM work_item_events WHERE item_id = @item_id ORDER BY id DESC LIMIT @lim;

-- The last status change of an item (who closed or canceled it).
-- name: LastWorkItemStatusEvent :one
SELECT * FROM work_item_events WHERE item_id = @item_id AND kind = 'status' ORDER BY id DESC LIMIT 1;

-- name: InsertWorkItemLink :execrows
INSERT INTO work_item_links (item_id, kind, ref, added_event) VALUES (@item_id, @kind, @ref, @added_event)
ON CONFLICT (item_id, kind, ref) DO NOTHING;

-- name: DeleteWorkItemLink :execrows
DELETE FROM work_item_links WHERE item_id = @item_id AND kind = @kind AND ref = @ref;

-- name: ListWorkItemLinks :many
SELECT * FROM work_item_links WHERE item_id = @item_id ORDER BY added_event, kind, ref;

-- name: CountWorkItemLinks :one
SELECT COUNT(*) FROM work_item_links WHERE item_id = @item_id;

-- Items linking to one object, by number (thread reports name them).
-- name: ListWorkItemsByLink :many
SELECT w.* FROM work_items w JOIN work_item_links l ON l.item_id = w.id
WHERE l.kind = @kind AND l.ref = @ref
ORDER BY w.number;

-- Owed owner-change events whose retry time has come, oldest first (coord/item_mail.go groups them by action).
-- name: ListDueWorkItemMail :many
SELECT e.*, w.bot_id, w.number FROM work_item_events e JOIN work_items w ON w.id = e.item_id
WHERE e.mail = 'owed' AND (e.next_at IS NULL OR e.next_at <= @now)
ORDER BY e.action, e.id
LIMIT @lim;

-- name: MarkWorkItemMailSent :exec
UPDATE work_item_events SET mail = 'sent', next_at = NULL WHERE action = @action AND mail = 'owed';

-- name: DeferWorkItemMail :exec
UPDATE work_item_events SET attempts = attempts + 1, next_at = @next_at WHERE action = @action AND mail = 'owed';

-- PRs linked to a thread (not unlinked), with what the cache knows of them.
-- name: ListWorkItemThreadPulls :many
SELECT gp.repo_full_name, gp.number, gp.title, gp.state, gp.draft, gp.html_url, gp.checks, gp.updated_at
FROM thread_pulls tp
JOIN github_pulls gp ON gp.repo_id = tp.repo_id AND gp.number = tp.number
WHERE tp.thread_id = @thread_id AND tp.unlinked = 0
ORDER BY gp.repo_full_name, gp.number;

-- name: WorkItemMailOwed :one
SELECT EXISTS (SELECT 1 FROM work_item_events WHERE action = @action AND mail = 'owed');
