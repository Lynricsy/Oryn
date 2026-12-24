package threads

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/ids"
	"github.com/Lynricsy/Oryn/internal/orbs"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

// memOrbs 在任意 Orbs 之上按 orb 固定种类与 hello 特性（未登记的 orb：普通 orb、无特性）。
type memOrbs struct {
	Orbs
	kinds map[string]string
	feats map[string][]string
}

func (o *memOrbs) Features(orbID string) (string, []string) {
	kind := o.kinds[orbID]
	if kind == "" {
		kind = orbs.KindOrb
	}
	return kind, o.feats[orbID]
}

// fakeMemory 记录 AgentMemory 的调用；err 非 nil 时以它失败，否则按 project 回一个启用的参数。
type fakeMemory struct {
	mu    sync.Mutex
	calls []*string
	err   error
	// suspended = 主人开着、因这一版暂停
	suspended bool
	// own / ownErr 是主人在 omp 配置里自选的记忆后端
	own    string
	ownErr error
	// onOwn 非空时在查主人配置的途中调用一次
	onOwn func()
}

func (m *fakeMemory) Suspended(context.Context) bool { return m.suspended }

func (m *fakeMemory) OwnBackend(*string) (string, error) {
	m.mu.Lock()
	own, err, hook := m.own, m.ownErr, m.onOwn
	m.onOwn = nil
	m.mu.Unlock()
	if hook != nil {
		hook()
	}
	return own, err
}

func (m *fakeMemory) AgentMemory(_ context.Context, _ string, projectID *string) (*apigen.LinkCtlAgentMemory, error) {
	m.mu.Lock()
	m.calls = append(m.calls, projectID)
	m.mu.Unlock()
	if m.err != nil {
		return nil, m.err
	}
	if m.suspended {
		return nil, nil
	}
	if projectID == nil {
		return &apigen.LinkCtlAgentMemory{AutoRetain: false}, nil
	}
	p := "lc-" + *projectID
	return &apigen.LinkCtlAgentMemory{Project: &p, AutoRetain: true}, nil
}

func (f *fixture) projectWithID(id string) {
	f.t.Helper()
	require.NoError(f.t, f.st.Q.CreateProject(f.ctx, db.CreateProjectParams{ID: id, Name: id, CreatedAt: 1, UpdatedAt: 1}))
}

// orbIn 插入一台属于项目 projectID（空 = 无项目）的 ready orb。
func (f *fixture) orbIn(projectID string) string {
	f.t.Helper()
	id := f.orb("ready")
	if projectID != "" {
		_, err := f.st.DB.ExecContext(f.ctx, `UPDATE orbs SET project_id = ? WHERE id = ?`, projectID, id)
		require.NoError(f.t, err)
	}
	return id
}

// threadIn 在 orbID 上插入一个属于项目 projectID（空 = 无项目）的工作线程并加载。
func (f *fixture) threadIn(orbID, projectID string) *thread {
	f.t.Helper()
	id := ids.Thread()
	p := db.CreateThreadParams{Kind: "work", ID: id, OrbID: &orbID, TitleSource: "auto", State: StateIdle, SessionDir: sessionDirOf(id), CreatedAt: 1, UpdatedAt: 1}
	if projectID != "" {
		p.ProjectID = &projectID
	}
	require.NoError(f.t, f.st.Q.CreateThread(f.ctx, p))
	th, err := f.s.get(f.ctx, id)
	require.NoError(f.t, err)
	return th
}

// startParams 执行一次 startAgent，返回 orbd 收到的 agent.start 参数。
func startParams(t *testing.T, f *fixture, o *ctlOrbs, th *thread) apigen.LinkCtlAgentStartParams {
	t.Helper()
	f.s.startAgent(f.ctx, th.id)
	c := o.nextCall(t)
	require.Equal(t, "agent.start", c.method)
	var p apigen.LinkCtlAgentStartParams
	require.NoError(t, json.Unmarshal(c.params, &p))
	return p
}

// agent.start 的 memory：orb 声明了 memory 特性才查询；普通 orb 取 orb 的项目，runner 取线程自己的项目；
// 查询出错时不带 memory 照常启动；未配置 Memory 时不查询。
func TestMemoryAgentStartParams(t *testing.T) {
	mem := &fakeMemory{}
	f := newFixture(t, Config{Memory: mem})
	f.projectWithID("prj_a")
	f.projectWithID("prj_b")
	o := newCtlOrbs(t, f.orbs)
	mo := &memOrbs{Orbs: o, kinds: map[string]string{}, feats: map[string][]string{}}
	f.s.orbs = mo

	orbA := f.orbIn("prj_a")
	mo.feats[orbA] = []string{FeatureMemory}
	p := startParams(t, f, o, f.threadIn(orbA, "prj_b"))
	require.NotNil(t, p.Memory)
	require.NotNil(t, p.Memory.Project)
	assert.Equal(t, "lc-prj_a", *p.Memory.Project, "普通 orb 取 orb 的项目")
	assert.True(t, p.Memory.AutoRetain)

	runner := f.orb("ready")
	mo.kinds[runner], mo.feats[runner] = orbs.KindRunner, []string{"fs", FeatureMemory}
	p = startParams(t, f, o, f.threadIn(runner, "prj_b"))
	require.NotNil(t, p.Memory)
	require.NotNil(t, p.Memory.Project)
	assert.Equal(t, "lc-prj_b", *p.Memory.Project, "runner 取线程的项目")

	p = startParams(t, f, o, f.threadIn(runner, ""))
	require.NotNil(t, p.Memory)
	assert.Nil(t, p.Memory.Project, "无项目线程")
	assert.False(t, p.Memory.AutoRetain)

	mem.mu.Lock()
	n := len(mem.calls)
	mem.mu.Unlock()
	noFeat := f.orbIn("prj_a")
	p = startParams(t, f, o, f.threadIn(noFeat, "prj_a"))
	assert.Nil(t, p.Memory, "orb 没有 memory 特性")
	mem.mu.Lock()
	assert.Len(t, mem.calls, n, "不支持记忆的 orb 不查询")
	mem.mu.Unlock()

	mem.err = errors.New("boom")
	p = startParams(t, f, o, f.threadIn(orbA, "prj_a"))
	assert.Nil(t, p.Memory, "查询出错时照常启动、不带记忆")
}

// 未配置 Memory（nil）时 agent.start 不带 memory。
func TestMemoryAgentStartDisabled(t *testing.T) {
	f := newFixture(t, Config{})
	o := newCtlOrbs(t, f.orbs)
	orbID := f.orb("ready")
	f.s.orbs = &memOrbs{Orbs: o, feats: map[string][]string{orbID: {FeatureMemory}}}
	p := startParams(t, f, o, f.threadIn(orbID, ""))
	assert.Nil(t, p.Memory)
}

// 协调对话不接入记忆：即使协调宿主声明了 memory。
func TestMemoryAgentStartCoordinator(t *testing.T) {
	mem := &fakeMemory{}
	f := newFixture(t, Config{Memory: mem})
	o := newCtlOrbs(t, f.orbs)
	o.features[orbs.FeatureCoordinator] = true
	orbID := f.orb("ready")
	f.s.orbs = &memOrbs{Orbs: o, feats: map[string][]string{orbID: {orbs.FeatureCoordinator, FeatureMemory}}}
	f.s.SetCoordinator(newFakeCoord())
	th := f.coordThread(orbID, KindSpace, StateProvisioning)
	f.s.startAgent(f.ctx, th.id)
	var p apigen.LinkCtlAgentStartParams
	for {
		c := o.nextCall(t)
		if c.method == "agent.start" {
			require.NoError(t, json.Unmarshal(c.params, &p))
			break
		}
	}
	assert.Nil(t, p.Memory)
	mem.mu.Lock()
	assert.Empty(t, mem.calls)
	mem.mu.Unlock()
}

// MarkMemoryRestart：只标记 agent 在跑、归属该项目（普通 orb 看 orb 的项目，runner 看线程的项目）、orb 支持记忆的
// 工作线程，原因为 memory；nil 作用于全部；标记出现在 apply-status 里并由 RestartSessions 安排重启。
func TestMemoryMarkRestart(t *testing.T) {
	f := newFixture(t, Config{})
	f.projectWithID("prj_a")
	f.projectWithID("prj_b")
	mo := &memOrbs{Orbs: f.orbs, kinds: map[string]string{}, feats: map[string][]string{}}
	f.s.orbs = mo
	alive := func(th *thread) *thread {
		attach(th, fakeAgent(16), apigen.AgentStatusReady)
		th.mu.Lock()
		th.settled = false // 回合进行中：RestartSessions 只安排、不立即停
		th.mu.Unlock()
		return th
	}

	orbA, orbB, plain := f.orbIn("prj_a"), f.orbIn("prj_b"), f.orbIn("prj_a")
	runner := f.orb("ready")
	for _, id := range []string{orbA, orbB, runner} {
		mo.feats[id] = []string{FeatureMemory}
	}
	mo.kinds[runner] = orbs.KindRunner
	inA := alive(f.threadIn(orbA, "prj_b")) // orb 属于 prj_a
	inB := alive(f.threadIn(orbB, "prj_b"))
	runnerA := alive(f.threadIn(runner, "prj_a"))
	runnerNone := alive(f.threadIn(runner, ""))
	idleA := f.threadIn(orbA, "prj_a") // agent 不在跑
	noFeat := alive(f.threadIn(plain, "prj_a"))

	pa := "prj_a"
	f.s.MarkMemoryRestart(f.ctx, &pa)
	assert.Equal(t, []string{"memory"}, restartReasons(f, inA.id))
	assert.Equal(t, []string{"memory"}, restartReasons(f, runnerA.id))
	for _, th := range []*thread{inB, runnerNone, idleA, noFeat} {
		assert.Empty(t, restartReasons(f, th.id), th.id)
	}

	f.s.MarkMemoryRestart(f.ctx, &pa)
	assert.Equal(t, []string{"memory"}, restartReasons(f, inA.id), "原因去重")

	f.s.MarkMemoryRestart(f.ctx, nil)
	for _, th := range []*thread{inA, inB, runnerA, runnerNone} {
		assert.Equal(t, []string{"memory"}, restartReasons(f, th.id), th.id)
	}
	assert.Empty(t, restartReasons(f, idleA.id))
	assert.Empty(t, restartReasons(f, noFeat.id))

	want := []string{inA.id, inB.id, runnerA.id, runnerNone.id}
	got := f.s.RestartSessions(f.ctx)
	assert.ElementsMatch(t, want, got)
}

// 记忆暂停后，只有带着 Oryn 记忆启动、还没重启的 agent 标为需重启；只标，不停它，也不拦消息。
func TestPausedMemoryMarksOldAgent(t *testing.T) {
	const (
		oryn  = `{"systemPrompt":["# Memory\\nThis agent has long-term memory."],"dumpTools":[{"name":"read"}]`
		other = `{"systemPrompt":["This agent has local Mnemopi long-term memory."],"dumpTools":[{"name":"retain"}]`
	)
	restarts := 2
	starting := apigen.LinkCtlAgentStatusParams{Status: apigen.LinkCtlAgentStatusParamsStatusStarting}
	crash := apigen.LinkCtlAgentStatusParams{Status: apigen.LinkCtlAgentStatusParamsStatusExited, RestartsLeft: &restarts}
	exited := apigen.LinkCtlAgentStatusParams{Status: apigen.LinkCtlAgentStatusParamsStatusExited}
	for _, c := range []struct {
		name, state string
		notStored   bool // 主人没启用过记忆
		start       bool // 控制面发出 agent.start
		before      []apigen.LinkCtlAgentStatusParams
		during      []apigen.LinkCtlAgentStatusParams // orbd 应答之前报的状态；空 = 已在运行的幂等应答
		after       []apigen.LinkCtlAgentStatusParams
		want        bool
	}{
		{name: "升级前启动的", state: oryn, want: true},
		{name: "升级前启动的，那句在系统提示词第二段", state: `{"systemPrompt":["x","# Memory\nThis agent has long-term memory."]`, want: true},
		{name: "升级前启动的，启动应答是已在运行", state: oryn, start: true, want: true},
		{name: "升级前启动的，崩溃后由 orbd 拉起", state: oryn, start: true, after: []apigen.LinkCtlAgentStatusParams{crash, starting}, want: true},
		{name: "升级前启动的，等应答时 orbd 正把它拉起", state: oryn, start: true, before: []apigen.LinkCtlAgentStatusParams{crash}, during: []apigen.LinkCtlAgentStatusParams{starting}, want: true},
		{name: "新启动的，主人自己配了 Hindsight", state: oryn, start: true, during: []apigen.LinkCtlAgentStatusParams{starting}},
		{name: "新启动的，崩溃后由 orbd 拉起", state: oryn, start: true, during: []apigen.LinkCtlAgentStatusParams{starting}, after: []apigen.LinkCtlAgentStatusParams{crash, starting}},
		{name: "新启动的，主人自己配了别的后端，控制面又重启过", state: other},
		{name: "认不出的不标", state: `{"x":1`},
		{name: "只有工具说明里有那句，没有系统提示词", state: `{"dumpTools":[{"name":"x","description":"This agent has long-term memory."}]`},
		{name: "只有工具说明里有那句，系统提示词没有", state: `{"systemPrompt":["x"],"dumpTools":[{"name":"x","description":"This agent has long-term memory."}]`},
		{name: "没启用过记忆", state: oryn, notStored: true},
	} {
		t.Run(c.name, func(t *testing.T) {
			f := newFixture(t, Config{Memory: &fakeMemory{suspended: !c.notStored}})
			o := newCtlOrbs(t, f.orbs)
			th := f.thread(f.orb("ready"), StateIdle)
			f.s.orbs = &memOrbs{Orbs: o, feats: map[string][]string{th.orbID: {FeatureMemory}}}
			a := fakeAgent(16)
			status := func(ps ...apigen.LinkCtlAgentStatusParams) {
				for _, p := range ps {
					p.ThreadID = th.id
					raw, _ := json.Marshal(p)
					f.s.onAgentStatus(f.ctx, th.orbID, raw)
				}
			}
			status(c.before...)
			if c.start {
				o.mu.Lock()
				o.startHook = func() { status(c.during...) }
				o.mu.Unlock()
				f.s.startAgent(f.ctx, th.id)
				require.Equal(t, "agent.start", o.nextCall(t).method)
			}
			status(c.after...)
			attach(th, a, apigen.AgentStatusReady)
			f.s.refreshState(th)
			frames := sent(a)
			require.NotEmpty(t, frames)
			_, err := f.s.Deliver(f.ctx, th.id, AutoMessage{Text: "照常发出"}, nil)
			require.NoError(t, err)
			require.Eventually(t, func() bool { return strings.Contains(strings.Join(sent(a), ""), "照常发出") }, 3*time.Second, time.Millisecond, "不等状态应答")
			f.respond(th, frames[len(frames)-1], true, c.state+`,"isStreaming":false,"isSettled":true}`)
			marked := func() bool {
				for _, n := range f.s.ApplyStatus(f.ctx).Restart {
					if n.ThreadID == th.id {
						return slices.Contains(n.Reasons, "memory")
					}
				}
				return false
			}
			assert.Equal(t, c.want, marked())
			o.mu.Lock()
			for _, call := range o.calls {
				assert.NotEqual(t, "agent.stop", call.method)
			}
			o.mu.Unlock()
			status(exited)
			assert.False(t, marked(), "旧进程退出后清掉")
		})
	}
}

// 主人自配的记忆后端也是 Hindsight、控制面又重启过：新启动的与旧的分不清，都不列，点「重启这些会话」也不停它们。
// 自配别的后端时旧的照常列；配置读不到、认不出时不列；中途改配置，名单跟着变。
func TestPausedMemoryOwnHindsight(t *testing.T) {
	mem := &fakeMemory{suspended: true}
	f := newFixture(t, Config{Memory: mem})
	o := newCtlOrbs(t, f.orbs)
	mo := &memOrbs{Orbs: o, feats: map[string][]string{}}
	f.s.orbs = mo
	ids := []string{}
	for range 6 {
		th, a := f.thread(f.orb("ready"), StateIdle), fakeAgent(16)
		mo.feats[th.orbID] = []string{FeatureMemory}
		attach(th, a, apigen.AgentStatusReady)
		f.s.refreshState(th)
		f.respond(th, sent(a)[0], true, `{"systemPrompt":["This agent has long-term memory."],"isStreaming":false,"isSettled":true}`)
		ids = append(ids, th.id)
	}
	slices.Sort(ids)
	listed := func() []string {
		out := []string{}
		for _, n := range f.s.ApplyStatus(f.ctx).Restart {
			assert.Equal(t, []string{"memory"}, n.Reasons)
			out = append(out, n.ThreadID)
		}
		return out
	}
	set := func(own string, err error) {
		mem.mu.Lock()
		defer mem.mu.Unlock()
		mem.own, mem.ownErr = own, err
	}
	for _, c := range []struct {
		own  string
		err  error
		want []string
	}{
		{"hindsight", nil, []string{}},
		{"mnemopi", nil, ids},
		{"", nil, ids},
		{"以后的新后端", nil, []string{}},
		{"", errors.New("读不到"), []string{}},
		{"hindsight", nil, []string{}},
	} {
		set(c.own, c.err)
		assert.Equal(t, c.want, listed(), "%q %v", c.own, c.err)
	}
	assert.Empty(t, f.s.RestartSessions(f.ctx), "点了也不安排重启")
	time.Sleep(50 * time.Millisecond)
	o.mu.Lock()
	assert.Empty(t, o.calls, "没有停任何 agent")
	o.mu.Unlock()
	set("mnemopi", nil)
	assert.Equal(t, ids, f.s.RestartSessions(f.ctx), "对照：别的后端照常重启")
}

// 点「重启这些会话」、正在查主人配置时，旧进程退出、换上了不带记忆的新进程：不能拿查之前的结论停掉新的。
func TestPausedMemoryRestartRace(t *testing.T) {
	for _, swapped := range []bool{true, false} {
		mem := &fakeMemory{suspended: true}
		f := newFixture(t, Config{Memory: mem})
		o := newCtlOrbs(t, f.orbs)
		th, a := f.thread(f.orb("ready"), StateIdle), fakeAgent(16)
		f.s.orbs = &memOrbs{Orbs: o, feats: map[string][]string{th.orbID: {FeatureMemory}}}
		status := func(st apigen.LinkCtlAgentStatusParamsStatus) {
			raw, _ := json.Marshal(apigen.LinkCtlAgentStatusParams{ThreadID: th.id, Status: st})
			f.s.onAgentStatus(f.ctx, th.orbID, raw)
		}
		attach(th, a, apigen.AgentStatusReady)
		f.s.refreshState(th)
		f.respond(th, sent(a)[0], true, `{"systemPrompt":["This agent has long-term memory."],"isStreaming":false,"isSettled":true}`)
		require.Len(t, f.s.ApplyStatus(f.ctx).Restart, 1)
		if swapped {
			mem.onOwn = func() {
				status(apigen.LinkCtlAgentStatusParamsStatusExited)
				o.startHook = func() { status(apigen.LinkCtlAgentStatusParamsStatusStarting) }
				f.s.startAgent(f.ctx, th.id)
				attach(th, fakeAgent(16), apigen.AgentStatusReady)
			}
			assert.Empty(t, f.s.RestartSessions(f.ctx), "换上来的新进程不停")
			time.Sleep(50 * time.Millisecond)
			o.mu.Lock()
			for _, c := range o.calls {
				assert.NotEqual(t, "agent.stop", c.method)
			}
			o.mu.Unlock()
		} else {
			assert.Equal(t, []string{th.id}, f.s.RestartSessions(f.ctx), "对照：没换的照常重启")
		}
	}
}
