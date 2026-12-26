-- Checking a thread's work with another model once it is done (0194).

-- name: GetThreadReview :one
SELECT * FROM thread_reviews WHERE thread_id = @thread_id;

-- name: SaveThreadReview :exec
INSERT INTO thread_reviews (thread_id, enabled, role, role_alias, model, thinking_level, focus, state, reason, detail, cycle, backs, allowed, items, mark, works, changed_at)
VALUES (@thread_id, @enabled, @role, @role_alias, @model, @thinking_level, @focus, @state, @reason, @detail, @cycle, @backs, @allowed, @items, @mark, @works, @changed_at)
ON CONFLICT (thread_id) DO UPDATE SET enabled = excluded.enabled, role = excluded.role, role_alias = excluded.role_alias, model = excluded.model,
    thinking_level = excluded.thinking_level, focus = excluded.focus, state = excluded.state, reason = excluded.reason, detail = excluded.detail,
    cycle = excluded.cycle, backs = excluded.backs, allowed = excluded.allowed, items = excluded.items, mark = excluded.mark,
    works = excluded.works, changed_at = excluded.changed_at;

-- Every thread that has one, for the thread list.
-- name: ListThreadReviews :many
SELECT * FROM thread_reviews;

-- What one stretch of work cost (subagents included).
-- name: SumThreadCostBetween :one
SELECT CAST(TOTAL(cost_usd) AS REAL) FROM usage_records WHERE thread_id = @thread_id AND ts >= @from_ts AND ts < @to_ts;
