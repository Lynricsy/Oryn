package crosscheck

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/ids"
	"github.com/Lynricsy/Oryn/internal/orbs"
	"github.com/Lynricsy/Oryn/internal/redact"
	"github.com/Lynricsy/Oryn/internal/store"
	"github.com/Lynricsy/Oryn/internal/store/db"
	"github.com/Lynricsy/Oryn/internal/store/storetest"
	"github.com/Lynricsy/Oryn/internal/threads"
)

func fence(body string) string { return "Done.\n```json\n" + body + "\n```" }

const (
	passBody    = `{"verdict":"pass","summary":"没问题","checked":["跑了测试"],"items":[]}`
	changesBody = `{"verdict":"changes","summary":"有一处要改","items":[{"title":"会丢数据","detail":"断电时没写完","path":"a/b.go","line":12}]}`
)

func TestParseVerdict(t *testing.T) {
	for name, c := range map[string]struct {
		replies []string
		pass    bool
		items   int
		bad     bool
	}{
		"没问题":         {replies: []string{fence(passBody)}, pass: true},
		"要改":          {replies: []string{fence(changesBody)}, items: 1},
		"后面又补了一句":     {replies: []string{fence(changesBody), "以上。"}, items: 1},
		"写了两次以最后一次为准": {replies: []string{fence(passBody) + "\n改主意了：\n" + fence(changesBody)}, items: 1},
		"没有结论":        {replies: []string{"看起来都挺好，没问题。"}, bad: true},
		"结论写坏了":       {replies: []string{fence(`{"verdict":"pass"`)}, bad: true},
		"最后一次写坏了不用上一次的": {replies: []string{fence(passBody), fence(`{"verdict":`)}, bad: true},
		"说没问题却列了问题":     {replies: []string{fence(`{"verdict":"pass","items":[{"title":"x"}]}`)}, bad: true},
		"说要改却没说改什么":     {replies: []string{fence(`{"verdict":"changes","items":[]}`)}, bad: true},
		"自创的结论":         {replies: []string{fence(`{"verdict":"mostly fine","items":[]}`)}, bad: true},
		"意见没有标题":        {replies: []string{fence(`{"verdict":"changes","items":[{"detail":"x"}]}`)}, bad: true},
	} {
		t.Run(name, func(t *testing.T) {
			v, err := parseVerdict(c.replies)
			if c.bad {
				require.ErrorIs(t, err, errNoVerdict)
				assert.False(t, v.Pass)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, c.pass, v.Pass)
			assert.Len(t, v.Items, c.items)
		})
	}

	v, err := parseVerdict([]string{fence(`{"verdict":"changes","items":[{"title":"a","path":"../../etc/passwd","line":3},{"title":"b","path":"./web/x.ts","line":0}]}`)})
	require.NoError(t, err)
	assert.Nil(t, v.Items[0].Path, "指到仓库外面的位置不要")
	assert.Nil(t, v.Items[0].Line)
	assert.Equal(t, "web/x.ts", *v.Items[1].Path)
	assert.Nil(t, v.Items[1].Line)
}

// fakeThreads 记下检查开的对话；Create 与真的一样在写线程行的事务里跑 InitTx。
type fakeThreads struct {
	st *store.Store

	mu        sync.Mutex
	created   []threads.CreateParams
	ids       []string
	delivered []threads.AutoMessage
	archived  []string
	deleted   []string
	// done 是已经写进会话记录的结局（控制面重启后靠它找回）。
	done map[string]threads.TurnEvent
	// models 是各对话实际用过的模型；没写的是查的那边，用 checker。
	models  map[string][]string
	checker string
	// busy：停着但马上还会动。
	busy bool
	// cards 是挂着的提问卡（id → 帧）；asked 是挂出过的每一句。
	cards map[string]json.RawMessage
	asked []string
}

func (f *fakeThreads) BranchModels(_ context.Context, id string) ([]string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if m, ok := f.models[id]; ok {
		return m, nil
	}
	return []string{f.checker}, nil
}

func (f *fakeThreads) Create(ctx context.Context, p threads.CreateParams) (apigen.Thread, error) {
	id := ids.Thread()
	if err := f.st.Tx(ctx, func(q *db.Queries) error {
		if err := q.CreateThread(ctx, db.CreateThreadParams{
			ID: id, Kind: threads.KindWork, TitleSource: "auto", State: threads.StateWorking, OrbID: &p.OrbID, SessionDir: "x", CreatedAt: 1, UpdatedAt: 1,
		}); err != nil {
			return err
		}
		return p.InitTx(ctx, q, id)
	}); err != nil {
		return apigen.Thread{}, err
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	f.created, f.ids = append(f.created, p), append(f.ids, id)
	return apigen.Thread{ID: id}, nil
}

func (f *fakeThreads) Patch(_ context.Context, id string, p apigen.ThreadPatch) (apigen.Thread, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if p.Archived != nil && *p.Archived {
		f.archived = append(f.archived, id)
	}
	return apigen.Thread{ID: id}, nil
}

func (f *fakeThreads) Delete(ctx context.Context, id string) error {
	f.mu.Lock()
	f.deleted = append(f.deleted, id)
	f.mu.Unlock()
	_, err := f.st.Q.DeleteThread(ctx, id)
	return err
}

func (f *fakeThreads) Deliver(_ context.Context, _ string, m threads.AutoMessage, _ func(error)) (func() bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.delivered = append(f.delivered, m)
	return func() bool { return false }, nil
}

func (f *fakeThreads) RecoveredOutcomeMatch(_ context.Context, _, tag string, _ func(string) bool, _ int64) (threads.TurnEvent, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	ev, ok := f.done[tag]
	return ev, ok, nil
}

func (f *fakeThreads) MessageBranch(ctx context.Context, id string) (threads.MessageBranch, error) {
	return threads.ReadBranch(ctx, f.st, id)
}

func (f *fakeThreads) DrainCheck(context.Context, string) error { return nil }

func (f *fakeThreads) Publish(context.Context, string) {}
func (f *fakeThreads) SetCheckedBy(string, string)     {}

// RequestUI、WithdrawUI 同真的一样：有卡挂着时线程算在等主人。
func (f *fakeThreads) RequestUI(ctx context.Context, threadID string, frame json.RawMessage) error {
	var h struct {
		ID        string `json:"id"`
		Questions []struct {
			Question string `json:"question"`
		} `json:"questions"`
	}
	if err := json.Unmarshal(frame, &h); err != nil {
		return err
	}
	f.mu.Lock()
	_, had := f.cards[h.ID]
	if !had {
		f.cards[h.ID], f.asked = frame, append(f.asked, h.Questions[0].Question)
	}
	f.mu.Unlock()
	return f.st.Q.SetThreadState(ctx, db.SetThreadStateParams{ID: threadID, State: threads.StateAwaitingInput, StateChangedAt: 1})
}

func (f *fakeThreads) WithdrawUI(ctx context.Context, threadID, id string) bool {
	f.mu.Lock()
	_, ok := f.cards[id]
	delete(f.cards, id)
	f.mu.Unlock()
	if ok {
		_ = f.st.Q.SetThreadState(ctx, db.SetThreadStateParams{ID: threadID, State: threads.StateIdle, StateChangedAt: 1})
	}
	return ok
}

func (f *fakeThreads) Busy(context.Context, string) (bool, bool, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.busy, false, nil
}

func (f *fakeThreads) counts() (created, asked int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.created), len(f.delivered)
}

// fakeOrbs 建的环境立即就绪；仓库接口回答「这里没有仓库」。
type fakeOrbs struct {
	st *store.Store

	mu        sync.Mutex
	created   []orbs.CreateParams
	createErr error
	deleteErr error
	usableErr error
}

func (f *fakeOrbs) Create(ctx context.Context, p orbs.CreateParams) (db.Orb, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.createErr != nil {
		return db.Orb{}, f.createErr
	}
	f.created = append(f.created, p)
	id := ids.Orb()
	if err := f.st.Q.CreateOrb(ctx, db.CreateOrbParams{
		ID: id, ProviderID: p.ProviderID, Type: p.Type, State: orbs.StateReady, TokenHash: id, CreatedAt: time.Now().UnixMilli(), CheckOnly: &p.CheckOnly,
	}); err != nil {
		return db.Orb{}, err
	}
	return f.st.Q.GetOrb(ctx, id)
}

func (f *fakeOrbs) MountLinked(context.Context, string, []orbs.LinkedMount) error { return nil }

func (f *fakeOrbs) Delete(ctx context.Context, id string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.deleteErr != nil {
		return f.deleteErr
	}
	return f.st.Q.SetOrbState(ctx, db.SetOrbStateParams{ID: id, State: orbs.StateDeleted, StateChangedAt: 2})
}

func (f *fakeOrbs) EnsureUsable(context.Context, string, string, bool, time.Duration) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.usableErr
}

func (f *fakeOrbs) Do(context.Context, string, *http.Request) (*http.Response, error) {
	return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(bytes.NewBufferString(`{"repo":false,"files":[],"scope":"all","truncated":false}`))}, nil
}

func (f *fakeOrbs) set(fn func()) {
	f.mu.Lock()
	defer f.mu.Unlock()
	fn()
}

type env struct {
	t      *testing.T
	ctx    context.Context
	st     *store.Store
	th     *fakeThreads
	orbs   *fakeOrbs
	s      *Service
	thread string
	stop   func()
	note   *fakeNotes
	seq    int64
	// secrets 给出已知密钥；缺省没有
	secrets func(context.Context) (*redact.Redactor, error)
}

func newEnv(t *testing.T) *env {
	t.Helper()
	e := prepareEnv(t)
	e.boot()
	t.Cleanup(func() { e.stop() })
	return e
}

func prepareEnv(t *testing.T) *env {
	t.Helper()
	ctx := t.Context()
	st := storetest.Open(t, ctx, t.TempDir())
	t.Cleanup(func() { _ = st.Close() })
	require.NoError(t, st.Q.CreateProvider(ctx, db.CreateProviderParams{ID: "prov_1", Name: "local", TokenHash: "h", CreatedAt: 1}))
	require.NoError(t, st.Q.CreateOrb(ctx, db.CreateOrbParams{ID: "orb-work", ProviderID: "prov_1", Type: "small", State: orbs.StateReady, TokenHash: "w", CreatedAt: 1}))
	e := &env{note: &fakeNotes{}, t: t, ctx: ctx, st: st, thread: ids.Thread(), th: &fakeThreads{st: st, done: map[string]threads.TurnEvent{}, cards: map[string]json.RawMessage{}}, orbs: &fakeOrbs{st: st}}
	require.NoError(t, st.Q.CreateThread(ctx, db.CreateThreadParams{
		ID: e.thread, Kind: threads.KindWork, TitleSource: "auto", State: threads.StateIdle, OrbID: new("orb-work"), SessionDir: "x", CreatedAt: 1, UpdatedAt: 1,
	}))
	e.th.models, e.th.checker = map[string][]string{e.thread: {"claude-opus-5-6"}}, "gpt-6.3-astra"
	return e
}

// boot 起一个新的服务，等于控制面重启：进度只能从库里来。
func (e *env) boot() {
	if e.stop != nil {
		e.stop()
	}
	e.s = New(e.st, e.th, e.orbs, e.note, nil)
	e.s.limit.poll, e.s.limit.settle = 20*time.Millisecond, time.Millisecond
	e.s.SetSecrets(e.secrets)
	ctx, cancel := context.WithCancel(e.ctx)
	done := make(chan struct{})
	go func() { defer close(done); e.s.Run(ctx) }()
	e.stop = func() { cancel(); <-done }
}

func (e *env) start() string {
	e.t.Helper()
	c, err := e.s.Start(e.ctx, e.thread, StartParams{Role: "slow", Focus: "边界"})
	require.NoError(e.t, err)
	return c.ID
}

func (e *env) get(id string) db.ThreadCheck {
	e.t.Helper()
	c, err := e.st.Q.GetThreadCheck(e.ctx, id)
	require.NoError(e.t, err)
	return c
}

func (e *env) until(what string, ok func() bool) {
	e.t.Helper()
	require.Eventually(e.t, ok, 5*time.Second, 5*time.Millisecond, what)
}

func (e *env) running(id string) {
	e.t.Helper()
	e.until("检查开始", func() bool { return e.get(id).State == StateRunning })
}

// ended 等检查有了结果、环境也删干净。
func (e *env) ended(id, state, reason string) db.ThreadCheck {
	e.t.Helper()
	e.until("检查结束 "+state, func() bool { c := e.get(id); return c.FinishedAt != nil && c.OrbID == nil })
	c := e.get(id)
	assert.Equal(e.t, state, c.State)
	assert.Equal(e.t, reason, c.Reason)
	assert.Zero(e.t, e.envs(), "检查环境要删干净")
	return c
}

// envs 数还没删的检查环境。
func (e *env) envs() int {
	e.t.Helper()
	left, err := e.st.Q.ListStaleCheckOrbs(e.ctx, time.Now().Add(time.Hour).UnixMilli())
	require.NoError(e.t, err)
	return len(left)
}

func (e *env) reply(tag string, texts ...string) {
	e.s.TurnEnded(threads.TurnEvent{Tag: tag, Status: threads.TurnCompleted, Text: texts[len(texts)-1], Replies: texts})
}

func TestCheckPassesAndCleansUp(t *testing.T) {
	e := newEnv(t)
	id := e.start()
	_, err := e.s.Start(e.ctx, e.thread, StartParams{Role: "slow"})
	var ee *Error
	require.ErrorAs(t, err, &ee)
	assert.Equal(t, CodeRunning, ee.Code, "同一条线程不同时查两遍")

	e.running(id)
	e.orbs.set(func() {
		require.Len(t, e.orbs.created, 1)
		assert.True(t, e.orbs.created[0].CheckOnly)
	})
	p := e.th.created[0]
	assert.True(t, p.Hidden, "不进线程列表")
	assert.Equal(t, "slow", p.Role)
	assert.Equal(t, "medium", p.ThinkingLevel)
	assert.Contains(t, p.Prompt, "边界")

	e.reply("别的回合", fence(changesBody)) // 不是这遍检查的结果
	e.reply(id, fence(passBody))
	c := e.ended(id, StatePassed, "")
	assert.Contains(t, e.th.archived, *c.CheckThreadID)
	_, asked := e.th.counts()
	assert.Zero(t, asked)
}

// 检查环境里有项目的密钥：查的 agent 把值写进结论或没查成的原因里，存下来的也没有原文。
func TestCheckHidesSecrets(t *testing.T) {
	const key = "wh-live-5up3rS3cretValue"
	e := newEnv(t)
	var down atomic.Bool
	e.secrets = func(context.Context) (*redact.Redactor, error) {
		if down.Load() {
			return nil, errors.New("db closed")
		}
		return redact.New([]redact.Value{{ID: "PAY_KEY", Secret: key}}), nil
	}
	e.boot()

	id := e.start()
	e.running(id)
	e.reply(id, fence(`{"verdict":"changes","summary":"密钥 `+key+` 写死了","checked":["用 `+key+` 跑了测试"],"items":[{"title":"`+key+` 进了日志","detail":"日志里有 `+key+`","path":"a/`+key+`.go","line":3}]}`))
	c := e.ended(id, StateChanges, "")
	assert.NotContains(t, c.Verdict, key)
	assert.Contains(t, c.Verdict, "[REDACTED:secret] 写死了")
	assert.True(t, json.Valid([]byte(c.Verdict)))

	id = e.start()
	e.running(id)
	e.s.TurnEnded(threads.TurnEvent{Tag: id, Status: threads.TurnError, Error: "bad key " + key})
	assert.NotContains(t, e.ended(id, StateFailed, ReasonAgent).Detail, key)

	// 密钥读不出来：说不准有没有，不存结论，也不算通过
	id = e.start()
	e.running(id)
	down.Store(true)
	e.reply(id, fence(passBody))
	assert.Empty(t, e.ended(id, StateFailed, ReasonAgent).Verdict)
}

// 没查成的每一种都不能显示成通过或要改。
func TestCheckFailures(t *testing.T) {
	t.Run("没给结论：催一次，还不给就是没查成", func(t *testing.T) {
		e := newEnv(t)
		id := e.start()
		e.running(id)
		e.reply(id, "看起来没问题。")
		e.until("催一次", func() bool { _, n := e.th.counts(); return n == 1 })
		assert.Equal(t, StateRunning, e.get(id).State)
		e.reply(id+":ask", "真的没问题。")
		c := e.ended(id, StateFailed, ReasonSilent)
		assert.Contains(t, c.Detail, "真的没问题")
		assert.Empty(t, c.Verdict)
	})
	t.Run("催过之后给了结论", func(t *testing.T) {
		e := newEnv(t)
		id := e.start()
		e.running(id)
		e.reply(id, "忘了写。")
		e.until("催一次", func() bool { _, n := e.th.counts(); return n == 1 })
		e.reply(id+":ask", fence(changesBody))
		e.ended(id, StateChanges, "")
	})
	for name, c := range map[string]struct {
		ev     threads.TurnEvent
		reason string
	}{
		"额度用完":     {threads.TurnEvent{Status: threads.TurnError, Error: `429 {"error":{"code":"insufficient_quota"}}`}, ReasonQuota},
		"报错":       {threads.TurnEvent{Status: threads.TurnError, Error: "connection reset"}, ReasonAgent},
		"中断了还带着结论": {threads.TurnEvent{Status: threads.TurnAborted, Replies: []string{fence(passBody)}}, ReasonAgent},
	} {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t)
			id := e.start()
			e.running(id)
			c.ev.Tag = id
			e.s.TurnEnded(c.ev)
			e.ended(id, StateFailed, c.reason)
		})
	}
	t.Run("超时", func(t *testing.T) {
		e := newEnv(t)
		e.s.limit.run = 50 * time.Millisecond
		e.ended(e.start(), StateFailed, ReasonTimeout)
	})
	t.Run("agent 起不来", func(t *testing.T) {
		e := newEnv(t)
		id := e.start()
		e.running(id)
		require.NoError(t, e.st.Q.SetThreadState(e.ctx, db.SetThreadStateParams{ID: *e.get(id).CheckThreadID, State: threads.StateError}))
		e.ended(id, StateFailed, ReasonAgent)
	})
	t.Run("环境开不起来：换一台再试一次", func(t *testing.T) {
		e := newEnv(t)
		e.orbs.set(func() { e.orbs.usableErr = errors.New("no space left on device") })
		c := e.ended(e.start(), StateFailed, ReasonEnv)
		assert.Contains(t, c.Detail, "no space left")
		assert.Len(t, e.orbs.created, maxAttempts)
	})
}

// 「换人」由控制面按实际用的模型核对：角色是别名、或模型不可用退回了同一个，说没问题也不算查过。
func TestCheckBySameModelDoesNotCount(t *testing.T) {
	e := newEnv(t)
	e.th.checker = "anthropic/claude-opus-5-6"
	id := e.start()
	e.running(id)
	e.reply(id, fence(passBody))
	c := e.ended(id, StateFailed, ReasonSame)
	assert.Empty(t, c.Verdict)

	c2, err := e.s.Start(e.ctx, e.thread, StartParams{Model: &apigen.ModelRef{Provider: "openrouter", ID: "claude-opus-5-6"}})
	require.NoError(t, err)
	e.ended(c2.ID, StateFailed, ReasonSame)
	assert.Len(t, e.orbs.created, 1, "一开始就知道是同一个模型，不开环境")
}

// 控制面在检查途中重启：结论从会话记录里找回来，不重开一遍。
func TestCheckSurvivesRestart(t *testing.T) {
	e := newEnv(t)
	id := e.start()
	e.running(id)
	e.stop()
	e.th.done[id] = threads.TurnEvent{Tag: id, Status: threads.TurnCompleted, Replies: []string{fence(changesBody)}}
	e.boot()
	c := e.ended(id, StateChanges, "")
	assert.Contains(t, c.Verdict, "会丢数据")
	n, _ := e.th.counts()
	assert.Equal(t, 1, n)
}

func TestCancelCheck(t *testing.T) {
	e := newEnv(t)
	id := e.start()
	e.running(id)
	require.NoError(t, e.s.dropCheck(e.ctx, e.thread))
	e.reply(id, fence(passBody)) // 停下之后才到的结论不算
	c := e.ended(id, StateCanceled, "")
	assert.Empty(t, c.Verdict)
}

// 环境一时删不掉、线程中途被删：清理循环接着删，不留环境。
func TestSweepRemovesLeftovers(t *testing.T) {
	e := newEnv(t)
	id := e.start()
	e.running(id)
	e.orbs.set(func() { e.orbs.deleteErr = errors.New("provider offline") })
	e.reply(id, fence(passBody))
	e.until("结束", func() bool { return e.get(id).State == StatePassed })
	assert.Equal(t, 1, e.envs())
	e.orbs.set(func() { e.orbs.deleteErr = nil })
	e.s.now = func() time.Time { return time.Now().Add(time.Hour) }
	_, err := e.st.Q.DeleteThread(e.ctx, e.thread)
	require.NoError(t, err)
	e.s.sweep(e.ctx)
	assert.Zero(t, e.envs())
	assert.Equal(t, e.th.ids, e.th.deleted, "被查的线程删掉后，检查的对话也删")
}

func TestStartRejectsWhatCannotBeChecked(t *testing.T) {
	e := newEnv(t)
	code := func(p StartParams) string {
		t.Helper()
		_, err := e.s.Start(e.ctx, e.thread, p)
		var ee *Error
		require.ErrorAs(t, err, &ee)
		return ee.Code
	}
	assert.Equal(t, "invalid", code(StartParams{}))
	assert.Equal(t, "invalid", code(StartParams{Role: "slow", Model: &apigen.ModelRef{Provider: "a", ID: "b"}}))
	require.NoError(t, e.st.Q.SetThreadState(e.ctx, db.SetThreadStateParams{ID: e.thread, State: threads.StateWorking}))
	assert.Equal(t, CodeBusy, code(StartParams{Role: "slow"}))
	_, err := e.s.Start(e.ctx, "T-"+strings.Repeat("0", 8), StartParams{Role: "slow"})
	require.ErrorIs(t, err, threads.ErrNotFound)
	// 不可信线程不能换人查：检查线程会带着它的内容另开环境
	require.NoError(t, e.st.Q.SetThreadState(e.ctx, db.SetThreadStateParams{ID: e.thread, State: threads.StateIdle}))
	for _, table := range []string{"threads", "orbs"} {
		_, err = e.st.DB.ExecContext(e.ctx, `UPDATE `+table+` SET untrusted = 1`)
		require.NoError(t, err)
		assert.Equal(t, CodeUnsupported, code(StartParams{Role: "slow"}), table)
		_, err = e.st.DB.ExecContext(e.ctx, `UPDATE `+table+` SET untrusted = 0`)
		require.NoError(t, err)
	}
}
