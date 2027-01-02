package schedule

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/ids"
	"github.com/Lynricsy/Oryn/internal/orbs"
	"github.com/Lynricsy/Oryn/internal/secrets"
	"github.com/Lynricsy/Oryn/internal/store/db"
	"github.com/Lynricsy/Oryn/internal/threads"
)

// RunTagPrefix 是定时运行 id 的前缀，也是带标签投递里定时的标签前缀（契约 C1）。
const RunTagPrefix = "srn_"

// ---- 事件循环 ----

// Run 恢复未结束的运行 → 补跑到期定时 → 按最早的 next_run_at 上定时器并处理事件，直到 ctx 结束。
// 返回时取消服务生命期的 ctx：在途与排队的闸门随之结束。
func (s *Service) Run(ctx context.Context) {
	defer s.stopLife()
	s.recover(ctx)
	s.Tick(ctx)
	defer func() {
		s.mu.Lock()
		if s.stopArm != nil {
			s.stopArm()
			s.stopArm = nil
		}
		s.mu.Unlock()
	}()
	for {
		select {
		case <-ctx.Done():
			return
		case <-s.wake:
			s.mu.Lock()
			due := s.tickDue
			s.tickDue = false
			s.mu.Unlock()
			if due {
				s.Tick(ctx)
				continue
			}
			s.loopMu.Lock()
			s.processEvents(ctx)
			s.loopMu.Unlock()
		}
	}
}

// Tick 处理已入队的事件与全部到期的定时，然后重新上定时器（测试直接调用）。
// 全程持 loopMu 直到 armLocked 返回（契约 C8）：否则读到的旧的最早触发时间会停掉并发修改刚上的定时器。
func (s *Service) Tick(ctx context.Context) {
	s.loopMu.Lock()
	defer s.loopMu.Unlock()
	s.processEvents(ctx)
	s.tickLocked(ctx)
	s.processEvents(ctx)
	s.armLocked(ctx)
}

// tickPage 是到期列表每页条数；tickBudget 是单次 Tick 最多尝试触发的定时数（变量：测试缩小）。超出预算的到期定时留给
// 下一次 Tick：armLocked 看到仍有到期的就立即上 0 延迟定时器，其间释放 loopMu，事件与定义修改不被一长串补跑挡住。
const tickPage = 100

var tickBudget = 200

const (
	// fireStallMin / fireStallMax 是单个定时触发事务连续失败后的隔离时长区间（翻倍）。
	fireStallMin = time.Second
	fireStallMax = 5 * time.Minute
	// listStallMax 是读到期列表 / 最早触发时间连续失败时的退避上限（从 fireStallMin 起翻倍）。
	listStallMax = time.Minute
)

// fireFail 是一个定时触发事务的连续失败记录。
type fireFail struct {
	n     int
	until int64 // 毫秒；之前不再尝试
}

// stallStep 把退避时长翻倍（从 lo 起，封顶 hi）。
func stallStep(d, lo, hi time.Duration) time.Duration {
	return min(max(d*2, lo), hi)
}

// tickLocked 按 (next_run_at, id) 游标逐页走完全部到期定时并触发。触发事务失败的定时按次数翻倍隔离，隔离期内跳过，
// 不再每轮重读同一批、也不挡住排在它后面的定时；读库失败则整体退避。结果记进 holdUntil 供 armLocked 上定时器。
func (s *Service) tickLocked(ctx context.Context) {
	s.pauseOutOfScope(ctx)
	now := s.cfg.Now()
	nowMs := now.UnixMilli()
	s.holdUntil = 0
	hold := func(until int64) {
		if s.holdUntil == 0 || until < s.holdUntil {
			s.holdUntil = until
		}
	}
	seen := map[string]bool{}
	afterAt, afterID := int64(math.MinInt64), ""
	attempts := 0
	for {
		page, err := s.st.Q.ListDueSchedules(ctx, db.ListDueSchedulesParams{Now: nowMs, AfterAt: afterAt, AfterID: afterID, Lim: tickPage})
		if err != nil {
			s.listStall = stallStep(s.listStall, fireStallMin, listStallMax)
			s.holdUntil = nowMs + s.listStall.Milliseconds()
			slog.Warn("schedule: 读取到期定时失败，退避后重试", "wait", s.listStall, "err", err)
			return
		}
		s.listStall = 0
		for _, sc := range page {
			afterAt, afterID = *sc.NextRunAt, sc.ID
			seen[sc.ID] = true
			if f, ok := s.fireFails[sc.ID]; ok && f.until > nowMs {
				hold(f.until)
				continue
			}
			if attempts >= tickBudget {
				s.holdUntil = 0 // 还有没处理的到期定时：下一次 Tick 立即继续
				return
			}
			attempts++
			if err := s.fire(ctx, sc.ID, now); err != nil {
				if ctx.Err() != nil {
					return
				}
				f := s.fireFails[sc.ID]
				f.n++
				f.until = nowMs + min(fireStallMin<<min(f.n-1, 20), fireStallMax).Milliseconds()
				s.fireFails[sc.ID] = f
				hold(f.until)
				slog.Warn("schedule: 触发失败，隔离后重试", "schedule", sc.ID, "failures", f.n, "err", err)
				continue
			}
			delete(s.fireFails, sc.ID)
		}
		if len(page) < tickPage || ctx.Err() != nil {
			break
		}
	}
	// 完整走过一遍：不再到期的定时（已删除、停用或别处推进）不必再记失败
	for id := range s.fireFails {
		if !seen[id] {
			delete(s.fireFails, id)
		}
	}
	// 线程被级联删除时不会再触发，过了复查点即可丢弃它的通知记录。
	for threadID, n := range s.quotaNotices {
		if n.next <= nowMs && !seen[n.id] {
			delete(s.quotaNotices, threadID)
		}
	}
}

// armLocked 按最早的 next_run_at 上定时器（封顶 1 小时）。剩下的已到期定时都在隔离 / 退避中（holdUntil）时，
// 醒在它们可重试之时或下一个未到期定时，取早者；读最早触发时间失败时按退避重试，而不是不上定时器。
// 前提：调用方持有 loopMu（契约 C8）——「读最早触发时间 + 替换定时器」只在这一个串行区里发生，
// 定时行的写入也都在 loopMu 下，读到的值不会在替换之前过期。
func (s *Service) armLocked(ctx context.Context) {
	nowMs := s.cfg.Now().UnixMilli()
	next, err := s.st.Q.MinNextRun(ctx)
	if err != nil {
		s.listStall = stallStep(s.listStall, fireStallMin, listStallMax)
		slog.Warn("schedule: 读取下一次触发失败，退避后重试", "wait", s.listStall, "err", err)
		next = nowMs + s.listStall.Milliseconds()
	} else if s.holdUntil > 0 && next <= nowMs {
		next = s.holdUntil
		if future, err := s.st.Q.MinNextRunAfter(ctx, nowMs); err == nil && future > 0 {
			next = min(next, future)
		}
	}
	if s.afterMinNext != nil {
		s.afterMinNext()
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.stopArm != nil {
		s.stopArm()
		s.stopArm = nil
	}
	if next == 0 {
		return
	}
	d := min(max(time.Duration(next-s.cfg.Now().UnixMilli())*time.Millisecond, 0), maxArm)
	s.stopArm = s.cfg.AfterFunc(d, func() {
		s.mu.Lock()
		s.tickDue = true
		s.mu.Unlock()
		signal(s.wake)
	})
}

func signal(ch chan struct{}) {
	select {
	case ch <- struct{}{}:
	default:
	}
}

func (s *Service) enqueue(ev event) {
	s.mu.Lock()
	s.queue = append(s.queue, ev)
	s.mu.Unlock()
	signal(s.wake)
}

// StateChanged 实现 threads.Observer：只入队有未结束运行的线程（以及建线程期间的全部事件）。
func (s *Service) StateChanged(ev threads.StateEvent) {
	s.mu.Lock()
	ok := len(s.open[ev.ThreadID]) > 0
	ok = ok || s.creating > 0
	if ok {
		s.queue = append(s.queue, event{kind: evState, threadID: ev.ThreadID, state: ev.State, promptError: ev.PromptError})
	}
	s.mu.Unlock()
	if ok {
		signal(s.wake)
	}
}

// InputRequested 实现 threads.Observer（不关心）。
func (s *Service) InputRequested(threads.InputEvent) {}

// InputResolved 实现 threads.Observer（不关心）。
func (s *Service) InputResolved(string, string) {}

// Seen 实现 threads.Observer（不关心）。
func (s *Service) Seen(string) {}

// TurnEnded 实现 threads.Observer：只入队定时运行的标签（契约 C1.5）。
func (s *Service) TurnEnded(ev threads.TurnEvent) {
	if !strings.HasPrefix(ev.Tag, RunTagPrefix) {
		return
	}
	s.enqueue(event{kind: evTurn, runID: ev.Tag, threadID: ev.ThreadID, turn: ev})
}

// TurnSupplemented 实现 threads.SupplementObserver：运行结算之后又有补充，再交给助手一条；运行记录不改。
func (s *Service) TurnSupplemented(ev threads.TurnEvent) {
	if strings.HasPrefix(ev.Tag, RunTagPrefix) {
		s.enqueue(event{kind: evSupplement, runID: ev.Tag, threadID: ev.ThreadID, turn: ev})
	}
}

// EntriesAppended 实现 threads.Observer：线程上有等可验证终态的恢复运行时入队重查（补充契约 C1.7）。
// O(1)，不读库。
func (s *Service) EntriesAppended(threadID string) {
	s.mu.Lock()
	ok := false
	for _, runID := range s.open[threadID] {
		if rr := s.recovered[runID]; rr != nil && rr.waiting {
			ok = true
			break
		}
	}
	if ok {
		s.queue = append(s.queue, event{kind: evRecheck, threadID: threadID})
	}
	s.mu.Unlock()
	if ok {
		signal(s.wake)
	}
}

// processEvents 顺序处理已入队的事件直到队列为空。调用方持有 loopMu。
func (s *Service) processEvents(ctx context.Context) {
	for {
		s.mu.Lock()
		if len(s.queue) == 0 {
			s.mu.Unlock()
			return
		}
		ev := s.queue[0]
		s.queue = s.queue[1:]
		s.mu.Unlock()
		switch ev.kind {
		case evState:
			s.onState(ctx, ev.threadID, ev.state, ev.promptError)
		case evAck:
			s.onAck(ctx, ev.runID, ev.err)
		case evTimeout:
			s.onTimeout(ctx, ev.runID)
		case evTurn:
			s.onTurn(ctx, ev.turn)
		case evRecheck:
			s.onRecheck(ctx, ev.threadID)
		case evRecovery:
			s.onRecoveryChanged(ctx, ev.threadID)
		case evSettleTimeout:
			s.onSettleTimeout(ctx, ev.runID)
		case evSupplement:
			if run, err := s.st.Q.GetScheduleRun(ctx, ev.runID); err != nil {
				slog.Warn("schedule: 读取运行失败，补充没有交给助手", "run", ev.runID, "err", err)
			} else {
				s.handOff(ctx, run, ev.threadID, OutcomeSupplement, ev.turn, "")
			}
		case evGate:
			s.onGate(ctx, ev.runID, ev.gate)
		}
	}
}

// ---- 触发 ----

// fireParams 是一次已插入 pending 的运行的投递参数。
type fireParams struct {
	sc           db.Schedule // 推进之前的定义
	runID        string
	run          int64
	scheduledFor int64
	trigger      string
	missed       int64
	// payload 是 Webhook 运行收到的请求（JSON，与 schedule_runs.payload 相同）；其余运行为空。
	payload string
}

// fire 处理一个到期的定时：事务里推进并判定，事务外投递 / 建线程。返回推进事务的错误（next_run_at 没变，
// 调用方据此隔离、退避）；事务之后的投递失败另有运行记录承载，不算。调用方持有 loopMu。
func (s *Service) fire(ctx context.Context, id string, now time.Time) error {
	nowMs := now.UnixMilli()
	var fp *fireParams
	var threadID string
	var wait *apigen.ScheduleQuotaWait
	var nextCheck int64
	advanced, held, heldName := false, false, ""
	err := s.st.Tx(ctx, func(q *db.Queries) error {
		sc, err := q.GetSchedule(ctx, id)
		if err != nil {
			return err
		}
		// 读到期列表之后定义被改动：以事务内的现值为准
		if !sc.Enabled || sc.NextRunAt == nil || *sc.NextRunAt > nowMs {
			return nil
		}
		threadID = deref(sc.ThreadID)
		loc := loadLoc(sc.Timezone)
		scheduledFor := *sc.NextRunAt
		trigger := triggerSchedule
		if nowMs-scheduledFor > lateAfter.Milliseconds() {
			trigger = triggerCatchup
		}
		var missed int64
		if sc.Kind != KindOnce {
			missed = int64(countMissed(sc.Kind, sc.Spec, loc, time.UnixMilli(scheduledFor), now))
		}
		adv := db.AdvanceScheduleParams{ID: id, LastRunAt: &nowMs, RunCount: sc.RunCount + 1, Enabled: true, UpdatedAt: nowMs}
		if sc.Kind != KindOnce {
			if t, ok := NextAfter(sc.Kind, sc.Spec, loc, now); ok && (sc.EndsAt == nil || t.UnixMilli() <= *sc.EndsAt) {
				adv.NextRunAt = new(t.UnixMilli())
			}
		}
		if adv.NextRunAt == nil {
			adv.Enabled, adv.PausedReason = false, new(pausedDone)
		}
		status, reason, archived, err := s.decide(ctx, q, sc)
		if err != nil {
			return err
		}
		if archived {
			adv.Enabled, adv.PausedReason, adv.NextRunAt = false, new(pausedArchived), nil
		}
		if sc.Mode == ModeThread {
			var r db.ThreadRecovery
			if !archived {
				r, err = threadRecovery(ctx, q, threadID)
				if err != nil {
					return err
				}
			}
			previous, why, err := quotaDecision(ctx, q, sc, archived, &r)
			if err != nil {
				return err
			}
			if why == threads.CodeQuotaWaiting {
				status, reason = runSkipped, why
				if sc.Kind == KindOnce {
					wait = threads.ScheduleWait(true, r.ResumeAt, &r.Reason, nowMs)
					nextCheck = nowMs + quotaRecheck.Milliseconds()
					adv.Enabled, adv.PausedReason, adv.NextRunAt = true, nil, &nextCheck
				}
			}
			if previous != "" && why != "" {
				// 复查只挪动内部定时器；真正停止时才更新运行记录、更新时间和页面。
				adv.LastRunAt, adv.RunCount = sc.LastRunAt, sc.RunCount
				if why == threads.CodeQuotaWaiting {
					adv.UpdatedAt = sc.UpdatedAt
				} else {
					if err := q.SetScheduleRunStatus(ctx, db.SetScheduleRunStatusParams{ID: previous, Status: runSkipped,
						FinishedAt: &nowMs, Error: new("quota_stopped: " + why)}); err != nil {
						return err
					}
					advanced = true
				}
				return q.AdvanceSchedule(ctx, adv)
			}
		}
		if reason == reasonMissing {
			last, err := q.ListScheduleRuns(ctx, db.ListScheduleRunsParams{ScheduleID: id, Limit: 1})
			if err != nil {
				return err
			}
			again := len(last) > 0 && deref(last[0].Error) == reasonMissing
			if held = !again; held {
				heldName = sc.Name
			}
			if sc.Kind == KindOnce {
				// 只此一次的不作废，等机器回来
				adv.Enabled, adv.PausedReason, adv.NextRunAt = true, nil, new(nowMs+missingRetry.Milliseconds())
				if again {
					advanced, threadID = true, ""
					return q.AdvanceSchedule(ctx, db.AdvanceScheduleParams{ID: id, NextRunAt: adv.NextRunAt, LastRunAt: sc.LastRunAt,
						RunCount: sc.RunCount, Enabled: true, UpdatedAt: nowMs})
				}
			}
		}
		if err := q.AdvanceSchedule(ctx, adv); err != nil {
			return err
		}
		runID, err := insertRun(ctx, q, sc, trigger, scheduledFor, missed, nowMs, status, reason, nil)
		if err != nil {
			return err
		}
		advanced = true
		if status == runPending {
			fp = &fireParams{sc: sc, runID: runID, run: sc.RunCount + 1, scheduledFor: scheduledFor, trigger: trigger, missed: missed}
		}
		return nil
	})
	if err != nil {
		return err
	}
	if wait != nil {
		// 只在事务提交后记住新投影；即使没有收到恢复通知，时间自然过期也会刷新。
		if s.rememberQuota(threadID, id, nextCheck, wait) {
			advanced = true
		}
	} else if advanced && threadID != "" {
		delete(s.quotaNotices, threadID)
	}
	if !advanced {
		return nil
	}
	if threadID != "" {
		s.th.Publish(ctx, threadID)
	}
	s.notifyChanged(id)
	if held {
		s.post(ctx, threadID, "", s.st.OwnerText(ctx,
			fmt.Sprintf("定时「%s」先停着：找不到它所在线程的环境", cmp.Or(heldName, unnamedZH)),
			fmt.Sprintf("Schedule %q is on hold: the environment of its thread cannot be found", displayName(heldName))))
	}
	if fp != nil {
		s.start(ctx, *fp)
	}
	return nil
}

// decide 判定一次运行是投递（pending）还是跳过；archived 为真表示目标已归档、定时应停用。
func (s *Service) decide(ctx context.Context, q *db.Queries, sc db.Schedule) (status, reason string, archived bool, err error) {
	if sc.Mode == ModeThread {
		t, err := q.GetThread(ctx, deref(sc.ThreadID))
		if err != nil {
			return "", "", false, err
		}
		if t.ArchivedAt != nil {
			return runSkipped, "thread_archived", true, nil
		}
		m, err := machineMissing(ctx, q, t)
		if err != nil {
			return "", "", false, err
		}
		// 刚查不到的照常投递、排队等它回来；等过了投递时限仍没有的才跳过
		if m != nil && (m.Kind == apigen.OrbMissingKindLost || s.cfg.Now().UnixMilli()-m.Since > s.cfg.DeliverTimeout.Milliseconds()) {
			return runSkipped, reasonMissing, false, nil
		}
		n, err := q.CountOpenScheduleRuns(ctx, db.CountOpenScheduleRunsParams{ScheduleID: sc.ID, IncludeNeedsInput: true})
		if err != nil {
			return "", "", false, err
		}
		if n > 0 {
			return runSkipped, "overlap", false, nil
		}
		return runPending, "", false, nil
	}
	if sc.ProjectID != nil {
		pr, err := q.GetProject(ctx, *sc.ProjectID)
		if err != nil {
			return "", "", false, err
		}
		if pr.ArchivedAt != nil {
			return runSkipped, "project_archived", true, nil
		}
	}
	// new_thread：needs_input 不挡后续运行（每次是独立线程）
	n, err := q.CountOpenScheduleRuns(ctx, db.CountOpenScheduleRunsParams{ScheduleID: sc.ID, IncludeNeedsInput: false})
	if err != nil {
		return "", "", false, err
	}
	switch {
	case sc.Overlap == OverlapAllow && n >= overlapCap:
		return runSkipped, "overlap_cap", false, nil
	case sc.Overlap != OverlapAllow && n > 0:
		return runSkipped, "overlap", false, nil
	}
	return runPending, "", false, nil
}

// reasonMissing 是线程所在 orb 的机器不见了（orbs.Missing）时跳过的原因：不投递、不计失败，机器回来后照常触发。
const reasonMissing = "environment_missing"

// missingRetry 是一次性定时因机器不见了没能运行时，隔多久再看一次。
const missingRetry = 10 * time.Minute

func machineMissing(ctx context.Context, q *db.Queries, t db.Thread) (*apigen.OrbMissing, error) {
	if t.OrbID == nil {
		return nil, nil
	}
	o, err := q.GetOrb(ctx, *t.OrbID)
	if err != nil {
		return nil, err
	}
	return orbs.Missing(ctx, q, o)
}

func insertRun(ctx context.Context, q *db.Queries, sc db.Schedule, trigger string, scheduledFor, missed, nowMs int64, status, reason string, payload *string) (string, error) {
	p := db.InsertScheduleRunParams{
		ID: ids.New("srn"), ScheduleID: sc.ID, ThreadID: sc.ThreadID, Trigger: trigger, ScheduledFor: scheduledFor,
		Missed: missed, StartedAt: nowMs, Status: status, Error: optStr(reason), Payload: payload,
	}
	if status == runSkipped {
		p.FinishedAt = &nowMs
	}
	if err := q.InsertScheduleRun(ctx, p); err != nil {
		return "", err
	}
	if err := q.TrimScheduleRuns(ctx, db.TrimScheduleRunsParams{ScheduleID: sc.ID, Keep: keepRuns}); err != nil {
		return "", err
	}
	return p.ID, nil
}

// RunNow 手动触发一次（已暂停的定时也可以）：不改 next_run_at，run_count + 1。
// 已有未结束的运行时回 schedule_busy（线程内定时含 needs_input；new_thread 按重叠策略）。
func (s *Service) RunNow(ctx context.Context, id string) (apigen.ScheduleRun, error) {
	s.loopMu.Lock()
	defer s.loopMu.Unlock()
	now := s.cfg.Now()
	nowMs := now.UnixMilli()
	var fp fireParams
	err := s.st.Tx(ctx, func(q *db.Queries) error {
		sc, err := q.GetSchedule(ctx, id)
		if errors.Is(err, sql.ErrNoRows) {
			return errScheduleNotFound
		}
		if err != nil {
			return err
		}
		status, reason, archived, err := s.decide(ctx, q, sc)
		if err != nil {
			return err
		}
		switch {
		case archived && sc.Mode == ModeThread:
			return errf(CodeThreadArchived, "the thread is archived")
		case archived:
			return invalid("the project is archived")
		case reason == reasonMissing:
			return errf(threads.CodeOrbLost, "the environment of this thread cannot be found")
		case status != runPending:
			return errf(CodeScheduleBusy, "the previous run has not finished (%s)", reason)
		}
		if err := q.AdvanceSchedule(ctx, db.AdvanceScheduleParams{
			ID: id, NextRunAt: sc.NextRunAt, LastRunAt: &nowMs, RunCount: sc.RunCount + 1, Enabled: sc.Enabled,
			PausedReason: sc.PausedReason, UpdatedAt: nowMs,
		}); err != nil {
			return err
		}
		runID, err := insertRun(ctx, q, sc, triggerManual, nowMs, 0, nowMs, runPending, "", nil)
		if err != nil {
			return err
		}
		fp = fireParams{sc: sc, runID: runID, run: sc.RunCount + 1, scheduledFor: nowMs, trigger: triggerManual}
		return nil
	})
	if err != nil {
		return apigen.ScheduleRun{}, err
	}
	s.notifyChanged(id)
	// 受理事务已提交：之后的建线程 / 投递、事件处理与终态落库不随调用方（HTTP 连接）取消，否则运行会停在 pending，
	// 挡住后续手动触发与到期运行，直到重启
	ctx = context.WithoutCancel(ctx)
	s.start(ctx, fp)
	s.processEvents(ctx)
	r, err := s.st.Q.GetScheduleRun(ctx, fp.runID)
	if err != nil {
		return apigen.ScheduleRun{}, err
	}
	return runAPI(r), nil
}

// start 在事务外执行一次 pending 运行：设了闸门时先在后台跑闸门（结果经 evGate 回到循环），否则直接投递。
// 调用方持有 loopMu。
func (s *Service) start(ctx context.Context, fp fireParams) {
	if fp.sc.GateCommand != nil {
		s.runGate(ctx, fp)
		return
	}
	s.launch(ctx, fp, "")
}

// launch 投递 / 建线程；preface 非空时（闸门输出）放在头行与提示词之间。Webhook 运行把收到的请求作为不可信数据块
// 接在提示词之后（只有 new_thread 定时能开 Webhook）。调用方持有 loopMu。
func (s *Service) launch(ctx context.Context, fp fireParams, preface string) {
	loc := loadLoc(fp.sc.Timezone)
	text := header(fp, loc) + "\n"
	if preface != "" {
		text += secrets.InertMentions(preface) + "\n\n"
	}
	prompt := expand(fp, s.cfg.Now(), loc)
	if fp.sc.CreatedBy == createdByAgent {
		// 密钥引用等于主人授权：agent 给自己或别的线程定的不算
		prompt = secrets.InertMentions(prompt)
	}
	text += prompt
	if fp.trigger == triggerWebhook {
		text += "\n\n" + webhookBlock(fp.payload)
	}
	if fp.sc.Mode == ModeThread {
		s.deliver(ctx, fp, text)
		return
	}
	s.createThread(ctx, fp, loc, text)
}

// deliver 以运行 id 为标签投递（契约 C1.5）：终态由 TurnEnded 结算。
func (s *Service) deliver(ctx context.Context, fp fireParams, text string) {
	threadID := deref(fp.sc.ThreadID)
	d := &delivery{runID: fp.runID, scheduleID: fp.sc.ID, threadID: threadID}
	s.mu.Lock()
	s.addOpenLocked(threadID, fp.runID)
	s.pending[fp.runID] = d
	s.tagged[fp.runID] = fp.sc.ID
	s.mu.Unlock()
	cancel, err := s.th.Deliver(ctx, threadID, threads.AutoMessage{Text: text, Tag: fp.runID, OwnerRefs: true}, func(err error) {
		s.enqueue(event{kind: evAck, runID: fp.runID, err: err})
	})
	if err != nil {
		s.mu.Lock()
		delete(s.pending, fp.runID)
		s.dropOpenLocked(threadID, fp.runID)
		s.mu.Unlock()
		if te, ok := errors.AsType[*threads.Error](err); ok && te.Code == threads.CodeQuotaWaiting {
			s.quotaRejected(ctx, fp)
			return
		}
		s.deliveryFailed(ctx, fp.sc, threadID, fp.runID, errText(err))
		return
	}
	stop := s.cfg.AfterFunc(s.cfg.DeliverTimeout, func() { s.enqueue(event{kind: evTimeout, runID: fp.runID}) })
	s.mu.Lock()
	if s.pending[fp.runID] == d {
		d.cancel, d.stop = cancel, stop
	} else {
		stop() // 定时在投递期间被删除
	}
	s.mu.Unlock()
}

// deliveryFailed 记一次投递失败（同步错误 / 应答出错 / 超时 / 未开始就失败的回合）：运行 failed、通知、计入失败次数。
func (s *Service) deliveryFailed(ctx context.Context, sc db.Schedule, threadID, runID, reason string) {
	reason = truncate(reason, maxRunError)
	if s.missing(ctx, sc) {
		reason = reasonMissing
		if sc.Kind == KindOnce {
			// 只此一次的不作废，等机器回来
			now := s.cfg.Now()
			if err := s.st.Q.AdvanceSchedule(ctx, db.AdvanceScheduleParams{ID: sc.ID, NextRunAt: new(now.Add(missingRetry).UnixMilli()),
				LastRunAt: sc.LastRunAt, RunCount: sc.RunCount, Enabled: true, UpdatedAt: now.UnixMilli()}); err != nil {
				slog.Warn("schedule: 保留一次性定时失败", "schedule", sc.ID, "err", err)
			}
		}
	}
	s.finishRun(ctx, sc.ID, runID, runFailed, reason)
	s.post(ctx, threadID, "", s.st.OwnerText(ctx,
		fmt.Sprintf("定时「%s」这次没送达：%s", cmp.Or(sc.Name, unnamedZH), reason),
		fmt.Sprintf("Scheduled run %q could not be delivered: %s", displayName(sc.Name), reason)))
	s.countFailure(ctx, sc.ID)
}

// createThread 以运行 id 为标签新建线程（契约 C1.5）：首条提示词的终态由 TurnEnded 结算。
func (s *Service) createThread(ctx context.Context, fp fireParams, loc *time.Location, text string) {
	sc := fp.sc
	// 项目级定时是全自动线程（R6），按自动化身份取 GitHub 身份；不属于项目的定时与手动建的线程一样用我的账号。
	// Webhook 运行由不可信的外部输入驱动（M31）：一律全自动且 Untrusted——GitHub 只用 Agent 账号、不回退到我的账号，
	// SSH 只能用允许全自动线程的主机。
	webhook := fp.trigger == triggerWebhook
	p := threads.CreateParams{
		ProjectID: deref(sc.ProjectID), Prompt: text, Provider: deref(sc.Provider), Type: deref(sc.OrbType),
		Role: deref(sc.Role), Model: parseModel(sc.Model), ThinkingLevel: deref(sc.ThinkingLevel), SpaceID: deref(sc.SpaceID),
		Title:      sc.Name + " · " + time.UnixMilli(fp.scheduledFor).In(loc).Format("01-02 15:04"),
		ScheduleID: sc.ID, ScheduleRun: fp.run, Tag: fp.runID, Automation: sc.ProjectID != nil || webhook, Untrusted: webhook,
	}
	// M48：交给助手的定时、或助手（含主 Bot）用 set_schedule 建的 new_thread 定时，算这个 Bot 派出的线程（与 0110 回填同一谓词）。
	// agent 建的 new_thread 定时只来自 coord 的 set_schedule：orb 内 schedule.* 只能建 thread 模式（coord/orbmethods.go
	// onSchedulePut 拒绝非 thread），而 Space 协调者一定写 space_id、助手一定不写（coord/tools.go prepareSchedule 的
	// `if c.inSpace() { in.SpaceID = … }`）。主 Bot 的定时 bot_id 存 NULL（0106），所以按 space_id 区分，不按 bot_id。
	// 主人建的普通定时与 Space 协调者建的不算。
	if sc.HandToAssistant == 1 || (sc.CreatedBy == "agent" && sc.SpaceID == nil) {
		p.OriginBotID = botOrPrimary(sc.BotID)
	}
	// Bot 建的无项目定时开出的是 Bot 线程（与 create_thread 同一规则）
	p.BotOnly = botOnlyRuns(sc)
	s.mu.Lock()
	s.creating++
	s.tagged[fp.runID] = sc.ID
	s.mu.Unlock()
	t, err := s.th.Create(ctx, p)
	s.mu.Lock()
	s.creating--
	if err == nil {
		s.addOpenLocked(t.ID, fp.runID)
	}
	s.mu.Unlock()
	if err != nil {
		reason := truncate(errText(err), maxRunError)
		s.finishRun(ctx, sc.ID, fp.runID, runFailed, reason)
		s.post(ctx, "", s.noticeTitle(ctx, sc.Name), s.st.OwnerText(ctx, "定时运行没能开出线程："+reason, "Scheduled run could not start a thread: "+reason))
		s.countFailure(ctx, sc.ID)
		return
	}
	if err := s.st.Q.SetScheduleRunThread(ctx, db.SetScheduleRunThreadParams{ID: fp.runID, ThreadID: &t.ID}); err != nil {
		slog.Warn("schedule: 记录运行线程失败", "run", fp.runID, "err", err)
	}
	s.markDelivered(ctx, sc.ID, fp.runID)
	s.retain(ctx, sc)
}

func (s *Service) orbMissing(ctx context.Context, orbID string) (bool, error) {
	o, err := s.st.Q.GetOrb(ctx, orbID)
	if err != nil {
		return false, err
	}
	m, err := orbs.Missing(ctx, s.st.Q, o)
	return m != nil, err
}

// retain 是 new_thread 的保留策略：最近 keep_last 个未归档线程之外，静止（idle / error）且未置顶的自动归档；
// 只被该运行线程用到的 orb 一并删除，别的线程（哪怕已归档，例如从它「共用 orb」分叉出的线程）还在用就保留。从不删除线程。
func (s *Service) retain(ctx context.Context, sc db.Schedule) {
	rows, err := s.st.Q.ListScheduleThreads(ctx, sc.ID)
	if err != nil {
		slog.Warn("schedule: 读取定时线程失败", "schedule", sc.ID, "err", err)
		return
	}
	keep := int(sc.KeepLast)
	if len(rows) <= keep {
		return
	}
	for _, r := range rows[keep:] {
		if r.Pinned || (r.State != string(apigen.ThreadStateIdle) && r.State != string(apigen.ThreadStateError)) {
			continue
		}
		if r.OrbID != nil {
			// 机器不见了或暂时查不到的 orb 不自动删，线程也留着：找到之后主人还能取回里面的文件，下一轮再照常回收
			missing, err := s.orbMissing(ctx, *r.OrbID)
			if err != nil {
				slog.Warn("schedule: 读取运行线程的 orb 失败", "schedule", sc.ID, "orb", *r.OrbID, "err", err)
				continue
			}
			if missing {
				continue
			}
		}
		if err := s.th.Archive(ctx, r.ID); err != nil {
			slog.Warn("schedule: 自动归档失败", "schedule", sc.ID, "thread", r.ID, "err", err)
			continue
		}
		if r.OrbID == nil {
			continue
		}
		if _, err := s.orbs.DeleteUnused(ctx, *r.OrbID, r.ID); err != nil {
			slog.Warn("schedule: 删除自动归档线程的 orb 失败", "schedule", sc.ID, "orb", *r.OrbID, "err", err)
		}
	}
}

// ---- 运行的后续 ----

func (s *Service) onAck(ctx context.Context, runID string, err error) {
	s.mu.Lock()
	d := s.pending[runID]
	delete(s.pending, runID)
	if d != nil && d.stop != nil {
		d.stop()
	}
	if d != nil && err != nil {
		s.dropOpenLocked(d.threadID, runID)
	}
	s.mu.Unlock()
	if d == nil {
		// 已结算（TurnEnded 先到、超时撤回）或定时已删除
		return
	}
	if err != nil {
		sc, gerr := s.st.Q.GetSchedule(ctx, d.scheduleID)
		if gerr != nil {
			return
		}
		// 随后到达的 TurnEnded{error} 因运行已结束被忽略：只计一次失败
		s.deliveryFailed(ctx, sc, d.threadID, runID, errText(err))
		return
	}
	s.markDelivered(ctx, d.scheduleID, runID)
}

func (s *Service) onTimeout(ctx context.Context, runID string) {
	s.mu.Lock()
	d := s.pending[runID]
	s.mu.Unlock()
	if d == nil {
		return
	}
	// cancel 在消息仍在控制面排队时撤回它；已下发则继续等应答
	if d.cancel == nil || !d.cancel() {
		s.mu.Lock()
		d.stop = nil
		s.mu.Unlock()
		return
	}
	s.mu.Lock()
	delete(s.pending, runID)
	s.dropOpenLocked(d.threadID, runID)
	s.mu.Unlock()
	sc, err := s.st.Q.GetSchedule(ctx, d.scheduleID)
	if err != nil {
		return
	}
	s.deliveryFailed(ctx, sc, d.threadID, runID, "deliver_timeout")
}

// onState 按线程状态推进该线程上每个未结束的运行（主线可有多条提醒同时未结束）。
func (s *Service) onState(ctx context.Context, threadID, state string, promptError bool) {
	for _, runID := range s.openRuns(threadID) {
		run, err := s.st.Q.GetScheduleRun(ctx, runID)
		if err != nil {
			// 定时已删除（运行随之级联删除）
			s.dropOpen(threadID, runID)
			s.forgetRun(runID)
			continue
		}
		s.applyState(ctx, run, threadID, state, promptError)
	}
}

// applyState 按线程状态推进一次已投递（running / needs_input）的运行；pending 的运行不受影响。
// 线程的 idle 只是候选（契约 C1.5 / C1.6）：带标签的运行等 TurnEnded，恢复运行按转录推断。
func (s *Service) applyState(ctx context.Context, run db.ScheduleRun, threadID, state string, promptError bool) {
	if run.Status != runRunning && run.Status != runNeedsInput {
		return
	}
	s.mu.Lock()
	_, tagged := s.tagged[run.ID]
	rr := s.recovered[run.ID]
	s.mu.Unlock()
	switch apigen.ThreadState(state) {
	case apigen.ThreadStateIdle:
		if rr != nil {
			s.tryRecovered(ctx, run, rr)
		}
	case apigen.ThreadStateError:
		switch {
		case promptError && tagged:
			// 只是 prompt_result 报错：同一回合的 TurnEnded 会带上原因
		case promptError && rr != nil:
			s.tryRecovered(ctx, run, rr)
		case rr != nil && s.settleRecovered(ctx, run, rr):
			// 出错的是后面的回合，这次运行自己有结局
		default:
			s.dropOpen(threadID, run.ID)
			s.finishRun(ctx, run.ScheduleID, run.ID, runFailed, "thread_error")
			s.countFailure(ctx, run.ScheduleID)
		}
	case apigen.ThreadStateAwaitingInput:
		if run.Status == runRunning {
			s.setRunStatus(ctx, run.ScheduleID, run.ID, runNeedsInput)
		}
	case apigen.ThreadStateWorking:
		if run.Status == runNeedsInput {
			s.setRunStatus(ctx, run.ScheduleID, run.ID, runRunning)
		}
	}
}

// onTurn 结算一次带标签投递的终态（契约 C1.5）。
func (s *Service) onTurn(ctx context.Context, ev threads.TurnEvent) {
	run, err := s.st.Q.GetScheduleRun(ctx, ev.Tag)
	if err != nil {
		s.forgetRun(ev.Tag)
		return
	}
	switch run.Status {
	case runPending, runRunning, runNeedsInput:
	default:
		s.forgetRun(run.ID)
		return
	}
	threadID := ev.ThreadID
	if threadID == "" {
		threadID = deref(run.ThreadID)
	}
	if ev.Status == threads.TurnUnknown {
		s.recoverRun(ctx, run, threadID)
		return
	}
	s.settle(ctx, run, threadID, ev)
}

// recoverRun 接手一次没看到结局的运行（消息写给 agent 之后它退出了、流断过）：同控制面重启后恢复的运行一样，从会话记录里找结局，一直没有才
// 记 outcome_unknown。调用方持有 loopMu。
func (s *Service) recoverRun(ctx context.Context, run db.ScheduleRun, threadID string) {
	s.mu.Lock()
	if d := s.pending[run.ID]; d != nil {
		if d.stop != nil {
			d.stop()
		}
		delete(s.pending, run.ID)
	}
	delete(s.tagged, run.ID)
	rr := s.recovered[run.ID]
	if rr == nil {
		rr = &recoveredRun{scheduleID: run.ScheduleID, threadID: threadID, match: runAnchor(run.ScheduledFor), since: run.StartedAt}
		s.addOpenLocked(threadID, run.ID)
		s.recovered[run.ID] = rr
	}
	s.mu.Unlock()
	if run.Status == runPending {
		s.markDelivered(ctx, run.ScheduleID, run.ID)
		run.Status = runRunning
	}
	s.tryRecovered(ctx, run, rr)
}

// settle 按回合终态结束一次未结束的运行（契约 C1.5 的表）。
func (s *Service) settle(ctx context.Context, run db.ScheduleRun, threadID string, ev threads.TurnEvent) {
	s.mu.Lock()
	if d := s.pending[run.ID]; d != nil {
		if d.stop != nil {
			d.stop()
		}
		delete(s.pending, run.ID)
	}
	s.mu.Unlock()
	s.dropOpen(threadID, run.ID)
	switch ev.Status {
	case threads.TurnCompleted:
		s.finishRun(ctx, run.ScheduleID, run.ID, runCompleted, "")
		if err := s.st.Q.SetScheduleFailures(ctx, db.SetScheduleFailuresParams{ID: run.ScheduleID, Failures: 0}); err != nil {
			slog.Warn("schedule: 清零失败次数失败", "schedule", run.ScheduleID, "err", err)
		}
		// 安静结束（agent 回复 [SILENT]）：没有值得交给助手的内容
		if !ev.Quiet {
			s.handOff(ctx, run, threadID, "completed", ev, "")
		}
	case threads.TurnAborted:
		s.finishRun(ctx, run.ScheduleID, run.ID, runFailed, "aborted")
		s.handOff(ctx, run, threadID, "aborted", ev, "aborted")
	case threads.TurnError:
		reason := ev.Error
		if reason == "" {
			reason = "thread_error"
		}
		if run.Status == runPending {
			if sc, err := s.st.Q.GetSchedule(ctx, run.ScheduleID); err == nil {
				s.deliveryFailed(ctx, sc, threadID, run.ID, reason)
				return
			}
		}
		s.finishRun(ctx, run.ScheduleID, run.ID, runFailed, reason)
		s.countFailure(ctx, run.ScheduleID)
		s.handOff(ctx, run, threadID, "failed", ev, reason)
	default:
		s.finishRun(ctx, run.ScheduleID, run.ID, runFailed, "outcome_unknown")
	}
}

// handOff 把开着“交给助手”的 new_thread 运行的结果交给 Config.HandOff（M19 步骤 3.3）；Webhook 运行的结果标为受限（M31）。
func (s *Service) handOff(ctx context.Context, run db.ScheduleRun, threadID, outcome string, ev threads.TurnEvent, errText string) {
	if s.cfg.HandOff == nil || threadID == "" {
		return
	}
	sc, err := s.st.Q.GetSchedule(ctx, run.ScheduleID)
	if err != nil || sc.Mode != ModeNewThread || sc.HandToAssistant == 0 {
		return
	}
	h := HandOff{
		Kind: "schedule", SourceID: sc.ID, SourceName: sc.Name, ThreadID: threadID, Outcome: outcome, Error: errText,
		Restricted: run.Trigger == triggerWebhook, BotID: deref(sc.BotID),
	}
	if ev.HasText {
		h.Text = ev.TextWithin(HandOffTextRunes)
	}
	s.cfg.HandOff(ctx, h)
}

// settleRecovered 从会话记录里找恢复运行的终态（补充契约 C1.6），有定论就结算并返回真。调用方持有 loopMu。
func (s *Service) settleRecovered(ctx context.Context, run db.ScheduleRun, rr *recoveredRun) bool {
	ev, ok, err := s.th.RecoveredOutcomeMatch(ctx, rr.threadID, run.ID, rr.match, rr.since)
	if err != nil {
		slog.Warn("schedule: 查找恢复运行的终态失败", "run", run.ID, "err", err)
		return false
	}
	if ok {
		ev.ThreadID = rr.threadID
		s.settle(ctx, run, rr.threadID, ev)
	}
	return ok
}

// tryRecovered 结算恢复运行；还没有定论（条目没入库、回合未结束）就保持未结束，置 waiting 等下一批条目入库或下一次状态事件，
// 并在第一次没有定论时上兜底超时。调用方持有 loopMu。
func (s *Service) tryRecovered(ctx context.Context, run db.ScheduleRun, rr *recoveredRun) {
	if s.settleRecovered(ctx, run, rr) {
		return
	}
	s.mu.Lock()
	first := !rr.waiting
	rr.waiting = true
	s.mu.Unlock()
	if !first {
		return
	}
	s.settleLater(rr, run.ID, recoverSettleTimeout)
}

// onRecheck 在恢复运行所在线程有新条目入库后，重查该线程上每个等可验证终态的恢复运行（补充契约 C1.7）。
func (s *Service) onRecheck(ctx context.Context, threadID string) {
	for _, runID := range s.openRuns(threadID) {
		s.mu.Lock()
		rr := s.recovered[runID]
		s.mu.Unlock()
		if rr == nil || !rr.waiting {
			continue
		}
		run, err := s.st.Q.GetScheduleRun(ctx, runID)
		if errors.Is(err, sql.ErrNoRows) {
			s.dropOpen(threadID, runID)
			s.forgetRun(runID)
		}
		if err != nil || run.Status != runRunning && run.Status != runNeedsInput {
			continue
		}
		s.tryRecovered(ctx, run, rr)
	}
}

// onSettleTimeout 是恢复运行的兜底：最后再查一次，仍没有定论就按没有结束记录结算：outcome_unknown（不计连续失败），或崩溃后没有续跑。
func (s *Service) onSettleTimeout(ctx context.Context, runID string) {
	s.mu.Lock()
	rr := s.recovered[runID]
	s.mu.Unlock()
	if rr == nil {
		return
	}
	run, err := s.st.Q.GetScheduleRun(ctx, runID)
	if errors.Is(err, sql.ErrNoRows) {
		s.dropOpen(rr.threadID, runID)
		s.forgetRun(runID)
		return
	}
	if err == nil && run.Status != runRunning && run.Status != runNeedsInput {
		return
	}
	var ev threads.TurnEvent
	if err == nil {
		ev, _, err = s.th.RecoveredOutcomeMatch(ctx, rr.threadID, run.ID, rr.match, rr.since)
	}
	switch {
	case err == nil:
		s.settle(ctx, run, rr.threadID, ev)
	case errors.Is(err, threads.ErrNotFound):
		s.settle(ctx, run, rr.threadID, threads.TurnEvent{Status: threads.TurnUnknown})
	default: // 没查成不说明那个回合怎么了：过一会儿再查，不当作没有结束记录
		slog.Warn("schedule: 查找恢复运行的终态失败，稍后再查", "run", runID, "err", err)
		s.settleLater(rr, runID, recoverRetryDelay)
	}
}

// settleLater 在 d 之后对恢复运行做一次 onSettleTimeout；那时会话记录还没追平的，过一会儿再说：正在补同步时找不到不说明没有。
func (s *Service) settleLater(rr *recoveredRun, runID string, d time.Duration) {
	stop := s.cfg.AfterFunc(d, func() {
		if ok, err := s.th.EntriesCurrent(context.Background(), rr.threadID); err == nil && !ok {
			s.mu.Lock()
			waiting := s.recovered[runID] == rr
			s.mu.Unlock()
			if waiting {
				s.settleLater(rr, runID, recoverRetryDelay)
			}
			return
		}
		s.enqueue(event{kind: evSettleTimeout, runID: runID})
	})
	s.mu.Lock()
	rr.stop = stop
	s.mu.Unlock()
}

func (s *Service) dropOpen(threadID, runID string) {
	s.mu.Lock()
	s.dropOpenLocked(threadID, runID)
	s.mu.Unlock()
}

// addOpenLocked 把运行记为线程上未结束的运行（按登记顺序）。调用方持有 mu。
func (s *Service) addOpenLocked(threadID, runID string) {
	if !slices.Contains(s.open[threadID], runID) {
		s.open[threadID] = append(s.open[threadID], runID)
	}
}

// dropOpenLocked 只移除线程上的这一个运行（同线程其它未结束的运行不受影响）。调用方持有 mu。
func (s *Service) dropOpenLocked(threadID, runID string) {
	runs := slices.DeleteFunc(s.open[threadID], func(id string) bool { return id == runID })
	if len(runs) == 0 {
		delete(s.open, threadID)
	} else {
		s.open[threadID] = runs
	}
}

// openRuns 返回线程上未结束运行的快照（按登记顺序）。
func (s *Service) openRuns(threadID string) []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.open[threadID])
}

// forgetRun 丢掉一次运行的标签与恢复登记（并撤掉其兜底超时）。
func (s *Service) forgetRun(runID string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.tagged, runID)
	if rr := s.recovered[runID]; rr != nil {
		if rr.stop != nil {
			rr.stop()
		}
		delete(s.recovered, runID)
	}
}

func (s *Service) setRunStatus(ctx context.Context, scheduleID, runID, status string) {
	if err := s.st.Q.SetScheduleRunStatus(ctx, db.SetScheduleRunStatusParams{ID: runID, Status: status}); err != nil {
		slog.Warn("schedule: 更新运行状态失败", "run", runID, "err", err)
	}
	s.notifyChanged(scheduleID)
}

// markDelivered 记运行已下发（running + delivered_at）。
func (s *Service) markDelivered(ctx context.Context, scheduleID, runID string) {
	nowMs := s.cfg.Now().UnixMilli()
	if err := s.st.Q.SetScheduleRunStatus(ctx, db.SetScheduleRunStatusParams{ID: runID, Status: runRunning, DeliveredAt: &nowMs}); err != nil {
		slog.Warn("schedule: 更新运行状态失败", "run", runID, "err", err)
	}
	s.notifyChanged(scheduleID)
}

// finishRun 结束一次运行（错误文本截到 maxRunError），并丢掉它在内存里的标签与恢复登记。
func (s *Service) finishRun(ctx context.Context, scheduleID, runID, status, reason string) {
	s.forgetRun(runID)
	nowMs := s.cfg.Now().UnixMilli()
	if err := s.st.Q.SetScheduleRunStatus(ctx, db.SetScheduleRunStatusParams{
		ID: runID, Status: status, FinishedAt: &nowMs, Error: optStr(truncate(reason, maxRunError)),
	}); err != nil {
		slog.Warn("schedule: 更新运行状态失败", "run", runID, "err", err)
	}
	s.notifyChanged(scheduleID)
}

// countFailure 计一次失败；达到 MaxFailures 且仍启用时自动暂停并通知。
func (s *Service) countFailure(ctx context.Context, scheduleID string) {
	sc, err := s.st.Q.GetSchedule(ctx, scheduleID)
	if err != nil {
		return
	}
	if s.missing(ctx, sc) {
		return // 不是任务本身的失败：之后的触发由 decide 拦下并通知
	}
	failures := sc.Failures + 1
	if failures < int64(s.cfg.MaxFailures) || !sc.Enabled {
		if err := s.st.Q.SetScheduleFailures(ctx, db.SetScheduleFailuresParams{ID: scheduleID, Failures: failures}); err != nil {
			slog.Warn("schedule: 记录失败次数失败", "schedule", scheduleID, "err", err)
		}
		return
	}
	if err := s.st.Q.SetScheduleEnabled(ctx, db.SetScheduleEnabledParams{
		ID: scheduleID, Enabled: false, PausedReason: new(pausedFailures), Failures: failures, UpdatedAt: s.cfg.Now().UnixMilli(),
	}); err != nil {
		slog.Warn("schedule: 自动暂停失败", "schedule", scheduleID, "err", err)
		return
	}
	slog.Info("schedule: 连续失败后自动暂停", "schedule", scheduleID, "failures", failures)
	threadID := deref(sc.ThreadID)
	title := ""
	if threadID == "" {
		title = s.noticeTitle(ctx, sc.Name)
	}
	s.post(ctx, threadID, title, s.st.OwnerText(ctx,
		fmt.Sprintf("定时「%s」连续失败 %d 次，已暂停", cmp.Or(sc.Name, unnamedZH), failures),
		fmt.Sprintf("Schedule %q was paused after %d consecutive failures", displayName(sc.Name), failures)))
	s.changed(ctx, scheduleID, threadID)
}

// missing 报告定时所在线程的机器是否不见了。
func (s *Service) missing(ctx context.Context, sc db.Schedule) bool {
	if sc.ThreadID == nil {
		return false
	}
	t, err := s.st.Q.GetThread(ctx, *sc.ThreadID)
	if err != nil {
		return false
	}
	m, err := machineMissing(ctx, s.st.Q, t)
	if err != nil {
		slog.Warn("schedule: 读取环境状态失败", "schedule", sc.ID, "err", err)
	}
	return m != nil
}

func (s *Service) post(ctx context.Context, threadID, title, body string) {
	if s.n == nil {
		return
	}
	if err := s.n.Post(ctx, threadID, title, body); err != nil {
		slog.Warn("schedule: 发送通知失败", "thread", threadID, "err", err)
	}
}

// ---- 恢复 ----

// recover 在启动时核对未结束的运行：pending（重启前没等到应答 / 没建出线程）→ 线程内定时计划时刻在 requeueWithin
// 之内的重投一次（M40 D1，沿用原运行 id 与头行，runAnchor 照样认得出），其余 failed(interrupted)；
// 开始超过 24 小时 → failed(stale)；其余重新登记为恢复运行，终态按已入库的转录推断（补充契约 C1.6）。
func (s *Service) recover(ctx context.Context) {
	s.loopMu.Lock()
	defer s.loopMu.Unlock()
	s.restoreQuotaNotices(ctx)
	runs, err := s.st.Q.ListOpenScheduleRuns(ctx)
	if err != nil {
		slog.Warn("schedule: 读取未结束运行失败", "err", err)
		return
	}
	now := s.cfg.Now()
	for _, r := range runs {
		threadID := deref(r.ThreadID)
		switch {
		case r.Status == runPending && threadID != "" && s.requeue(ctx, r, now):
			continue
		case r.Status == runPending || threadID == "":
			s.finishRun(ctx, r.ScheduleID, r.ID, runFailed, "interrupted")
			continue
		case now.Sub(time.UnixMilli(r.StartedAt)) > staleAfter:
			s.finishRun(ctx, r.ScheduleID, r.ID, runFailed, "stale")
			continue
		}
		t, err := s.th.Get(ctx, threadID)
		if err != nil {
			s.finishRun(ctx, r.ScheduleID, r.ID, runFailed, "interrupted")
			continue
		}
		// 锚点（runAnchor）：头行以固定开头起始，且其中 `scheduled for` 的时刻按秒等于本运行的 ScheduledFor。
		// 不用名称（可改，旧消息仍是旧名字），也不依赖定时现在的时区（RFC3339 带偏移，解析出来就是绝对时刻）。
		// 上一个运行的消息迟到（例如它因 orb 失败被记 thread_error 时消息还压在控制面队列里，之后才下发）、
		// 在 since 之后先于本运行的消息出现时，它的 scheduled for 不同，不会被当作锚点。
		// since 取运行开始时刻：投递的应答（delivered_at）可能晚于 omp 写下该用户消息的时间戳，开始时刻一定不晚于它。
		// 同一线程可同时有多个未结束运行（主线的多条提醒）：每个各自登记、各自推断与兜底。
		// 只用于升级之前写出的投递：之后的按运行 id（= 投递标签）认。同一秒的两次运行头行相同，分不清时记 outcome_unknown。
		rr := &recoveredRun{scheduleID: r.ScheduleID, threadID: threadID, match: runAnchor(r.ScheduledFor), since: r.StartedAt}
		s.mu.Lock()
		s.addOpenLocked(threadID, r.ID)
		s.recovered[r.ID] = rr
		s.mu.Unlock()
		// 看不出 error 是哪个回合的：会话记录里有这次运行的结局就按它结算，否则按线程出错计（applyState）
		s.applyState(ctx, r, threadID, string(t.State), false)
	}
}

// requeue 重投一次重启前没投出的线程内运行（M40 D1）：计划时刻在 requeueWithin 之内、定义仍在且仍是线程内定时、
// 目标线程没有归档。头行的运行序号取定义现在的 run_count（运行之后没有再触发时就是原序号）。返回是否已接手。
// 调用方持有 loopMu。
func (s *Service) requeue(ctx context.Context, r db.ScheduleRun, now time.Time) bool {
	if now.Sub(time.UnixMilli(r.ScheduledFor)) > requeueWithin {
		return false
	}
	sc, err := s.st.Q.GetSchedule(ctx, r.ScheduleID)
	if err != nil || sc.Mode != ModeThread || deref(sc.ThreadID) != deref(r.ThreadID) {
		return false
	}
	t, err := s.st.Q.GetThread(ctx, deref(r.ThreadID))
	if err != nil || t.ArchivedAt != nil {
		return false
	}
	slog.Info("schedule: 重投重启前没投出的运行", "schedule", sc.ID, "run", r.ID)
	s.start(ctx, fireParams{sc: sc, runID: r.ID, run: sc.RunCount, scheduledFor: r.ScheduledFor, trigger: r.Trigger, missed: r.Missed, payload: deref(r.Payload)})
	return true
}

// ---- 文本 ----

// headerFixed 是投递正文头行里名称之前的固定开头；headerAt 引出头行里的计划触发时刻（RFC3339，精确到秒）。
const (
	headerFixed = "[Oryn scheduled run "
	headerAt    = " · scheduled for "
)

// runAnchor 返回认出某次运行所投递头行的匹配函数（补充契约 C1.6）：正文以 headerFixed 开头，首行最后一个
// headerAt 之后到下一个空格的文本按 RFC3339 解析，按秒等于 scheduledFor（头行只写到秒，手动触发的
// scheduledFor 可能带毫秒，所以比较 Unix 秒）。名称经 %q 包裹且在前面，LastIndex 只会落在真正的字段上。
func runAnchor(scheduledFor int64) func(string) bool {
	want := time.UnixMilli(scheduledFor).Unix()
	return func(text string) bool {
		if !strings.HasPrefix(text, headerFixed) {
			return false
		}
		line, _, _ := strings.Cut(text, "\n")
		i := strings.LastIndex(line, headerAt)
		if i < 0 {
			return false
		}
		at := line[i+len(headerAt):]
		if j := strings.IndexByte(at, ' '); j >= 0 {
			at = at[:j]
		}
		t, err := time.Parse(time.RFC3339, at)
		return err == nil && t.Unix() == want
	}
}

// header 是投递正文的首行；agent 定义的定时在右括号前加 ` · defined by an agent`（契约 C9.3）。
func header(fp fireParams, loc *time.Location) string {
	var b strings.Builder
	b.WriteString(headerFixed)
	fmt.Fprintf(&b, "%q #%d%s%s (%s)", displayName(fp.sc.Name), fp.run, headerAt,
		time.UnixMilli(fp.scheduledFor).In(loc).Format(time.RFC3339), fp.sc.Timezone)
	switch fp.trigger {
	case triggerCatchup:
		fmt.Fprintf(&b, " · late, %d missed runs coalesced", fp.missed)
	case triggerWebhook:
		b.WriteString(" · triggered by an inbound webhook")
	}
	if fp.sc.CreatedBy == createdByAgent {
		b.WriteString(" · defined by an agent")
	}
	b.WriteString("]")
	return b.String()
}

// expand 替换提示词里的占位符；其它花括号原样保留。
func expand(fp fireParams, now time.Time, loc *time.Location) string {
	last := ""
	if fp.sc.LastRunAt != nil {
		last = time.UnixMilli(*fp.sc.LastRunAt).In(loc).Format(time.RFC3339)
	}
	local := now.In(loc)
	return strings.NewReplacer(
		"{{now}}", local.Format(time.RFC3339),
		"{{date}}", local.Format("2006-01-02"),
		"{{scheduled_at}}", time.UnixMilli(fp.scheduledFor).In(loc).Format(time.RFC3339),
		"{{run_number}}", strconv.FormatInt(fp.run, 10),
		"{{last_run_at}}", last,
	).Replace(fp.sc.Prompt)
}

// unnamedZH 是中文通知里没起名字的定时的叫法。
const unnamedZH = "未命名"

// noticeTitle 是不属于线程的定时通知的标题。
func (s *Service) noticeTitle(ctx context.Context, name string) string {
	return s.st.OwnerText(ctx, fmt.Sprintf("定时「%s」", cmp.Or(name, unnamedZH)), fmt.Sprintf("Schedule %q", name))
}

func displayName(name string) string {
	if name == "" {
		return "untitled"
	}
	return name
}

func errText(err error) string {
	var te *threads.Error
	if errors.As(err, &te) {
		if te.Message == "" {
			return te.Code
		}
		return te.Code + ": " + te.Message
	}
	return err.Error()
}

func truncate(s string, n int) string {
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return string(r[:n])
}
