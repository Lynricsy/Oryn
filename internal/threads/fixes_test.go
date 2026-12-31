package threads

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/ids"
	"github.com/Lynricsy/Oryn/internal/link"
	"github.com/Lynricsy/Oryn/internal/omprpc"
	"github.com/Lynricsy/Oryn/internal/orbs"
	"github.com/Lynricsy/Oryn/internal/store"
	"github.com/Lynricsy/Oryn/internal/store/db"
	"github.com/Lynricsy/Oryn/internal/store/storetest"
)

// ---- 测试替身 ----

type entriesCall struct {
	seqs    []int64
	lastSeq int64
}

// recSink 记录线程服务推送的事件。
type recSink struct {
	nopSink
	mu           sync.Mutex
	entries      []entriesCall
	uiResolved   []string
	resets       []int64
	planResolved []string
	agentStatus  []string
	liveResets   int
	resetEnded   []bool
}

func (r *recSink) LiveReset(_ string, processEnded bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.liveResets++
	r.resetEnded = append(r.resetEnded, processEnded)
}

func (r *recSink) Entries(_ string, es []Entry, _ *string, last int64) {
	r.mu.Lock()
	defer r.mu.Unlock()
	c := entriesCall{lastSeq: last}
	for _, e := range es {
		c.seqs = append(c.seqs, e.Seq)
	}
	r.entries = append(r.entries, c)
}

func (r *recSink) UIResolved(_, id string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.uiResolved = append(r.uiResolved, id)
}

func (r *recSink) TranscriptReset(_ string, rev int64) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.resets = append(r.resets, rev)
}

func (r *recSink) PlanResolved(id string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.planResolved = append(r.planResolved, id)
}

func (r *recSink) AgentStatus(id string, st apigen.AgentStatus) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.agentStatus = append(r.agentStatus, id+" "+string(st))
}

// stubOrbs 记录 Wake，Create 直接写一行 requested 的 orb。
type stubOrbs struct {
	nopOrbs
	behind atomic.Bool // 会话记录还没追平
	st     *store.Store
	wakes  chan string

	mu      sync.Mutex
	creates []OrbCreate
	deletes []string
	// claims 记录 ClaimPool 的调用；poolOrb 非空时第一次认领返回它（之后返回 false）。
	claims  []OrbCreate
	poolOrb string
	// feats 是 Features 报告的特性（按 orb id；种类同 nopOrbs 恒为 orb）。
	feats map[string][]string
	// linkGen 是 LinkGen 报告的代号。
	linkGen atomic.Uint64
	// boxStopped 是 BoxStopped 报告的结果（按 orb id）；wakeErr 是 Wake 的返回值。
	boxStopped map[string]bool
	wakeErr    error
	// beforeWakeIf 在 WakeIf 开事务之前调用（用例在这里插入变化）。
	beforeWakeIf func(orbID string)
	// mountErr 非 nil 时 MountLinked 返回它（M53，见 linked_test.go）。
	mountErr error
}

func (o *stubOrbs) FlushEntries(context.Context, string, string) (bool, error) {
	if o.behind.Load() {
		return false, nil
	}
	return false, orbs.ErrOrbdOutdated
}

func (o *stubOrbs) LinkGen(string) uint64 { return o.linkGen.Load() }

func (o *stubOrbs) Features(orbID string) (string, []string) {
	o.mu.Lock()
	defer o.mu.Unlock()
	return orbs.KindOrb, o.feats[orbID]
}

func (o *stubOrbs) ClaimPool(ctx context.Context, p OrbCreate) (db.Orb, bool) {
	o.mu.Lock()
	o.claims = append(o.claims, p)
	id := o.poolOrb
	o.poolOrb = ""
	o.mu.Unlock()
	if id == "" {
		return db.Orb{}, false
	}
	orb, err := o.st.Q.GetOrb(ctx, id)
	return orb, err == nil
}

func (o *stubOrbs) Wake(_ context.Context, id string) error {
	o.wakes <- id
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.wakeErr
}

// WakeIf 同真实服务：改状态、记事件与问 check 在一个写事务里，答应了才算一次唤醒。
func (o *stubOrbs) WakeIf(ctx context.Context, id string, check func(q *db.Queries) error) error {
	o.mu.Lock()
	hook := o.beforeWakeIf
	o.mu.Unlock()
	if hook != nil {
		hook(id)
	}
	if row, err := o.st.Q.GetOrb(ctx, id); err != nil {
		return err
	} else if row.LostAt != nil {
		return orbs.ErrOrbLost
	}
	err := o.st.Tx(ctx, func(q *db.Queries) error {
		if err := q.SetOrbState(ctx, db.SetOrbStateParams{State: "waking", StateChangedAt: time.Now().UnixMilli(), ID: id}); err != nil {
			return err
		}
		if err := check(q); err != nil {
			return err
		}
		return q.InsertOrbEvent(ctx, db.InsertOrbEventParams{OrbID: id, Ts: time.Now().UnixMilli(), FromState: "stopped", ToState: "waking", Detail: "{}"})
	})
	if err != nil {
		return err
	}
	return o.Wake(ctx, id)
}

// BoxStopped 报告 boxStopped 里登记的结果（M23 box 闸门）。
func (o *stubOrbs) BoxStopped(_ context.Context, id string) bool {
	o.mu.Lock()
	defer o.mu.Unlock()
	return o.boxStopped[id]
}

// Create 由后台流程（如分叉复制）调用：测试收尾取消服务 ctx 后插入会失败，返回错误而不是 panic 掉整个测试进程。
func (o *stubOrbs) Create(ctx context.Context, p OrbCreate) (db.Orb, error) {
	o.mu.Lock()
	o.creates = append(o.creates, p)
	o.mu.Unlock()
	id, err := createOrbRow(ctx, o.st, "requested")
	if err != nil {
		return db.Orb{}, err
	}
	return o.st.Q.GetOrb(ctx, id)
}

func (o *stubOrbs) Delete(_ context.Context, id string) error {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.deletes = append(o.deletes, id)
	return nil
}

// DeleteUnused 与 orbs.Service 同义：runner、协调 orb、助手的电脑或除 except 外仍有线程引用时不删。
func (o *stubOrbs) DeleteUnused(ctx context.Context, id, except string) (bool, error) {
	orb, err := o.st.Q.GetOrb(ctx, id)
	if err != nil {
		return false, err
	}
	if orbs.IsRunner(orb) || orb.Coordinator || orb.Computer != 0 || orb.Box != 0 {
		return false, nil
	}
	n, err := o.st.Q.CountOtherThreadsByOrb(ctx, db.CountOtherThreadsByOrbParams{OrbID: id, ExceptID: except})
	if err != nil || n > 0 {
		return false, err
	}
	return true, o.Delete(ctx, id)
}

type fixture struct {
	t    *testing.T
	ctx  context.Context
	st   *store.Store
	orbs *stubOrbs
	sink *recSink
	s    *Service
}

func newFixture(t *testing.T, cfg Config) *fixture {
	t.Helper()
	ctx := context.Background()
	dir := t.TempDir()
	st := storetest.Open(t, ctx, dir)
	t.Cleanup(func() { _ = st.Close() })
	o := &stubOrbs{st: st, wakes: make(chan string, 16)}
	cfg.DataDir = dir
	s := New(cfg, st, o)
	t.Cleanup(s.Close)
	sink := &recSink{}
	s.SetSink(sink)
	return &fixture{t: t, ctx: ctx, st: st, orbs: o, sink: sink, s: s}
}

var provOnce sync.Map // store → provider id

func mkOrbRow(ctx context.Context, st *store.Store, state string) string {
	id, err := createOrbRow(ctx, st, state)
	if err != nil {
		panic(err)
	}
	return id
}

func createOrbRow(ctx context.Context, st *store.Store, state string) (string, error) {
	prov, ok := provOnce.Load(st)
	if !ok {
		id := ids.New("prov")
		if err := st.Q.CreateProvider(ctx, db.CreateProviderParams{ID: id, Name: id, TokenHash: ids.Hash(id), CreatedAt: 1}); err != nil {
			return "", err
		}
		prov, _ = provOnce.LoadOrStore(st, id)
	}
	id := ids.Orb()
	if err := st.Q.CreateOrb(ctx, db.CreateOrbParams{ID: id, ProviderID: prov.(string), Type: "medium", Cpus: 4, MemoryMb: 8192, Image: "test",
		State: state, StateChangedAt: 1, TokenHash: ids.Hash("oot_" + id), CreatedAt: 1}); err != nil {
		return "", err
	}
	return id, nil
}

func (f *fixture) orb(state string) string { return mkOrbRow(f.ctx, f.st, state) }

func (f *fixture) setOrbState(id, state string) {
	require.NoError(f.t, f.st.Q.SetOrbState(f.ctx, db.SetOrbStateParams{State: state, StateChangedAt: time.Now().UnixMilli(), ID: id}))
}

// thread 在 orbID 上插入一个状态为 state 的线程并加载。
func (f *fixture) thread(orbID, state string) *thread {
	f.t.Helper()
	id := ids.Thread()
	require.NoError(f.t, f.st.Q.CreateThread(f.ctx, db.CreateThreadParams{Kind: "work", ID: id, OrbID: &orbID, TitleSource: "auto", State: state, SessionDir: sessionDirOf(id), CreatedAt: 1, UpdatedAt: 1}))
	t, err := f.s.get(f.ctx, id)
	require.NoError(f.t, err)
	return t
}

// fakeAgent 是不连 link 的 agent 流：send 只写进 out（容量 n；0 = 必定写不进）。
func fakeAgent(n int) *agentConn {
	return &agentConn{out: make(chan []byte, n), done: make(chan struct{})}
}

// attach 把假 agent 接到线程上并标为就绪。测试默认这个 agent 没有配置 advisor（已知），回合结束时不多发
// get_advisor_status；advisor_test.go 另行覆盖查询路径。
func attach(t *thread, a *agentConn, status apigen.AgentStatus) {
	t.mu.Lock()
	t.agent, t.agentStatus = a, status
	t.live.AgentReady()
	t.advisor.known = true
	t.mu.Unlock()
}

func sent(a *agentConn) []string {
	var out []string
	for {
		select {
		case b := <-a.out:
			out = append(out, string(b))
		default:
			return out
		}
	}
}

// afterMark 断言 frames 的第一帧是就绪时控制面发的 oryn_mark_session_start，返回其后的帧。
func afterMark(t *testing.T, frames []string) []string {
	t.Helper()
	require.NotEmpty(t, frames)
	typ, _, ok := frameHeader(json.RawMessage(frames[0]))
	require.True(t, ok, frames[0])
	require.Equal(t, "oryn_mark_session_start", typ, "就绪后写入 agent 流的第一帧")
	return frames[1:]
}

// respond 以 omp 应答回复 agent 流上的命令帧。
func (f *fixture) respond(t *thread, frame string, success bool, data string) {
	f.t.Helper()
	env, err := omprpc.ParseEnvelope([]byte(frame))
	require.NoError(f.t, err)
	var h struct {
		Type string `json:"type"`
	}
	require.NoError(f.t, json.Unmarshal([]byte(frame), &h))
	if data == "" {
		data = "null"
	}
	resp := fmt.Sprintf(`{"type":"response","id":%q,"command":%q,"success":%t,"data":%s}`, env.ID, h.Type, success, data)
	renv, err := omprpc.ParseEnvelope([]byte(resp))
	require.NoError(f.t, err)
	f.s.onResponse(f.ctx, t, renv, json.RawMessage(resp))
}

func (f *fixture) appendLines(t *thread, orbID, file string, base int64, lines ...string) (apigen.LinkCtlEntriesAppendResult, int64) {
	f.t.Helper()
	end := base
	for _, l := range lines {
		end += int64(len(l) + 1)
	}
	raw, _ := json.Marshal(apigen.LinkCtlEntriesAppendParams{ThreadID: t.id, File: file, BaseOffset: base, EndOffset: end, Lines: lines})
	res, err := f.s.onAppend(f.ctx, orbID, raw)
	require.NoError(f.t, err)
	return res.(apigen.LinkCtlEntriesAppendResult), end
}

func msgLine(id, parent, role string, ts int) string {
	p := "null"
	if parent != "" {
		p = fmt.Sprintf("%q", parent)
	}
	return fmt.Sprintf(`{"type":"message","id":%q,"parentId":%s,"message":{"role":%q,"content":"x","timestamp":%d}}`, id, p, role, ts)
}

// ---- CP7 / L1 ----

func TestRouteCommandStrictKeys(t *testing.T) {
	cases := map[string]string{
		`{"type":"prompt","message":"hi"}`:            RoutePass,
		`{"type":"login","Type":"prompt"}`:            RouteInvalidFrame, // Go 读出 prompt、omp 执行 login
		`{"TYPE":"prompt","type":"login"}`:            RouteInvalidFrame,
		`{"type":"prompt","ID":"x"}`:                  RouteInvalidFrame, // 注入 id 后 Go 与 omp 看到的 id 不同
		`{"type":"open_session"}`:                     RouteManaged,
		`{"type":"fork_from","entryId":"a"}`:          RouteUseOrynFork,
		`{"type":"extension_ui_response","id":"u-1"}`: RouteInvalidFrame, // 侧通道应答只走 ui.response
		`{"type":""}`:                                 RouteInvalidFrame,
		`[1]`:                                         RouteInvalidFrame,
	}
	for frame, want := range cases {
		got, _ := RouteCommand(json.RawMessage(frame))
		assert.Equal(t, want, got, frame)
	}
	for _, ok := range []string{`{"type":"extension_ui_response","id":"u","value":"a"}`, `{"type":"host_tool_result","id":"h","result":{}}`, `{"type":"host_uri_result","id":"h"}`} {
		_, _, valid := RouteSideChannel(json.RawMessage(ok))
		assert.True(t, valid, ok)
	}
	for _, bad := range []string{`{"type":"open_session","id":"u"}`, `{"type":"login","id":"x"}`, `{"type":"extension_ui_response"}`, `{"type":"extension_ui_response","id":"u","Type":"login"}`, `{"type":"extension_ui_response","id":7}`} {
		_, _, valid := RouteSideChannel(json.RawMessage(bad))
		assert.False(t, valid, bad)
	}
}

// ui.response 不能夹带普通命令绕过 Command 的托管检查（CP7）。
func TestUIResponseRejectsOrdinaryCommands(t *testing.T) {
	f := newFixture(t, Config{})
	orb := f.orb("ready")
	th := f.thread(orb, StateIdle)
	a := fakeAgent(8)
	attach(th, a, apigen.AgentStatusReady)
	for _, frame := range []string{`{"type":"open_session","id":"x","sessionDir":"/tmp"}`, `{"type":"login","id":"y"}`, `{"type":"fork_from","id":"z","entryId":"a"}`} {
		err := f.s.UIResponse(f.ctx, th.id, json.RawMessage(frame))
		var te *Error
		require.ErrorAs(t, err, &te, frame)
		assert.Equal(t, RouteInvalidFrame, te.Code)
	}
	assert.Empty(t, sent(a), "没有任何帧到达 agent")
	th.mu.Lock()
	assert.Empty(t, th.queue)
	th.mu.Unlock()
}

// ---- CP13 / OD1 ----

func pendingAsk(th *thread, id string) {
	th.mu.Lock()
	th.live.ApplyFrame(json.RawMessage(fmt.Sprintf(`{"type":"extension_ui_request","id":%q,"method":"select","options":["a"]}`, id)))
	th.mu.Unlock()
}

// 应答没能交给 agent 时请求保持待答、不广播 ui.resolved，重试可以成功（CP13）。
func TestUIResponseRetainedUntilDelivered(t *testing.T) {
	f := newFixture(t, Config{})
	orb := f.orb("ready")
	th := f.thread(orb, StateIdle)
	attach(th, fakeAgent(0), apigen.AgentStatusReady)
	pendingAsk(th, "ui-1")
	resp := json.RawMessage(`{"type":"extension_ui_response","id":"ui-1","value":"a"}`)

	err := f.s.UIResponse(f.ctx, th.id, resp)
	var te *Error
	require.ErrorAs(t, err, &te)
	assert.Equal(t, "agent_busy", te.Code)
	th.mu.Lock()
	assert.True(t, th.live.HasUI("ui-1"), "写不进 agent 流：请求仍待答")
	th.mu.Unlock()
	assert.Empty(t, f.sink.uiResolved)

	a := fakeAgent(4)
	attach(th, a, apigen.AgentStatusReady)
	require.NoError(t, f.s.UIResponse(f.ctx, th.id, resp))
	assert.Equal(t, []string{string(resp)}, sent(a))
	assert.Equal(t, []string{"ui-1"}, f.sink.uiResolved)
	require.ErrorIs(t, f.s.UIResponse(f.ctx, th.id, resp), ErrUIResolved)
}

// 没等到回执的客户端用同一个键重发：不重复下发，也不报「已被作答」；别的键照常被拒。快照带着受理过的键，刷新后也能确认。
func TestUIResponseKeyedReplay(t *testing.T) {
	f := newFixture(t, Config{})
	orb := f.orb("ready")
	th := f.thread(orb, StateIdle)
	a := fakeAgent(4)
	attach(th, a, apigen.AgentStatusReady)
	pendingAsk(th, "ui-1")
	pendingAsk(th, "ui-2")
	resp := json.RawMessage(`{"type":"extension_ui_response","id":"ui-1","value":"a"}`)
	other := json.RawMessage(`{"type":"extension_ui_response","id":"ui-2","value":"a"}`)

	require.NoError(t, f.answer(th, "key-mine", string(resp)))
	require.NoError(t, f.answer(th, "key-mine", string(resp)), "重发")
	require.ErrorIs(t, f.answer(th, "key-other", string(resp)), ErrUIResolved)
	require.ErrorIs(t, f.s.UIResponse(f.ctx, th.id, resp), ErrUIResolved)
	require.NoError(t, f.s.UIResponse(f.ctx, th.id, other))
	require.ErrorIs(t, f.s.UIResponse(f.ctx, th.id, other), ErrUIResolved, "没带键的重发照旧被拒")
	require.Error(t, f.answer(th, "short", string(resp)))
	assert.Equal(t, []string{string(resp), string(other)}, sent(a), "只下发一次")
	require.NoError(t, f.s.Subscribe(f.ctx, th.id, func(s Snapshot) {
		assert.Equal(t, []UIAnswer{{RequestID: "ui-1", Key: "key-mine"}, {RequestID: "ui-2"}}, s.Agent.AnsweredUI)
	}))
}

// agent 流已建立但仍在启动（扩展的 session_start 正等着对话框）：UI 应答直接写入流，而不是排队等 ready（OD1）。
func TestUIResponseReachesStartingAgent(t *testing.T) {
	f := newFixture(t, Config{})
	orb := f.orb("ready")
	th := f.thread(orb, StateIdle)
	a := fakeAgent(4)
	attach(th, a, apigen.AgentStatusStarting)
	pendingAsk(th, "ui-boot")
	resp := `{"type":"extension_ui_response","id":"ui-boot","value":"a"}`
	require.NoError(t, f.s.UIResponse(f.ctx, th.id, json.RawMessage(resp)))
	assert.Equal(t, []string{resp}, sent(a))
	th.mu.Lock()
	assert.Empty(t, th.queue)
	th.mu.Unlock()
}

// ---- CP6 ----

// 叶子与条目、游标同一事务提交：事务提交之后的任何失败（这里让之后的写全部因 ctx 取消而失败）都不会让库里的叶子落后。
func TestIngestCommitsLeafWithEntries(t *testing.T) {
	f := newFixture(t, Config{})
	orb := f.orb("ready")
	th := f.thread(orb, StateIdle)
	ctx, cancel := context.WithCancel(f.ctx)
	f.s.afterIngestCommit = cancel
	raw, _ := json.Marshal(apigen.LinkCtlEntriesAppendParams{ThreadID: th.id, File: "main.jsonl", BaseOffset: 0, EndOffset: 10,
		Lines: []string{msgLine("u1", "", "user", 1), msgLine("a1", "u1", "assistant", 2)}})
	res, err := f.s.onAppend(ctx, orb, raw)
	require.NoError(t, err)
	assert.True(t, res.(apigen.LinkCtlEntriesAppendResult).Accepted)
	row, err := f.st.Q.GetThread(f.ctx, th.id)
	require.NoError(t, err)
	require.NotNil(t, row.LeafEntryID)
	assert.Equal(t, "a1", *row.LeafEntryID)
	require.NotNil(t, row.LastMessageAt)
	cur, err := f.st.Q.GetEntryCursor(f.ctx, db.GetEntryCursorParams{ThreadID: th.id, File: "main.jsonl"})
	require.NoError(t, err)
	assert.Equal(t, int64(10), cur.ByteOffset)
}

// last_prompt_at 只随用户消息推进：agent 的回复与工具结果只推进 last_message_at（侧栏按前者排序，不随工具调用重排）。
func TestIngestLastPromptOnlyOnUserMessage(t *testing.T) {
	f := newFixture(t, Config{})
	orb := f.orb("ready")
	th := f.thread(orb, StateIdle)
	row := func() db.Thread {
		t.Helper()
		r, err := f.st.Q.GetThread(f.ctx, th.id)
		require.NoError(t, err)
		return r
	}
	line := func(id, parent, role, ts string) string {
		p := "null"
		if parent != "" {
			p = fmt.Sprintf("%q", parent)
		}
		return fmt.Sprintf(`{"type":"message","id":%q,"parentId":%s,"timestamp":%q,"message":{"role":%q,"content":"x"}}`, id, p, ts, role)
	}
	_, end := f.appendLines(th, orb, "main.jsonl", 0, line("u1", "", "user", "2026-11-12T10:00:00.000Z"))
	first := row()
	require.NotNil(t, first.LastPromptAt)
	assert.Equal(t, int64(1794477600000), *first.LastPromptAt)

	f.appendLines(th, orb, "main.jsonl", end,
		line("a1", "u1", "assistant", "2026-11-12T10:01:00.000Z"), line("r1", "a1", "toolResult", "2026-11-12T10:02:00.000Z"))
	after := row()
	assert.Equal(t, int64(1794477600000), *after.LastPromptAt, "agent 的消息不推进 last_prompt_at")
	assert.Equal(t, int64(1794477720000), *after.LastMessageAt)
}

func TestIngestOwnerSkillTimes(t *testing.T) {
	f := newFixture(t, Config{})
	orb := f.orb("ready")
	th := f.thread(orb, StateIdle)
	var end int64
	for i, tc := range []struct {
		attribution, args string
		want              int64
	}{
		{"user", "记住茶不加糖", 1794477600000},
		{"agent", "后台加载", 1794477600000},
		{"user", "[Oryn scheduled run 3 · automatic] 跑日报", 1794477600000},
		{"user", " [Oryn GitHub event] 评论", 1794477600000},
		{"user", "", 1794477840000},
		{"user", "<system-reminder>记住提醒</system-reminder>[Oryn email]\n记住邮件", 1794477840000},
		{"user", "<system-reminder>提醒</system-reminder>主人补充", 1794477960000},
	} {
		parent := "null"
		if i > 0 {
			parent = fmt.Sprintf(`"s%d"`, i-1)
		}
		line := fmt.Sprintf(`{"type":"custom_message","customType":"skill-prompt","attribution":%q,"details":{"name":"review","args":%q},"id":"s%d","parentId":%s,"timestamp":"2026-11-12T10:0%d:00.000Z"}`, tc.attribution, tc.args, i, parent, i)
		_, end = f.appendLines(th, orb, "main.jsonl", end, line)
		r, err := f.st.Q.GetThread(f.ctx, th.id)
		require.NoError(t, err)
		assert.Equal(t, &tc.want, r.LastMessageAt, "第 %d 条：不等回复就能扫描", i)
		assert.Equal(t, &tc.want, r.LastPromptAt, "第 %d 条：只有主人运行技能才重排", i)
	}
}

// ---- CP2（实时入库路径） ----

// 一次入库超过一批时，每批的 lastSeq 只到该批覆盖的 seq。
func TestLiveEntriesBatchCursor(t *testing.T) {
	f := newFixture(t, Config{})
	orb := f.orb("ready")
	th := f.thread(orb, StateIdle)
	lines := make([]string, 450)
	for i := range lines {
		parent := ""
		if i > 0 {
			parent = fmt.Sprintf("e%03d", i-1)
		}
		lines[i] = msgLine(fmt.Sprintf("e%03d", i), parent, "user", i+1)
	}
	res, _ := f.appendLines(th, orb, "main.jsonl", 0, lines...)
	require.True(t, res.Accepted)
	require.Len(t, f.sink.entries, 3)
	for _, c := range f.sink.entries {
		assert.Equal(t, c.seqs[len(c.seqs)-1], c.lastSeq, "lastSeq = 本批覆盖到的最大 seq")
	}
	assert.Equal(t, []int64{200, 400, 450}, []int64{f.sink.entries[0].lastSeq, f.sink.entries[1].lastSeq, f.sink.entries[2].lastSeq})
}

// ---- CP11 ----

// 会话文件重写：reset_done 删除旧行后转录版本加一并广播，叶子随被删条目改指剩余的最新主会话条目。
func TestResetDoneBumpsTranscriptRev(t *testing.T) {
	f := newFixture(t, Config{})
	orb := f.orb("ready")
	th := f.thread(orb, StateIdle)
	u1, a1 := msgLine("u1", "", "user", 1), msgLine("a1", "u1", "assistant", 2)
	f.appendLines(th, orb, "main.jsonl", 0, u1, a1)
	file := func(v any) json.RawMessage {
		b, _ := json.Marshal(v)
		return b
	}
	f.s.onReset(f.ctx, orb, file(apigen.LinkCtlEntriesResetParams{ThreadID: th.id, File: "main.jsonl"}))
	res, _ := f.appendLines(th, orb, "main.jsonl", 0, u1)
	require.True(t, res.Accepted)
	f.s.onResetDone(f.ctx, orb, file(apigen.LinkCtlEntriesResetDoneParams{ThreadID: th.id, File: "main.jsonl"}))

	assert.Equal(t, []int64{1}, f.sink.resets)
	row, err := f.st.Q.GetThread(f.ctx, th.id)
	require.NoError(t, err)
	assert.Equal(t, int64(1), row.TranscriptRev)
	require.NotNil(t, row.LeafEntryID)
	assert.Equal(t, "u1", *row.LeafEntryID, "叶子 a1 被删除后改指 u1")
	var snap Snapshot
	require.NoError(t, f.s.Subscribe(f.ctx, th.id, func(s Snapshot) { snap = s }))
	assert.Equal(t, int64(1), snap.TranscriptRev)
	rows, err := f.st.Q.ListEntriesAfter(f.ctx, db.ListEntriesAfterParams{ThreadID: th.id, AfterSeq: 0, Limit: 10})
	require.NoError(t, err)
	require.Len(t, rows, 1)
	assert.Equal(t, "u1", rows[0].EntryID)
}

// ---- CP8 ----

// 冻结闸门：commit 在持有线程锁时执行；commit 之后到达的命令看到的是冻结中的 orb——排队并唤醒，不写入即将暂停的流。
func TestTryQuiesceSerializesAdmission(t *testing.T) {
	f := newFixture(t, Config{})
	orb := f.orb("ready")
	th := f.thread(orb, StateIdle)
	a := fakeAgent(8)
	attach(th, a, apigen.AgentStatusReady)
	require.Equal(t, "ready", f.s.orbState(orb))

	ok := f.s.TryQuiesce(orb, func() bool {
		assert.False(t, th.mu.TryLock(), "commit 期间线程锁被闸门持有，命令无法准入")
		f.setOrbState(orb, "freezing") // orbs 的 ready → freezing CAS
		return true
	})
	require.True(t, ok)

	require.NoError(t, f.s.Command(f.ctx, th.id, json.RawMessage(`{"type":"prompt","message":"late"}`), func(json.RawMessage) {}))
	assert.Empty(t, sent(a), "命令不得写进即将冻结的 agent 流")
	th.mu.Lock()
	assert.Len(t, th.queue, 1)
	th.mu.Unlock()
	select {
	case id := <-f.orbs.wakes:
		assert.Equal(t, orb, id)
	case <-time.After(5 * time.Second):
		t.Fatal("排队的命令没有唤醒 orb")
	}

	// 有待发命令时不静止：commit 不被调用
	called := false
	assert.False(t, f.s.TryQuiesce(orb, func() bool { called = true; return true }))
	assert.False(t, called)
}

// ---- CP9 ----

func TestOrbEventSeqDropsStale(t *testing.T) {
	f := newFixture(t, Config{})
	orb := f.orb("ready")
	f.thread(orb, StateIdle)
	ev := func(to string, seq int64) OrbEvent {
		return OrbEvent{OrbID: orb, Kind: OrbEventState, To: to, Seq: seq}
	}
	f.s.handleOrbEvent(f.ctx, ev("ready", 5))
	assert.Equal(t, "ready", f.s.orbState(orb))
	f.s.handleOrbEvent(f.ctx, ev("frozen", 3)) // 更早提交、迟到的事件
	assert.Equal(t, "ready", f.s.orbState(orb), "过时的状态事件被丢弃")
	f.s.handleOrbEvent(f.ctx, ev("freezing", 6))
	assert.Equal(t, "freezing", f.s.orbState(orb))
}

// ---- CP10 ----

// 重启时线程正忙：加载后保持 working 且不算静止，直到 get_state 给出权威值。
func TestReloadedBusyThreadRestoredFromGetState(t *testing.T) {
	for _, tc := range []struct {
		name, data string
		working    bool
	}{
		{"still-streaming", `{"isStreaming":true,"isSettled":false}`, true},
		{"finished-meanwhile", `{"isStreaming":false,"isSettled":true}`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t, Config{})
			orb := f.orb("ready")
			th := f.thread(orb, StateWorking)
			a := fakeAgent(8)
			attach(th, a, apigen.AgentStatusReady)
			th.mu.Lock()
			assert.Equal(t, StateWorking, f.s.status(th), "重启前的 agent_start 不会重放：按库里的状态保持 working")
			assert.False(t, th.quiescentLocked(), "get_state 之前不静止")
			f.s.refreshStateLocked(th)
			th.mu.Unlock()
			frames := sent(a)
			require.Len(t, frames, 1)
			require.True(t, strings.Contains(frames[0], `"get_state"`))
			f.respond(th, frames[0], true, tc.data)
			th.mu.Lock()
			defer th.mu.Unlock()
			if tc.working {
				assert.Equal(t, StateWorking, f.s.status(th))
				assert.False(t, th.quiescentLocked())
			} else {
				assert.Equal(t, StateIdle, f.s.status(th))
				assert.True(t, th.quiescentLocked())
			}
		})
	}
}

// ---- CP14 ----

// 冻结的 orb 上 agent 流与 ready 状态仍在：focus 也要唤醒。
func TestFocusWakesFrozenOrb(t *testing.T) {
	f := newFixture(t, Config{WakeOnFocus: true})
	orb := f.orb("frozen")
	th := f.thread(orb, StateIdle)
	attach(th, fakeAgent(8), apigen.AgentStatusReady)
	f.s.Focus(f.ctx, "conn-1", th.id)
	select {
	case id := <-f.orbs.wakes:
		assert.Equal(t, orb, id)
	case <-time.After(5 * time.Second):
		t.Fatal("focus 没有唤醒冻结的 orb")
	}
}

// 以 WakeOnFocus=false 构造，运行时 SetWakeOnFocus(true)（控制面运维参数）之后 focus 会唤醒。
func TestFocusWakesAfterSetWakeOnFocus(t *testing.T) {
	f := newFixture(t, Config{})
	f.s.SetWakeOnFocus(true)
	orb := f.orb("frozen")
	th := f.thread(orb, StateIdle)
	attach(th, fakeAgent(8), apigen.AgentStatusReady)
	f.s.Focus(f.ctx, "conn-1", th.id)
	select {
	case id := <-f.orbs.wakes:
		assert.Equal(t, orb, id)
	case <-time.After(5 * time.Second):
		t.Fatal("focus 没有唤醒冻结的 orb")
	}
}

// 停机的 orb 冷启动代价高：focus 不唤醒（只读浏览走 offline fs），发消息照常唤醒。
func TestFocusSkipsStoppedOrb(t *testing.T) {
	for _, st := range []string{"stopping", "stopped"} {
		t.Run(st, func(t *testing.T) {
			f := newFixture(t, Config{WakeOnFocus: true})
			orb := f.orb(st)
			th := f.thread(orb, StateIdle)
			f.s.Focus(f.ctx, "conn-1", th.id)
			select {
			case id := <-f.orbs.wakes:
				t.Fatalf("focus 唤醒了停机的 orb %s", id)
			case <-time.After(300 * time.Millisecond):
			}
			require.NoError(t, f.s.Command(f.ctx, th.id, json.RawMessage(`{"type":"prompt","message":"hi"}`), noReply))
			select {
			case id := <-f.orbs.wakes:
				assert.Equal(t, orb, id)
			case <-time.After(5 * time.Second):
				t.Fatal("发消息没有唤醒停机的 orb")
			}
		})
	}
}

// ---- W7 ----

func TestPlanApprovalBroadcastsResolved(t *testing.T) {
	f := newFixture(t, Config{})
	orb := f.orb("ready")
	th := f.thread(orb, StateIdle)
	a := fakeAgent(8)
	attach(th, a, apigen.AgentStatusReady)
	th.mu.Lock()
	th.live.ApplyFrame(json.RawMessage(`{"type":"plan_proposal","plan":"x"}`))
	th.mu.Unlock()
	require.NoError(t, f.s.Command(f.ctx, th.id, json.RawMessage(`{"type":"plan_approval","approved":false,"feedback":"no"}`), func(json.RawMessage) {}))
	frames := sent(a)
	require.Len(t, frames, 1)
	f.respond(th, frames[0], false, "")
	assert.Empty(t, f.sink.planResolved, "失败的批准不清除提案")
	require.NoError(t, f.s.Command(f.ctx, th.id, json.RawMessage(`{"type":"plan_approval","approved":true,"option":"execute"}`), func(json.RawMessage) {}))
	frames = sent(a)
	require.Len(t, frames, 1)
	f.respond(th, frames[0], true, "")
	assert.Equal(t, []string{th.id}, f.sink.planResolved)
	th.mu.Lock()
	assert.Nil(t, th.live.PlanProposal)
	th.mu.Unlock()
}

// ---- CP5 ----

// 已受理的首条提示词（含图片）与线程行同事务落库；重启后重新排队；agent 应答后才清除。
func TestStartupPromptSurvivesRestart(t *testing.T) {
	f := newFixture(t, Config{})
	img := apigen.ImageContent{Type: "image", Data: "aGVsbG8=", MimeType: "image/png"}
	out, err := f.s.Create(f.ctx, CreateParams{Prompt: "durable hello", Images: []apigen.ImageContent{img}, Title: "named"})
	require.NoError(t, err)
	row, err := f.st.Q.GetThread(f.ctx, out.ID)
	require.NoError(t, err)
	require.NotEmpty(t, row.StartupFrames, "应答之前首批命令已落库")

	// 模拟控制面重启：同一数据库上的新服务
	f.s.Close()
	s2 := New(Config{DataDir: t.TempDir()}, f.st, f.orbs)
	t.Cleanup(s2.Close)
	th, err := s2.get(f.ctx, out.ID)
	require.NoError(t, err)
	a := fakeAgent(8)
	attach(th, a, apigen.AgentStatusReady)
	th.mu.Lock()
	require.Len(t, th.queue, 2)
	s2.onReadyLocked(f.ctx, th)
	th.mu.Unlock()
	frames := afterMark(t, sent(a))
	require.GreaterOrEqual(t, len(frames), 2)
	assert.Contains(t, frames[0], `"durable hello"`)
	assert.Contains(t, frames[0], `"aGVsbG8="`)
	assert.Contains(t, frames[1], `"set_session_name"`)

	f2 := &fixture{t: t, ctx: f.ctx, st: f.st, s: s2}
	f2.respond(th, frames[0], true, `{"agentInvoked":true}`)
	row, err = f.st.Q.GetThread(f.ctx, out.ID)
	require.NoError(t, err)
	assert.Empty(t, row.StartupFrames, "agent 应答 prompt 后清除")
}

// agent 派出线程的占位标题：title_source 仍为 auto、不发 set_session_name，omp 的自动标题能取代它。
func TestProvisionalTitleYieldsToAutoTitle(t *testing.T) {
	f := newFixture(t, Config{})
	out, err := f.s.Create(f.ctx, CreateParams{Prompt: "hello", Title: "Core gui stability", TitleProvisional: true})
	require.NoError(t, err)
	row, err := f.st.Q.GetThread(f.ctx, out.ID)
	require.NoError(t, err)
	assert.Equal(t, "Core gui stability", row.Title)
	assert.Equal(t, "auto", row.TitleSource)
	assert.NotContains(t, string(row.StartupFrames), "set_session_name")

	n, err := f.st.Q.SetThreadAutoTitle(f.ctx, db.SetThreadAutoTitleParams{Title: "GUI: 提升 Core GUI 稳定性", UpdatedAt: 2, ID: out.ID})
	require.NoError(t, err)
	assert.EqualValues(t, 1, n)
}

// 重启前 prompt 已被 agent 接收（主会话里已有消息）：不重发，免得执行两遍。
func TestStartupPromptNotRepeatedWhenDelivered(t *testing.T) {
	f := newFixture(t, Config{})
	out, err := f.s.Create(f.ctx, CreateParams{Prompt: "once"})
	require.NoError(t, err)
	row, err := f.st.Q.GetThread(f.ctx, out.ID)
	require.NoError(t, err)
	f.s.Close()
	_, err = f.st.Q.UpsertEntry(f.ctx, db.UpsertEntryParams{ThreadID: out.ID, File: "s.jsonl", EntryID: "u1", Type: "message", Payload: []byte(msgLine("u1", "", "user", 1))})
	require.NoError(t, err)
	s2 := New(Config{DataDir: t.TempDir()}, f.st, f.orbs)
	t.Cleanup(s2.Close)
	th, err := s2.get(f.ctx, row.ID)
	require.NoError(t, err)
	th.mu.Lock()
	assert.Empty(t, th.queue)
	th.mu.Unlock()
	row, err = f.st.Q.GetThread(f.ctx, out.ID)
	require.NoError(t, err)
	assert.Empty(t, row.StartupFrames)
}

// 冻结已提交时就绪的 agent 不收命令（排队并请求唤醒）；orb 回到 ready 时排队的命令随状态事件下发，
// 即使 agent 不会再次上报就绪（orbd 的 agent.start 对在跑的 agent 幂等、不重发 ready）。
func TestQueuedCommandsFlushedWhenOrbResumes(t *testing.T) {
	f := newFixture(t, Config{})
	orb := f.orb("freezing")
	th := f.thread(orb, StateIdle)
	a := fakeAgent(8)
	th.mu.Lock()
	th.queue = append(th.queue, []byte(`{"id":"q1","type":"prompt","message":"queued"}`))
	th.mu.Unlock()
	attach(th, a, apigen.AgentStatusReady)
	th.mu.Lock()
	f.s.onReadyLocked(f.ctx, th)
	th.mu.Unlock()
	assert.Empty(t, sent(a), "冻结中不下发")
	select {
	case <-f.orbs.wakes:
	case <-time.After(5 * time.Second):
		t.Fatal("排队的命令没有请求唤醒")
	}

	f.setOrbState(orb, "ready")
	f.s.handleOrbEvent(f.ctx, OrbEvent{OrbID: orb, Kind: OrbEventState, From: "resuming", To: "ready", Seq: 9})
	frames := afterMark(t, sent(a))
	require.NotEmpty(t, frames)
	assert.Contains(t, frames[0], `"queued"`)
}

// orbd 为写进已退出进程的命令合成的「未送达」失败不是 agent 的确认：首条提示词重新排队、持久化记录保留，
// 重启后的进程就绪时再发；真正的应答之后才清除。
func TestStartupPromptRequeuedWhenUndelivered(t *testing.T) {
	f := newFixture(t, Config{})
	out, err := f.s.Create(f.ctx, CreateParams{Prompt: "bounce"})
	require.NoError(t, err)
	th, err := f.s.get(f.ctx, out.ID)
	require.NoError(t, err)
	a := fakeAgent(8)
	attach(th, a, apigen.AgentStatusReady)
	th.mu.Lock()
	f.s.onReadyLocked(f.ctx, th)
	th.mu.Unlock()
	frames := afterMark(t, sent(a))
	require.NotEmpty(t, frames)
	require.Contains(t, frames[0], `"bounce"`)

	env, err := omprpc.ParseEnvelope([]byte(frames[0]))
	require.NoError(t, err)
	resp := fmt.Sprintf(`{"type":"response","id":%q,"command":"prompt","success":false,"error":%q}`, env.ID, undeliveredError)
	renv, err := omprpc.ParseEnvelope([]byte(resp))
	require.NoError(t, err)
	f.s.onResponse(f.ctx, th, renv, json.RawMessage(resp))
	assert.Empty(t, sent(a), "不立即重写到已退出的进程")
	th.mu.Lock()
	require.Len(t, th.queue, 1)
	assert.Contains(t, string(th.queue[0]), `"bounce"`)
	th.mu.Unlock()
	row, err := f.st.Q.GetThread(f.ctx, out.ID)
	require.NoError(t, err)
	assert.NotEmpty(t, row.StartupFrames, "未送达：持久化记录保留")

	// 重启后的进程就绪
	th.mu.Lock()
	f.s.onReadyLocked(f.ctx, th)
	th.mu.Unlock()
	frames = afterMark(t, sent(a))
	require.NotEmpty(t, frames)
	require.Contains(t, frames[0], `"bounce"`)
	f.respond(th, frames[0], true, `{"agentInvoked":true}`)
	row, err = f.st.Q.GetThread(f.ctx, out.ID)
	require.NoError(t, err)
	assert.Empty(t, row.StartupFrames)
}

// B7：switch_leaf / navigate_tree 成功且叶子离开了受理时的位置 → 与转录重写同一条路径：叶子与转录版本同事务落库、
// 广播 transcript.reset；叶子没动、应答失败或未知条目都不递增。分支摘要先于应答入库（叶子已是新条目）也算切换。
// navigate_tree 的应答按 omp 真实形状（RpcNavigateTreeResult，无 activeLeafId）：成功后控制面发内部 get_tree 取叶子。
func TestLeafSwitchBumpsTranscriptRev(t *testing.T) {
	f := newFixture(t, Config{})
	orb := f.orb("ready")
	th := f.thread(orb, StateIdle)
	a := fakeAgent(8)
	attach(th, a, apigen.AgentStatusReady)
	u1, a1 := msgLine("u1", "", "user", 1), msgLine("a1", "u1", "assistant", 2)
	_, end := f.appendLines(th, orb, "main.jsonl", 0, u1, a1)

	var replies []string
	cmd := func(typ, entry string, success bool, data string) {
		t.Helper()
		require.NoError(t, f.s.Command(f.ctx, th.id, json.RawMessage(fmt.Sprintf(`{"type":%q,"entryId":%q}`, typ, entry)), func(r json.RawMessage) { replies = append(replies, string(r)) }))
		frames := sent(a)
		require.Len(t, frames, 1)
		f.respond(th, frames[0], success, data)
	}
	// leafQuery 断言 navigate_tree 应答后控制面发出了内部 get_tree，并以给定叶子应答它
	leafQuery := func(leaf string) {
		t.Helper()
		frames := sent(a)
		require.Len(t, frames, 1)
		require.Contains(t, frames[0], `"type":"get_tree"`)
		f.respond(th, frames[0], true, fmt.Sprintf(`{"tree":[],"leafId":%q}`, leaf))
	}
	rowState := func() (int64, string) {
		row, err := f.st.Q.GetThread(f.ctx, th.id)
		require.NoError(t, err)
		require.NotNil(t, row.LeafEntryID)
		return row.TranscriptRev, *row.LeafEntryID
	}

	cmd("switch_leaf", "u1", true, `{"cancelled":false,"activeLeafId":"u1"}`)
	assert.Equal(t, []int64{1}, f.sink.resets)
	rev, leaf := rowState()
	assert.Equal(t, int64(1), rev)
	assert.Equal(t, "u1", leaf)
	var snap Snapshot
	require.NoError(t, f.s.Subscribe(f.ctx, th.id, func(s Snapshot) { snap = s }))
	assert.Equal(t, int64(1), snap.TranscriptRev)
	require.NotNil(t, snap.LeafEntryID)
	assert.Equal(t, "u1", *snap.LeafEntryID)

	// 叶子没动 / 应答失败：不递增
	cmd("navigate_tree", "u1", true, `{"cancelled":false}`)
	leafQuery("u1")
	cmd("switch_leaf", "zz", false, "")
	assert.Equal(t, []int64{1}, f.sink.resets)

	// cancelled / aborted / 失败的 navigate_tree：叶子没动，不发查询
	cmd("navigate_tree", "a1", true, `{"cancelled":true}`)
	cmd("navigate_tree", "a1", true, `{"cancelled":false,"aborted":true}`)
	cmd("navigate_tree", "zz", false, "")
	assert.Empty(t, sent(a), "未移动的 navigate_tree 不查询叶子")
	assert.Equal(t, []int64{1}, f.sink.resets)

	// 无新条目的 navigate_tree（真实应答不带叶子）：发起方立即收到原样应答，查询应答到达后才切换叶子并递增
	replies = nil
	cmd("navigate_tree", "a1", true, `{"cancelled":false}`)
	require.Len(t, replies, 1, "发起方在 navigate_tree 应答到达时即收到，不等内部查询")
	assert.Contains(t, replies[0], `"command":"navigate_tree"`)
	assert.Equal(t, []int64{1}, f.sink.resets, "查询应答前不改叶子")
	leafQuery("a1")
	assert.Len(t, replies, 1, "内部 get_tree 的应答不交给发起方")
	assert.Equal(t, []int64{1, 2}, f.sink.resets)
	rev, leaf = rowState()
	assert.Equal(t, int64(2), rev)
	assert.Equal(t, "a1", leaf)

	// 带摘要的跳转：应答前摘要条目已入库并成为叶子；相对受理时的叶子（a1）仍是切换
	require.NoError(t, f.s.Command(f.ctx, th.id, json.RawMessage(`{"type":"navigate_tree","entryId":"u1","summarize":true}`), func(json.RawMessage) {}))
	frames := sent(a)
	require.Len(t, frames, 1)
	f.appendLines(th, orb, "main.jsonl", end, `{"type":"branch_summary","id":"bs","parentId":"u1","summary":"s"}`)
	f.respond(th, frames[0], true, `{"cancelled":false}`)
	leafQuery("bs")
	assert.Equal(t, []int64{1, 2, 3}, f.sink.resets)
	rev, leaf = rowState()
	assert.Equal(t, int64(3), rev)
	assert.Equal(t, "bs", leaf)
}

// 回退到根上的用户消息之前：Core 的 switch_leaf 应答省略 activeLeafId（叶子为 null），navigate_tree 后的 get_tree 回
// leafId:null。两者都是明确的空分支——叶子记为 ""（不是表示未知的 NULL）、转录版本递增并广播；之后的新消息从根
// 分叉，旧分支的条目仍在库里。reopenAsk（叶子没动）不算。
func TestLeafSwitchToRootIsEmptyBranch(t *testing.T) {
	f := newFixture(t, Config{})
	orb := f.orb("ready")
	th := f.thread(orb, StateIdle)
	a := fakeAgent(8)
	attach(th, a, apigen.AgentStatusReady)
	_, end := f.appendLines(th, orb, "main.jsonl", 0, msgLine("u1", "", "user", 1), msgLine("a1", "u1", "assistant", 2))

	cmd := func(typ, entry, data string) {
		t.Helper()
		require.NoError(t, f.s.Command(f.ctx, th.id, json.RawMessage(fmt.Sprintf(`{"type":%q,"entryId":%q}`, typ, entry)), func(json.RawMessage) {}))
		frames := sent(a)
		require.Len(t, frames, 1)
		f.respond(th, frames[0], true, data)
	}
	rowLeaf := func() *string {
		t.Helper()
		row, err := f.st.Q.GetThread(f.ctx, th.id)
		require.NoError(t, err)
		return row.LeafEntryID
	}

	// 要先重开 ask 的应答也不带 activeLeafId，但叶子没动
	cmd("switch_leaf", "u1", `{"cancelled":false,"reopenAsk":{"toolCallId":"c","html":"<p>"}}`)
	assert.Empty(t, f.sink.resets)
	assert.Equal(t, "a1", *rowLeaf())

	cmd("switch_leaf", "u1", `{"cancelled":false,"editorText":"x"}`)
	assert.Equal(t, []int64{1}, f.sink.resets)
	require.NotNil(t, rowLeaf(), "空分支不能存成表示未知的 NULL")
	assert.Equal(t, "", *rowLeaf())
	var snap Snapshot
	require.NoError(t, f.s.Subscribe(f.ctx, th.id, func(s Snapshot) { snap = s }))
	require.NotNil(t, snap.LeafEntryID)
	assert.Equal(t, "", *snap.LeafEntryID)

	// 新消息从根分叉：叶子跟到新条目，旧分支仍在
	f.appendLines(th, orb, "main.jsonl", end, msgLine("u2", "", "user", 3), msgLine("a2", "u2", "assistant", 4))
	assert.Equal(t, "a2", *rowLeaf())
	rows, err := f.st.Q.ListEntriesAfter(f.ctx, db.ListEntriesAfterParams{ThreadID: th.id, AfterSeq: 0, Limit: 100})
	require.NoError(t, err)
	var got []string
	for _, r := range rows {
		got = append(got, r.EntryID)
	}
	assert.Subset(t, got, []string{"u1", "a1", "u2", "a2"})

	// navigate_tree 退到根之前：内部 get_tree 回 leafId:null
	cmd("navigate_tree", "u2", `{"cancelled":false}`)
	frames := sent(a)
	require.Len(t, frames, 1)
	require.Contains(t, frames[0], `"type":"get_tree"`)
	f.respond(th, frames[0], true, `{"tree":[],"leafId":null}`)
	assert.Equal(t, []int64{1, 2}, f.sink.resets)
	assert.Equal(t, "", *rowLeaf())
}

// Core 落盘 oryn-leaf 后、RPC 应答前崩溃：entries.append 入库时同事务把 leaf 与 transcript_rev 一起推进并广播
// transcript.reset；正常路径下（marker 先于应答，或应答先于 marker）只推进一次、不重复广播；不移走叶子的
// 离分支条目（同批 [u3, model_usage{activeLeafId:u3}]）不升版本。
func TestOffBranchLeafMarkerBumpsRevAndDedups(t *testing.T) {
	f := newFixture(t, Config{})
	orb := f.orb("ready")
	th := f.thread(orb, StateIdle)
	a := fakeAgent(8)
	attach(th, a, apigen.AgentStatusReady)
	_, end := f.appendLines(th, orb, "main.jsonl", 0,
		msgLine("u1", "", "user", 1),
		msgLine("a1", "u1", "assistant", 2),
		msgLine("u2", "a1", "user", 3),
		msgLine("a2", "u2", "assistant", 4),
	)
	rowState := func() (int64, string) {
		t.Helper()
		row, err := f.st.Q.GetThread(f.ctx, th.id)
		require.NoError(t, err)
		require.NotNil(t, row.LeafEntryID)
		return row.TranscriptRev, *row.LeafEntryID
	}
	marker := func(id, leaf string) string {
		if leaf == "" {
			return fmt.Sprintf(`{"type":"custom","customType":"oryn-leaf","id":%q,"parentId":null,"activeLeafId":null}`, id)
		}
		return fmt.Sprintf(`{"type":"custom","customType":"oryn-leaf","id":%q,"parentId":%q,"activeLeafId":%q}`, id, leaf, leaf)
	}

	// 1. marker 入库后、RPC 应答前崩溃（永远收不到 switch_leaf 应答）：leaf 与 transcript_rev 均已推进并广播 reset
	require.NoError(t, f.s.Command(f.ctx, th.id, json.RawMessage(`{"type":"switch_leaf","entryId":"u2"}`), func(json.RawMessage) {}))
	require.Len(t, sent(a), 1)
	_, end = f.appendLines(th, orb, "main.jsonl", end, marker("lf1", "a1"))
	f.s.onAgentStatus(f.ctx, orb, json.RawMessage(fmt.Sprintf(`{"threadId":%q,"status":"exited"}`, th.id)))
	rev, leaf := rowState()
	assert.Equal(t, int64(1), rev)
	assert.Equal(t, "a1", leaf)
	assert.Equal(t, []int64{1}, f.sink.resets)

	// 重新挂上 agent，测正常路径去重
	a = fakeAgent(8)
	attach(th, a, apigen.AgentStatusReady)

	// 2. marker 先于 switch_leaf 应答到达（退到根前空分支）：rev 只升一次
	require.NoError(t, f.s.Command(f.ctx, th.id, json.RawMessage(`{"type":"switch_leaf","entryId":"u1"}`), func(json.RawMessage) {}))
	frames := sent(a)
	require.Len(t, frames, 1)
	_, end = f.appendLines(th, orb, "main.jsonl", end, marker("lf2", ""))
	f.respond(th, frames[0], true, `{"cancelled":false,"editorText":"x"}`)
	rev, leaf = rowState()
	assert.Equal(t, int64(2), rev)
	assert.Equal(t, "", leaf)
	assert.Equal(t, []int64{1, 2}, f.sink.resets)

	// 3. switch_leaf 应答先于 marker 到达：rev 也只升一次
	require.NoError(t, f.s.Command(f.ctx, th.id, json.RawMessage(`{"type":"switch_leaf","entryId":"a2"}`), func(json.RawMessage) {}))
	frames = sent(a)
	require.Len(t, frames, 1)
	f.respond(th, frames[0], true, `{"cancelled":false,"activeLeafId":"a2"}`)
	_, end = f.appendLines(th, orb, "main.jsonl", end, marker("lf3", "a2"))
	rev, leaf = rowState()
	assert.Equal(t, int64(3), rev)
	assert.Equal(t, "a2", leaf)
	assert.Equal(t, []int64{1, 2, 3}, f.sink.resets)

	// 4. marker 先于 navigate_tree + get_tree 到达：rev 只升一次
	require.NoError(t, f.s.Command(f.ctx, th.id, json.RawMessage(`{"type":"navigate_tree","entryId":"u2"}`), func(json.RawMessage) {}))
	frames = sent(a)
	require.Len(t, frames, 1)
	_, end = f.appendLines(th, orb, "main.jsonl", end, marker("lf4", "a1"))
	f.respond(th, frames[0], true, `{"cancelled":false}`)
	qFrames := sent(a)
	require.Len(t, qFrames, 1)
	f.respond(th, qFrames[0], true, `{"tree":[],"leafId":"a1"}`)
	rev, leaf = rowState()
	assert.Equal(t, int64(4), rev)
	assert.Equal(t, "a1", leaf)
	assert.Equal(t, []int64{1, 2, 3, 4}, f.sink.resets)

	// 5. 同批 [u3, model_usage{activeLeafId:"u3"}]（未把叶子移离紧前位置）：不升 rev
	_, _ = f.appendLines(th, orb, "main.jsonl", end,
		msgLine("u3", "a1", "user", 5),
		`{"type":"model_usage","id":"mu1","parentId":"u3","activeLeafId":"u3","purpose":"title"}`,
	)
	rev, leaf = rowState()
	assert.Equal(t, int64(4), rev)
	assert.Equal(t, "u3", leaf)
	assert.Equal(t, []int64{1, 2, 3, 4}, f.sink.resets)
}

// 乱序回归：两路独立转发（entries.append 与 RPC 应答流）允许文件流先于 switch_leaf 应答推进过切换点——
// 例如 [oryn-leaf(B), message(C, parent=B)] 先入库使 t.leaf=C，随后才到达 activeLeafId:B 应答；
// 去重必须识别已入库的切换标记，不得重复 bump transcript_rev，更不得把已前进的 C 回退覆盖成 B。
func TestOffBranchLeafMarkerOutOfOrderBeforeResponse(t *testing.T) {
	f := newFixture(t, Config{})
	orb := f.orb("ready")
	th := f.thread(orb, StateIdle)
	a := fakeAgent(8)
	attach(th, a, apigen.AgentStatusReady)
	_, end := f.appendLines(th, orb, "main.jsonl", 0,
		msgLine("u1", "", "user", 1),
		msgLine("a1", "u1", "assistant", 2),
		msgLine("u2", "a1", "user", 3),
		msgLine("a2", "u2", "assistant", 4),
	)
	rowState := func() (int64, string) {
		t.Helper()
		row, err := f.st.Q.GetThread(f.ctx, th.id)
		require.NoError(t, err)
		require.NotNil(t, row.LeafEntryID)
		return row.TranscriptRev, *row.LeafEntryID
	}
	marker := func(id, leaf string) string {
		if leaf == "" {
			return fmt.Sprintf(`{"type":"custom","customType":"oryn-leaf","id":%q,"parentId":null,"activeLeafId":null}`, id)
		}
		return fmt.Sprintf(`{"type":"custom","customType":"oryn-leaf","id":%q,"parentId":%q,"activeLeafId":%q}`, id, leaf, leaf)
	}

	// 1. 同批 [oryn-leaf(a1), message(u3, parent=a1)] 先于 activeLeafId:a1 应答到达：保持 u3、rev 只升一次
	require.NoError(t, f.s.Command(f.ctx, th.id, json.RawMessage(`{"type":"switch_leaf","entryId":"u2"}`), func(json.RawMessage) {}))
	frames := sent(a)
	require.Len(t, frames, 1)
	_, end = f.appendLines(th, orb, "main.jsonl", end,
		marker("lf1", "a1"),
		msgLine("u3", "a1", "user", 5),
	)
	f.respond(th, frames[0], true, `{"cancelled":false,"activeLeafId":"a1"}`)
	rev, leaf := rowState()
	assert.Equal(t, int64(1), rev)
	assert.Equal(t, "u3", leaf)
	assert.Equal(t, []int64{1}, f.sink.resets)

	// 2. 退到根前空分支并紧跟新根消息：[oryn-leaf(null), message(u4, parent=null)] 先于省略 activeLeafId 的应答到达
	require.NoError(t, f.s.Command(f.ctx, th.id, json.RawMessage(`{"type":"switch_leaf","entryId":"u1"}`), func(json.RawMessage) {}))
	frames = sent(a)
	require.Len(t, frames, 1)
	_, end = f.appendLines(th, orb, "main.jsonl", end,
		marker("lf2", ""),
		msgLine("u4", "", "user", 6),
	)
	f.respond(th, frames[0], true, `{"cancelled":false,"editorText":"retry"}`)
	rev, leaf = rowState()
	assert.Equal(t, int64(2), rev)
	assert.Equal(t, "u4", leaf)
	assert.Equal(t, []int64{1, 2}, f.sink.resets)

	// 3. 分两批先后到达 [oryn-leaf(a1)]、[message(u5, parent=a1)]，再收到 activeLeafId:a1 应答
	require.NoError(t, f.s.Command(f.ctx, th.id, json.RawMessage(`{"type":"switch_leaf","entryId":"u2"}`), func(json.RawMessage) {}))
	frames = sent(a)
	require.Len(t, frames, 1)
	_, end = f.appendLines(th, orb, "main.jsonl", end, marker("lf3", "a1"))
	_, end = f.appendLines(th, orb, "main.jsonl", end, msgLine("u5", "a1", "user", 7))
	f.respond(th, frames[0], true, `{"cancelled":false,"activeLeafId":"a1"}`)
	rev, leaf = rowState()
	assert.Equal(t, int64(3), rev)
	assert.Equal(t, "u5", leaf)
	assert.Equal(t, []int64{1, 2, 3}, f.sink.resets)

	// 4. 连续两次 switch_leaf，文件流先到 [oryn-leaf(a1), oryn-leaf(u1)]，两份应答依次后到：最终保持 u1 不倒退
	require.NoError(t, f.s.Command(f.ctx, th.id, json.RawMessage(`{"type":"switch_leaf","entryId":"u2"}`), func(json.RawMessage) {}))
	require.NoError(t, f.s.Command(f.ctx, th.id, json.RawMessage(`{"type":"switch_leaf","entryId":"a1"}`), func(json.RawMessage) {}))
	frames = sent(a)
	require.Len(t, frames, 2)
	_, end = f.appendLines(th, orb, "main.jsonl", end,
		marker("lf4", "a1"),
		marker("lf5", "u1"),
	)
	f.respond(th, frames[0], true, `{"cancelled":false,"activeLeafId":"a1"}`)
	f.respond(th, frames[1], true, `{"cancelled":false,"activeLeafId":"u1"}`)
	rev, leaf = rowState()
	assert.Equal(t, int64(4), rev)
	assert.Equal(t, "u1", leaf)
	assert.Equal(t, []int64{1, 2, 3, 4}, f.sink.resets)

	// 5. 旧代崩溃后残留记录不跨进程误吞新代命令
	require.NoError(t, f.s.Command(f.ctx, th.id, json.RawMessage(`{"type":"switch_leaf","entryId":"u2"}`), func(json.RawMessage) {}))
	require.Len(t, sent(a), 1)
	_, end = f.appendLines(th, orb, "main.jsonl", end, marker("lf6", "a1"))
	f.s.onAgentStatus(f.ctx, orb, json.RawMessage(fmt.Sprintf(`{"threadId":%q,"status":"exited"}`, th.id)))
	a = fakeAgent(8)
	attach(th, a, apigen.AgentStatusReady)
	_, _ = f.appendLines(th, orb, "main.jsonl", end, msgLine("u6", "a1", "user", 8))
	require.NoError(t, f.s.Command(f.ctx, th.id, json.RawMessage(`{"type":"switch_leaf","entryId":"u2"}`), func(json.RawMessage) {}))
	frames = sent(a)
	require.Len(t, frames, 1)
	f.respond(th, frames[0], true, `{"cancelled":false,"activeLeafId":"a1"}`)
	rev, leaf = rowState()
	assert.Equal(t, int64(6), rev)
	assert.Equal(t, "a1", leaf)
	assert.Equal(t, []int64{1, 2, 3, 4, 5, 6}, f.sink.resets)
}

// TH1-04：agent 流的写方向被流窗口挡住时再提交命令，它只进了控制面本地 channel；随后 link 断开、Core 进程存活、
// 积压未溢出（orbd 不报 agent.gap），同一进程在新 link 上重新就绪。没写完的帧与仍在 channel 里的帧都没离开控制面：
// 流结束时改回未下发、重新排队，新流就绪后恰好重发一次并得到应答，不在未决表里永久残留。
func TestUnwrittenAgentFramesRequeuedOnReconnect(t *testing.T) {
	f := newFixture(t, Config{})
	orb := f.orb("ready")
	th := f.thread(orb, StateIdle)
	th.mu.Lock()
	th.agentStatus = apigen.AgentStatusReady
	th.mu.Unlock()

	type linkPair struct{ cp, orbd *link.Session }
	dial := func() linkPair {
		a, b := net.Pipe()
		cp, err := link.NewConnSession(a, false)
		require.NoError(t, err)
		od, err := link.NewConnSession(b, true)
		require.NoError(t, err)
		t.Cleanup(func() { _ = cp.Close(); _ = od.Close() })
		return linkPair{cp, od}
	}
	// serve 在控制面一侧接受 agent 流交给 onAgentStream，返回 orbd 一侧的流与 onAgentStream 返回时关闭的 channel
	serve := func(lp linkPair) (*link.Stream, chan struct{}) {
		ended := make(chan struct{})
		go func() {
			defer close(ended)
			st, err := lp.cp.AcceptStream(context.Background())
			if err != nil {
				return
			}
			f.s.onAgentStream(f.ctx, orb, st.Header, st)
		}()
		st, err := lp.orbd.Open(f.ctx, link.StreamHeader{T: link.StreamAgent, ThreadID: th.id, Proc: "b.1"})
		require.NoError(t, err)
		require.Eventually(t, func() bool {
			th.mu.Lock()
			defer th.mu.Unlock()
			return th.agent != nil
		}, 5*time.Second, 10*time.Millisecond)
		return st, ended
	}
	pendingID := func(cmdType string) string {
		th.mu.Lock()
		defer th.mu.Unlock()
		for id, p := range th.pending {
			if p.cmdType == cmdType {
				return id
			}
		}
		return ""
	}

	var mu sync.Mutex
	replies := map[string]int{}
	reply := func(tag string) func(json.RawMessage) {
		return func(resp json.RawMessage) {
			env, err := omprpc.ParseEnvelope(resp)
			if err == nil && env.OK() {
				mu.Lock()
				replies[tag]++
				mu.Unlock()
			}
		}
	}

	// 第一条 link：orbd 侧不读 agent 流（网络停滞），大帧把写方向卡在 yamux 窗口（256 KiB）上
	lp1 := dial()
	_, ended1 := serve(lp1)
	big := strings.Repeat("x", 600<<10)
	require.NoError(t, f.s.Command(f.ctx, th.id, json.RawMessage(fmt.Sprintf(`{"type":"set_auto_retry","enabled":true,"pad":%q}`, big)), reply("big")))
	require.NoError(t, f.s.Command(f.ctx, th.id, json.RawMessage(`{"type":"set_auto_compaction","enabled":true}`), reply("lost")))
	bigID, lostID := pendingID("set_auto_retry"), pendingID("set_auto_compaction")
	require.NotEmpty(t, bigID)
	require.NotEmpty(t, lostID)
	require.Eventually(t, func() bool {
		th.mu.Lock()
		defer th.mu.Unlock()
		return len(th.agent.out) == 1 // 大帧已被写循环取走、卡在写上，第二条停在本地 channel
	}, 5*time.Second, 10*time.Millisecond)

	// link 断开（Core 进程存活，积压未溢出：orbd 不报 agent.gap）
	f.s.handleOrbEvent(f.ctx, OrbEvent{OrbID: orb, Kind: OrbEventLinkDown})
	_ = lp1.cp.Close()
	_ = lp1.orbd.Close()
	select {
	case <-ended1:
	case <-time.After(5 * time.Second):
		t.Fatal("旧 agent 流没有结束")
	}
	th.mu.Lock()
	var queued []string
	for _, fr := range th.queue {
		_, id, _ := frameHeader(fr)
		queued = append(queued, id)
	}
	assert.False(t, th.pending[bigID].sent, "没写完的帧改回未下发")
	assert.False(t, th.pending[lostID].sent, "停在本地 channel 的帧改回未下发")
	th.mu.Unlock()
	require.Equal(t, []string{bigID, lostID}, queued, "确定没写出的帧按原顺序回到队列")

	// 重连：同一进程在新流上就绪；orbd 侧读命令并应答
	lp2 := dial()
	st2, _ := serve(lp2)
	_, err := st2.Write([]byte(`{"type":"oryn_link_start","seq":1,"lost":false}` + "\n"))
	require.NoError(t, err)
	seen := map[string]int{}
	go func() {
		for {
			line, err := st2.ReadLine(1 << 24)
			if err != nil {
				return
			}
			typ, id, ok := frameHeader(json.RawMessage(strings.TrimSuffix(string(line), "\n")))
			if !ok || (id != bigID && id != lostID) {
				continue
			}
			mu.Lock()
			seen[id]++
			mu.Unlock()
			_, _ = st2.Write([]byte(fmt.Sprintf(`{"type":"response","id":%q,"command":%q,"success":true}`+"\n", id, typ)))
		}
	}()
	f.s.onAgentStatus(f.ctx, orb, json.RawMessage(fmt.Sprintf(`{"threadId":%q,"status":"ready"}`, th.id)))

	require.Eventually(t, func() bool {
		mu.Lock()
		defer mu.Unlock()
		return replies["big"] == 1 && replies["lost"] == 1
	}, 5*time.Second, 10*time.Millisecond, "重发的命令得到应答")
	th.mu.Lock()
	_, bigPending := th.pending[bigID]
	_, lostPending := th.pending[lostID]
	th.mu.Unlock()
	assert.False(t, bigPending)
	assert.False(t, lostPending)
	mu.Lock()
	assert.Equal(t, map[string]int{bigID: 1, lostID: 1}, seen, "每条只在新流上重发一次")
	mu.Unlock()
}
