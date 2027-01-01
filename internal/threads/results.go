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
	"github.com/Lynricsy/Oryn/internal/store"
	"github.com/Lynricsy/Oryn/internal/store/db"
	"github.com/Lynricsy/Oryn/internal/transcript"
)

// 只在状态事务里记边界。转录经另一条流到达，不能把此刻的 lastSeq 当成答复的结尾。
type resultActivity struct {
	recovered, extend, stopped bool
	assistant, expected        string
	pending                    func(context.Context, *db.Queries, int64) (bool, error)
}

func (a *resultActivity) frame(h *frameHead, frame []byte) {
	switch h.Type {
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

func (a *resultActivity) transition(ev StateEvent, cursor int64) {
	id := ev.ThreadID
	switch {
	case ev.State == StateError:
		*a = resultActivity{}
		a.pending = func(ctx context.Context, q *db.Queries, _ int64) (bool, error) {
			n, err := q.DropThreadResult(ctx, id)
			return n > 0, err
		}
	case ev.State == StateWorking:
		if a.extend {
			cursor = -1
		}
		a.extend = false
		a.pending = func(ctx context.Context, q *db.Queries, _ int64) (bool, error) {
			return false, q.BeginResultActivity(ctx, db.BeginResultActivityParams{ThreadID: id, Cursor: &cursor, Automated: ev.Auto})
		}
	case ev.Settled() || (ev.Prev == StateAwaitingInput && ev.State == StateIdle):
		// 只剩确认卡时上次已经结算，active_from 为空，不再写一次。
		p := db.EndResultActivityParams{ThreadID: id, Stopped: a.stopped}
		if a.expected != "" {
			p.Expected = new(a.expected)
		}
		if a.recovered {
			p.Recovering = 1
		}
		*a = resultActivity{}
		a.pending = func(ctx context.Context, q *db.Queries, at int64) (bool, error) {
			if ev.Quiet {
				return false, q.QuietResultActivity(ctx, id)
			}
			p.At = &at
			n, err := q.EndResultActivity(ctx, p)
			return n > 0, err
		}
	}
}

func (s *Service) resultBranchChanged(t *thread) {
	t.result = resultActivity{}
	if w := s.results.Load(); w != nil {
		w.invalidate(t.id)
	}
}

type resultSampler func(context.Context, string, string, string) (*apigen.ThreadResultChanges, []apigen.ThreadResultFile)
type resultWorker struct {
	s       *Service
	excerpt func(string) string
	sample  resultSampler
	changed func(string)
	backTag string
	mu      sync.Mutex
	jobs    map[string]resultJob
	waiting map[string]chan struct{}
	running map[string]context.CancelFunc
	wake    chan struct{}
	diffs   chan resultDiff
}
type resultJob struct{ recover, advisor bool }
type resultDiff struct {
	id, from, to string
	at           int64
}

// StartResults 在开放客户端连接前调用。重启时只补上次事务已登记的收尾，不用旧转录猜测换叶、出错或静默的活动。
func (s *Service) StartResults(ctx context.Context, excerpt func(string) string, sample resultSampler, changed func(string), backTag string) error {
	w := &resultWorker{s: s, excerpt: excerpt, sample: sample, changed: changed, backTag: backTag, jobs: make(map[string]resultJob), waiting: make(map[string]chan struct{}), running: make(map[string]context.CancelFunc), wake: make(chan struct{}, 2), diffs: make(chan resultDiff, 128)}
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
func (w *resultWorker) StateChanged(ev StateEvent) {
	if ev.State == StateWorking || ev.State == StateError {
		w.mu.Lock()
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
	if c := w.waiting[id]; c != nil {
		select {
		case c <- struct{}{}:
		default:
		}
	}
}
func (w *resultWorker) AdvisorsSettled(id string) { w.enqueue(id, resultJob{advisor: true}) }
func (w *resultWorker) invalidate(id string) {
	w.mu.Lock()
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
	if _, ok := w.jobs[id]; !ok || !j.advisor {
		w.jobs[id] = j
	}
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
			w.mu.Unlock()
			if err := w.collect(ctx, id, job, c); err != nil && ctx.Err() == nil && !errors.Is(err, sql.ErrNoRows) {
				slog.Warn("读取工作结论失败", "thread", id, "err", err)
			}
			w.mu.Lock()
			delete(w.waiting, id)
			w.mu.Unlock()
		}
	}
}

func (w *resultWorker) collect(ctx context.Context, id string, job resultJob, appended <-chan struct{}) error {
	st := w.s.st
	var at, from int64
	var stop, check bool
	var expected, orb string
	if job.advisor {
		return w.supplement(ctx, id)
	}
	err := st.ReadDB.QueryRowContext(ctx, `SELECT collect_at,collect_from,stopped,check_quiet,coalesce(expected,''),coalesce(t.orb_id,'') FROM thread_results r JOIN threads t ON t.id=r.thread_id WHERE thread_id=? AND changes_state='collecting'`, id).Scan(&at, &from, &stop, &check, &expected, &orb)
	if err != nil {
		return err
	}
	wait, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	var a store.Activity
	var end int64
	var leaf *string
	// 有提交帧时直接按 entryId 确认；没有时才需要主动追平。不能持线程锁等待 orbd 回调。
	flushed := false
	for {
		t, err := st.Reader().GetThread(ctx, id)
		if err != nil {
			return err
		}
		end, leaf = t.LastSeq, t.LeafEntryID
		a, err = store.ReadActivity(ctx, st.Reader(), id, max(from, 0), end, t.LeafEntryID)
		if err != nil {
			return err
		}
		if from < 0 && job.recover && (a.LastUserSeq == 0 || a.LastAssistantID == "") {
			return w.finishUnknown(ctx, id, at, false)
		}
		if expected != "" && a.LastAssistantID == expected || expected == "" && (stop || a.LastAssistantID != "" && (flushed || job.recover)) {
			break
		}
		if wait.Err() != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return w.finishUnknown(ctx, id, at, false)
		}
		if !flushed && orb != "" && wait.Err() == nil {
			flushed = true
			current, _ := w.s.orbs.FlushEntries(wait, orb, id)
			if current || expected == "" {
				continue
			}
		}
		select {
		case <-appended:
		case <-wait.Done():
			if ctx.Err() != nil {
				return ctx.Err()
			}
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
 WHERE thread_id=? AND collect_at=?`, outcome, at, from, end, w.summary(a), a.FromTurn, a.ToTurn, state, id, at)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return nil
	}
	w.changed(id)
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
	t, err := st.Reader().GetThread(ctx, id)
	if err != nil || t.LastSeq <= end {
		return err
	}
	a, err := store.ReadActivity(ctx, st.Reader(), id, from, t.LastSeq, t.LeafEntryID)
	if err != nil || a.LastUserSeq > end {
		return err
	}
	res, err := st.DB.ExecContext(ctx, `UPDATE thread_results SET end_seq=?,excerpt=? WHERE thread_id=? AND finished_at=? AND end_seq=? AND active_from IS NULL AND collect_at IS NULL`, t.LastSeq, w.summary(a), id, at, end)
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
	if err := w.s.st.ReadDB.QueryRowContext(ctx, `SELECT 1 FROM thread_results WHERE thread_id=? AND finished_at=? AND changes_state='pending'`, j.id, j.at).Scan(&ok); err != nil {
		return err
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
	res, err := w.s.st.DB.ExecContext(ctx, `UPDATE thread_results SET changes_state=?,changes=?,files=? WHERE thread_id=? AND finished_at=? AND changes_state='pending' AND active_from IS NULL`, state, totals, paths, j.id, j.at)
	if err == nil {
		if n, _ := res.RowsAffected(); n > 0 {
			w.changed(j.id)
		}
	}
	return err
}
