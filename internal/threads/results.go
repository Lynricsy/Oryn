package threads

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log/slog"
	"sync"
	"time"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/orbs"
	"github.com/Lynricsy/Oryn/internal/store"
	"github.com/Lynricsy/Oryn/internal/store/db"
	"github.com/Lynricsy/Oryn/internal/transcript"
)

// 重写时始终在旧序号中比较，取不晚于原边界且保留下来的最近一条主会话记录。
type resultBoundary struct{ original, nearest, mapped int64 }

// retryStore 只重试幂等的数据库步骤。已发给 agent 的作答不能随写库失败重发。
func retryStore(ctx context.Context, attempts int, fn func() error) error {
	delay := 50 * time.Millisecond
	for i := 1; ; i++ {
		err := fn()
		if err == nil || errors.Is(err, sql.ErrNoRows) || ctx.Err() != nil || i == attempts {
			return err
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(delay):
		}
		delay = min(2*delay, 2*time.Second)
	}
}

// 只在状态事务里记边界。转录经另一条流到达，不能把此刻的 lastSeq 当成答复的结尾。
type resultActivity struct {
	recovered, extend, stopped bool
	watchRecovery, failed      bool
	assistant, expected        string
	pending                    func(context.Context, *db.Queries, int64) (bool, error)
}

func (a *resultActivity) frame(h *frameHead, frame []byte) {
	switch h.Type {
	case "agent_end":
		if (!a.watchRecovery && !a.recovered) || h.IsTerminal != nil && !*h.IsTerminal {
			return
		}
		// 失败帧可能先于转录到达，紧跟的 idle、prompt_result(error) 都不能结算。
		var end struct {
			Messages []struct{ Role, StopReason string }
		}
		if json.Unmarshal(frame, &end) == nil {
			for i := len(end.Messages) - 1; i >= 0; i-- {
				if m := end.Messages[i]; m.Role == "assistant" {
					a.failed = m.StopReason == "error"
					break
				}
			}
		}
	case "message_start":
		var m struct{ Message messageHead }
		if json.Unmarshal(frame, &m) == nil && m.Message.Role == "assistant" {
			a.assistant = h.MessageID
			a.expected = ""
		}
	case "oryn_entry_committed":
		if h.MessageID != "" && h.MessageID == a.assistant {
			a.expected = h.EntryID
		}
	}
}

func (a *resultActivity) transition(ev StateEvent, cursor int64, recovery bool) {
	// 上一次写状态失败时先补做它的边界，再在同一个事务里推进到当前状态。
	previous := a.pending
	a.pending = nil
	defer func() {
		if previous == nil {
			return
		}
		next := a.pending
		if next == nil {
			a.pending = previous
			return
		}
		a.pending = func(ctx context.Context, q *db.Queries, at int64) (bool, error) {
			changed, err := previous(ctx, q, at)
			if err != nil {
				return false, err
			}
			more, err := next(ctx, q, at)
			return changed || more, err
		}
	}()
	id := ev.ThreadID
	switch {
	case ev.State == StateWorking:
		a.watchRecovery, a.failed = recovery, false
		if a.extend {
			cursor = -1
		}
		a.extend = false
		a.pending = func(ctx context.Context, q *db.Queries, _ int64) (bool, error) {
			resending, err := q.MainResending(ctx, id)
			if err != nil {
				return false, err
			}
			if resending {
				return true, q.ForgetResultBoundary(ctx, id)
			}
			// 归档或整台环境停用可能已批量撤销等待。恢复本轮则仍有登记，不能另起活动。
			if recovery && (ev.Prev == StateIdle || ev.Prev == StateError) {
				if err := clearCanceledResult(ctx, q, id); err != nil {
					return false, err
				}
			}
			return false, q.BeginResultActivity(ctx, db.BeginResultActivityParams{ThreadID: id, Cursor: &cursor, Automated: ev.Auto})
		}
	case ev.State == StateError || ev.Settled() || (ev.Prev == StateAwaitingInput && ev.State == StateIdle):
		// 只剩确认卡时上次已经结算，active_from 为空，不再写一次。
		p := db.EndResultActivityParams{ThreadID: id, Stopped: a.stopped}
		if a.expected != "" {
			p.Expected = new(a.expected)
		}
		if a.recovered {
			p.Recovering = 1
		}
		failed := a.failed
		*a = resultActivity{failed: failed}
		a.pending = func(ctx context.Context, q *db.Queries, at int64) (bool, error) {
			drop := ev.State == StateError
			if recovery {
				r, err := q.GetThreadRecovery(ctx, id)
				switch {
				case errors.Is(err, sql.ErrNoRows):
					if failed {
						return false, nil
					}
				case err != nil:
					return false, err
				case r.DueAt != nil:
					return false, nil
				default:
					drop = true
				}
			}
			if drop {
				n, err := q.DropThreadResult(ctx, id)
				return n > 0, err
			}
			if ev.Quiet {
				return false, q.QuietResultActivity(ctx, id)
			}
			p.At = at
			n, err := q.EndResultActivity(ctx, p)
			return n > 0, err
		}
	}
}

func resetResultBranch(ctx context.Context, q *db.Queries, id string) error {
	// 自动 retry 只撤掉失败消息，不是主人换分支。当前活动和上次成果都仍在原分支。
	r, err := q.GetThreadRecovery(ctx, id)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if r.Phase == "resuming" && r.SentAt != nil {
		return nil
	}
	if err := q.DeleteInactiveResult(ctx, id); err != nil {
		return err
	}
	return q.ResetResultBranch(ctx, id)
}

func (s *Service) resultBranchChanged(t *thread) {
	t.result.assistant, t.result.expected = "", ""
	if w := s.results.Load(); w != nil {
		w.invalidate(t.id)
	}
}

type resultSampler func(context.Context, string, string, string) (*apigen.ThreadResultChanges, []apigen.ThreadResultFile)
type resultWorker struct {
	s          *Service
	excerpt    func(string) string
	sample     resultSampler
	changed    func(string)
	backTag    string
	mu         sync.Mutex
	jobs       map[string]resultJob
	waiting    map[string]chan struct{}
	cancelRead map[string]context.CancelFunc
	advisors   map[string]time.Time
	running    map[string]context.CancelFunc
	wake       chan struct{}
	diffs      chan resultDiff
}
type resultJob struct{ recover, advisor bool }
type resultDiff struct {
	id, from, to string
	at           int64
}

func clearCanceledResult(ctx context.Context, q *db.Queries, id string) error {
	bounds, err := q.ResultBounds(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil || bounds.ActiveFrom == nil {
		return err
	}
	r, err := q.GetThreadRecovery(ctx, id)
	if errors.Is(err, sql.ErrNoRows) || err == nil && r.DueAt == nil {
		return q.QuietResultActivity(ctx, id)
	}
	return err
}

// 撤销的是等待，不能抹掉上一次已发布的成果，也不能打断仍在工作的回合。
func (t *thread) cancelWaitingResult(ctx context.Context, q *db.Queries) error {
	if t.state == StateIdle || t.state == StateError || t.cardsOnlyLocked() {
		return q.QuietResultActivity(ctx, t.id)
	}
	return nil
}

func (s *Service) cancelRecoveryLocked(ctx context.Context, t *thread, q *db.Queries, stopped bool) error {
	cancel := func(q *db.Queries) error {
		reason := "owner_took_over"
		if stopped {
			reason = "owner_stopped"
		}
		n, err := q.MarkRecoveryHistory(ctx, db.MarkRecoveryHistoryParams{ThreadID: t.id, Reason: reason})
		if err != nil {
			return err
		}
		if n == 0 {
			return q.ForgetThreadRecovery(ctx, t.id)
		}
		return t.cancelWaitingResult(ctx, q)
	}
	// 暂持命令已有自己的受理事务，直接下发的命令则在这里开事务。
	if q == s.st.Q {
		return s.st.Tx(ctx, cancel)
	}
	return cancel(q)
}

// 核对额度后可能直接停下，没有第二次线程状态变化。只删除同一活动尚未结算的失败。
const stoppedResult = `r.active_from IS NOT NULL AND EXISTS (
 SELECT 1 FROM thread_recoveries h JOIN threads t ON t.id=h.thread_id
 WHERE h.thread_id=r.thread_id AND h.phase='stopped' AND h.reason NOT IN ('owner_stopped','owner_took_over','disabled') AND t.state IN ('idle','error'))`

// StartResults 在开放客户端连接前调用。重启时只补上次事务已登记的收尾，不用旧转录猜测换叶、出错或静默的活动。
func (s *Service) StartResults(ctx context.Context, excerpt func(string) string, sample resultSampler, changed func(string), backTag string) error {
	w := &resultWorker{s: s, excerpt: excerpt, sample: sample, changed: changed, backTag: backTag, jobs: make(map[string]resultJob), waiting: make(map[string]chan struct{}), running: make(map[string]context.CancelFunc), wake: make(chan struct{}, 2), diffs: make(chan resultDiff, 128)}
	w.advisors = make(map[string]time.Time)
	w.cancelRead = make(map[string]context.CancelFunc)
	if s.RecoveryEnabled() {
		if _, err := s.st.DB.ExecContext(ctx, `DELETE FROM thread_results AS r WHERE `+stoppedResult); err != nil {
			return err
		}
	}
	if _, err := s.st.DB.ExecContext(ctx, `UPDATE thread_results SET changes_state='none' WHERE changes_state='pending'`); err != nil {
		return err
	}
	rows, err := s.st.ReadDB.QueryContext(ctx, `SELECT thread_id FROM thread_results WHERE changes_state='collecting'`)
	if err != nil {
		return err
	}
	defer rows.Close()
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return err
		}
		w.enqueue(id, resultJob{recover: true})
	}
	if err := rows.Err(); err != nil {
		return err
	}
	s.results.Store(w)
	s.AddObserver(w)
	for range 2 {
		s.go_(w.collectLoop)
		s.go_(w.diffLoop)
	}
	return nil
}

func (w *resultWorker) InputRequested(InputEvent)    {}
func (w *resultWorker) InputResolved(string, string) {}
func (w *resultWorker) Seen(string)                  {}
func (w *resultWorker) TurnEnded(TurnEvent)          {}
func (w *resultWorker) RecoveryChanged(id string) {
	w.enqueue(id, resultJob{})
}
func (w *resultWorker) StateChanged(ev StateEvent) {
	if ev.State == StateWorking || ev.State == StateError {
		w.mu.Lock()
		delete(w.advisors, ev.ThreadID)
		if cancel := w.running[ev.ThreadID]; cancel != nil {
			delete(w.running, ev.ThreadID)
			cancel()
		}
		w.mu.Unlock()
	}
}
func (w *resultWorker) EntriesAppended(id string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if deadline, ok := w.advisors[id]; ok {
		if time.Now().Before(deadline) {
			w.enqueueLocked(id, resultJob{advisor: true})
		} else {
			delete(w.advisors, id)
		}
	}
	if c := w.waiting[id]; c != nil {
		select {
		case c <- struct{}{}:
		default:
		}
	}
}
func (w *resultWorker) AdvisorsSettled(id string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	now := time.Now()
	for thread, deadline := range w.advisors {
		if !now.Before(deadline) {
			delete(w.advisors, thread)
		}
	}
	// 未配置顾问的首轮也会收到此事件，不能占着两个收集 worker 等待。
	w.advisors[id] = now.Add(5 * time.Second)
	w.enqueueLocked(id, resultJob{advisor: true})
}
func (w *resultWorker) invalidate(id string) {
	w.mu.Lock()
	// 新的结束事务已经替换游标，旧任务可能永远等不到自己的末条，不能让新任务等到超时。
	if cancel := w.cancelRead[id]; cancel != nil {
		cancel()
	}
	if cancel := w.running[id]; cancel != nil {
		delete(w.running, id)
		cancel()
	}
	w.mu.Unlock()
	w.changed(id)
	w.enqueue(id, resultJob{})
}
func (w *resultWorker) enqueue(id string, j resultJob) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.enqueueLocked(id, j)
}

func (w *resultWorker) enqueueLocked(id string, j resultJob) {
	if queued, ok := w.jobs[id]; ok {
		j.advisor = j.advisor || queued.advisor
		j.recover = j.recover || queued.recover
	}
	w.jobs[id] = j
	select {
	case w.wake <- struct{}{}:
	default:
	}
}
func (w *resultWorker) collectLoop(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case <-w.wake:
		}
		for ctx.Err() == nil {
			w.mu.Lock()
			var id string
			var job resultJob
			for k, j := range w.jobs {
				if w.waiting[k] == nil {
					id, job = k, j
					delete(w.jobs, k)
					break
				}
			}
			if id == "" {
				w.mu.Unlock()
				break
			}
			c := make(chan struct{}, 1)
			w.waiting[id] = c
			read, cancel := context.WithCancel(ctx)
			w.cancelRead[id] = cancel
			w.mu.Unlock()
			var at int64
			err := retryStore(read, 5, func() error { return w.collect(read, id, job, c, &at) })
			if err != nil && read.Err() == nil && !errors.Is(err, sql.ErrNoRows) {
				slog.Warn("读取工作结论失败", "thread", id, "err", err)
				// 结论不可靠时不回退到旧答复。顾问补写失败不影响原结论。
				if at != 0 {
					w.abandon(read, id, at)
				} else if !job.advisor {
					w.abandon(read, id, 0)
				}
			}
			cancel()
			w.mu.Lock()
			delete(w.cancelRead, id)
			delete(w.waiting, id)
			w.mu.Unlock()
		}
	}
}

func (w *resultWorker) abandon(ctx context.Context, id string, at int64) {
	// 写盘本身不可用时保持退避，直到能记下终态；不能丢任务，也不占用收集队列。
	finish := func(ctx context.Context) error {
		if at == 0 {
			if err := w.s.st.ReadDB.QueryRowContext(ctx, `SELECT collect_at FROM thread_results WHERE thread_id=? AND changes_state='collecting'`, id).Scan(&at); err != nil {
				return err
			}
		}
		return w.finishUnknown(ctx, id, at, false)
	}
	if err := finish(ctx); err != nil && !errors.Is(err, sql.ErrNoRows) && ctx.Err() == nil {
		w.s.go_(func(ctx context.Context) {
			_ = retryStore(ctx, 0, func() error { return finish(ctx) })
		})
	}
}

func (w *resultWorker) collect(ctx context.Context, id string, job resultJob, appended <-chan struct{}, generation *int64) error {
	st := w.s.st
	var at, from int64
	var stop, check bool
	var expected, orb, after string
	const query = `SELECT collect_at,coalesce(collect_from,0),stopped,check_quiet,coalesce(expected,''),coalesce(t.orb_id,''),coalesce(collect_after,'') FROM thread_results r JOIN threads t ON t.id=r.thread_id WHERE thread_id=? AND `
	stmt := query + `changes_state='collecting'`
	if w.s.RecoveryEnabled() {
		stmt = query + `(changes_state='collecting' OR (` + stoppedResult + `))`
	}
	var collection sql.NullInt64
	err := st.ReadDB.QueryRowContext(ctx, stmt, id).Scan(&collection, &from, &stop, &check, &expected, &orb, &after)
	if job.advisor && errors.Is(err, sql.ErrNoRows) {
		if busy, e := st.Reader().MainResending(ctx, id); e != nil || busy {
			return e
		}
		return w.supplement(ctx, id)
	}
	if err != nil {
		return err
	}
	if !collection.Valid {
		// 重查终态，避免排队期间主人接管或接续已开始。
		res, err := st.DB.ExecContext(ctx, `DELETE FROM thread_results AS r WHERE thread_id=? AND `+stoppedResult, id)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n > 0 {
			w.changed(id)
		}
		return nil
	}
	at = collection.Int64
	*generation = at
	wait, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	var a store.Activity
	var end, rawFrom int64
	var leaf *string
	// 有明确的末条提交帧就按索引等它入库，等待时不反复解析整段活动。
	for {
		resending, err := st.Reader().MainResending(wait, id)
		if err != nil {
			return err
		}
		if resending {
			select {
			case <-appended:
				continue
			case <-wait.Done():
				return w.finishUnknown(ctx, id, at, false)
			}
		}
		// 重发中结束的活动可能已经从 active_from 挪到 collect_from 并再次换序号。
		if err := st.ReadDB.QueryRowContext(wait, `SELECT collect_from,coalesce(collect_after,'') FROM thread_results WHERE thread_id=? AND collect_at=?`, id, at).Scan(&from, &after); err != nil {
			return err
		}
		current, legacy := job.recover && from < 0, false
		if expected == "" && !current && !stop && orb != "" {
			current, err = w.s.orbs.FlushEntries(wait, orb, id)
			legacy = errors.Is(err, orbs.ErrOrbdOutdated)
			current = current && err == nil
		}
		if legacy {
			select {
			case <-appended:
				continue
			case <-time.After(200 * time.Millisecond):
			case <-wait.Done():
			}
		}
		if wait.Err() != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return w.finishUnknown(ctx, id, at, false)
		}
		rawFrom = from
		// 迟到的上一轮答复必须先从这次活动里扣除；找不到这条边界就不猜。
		if after != "" {
			var seq int64
			err = st.ReadDB.QueryRowContext(wait, `SELECT seq FROM entries WHERE thread_id=? AND entry_id=? AND instr(file,'/')=0`, id, after).Scan(&seq)
			if err == nil {
				from, after = max(from, seq), ""
			} else if !errors.Is(err, sql.ErrNoRows) {
				return err
			}
		}
		if expected != "" {
			var present bool
			if err := st.ReadDB.QueryRowContext(wait, `SELECT EXISTS(SELECT 1 FROM entries WHERE thread_id=? AND entry_id=? AND instr(file,'/')=0)`, id, expected).Scan(&present); err != nil {
				return err
			}
			current = present
		}
		if after == "" && (current || legacy || stop && expected == "") {
			cursor, err := st.Reader().GetThreadEntryCursor(wait, id)
			if err != nil {
				return err
			}
			end, leaf = cursor.LastSeq, cursor.LeafEntryID
			a, err = store.ReadActivity(wait, st.Reader(), id, max(from, 0), end, leaf)
			if err != nil {
				return err
			}
			if expected != "" && a.LastAssistantID == expected || expected == "" && (stop || current || legacy && a.LastFinished) {
				break
			}
		}
		select {
		case <-appended:
		case <-wait.Done():
			return w.finishUnknown(ctx, id, at, false)
		}
	}
	if from < 0 {
		if a.LastUserSeq == 0 {
			return w.finishUnknown(ctx, id, at, false)
		}
		from = a.LastUserSeq - 1
		a, err = store.ReadActivity(ctx, st.Reader(), id, from, end, leaf)
		if err != nil {
			return err
		}
		a.FromTurn = ""
		a.ToTurn = ""
		if a.LastAssistantID == "" {
			return w.finishUnknown(ctx, id, at, false)
		}
	}
	if check {
		if _, quiet := transcript.Spoken(a.Replies); quiet {
			return w.finishUnknown(ctx, id, at, true)
		}
	}
	outcome := "completed"
	if stop || a.Aborted {
		outcome = "stopped"
	}
	state := "none"
	if !job.recover && a.FromTurn != "" && a.ToTurn != "" && time.Since(time.UnixMilli(at)) <= time.Minute {
		state = "pending"
	}
	res, err := st.DB.ExecContext(ctx, `UPDATE thread_results SET outcome=?,finished_at=?,from_seq=?,end_seq=?,excerpt=?,from_turn=nullif(?,''),to_turn=nullif(?,''),changes=NULL,files=NULL,
 changes_state=CASE WHEN active_from IS NOT NULL THEN 'none' ELSE ? END,collect_at=NULL,collect_from=NULL,expected=NULL,stopped=0,check_quiet=0
 WHERE thread_id=? AND collect_at=? AND collect_from=? AND NOT EXISTS (SELECT 1 FROM entry_cursors WHERE thread_id=? AND state=2 AND instr(file,'/')=0)`, outcome, at, from, end, w.summary(a), a.FromTurn, a.ToTurn, state, id, at, rawFrom, id)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return errors.New("收集期间转录被重发或替换")
	}
	w.changed(id)
	if job.advisor {
		w.enqueue(id, resultJob{advisor: true})
	}
	if state == "pending" {
		select {
		case w.diffs <- resultDiff{id, a.FromTurn, a.ToTurn, at}:
		default:
			return w.saveDiff(ctx, resultDiff{id: id, at: at}, nil, nil)
		}
	}
	return nil
}

func (w *resultWorker) summary(a store.Activity) string {
	replies, _ := transcript.Spoken(a.Replies)
	for i := len(replies) - 1; i >= 0; i-- {
		if !replies[i].Supplement {
			return w.excerpt(replies[i].Text)
		}
	}
	return ""
}
func (w *resultWorker) finishUnknown(ctx context.Context, id string, at int64, quiet bool) error {
	// 没有可靠结论时留不可见的游标，避免详情回退到上一次答复。
	res, err := w.s.st.DB.ExecContext(ctx, `UPDATE thread_results SET changes_state=CASE WHEN ? AND finished_at>0 THEN CASE WHEN changes IS NULL THEN 'none' ELSE 'ready' END ELSE 'tracking' END,
 changes=CASE WHEN ? THEN changes END,files=CASE WHEN ? THEN files END,collect_at=NULL,collect_from=NULL,expected=NULL,check_quiet=0,stopped=0 WHERE thread_id=? AND collect_at=?`, quiet, quiet, quiet, id, at)
	if err == nil {
		if n, _ := res.RowsAffected(); n > 0 {
			w.changed(id)
		}
	}
	return err
}
func (w *resultWorker) supplement(ctx context.Context, id string) error {
	st := w.s.st
	var at, from, end int64
	err := st.ReadDB.QueryRowContext(ctx, `SELECT finished_at,from_seq,end_seq FROM thread_results WHERE thread_id=? AND changes_state IN ('ready','pending','none') AND active_from IS NULL`, id).Scan(&at, &from, &end)
	if err != nil {
		return err
	}
	cursor, err := st.Reader().GetThreadEntryCursor(ctx, id)
	if err != nil || cursor.LastSeq <= end {
		return err
	}
	a, err := store.ReadActivity(ctx, st.Reader(), id, from, cursor.LastSeq, cursor.LeafEntryID)
	if err != nil || a.LastUserSeq > end || len(a.Replies) == 0 {
		return err
	}
	if tail := a.Replies[len(a.Replies)-1]; tail.Seq <= end || !tail.Supplement {
		return nil
	}
	res, err := st.DB.ExecContext(ctx, `UPDATE thread_results SET end_seq=?,excerpt=? WHERE thread_id=? AND finished_at=? AND end_seq=? AND active_from IS NULL AND collect_at IS NULL`, cursor.LastSeq, w.summary(a), id, at, end)
	if err == nil {
		if n, _ := res.RowsAffected(); n > 0 {
			w.changed(id)
		}
	}
	return err
}
func (w *resultWorker) diffLoop(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case j := <-w.diffs:
			if err := w.diff(ctx, j); err != nil && !errors.Is(err, sql.ErrNoRows) && !errors.Is(err, context.Canceled) && ctx.Err() == nil {
				slog.Warn("记录工作改动失败", "thread", j.id, "err", err)
			}
		}
	}
}
func (w *resultWorker) diff(ctx context.Context, j resultDiff) error {
	if time.Since(time.UnixMilli(j.at)) > time.Minute {
		return w.saveDiff(ctx, j, nil, nil)
	}
	work, cancel := context.WithCancel(ctx)
	defer cancel()
	w.mu.Lock()
	if old := w.running[j.id]; old != nil {
		old()
	}
	w.running[j.id] = cancel
	w.mu.Unlock()
	defer func() {
		w.mu.Lock()
		if work.Err() == nil {
			delete(w.running, j.id)
		}
		w.mu.Unlock()
	}()
	var ok int
	if err := retryStore(work, 5, func() error {
		return w.s.st.ReadDB.QueryRowContext(work, `SELECT 1 FROM thread_results WHERE thread_id=? AND finished_at=? AND changes_state='pending'`, j.id, j.at).Scan(&ok)
	}); err != nil {
		if errors.Is(err, sql.ErrNoRows) || work.Err() != nil {
			return nil
		}
		return w.saveDiff(ctx, j, nil, nil)
	}
	changes, files := w.sample(work, j.id, j.from, j.to)
	if work.Err() != nil {
		return work.Err()
	}
	return w.saveDiff(ctx, j, changes, files)
}
func (w *resultWorker) saveDiff(ctx context.Context, j resultDiff, changes *apigen.ThreadResultChanges, files []apigen.ThreadResultFile) error {
	var totals, paths *string
	state := "none"
	if changes != nil {
		b, err := json.Marshal(changes)
		if err != nil {
			return err
		}
		f, err := json.Marshal(files)
		if err != nil {
			return err
		}
		totals, paths, state = new(string(b)), new(string(f)), "ready"
	}
	save := func() error {
		res, err := w.s.st.DB.ExecContext(ctx, `UPDATE thread_results SET changes_state=?,changes=?,files=? WHERE thread_id=? AND finished_at=? AND changes_state='pending' AND active_from IS NULL`, state, totals, paths, j.id, j.at)
		if err == nil {
			if n, _ := res.RowsAffected(); n > 0 {
				w.changed(j.id)
			}
		}
		return err
	}
	if err := retryStore(ctx, 5, save); err != nil && ctx.Err() == nil {
		w.s.go_(func(ctx context.Context) {
			_ = retryStore(ctx, 0, func() error {
				res, err := w.s.st.DB.ExecContext(ctx, `UPDATE thread_results SET changes_state='none' WHERE thread_id=? AND finished_at=? AND changes_state='pending'`, j.id, j.at)
				if err == nil {
					if n, _ := res.RowsAffected(); n > 0 {
						w.changed(j.id)
					}
				}
				return err
			})
		})
		return err
	}
	return ctx.Err()
}
