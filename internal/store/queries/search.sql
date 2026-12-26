-- Conversation full-text search (0027_search.sql). Index rows are maintained by triggers on entries;
-- this file holds the backfill and state queries (the search itself is built in internal/search).

-- name: GetSearchState :one
SELECT value FROM search_state WHERE key = @key;

-- name: SetSearchState :exec
INSERT INTO search_state (key, value) VALUES (@key, @value)
ON CONFLICT (key) DO UPDATE SET value = excluded.value;

-- name: DeleteSearchState :exec
DELETE FROM search_state WHERE key = @key;

-- Threads to backfill, id ascending, from the cursor thread on (inclusive: it may be half done).
-- name: ListSearchBackfillThreads :many
SELECT id, last_seq FROM threads WHERE id >= @from_id ORDER BY id LIMIT @limit;

-- Index the indexable entries of one thread with seq in (from_seq, to_seq]; rows already written by the triggers are skipped.
-- name: BackfillSearchDocs :exec
INSERT OR IGNORE INTO search_docs (thread_id, seq, entry_id, ts, role)
SELECT s.thread_id, s.seq, s.entry_id, s.ts, s.role FROM search_source s
WHERE s.thread_id = @thread_id AND s.seq > @from_seq AND s.seq <= @to_seq;

-- Body rows for index rows in the same range that have none yet.
-- name: BackfillSearchFTS :exec
INSERT INTO search_fts (rowid, body)
SELECT d.id, s.body FROM search_docs d
JOIN search_source s ON s.thread_id = d.thread_id AND s.seq = d.seq
WHERE d.thread_id = @thread_id AND d.seq > @from_seq AND d.seq <= @to_seq
  AND NOT EXISTS (SELECT 1 FROM search_fts f WHERE f.rowid = d.id);

-- Drop the whole index (index version changed; rebuilt from scratch).
-- name: PurgeSearchFTS :exec
DELETE FROM search_fts;

-- name: PurgeSearchDocs :exec
DELETE FROM search_docs;

-- Search hits, newest first, keyset-paged by (ts, id) < (@before_ts, @before_id).
-- @match is an FTS5 expression of quoted trigram phrases (all terms of >= 3 characters); @short is a JSON array
-- of the shorter terms, each of which must also occur in the body (instr over lower(), ASCII case folding only).
-- Fork dedupe: of the index rows sharing a key (entry_id, ts > 0), only the one in the earliest thread
-- (created_at, id; then the lowest row id) is returned; copies = number of threads holding the message.
-- @kinds is a JSON array of thread kinds ('[]' = any); @project is a project id ('' = any).
-- name: SearchMessages :many
SELECT d.id, d.thread_id, d.seq, d.entry_id, d.ts, d.role, CAST(f.body AS TEXT) AS body,
       t.title, t.kind, t.archived_at,
       CAST(CASE WHEN d.ts > 0 THEN (SELECT COUNT(DISTINCT c.thread_id) FROM search_docs c
                                     WHERE c.entry_id = d.entry_id AND c.ts = d.ts) ELSE 1 END AS INTEGER) AS copies
FROM search_fts f
JOIN search_docs d ON d.id = f.rowid
JOIN threads t ON t.id = d.thread_id
WHERE f.body MATCH @match
  AND NOT EXISTS (SELECT 1 FROM json_each(@short) s WHERE instr(lower(f.body), lower(s.value)) = 0)
  AND (d.ts < @before_ts OR (d.ts = @before_ts AND d.id < @before_id))
  AND (@kinds = '[]' OR t.kind IN (SELECT value FROM json_each(@kinds))) AND t.hidden = 0
  AND (@project = '' OR t.project_id = @project)
  AND NOT EXISTS (
      SELECT 1 FROM search_docs o JOIN threads ot ON ot.id = o.thread_id
      WHERE d.ts > 0 AND o.entry_id = d.entry_id AND o.ts = d.ts AND o.id <> d.id
        AND (ot.created_at < t.created_at
             OR (ot.created_at = t.created_at AND (ot.id < t.id OR (ot.id = t.id AND o.id < d.id)))))
ORDER BY d.ts DESC, d.id DESC
LIMIT @limit;

-- Same as SearchMessages for queries whose terms are all shorter than a trigram: no FTS lookup, so every candidate
-- body is read and scanned with instr. The scan is confined to one candidate window of index rows: (ts, id) strictly
-- below @before and at or above @after (the window edge from SearchShortScanEdge), newest first. The redundant
-- d.ts range bounds let the planner seek search_docs_ts instead of walking it from the newest row.
-- name: SearchMessagesShort :many
SELECT d.id, d.thread_id, d.seq, d.entry_id, d.ts, d.role, CAST(f.body AS TEXT) AS body,
       t.title, t.kind, t.archived_at,
       CAST(CASE WHEN d.ts > 0 THEN (SELECT COUNT(DISTINCT c.thread_id) FROM search_docs c
                                     WHERE c.entry_id = d.entry_id AND c.ts = d.ts) ELSE 1 END AS INTEGER) AS copies
FROM search_docs d
JOIN search_fts f ON f.rowid = d.id
JOIN threads t ON t.id = d.thread_id
WHERE d.ts <= @before_ts AND d.ts >= @after_ts
  AND (d.ts < @before_ts OR (d.ts = @before_ts AND d.id < @before_id))
  AND (d.ts > @after_ts OR (d.ts = @after_ts AND d.id >= @after_id))
  AND NOT EXISTS (SELECT 1 FROM json_each(@short) s WHERE instr(lower(f.body), lower(s.value)) = 0)
  AND (@kinds = '[]' OR t.kind IN (SELECT value FROM json_each(@kinds))) AND t.hidden = 0
  AND (@project = '' OR t.project_id = @project)
  AND NOT EXISTS (
      SELECT 1 FROM search_docs o JOIN threads ot ON ot.id = o.thread_id
      WHERE d.ts > 0 AND o.entry_id = d.entry_id AND o.ts = d.ts AND o.id <> d.id
        AND (ot.created_at < t.created_at
             OR (ot.created_at = t.created_at AND (ot.id < t.id OR (ot.id = t.id AND o.id < d.id)))))
ORDER BY d.ts DESC, d.id DESC
LIMIT @limit;

-- Lower edge of the short-search candidate window: the (@skip+1)-th index row (newest first) strictly below @before.
-- Index-only walk of search_docs_ts; no row means the rows left below @before fit in one window (scan to the end).
-- name: SearchShortScanEdge :one
SELECT ts, id FROM search_docs
WHERE ts <= @before_ts AND (ts < @before_ts OR (ts = @before_ts AND id < @before_id))
ORDER BY ts DESC, id DESC
LIMIT 1 OFFSET @skip;

-- Indexed messages of one thread in seq order, paged by seq: input of the find bar (internal/search/find.go).
-- User and assistant messages of the main session with their payload, for the outline of a thread
-- (internal/search/outline.go). Tool results are skipped by the head of the raw line, where the role and the tool name
-- always are, except those that tell whether a file was changed.
-- name: ListThreadTalkPayloads :many
SELECT seq, entry_id, CAST(COALESCE(ts, 0) AS INTEGER) AS ts, payload FROM entries
WHERE thread_id = @thread_id AND seq > @after_seq AND type = 'message' AND stale = 0 AND instr(file, '/') = 0
  AND (instr(CAST(substr(payload, 1, 600) AS TEXT), '"role":"toolResult"') = 0
    OR instr(CAST(substr(payload, 1, 600) AS TEXT), '"toolName":"edit"') > 0
    OR instr(CAST(substr(payload, 1, 600) AS TEXT), '"toolName":"write"') > 0
    OR instr(CAST(substr(payload, 1, 600) AS TEXT), '"toolName":"resolve"') > 0
    OR (instr(CAST(substr(payload, 1, 600) AS TEXT), '"toolName":"bash"') > 0
      AND instr(CAST(payload AS TEXT), '"sourceToolName":"ast_edit"') > 0))
ORDER BY seq
LIMIT @limit;

-- name: ListThreadSearchBodies :many
SELECT d.seq, d.entry_id, CAST(f.body AS TEXT) AS body
FROM search_docs d JOIN search_fts f ON f.rowid = d.id
WHERE d.thread_id = @thread_id AND d.seq > @after_seq
ORDER BY d.seq
LIMIT @limit;

-- Space coordinator search (M56, internal/search/scope.go). The scope is part of every query below, so threads outside it
-- influence neither the hits nor the budgets: work threads of the space (@space) or of its project (@project; NULL = the space
-- has none and matches nothing), no hidden and no runner threads; @thread narrows to one of them ('' = any).
-- Same rule as coord.spaceCovers / resolveTarget.

-- Matching index rows, newest first, strictly below (@before_ts, @before_id) and at or after @after_ts; bodies are not
-- returned: they are read one by one while checking.
-- name: SearchScopeMatches :many
SELECT d.id, d.thread_id, d.seq, d.entry_id, d.ts, d.role
FROM search_fts f
JOIN search_docs d ON d.id = f.rowid
JOIN threads t ON t.id = d.thread_id
WHERE f.body MATCH @match
  AND NOT EXISTS (SELECT 1 FROM json_each(@short) s WHERE instr(lower(f.body), lower(s.value)) = 0)
  AND (d.ts < @before_ts OR (d.ts = @before_ts AND d.id < @before_id)) AND d.ts >= @after_ts
  AND t.kind = 'work' AND t.hidden = 0 AND t.cwd IS NULL AND (@thread = '' OR t.id = @thread)
  AND (t.space_id = @space OR t.project_id = sqlc.narg(project))
  AND NOT EXISTS (SELECT 1 FROM orbs o WHERE o.id = t.orb_id AND o.kind = 'runner')
ORDER BY d.ts DESC, d.id DESC
LIMIT @limit;

-- Same for queries whose terms are all shorter than a trigram: instr over the newest @scan rows of the scope. The cross join
-- keeps threads as the outer loop, so the work depends on the scope only and not on the whole index.
-- name: SearchScopeShortMatches :many
SELECT w.id, w.thread_id, w.seq, w.entry_id, w.ts, w.role
FROM (
    SELECT d.id, d.thread_id, d.seq, d.entry_id, d.ts, d.role
    FROM threads t CROSS JOIN search_docs d ON d.thread_id = t.id
    WHERE (d.ts < @before_ts OR (d.ts = @before_ts AND d.id < @before_id)) AND d.ts >= @after_ts
      AND t.kind = 'work' AND t.hidden = 0 AND t.cwd IS NULL AND (@thread = '' OR t.id = @thread)
      AND (t.space_id = @space OR t.project_id = sqlc.narg(project))
      AND NOT EXISTS (SELECT 1 FROM orbs o WHERE o.id = t.orb_id AND o.kind = 'runner')
    ORDER BY d.ts DESC, d.id DESC
    LIMIT @scan
) w
JOIN search_fts f ON f.rowid = w.id
WHERE NOT EXISTS (SELECT 1 FROM json_each(@short) s WHERE instr(lower(f.body), lower(s.value)) = 0)
ORDER BY w.ts DESC, w.id DESC
LIMIT @limit;

-- Whether the scope holds more than @scan rows in the same range, i.e. SearchScopeShortMatches did not look at all of them.
-- name: SearchScopeBeyondScan :one
SELECT CAST(COUNT(*) AS INTEGER) FROM (
    SELECT d.id FROM threads t CROSS JOIN search_docs d ON d.thread_id = t.id
    WHERE (d.ts < @before_ts OR (d.ts = @before_ts AND d.id < @before_id)) AND d.ts >= @after_ts
      AND t.kind = 'work' AND t.hidden = 0 AND t.cwd IS NULL AND (@thread = '' OR t.id = @thread)
      AND (t.space_id = @space OR t.project_id = sqlc.narg(project))
      AND NOT EXISTS (SELECT 1 FROM orbs o WHERE o.id = t.orb_id AND o.kind = 'runner')
    LIMIT 1 OFFSET @scan
);

-- The copies of one message inside the scope (forks keep entry id and time), earliest thread first.
-- name: SearchScopeCopies :many
SELECT d.id, d.thread_id, d.seq
FROM search_docs d JOIN threads t ON t.id = d.thread_id
WHERE d.entry_id = @entry_id AND d.ts = @ts
  AND t.kind = 'work' AND t.hidden = 0 AND t.cwd IS NULL AND (@thread = '' OR t.id = @thread)
  AND (t.space_id = @space OR t.project_id = sqlc.narg(project))
  AND NOT EXISTS (SELECT 1 FROM orbs o WHERE o.id = t.orb_id AND o.kind = 'runner')
ORDER BY t.created_at, t.id, d.id;

-- Position of a hit returned earlier, to continue after it; no row when it left the scope or the index.
-- name: SearchScopePosition :one
SELECT d.ts, d.id
FROM search_docs d JOIN threads t ON t.id = d.thread_id
WHERE d.thread_id = @hit_thread AND d.seq = @hit_seq
  AND t.kind = 'work' AND t.hidden = 0 AND t.cwd IS NULL AND (@thread = '' OR t.id = @thread)
  AND (t.space_id = @space OR t.project_id = sqlc.narg(project))
  AND NOT EXISTS (SELECT 1 FROM orbs o WHERE o.id = t.orb_id AND o.kind = 'runner');

-- Body of one match. Row ids are reused after a delete, so the row must still be the very message that was matched, and its
-- thread still in the scope; no row otherwise.
-- name: SearchScopeBody :one
SELECT CAST(f.body AS TEXT) AS body
FROM search_docs d JOIN search_fts f ON f.rowid = d.id JOIN threads t ON t.id = d.thread_id
WHERE d.id = @id AND d.thread_id = @hit_thread AND d.seq = @hit_seq AND d.entry_id = @entry_id AND d.ts = @ts
  AND t.kind = 'work' AND t.hidden = 0 AND t.cwd IS NULL AND (@thread = '' OR t.id = @thread)
  AND (t.space_id = @space OR t.project_id = sqlc.narg(project))
  AND NOT EXISTS (SELECT 1 FROM orbs o WHERE o.id = t.orb_id AND o.kind = 'runner');

-- Threads of the scope that reference chat secrets: their values are masked whether or not such a thread has a match, so a
-- secret that cannot be read fails the search without telling anything about the matches.
-- name: SearchScopeSecretThreads :many
SELECT t.id FROM threads t
WHERE t.kind = 'work' AND t.hidden = 0 AND t.cwd IS NULL AND (@thread = '' OR t.id = @thread)
  AND (t.space_id = @space OR t.project_id = sqlc.narg(project))
  AND NOT EXISTS (SELECT 1 FROM orbs o WHERE o.id = t.orb_id AND o.kind = 'runner')
  AND EXISTS (SELECT 1 FROM thread_chat_secret_refs r WHERE r.thread_id = t.id)
ORDER BY t.id;
