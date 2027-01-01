-- name: MainResending :one
SELECT EXISTS(SELECT 1 FROM entry_cursors WHERE thread_id=? AND state=2 AND instr(file,'/')=0);

-- name: ForgetResultBoundary :exec
INSERT INTO thread_results(thread_id,outcome,finished_at,from_seq,end_seq,excerpt,changes_state)
VALUES (?, 'completed',0,0,0,'','tracking')
ON CONFLICT(thread_id) DO UPDATE SET
 changes_state='tracking',finished_at=0,from_seq=0,end_seq=0,excerpt='',changes=NULL,files=NULL,
 from_turn=NULL,to_turn=NULL,active_from=NULL,active_after=NULL,collect_from=NULL,collect_after=NULL,collect_at=NULL,expected=NULL;

-- name: BeginResultActivity :exec
INSERT INTO thread_results(thread_id,outcome,finished_at,from_seq,end_seq,excerpt,changes_state,active_from,active_auto)
VALUES (@thread_id,'completed',0,0,0,'','tracking',@cursor,@automated)
ON CONFLICT(thread_id) DO UPDATE SET
 active_from=COALESCE(active_from,CASE WHEN excluded.active_from<0 AND finished_at>0 THEN from_seq ELSE excluded.active_from END),
 active_after=CASE WHEN active_from IS NOT NULL THEN active_after WHEN excluded.active_from>=0 THEN expected END,
 active_auto=CASE WHEN active_from IS NULL THEN excluded.active_auto ELSE active_auto END,
 changes_state=CASE WHEN changes_state='pending' THEN 'none' ELSE changes_state END;

-- name: EndResultActivity :execrows
UPDATE thread_results SET changes_state='collecting', collect_at=max(CAST(@at AS INTEGER),finished_at+1,coalesce(collect_at,0)+1),
 collect_from=active_from, collect_after=active_after, active_from=NULL, active_after=NULL,
 expected=@expected, stopped=@stopped, check_quiet=active_auto AND CAST(@recovering AS INTEGER)
WHERE thread_id=@thread_id AND active_from IS NOT NULL;

-- name: QuietResultActivity :exec
UPDATE thread_results SET active_from=NULL,active_after=NULL WHERE thread_id=?;

-- name: DropThreadResult :execrows
DELETE FROM thread_results WHERE thread_id=?;

-- Invalidate the published result without discarding a running activity.
-- name: ResetResultBranch :exec
UPDATE thread_results SET changes_state='tracking',finished_at=0,excerpt='',from_seq=0,end_seq=0,
 from_turn=NULL,to_turn=NULL,changes=NULL,files=NULL,collect_at=NULL,collect_from=NULL,expected=NULL,
 active_after=NULL,collect_after=NULL
WHERE thread_id=? AND active_from IS NOT NULL;

-- name: DeleteInactiveResult :exec
DELETE FROM thread_results WHERE thread_id=? AND active_from IS NULL;

-- name: ResultBounds :one
SELECT from_seq,end_seq,active_from,collect_from FROM thread_results WHERE thread_id=?;

-- name: MoveResultBoundary :exec
UPDATE thread_results SET
 from_seq=CASE WHEN from_seq=@old_from THEN @new_from ELSE from_seq END,
 end_seq=CASE WHEN end_seq=@old_end THEN @new_end ELSE end_seq END,
 active_from=CASE WHEN active_from=CAST(@old_active AS INTEGER) THEN CAST(@new_active AS INTEGER) ELSE active_from END,
 collect_from=CASE WHEN collect_from=CAST(@old_collect AS INTEGER) THEN CAST(@new_collect AS INTEGER)
                   WHEN active_from IS NULL AND collect_from=CAST(@old_active AS INTEGER) THEN CAST(@new_active AS INTEGER)
                   ELSE collect_from END
WHERE thread_id=@thread_id;

-- name: PruneThreadResults :exec
DELETE FROM thread_results WHERE finished_at < @before AND active_from IS NULL AND collect_at IS NULL AND
 EXISTS (SELECT 1 FROM threads WHERE id=thread_id AND (unread=0 OR archived_at IS NOT NULL));
