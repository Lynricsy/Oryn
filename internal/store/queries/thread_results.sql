-- name: BeginResultActivity :exec
INSERT INTO thread_results(thread_id,outcome,finished_at,from_seq,end_seq,excerpt,changes_state,active_from,active_auto)
VALUES (@thread_id,'completed',0,0,0,'','tracking',@cursor,@automated)
ON CONFLICT(thread_id) DO UPDATE SET
 active_from=COALESCE(active_from,CASE WHEN excluded.active_from<0 AND finished_at>0 THEN from_seq ELSE excluded.active_from END),
 active_auto=CASE WHEN active_from IS NULL THEN excluded.active_auto ELSE active_auto END,
 changes_state=CASE WHEN changes_state='pending' THEN 'none' ELSE changes_state END;

-- name: EndResultActivity :execrows
UPDATE thread_results SET changes_state='collecting', collect_at=@at, collect_from=active_from, active_from=NULL,
 expected=@expected, stopped=@stopped, check_quiet=active_auto AND CAST(@recovering AS INTEGER)
WHERE thread_id=@thread_id AND active_from IS NOT NULL;

-- name: QuietResultActivity :exec
UPDATE thread_results SET active_from=NULL WHERE thread_id=?;

-- name: DropThreadResult :execrows
DELETE FROM thread_results WHERE thread_id=?;

-- name: PruneThreadResults :exec
DELETE FROM thread_results WHERE finished_at < @before AND active_from IS NULL AND collect_at IS NULL AND
 EXISTS (SELECT 1 FROM threads WHERE id=thread_id AND (unread=0 OR archived_at IS NOT NULL));
