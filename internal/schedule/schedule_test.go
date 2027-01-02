package schedule

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/ids"
	"github.com/Lynricsy/Oryn/internal/store"
	"github.com/Lynricsy/Oryn/internal/store/db"
	"github.com/Lynricsy/Oryn/internal/threads"
)

// ---- 假时钟与手动定时器 ----

type fakeClock struct {
	mu  sync.Mutex
	now time.Time
}

func (c *fakeClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *fakeClock) Advance(d time.Duration) {
	c.mu.Lock()
	c.now = c.now.Add(d)
	c.mu.Unlock()
}

type fakeTimer struct {
	d              time.Duration
	f              func()
	stopped, fired bool
}

type fakeTimers struct {
	mu sync.Mutex
	ts []*fakeTimer
	// armed 非 nil 时每登记一个定时器就发送其时长（Run 循环的测试用它同步）。
	armed chan time.Duration
}

func (ft *fakeTimers) AfterFunc(d time.Duration, f func()) func() {
	ft.mu.Lock()
	defer ft.mu.Unlock()
	t := &fakeTimer{d: d, f: f}
	ft.ts = append(ft.ts, t)
	if ft.armed != nil {
		ft.armed <- d
	}
	return func() {
		ft.mu.Lock()
		t.stopped = true
		ft.mu.Unlock()
	}
}

// Fire 触发全部时长为 d、未停止的定时器，返回个数。
func (ft *fakeTimers) Fire(d time.Duration) int {
	ft.mu.Lock()
	var due []*fakeTimer
	for _, t := range ft.ts {
		if !t.stopped && !t.fired && t.d == d {
			t.fired = true
			due = append(due, t)
		}
	}
	ft.mu.Unlock()
	for _, t := range due {
		t.f()
	}
	return len(due)
}

// Active 返回未停止、未触发定时器的时长。
func (ft *fakeTimers) Active() []time.Duration {
	ft.mu.Lock()
	defer ft.mu.Unlock()
	var out []time.Duration
	for _, t := range ft.ts {
		if !t.stopped && !t.fired {
			out = append(out, t.d)
		}
	}
	return out
}

// ---- 假线程服务、orb 服务与通知 ----

type deliverCall struct {
	threadID  string
	text      string
	tag       string
	ownerRefs bool
	ack       func(error)
	canceled  bool
}

type recoverCall struct {
	threadID string
	since    int64
	// anchor 是被选作锚点的用户消息正文（没有锚点时为空）。
	anchor string
}

// fakeTurn 是假转录里的一条用户消息及其回合终态（ev 为 nil = 回合的条目还没入库）。
type fakeTurn struct {
	text string
	ts   int64
	ev   *threads.TurnEvent
}

type fakeThreads struct {
	behind atomic.Bool
	st     *store.Store
	// now 给投递写入假转录的时间戳（nil = 0）。
	now func() time.Time

	mu         sync.Mutex
	delivers   []*deliverCall
	deliverErr error
	cancelOK   bool
	creates    []threads.CreateParams
	createErr  error
	orbFor     func(n int) *string // 第 n 个（从 1 起）建出的线程挂的 orb
	archived   []string
	published  []string
	// delivered 非 nil 时每次成功投递发送线程 id。
	delivered chan string
	// transcript 是各线程的假转录（按转录顺序）；每次成功投递追加一条。
	transcript map[string][]*fakeTurn
	// orphan 是没有任何投递的线程（直接插库的运行）的推断终态：不检查锚点。
	orphan   map[string]threads.TurnEvent
	recovers []recoverCall
}

// EntriesCurrent 报告假转录追平了没有。
func (f *fakeThreads) EntriesCurrent(context.Context, string) (bool, error) {
	return !f.behind.Load(), nil
}

// RecoveredOutcomeMatch 按 threads 的规则在假转录上找锚点：ts >= since、match(正文) 为真的第一条用户消息。
func (f *fakeThreads) RecoveredOutcomeMatch(_ context.Context, threadID, _ string, match func(string) bool, since int64) (threads.TurnEvent, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	turns := f.transcript[threadID]
	if len(turns) == 0 {
		f.recovers = append(f.recovers, recoverCall{threadID: threadID, since: since})
		ev, ok := f.orphan[threadID]
		return ev, ok, nil
	}
	for _, t := range turns {
		if t.ts >= since && match(t.text) {
			f.recovers = append(f.recovers, recoverCall{threadID: threadID, since: since, anchor: t.text})
			if t.ev == nil {
				return threads.TurnEvent{}, false, nil
			}
			return *t.ev, true, nil
		}
	}
	f.recovers = append(f.recovers, recoverCall{threadID: threadID, since: since})
	return threads.TurnEvent{}, false, nil
}

// setOutcome 设置（ev 为 nil 时清除）线程上最近一次投递那一回合的终态，模拟对应条目已入库；
// 线程上没有投递时设置不检查锚点的终态。
func (f *fakeThreads) setOutcome(threadID string, ev *threads.TurnEvent) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if turns := f.transcript[threadID]; len(turns) > 0 {
		last := turns[len(turns)-1]
		last.ev = nil
		if ev != nil {
			last.ev = new(*ev)
		}
		return
	}
	if f.orphan == nil {
		f.orphan = map[string]threads.TurnEvent{}
	}
	if ev == nil {
		delete(f.orphan, threadID)
		return
	}
	f.orphan[threadID] = *ev
}

// turns 返回线程的假转录（可就地改动，用来模拟消息迟到）。
func (f *fakeThreads) turns(threadID string) []*fakeTurn {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.transcript[threadID]
}

func (f *fakeThreads) Recovers() []recoverCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]recoverCall(nil), f.recovers...)
}

func (f *fakeThreads) Get(ctx context.Context, id string) (apigen.Thread, error) {
	row, err := f.st.Q.GetThread(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return apigen.Thread{}, threads.ErrNotFound
	}
	if err != nil {
		return apigen.Thread{}, err
	}
	return apigen.Thread{ID: row.ID, Title: row.Title, State: apigen.ThreadState(row.State), ArchivedAt: row.ArchivedAt}, nil
}

func (f *fakeThreads) Deliver(_ context.Context, threadID string, m threads.AutoMessage, ack func(error)) (func() bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.deliverErr != nil {
		return nil, f.deliverErr
	}
	c := &deliverCall{threadID: threadID, text: m.Text, tag: m.Tag, ownerRefs: m.OwnerRefs, ack: ack}
	f.delivers = append(f.delivers, c)
	var ts int64
	if f.now != nil {
		ts = f.now().UnixMilli()
	}
	if f.transcript == nil {
		f.transcript = map[string][]*fakeTurn{}
	}
	f.transcript[threadID] = append(f.transcript[threadID], &fakeTurn{text: m.Text, ts: ts})
	if f.delivered != nil {
		f.delivered <- threadID
	}
	return func() bool {
		f.mu.Lock()
		defer f.mu.Unlock()
		c.canceled = true
		return f.cancelOK
	}, nil
}

func (f *fakeThreads) Publish(_ context.Context, threadID string) {
	f.mu.Lock()
	f.published = append(f.published, threadID)
	f.mu.Unlock()
}

func (f *fakeThreads) Create(ctx context.Context, p threads.CreateParams) (apigen.Thread, error) {
	f.mu.Lock()
	err := f.createErr
	f.creates = append(f.creates, p)
	n := len(f.creates)
	orbFor := f.orbFor
	f.mu.Unlock()
	if err != nil {
		return apigen.Thread{}, err
	}
	id := ids.Thread()
	var orb *string
	if orbFor != nil {
		orb = orbFor(n)
	}
	now := int64(1_000 + n) // 按创建顺序递增，ListScheduleThreads 依此排序
	if err := f.st.Q.CreateThread(ctx, db.CreateThreadParams{
		Kind: "work", ID: id, Title: p.Title, TitleSource: "user", State: string(apigen.ThreadStateProvisioning),
		SessionDir: "~/.oryn/threads/" + id, CreatedAt: now, UpdatedAt: now, OrbID: orb,
		ProjectID: optStr(p.ProjectID), ScheduleID: optStr(p.ScheduleID), ScheduleRun: &p.ScheduleRun,
	}); err != nil {
		return apigen.Thread{}, err
	}
	return apigen.Thread{ID: id, Title: p.Title, State: apigen.ThreadStateProvisioning}, nil
}

func (f *fakeThreads) Archive(ctx context.Context, id string) error {
	f.mu.Lock()
	f.archived = append(f.archived, id)
	f.mu.Unlock()
	_, err := f.st.DB.ExecContext(ctx, `UPDATE threads SET archived_at = 1 WHERE id = ?`, id)
	return err
}

func (f *fakeThreads) Delivers() []*deliverCall {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]*deliverCall(nil), f.delivers...)
}

func (f *fakeThreads) Creates() []threads.CreateParams {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]threads.CreateParams(nil), f.creates...)
}

// fakeOrbs 按真实规则回收：除 except 外还有线程（含已归档的）引用时不删。
type fakeOrbs struct {
	st      *store.Store
	mu      sync.Mutex
	deleted []string
}

func (o *fakeOrbs) DeleteUnused(ctx context.Context, orbID, except string) (bool, error) {
	n, err := o.st.Q.CountOtherThreadsByOrb(ctx, db.CountOtherThreadsByOrbParams{OrbID: orbID, ExceptID: except})
	if err != nil || n > 0 {
		return false, err
	}
	o.mu.Lock()
	o.deleted = append(o.deleted, orbID)
	o.mu.Unlock()
	return true, nil
}

type post struct{ threadID, title, body string }

type fakeNotifier struct {
	mu    sync.Mutex
	posts []post
}

func (n *fakeNotifier) Post(_ context.Context, threadID, title, body string) error {
	n.mu.Lock()
	n.posts = append(n.posts, post{threadID, title, body})
	n.mu.Unlock()
	return nil
}

func (n *fakeNotifier) Posts() []post {
	n.mu.Lock()
	defer n.mu.Unlock()
	return append([]post(nil), n.posts...)
}

// ---- 夹具 ----

const deliverTimeout = 7 * time.Minute

type fixture struct {
	t      *testing.T
	ctx    context.Context
	st     *store.Store
	clock  *fakeClock
	timers *fakeTimers
	th     *fakeThreads
	orbs   *fakeOrbs
	n      *fakeNotifier
	s      *Service

	// changes 记录 Config.Changed 的调用（定时 id）。
	chMu    sync.Mutex
	changes []string
	// concurrent 为真时不在 Changed 里检查 mu（Run 循环另有 goroutine 短暂持 mu，检查会误报）。
	concurrent bool
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	ctx := context.Background()
	st, err := store.Open(ctx, t.TempDir())
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })
	f := &fixture{t: t, ctx: ctx, st: st, clock: &fakeClock{now: time.Date(2026, 11, 14, 9, 0, 0, 0, time.UTC)},
		timers: &fakeTimers{}, th: &fakeThreads{st: st}, orbs: &fakeOrbs{st: st}, n: &fakeNotifier{}}
	f.th.now = f.clock.Now
	f.s = f.newService()
	return f
}

// newService 在同一个库上新建调度器（模拟控制面重启）。
func (f *fixture) newService() *Service {
	var s *Service
	s = New(Config{Now: f.clock.Now, AfterFunc: f.timers.AfterFunc, DeliverTimeout: deliverTimeout, Changed: func(id string) {
		// 契约 C7.2：调用时不持 mu（单 goroutine 的测试里 TryLock 失败只可能是调用方自己持着）
		if !f.concurrent {
			if s.mu.TryLock() {
				s.mu.Unlock()
			} else {
				f.t.Errorf("Changed(%s) 在持有 mu 时调用", id)
			}
		}
		f.chMu.Lock()
		f.changes = append(f.changes, id)
		f.chMu.Unlock()
	}}, f.st, f.th, f.orbs, f.n)
	return s
}

// takeChanges 返回并清空已记录的 Changed 调用。
func (f *fixture) takeChanges() []string {
	f.chMu.Lock()
	defer f.chMu.Unlock()
	out := f.changes
	f.changes = nil
	return out
}

func (f *fixture) thread() string {
	f.t.Helper()
	id := ids.Thread()
	require.NoError(f.t, f.st.Q.CreateThread(f.ctx, db.CreateThreadParams{Kind: "work", ID: id, Title: "work " + id[len(id)-4:],
		TitleSource: "user", State: string(apigen.ThreadStateIdle), SessionDir: "~/.oryn/threads/" + id, CreatedAt: 1, UpdatedAt: 1}))
	return id
}

func (f *fixture) project(name string) string {
	f.t.Helper()
	id := ids.New("prj")
	require.NoError(f.t, f.st.Q.CreateProject(f.ctx, db.CreateProjectParams{ID: id, Name: name, CreatedAt: 1, UpdatedAt: 1}))
	return id
}

func (f *fixture) orb() string {
	f.t.Helper()
	if _, err := f.st.DB.ExecContext(f.ctx, `INSERT OR IGNORE INTO providers (id, name, token_hash, created_at) VALUES ('prov_t', 'local', 'h', 1)`); err != nil {
		f.t.Fatal(err)
	}
	id := "orb-" + ids.New("x")[2:]
	_, err := f.st.DB.ExecContext(f.ctx, `INSERT INTO orbs (id, provider_id, type, cpus, memory_mb, image, state, state_changed_at, token_hash, created_at)
		VALUES (?, 'prov_t', 'small', 1, 1024, 'img', 'ready', 1, ?, 1)`, id, id)
	require.NoError(f.t, err)
	return id
}

func (f *fixture) exec(q string, args ...any) {
	f.t.Helper()
	_, err := f.st.DB.ExecContext(f.ctx, q, args...)
	require.NoError(f.t, err)
}

// state 写入线程状态并发出状态事件（不是只因 prompt 报错），然后处理事件。
func (f *fixture) state(threadID string, state apigen.ThreadState) {
	f.t.Helper()
	f.stateEv(threadID, state, false)
}

// stateEv 写入线程状态并发出带 PromptError 的状态事件，然后处理事件。
func (f *fixture) stateEv(threadID string, state apigen.ThreadState, promptError bool) {
	f.t.Helper()
	f.exec(`UPDATE threads SET state = ? WHERE id = ?`, string(state), threadID)
	f.s.StateChanged(threads.StateEvent{ThreadID: threadID, State: string(state), PromptError: promptError})
	f.process()
}

// turn 发出带标签投递的终态（TurnEnded）并处理事件。
func (f *fixture) turn(threadID, tag, status, errText string) {
	f.t.Helper()
	f.s.TurnEnded(threads.TurnEvent{ThreadID: threadID, Tag: tag, Status: status, Error: errText})
	f.process()
}

// done 以 completed 结束第 i 次投递的回合。
func (f *fixture) done(i int) {
	f.t.Helper()
	ds := f.th.Delivers()
	require.Greater(f.t, len(ds), i)
	f.turn(ds[i].threadID, ds[i].tag, threads.TurnCompleted, "")
}

// run 读运行记录。
func (f *fixture) run(id string) db.ScheduleRun {
	f.t.Helper()
	r, err := f.st.Q.GetScheduleRun(f.ctx, id)
	require.NoError(f.t, err)
	return r
}

func (f *fixture) process() {
	f.s.loopMu.Lock()
	f.s.processEvents(f.ctx)
	f.s.loopMu.Unlock()
}

// ack 应答第 i 次投递并处理事件。
func (f *fixture) ack(i int, err error) {
	f.t.Helper()
	ds := f.th.Delivers()
	require.Greater(f.t, len(ds), i)
	ds[i].ack(err)
	f.process()
}

func (f *fixture) advanceTick(d time.Duration) {
	f.clock.Advance(d)
	f.s.Tick(f.ctx)
}

func (f *fixture) sched(id string) db.Schedule {
	f.t.Helper()
	s, err := f.st.Q.GetSchedule(f.ctx, id)
	require.NoError(f.t, err)
	return s
}

func (f *fixture) runs(id string) []db.ScheduleRun {
	f.t.Helper()
	rs, err := f.st.Q.ListScheduleRuns(f.ctx, db.ListScheduleRunsParams{ScheduleID: id, Limit: 1000})
	require.NoError(f.t, err)
	return rs
}

func (f *fixture) putThread(threadID string, in Input) apigen.Schedule {
	f.t.Helper()
	s, err := f.s.PutForThread(f.ctx, threadID, in, "user")
	require.NoError(f.t, err)
	return s
}

func (f *fixture) putNew(in Input) apigen.Schedule {
	f.t.Helper()
	in.Mode = ModeNewThread
	s, err := f.s.Put(f.ctx, "", in, "user")
	require.NoError(f.t, err)
	return s
}

func requireCode(t *testing.T, err error, code string) {
	t.Helper()
	var se *Error
	require.ErrorAs(t, err, &se, "err = %v", err)
	assert.Equal(t, code, se.Code)
}

func ms(t time.Time) int64 { return t.UnixMilli() }

// ---- 线程内定时 ----

func TestOnceDeliversOnceThenDone(t *testing.T) {
	f := newFixture(t)
	th := f.thread()
	at := f.clock.Now().Add(time.Minute).UnixMilli()
	s := f.putThread(th, Input{Name: "daily", Kind: KindOnce, At: &at, Prompt: "run #{{run_number}} at {{scheduled_at}} {x}", Timezone: "Asia/Shanghai"})
	assert.Equal(t, at, *s.NextRunAt)
	assert.Equal(t, []time.Duration{time.Minute}, f.timers.Active(), "按 next_run_at 上定时器")

	f.advanceTick(30 * time.Second)
	assert.Empty(t, f.th.Delivers(), "未到点")
	f.advanceTick(30 * time.Second)
	ds := f.th.Delivers()
	require.Len(t, ds, 1)
	assert.Equal(t, th, ds[0].threadID)
	assert.Equal(t, "[Oryn scheduled run \"daily\" #1 · scheduled for 2026-11-14T17:01:00+08:00 (Asia/Shanghai)]\nrun #1 at 2026-11-14T17:01:00+08:00 {x}", ds[0].text)

	sc := f.sched(s.ID)
	assert.False(t, sc.Enabled)
	assert.Equal(t, "done", *sc.PausedReason)
	assert.Nil(t, sc.NextRunAt)
	assert.EqualValues(t, 1, sc.RunCount)
	rs := f.runs(s.ID)
	require.Len(t, rs, 1)
	assert.Equal(t, runPending, rs[0].Status)
	assert.Equal(t, triggerSchedule, rs[0].Trigger)
	assert.Contains(t, f.timers.Active(), deliverTimeout, "等应答的超时")

	f.ack(0, nil)
	assert.Equal(t, runRunning, f.runs(s.ID)[0].Status)
	assert.NotNil(t, f.runs(s.ID)[0].DeliveredAt)
	assert.NotContains(t, f.timers.Active(), deliverTimeout, "应答后撤掉超时")
	assert.Equal(t, rs[0].ID, ds[0].tag, "以运行 id 为标签投递")
	f.state(th, apigen.ThreadStateWorking)
	f.state(th, apigen.ThreadStateIdle)
	assert.Equal(t, runRunning, f.runs(s.ID)[0].Status, "idle 只是候选：等回合终态")
	f.done(0)
	r := f.runs(s.ID)[0]
	assert.Equal(t, runCompleted, r.Status)
	assert.NotNil(t, r.FinishedAt)

	f.advanceTick(time.Hour)
	assert.Len(t, f.th.Delivers(), 1, "一次性只投递一次")
	assert.Contains(t, f.th.published, th)
}

func TestCronAdvancesAndEndsAt(t *testing.T) {
	f := newFixture(t)
	th := f.thread()
	ends := f.clock.Now().Add(25 * time.Minute).UnixMilli()
	s := f.putThread(th, Input{Kind: KindEvery, Every: "10m", Prompt: "p {{date}} [{{last_run_at}}]", EndsAt: &ends})
	start := f.clock.Now()
	assert.Equal(t, ms(start.Add(10*time.Minute)), *s.NextRunAt)

	f.advanceTick(10 * time.Minute)
	require.Len(t, f.th.Delivers(), 1)
	assert.Contains(t, f.th.Delivers()[0].text, "\np 2026-11-14 []", "首次没有上次运行")
	assert.Equal(t, ms(start.Add(20*time.Minute)), *f.sched(s.ID).NextRunAt)
	f.ack(0, nil)
	f.state(th, apigen.ThreadStateIdle)
	f.done(0)

	f.advanceTick(10 * time.Minute)
	require.Len(t, f.th.Delivers(), 2)
	assert.Contains(t, f.th.Delivers()[1].text, "[2026-11-14T09:10:00Z]")
	sc := f.sched(s.ID)
	assert.Nil(t, sc.NextRunAt, "下一次越过截止时间")
	assert.False(t, sc.Enabled)
	assert.Equal(t, "done", *sc.PausedReason)
}

func TestMissedRunsCoalesced(t *testing.T) {
	f := newFixture(t)
	th := f.thread()
	s := f.putThread(th, Input{Name: "m", Kind: KindCron, Cron: "* * * * *", Prompt: "p"})
	f.advanceTick(5*time.Minute + 30*time.Second)
	ds := f.th.Delivers()
	require.Len(t, ds, 1, "只补一次")
	assert.Contains(t, ds[0].text, "· late, 4 missed runs coalesced]")
	r := f.runs(s.ID)[0]
	assert.Equal(t, triggerCatchup, r.Trigger)
	assert.EqualValues(t, 4, r.Missed)
	assert.Equal(t, ms(time.Date(2026, 11, 14, 9, 1, 0, 0, time.UTC)), r.ScheduledFor)
	assert.Greater(t, *f.sched(s.ID).NextRunAt, ms(f.clock.Now()))
}

func TestRestartCatchesUpOnce(t *testing.T) {
	f := newFixture(t)
	th := f.thread()
	s := f.putThread(th, Input{Kind: KindEvery, Every: "1h", Prompt: "p"})
	// 控制面停了 5 小时
	f.clock.Advance(5*time.Hour + time.Minute)
	f.s = f.newService()
	f.s.recover(f.ctx)
	f.s.Tick(f.ctx)
	require.Len(t, f.th.Delivers(), 1)
	r := f.runs(s.ID)[0]
	assert.Equal(t, triggerCatchup, r.Trigger)
	assert.EqualValues(t, 4, r.Missed)
	assert.Equal(t, ms(f.clock.Now().Add(time.Hour)), *f.sched(s.ID).NextRunAt, "every 取 now + d")
}

func TestThreadOverlapSkips(t *testing.T) {
	for _, st := range []apigen.ThreadState{apigen.ThreadStateWorking, apigen.ThreadStateAwaitingInput} {
		t.Run(string(st), func(t *testing.T) {
			f := newFixture(t)
			th := f.thread()
			s := f.putThread(th, Input{Kind: KindEvery, Every: "1m", Prompt: "p"})
			f.advanceTick(time.Minute)
			f.ack(0, nil)
			f.state(th, apigen.ThreadStateWorking)
			if st == apigen.ThreadStateAwaitingInput {
				f.state(th, st)
				assert.Equal(t, runNeedsInput, f.runs(s.ID)[0].Status)
			}
			f.advanceTick(time.Minute)
			assert.Len(t, f.th.Delivers(), 1, "上次未结束：不投递")
			rs := f.runs(s.ID)
			require.Len(t, rs, 2)
			assert.Equal(t, runSkipped, rs[0].Status)
			assert.Equal(t, "overlap", *rs[0].Error)
			assert.EqualValues(t, 0, f.sched(s.ID).Failures, "跳过不计失败")

			_, err := f.s.RunNow(f.ctx, s.ID)
			requireCode(t, err, CodeScheduleBusy)

			f.state(th, apigen.ThreadStateWorking)
			f.state(th, apigen.ThreadStateIdle)
			f.done(0)
			assert.Equal(t, runCompleted, f.runs(s.ID)[1].Status)
			f.advanceTick(time.Minute)
			assert.Len(t, f.th.Delivers(), 2)
		})
	}
}

func TestBrokenArchivePausesSchedule(t *testing.T) {
	for _, tc := range []struct {
		lang, name string
		once       bool
		body       string
	}{
		{"zh-CN", "每日巡检", false, "定时「每日巡检」没有送达：工作区的存档坏了，恢复不了。这条定时已暂停。"},
		{"en", "Daily check", false, `Schedule "Daily check" was not delivered because the workspace archive is damaged and cannot be restored. The schedule has been paused.`},
		{"zh-CN", "巡检", true, "定时「巡检」没有送达：工作区的存档坏了，恢复不了。"},
		{"en", "Check", true, `Schedule "Check" was not delivered because the workspace archive is damaged and cannot be restored.`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t)
			require.NoError(t, f.st.Q.CreateOwner(f.ctx, db.CreateOwnerParams{DisplayName: "o", UserHandle: []byte("h"), CreatedAt: 1}))
			_, err := f.st.Q.SetOwnerLanguage(f.ctx, tc.lang)
			require.NoError(t, err)
			in := Input{Name: tc.name, Kind: KindEvery, Every: "1m", Prompt: "p"}
			wantReason := pausedFailures
			if tc.once {
				in.Kind, in.Every, in.At = KindOnce, "", new(f.clock.Now().Add(time.Minute).UnixMilli())
				wantReason = pausedDone
			}
			th := f.thread()
			s := f.putThread(th, in)
			f.th.deliverErr = &threads.Error{Code: "workspace_archive_corrupt", Message: "cannot restore; do not retry"}
			f.advanceTick(time.Minute)
			f.advanceTick(time.Minute)
			runs := f.runs(s.ID)
			require.Len(t, runs, 1)
			require.Equal(t, runFailed, runs[0].Status)
			assert.Equal(t, new("workspace_archive_corrupt"), runs[0].Error)
			sc := f.sched(s.ID)
			assert.False(t, sc.Enabled)
			assert.EqualValues(t, 1, sc.Failures)
			assert.Equal(t, &wantReason, sc.PausedReason)
			assert.Equal(t, []post{{threadID: th, body: tc.body}}, f.n.Posts())
		})
	}
}

func TestFailuresAutoPauseAndNotify(t *testing.T) {
	f := newFixture(t)
	th := f.thread()
	s := f.putThread(th, Input{Name: "nightly", Kind: KindEvery, Every: "1m", Prompt: "p"})

	// 1：同步投递失败
	f.th.deliverErr = &threads.Error{Code: "queue_full", Message: "queue is full"}
	f.advanceTick(time.Minute)
	f.th.deliverErr = nil
	assert.Equal(t, runFailed, f.runs(s.ID)[0].Status)
	assert.Equal(t, "queue_full: queue is full", *f.runs(s.ID)[0].Error)
	// 2：应答出错
	f.advanceTick(time.Minute)
	f.ack(0, errors.New("rejected"))
	assert.Equal(t, runFailed, f.runs(s.ID)[0].Status)
	assert.EqualValues(t, 2, f.sched(s.ID).Failures)
	// 3：线程进入 error（M5 已有通知，不再 Post）
	f.advanceTick(time.Minute)
	f.ack(1, nil)
	f.state(th, apigen.ThreadStateWorking)
	f.state(th, apigen.ThreadStateError)
	assert.Equal(t, "thread_error", *f.runs(s.ID)[0].Error)

	sc := f.sched(s.ID)
	assert.False(t, sc.Enabled)
	assert.Equal(t, "failures", *sc.PausedReason)
	assert.EqualValues(t, 3, sc.Failures)
	assert.Equal(t, []post{
		{th, "", `定时「nightly」这次没送达：queue_full: queue is full`},
		{th, "", `定时「nightly」这次没送达：rejected`},
		{th, "", `定时「nightly」连续失败 3 次，已暂停`},
	}, f.n.Posts())

	f.advanceTick(time.Hour)
	assert.Len(t, f.th.Delivers(), 2, "暂停后不再触发")
	// 恢复：清零失败、不补跑
	got, err := f.s.SetEnabled(f.ctx, s.ID, true)
	require.NoError(t, err)
	assert.Equal(t, 0, got.Failures)
	assert.Equal(t, ms(f.clock.Now().Add(time.Minute)), *got.NextRunAt)
	assert.Len(t, f.th.Delivers(), 2)
}

func TestCompletionResetsFailures(t *testing.T) {
	f := newFixture(t)
	th := f.thread()
	s := f.putThread(th, Input{Kind: KindEvery, Every: "1m", Prompt: "p"})
	f.advanceTick(time.Minute)
	f.ack(0, errors.New("x"))
	assert.EqualValues(t, 1, f.sched(s.ID).Failures)
	f.advanceTick(time.Minute)
	f.ack(1, nil)
	f.state(th, apigen.ThreadStateIdle)
	f.done(1)
	assert.EqualValues(t, 0, f.sched(s.ID).Failures)
}

func TestDeliverTimeout(t *testing.T) {
	f := newFixture(t)
	th := f.thread()
	s := f.putThread(th, Input{Kind: KindEvery, Every: "1h", Prompt: "p"})

	// 已下发（cancel 返回 false）：继续等应答
	f.advanceTick(time.Hour)
	require.Equal(t, 1, f.timers.Fire(deliverTimeout))
	f.process()
	assert.True(t, f.th.Delivers()[0].canceled)
	assert.Equal(t, runPending, f.runs(s.ID)[0].Status)
	f.ack(0, nil)
	assert.Equal(t, runRunning, f.runs(s.ID)[0].Status)
	f.state(th, apigen.ThreadStateIdle)
	f.done(0)

	// 仍在排队：撤回并记 deliver_timeout
	f.th.cancelOK = true
	f.advanceTick(time.Hour)
	require.Equal(t, 1, f.timers.Fire(deliverTimeout))
	f.process()
	r := f.runs(s.ID)[0]
	assert.Equal(t, runFailed, r.Status)
	assert.Equal(t, "deliver_timeout", *r.Error)
	assert.Len(t, f.n.Posts(), 1)
	f.ack(1, nil) // 撤回之后迟到的应答被忽略
	assert.Equal(t, runFailed, f.runs(s.ID)[0].Status)
}

func TestArchivedThreadPauses(t *testing.T) {
	f := newFixture(t)
	th := f.thread()
	s := f.putThread(th, Input{Kind: KindEvery, Every: "1m", Prompt: "p"})
	f.exec(`UPDATE threads SET archived_at = 1 WHERE id = ?`, th)
	f.advanceTick(time.Minute)
	assert.Empty(t, f.th.Delivers())
	r := f.runs(s.ID)[0]
	assert.Equal(t, runSkipped, r.Status)
	assert.Equal(t, "thread_archived", *r.Error)
	sc := f.sched(s.ID)
	assert.False(t, sc.Enabled)
	assert.Equal(t, "archived", *sc.PausedReason)

	_, err := f.s.PutForThread(f.ctx, th, Input{Kind: KindEvery, Every: "1m", Prompt: "p"}, "user")
	requireCode(t, err, CodeThreadArchived)
	_, err = f.s.SetEnabled(f.ctx, s.ID, true)
	requireCode(t, err, CodeThreadArchived)

	// 删除线程：定时与运行记录级联消失
	f.exec(`DELETE FROM threads WHERE id = ?`, th)
	_, err = f.s.Get(f.ctx, s.ID)
	requireCode(t, err, CodeScheduleNotFound)
	assert.Empty(t, f.runs(s.ID))
}

// 替换定时时 created_by 记最后一次定义它的一方：用户建、agent 替换后为 agent，用户再改回为 user。
func TestReplaceUpdatesCreatedBy(t *testing.T) {
	f := newFixture(t)
	th := f.thread()
	s, err := f.s.PutForThread(f.ctx, th, Input{Kind: KindEvery, Every: "1h", Prompt: "p"}, "user")
	require.NoError(t, err)
	assert.Equal(t, apigen.ScheduleCreatedByUser, s.CreatedBy)

	s2, err := f.s.PutForThread(f.ctx, th, Input{Kind: KindEvery, Every: "2h", Prompt: "q"}, "agent")
	require.NoError(t, err)
	assert.Equal(t, s.ID, s2.ID)
	assert.Equal(t, apigen.ScheduleCreatedByAgent, s2.CreatedBy)

	s3, err := f.s.Put(f.ctx, s.ID, Input{Kind: KindEvery, Every: "3h", Prompt: "r"}, "user")
	require.NoError(t, err)
	assert.Equal(t, apigen.ScheduleCreatedByUser, s3.CreatedBy)
}

// M55：agent 声明的「助手自行设定」在主人改过之后清零（主人在界面里改过就算主人的）；agent 不带声明的改写沿用现值。
func TestSelfInitiatedClearedByOwnerEdit(t *testing.T) {
	f := newFixture(t)
	th := f.thread()
	s, err := f.s.PutForThread(f.ctx, th, Input{Kind: KindEvery, Every: "1h", Prompt: "p", SelfInitiated: new(true)}, "agent")
	require.NoError(t, err)
	require.NotNil(t, s.SelfInitiated)
	s, err = f.s.Put(f.ctx, s.ID, Input{Kind: KindEvery, Every: "2h", Prompt: "q"}, "agent")
	require.NoError(t, err)
	assert.NotNil(t, s.SelfInitiated, "agent 改写不带声明时沿用")
	s, err = f.s.Put(f.ctx, s.ID, Input{Kind: KindEvery, Every: "3h", Prompt: "r"}, "user")
	require.NoError(t, err)
	assert.Nil(t, s.SelfInitiated)
	var v int
	require.NoError(t, f.st.DB.QueryRowContext(f.ctx, `SELECT self_initiated FROM schedules WHERE id = ?`, s.ID).Scan(&v))
	assert.Equal(t, 0, v)
}

func TestRunNowAndSetEnabled(t *testing.T) {
	f := newFixture(t)
	th := f.thread()
	s := f.putThread(th, Input{Kind: KindEvery, Every: "1h", Prompt: "p", Enabled: new(false)})
	assert.Nil(t, s.NextRunAt)
	assert.Equal(t, apigen.SchedulePausedReasonUser, *s.PausedReason)

	run, err := f.s.RunNow(f.ctx, s.ID)
	require.NoError(t, err, "已暂停的定时也能手动触发")
	assert.Equal(t, apigen.ScheduleRunTriggerManual, run.Trigger)
	assert.Equal(t, apigen.ScheduleRunStatusPending, run.Status)
	require.Len(t, f.th.Delivers(), 1)
	assert.Contains(t, f.th.Delivers()[0].text, `#1 · scheduled for 2026-11-14T09:00:00Z (UTC)]`)
	assert.Nil(t, f.sched(s.ID).NextRunAt, "手动触发不改 next_run_at")
	_, err = f.s.RunNow(f.ctx, s.ID)
	requireCode(t, err, CodeScheduleBusy)

	// 一次性已结束：恢复要先改时间
	th2 := f.thread()
	at := f.clock.Now().Add(time.Minute).UnixMilli()
	o := f.putThread(th2, Input{Kind: KindOnce, At: &at, Prompt: "p"})
	f.advanceTick(time.Minute)
	_, err = f.s.SetEnabled(f.ctx, o.ID, true)
	requireCode(t, err, CodeInvalidSchedule)

	_, err = f.s.RunNow(f.ctx, "sch_missing")
	requireCode(t, err, CodeScheduleNotFound)
}

// cancelOnCreate 模拟 HTTP 客户端在建线程（含同步建 orb）期间断开：进入 Create 时取消请求 ctx。
type cancelOnCreate struct {
	*fakeThreads
	cancel context.CancelFunc
}

func (c *cancelOnCreate) Create(ctx context.Context, p threads.CreateParams) (apigen.Thread, error) {
	c.cancel()
	return c.fakeThreads.Create(ctx, p)
}

// AP2-03：手动触发在 pending 提交之后请求断开。已受理的运行不随请求撤回：照常建线程、收敛出状态，不留下挡住后续
// 手动触发与到期运行的 pending。
func TestRunNowSurvivesRequestCancel(t *testing.T) {
	f := newFixture(t)
	sc := f.putNew(Input{Name: "nightly", Kind: KindEvery, Every: "1h", Prompt: "p"})
	reqCtx, cancel := context.WithCancel(f.ctx)
	defer cancel()
	f.s = New(Config{Now: f.clock.Now, AfterFunc: f.timers.AfterFunc, DeliverTimeout: deliverTimeout}, f.st,
		&cancelOnCreate{fakeThreads: f.th, cancel: cancel}, f.orbs, f.n)

	run, err := f.s.RunNow(reqCtx, sc.ID)
	require.NoError(t, err, "受理后的处理不随请求取消")
	assert.NotEqual(t, runPending, run.Status)
	runs := f.runs(sc.ID)
	require.Len(t, runs, 1)
	assert.NotEqual(t, runPending, runs[0].Status, "请求取消后运行一直 pending")
	require.Len(t, f.th.Creates(), 1, "线程照常建出")
}

func TestRecoveryBranches(t *testing.T) {
	f := newFixture(t)
	mk := func(state apigen.ThreadState) (string, string) {
		th := f.thread()
		f.exec(`UPDATE threads SET state = ? WHERE id = ?`, string(state), th)
		s := f.putThread(th, Input{Kind: KindEvery, Every: "1h", Prompt: "p"})
		return th, s.ID
	}
	insert := func(sid, th, status string, started time.Time) string {
		id := ids.New("srn")
		require.NoError(t, f.st.Q.InsertScheduleRun(f.ctx, db.InsertScheduleRunParams{ID: id, ScheduleID: sid, ThreadID: &th,
			Trigger: triggerSchedule, ScheduledFor: ms(started), StartedAt: ms(started), Status: status}))
		return id
	}
	now := f.clock.Now()
	thP, sP := mk(apigen.ThreadStateIdle)
	rPending := insert(sP, thP, runPending, now.Add(-2*time.Hour)) // 超过重投窗口（M40 D1）
	thS, sS := mk(apigen.ThreadStateWorking)
	rStale := insert(sS, thS, runRunning, now.Add(-25*time.Hour))
	thI, sI := mk(apigen.ThreadStateIdle)
	rIdle := insert(sI, thI, runRunning, now.Add(-time.Minute))
	thE, sE := mk(apigen.ThreadStateError)
	rErr := insert(sE, thE, runRunning, now.Add(-time.Minute))
	thW, sW := mk(apigen.ThreadStateAwaitingInput)
	rWait := insert(sW, thW, runRunning, now.Add(-time.Minute))

	// 转录推断：thI 已有结束回合的 assistant 消息；thE 推断不出（orb 失败之类）
	f.th.setOutcome(thI, &threads.TurnEvent{Status: threads.TurnCompleted})
	s := f.newService()
	s.recover(f.ctx)
	assert.Empty(t, f.th.Delivers(), "超窗的 pending 运行不重投")
	get := func(id string) db.ScheduleRun {
		r, err := f.st.Q.GetScheduleRun(f.ctx, id)
		require.NoError(t, err)
		return r
	}
	assert.Equal(t, "interrupted", *get(rPending).Error)
	assert.Equal(t, "stale", *get(rStale).Error)
	assert.Equal(t, runCompleted, get(rIdle).Status)
	assert.Equal(t, runFailed, get(rErr).Status)
	assert.Equal(t, "thread_error", *get(rErr).Error)
	assert.EqualValues(t, 1, f.sched(sE).Failures)
	assert.Equal(t, runNeedsInput, get(rWait).Status)
	assert.Equal(t, []string{rWait}, s.open[thW], "仍未结束的运行重新登记")

	f.s = s
	f.th.setOutcome(thW, &threads.TurnEvent{Status: threads.TurnCompleted})
	f.state(thW, apigen.ThreadStateWorking)
	f.state(thW, apigen.ThreadStateIdle)
	assert.Equal(t, runCompleted, get(rWait).Status)
}

func TestScheduleDefinitionRules(t *testing.T) {
	f := newFixture(t)
	th := f.thread()
	s := f.putThread(th, Input{Name: "a", Kind: KindEvery, Every: "1h", Prompt: "p"})
	// 替换：保留 id 与 run_count，清零失败
	f.exec(`UPDATE schedules SET failures = 2, run_count = 7 WHERE id = ?`, s.ID)
	s2 := f.putThread(th, Input{Name: "b", Kind: KindCron, Cron: "0 9 * * *", Prompt: "q"})
	assert.Equal(t, s.ID, s2.ID)
	assert.EqualValues(t, 7, s2.RunCount)
	assert.Equal(t, 0, s2.Failures)
	assert.Equal(t, "0 9 * * *", *s2.Cron)
	assert.Nil(t, s2.Every)

	// POST 同一线程的第二个定时 → conflict
	_, err := f.s.Put(f.ctx, "", Input{Mode: ModeThread, ThreadID: th, Kind: KindEvery, Every: "1h", Prompt: "p"}, "user")
	requireCode(t, err, CodeConflict)
	_, err = f.s.Put(f.ctx, "", Input{Kind: KindEvery, Every: "1h", Prompt: "p"}, "user")
	requireCode(t, err, CodeInvalidSchedule)
	_, err = f.s.PutForThread(f.ctx, "T-missing", Input{Kind: KindEvery, Every: "1h", Prompt: "p"}, "user")
	requireCode(t, err, CodeNotFound)
	// 目标不可改
	_, err = f.s.Put(f.ctx, s.ID, Input{Mode: ModeNewThread, Name: "x", Kind: KindEvery, Every: "1h", Prompt: "p"}, "user")
	requireCode(t, err, CodeInvalidSchedule)
	_, err = f.s.Put(f.ctx, s.ID, Input{ThreadID: f.thread(), Kind: KindEvery, Every: "1h", Prompt: "p"}, "user")
	requireCode(t, err, CodeInvalidSchedule)

	got, err := f.s.GetByThread(f.ctx, th)
	require.NoError(t, err)
	assert.Equal(t, s.ID, got.ID)
	require.NoError(t, f.s.DeleteByThread(f.ctx, th))
	_, err = f.s.GetByThread(f.ctx, th)
	requireCode(t, err, CodeScheduleNotFound)
	requireCode(t, f.s.Delete(f.ctx, s.ID), CodeScheduleNotFound)

	pv, err := f.s.Preview(Input{Kind: KindCron, Cron: "0 9 * * 1-5", Timezone: "Asia/Shanghai"})
	require.NoError(t, err)
	require.Len(t, pv, 5)
	assert.Equal(t, ms(time.Date(2026, 11, 16, 1, 0, 0, 0, time.UTC)), pv[0], "周一上海 9 点")
	_, err = f.s.Preview(Input{Kind: KindCron, Cron: "61 * * * *"})
	requireCode(t, err, CodeInvalidSchedule)
}

// 主线（M19 步骤 3.4）：可有多条按名字区分的提醒；单数的按线程接口回 conflict。
func TestMainScheduleRules(t *testing.T) {
	f := newFixture(t)
	main := ids.Thread()
	require.NoError(t, f.st.Q.CreateThread(f.ctx, db.CreateThreadParams{Kind: "assistant", ID: main, Title: "Main", Main: new(int64(1)),
		TitleSource: "user", State: string(apigen.ThreadStateIdle), SessionDir: "~/.oryn/threads/" + main, CreatedAt: 1, UpdatedAt: 1}))
	put := func(name string) (apigen.Schedule, error) {
		return f.s.Put(f.ctx, "", Input{Mode: ModeThread, ThreadID: main, Name: name, Kind: KindEvery, Every: "1h", Prompt: "p"}, "user")
	}
	var made []apigen.Schedule
	for _, name := range []string{"a", "b", "c"} {
		s, err := put(name)
		require.NoError(t, err)
		made = append(made, s)
	}
	_, err := put("b")
	requireCode(t, err, CodeNameTaken)
	_, err = put("  ")
	requireCode(t, err, CodeInvalidSchedule)
	// 改名：撞名被拒，保留原名或换新名都可以
	_, err = f.s.Put(f.ctx, made[1].ID, Input{Name: "a", Kind: KindEvery, Every: "1h", Prompt: "p"}, "user")
	requireCode(t, err, CodeNameTaken)
	_, err = f.s.Put(f.ctx, made[1].ID, Input{Name: "b", Kind: KindEvery, Every: "2h", Prompt: "p"}, "user")
	require.NoError(t, err)
	_, err = f.s.Put(f.ctx, made[1].ID, Input{Kind: KindEvery, Every: "2h", Prompt: "p"}, "user")
	requireCode(t, err, CodeInvalidSchedule)

	for i := len(made); i < maxMainSchedules; i++ {
		_, err := put(fmt.Sprintf("r%d", i))
		require.NoError(t, err)
	}
	_, err = put("over")
	requireCode(t, err, CodeScheduleLimit)
	list, err := f.s.List(f.ctx, Filter{ThreadID: main})
	require.NoError(t, err)
	assert.Len(t, list, maxMainSchedules)

	// 单数接口对主线回 conflict
	_, err = f.s.PutForThread(f.ctx, main, Input{Kind: KindEvery, Every: "1h", Prompt: "p"}, "user")
	requireCode(t, err, CodeConflict)
	_, err = f.s.GetByThread(f.ctx, main)
	requireCode(t, err, CodeConflict)
	requireCode(t, f.s.DeleteByThread(f.ctx, main), CodeConflict)
	require.NoError(t, f.s.Delete(f.ctx, made[0].ID))
	_, err = put("a")
	require.NoError(t, err, "删掉一条后可以再建")

	// 普通线程仍至多一条
	th := f.thread()
	f.putThread(th, Input{Kind: KindEvery, Every: "1h", Prompt: "p"})
	_, err = f.s.Put(f.ctx, "", Input{Mode: ModeThread, ThreadID: th, Name: "x", Kind: KindEvery, Every: "1h", Prompt: "p"}, "user")
	requireCode(t, err, CodeConflict)
}

func TestEnabledLimit(t *testing.T) {
	f := newFixture(t)
	p := f.project("p")
	for i := range maxEnabledSchedules {
		f.putNew(Input{ProjectID: p, Name: fmt.Sprintf("s%d", i), Kind: KindEvery, Every: "1h", Prompt: "p"})
	}
	_, err := f.s.Put(f.ctx, "", Input{Mode: ModeNewThread, ProjectID: p, Name: "over", Kind: KindEvery, Every: "1h", Prompt: "p"}, "user")
	requireCode(t, err, CodeScheduleLimit)
	off := f.putNew(Input{ProjectID: p, Name: "off", Kind: KindEvery, Every: "1h", Prompt: "p", Enabled: new(false)})
	_, err = f.s.SetEnabled(f.ctx, off.ID, true)
	requireCode(t, err, CodeScheduleLimit)
}

// ---- new_thread ----

func TestNewThreadCreatesThread(t *testing.T) {
	f := newFixture(t)
	p := f.project("sandbox")
	spc := ids.New("spc")
	chat := f.thread()
	f.exec(`INSERT INTO spaces (id, name, thread_id, created_at, updated_at) VALUES (?, 'm9', ?, 1, 1)`, spc, chat)
	s := f.putNew(Input{ProjectID: p, SpaceID: spc, Name: "tick", Kind: KindEvery, Every: "1m", Timezone: "Asia/Shanghai",
		Prompt: "only reply run {{run_number}}", Model: &apigen.ModelRef{Provider: "anthropic", ID: "claude/x"}, ThinkingLevel: "high",
		Provider: "local", OrbType: "small"})
	assert.Equal(t, apigen.ScheduleModeNewThread, s.Mode)
	assert.Equal(t, "claude/x", s.Model.ID)

	f.advanceTick(time.Minute)
	cs := f.th.Creates()
	require.Len(t, cs, 1)
	c := cs[0]
	assert.Equal(t, p, c.ProjectID)
	assert.Equal(t, spc, c.SpaceID)
	assert.Equal(t, "local", c.Provider)
	assert.Equal(t, "small", c.Type)
	assert.Equal(t, &apigen.ModelRef{Provider: "anthropic", ID: "claude/x"}, c.Model)
	assert.Equal(t, "high", c.ThinkingLevel)
	assert.Equal(t, "tick · 11-14 17:01", c.Title)
	assert.Equal(t, s.ID, c.ScheduleID)
	assert.EqualValues(t, 1, c.ScheduleRun)
	assert.True(t, c.Automation, "项目级定时创建的线程按自动化身份取 GitHub 身份（M14）")
	assert.Equal(t, "[Oryn scheduled run \"tick\" #1 · scheduled for 2026-11-14T17:01:00+08:00 (Asia/Shanghai)]\nonly reply run 1", c.Prompt)
	assert.Empty(t, f.th.Delivers())

	r := f.runs(s.ID)[0]
	assert.Equal(t, runRunning, r.Status)
	require.NotNil(t, r.ThreadID)
	assert.NotNil(t, r.DeliveredAt)
	assert.Equal(t, r.ID, c.Tag, "首条提示词以运行 id 为标签")
	tid := *r.ThreadID
	f.state(tid, apigen.ThreadStateWorking)
	f.state(tid, apigen.ThreadStateIdle)
	assert.Equal(t, runRunning, f.runs(s.ID)[0].Status, "idle 只是候选")
	f.turn(tid, c.Tag, threads.TurnCompleted, "")
	assert.Equal(t, runCompleted, f.runs(s.ID)[0].Status)

	got, err := f.s.Get(f.ctx, s.ID)
	require.NoError(t, err)
	assert.Equal(t, apigen.ScheduleRunStatusCompleted, got.LastRun.Status)
	assert.Equal(t, 0, got.OpenRuns)
}

// 指定 role 的定时：存取原样，每次运行以该 role 开场；改成指定模型时 role 清空。
func TestNewThreadRole(t *testing.T) {
	f := newFixture(t)
	in := Input{Mode: ModeNewThread, Name: "role", Kind: KindEvery, Every: "1m", Prompt: "p", Role: " slow ", ThinkingLevel: "high"}
	s := f.putNew(in)
	require.NotNil(t, s.Role)
	assert.Equal(t, "slow", *s.Role, "去首尾空白")
	assert.Nil(t, s.Model)

	f.advanceTick(time.Minute)
	cs := f.th.Creates()
	require.Len(t, cs, 1)
	assert.Equal(t, "slow", cs[0].Role)
	assert.Nil(t, cs[0].Model)
	assert.Equal(t, "high", cs[0].ThinkingLevel)

	in.Role, in.Model = "", &apigen.ModelRef{Provider: "anthropic", ID: "claude"}
	s, err := f.s.Put(f.ctx, s.ID, in, "user")
	require.NoError(t, err)
	assert.Nil(t, s.Role)
	assert.Equal(t, "claude", s.Model.ID)
}

func TestNewThreadCreateFailures(t *testing.T) {
	f := newFixture(t)
	s := f.putNew(Input{Name: "bad", Kind: KindEvery, Every: "1h", Prompt: "x", Provider: "nope"})
	f.th.createErr = &threads.Error{Code: "invalid", Message: `provider "nope" not found`}
	for i := range 3 {
		run, err := f.s.RunNow(f.ctx, s.ID)
		require.NoError(t, err, "第 %d 次", i+1)
		assert.Equal(t, apigen.ScheduleRunStatusFailed, run.Status)
		assert.Contains(t, *run.Error, "provider")
		assert.Nil(t, run.ThreadID)
	}
	sc := f.sched(s.ID)
	assert.False(t, sc.Enabled)
	assert.Equal(t, "failures", *sc.PausedReason)
	ps := f.n.Posts()
	require.Len(t, ps, 4)
	for _, p := range ps[:3] {
		assert.Equal(t, post{"", `定时「bad」`, `定时运行没能开出线程：invalid: provider "nope" not found`}, p)
	}
	assert.Equal(t, post{"", `定时「bad」`, `定时「bad」连续失败 3 次，已暂停`}, ps[3])
}

func TestNewThreadOverlap(t *testing.T) {
	f := newFixture(t)
	s := f.putNew(Input{Name: "slow", Kind: KindEvery, Every: "1m", Prompt: "p"})
	f.advanceTick(time.Minute)
	first := *f.runs(s.ID)[0].ThreadID
	f.state(first, apigen.ThreadStateWorking)
	f.advanceTick(time.Minute)
	assert.Len(t, f.th.Creates(), 1, "上一线程仍在工作：跳过")
	assert.False(t, f.th.Creates()[0].Automation, "不属于项目的定时不是全自动线程，用我的账号（M15 R6）")
	assert.Equal(t, "overlap", *f.runs(s.ID)[0].Error)
	_, err := f.s.RunNow(f.ctx, s.ID)
	requireCode(t, err, CodeScheduleBusy)

	// 在等主人回答：不挡后续运行，但仍留在未结束表里
	f.state(first, apigen.ThreadStateAwaitingInput)
	f.advanceTick(time.Minute)
	assert.Len(t, f.th.Creates(), 2)
	f.state(first, apigen.ThreadStateWorking)
	f.state(first, apigen.ThreadStateIdle)
	f.turn(first, f.th.Creates()[0].Tag, threads.TurnCompleted, "")
	assert.Equal(t, runCompleted, f.runs(s.ID)[2].Status, "最早的运行最终完成")

	// allow：至多 3 个并存
	in := Input{Name: "slow", Kind: KindEvery, Every: "1m", Prompt: "p", Overlap: OverlapAllow}
	_, err = f.s.Put(f.ctx, s.ID, in, "user")
	require.NoError(t, err)
	f.advanceTick(time.Minute) // 第 2 个仍 provisioning（running），这是第 3 个
	f.advanceTick(time.Minute) // 第 4 个
	assert.Len(t, f.th.Creates(), 4)
	f.advanceTick(time.Minute)
	assert.Len(t, f.th.Creates(), 4)
	assert.Equal(t, "overlap_cap", *f.runs(s.ID)[0].Error)
}

func TestNewThreadRetention(t *testing.T) {
	f := newFixture(t)
	shared := f.orb()
	orbs := map[int]string{}
	f.th.orbFor = func(n int) *string {
		if n == 2 {
			return &shared // 第 2 个线程与另一个线程共用 orb
		}
		id := f.orb()
		orbs[n] = id
		return &id
	}
	// 共用这台 orb 的另一个线程已归档（例如从运行线程「共用 orb」分叉后归档）：它的环境仍要保留
	other := f.thread()
	f.exec(`UPDATE threads SET orb_id = ?, archived_at = 1 WHERE id = ?`, shared, other)

	s := f.putNew(Input{Name: "keep", Kind: KindEvery, Every: "1m", Prompt: "p", Overlap: OverlapAllow, KeepLast: new(2)})
	var tids []string
	for i := range 5 {
		f.advanceTick(time.Minute)
		tid := *f.runs(s.ID)[0].ThreadID
		tids = append(tids, tid)
		switch i {
		case 0, 1:
			f.state(tid, apigen.ThreadStateIdle)
			f.turn(tid, f.th.Creates()[i].Tag, threads.TurnCompleted, "")
		case 2:
			f.exec(`UPDATE threads SET pinned = 1 WHERE id = ?`, tid)
			f.state(tid, apigen.ThreadStateError)
		}
	}
	// 第 4、5 个仍 provisioning；第 3 个置顶；第 1、2 个静止 → 归档
	assert.ElementsMatch(t, []string{tids[0], tids[1]}, f.th.archived)
	assert.Equal(t, []string{orbs[1]}, f.orbs.deleted, "只删运行线程独占的 orb；别的线程（哪怕已归档）在用的不删")
}

func TestNewThreadProjectArchivedAndNames(t *testing.T) {
	f := newFixture(t)
	p := f.project("p")
	s := f.putNew(Input{ProjectID: p, Name: "tick", Kind: KindEvery, Every: "1m", Prompt: "p"})
	_, err := f.s.Put(f.ctx, "", Input{Mode: ModeNewThread, ProjectID: p, Name: "tick", Kind: KindEvery, Every: "1h", Prompt: "p"}, "user")
	requireCode(t, err, CodeNameTaken)
	noProj := f.putNew(Input{Name: "tick", Kind: KindEvery, Every: "1h", Prompt: "p"})
	_, err = f.s.Put(f.ctx, "", Input{Mode: ModeNewThread, Name: "tick", Kind: KindEvery, Every: "1h", Prompt: "p"}, "user")
	requireCode(t, err, CodeNameTaken) // 无项目之间同样唯一
	_, err = f.s.Put(f.ctx, noProj.ID, Input{Name: "tick", Kind: KindEvery, Every: "2h", Prompt: "p"}, "user")
	require.NoError(t, err, "改自己不算冲突")
	_, err = f.s.Put(f.ctx, s.ID, Input{ProjectID: f.project("q"), Name: "tick", Kind: KindEvery, Every: "1h", Prompt: "p"}, "user")
	requireCode(t, err, CodeInvalidSchedule)
	_, err = f.s.Put(f.ctx, "", Input{Mode: ModeNewThread, ProjectID: "prj_missing", Name: "z", Kind: KindEvery, Every: "1h", Prompt: "p"}, "user")
	requireCode(t, err, CodeInvalidSchedule)

	f.exec(`UPDATE projects SET archived_at = 1 WHERE id = ?`, p)
	f.advanceTick(time.Minute)
	assert.Empty(t, f.th.Creates())
	assert.Equal(t, "project_archived", *f.runs(s.ID)[0].Error)
	sc := f.sched(s.ID)
	assert.False(t, sc.Enabled)
	assert.Equal(t, "archived", *sc.PausedReason)
}

// F08-02：项目归档期间到点，定时被停用（paused_reason = archived）。取消归档后（API 的 PATCH archived=false 在提交后调用
// ProjectUnarchived）定时重新生效：从恢复时刻算下一次、按原定义继续触发；用户暂停的定时不动。
func TestProjectUnarchivedResumesSchedules(t *testing.T) {
	f := newFixture(t)
	p := f.project("p")
	s := f.putNew(Input{ProjectID: p, Name: "tick", Kind: KindEvery, Every: "1m", Prompt: "p"})
	user := f.putNew(Input{ProjectID: p, Name: "paused", Kind: KindEvery, Every: "1m", Prompt: "p"})
	_, err := f.s.SetEnabled(f.ctx, user.ID, false)
	require.NoError(t, err)

	f.exec(`UPDATE projects SET archived_at = 1 WHERE id = ?`, p)
	f.advanceTick(time.Minute)
	require.Equal(t, "archived", deref(f.sched(s.ID).PausedReason))
	require.Empty(t, f.th.Creates())

	// 取消归档：updateProject 只清 archived_at，事务后调用 ProjectUnarchived
	f.exec(`UPDATE projects SET archived_at = NULL WHERE id = ?`, p)
	f.s.ProjectUnarchived(f.ctx, p)
	sc := f.sched(s.ID)
	assert.True(t, sc.Enabled, "取消归档后定时应重新生效")
	assert.Nil(t, sc.PausedReason)
	require.NotNil(t, sc.NextRunAt)
	assert.Greater(t, *sc.NextRunAt, ms(f.clock.Now()), "从恢复时刻算下一次，不补跑")
	us := f.sched(user.ID)
	assert.False(t, us.Enabled, "用户暂停的定时不动")
	assert.Equal(t, pausedUser, deref(us.PausedReason))

	f.advanceTick(time.Minute)
	assert.Len(t, f.th.Creates(), 1, "取消归档后按原定义继续触发")
}

func TestNewThreadInterruptedOnRestart(t *testing.T) {
	f := newFixture(t)
	s := f.putNew(Input{Name: "n", Kind: KindEvery, Every: "1h", Prompt: "p"})
	id := ids.New("srn")
	require.NoError(t, f.st.Q.InsertScheduleRun(f.ctx, db.InsertScheduleRunParams{ID: id, ScheduleID: s.ID, Trigger: triggerSchedule,
		ScheduledFor: 1, StartedAt: ms(f.clock.Now()), Status: runPending}))
	f.newService().recover(f.ctx)
	r, err := f.st.Q.GetScheduleRun(f.ctx, id)
	require.NoError(t, err)
	assert.Equal(t, runFailed, r.Status)
	assert.Equal(t, "interrupted", *r.Error)
}

func TestListFilters(t *testing.T) {
	f := newFixture(t)
	p := f.project("p")
	spc := ids.New("spc")
	chat := f.thread()
	f.exec(`INSERT INTO spaces (id, name, thread_id, created_at, updated_at) VALUES (?, 'm9', ?, 1, 1)`, spc, chat)
	inSpace := f.thread()
	f.exec(`UPDATE threads SET space_id = ? WHERE id = ?`, spc, inSpace)

	tA := f.putThread(inSpace, Input{Kind: KindEvery, Every: "1h", Prompt: "p"})
	tB := f.putThread(f.thread(), Input{Kind: KindEvery, Every: "1h", Prompt: "p"})
	nP := f.putNew(Input{ProjectID: p, Name: "a", Kind: KindEvery, Every: "1h", Prompt: "p"})
	nS := f.putNew(Input{SpaceID: spc, Name: "b", Kind: KindEvery, Every: "1h", Prompt: "p"})

	list := func(fl Filter) []string {
		list, err := f.s.List(f.ctx, fl)
		require.NoError(t, err)
		var out []string
		for _, s := range list {
			out = append(out, s.ID)
		}
		return out
	}
	assert.ElementsMatch(t, []string{tA.ID, tB.ID, nP.ID, nS.ID}, list(Filter{}))
	assert.ElementsMatch(t, []string{tA.ID, tB.ID}, list(Filter{Mode: ModeThread}))
	assert.Equal(t, []string{nP.ID}, list(Filter{ProjectID: p}))
	assert.Equal(t, []string{nS.ID}, list(Filter{NoProject: true}))
	assert.ElementsMatch(t, []string{tA.ID, nS.ID}, list(Filter{SpaceID: spc}))
	assert.Equal(t, []string{tB.ID}, list(Filter{ThreadID: *tB.ThreadID}))
}

func TestRunLoopFiresOnTimer(t *testing.T) {
	f := newFixture(t)
	th := f.thread()
	f.putThread(th, Input{Kind: KindEvery, Every: "5m", Prompt: "p"})
	f.concurrent = true
	f.timers.armed = make(chan time.Duration, 16)
	f.th.delivered = make(chan string, 1)
	ctx, cancel := context.WithCancel(f.ctx)
	done := make(chan struct{})
	go func() { f.s.Run(ctx); close(done) }()
	defer func() { cancel(); <-done }()

	// Run 开头的 Tick 上了 5 分钟的定时器
	require.Equal(t, 5*time.Minute, <-f.timers.armed)
	f.clock.Advance(5 * time.Minute)
	require.Equal(t, 1, f.timers.Fire(5*time.Minute))
	assert.Equal(t, th, <-f.th.delivered)
	assert.Equal(t, deliverTimeout, <-f.timers.armed, "投递后等应答的超时")
	assert.Equal(t, 5*time.Minute, <-f.timers.armed, "触发后按新的 next_run_at 重新上定时器")
}
