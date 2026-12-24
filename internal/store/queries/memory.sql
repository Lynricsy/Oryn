-- M16: built-in Hindsight memory.

-- ---------- settings ----------

-- name: GetMemorySettings :one
SELECT * FROM memory_settings WHERE id = 1;

-- name: UpsertMemorySettings :exec
INSERT INTO memory_settings (id, enabled, hindsight_url, updated_at)
VALUES (1, @enabled, sqlc.narg(hindsight_url), @updated_at)
ON CONFLICT (id) DO UPDATE SET
    enabled = excluded.enabled, hindsight_url = excluded.hindsight_url, updated_at = excluded.updated_at;

-- name: SetMemoryKeys :execrows
UPDATE memory_settings SET hindsight_key_enc = @hindsight_key_enc, relay_token_hash = @relay_token_hash,
    keys_rotated_at = @keys_rotated_at, updated_at = @keys_rotated_at
WHERE id = 1;

-- name: SetMemoryDeployedFamilies :execrows
UPDATE memory_settings SET deployed_families = @deployed_families, updated_at = @updated_at WHERE id = 1;

-- name: SetMemoryHealth :exec
UPDATE memory_settings SET last_memory_count = @last_memory_count,
    embed_locked = CASE WHEN @last_memory_count > 0 THEN 1 ELSE embed_locked END
WHERE id = 1;

-- ---------- models / endpoints ----------

-- name: ListMemoryModels :many
SELECT * FROM memory_models ORDER BY purpose;

-- name: UpsertMemoryModel :exec
INSERT INTO memory_models (purpose, provider_key, model_id, thinking_level, updated_at)
VALUES (@purpose, @provider_key, @model_id, sqlc.narg(thinking_level), @updated_at)
ON CONFLICT (purpose) DO UPDATE SET
    provider_key = excluded.provider_key, model_id = excluded.model_id, thinking_level = excluded.thinking_level,
    updated_at = excluded.updated_at;

-- name: DeleteMemoryModel :exec
DELETE FROM memory_models WHERE purpose = @purpose;

-- name: ListMemoryEndpoints :many
SELECT * FROM memory_endpoints ORDER BY kind;

-- name: UpsertMemoryEndpoint :exec
INSERT INTO memory_endpoints (kind, base_url, model, dimensions, api_key_enc, updated_at)
VALUES (@kind, @base_url, @model, sqlc.narg(dimensions), sqlc.narg(api_key_enc), @updated_at)
ON CONFLICT (kind) DO UPDATE SET
    base_url = excluded.base_url, model = excluded.model, dimensions = excluded.dimensions,
    api_key_enc = excluded.api_key_enc, updated_at = excluded.updated_at;

-- name: DeleteMemoryEndpoint :exec
DELETE FROM memory_endpoints WHERE kind = @kind;

-- ---------- projects ----------

-- name: ListMemoryProjects :many
SELECT * FROM memory_projects;

-- name: GetMemoryProject :one
SELECT * FROM memory_projects WHERE project_id = @project_id;

-- name: UpsertMemoryProject :exec
INSERT INTO memory_projects (project_id, enabled, updated_at)
VALUES (@project_id, @enabled, @updated_at)
ON CONFLICT (project_id) DO UPDATE SET enabled = excluded.enabled, updated_at = excluded.updated_at;

-- Projects whose memory may leave the server: existing (archived included) and not switched off.
-- name: ListMemoryOpenProjects :many
SELECT p.id FROM projects p LEFT JOIN memory_projects m ON m.project_id = p.id
WHERE COALESCE(m.enabled, 1) <> 0 ORDER BY p.id;

-- Deleted projects that still own documents or pending deletes in Hindsight.
-- name: ListMemoryDeletedProjects :many
SELECT CAST(project_id AS TEXT) AS project_id FROM (
    SELECT project_id FROM memory_documents
    UNION SELECT project_id FROM memory_tombstones WHERE bank = 'oryn'
) WHERE project_id IS NOT NULL AND project_id NOT IN (SELECT id FROM projects)
ORDER BY project_id;

-- ---------- candidates ----------

-- name: InsertMemoryCandidate :exec
INSERT INTO memory_candidates (id, content, context, source_thread_id, source_project_id, created_at)
VALUES (@id, @content, sqlc.narg(context), sqlc.narg(source_thread_id), sqlc.narg(source_project_id), @created_at)
ON CONFLICT (id) DO NOTHING;

-- name: ListMemoryCandidates :many
SELECT * FROM memory_candidates ORDER BY created_at DESC, id DESC;

-- name: GetMemoryCandidate :one
SELECT * FROM memory_candidates WHERE id = @id;

-- name: DeleteMemoryCandidate :execrows
DELETE FROM memory_candidates WHERE id = @id;

-- Approval claims the candidate atomically: concurrent approvals of the same id, only one gets the row.
-- name: ClaimMemoryCandidate :one
DELETE FROM memory_candidates WHERE id = @id RETURNING *;

-- ---------- documents ----------

-- name: UpsertMemoryDocument :exec
INSERT INTO memory_documents (document_id, project_id, thread_id, created_at, updated_at)
VALUES (@document_id, sqlc.narg(project_id), sqlc.narg(thread_id), @now, @now)
ON CONFLICT (document_id) DO UPDATE SET updated_at = excluded.updated_at;

-- name: GetMemoryDocument :one
SELECT * FROM memory_documents WHERE document_id = @document_id;

-- name: ListMemoryDocumentsByProject :many
SELECT * FROM memory_documents WHERE project_id = @project_id
ORDER BY updated_at DESC, document_id LIMIT @lim OFFSET @off;

-- name: ListGlobalMemoryDocuments :many
SELECT * FROM memory_documents WHERE project_id IS NULL
ORDER BY updated_at DESC, document_id LIMIT @lim OFFSET @off;

-- name: ListMemoryDocumentsByThread :many
SELECT * FROM memory_documents WHERE thread_id = @thread_id ORDER BY document_id;

-- name: ListAllMemoryDocumentIDsByProject :many
SELECT document_id FROM memory_documents WHERE project_id = @project_id ORDER BY document_id;

-- name: DeleteMemoryDocument :execrows
DELETE FROM memory_documents WHERE document_id = @document_id;

-- ---------- usage ----------

-- name: AddMemoryUsage :exec
INSERT INTO memory_usage (hour, purpose, calls, input_tokens, output_tokens)
VALUES (@hour, @purpose, 1, @input_tokens, @output_tokens)
ON CONFLICT (hour, purpose) DO UPDATE SET
    calls = calls + 1, input_tokens = input_tokens + excluded.input_tokens,
    output_tokens = output_tokens + excluded.output_tokens;

-- name: SumMemoryUsageSince :many
SELECT purpose, CAST(SUM(calls) AS INTEGER) AS calls, CAST(SUM(input_tokens) AS INTEGER) AS input_tokens,
    CAST(SUM(output_tokens) AS INTEGER) AS output_tokens
FROM memory_usage WHERE hour >= @since GROUP BY purpose ORDER BY purpose;

-- name: PruneMemoryUsage :exec
DELETE FROM memory_usage WHERE hour < @before;

-- ---------- tombstones ----------

-- name: InsertMemoryTombstone :exec
INSERT INTO memory_tombstones (document_id, project_id, attempts, next_attempt_at, last_error, created_at, bank)
VALUES (@document_id, sqlc.narg(project_id), 0, @next_attempt_at, sqlc.narg(last_error), @created_at, @bank)
ON CONFLICT (document_id) DO NOTHING;

-- name: ListDueMemoryTombstones :many
SELECT * FROM memory_tombstones WHERE next_attempt_at <= @now ORDER BY next_attempt_at LIMIT @lim;

-- name: ListMemoryTombstones :many
SELECT * FROM memory_tombstones WHERE bank = @bank ORDER BY created_at;

-- name: RetryMemoryTombstone :exec
UPDATE memory_tombstones SET attempts = attempts + 1, next_attempt_at = @next_attempt_at, last_error = @last_error
WHERE document_id = @document_id;

-- Not a failure: the write that would bring the document back is still queued; look again soon.
-- name: DelayMemoryTombstone :exec
UPDATE memory_tombstones SET next_attempt_at = @next_attempt_at, last_error = @last_error
WHERE document_id = @document_id;

-- name: DeleteMemoryTombstone :exec
DELETE FROM memory_tombstones WHERE document_id = @document_id;

-- ---------- stale mental models ----------

-- Forget starts: store this forget's fresh token and drop any earlier refresh op.
-- name: UpsertMemoryStaleModel :exec
INSERT INTO memory_stale_models (model_id, project_id, refresh_op, attempts, next_attempt_at, last_error, created_at, token, bank)
VALUES (@model_id, sqlc.narg(project_id), NULL, 0, @now, NULL, @now, @token, @bank)
ON CONFLICT (model_id) DO UPDATE SET
    project_id = excluded.project_id, refresh_op = NULL, attempts = 0,
    next_attempt_at = excluded.next_attempt_at, last_error = NULL, token = excluded.token, bank = excluded.bank;

-- A delete in flight for this model: no refresh, write-back or clear while any hold exists.
-- name: InsertMemoryStaleHold :exec
INSERT INTO memory_stale_holds (hold_id, model_id, created_at) VALUES (@hold_id, @model_id, @created_at);

-- Delete finished (success or failure): release exactly this hold; idempotent.
-- name: ReleaseMemoryStaleHold :exec
DELETE FROM memory_stale_holds WHERE hold_id = @hold_id;

-- Startup recovery: deletes in flight ended with the previous process (single orynd instance).
-- name: DeleteAllMemoryStaleHolds :exec
DELETE FROM memory_stale_holds;

-- name: GetMemoryStaleModel :one
SELECT * FROM memory_stale_models WHERE model_id = @model_id;

-- The row exists and no delete is in flight for the model.
-- name: GetRefreshableMemoryStaleModel :one
SELECT m.* FROM memory_stale_models m
WHERE m.model_id = @model_id AND NOT EXISTS (SELECT 1 FROM memory_stale_holds h WHERE h.model_id = m.model_id);

-- name: ListMemoryStaleModels :many
SELECT * FROM memory_stale_models WHERE bank = @bank ORDER BY created_at, model_id;

-- name: ListMemoryStaleModelIDsByBank :many
SELECT model_id FROM memory_stale_models WHERE bank = @bank ORDER BY model_id;

-- name: ListDueMemoryStaleModels :many
SELECT m.* FROM memory_stale_models m
WHERE m.next_attempt_at <= @now AND NOT EXISTS (SELECT 1 FROM memory_stale_holds h WHERE h.model_id = m.model_id)
ORDER BY m.next_attempt_at, m.model_id;

-- Write back a submit or check result; void if a newer forget marked the model (new token or new hold).
-- name: RetryMemoryStaleModel :execrows
UPDATE memory_stale_models SET attempts = attempts + 1, next_attempt_at = @next_attempt_at,
    refresh_op = sqlc.narg(refresh_op), last_error = sqlc.narg(last_error)
WHERE memory_stale_models.model_id = @model_id AND memory_stale_models.token = @token
    AND NOT EXISTS (SELECT 1 FROM memory_stale_holds h WHERE h.model_id = memory_stale_models.model_id);

-- Forget finished (our refresh completed or the model is gone); same voiding conditions.
-- name: ClearMemoryStaleModel :execrows
DELETE FROM memory_stale_models WHERE memory_stale_models.model_id = @model_id AND memory_stale_models.token = @token
    AND NOT EXISTS (SELECT 1 FROM memory_stale_holds h WHERE h.model_id = memory_stale_models.model_id);

-- The model itself was deleted (project purge): regardless of token.
-- name: DeleteMemoryStaleModel :exec
DELETE FROM memory_stale_models WHERE model_id = @model_id;

-- ---------- cuts ----------

-- name: GetMemoryCut :one
SELECT * FROM memory_cuts WHERE thread_id = @thread_id AND scope = @scope;

-- Replaces the thread's earlier cut together with the messages read since it.
-- name: DeleteMemoryCut :exec
DELETE FROM memory_cuts WHERE thread_id = @thread_id AND scope = @scope;

-- name: InsertMemoryCut :exec
INSERT INTO memory_cuts (id, thread_id, scope, held, by, created_at)
SELECT @id, t.id, @scope,
    (SELECT json_group_array(s.key) FROM thread_sends s WHERE s.thread_id = t.id AND s.state NOT IN ('done', 'returned')),
    @by, @created_at
FROM threads t WHERE t.id = @thread_id;

-- A message reached the agent. Only counts for cuts made before it was accepted.
-- name: OpenMemoryCuts :exec
INSERT INTO memory_cut_opens (cut_id, msg_at, anchor)
SELECT c.id, @msg_at, @anchor FROM memory_cuts c
WHERE c.thread_id = @thread_id AND NOT EXISTS (
    SELECT 1 FROM memory_cuts AS x, json_each(x.held) AS v WHERE x.id = c.id AND v.value = CAST(@key AS TEXT))
ON CONFLICT DO NOTHING;

-- name: ListMemoryCutOpens :many
SELECT * FROM memory_cut_opens WHERE cut_id = @cut_id ORDER BY seq, msg_at;

-- name: FindMemoryCutEntry :one
SELECT e.seq, COALESCE(e.ts, 0) AS ts FROM entries e
WHERE e.thread_id = @thread_id AND e.seq > @anchor AND e.type = 'message' AND instr(e.file, '/') = 0
  AND json_extract(e.payload, '$.message.role') = 'user' AND json_extract(e.payload, '$.message.timestamp') = CAST(@msg_at AS INTEGER)
ORDER BY e.seq DESC LIMIT 1;

-- name: ResolveMemoryCutOpen :exec
UPDATE memory_cut_opens SET seq = @seq, at = @at WHERE cut_id = @cut_id AND msg_at = @msg_at;

-- Accepted after the cut and written to the agent, not known to have been read.
-- name: MemoryCutPending :one
SELECT EXISTS (
    SELECT 1 FROM thread_sends s JOIN memory_cuts c ON c.thread_id = s.thread_id
    WHERE c.id = @cut_id AND s.state IN ('written', 'accepted') AND NOT EXISTS (
        SELECT 1 FROM memory_cuts AS x, json_each(x.held) AS v WHERE x.id = c.id AND v.value = s.key)
);

-- Messages after the cut that call a memory tool. A sub-agent's file is not in order with the main one, so all of it must be newer.
-- name: ListMemoryToolCalls :many
SELECT e.payload FROM entries e
WHERE e.thread_id = @thread_id AND e.seq > @seq AND e.type = 'message'
  AND (instr(e.payload, 'retain') > 0 OR instr(e.payload, 'learn') > 0)
  AND (instr(e.file, '/') = 0 OR NOT EXISTS (
    SELECT 1 FROM entries f WHERE f.thread_id = e.thread_id AND f.file = e.file AND (f.seq < @seq OR f.ts <= @at)))
ORDER BY e.seq DESC;

-- name: CopyMemoryCut :exec
INSERT INTO memory_cuts (id, thread_id, scope, held, by, created_at)
SELECT @id, CAST(@fork AS TEXT), 'agent', '[]', 'fork', c.created_at FROM memory_cuts c WHERE c.thread_id = @source AND c.scope = 'agent';

-- name: CopyMemoryCutOpens :exec
INSERT INTO memory_cut_opens (cut_id, msg_at, anchor)
SELECT CAST(@id AS TEXT), o.msg_at, 0 FROM memory_cut_opens o JOIN memory_cuts c ON c.id = o.cut_id
WHERE c.thread_id = @source AND c.scope = 'agent' AND EXISTS (SELECT 1 FROM memory_cuts n WHERE n.id = @id);

-- Every fork of the thread, forks of forks included, with how many documents it wrote.
-- name: ListMemoryForks :many
WITH RECURSIVE f(id) AS (
    SELECT t.id FROM threads t WHERE t.parent_thread_id = @thread_id AND t.forked_from_entry_id IS NOT NULL
    UNION SELECT t.id FROM threads t JOIN f ON t.parent_thread_id = f.id WHERE t.forked_from_entry_id IS NOT NULL
)
SELECT t.id, t.title, (SELECT COUNT(*) FROM memory_documents d WHERE d.thread_id = t.id) AS docs
FROM f JOIN threads t ON t.id = f.id ORDER BY t.created_at, t.id;

-- name: DeleteMemoryCandidatesByThread :exec
DELETE FROM memory_candidates WHERE source_thread_id = @thread_id;

-- name: InsertMemoryDeletedFact :exec
INSERT INTO memory_deleted_facts (document_id, created_at) VALUES (@document_id, @created_at) ON CONFLICT DO NOTHING;

-- name: IsMemoryFactDeleted :one
SELECT EXISTS (SELECT 1 FROM memory_deleted_facts WHERE document_id = @document_id);

-- name: MemoryToolCallBefore :one
SELECT EXISTS (SELECT 1 FROM entries e WHERE e.thread_id = @thread_id AND e.seq < @seq AND e.type = 'message' AND instr(e.payload, CAST(@call AS TEXT)) > 0);
