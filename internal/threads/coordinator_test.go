package threads

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/ids"
	"github.com/Lynricsy/Oryn/internal/link"
	"github.com/Lynricsy/Oryn/internal/omprpc"
	"github.com/Lynricsy/Oryn/internal/orbs"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

// ctlOrbs 在 stubOrbs 之上提供一条经 net.Pipe 的 ctl（另一端扮演 orbd，记录收到的请求）与可配置的特性。
type ctlOrbs struct {
	*stubOrbs
	ctl      *link.Ctl
	features map[string]bool

	mu    sync.Mutex
	calls []ctlCall
	reqCh chan ctlCall
	// startErr 非 nil 时 orbd 以它应答 agent.start（ctl 错误原样回给控制面）。
	startErr error
	// stopHook 非 nil 时决定 agent.stop 的应答，可令应答晚于退出通知。
	stopHook func() error
	// startPub 非空时 agent.start 的结果带它作 sshPublicKey（扮演 runner，M21）。
	startPub string
	// startHook 非 nil 时在应答 agent.start 之前调用（扮演 orbd 在应答前发出的 agent.status，M21）。
	startHook func()
	// home 非空时 setup.run 把 ompHome 写进 <home>/.omp/agent/（扮演协调宿主的沙箱 HOME）；setupErr 非 nil 时 setup.run 以它应答。
	home     string
	setupErr error
	// oldVariant 非 nil 时 agent.start 以它作 variant 应答（扮演已有监督器的幂等应答，M26）；否则回显请求里的 variant。
	oldVariant *string
}

type ctlCall struct {
	method string
	params json.RawMessage
}

func newCtlOrbs(t *testing.T, base *stubOrbs) *ctlOrbs {
	o := &ctlOrbs{stubOrbs: base, features: map[string]bool{}, reqCh: make(chan ctlCall, 16)}
	a, b := net.Pipe()
	o.ctl = link.NewCtl(a, link.CtlHandlers{})
	orbd := link.NewCtl(b, link.CtlHandlers{OnRequest: func(_ context.Context, method string, params json.RawMessage) (any, error) {
		c := ctlCall{method: method, params: append(json.RawMessage(nil), params...)}
		o.mu.Lock()
		o.calls = append(o.calls, c)
		startErr, home, setupErr, startPub, startHook, oldVariant := o.startErr, o.home, o.setupErr, o.startPub, o.startHook, o.oldVariant
		stopHook := o.stopHook
		o.mu.Unlock()
		o.reqCh <- c
		switch method {
		case "agent.start":
			if startErr != nil {
				return nil, startErr
			}
			if startHook != nil {
				startHook()
			}
			res := apigen.LinkCtlAgentStartResult{Pid: 1}
			if startPub != "" {
				res.SSHPublicKey = &startPub
			}
			var p apigen.LinkCtlAgentStartParams
			if err := json.Unmarshal(params, &p); err == nil && p.Variant != nil {
				v := string(*p.Variant)
				res.Variant = &v
			}
			if oldVariant != nil {
				res.Variant = oldVariant
			}
			return res, nil
		case "agent.stop":
			if stopHook != nil {
				return apigen.LinkCtlAgentStopResult{}, stopHook()
			}
			return apigen.LinkCtlAgentStopResult{}, nil
		case "setup.run":
			if setupErr != nil {
				return nil, setupErr
			}
			if home != "" {
				var p apigen.LinkCtlSetupRunParams
				if err := json.Unmarshal(params, &p); err != nil {
					return nil, err
				}
				for _, f := range p.OmpHome {
					b, err := base64.StdEncoding.DecodeString(f.ContentB64)
					if err != nil {
						return nil, err
					}
					dst := filepath.Join(home, ".omp", "agent", f.Path)
					if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
						return nil, err
					}
					if err := os.WriteFile(dst, b, os.FileMode(f.Mode)); err != nil {
						return nil, err
					}
				}
			}
			return apigen.LinkCtlSetupRunResult{Ok: true}, nil
		}
		return apigen.LinkCtlOkResult{Ok: true}, nil
	}})
	t.Cleanup(func() { _ = o.ctl.Close(); _ = orbd.Close() })
	return o
}

func (o *ctlOrbs) Ctl(string) (*link.Ctl, bool) { return o.ctl, true }

func (o *ctlOrbs) HasFeature(_, feature string) bool { return o.features[feature] }

// nextCall 等 orbd 一侧收到下一个 ctl 请求。
func (o *ctlOrbs) nextCall(t *testing.T) ctlCall {
	t.Helper()
	select {
	case c := <-o.reqCh:
		return c
	case <-time.After(5 * time.Second):
		t.Fatal("orbd 没有收到 ctl 请求")
		return ctlCall{}
	}
}

// fakeCoord 是测试用的 Coordinator。
type fakeCoord struct {
	orbID   string
	ensures int
	prof    AgentProfile
	calls   chan HostToolCall
	// block 非 nil 时 HostToolCall 等到 ctx 结束才返回（并在返回后关闭 done）。
	block bool
	done  chan struct{}
	res   HostToolResult
	// answers 收到 UIAnswered 的请求 id 与应答帧（nil = 丢弃）。
	answers chan uiAnswer
	// timeouts 是 HostToolTimeout 按工具名的返回值（缺省 0）；deadlines 非 nil 时收到每次调用 ctx 的截止时间。
	timeouts  map[string]time.Duration
	deadlines chan time.Time
	// serial 是 SerialHostTool 返回真的工具名；hold 非 nil 时每次调用在报到之后等它关闭再返回。
	serial map[string]bool
	hold   chan struct{}
	// uris 非 nil 时收到每次 ReadThreadURI 的请求；uriRes 是它的返回值。
	uris   chan ThreadURIRequest
	uriRes ThreadURIResult
}

func (*fakeCoord) MayResume(context.Context, string, string, string) bool { return true }

func (*fakeCoord) ResumesTurn(tag string) bool { return !strings.HasPrefix(tag, "own_") }

type uiAnswer struct {
	threadID, id string
	frame        json.RawMessage
}

func (c *fakeCoord) EnsureOrb(context.Context) (string, error) {
	c.ensures++
	return c.orbID, nil
}

func (c *fakeCoord) AgentProfile(context.Context, string) (AgentProfile, error) { return c.prof, nil }

func (c *fakeCoord) HostToolCall(ctx context.Context, call HostToolCall) HostToolResult {
	if c.deadlines != nil {
		d, _ := ctx.Deadline()
		c.deadlines <- d
	}
	c.calls <- call
	if c.block {
		<-ctx.Done()
		close(c.done)
		return HostToolResult{Text: "late"}
	}
	if c.hold != nil {
		<-c.hold
	}
	return c.res
}

func (c *fakeCoord) HostToolTimeout(name string) time.Duration { return c.timeouts[name] }

func (c *fakeCoord) SerialHostTool(name string, _ bool) bool { return c.serial[name] }

func (c *fakeCoord) UIAnswered(_ context.Context, threadID, id string, frame json.RawMessage) {
	if c.answers != nil {
		c.answers <- uiAnswer{threadID, id, frame}
	}
}

func (c *fakeCoord) ReadThreadURI(_ context.Context, r ThreadURIRequest) ThreadURIResult {
	if c.uris != nil {
		c.uris <- r
	}
	return c.uriRes
}

func newFakeCoord() *fakeCoord {
	return &fakeCoord{
		prof:  AgentProfile{SystemPrompt: "You are a coordinator.\nBe brief.", Tools: []apigen.OmpFrame{{"name": "create_thread"}}},
		calls: make(chan HostToolCall, 4), done: make(chan struct{}),
		res: HostToolResult{Text: `{"ok":true}`, Details: map[string]any{"ok": true}},
	}
}

// coordThread 插入一个协调对话（kind）并加载。
func (f *fixture) coordThread(orbID, kind, state string) *thread {
	f.t.Helper()
	id := ids.Thread()
	var orb *string
	if orbID != "" {
		orb = &orbID
	}
	require.NoError(f.t, f.st.Q.CreateThread(f.ctx, db.CreateThreadParams{Kind: kind, ID: id, OrbID: orb, TitleSource: "auto", State: state, SessionDir: sessionDirOf(id), CreatedAt: 1, UpdatedAt: 1}))
	t, err := f.s.get(f.ctx, id)
	require.NoError(f.t, err)
	return t
}

// recvJSON 等 agent 流上的下一帧并解码。
func recvJSON(t *testing.T, a *agentConn) map[string]any {
	t.Helper()
	var m map[string]any
	require.NoError(t, json.Unmarshal([]byte(recvFrame(t, a)), &m))
	return m
}

func TestCoordinatorInitFrames(t *testing.T) {
	f := newFixture(t, Config{})
	th := f.coordThread(f.orb("ready"), KindAssistant, StateIdle)
	prof := &AgentProfile{Tools: []apigen.OmpFrame{{"name": "list_threads"}}}
	frames := initFrames(th, prof, false)
	assert.Equal(t, []string{"open_session", "set_event_filter", "set_host_tools", "set_host_uri_schemes"}, frameTypes(frames))
	assert.Equal(t, prof.Tools, frames[2]["tools"])
	work := f.thread(f.orb("ready"), StateIdle)
	assert.Contains(t, frameTypes(initFrames(work, nil, true)), "terminal_configure", "工作线程不变")
	// M19 3.2：主线在 open_session 之后无条件先 clear_context（含空主线，确保 orbd 崩溃自重启复用 spec 时不丢隔离），普通助手对话不发
	th.mu.Lock()
	th.main = true
	th.mu.Unlock()
	assert.Equal(t, []string{"open_session", "clear_context", "set_event_filter", "set_host_tools", "set_host_uri_schemes"}, frameTypes(initFrames(th, prof, false)))
	// 按 Bot 开关顾问：设过时以 runtime 作用域覆盖 advisor.enabled（不写回 config.yml）
	prof.Advisor = new(false)
	frames = initFrames(th, prof, false)
	assert.Equal(t, []string{"open_session", "clear_context", "set_event_filter", "set_host_tools", "set_setting", "set_host_uri_schemes"}, frameTypes(frames))
	assert.Equal(t, apigen.OmpFrame{"type": "set_setting", "path": "advisor.enabled", "value": false, "scope": "runtime"}, frames[4])
}

// 协调线程的 agent.start 带协调档与系统提示词；所在 orb 没有 coordinator 特性时线程进入 error、不发 agent.start。
func TestCoordinatorAgentStart(t *testing.T) {
	f := newFixture(t, Config{})
	o := newCtlOrbs(t, f.orbs)
	f.s.orbs = o
	coord := newFakeCoord()
	f.s.SetCoordinator(coord)
	th := f.coordThread(f.orb("ready"), KindSpace, StateProvisioning)

	o.features["coordinator"] = true
	f.s.startAgent(f.ctx, th.id)
	c := o.nextCall(t)
	require.Equal(t, "agent.start", c.method)
	var p apigen.LinkCtlAgentStartParams
	require.NoError(t, json.Unmarshal(c.params, &p))
	require.NotNil(t, p.Profile)
	assert.Equal(t, apigen.AgentProfileCoordinator, *p.Profile)
	require.NotNil(t, p.SystemPrompt)
	assert.Equal(t, coord.prof.SystemPrompt, *p.SystemPrompt)
	assert.Equal(t, []string{"open_session", "set_event_filter", "set_host_tools", "set_host_uri_schemes"}, frameTypes(p.InitFrames))
	assert.Empty(t, p.Env)

	o.features["coordinator"] = false
	other := f.coordThread(th.orbID, KindAssistant, StateProvisioning)
	f.s.startAgent(f.ctx, other.id)
	other.mu.Lock()
	assert.Equal(t, StateError, other.state, "协调宿主之外的 orb 不能跑协调线程")
	other.mu.Unlock()
	o.mu.Lock()
	assert.Len(t, o.calls, 1, "没有第二次 agent.start")
	o.mu.Unlock()
}

// 旁路提问只对 Space 协调者放行；全局助手（研究员也是这一种）照旧拒绝，会自动插话的 btw_aside 两边都拒绝。
func TestSideQuestionsOnlyInSpaces(t *testing.T) {
	f := newFixture(t, Config{})
	orb := f.orb("ready")
	space := f.coordThread(orb, KindSpace, StateIdle)
	attach(space, fakeAgent(16), apigen.AgentStatusReady)
	assistant := f.coordThread(orb, KindAssistant, StateIdle)
	attach(assistant, fakeAgent(16), apigen.AgentStatusReady)
	restricted := func(id, frame string) {
		t.Helper()
		var te *Error
		require.ErrorAs(t, f.s.Command(f.ctx, id, json.RawMessage(frame), noReply), &te, frame)
		assert.Equal(t, CodeCoordinatorRestricted, te.Code, frame)
	}
	for _, frame := range []string{
		`{"type":"btw","question":"q"}`, `{"type":"btw_cancel"}`,
		`{"type":"btw_inject","recordId":"r"}`, `{"type":"btw_steer","recordId":"r"}`,
	} {
		assert.NoError(t, f.s.Command(f.ctx, space.id, json.RawMessage(frame), noReply), frame)
		restricted(assistant.id, frame)
	}
	aside := `{"type":"btw_aside","question":"q"}`
	restricted(space.id, aside)
	restricted(assistant.id, aside)
}

func TestCoordinatorCommandWhitelist(t *testing.T) {
	f := newFixture(t, Config{})
	th := f.coordThread(f.orb("ready"), KindAssistant, StateIdle)
	attach(th, fakeAgent(16), apigen.AgentStatusReady)
	for _, frame := range []string{
		`{"type":"bash","command":"id"}`, `{"type":"set_host_tools","tools":[]}`, `{"type":"terminal_open"}`,
		`{"type":"get_git_diff"}`, `{"type":"get_git_changes"}`, `{"type":"get_git_status"}`, `{"type":"get_ssh_hosts"}`,
		`{"type":"set_plan_mode","enabled":true}`, `{"type":"mcp_add"}`, `{"type":"terminal_list"}`,
		`{"type":"set_precise_mode","enabled":true}`, `{"type":"guided_goal"}`,
		`{"type":"prompt","message":"x","orynAttachments":["att_1"]}`,
	} {
		err := f.s.Command(f.ctx, th.id, json.RawMessage(frame), noReply)
		var te *Error
		require.ErrorAs(t, err, &te, frame)
		assert.Equal(t, CodeCoordinatorRestricted, te.Code, frame)
	}
	for _, frame := range []string{`{"type":"prompt","message":"hi"}`, `{"type":"get_state"}`, `{"type":"cancel_pending_cold_compaction"}`, `{"type":"set_model","provider":"a","modelId":"b"}`,
		`{"type":"oryn_select_model","role":"Mare"}`} {
		assert.NoError(t, f.s.Command(f.ctx, th.id, json.RawMessage(frame), noReply), frame)
	}
	err := f.s.UIResponse(f.ctx, th.id, json.RawMessage(`{"type":"host_tool_result","id":"h-1","result":{}}`))
	var te *Error
	require.ErrorAs(t, err, &te)
	assert.Equal(t, CodeCoordinatorRestricted, te.Code, "客户端不能冒充宿主工具的结果")
	_, err = f.s.Fork(f.ctx, th.id, nil, "share")
	require.ErrorAs(t, err, &te)
	assert.Equal(t, CodeCoordinatorRestricted, te.Code)
}

// host_tool_call → Coordinator 被调用、结果帧写回；host_tool_cancel 取消其 ctx 且不写结果。
func TestHostToolCallDispatch(t *testing.T) {
	f := newFixture(t, Config{})
	coord := newFakeCoord()
	f.s.SetCoordinator(coord)
	th := f.coordThread(f.orb("ready"), KindSpace, StateIdle)
	th.mu.Lock()
	th.spaceID = "spc_X"
	th.mu.Unlock()
	a := fakeAgent(16)
	attach(th, a, apigen.AgentStatusReady)

	f.s.onFrame(f.ctx, th, th.orbID, []byte(`{"type":"host_tool_call","id":"h-1","toolCallId":"tc-1","toolName":"list_threads","arguments":{"scope":"all"}}`))
	call := <-coord.calls
	assert.Equal(t, "list_threads", call.Name)
	assert.Equal(t, "h-1", call.CallID)
	assert.Equal(t, "tc-1", call.ToolCallID)
	assert.Equal(t, KindSpace, call.Kind)
	assert.Equal(t, "spc_X", call.SpaceID)
	assert.True(t, call.OwnerTurn)
	assert.JSONEq(t, `{"scope":"all"}`, string(call.Args))
	res := recvJSON(t, a)
	assert.Equal(t, "host_tool_result", res["type"])
	assert.Equal(t, "h-1", res["id"])
	assert.Equal(t, false, res["isError"])
	result := res["result"].(map[string]any)
	assert.Equal(t, map[string]any{"ok": true}, result["details"])
	assert.Equal(t, []any{map[string]any{"type": "text", "text": `{"ok":true}`}}, result["content"])

	coord.block = true
	f.s.onFrame(f.ctx, th, th.orbID, []byte(`{"type":"host_tool_call","id":"h-2","toolCallId":"tc-2","toolName":"read_thread","arguments":{}}`))
	<-coord.calls
	f.s.onFrame(f.ctx, th, th.orbID, []byte(`{"type":"host_tool_cancel","id":"c-1","targetId":"h-2"}`))
	<-coord.done
	f.s.Close() // 等后台的工具调用返回
	assert.Empty(t, sent(a), "取消的调用不写回结果")
}

// M41：SerialHostTool 的工具在本线程内按到达顺序一个接一个执行；其它工具不排队。
func TestSerialHostToolsRunInArrivalOrder(t *testing.T) {
	f := newFixture(t, Config{})
	coord := newFakeCoord()
	coord.serial = map[string]bool{"say": true}
	coord.hold = make(chan struct{})
	f.s.SetCoordinator(coord)
	th := f.coordThread(f.orb("ready"), KindAssistant, StateIdle)
	a := fakeAgent(16)
	attach(th, a, apigen.AgentStatusReady)

	for _, id := range []string{"h-1", "h-2", "h-3"} {
		f.s.onFrame(f.ctx, th, th.orbID, []byte(`{"type":"host_tool_call","id":"`+id+`","toolCallId":"tc","toolName":"say","arguments":{}}`))
	}
	f.s.onFrame(f.ctx, th, th.orbID, []byte(`{"type":"host_tool_call","id":"h-x","toolCallId":"tc","toolName":"list_threads","arguments":{}}`))
	got := map[string]bool{}
	for range 2 {
		select {
		case c := <-coord.calls:
			got[c.CallID] = true
		case <-time.After(5 * time.Second):
			t.Fatal("没有收到调用")
		}
	}
	assert.Equal(t, map[string]bool{"h-1": true, "h-x": true}, got, "第一个串行调用与非串行调用同时进行，后面的串行调用在等")
	select {
	case c := <-coord.calls:
		t.Fatalf("前一个串行调用没结束，%s 不该开始", c.CallID)
	case <-time.After(100 * time.Millisecond):
	}
	close(coord.hold)
	for _, want := range []string{"h-2", "h-3"} {
		select {
		case c := <-coord.calls:
			assert.Equal(t, want, c.CallID)
		case <-time.After(5 * time.Second):
			t.Fatal("没有收到调用")
		}
	}
	f.s.Close()
}

// SetHostTools：给在跑的 agent 下发 set_host_tools，等到应答才返回；失败应答回错误；没有在跑的 agent 时不发、返回 nil；
// 工作线程拒绝。
func TestSetHostTools(t *testing.T) {
	f := newFixture(t, Config{})
	f.s.SetCoordinator(newFakeCoord())
	th := f.coordThread(f.orb("ready"), KindAssistant, StateIdle)
	a := fakeAgent(16)
	attach(th, a, apigen.AgentStatusReady)
	tools := []apigen.OmpFrame{{"name": "create_thread"}, {"name": "render_ui"}}

	set := func(success bool) error {
		t.Helper()
		done := make(chan error, 1)
		go func() { done <- f.s.SetHostTools(f.ctx, th.id, tools) }()
		frame := recvJSON(t, a)
		require.Equal(t, "set_host_tools", frame["type"])
		assert.Len(t, frame["tools"], 2)
		select {
		case <-done:
			t.Fatal("应答之前就返回了")
		default:
		}
		id, _ := frame["id"].(string)
		resp := fmt.Sprintf(`{"type":"response","id":%q,"command":"set_host_tools","success":%t,"error":"boom"}`, id, success)
		env, err := omprpc.ParseEnvelope([]byte(resp))
		require.NoError(t, err)
		f.s.onResponse(f.ctx, th, env, json.RawMessage(resp))
		select {
		case err := <-done:
			return err
		case <-time.After(5 * time.Second):
			t.Fatal("应答之后没有返回")
			return nil
		}
	}
	require.NoError(t, set(true))
	err := set(false)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "boom")

	idle := f.coordThread(f.orb("ready"), KindAssistant, StateIdle)
	assert.NoError(t, f.s.SetHostTools(f.ctx, idle.id, tools), "没有 agent：下次启动按 AgentProfile 取")
	assert.Empty(t, sent(a))

	w := f.thread(f.orb("ready"), StateIdle)
	assert.Error(t, f.s.SetHostTools(f.ctx, w.id, tools), "工作线程没有宿主工具")
}

// M19 2.4：宿主工具的调用上限按工具名取 Coordinator.HostToolTimeout，0 时用缺省的 60 秒。
func TestHostToolTimeoutPerTool(t *testing.T) {
	f := newFixture(t, Config{})
	coord := newFakeCoord()
	coord.timeouts = map[string]time.Duration{"fetch_thread_file": 5 * time.Minute}
	coord.deadlines = make(chan time.Time, 2)
	f.s.SetCoordinator(coord)
	th := f.coordThread(f.orb("ready"), KindAssistant, StateIdle)
	a := fakeAgent(16)
	attach(th, a, apigen.AgentStatusReady)

	for _, tc := range []struct {
		tool string
		want time.Duration
	}{{"fetch_thread_file", 5 * time.Minute}, {"list_threads", hostToolTimeout}} {
		start := time.Now()
		f.s.onFrame(f.ctx, th, th.orbID, []byte(`{"type":"host_tool_call","id":"h-`+tc.tool+`","toolCallId":"tc","toolName":"`+tc.tool+`","arguments":{}}`))
		d := <-coord.deadlines
		<-coord.calls
		assert.WithinDuration(t, start.Add(tc.want), d, 5*time.Second, tc.tool)
		assert.Equal(t, "host_tool_result", recvJSON(t, a)["type"])
	}
}

// M19 1.5：结果里的图片作为 image 块跟在 text 块之后；出错时不带图。
func TestHostToolResultFrameImages(t *testing.T) {
	decode := func(r HostToolResult) map[string]any {
		b, err := hostToolResultFrame("h-1", r)
		require.NoError(t, err)
		var m map[string]any
		require.NoError(t, json.Unmarshal(b, &m))
		return m["result"].(map[string]any)
	}
	img := HostToolImage{MimeType: "image/png", Data: "iVBORw0KGgo="}
	got := decode(HostToolResult{Text: "shot", Images: []HostToolImage{img}})
	assert.Equal(t, []any{
		map[string]any{"type": "text", "text": "shot"},
		map[string]any{"type": "image", "data": "iVBORw0KGgo=", "mimeType": "image/png"},
	}, got["content"])
	got = decode(HostToolResult{Text: "invalid: x", IsError: true, Images: []HostToolImage{img}})
	assert.Equal(t, []any{map[string]any{"type": "text", "text": "invalid: x"}}, got["content"])
}

// 工作线程的 host_tool_call 不交给协调层。
func TestHostToolCallIgnoredForWorkThreads(t *testing.T) {
	f := newFixture(t, Config{})
	coord := newFakeCoord()
	f.s.SetCoordinator(coord)
	th := f.thread(f.orb("ready"), StateIdle)
	attach(th, fakeAgent(4), apigen.AgentStatusReady)
	f.s.onFrame(f.ctx, th, th.orbID, []byte(`{"type":"host_tool_call","id":"h-1","toolName":"x"}`))
	f.s.Close()
	assert.Empty(t, coord.calls)
}

// seenRecorder 记录 Observer.Seen（用户交互）。
type seenRecorder struct {
	mu   sync.Mutex
	seen []string
}

func (r *seenRecorder) StateChanged(StateEvent)      {}
func (r *seenRecorder) InputRequested(InputEvent)    {}
func (r *seenRecorder) InputResolved(string, string) {}
func (r *seenRecorder) TurnEnded(TurnEvent)          {}
func (r *seenRecorder) EntriesAppended(string)       {}
func (r *seenRecorder) Seen(id string) {
	r.mu.Lock()
	r.seen = append(r.seen, id)
	r.mu.Unlock()
}

func (r *seenRecorder) count() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return len(r.seen)
}

// Deliver 以自动化身份追加消息：followUp 的 prompt、不清未读、不通知 Seen；ack 恰好一次；已下发后不能撤回；
// 之后这段活动里的宿主工具调用记为自动化回合，session_settled 后恢复。
func TestDeliverAutomation(t *testing.T) {
	f := newFixture(t, Config{})
	coord := newFakeCoord()
	f.s.SetCoordinator(coord)
	rec := &seenRecorder{}
	f.s.AddObserver(rec)
	th := f.coordThread(f.orb("ready"), KindAssistant, StateIdle)
	require.NoError(t, f.st.Q.SetThreadUnread(f.ctx, db.SetThreadUnreadParams{Unread: true, ID: th.id}))
	th.mu.Lock()
	th.unread = true
	th.mu.Unlock()
	a := fakeAgent(16)
	attach(th, a, apigen.AgentStatusReady)

	acks := make(chan error, 4)
	cancel, err := f.s.Deliver(f.ctx, th.id, AutoMessage{Text: "tick"}, func(e error) { acks <- e })
	require.NoError(t, err)
	frame := recvFrame(t, a)
	var m map[string]any
	require.NoError(t, json.Unmarshal([]byte(frame), &m))
	assert.Equal(t, "prompt", m["type"])
	assert.Equal(t, "tick", m["message"])
	assert.Equal(t, "followUp", m["streamingBehavior"])
	assert.False(t, cancel(), "已写到 agent 流的消息不能撤回")
	f.respond(th, frame, true, "")
	require.Len(t, acks, 1)
	assert.NoError(t, <-acks)

	row, err := f.st.Q.GetThread(f.ctx, th.id)
	require.NoError(t, err)
	assert.True(t, row.Unread, "自动化消息不清未读")
	assert.Zero(t, rec.count(), "自动化消息不算用户交互")

	f.s.onFrame(f.ctx, th, th.orbID, []byte(`{"type":"host_tool_call","id":"h-1","toolName":"archive_thread","arguments":{}}`))
	assert.False(t, (<-coord.calls).OwnerTurn, "自动化消息开启的回合")
	_ = recvFrame(t, a)
	f.s.onFrame(f.ctx, th, th.orbID, []byte(`{"type":"session_settled"}`))
	f.s.onFrame(f.ctx, th, th.orbID, []byte(`{"type":"host_tool_call","id":"h-2","toolName":"archive_thread","arguments":{}}`))
	assert.True(t, (<-coord.calls).OwnerTurn, "静止后恢复为主人的回合")

	// 用户命令照常清未读、记交互
	require.NoError(t, f.s.Command(f.ctx, th.id, json.RawMessage(`{"type":"prompt","message":"hi"}`), noReply))
	assert.Equal(t, 1, rec.count())
}

// orb 冻结时 Deliver 排队并唤醒；cancel 撤回排队的消息且不调 ack。
func TestDeliverQueuedCancel(t *testing.T) {
	f := newFixture(t, Config{})
	orb := f.orb("frozen")
	th := f.thread(orb, StateIdle)
	acked := false
	cancel, err := f.s.Deliver(f.ctx, th.id, AutoMessage{Text: "later"}, func(error) { acked = true })
	require.NoError(t, err)
	assert.Equal(t, orb, <-f.orbs.wakes)
	th.mu.Lock()
	assert.Len(t, th.queue, 1)
	th.mu.Unlock()
	assert.True(t, cancel())
	assert.False(t, cancel())
	th.mu.Lock()
	assert.Empty(t, th.queue)
	assert.Empty(t, th.pending)
	th.mu.Unlock()
	assert.False(t, acked)
}

func TestDeliverSteerAndArchived(t *testing.T) {
	f := newFixture(t, Config{})
	th := f.thread(f.orb("ready"), StateIdle)
	a := fakeAgent(16)
	attach(th, a, apigen.AgentStatusReady)
	f.frame(th, `{"type":"agent_start"}`)
	runTool(f, th)
	_, err := f.s.Deliver(f.ctx, th.id, AutoMessage{Text: "now", Steer: true}, nil)
	require.NoError(t, err)
	var m map[string]any
	require.NoError(t, json.Unmarshal([]byte(recvFrame(t, a)), &m))
	assert.Equal(t, "steer", m["type"])

	require.NoError(t, f.s.Archive(f.ctx, th.id))
	_, err = f.s.Deliver(f.ctx, th.id, AutoMessage{Text: "x"}, nil)
	var te *Error
	require.ErrorAs(t, err, &te)
	assert.Equal(t, "archived", te.Code)
	_, err = f.s.Deliver(f.ctx, "T-missing", AutoMessage{Text: "x"}, nil)
	require.ErrorIs(t, err, ErrNotFound)
}

// 协调 orb 被删除后，协调线程在下一条命令时经 EnsureOrb 挂到协调 orb 上。
func TestCoordinatorSelfHeal(t *testing.T) {
	f := newFixture(t, Config{})
	coord := newFakeCoord()
	coord.orbID = f.orb("frozen")
	f.s.SetCoordinator(coord)
	th := f.coordThread("", KindAssistant, StateIdle)
	require.NoError(t, f.s.Command(f.ctx, th.id, json.RawMessage(`{"type":"prompt","message":"hi"}`), noReply))
	assert.Equal(t, 1, coord.ensures)
	row, err := f.st.Q.GetThread(f.ctx, th.id)
	require.NoError(t, err)
	require.NotNil(t, row.OrbID)
	assert.Equal(t, coord.orbID, *row.OrbID)
	assert.Equal(t, coord.orbID, <-f.orbs.wakes, "排队并唤醒")
	require.NoError(t, f.s.Command(f.ctx, th.id, json.RawMessage(`{"type":"prompt","message":"again"}`), noReply))
	assert.Equal(t, 1, coord.ensures, "已有 orb 时不再调用")
}

// 协调 orb 就绪时只启动需要的协调对话：尚未启动过的、有排队命令的；空闲的等到有命令或被唤醒。主线常驻，空闲也启动。
// 工作线程照旧全部启动。
func TestCoordinatorOnDemandStart(t *testing.T) {
	f := newFixture(t, Config{})
	orb := f.orb("ready")
	idle := f.coordThread(orb, KindAssistant, StateIdle)
	main := f.coordThread(orb, KindAssistant, StateIdle)
	_, err := f.st.DB.ExecContext(f.ctx, `UPDATE threads SET main = 1 WHERE id = ?`, main.id)
	require.NoError(t, err)
	queued := f.coordThread(orb, KindAssistant, StateIdle)
	queued.mu.Lock()
	queued.queue = append(queued.queue, []byte(`{"type":"prompt","id":"oryn-x","message":"hi"}`))
	queued.mu.Unlock()
	fresh := f.coordThread(orb, KindSpace, StateProvisioning)
	work := f.thread(orb, StateIdle)
	f.s.handleOrbEvent(f.ctx, OrbEvent{OrbID: orb, Kind: OrbEventState, From: "resuming", To: "ready", Seq: 10})
	f.s.Close()
	status := func(th *thread) apigen.AgentStatus {
		th.mu.Lock()
		defer th.mu.Unlock()
		return th.agentStatus
	}
	assert.Equal(t, apigen.AgentStatusNone, status(idle))
	assert.Equal(t, apigen.AgentStatusStarting, status(main), "主线常驻")
	assert.Equal(t, apigen.AgentStatusStarting, status(queued))
	assert.Equal(t, apigen.AgentStatusStarting, status(fresh))
	assert.Equal(t, apigen.AgentStatusStarting, status(work))
}

// KeepWarm：orb 停机时唤醒（Focus 不会）；orb 就绪但 agent 没起时启动；agent 已就绪时不重启；orb failed 不自动重试。
func TestKeepWarm(t *testing.T) {
	f := newFixture(t, Config{})
	stopped := f.coordThread(f.orb("stopped"), KindAssistant, StateIdle)
	require.NoError(t, f.s.KeepWarm(f.ctx, stopped.id))
	assert.Equal(t, stopped.orbID, <-f.orbs.wakes, "停机的 orb 被唤醒")

	failed := f.coordThread(f.orb("failed"), KindAssistant, StateIdle)
	require.NoError(t, f.s.KeepWarm(f.ctx, failed.id))

	o := newCtlOrbs(t, f.orbs)
	f.s.orbs = o
	f.s.SetCoordinator(newFakeCoord())
	o.features["coordinator"] = true
	orb := f.orb("ready")
	cold := f.coordThread(orb, KindAssistant, StateIdle)
	warm := f.coordThread(orb, KindAssistant, StateIdle)
	attach(warm, fakeAgent(16), apigen.AgentStatusReady)
	require.NoError(t, f.s.KeepWarm(f.ctx, warm.id))
	require.NoError(t, f.s.KeepWarm(f.ctx, cold.id))
	started := func() []string {
		var ids []string
		o.mu.Lock()
		defer o.mu.Unlock()
		for _, c := range o.calls {
			if c.method == "agent.start" {
				var p apigen.LinkCtlAgentStartParams
				require.NoError(t, json.Unmarshal(c.params, &p))
				ids = append(ids, p.ThreadID)
			}
		}
		return ids
	}
	// 启动在后台进行：先等它发出 agent.start 再关服务，否则 Close 取消 ctx 时启动可能还没走到下发
	require.Eventually(t, func() bool { return len(started()) > 0 }, 5*time.Second, 5*time.Millisecond)
	f.s.Close()
	select {
	case id := <-f.orbs.wakes:
		t.Fatalf("不该唤醒 %s", id)
	default:
	}
	assert.Equal(t, []string{cold.id}, started(), "只启动没起的 agent，已就绪的不重启")
}

// 旧的启动重试被主人停止，或停止受限进程时流断了、stop 失败。新回答只补发启动，
// 即使请求的是完整模式，旧监督器仍在时也必须认它报回的受限变体。
func TestWakeForDeliveryAfterStop(t *testing.T) {
	for _, failed := range []bool{false, true} {
		t.Run(fmt.Sprintf("停止失败=%t", failed), func(t *testing.T) {
			f := newFixture(t, Config{})
			o := newCtlOrbs(t, f.orbs)
			f.s.orbs = o
			f.s.SetCoordinator(newFakeCoord())
			o.features["coordinator"] = true
			th := f.coordThread(f.orb("ready"), KindAssistant, StateIdle)
			want := ""
			th.mu.Lock()
			th.main = true
			if failed {
				th.agentStatus, th.streamSeen = apigen.AgentStatusReady, true
				want = "main_restricted"
				o.oldVariant = &want
				o.stopHook = func() error { return &link.CtlError{Code: link.CodeBusy, Message: "busy"} }
			} else {
				th.agentStatus, th.unsynced, th.startStopped = apigen.AgentStatusExited, true, true
			}
			th.mu.Unlock()
			if failed {
				f.s.RefreshAgent(f.ctx, th.id)
				require.Equal(t, "agent.stop", o.nextCall(t).method)
				require.Eventually(t, func() bool {
					th.mu.Lock()
					defer th.mu.Unlock()
					return !th.stopping
				}, 5*time.Second, time.Millisecond)
			}
			require.False(t, f.s.AgentCold(f.ctx, th.id))
			f.s.WakeForDelivery(f.ctx, th.id)
			require.Equal(t, "agent.start", o.nextCall(t).method)
			a := fakeAgent(16)
			attach(th, a, apigen.AgentStatusReady)
			require.Eventually(t, func() bool {
				v, known := f.s.AgentVariant(f.ctx, th.id)
				return known && v == want
			}, 5*time.Second, time.Millisecond)
			assert.Empty(t, prompts(sent(a)), "补唤醒不把主人的回答交给变体未确认的进程")
		})
	}
}

// agent 接上了流、还没上报就绪就被换代停掉：线程仍是 provisioning，KeepWarm 照样启动下一代，不会一直停着。
func TestKeepWarmAfterStopBeforeReady(t *testing.T) {
	f := newFixture(t, Config{})
	o := newCtlOrbs(t, f.orbs)
	f.s.orbs = o
	f.s.SetCoordinator(newFakeCoord())
	o.features["coordinator"] = true
	th := f.coordThread(f.orb("ready"), KindAssistant, StateProvisioning)
	th.mu.Lock()
	th.agent, th.agentStatus = fakeAgent(16), apigen.AgentStatusStarting // 不用 attach：它算就绪过
	th.mu.Unlock()
	calls := func(method string) int {
		o.mu.Lock()
		defer o.mu.Unlock()
		n := 0
		for _, c := range o.calls {
			if c.method == method {
				n++
			}
		}
		return n
	}
	f.s.RefreshAgent(f.ctx, th.id)
	require.Eventually(t, func() bool { return calls("agent.stop") == 1 && f.s.AgentCold(f.ctx, th.id) }, 5*time.Second, 5*time.Millisecond)
	require.NoError(t, f.s.KeepWarm(f.ctx, th.id))
	require.Eventually(t, func() bool { return calls("agent.start") == 1 }, 5*time.Second, 5*time.Millisecond, "停掉之后没有再启动")
	f.s.Close()
}

// 用真实的活动分支生成可辨认的启动提示词，检查下一条消息实际交给了哪一代 agent。
type branchCoord struct {
	*fakeCoord
	f *fixture
}

func (c branchCoord) AgentProfile(ctx context.Context, id string) (AgentProfile, error) {
	row, err := c.f.st.Q.GetThread(ctx, id)
	if err != nil {
		return AgentProfile{}, err
	}
	rows, err := c.f.s.RecentBranchMessages(ctx, row, 12)
	if err != nil {
		return AgentProfile{}, err
	}
	prof := c.prof
	for _, r := range rows {
		prof.SystemPrompt += "\n" + r.EntryID
	}
	return prof, nil
}

func TestMainRewindRefreshesBriefBeforeNextPrompt(t *testing.T) {
	for _, tc := range []struct {
		name, cmd, target, result, want string
		markerFirst, stopFails          bool
		lookupFails, missingLeaf        bool
	}{
		{name: "回到助手回复", cmd: "switch_leaf", target: "B", result: `{"activeLeafId":"B"}`, want: "\nA\nB"},
		{name: "编辑首条用户消息", cmd: "switch_leaf", target: "A", result: `{}`},
		{name: "落盘先到", cmd: "switch_leaf", target: "C", result: `{"activeLeafId":"B"}`, want: "\nA\nB", markerFirst: true},
		{name: "会话树跳转", cmd: "navigate_tree", target: "B", result: `{"leafId":"B"}`, want: "\nA\nB"},
		{name: "查询失败后标记迟到", cmd: "navigate_tree", target: "B", want: "\nA\nB", lookupFails: true},
		{name: "缺叶子后补查", cmd: "navigate_tree", target: "B", result: `{"leafId":"B"}`, want: "\nA\nB", missingLeaf: true},
		{name: "停止失败后重试", cmd: "switch_leaf", target: "B", result: `{"activeLeafId":"B"}`, want: "\nA\nB", stopFails: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				f := newFixture(t, Config{})
				o := newCtlOrbs(t, f.orbs)
				o.features[orbs.FeatureCoordinator] = true
				f.s.orbs = o
				coord := branchCoord{newFakeCoord(), f}
				f.s.SetCoordinator(coord)
				orb := f.orb("ready")
				th := f.coordThread(orb, KindAssistant, StateIdle)
				th.main = true
				_, end := f.appendLines(th, orb, "main.jsonl", 0, msgLine("A", "", "user", 1),
					msgLine("B", "A", "assistant", 2), msgLine("C", "B", "user", 3), msgLine("D", "C", "assistant", 4))
				checkStart := func(want string) apigen.LinkCtlAgentStartParams {
					t.Helper()
					call := o.nextCall(t)
					require.Equal(t, "agent.start", call.method)
					var p apigen.LinkCtlAgentStartParams
					require.NoError(t, json.Unmarshal(call.params, &p))
					require.Equal(t, coord.prof.SystemPrompt+want, *p.SystemPrompt)
					return p
				}
				f.s.startAgent(f.ctx, th.id)
				checkStart("\nA\nB\nC\nD")
				old := fakeAgent(16)
				attach(th, old, apigen.AgentStatusReady)
				exited := func() error {
					f.s.onAgentStatus(f.ctx, orb, json.RawMessage(`{"threadId":"`+th.id+`","status":"exited"}`))
					return nil
				}
				o.stopHook = exited
				if tc.stopFails {
					o.stopHook = func() error { return &link.CtlError{Code: link.CodeBusy, Message: "busy"} }
				}
				require.NoError(t, f.s.Command(f.ctx, th.id, json.RawMessage(fmt.Sprintf(`{"type":%q,"entryId":%q}`, tc.cmd, tc.target)), noReply))
				frame := recvFrame(t, old)
				marker := func() {
					f.appendLines(th, orb, "main.jsonl", end, `{"type":"custom","customType":"oryn-leaf","id":"jump","parentId":"B","activeLeafId":"B"}`)
				}
				if tc.markerFirst {
					marker()
				}
				if tc.cmd == "navigate_tree" {
					f.respond(th, frame, true, `{}`)
					frame = recvFrame(t, old)
					require.Contains(t, frame, `"get_tree"`)
				}
				send := func() {
					require.NoError(t, f.s.Command(f.ctx, th.id, json.RawMessage(`{"type":"prompt","message":"继续"}`), noReply))
				}
				early := tc.markerFirst || tc.cmd == "navigate_tree" || tc.stopFails
				if early {
					send()
				}
				if tc.lookupFails || tc.missingLeaf {
					f.respond(th, frame, tc.missingLeaf, `{}`)
					require.Empty(t, sent(old), "叶子未知时不能释放已排队的消息")
					require.NoError(t, f.s.Command(f.ctx, th.id, json.RawMessage(`{"type":"prompt","message":"再补充"}`), noReply))
					require.Empty(t, sent(old), "等待确认期间新消息也不能交给旧进程")
					if tc.lookupFails {
						marker()
					} else {
						f.s.checkStates()
						frame = recvFrame(t, old)
						require.Contains(t, frame, `"get_tree"`)
						f.respond(th, frame, true, tc.result)
					}
				} else {
					f.respond(th, frame, true, tc.result)
				}
				if !early {
					send()
				}
				synctest.Wait()
				require.Empty(t, sent(old), "回退后的消息发给了带旧近况的进程")
				require.Equal(t, "agent.stop", o.nextCall(t).method)
				if tc.stopFails {
					o.mu.Lock()
					o.stopHook = exited
					o.mu.Unlock()
					require.NoError(t, f.s.Wake(f.ctx, th.id))
					require.Equal(t, "agent.stop", o.nextCall(t).method)
				}
				p := checkStart(tc.want)
				require.NotContains(t, frameTypes(p.InitFrames), "clear_context", "回退选中的工具结果和分支摘要不能丢")
				next := fakeAgent(16)
				attach(th, next, apigen.AgentStatusReady)
				f.s.onAgentStatus(f.ctx, orb, json.RawMessage(`{"threadId":"`+th.id+`","status":"ready"}`))
				delivered := strings.Join(sent(next), "\n")
				require.Contains(t, delivered, "继续")
				if tc.lookupFails || tc.missingLeaf {
					require.Contains(t, delivered, "再补充")
				}
			})
		})
	}
}

func TestMainUnmovedRewindReleasesPrompt(t *testing.T) {
	for _, tc := range []struct {
		name, cmd, result string
		success           bool
	}{
		{"取消", "switch_leaf", `{"cancelled":true}`, true},
		{"未移动", "switch_leaf", `{"activeLeafId":"B"}`, true},
		{"补查确认未移动", "navigate_tree", `{"leafId":"B"}`, true},
		{"失败", "switch_leaf", "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t, Config{})
			th := f.coordThread(f.orb("ready"), KindAssistant, StateIdle)
			th.main = true
			f.appendLines(th, th.orbID, "main.jsonl", 0, msgLine("A", "", "user", 1), msgLine("B", "A", "assistant", 2))
			a := fakeAgent(16)
			attach(th, a, apigen.AgentStatusReady)
			require.NoError(t, f.s.Command(f.ctx, th.id, json.RawMessage(fmt.Sprintf(`{"type":%q,"entryId":"B"}`, tc.cmd)), noReply))
			frame := recvFrame(t, a)
			if tc.cmd == "navigate_tree" {
				f.respond(th, frame, true, `{}`)
				f.respond(th, recvFrame(t, a), false, "")
				f.s.checkStates()
				frame = recvFrame(t, a)
				require.Contains(t, frame, `"get_tree"`)
			}
			require.NoError(t, f.s.Command(f.ctx, th.id, json.RawMessage(`{"type":"prompt","message":"仍在原分支"}`), noReply))
			require.Empty(t, sent(a))
			f.respond(th, frame, tc.success, tc.result)
			require.Contains(t, strings.Join(sent(a), "\n"), "仍在原分支")
		})
	}
}

// RefreshAgent：正忙时等 session_settled 再停；停下后的 exited 不算重启耗尽。
func TestRefreshAgentStopsAfterSettled(t *testing.T) {
	f := newFixture(t, Config{})
	o := newCtlOrbs(t, f.orbs)
	f.s.orbs = o
	replied := make(chan struct{})
	release := sync.OnceFunc(func() { close(replied) })
	defer release()
	o.stopHook = func() error {
		<-replied
		return nil
	}
	th := f.coordThread(f.orb("ready"), KindSpace, StateIdle)
	attach(th, fakeAgent(16), apigen.AgentStatusReady)
	th.mu.Lock()
	th.settled = false
	th.mu.Unlock()
	f.s.RefreshAgent(f.ctx, th.id)
	o.mu.Lock()
	assert.Empty(t, o.calls, "正忙：先不停")
	o.mu.Unlock()
	f.s.onFrame(f.ctx, th, th.orbID, []byte(`{"type":"session_settled"}`))
	c := o.nextCall(t)
	assert.Equal(t, "agent.stop", c.method)

	raw, _ := json.Marshal(apigen.LinkCtlAgentStatusParams{ThreadID: th.id, Status: "exited"})
	f.s.onAgentStatus(f.ctx, th.orbID, raw)
	f.s.startAgent(f.ctx, th.id)
	th.mu.Lock()
	defer th.mu.Unlock()
	assert.NotEqual(t, StateError, th.state, "主动停止不是故障")
	assert.True(t, th.stopping, "exited 先到时仍须等待停止应答")
	assert.Equal(t, apigen.AgentStatusExited, th.agentStatus)
}

func TestRefreshAgentDeliversAfterStopFailure(t *testing.T) {
	f := newFixture(t, Config{})
	o := newCtlOrbs(t, f.orbs)
	f.s.orbs = o
	replied := make(chan struct{})
	release := sync.OnceFunc(func() { close(replied) })
	defer release()
	o.stopHook = func() error {
		<-replied
		return &link.CtlError{Code: link.CodeBusy, Message: "busy"}
	}
	th := f.coordThread(f.orb("ready"), KindAssistant, StateIdle)
	a := fakeAgent(16)
	attach(th, a, apigen.AgentStatusReady)
	th.mu.Lock()
	th.settled = true
	th.mu.Unlock()
	f.s.RefreshAgent(f.ctx, th.id)
	require.Equal(t, "agent.stop", o.nextCall(t).method)

	ack := make(chan error, 1)
	_, err := f.s.Deliver(f.ctx, th.id, AutoMessage{Text: "stop failed"}, func(err error) { ack <- err })
	require.NoError(t, err)
	release()
	deadline := time.NewTimer(3 * time.Second)
	defer deadline.Stop()
	for {
		select {
		case frame := <-a.out:
			typ, _, _ := frameHeader(frame)
			if typ == "prompt" {
				require.Contains(t, string(frame), "stop failed")
				f.respond(th, string(frame), true, "")
				select {
				case err := <-ack:
					require.NoError(t, err)
				case <-deadline.C:
					t.Fatal("排队消息的应答没有送达")
				}
				return
			}
		case <-deadline.C:
			t.Fatal("停止失败后旧流未收到排队消息")
		}
	}
}

// RefreshAgent 落在静止之后、仍有在途命令时（如 session_settled 触发的 get_state）：最后一条应答到了就停，
// 不等下一回合（M19 真机验收：主线换段后的下一条消息仍由旧 agent 处理）。
func TestRefreshAgentStopsWhenPendingDrains(t *testing.T) {
	f := newFixture(t, Config{})
	o := newCtlOrbs(t, f.orbs)
	f.s.orbs = o
	th := f.coordThread(f.orb("ready"), KindAssistant, StateIdle)
	attach(th, fakeAgent(16), apigen.AgentStatusReady)
	th.mu.Lock()
	th.settled = true
	th.pending["internal-9"] = &pendingCmd{cmdType: "get_state", id: "internal-9", sent: true}
	th.mu.Unlock()
	f.s.RefreshAgent(f.ctx, th.id)
	o.mu.Lock()
	assert.Empty(t, o.calls, "还有在途命令：先不停")
	o.mu.Unlock()
	f.s.onFrame(f.ctx, th, th.orbID, []byte(`{"type":"response","id":"internal-9","command":"get_state","success":true,"data":{}}`))
	c := o.nextCall(t)
	assert.Equal(t, "agent.stop", c.method)
}

// 内部调用超时（agent 一直不应答，例如 MCP 握手卡住时的 get_mcp_servers）：撤下未决命令，等着重启的 agent 照常停下。
func TestTimedOutCallDoesNotBlockRefresh(t *testing.T) {
	f := newFixture(t, Config{CallTimeout: 50 * time.Millisecond})
	o := newCtlOrbs(t, f.orbs)
	f.s.orbs = o
	th := f.coordThread(f.orb("ready"), KindAssistant, StateIdle)
	a := fakeAgent(16)
	attach(th, a, apigen.AgentStatusReady)
	th.mu.Lock()
	th.settled = true
	th.mu.Unlock()
	_, err := f.s.MCPServers(f.ctx, th.id)
	require.ErrorContains(t, err, "get_mcp_servers timed out")
	assert.Contains(t, strings.Join(sent(a), "\n"), `"type":"get_mcp_servers"`, "命令已写到 agent 流")
	th.mu.Lock()
	assert.Empty(t, th.pending)
	th.mu.Unlock()
	f.s.RefreshAgent(f.ctx, th.id)
	c := o.nextCall(t)
	assert.Equal(t, "agent.stop", c.method)
}

// 旧 start 已命中原监督器，只是应答还在途；新的 start 必须等它应答后接手排队消息。
func TestRefreshAgentDeliversAfterInFlightStart(t *testing.T) {
	for _, when := range []string{"before stop reply", "after stop reply"} {
		t.Run(when, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				f := newFixture(t, Config{})
				o := newCtlOrbs(t, f.orbs)
				o.features[orbs.FeatureCoordinator] = true
				f.s.orbs = o
				f.s.SetCoordinator(&fakeCoord{})
				startReply, stopReply := make(chan struct{}), make(chan struct{})
				releaseStart := sync.OnceFunc(func() { close(startReply) })
				releaseStop := sync.OnceFunc(func() { close(stopReply) })
				defer releaseStart()
				defer releaseStop()
				o.startHook = func() { <-startReply }
				o.stopHook = func() error { <-stopReply; return nil }

				orbID := f.orb("ready")
				th := f.coordThread(orbID, KindAssistant, StateIdle)
				old := fakeAgent(16)
				attach(th, old, apigen.AgentStatusReady)
				th.mu.Lock()
				th.settled = true
				th.mu.Unlock()
				require.NoError(t, f.s.Wake(f.ctx, th.id))
				require.Equal(t, "agent.start", o.nextCall(t).method)
				f.s.RefreshAgent(f.ctx, th.id)
				require.Equal(t, "agent.stop", o.nextCall(t).method)

				ack := make(chan error, 1)
				deliver := func() {
					_, err := f.s.Deliver(f.ctx, th.id, AutoMessage{Text: "new profile"}, func(err error) { ack <- err })
					require.NoError(t, err)
				}
				if when == "before stop reply" {
					deliver()
				}
				f.s.onAgentStatus(f.ctx, orbID, json.RawMessage(`{"threadId":"`+th.id+`","status":"exited"}`))
				releaseStop()
				synctest.Wait() // 停止应答及其唤醒均已处理，旧 start 仍卡在应答上。
				if when == "after stop reply" {
					deliver()
					synctest.Wait()
				}
				require.Empty(t, sent(old), "旧 agent 不应收到新消息")
				releaseStart()
				synctest.Wait()
				select {
				case call := <-o.reqCh:
					require.Equal(t, "agent.start", call.method)
				default:
					t.Fatal("旧 start 应答后没有启动新一代，消息无人接手")
				}

				next := fakeAgent(16)
				attach(th, next, apigen.AgentStatusReady)
				f.s.onAgentStatus(f.ctx, orbID, json.RawMessage(`{"threadId":"`+th.id+`","status":"ready"}`))
				for _, frame := range sent(next) {
					typ, _, _ := frameHeader([]byte(frame))
					if typ == "prompt" {
						require.Contains(t, frame, "new profile")
						f.respond(th, frame, true, "")
					}
				}
				synctest.Wait()
				select {
				case err := <-ack:
					require.NoError(t, err)
				default:
					t.Fatal("新 agent 没有接收并应答排队消息")
				}
			})
		})
	}
}

// 列表默认只有工作线程；kind=all 含协调对话；space 过滤；Thread.schedule 来自线程内定时。
func TestListKindSpaceAndSchedule(t *testing.T) {
	f := newFixture(t, Config{})
	orb := f.orb("ready")
	w := f.thread(orb, StateIdle)
	other := f.thread(orb, StateIdle)
	c := f.coordThread(orb, KindSpace, StateIdle)
	_, err := f.st.Q.SetThreadSpace(f.ctx, db.SetThreadSpaceParams{SpaceID: new("spc_A"), UpdatedAt: 2, ID: w.id})
	require.NoError(t, err)
	next := int64(1_900_000_000_000)
	require.NoError(t, f.st.Q.InsertSchedule(f.ctx, db.InsertScheduleParams{
		ID: ids.New("sch"), Mode: "thread", ThreadID: &w.id, Kind: "every", Spec: "1h0m0s", Timezone: "UTC", Prompt: "p",
		Enabled: true, NextRunAt: &next, CreatedBy: "user", CreatedAt: 1, UpdatedAt: 1, Overlap: "skip", KeepLast: 5,
	}))

	idsOf := func(list []apigen.Thread) []string {
		var out []string
		for _, t := range list {
			out = append(out, t.ID)
		}
		return out
	}
	list, err := f.s.List(f.ctx, ListFilter{})
	require.NoError(t, err)
	assert.ElementsMatch(t, []string{w.id, other.id}, idsOf(list))
	list, err = f.s.List(f.ctx, ListFilter{Kind: "all"})
	require.NoError(t, err)
	assert.ElementsMatch(t, []string{w.id, other.id, c.id}, idsOf(list))
	list, err = f.s.List(f.ctx, ListFilter{Kind: KindSpace})
	require.NoError(t, err)
	assert.Equal(t, []string{c.id}, idsOf(list))
	list, err = f.s.List(f.ctx, ListFilter{Space: "spc_A"})
	require.NoError(t, err)
	require.Equal(t, []string{w.id}, idsOf(list))
	require.NotNil(t, list[0].Schedule)
	assert.True(t, list[0].Schedule.Enabled)
	assert.Equal(t, next, *list[0].Schedule.NextRunAt)
	require.NotNil(t, list[0].SpaceID)

	got, err := f.s.Get(f.ctx, c.id)
	require.NoError(t, err)
	require.NotNil(t, got.Kind)
	assert.Equal(t, apigen.ThreadKindSpace, *got.Kind)
	got, err = f.s.Get(f.ctx, w.id)
	require.NoError(t, err)
	assert.Nil(t, got.Kind, "work 省略")
	require.NotNil(t, got.Schedule)
	idx, err := f.s.Index(f.ctx)
	require.NoError(t, err)
	assert.Contains(t, idsOf(idx), c.id, "index 含协调对话")
}

// space 行（需要一个 kind=space 的聊天线程）。
func (f *fixture) space(name string) (spaceID string, chat *thread) {
	f.t.Helper()
	chat = f.coordThread(f.orb("ready"), KindSpace, StateIdle)
	spaceID = ids.New("spc")
	require.NoError(f.t, f.st.Q.CreateSpace(f.ctx, db.CreateSpaceParams{ID: spaceID, Name: name, ThreadID: chat.id, CreatedAt: 1, UpdatedAt: 1}))
	return spaceID, chat
}

// 主人可以开关工作线程的静音；改别的字段不影响它；协调对话不能静音。
func TestPatchMuted(t *testing.T) {
	f := newFixture(t, Config{})
	sp, chat := f.space("m")
	w := f.thread(f.orb("ready"), StateIdle)
	yes, no := true, false

	got, err := f.s.Patch(f.ctx, w.id, apigen.ThreadPatch{Muted: &yes})
	require.NoError(t, err)
	require.NotNil(t, got.Muted)
	assert.True(t, *got.Muted)
	got, err = f.s.Patch(f.ctx, w.id, apigen.ThreadPatch{SpaceID: &sp, Pinned: &yes})
	require.NoError(t, err)
	require.NotNil(t, got.Muted, "改别的字段不取消静音")
	idx, err := f.s.Index(f.ctx)
	require.NoError(t, err)
	for _, th := range idx {
		if th.ID == w.id {
			assert.NotNil(t, th.Muted, "index 带静音")
		}
	}
	got, err = f.s.Patch(f.ctx, w.id, apigen.ThreadPatch{Muted: &no})
	require.NoError(t, err)
	assert.Nil(t, got.Muted)

	_, err = f.s.Patch(f.ctx, chat.id, apigen.ThreadPatch{Muted: &yes})
	var te *Error
	require.ErrorAs(t, err, &te)
	assert.Equal(t, CodeCoordinatorRestricted, te.Code)
}

func TestPatchSpaceAndShipped(t *testing.T) {
	f := newFixture(t, Config{})
	sp, chat := f.space("m9")
	w := f.thread(f.orb("ready"), StateIdle)

	got, err := f.s.Patch(f.ctx, w.id, apigen.ThreadPatch{SpaceID: &sp})
	require.NoError(t, err)
	require.NotNil(t, got.SpaceID)
	assert.Equal(t, sp, *got.SpaceID)
	w.mu.Lock()
	assert.Equal(t, sp, w.spaceID)
	w.mu.Unlock()
	empty := ""
	got, err = f.s.Patch(f.ctx, w.id, apigen.ThreadPatch{SpaceID: &empty})
	require.NoError(t, err)
	assert.Nil(t, got.SpaceID)
	missing := "spc_01JZZZZZZZZZZZZZZZZZZZZZZZ"
	_, err = f.s.Patch(f.ctx, w.id, apigen.ThreadPatch{SpaceID: &missing})
	var te *Error
	require.ErrorAs(t, err, &te)
	assert.Equal(t, "space_not_found", te.Code)
	_, err = f.s.Patch(f.ctx, chat.id, apigen.ThreadPatch{SpaceID: &sp})
	require.ErrorAs(t, err, &te)
	assert.Equal(t, CodeCoordinatorRestricted, te.Code)

	yes, no := true, false
	got, err = f.s.Patch(f.ctx, w.id, apigen.ThreadPatch{Shipped: &yes})
	require.NoError(t, err)
	require.NotNil(t, got.ShippedAt)
	require.NotNil(t, got.ArchivedAt, "标记已交付即归档")
	got, err = f.s.Patch(f.ctx, w.id, apigen.ThreadPatch{Shipped: &no})
	require.NoError(t, err)
	assert.Nil(t, got.ShippedAt)
	assert.NotNil(t, got.ArchivedAt, "清除标记不取消归档")

	err = f.s.Delete(f.ctx, chat.id)
	require.ErrorAs(t, err, &te)
	assert.Equal(t, "space_thread", te.Code)
	require.NoError(t, f.s.DeleteSpaceThread(f.ctx, chat.id, nil))
	_, err = f.st.Q.GetSpace(f.ctx, sp)
	assert.Error(t, err, "spaces 行随聊天线程级联删除")
}

// 新建线程：不能挂到协调 orb、不能指定 @host；Space / 父线程 / 定时运行写入线程行。
func TestCreateM9Params(t *testing.T) {
	f := newFixture(t, Config{})
	coordOrb := ids.Orb()
	prov := mkOrbRow(f.ctx, f.st, "ready") // 确保 provider 已存在
	o, err := f.st.Q.GetOrb(f.ctx, prov)
	require.NoError(t, err)
	require.NoError(t, f.st.Q.CreateOrb(f.ctx, db.CreateOrbParams{ID: coordOrb, ProviderID: o.ProviderID, Type: "host", Image: "",
		State: "ready", StateChangedAt: 1, TokenHash: ids.Hash("oot_" + coordOrb), CreatedAt: 1, Coordinator: true}))
	var te *Error
	_, err = f.s.Create(f.ctx, CreateParams{Prompt: "x", OrbID: coordOrb})
	require.ErrorAs(t, err, &te)
	assert.Equal(t, CodeCoordinatorRestricted, te.Code)
	_, err = f.s.Create(f.ctx, CreateParams{Prompt: "x", Provider: "@host"})
	require.ErrorAs(t, err, &te)
	assert.Equal(t, CodeCoordinatorRestricted, te.Code)
	_, err = f.s.Create(f.ctx, CreateParams{Prompt: "x", SpaceID: "spc_01JZZZZZZZZZZZZZZZZZZZZZZZ"})
	require.ErrorAs(t, err, &te)
	assert.Equal(t, "space_not_found", te.Code)

	sp, chat := f.space("m9")
	got, err := f.s.Create(f.ctx, CreateParams{Prompt: "x", SpaceID: sp, ParentThreadID: chat.id, ScheduleID: "sch_A", ScheduleRun: 3})
	require.NoError(t, err)
	require.NotNil(t, got.SpaceID)
	assert.Equal(t, sp, *got.SpaceID)
	require.NotNil(t, got.ParentThreadID)
	assert.Equal(t, chat.id, *got.ParentThreadID)
	require.NotNil(t, got.ScheduleRun)
	assert.Equal(t, apigen.ThreadScheduleRun{ScheduleID: "sch_A", Run: 3}, *got.ScheduleRun)
}
