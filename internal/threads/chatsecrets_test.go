package threads

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/omprpc"
	"github.com/Lynricsy/Oryn/internal/secrets"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

// fakeChatSecrets 记下每次调用的 mentions，返回固定的值。
type fakeChatSecrets struct {
	mu    sync.Mutex
	calls [][]string
	vals  []secrets.ChatValue
	err   error
}

func (f *fakeChatSecrets) ThreadSecrets(_ context.Context, _ string, mentions []string) ([]secrets.ChatValue, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, mentions)
	return f.vals, f.err
}

func (f *fakeChatSecrets) ThreadSecretsStrict(context.Context, string) ([]secrets.ChatValue, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.vals, f.err
}

type registerFrame struct {
	Type      string  `json:"type"`
	ID        *string `json:"id"`
	SecretID  string  `json:"secretId"`
	Value     string  `json:"value"`
	Ephemeral bool    `json:"ephemeral"`
}

func decodeRegister(t *testing.T, s string) registerFrame {
	t.Helper()
	var r registerFrame
	require.NoError(t, json.Unmarshal([]byte(s), &r), s)
	return r
}

// 消息里有 @s:<id> 时，注册帧（线程全部引用）先于消息写进 agent 流；不带 id、不登记未决、不进队列与 startup_frames。
// 没有 @s: 的消息与非消息命令不读库。
func TestChatSecretsRegisteredBeforeMessage(t *testing.T) {
	f := newFixture(t, Config{})
	fake := &fakeChatSecrets{vals: []secrets.ChatValue{
		{ID: "e-abc123", Value: "ghp_secretvalue", Ephemeral: true},
		{ID: "github-token", Value: "named-secret"},
	}}
	f.s.SetChatSecrets(fake)
	th := f.thread(f.orb("ready"), StateIdle)
	a := fakeAgent(16)
	attach(th, a, apigen.AgentStatusReady)
	f.s.onFrame(f.ctx, th, th.orbID, []byte(`{"type":"oryn_turn","turn":"A"}`))

	require.NoError(t, f.s.Command(f.ctx, th.id, json.RawMessage(`{"type":"prompt","message":"plain text, mail a@s:x"}`), noReply))
	require.NoError(t, f.s.Command(f.ctx, th.id, json.RawMessage(`{"type":"get_state"}`), noReply))
	assert.Empty(t, fake.calls, "没有 @s:<id> 的帧不读库")
	_ = sent(a)

	for _, typ := range []string{"prompt", "steer", "follow_up", "abort_and_prompt"} {
		fake.calls = nil
		msg := `{"type":"` + typ + `","message":"use @s:e-abc123 and (@s:github-token) twice @s:e-abc123"}`
		if typ == "abort_and_prompt" {
			msg = strings.TrimSuffix(msg, "}") + `,"orynTurn":"A"}`
		}
		require.NoError(t, f.s.Command(f.ctx, th.id, json.RawMessage(msg), noReply), typ)
		frames := sent(a)
		require.Len(t, frames, 3, typ)
		r0, r1 := decodeRegister(t, frames[0]), decodeRegister(t, frames[1])
		assert.Equal(t, registerFrame{Type: "oryn_register_secret", SecretID: "e-abc123", Value: "ghp_secretvalue", Ephemeral: true}, r0, typ)
		assert.Equal(t, registerFrame{Type: "oryn_register_secret", SecretID: "github-token", Value: "named-secret"}, r1, typ)
		assert.NotContains(t, frames[1], "ephemeral", "非线程级不写 ephemeral")
		mt, _, _ := frameHeader(json.RawMessage(frames[2]))
		assert.Equal(t, typ, mt, "消息排在注册之后")
		assert.Equal(t, [][]string{{"e-abc123", "github-token"}}, fake.calls, typ)
	}

	th.mu.Lock()
	for _, p := range th.pending {
		assert.NotEqual(t, "oryn_register_secret", p.cmdType, "注册帧不登记未决")
	}
	assert.Empty(t, th.queue)
	th.mu.Unlock()
	row, err := f.st.Q.GetThread(f.ctx, th.id)
	require.NoError(t, err)
	assert.NotContains(t, string(row.StartupFrames), "ghp_secretvalue")

	// Core 的应答（没有 id）直接丢弃：不报错、不改线程
	resp := `{"type":"response","command":"oryn_register_secret","success":true,"data":{"id":"e-abc123","n":1}}`
	env, err := omprpc.ParseEnvelope([]byte(resp))
	require.NoError(t, err)
	th.mu.Lock()
	before := len(th.pending)
	th.mu.Unlock()
	f.s.onResponse(f.ctx, th, env, json.RawMessage(resp))
	th.mu.Lock()
	assert.Len(t, th.pending, before)
	th.mu.Unlock()
}

// 就绪时先补注册线程全部引用（mentions 为空），再发 oryn_mark_session_start 与排队的命令。
func TestChatSecretsReregisteredOnReady(t *testing.T) {
	f := newFixture(t, Config{})
	fake := &fakeChatSecrets{vals: []secrets.ChatValue{{ID: "k", Value: "v1"}}}
	f.s.SetChatSecrets(fake)
	th := f.thread(f.orb("ready"), StateProvisioning)
	th.mu.Lock()
	th.queue = append(th.queue, []byte(`{"id":"q1","type":"prompt","message":"first"}`))
	th.mu.Unlock()
	a := fakeAgent(16)
	attach(th, a, apigen.AgentStatusReady)
	th.mu.Lock()
	f.s.onReadyLocked(f.ctx, th)
	th.mu.Unlock()

	frames := sent(a)
	require.NotEmpty(t, frames)
	assert.Equal(t, registerFrame{Type: "oryn_register_secret", SecretID: "k", Value: "v1"}, decodeRegister(t, frames[0]))
	rest := afterMark(t, frames[1:])
	require.NotEmpty(t, rest)
	assert.Contains(t, rest[0], `"first"`)
	assert.Equal(t, [][]string{nil}, fake.calls)
}

// 主人覆盖密钥后、Core 收到新值之前，别名还会还原成旧值：新旧值都认得。只看字符串值（含嵌套、转义），不看键与数字；
// 解析不了的参数按含有处理。
func TestHoldsChatSecret(t *testing.T) {
	f := newFixture(t, Config{})
	fake := &fakeChatSecrets{vals: []secrets.ChatValue{{ID: "k", Value: "old\n\"1\""}}}
	f.s.SetChatSecrets(fake)
	th := f.thread(f.orb("ready"), StateIdle)
	attach(th, fakeAgent(16), apigen.AgentStatusReady)
	require.NoError(t, f.s.Command(f.ctx, th.id, json.RawMessage(`{"type":"prompt","message":"use @s:k"}`), noReply))
	fake.mu.Lock()
	fake.vals = []secrets.ChatValue{{ID: "k", Value: "4242"}}
	fake.mu.Unlock()

	for args, want := range map[string]bool{
		`{"a":[{"b":"x old\n\"1\" y"}]}`:      true,
		`{"a":"\u006fld\u000a\u00221\u0022"}`: true,
		`{"a":"url/4242@h"}`:                  true,
		`{"a":"`:                              true,
		`{"4242":"x","n":4242}`:               false,
		`{"a":"clean"}`:                       false,
	} {
		got, err := f.s.HoldsChatSecret(f.ctx, th.id, []byte(args))
		require.NoError(t, err)
		assert.Equal(t, want, got, args)
	}
}

// 客户端不能直接下发 oryn_register_secret（明文只经 /chat-secrets 进控制面）。
func TestRegisterSecretManaged(t *testing.T) {
	route, _ := RouteCommand(json.RawMessage(`{"type":"oryn_register_secret","secretId":"x","value":"y"}`))
	assert.Equal(t, RouteManaged, route)
}

// 端到端（真实对话密钥库）：未绑定的线程级密钥由第一条引用它的消息绑定到该线程；别的线程之后提到它不解析；
// 项目密钥先于全局；线程删除前引用持久，下次就绪补注册。
func TestChatSecretsDispatchWithStore(t *testing.T) {
	f := newFixture(t, Config{})
	box, err := secrets.New(make([]byte, 32))
	require.NoError(t, err)
	cs := secrets.NewChatSecrets(f.st, box)
	f.s.SetChatSecrets(cs)
	require.NoError(t, f.st.Q.CreateProject(f.ctx, db.CreateProjectParams{ID: "prj_a", Name: "a", CreatedAt: 1, UpdatedAt: 1}))

	unbound, _, err := cs.Create(f.ctx, secrets.ChatCreate{Value: "pasted-token"})
	require.NoError(t, err)
	_, _, err = cs.Create(f.ctx, secrets.ChatCreate{Value: "global-k", Scope: secrets.ChatScopeGlobal, Name: "k"})
	require.NoError(t, err)
	_, _, err = cs.Create(f.ctx, secrets.ChatCreate{Value: "project-k", Scope: secrets.ChatScopeProject, Name: "k", ProjectID: "prj_a"})
	require.NoError(t, err)

	t1 := f.threadIn(f.orbIn("prj_a"), "prj_a")
	a1 := fakeAgent(16)
	attach(t1, a1, apigen.AgentStatusReady)
	t2 := f.thread(f.orb("ready"), StateIdle)
	a2 := fakeAgent(16)
	attach(t2, a2, apigen.AgentStatusReady)

	require.NoError(t, f.s.Command(f.ctx, t1.id, json.RawMessage(`{"type":"prompt","message":"@s:`+unbound.ID+` and @s:k"}`), noReply))
	frames := sent(a1)
	require.Len(t, frames, 3)
	assert.Equal(t, registerFrame{Type: "oryn_register_secret", SecretID: unbound.ID, Value: "pasted-token", Ephemeral: true}, decodeRegister(t, frames[0]))
	assert.Equal(t, registerFrame{Type: "oryn_register_secret", SecretID: "k", Value: "project-k"}, decodeRegister(t, frames[1]))
	assert.Contains(t, frames[2], `"prompt"`)

	// 别的线程：线程级的已属于 t1，不解析；k 没有项目 → 全局
	require.NoError(t, f.s.Command(f.ctx, t2.id, json.RawMessage(`{"type":"prompt","message":"@s:`+unbound.ID+` and @s:k"}`), noReply))
	frames = sent(a2)
	require.Len(t, frames, 2)
	assert.Equal(t, registerFrame{Type: "oryn_register_secret", SecretID: "k", Value: "global-k"}, decodeRegister(t, frames[0]))
	for _, fr := range frames {
		assert.NotContains(t, fr, "pasted-token")
	}

	// t1 的 agent 重启后就绪：补注册全部引用
	a3 := fakeAgent(16)
	attach(t1, a3, apigen.AgentStatusReady)
	t1.mu.Lock()
	f.s.onReadyLocked(f.ctx, t1)
	t1.mu.Unlock()
	var regs []string
	for _, fr := range sent(a3) {
		if strings.Contains(fr, `"oryn_register_secret"`) {
			regs = append(regs, decodeRegister(t, fr).SecretID)
		}
	}
	assert.ElementsMatch(t, []string{unbound.ID, "k"}, regs)
}

// /goal、/guided-goal 和 /loop 的正文同样先注册其中的 @s:<id>。
func TestChatSecretsRegisteredBeforeGoalAndLoop(t *testing.T) {
	f := newFixture(t, Config{})
	fake := &fakeChatSecrets{vals: []secrets.ChatValue{{ID: "k", Value: "v"}}}
	f.s.SetChatSecrets(fake)
	th := f.thread(f.orb("ready"), StateIdle)
	a := fakeAgent(16)
	attach(th, a, apigen.AgentStatusReady)
	for typ, frame := range map[string]string{
		"set_goal":      `{"type":"set_goal","objective":"deploy with @s:k"}`,
		"guided_goal":   `{"type":"guided_goal","initial":"deploy with @s:k"}`,
		"set_loop_mode": `{"type":"set_loop_mode","enabled":true,"args":"5m use @s:k"}`,
	} {
		fake.calls = nil
		require.NoError(t, f.s.Command(f.ctx, th.id, json.RawMessage(frame), noReply))
		frames := sent(a)
		require.Len(t, frames, 2, typ)
		assert.Equal(t, registerFrame{Type: "oryn_register_secret", SecretID: "k", Value: "v"}, decodeRegister(t, frames[0]), typ)
		got, _, _ := frameHeader(json.RawMessage(frames[1]))
		assert.Equal(t, typ, got)
		assert.Equal(t, [][]string{{"k"}}, fake.calls, typ)
	}
	// 其它字段里的 @s: 不算（set_goal 的 action 等不交给 Core 当输入）
	fake.calls = nil
	th.mu.Lock()
	f.s.dispatchLocked(th, []byte(`{"type":"set_goal","action":"pause","note":"@s:k"}`))
	th.mu.Unlock()
	assert.Len(t, sent(a), 1)
	assert.Empty(t, fake.calls)
}

// 新线程的首轮输入也要先注册密钥。注册失败时不能静默挂起，必须通知客户端恢复草稿，且重启不再重试。
func TestStartModeSecretFailure(t *testing.T) {
	for _, mode := range []string{StartModePrecise, StartModeGuidedGoal} {
		t.Run(mode, func(t *testing.T) { checkStartModeSecretFailure(t, mode) })
	}
}

func checkStartModeSecretFailure(t *testing.T, mode string) {
	t.Helper()
	f := newFixture(t, Config{})
	k := &termSink{}
	f.s.SetSink(k)
	f.s.SetChatSecrets(&fakeChatSecrets{err: errors.New("db down")})
	out, err := f.s.Create(f.ctx, CreateParams{StartMode: mode, Prompt: "use @s:k"})
	require.NoError(t, err)
	th, err := f.s.get(f.ctx, out.ID)
	require.NoError(t, err)
	a := fakeAgent(16)
	attach(th, a, apigen.AgentStatusReady)
	th.mu.Lock()
	f.s.onReadyLocked(f.ctx, th)
	th.mu.Unlock()
	frames := withoutGetState(afterMark(t, sent(a)))
	if mode == StartModePrecise {
		require.Len(t, frames, 1)
		f.respond(th, frames[0], true, `{"enabled":true}`)
		frames = withoutGetState(sent(a))
	}
	assert.Empty(t, frames)
	_, notices, _, _ := k.snapshot()
	assert.Contains(t, strings.Join(notices, "\n"), `"start_mode_refused"`)
	row, err := f.st.Q.GetThread(f.ctx, th.id)
	require.NoError(t, err)
	assert.Empty(t, row.StartupFrames)
}

// 注册帧没写全（流满）或解析失败时，依赖它的消息不写出，客户端收到失败应答（按 agent stream busy 路径，草稿放回）。
func TestChatSecretsRegistrationFailureFailsMessage(t *testing.T) {
	for name, tc := range map[string]struct {
		cap  int
		err  error
		want string
	}{
		"流满":   {cap: 1, want: agentStreamBusy},
		"解析失败": {cap: 16, err: errors.New("db down"), want: "chat secret registration failed"},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t, Config{})
			f.s.SetChatSecrets(&fakeChatSecrets{err: tc.err, vals: []secrets.ChatValue{{ID: "a", Value: "1"}, {ID: "b", Value: "2"}}})
			th := f.thread(f.orb("ready"), StateIdle)
			a := fakeAgent(tc.cap)
			attach(th, a, apigen.AgentStatusReady)
			var replies []string
			reply := func(r json.RawMessage) { replies = append(replies, string(r)) }
			require.NoError(t, f.s.Command(f.ctx, th.id, json.RawMessage(`{"type":"prompt","message":"@s:a @s:b"}`), reply))
			for _, fr := range sent(a) {
				assert.NotContains(t, fr, `"prompt"`, "消息不写出")
			}
			require.Len(t, replies, 1)
			var r struct {
				Success bool
				Error   string
			}
			require.NoError(t, json.Unmarshal([]byte(replies[0]), &r))
			assert.False(t, r.Success)
			assert.Equal(t, tc.want, r.Error)
			th.mu.Lock()
			assert.False(t, th.live.working, "没写出的消息不开回合")
			th.mu.Unlock()
		})
	}
}

// 不可信 orb 上的线程（orbs.untrusted）：只注册在本线程粘贴的线程级密钥；命名的、未绑定的不解析也不绑定。
func TestChatSecretsUntrustedOrb(t *testing.T) {
	f := newFixture(t, Config{})
	box, err := secrets.New(make([]byte, 32))
	require.NoError(t, err)
	cs := secrets.NewChatSecrets(f.st, box)
	f.s.SetChatSecrets(cs)
	orb := f.orb("ready")
	_, err = f.st.DB.ExecContext(f.ctx, `UPDATE orbs SET untrusted = 1 WHERE id = ?`, orb)
	require.NoError(t, err)
	th := f.thread(orb, StateIdle)
	a := fakeAgent(16)
	attach(th, a, apigen.AgentStatusReady)

	pasted, _, err := cs.Create(f.ctx, secrets.ChatCreate{Value: "pasted", ThreadID: th.id})
	require.NoError(t, err)
	unbound, _, err := cs.Create(f.ctx, secrets.ChatCreate{Value: "unbound"})
	require.NoError(t, err)
	_, _, err = cs.Create(f.ctx, secrets.ChatCreate{Value: "owner-global", Scope: secrets.ChatScopeGlobal, Name: "g"})
	require.NoError(t, err)

	msg := `{"type":"prompt","message":"@s:` + pasted.ID + ` @s:` + unbound.ID + ` @s:g"}`
	require.NoError(t, f.s.Command(f.ctx, th.id, json.RawMessage(msg), noReply))
	frames := sent(a)
	require.Len(t, frames, 2)
	assert.Equal(t, registerFrame{Type: "oryn_register_secret", SecretID: pasted.ID, Value: "pasted", Ephemeral: true}, decodeRegister(t, frames[0]))
	assert.Contains(t, frames[1], `"prompt"`)
	var n int
	require.NoError(t, f.st.DB.QueryRowContext(f.ctx, `SELECT COUNT(*) FROM chat_secrets WHERE id = ? AND thread_id IS NULL`, unbound.ID).Scan(&n))
	assert.Equal(t, 1, n, "未绑定的不绑定到不可信线程")
}

// 删除对话密钥：agent 在线的线程立即收到 oryn_unregister_secret（回落到别的行的随后注册新值）；流不在的记下，
// 下次就绪时先注销再补注册；没加载的线程跳过。
func TestRevokeChatSecret(t *testing.T) {
	f := newFixture(t, Config{})
	box, err := secrets.New(make([]byte, 32))
	require.NoError(t, err)
	cs := secrets.NewChatSecrets(f.st, box)
	f.s.SetChatSecrets(cs)
	require.NoError(t, f.st.Q.CreateProject(f.ctx, db.CreateProjectParams{ID: "prj_a", Name: "a", CreatedAt: 1, UpdatedAt: 1}))
	_, _, err = cs.Create(f.ctx, secrets.ChatCreate{Value: "global-k", Scope: secrets.ChatScopeGlobal, Name: "k"})
	require.NoError(t, err)
	_, _, err = cs.Create(f.ctx, secrets.ChatCreate{Value: "project-k", Scope: secrets.ChatScopeProject, Name: "k", ProjectID: "prj_a"})
	require.NoError(t, err)

	online := f.threadIn(f.orbIn("prj_a"), "prj_a")
	a1 := fakeAgent(16)
	attach(online, a1, apigen.AgentStatusReady)
	offline := f.threadIn(f.orbIn("prj_a"), "prj_a")
	a2 := fakeAgent(16)
	attach(offline, a2, apigen.AgentStatusReady)
	for _, th := range []*thread{online, offline} {
		require.NoError(t, f.s.Command(f.ctx, th.id, json.RawMessage(`{"type":"prompt","message":"@s:k"}`), noReply))
	}
	_, _ = sent(a1), sent(a2)
	offline.mu.Lock()
	offline.agent = nil // 流暂时断开
	offline.mu.Unlock()

	// 删项目 k：两个线程都回落到全局 k
	ok, revoked, err := cs.Delete(f.ctx, secrets.ChatScopeProject, "prj_a", "k")
	require.NoError(t, err)
	require.True(t, ok)
	f.s.RevokeChatSecret("k", revoked)
	frames := sent(a1)
	require.Len(t, frames, 2)
	assert.JSONEq(t, `{"type":"oryn_unregister_secret","secretId":"k"}`, frames[0])
	assert.Equal(t, registerFrame{Type: "oryn_register_secret", SecretID: "k", Value: "global-k"}, decodeRegister(t, frames[1]))

	// 断开的线程：就绪时先注销、再补注册
	a3 := fakeAgent(16)
	attach(offline, a3, apigen.AgentStatusReady)
	offline.mu.Lock()
	f.s.onReadyLocked(f.ctx, offline)
	assert.Empty(t, offline.chatUnregister)
	offline.mu.Unlock()
	frames = sent(a3)
	require.GreaterOrEqual(t, len(frames), 2)
	assert.JSONEq(t, `{"type":"oryn_unregister_secret","secretId":"k"}`, frames[0])
	assert.Equal(t, registerFrame{Type: "oryn_register_secret", SecretID: "k", Value: "global-k"}, decodeRegister(t, frames[1]))

	// 删全局 k：没有回落，只注销；之后的就绪不再注册它
	_, revoked, err = cs.Delete(f.ctx, secrets.ChatScopeGlobal, "", "k")
	require.NoError(t, err)
	f.s.RevokeChatSecret("k", revoked)
	frames = sent(a1)
	require.Len(t, frames, 1)
	assert.JSONEq(t, `{"type":"oryn_unregister_secret","secretId":"k"}`, frames[0])
	online.mu.Lock()
	f.s.onReadyLocked(f.ctx, online)
	online.mu.Unlock()
	for _, fr := range sent(a1) {
		assert.NotContains(t, fr, "oryn_register_secret")
	}

	// 没加载的线程跳过
	f.s.RevokeChatSecret("k", []secrets.ChatRevoked{{ThreadID: "T-not-loaded"}})
}

// 注销帧已排进旧流、但流结束时确定没写出：记回待发注销，不当成过期命令丢掉。新流就绪时先注销再补注册；
// 新流已先就绪（重连先于旧流收尾）时立即注销，并重新注册回落值，覆盖就绪补注册可能已写出的旧值之后的状态。
func TestRevokeChatSecretUnwrittenRequeued(t *testing.T) {
	f := newFixture(t, Config{})
	fake := &fakeChatSecrets{vals: []secrets.ChatValue{{ID: "k", Value: "global-k"}}}
	f.s.SetChatSecrets(fake)
	th := f.thread(f.orb("ready"), StateIdle)
	unwritten := [][]byte{
		[]byte(`{"type":"oryn_unregister_secret","secretId":"k"}`),
		[]byte(`{"type":"oryn_register_secret","secretId":"k","value":"global-k"}`),
	}

	// 流不在：记下，等就绪
	th.mu.Lock()
	th.agent = nil
	th.chatUnregister = []string{"other"}
	f.s.requeueUnwrittenLocked(th, slices.Clone(unwritten))
	assert.Equal(t, []string{"k", "other"}, th.chatUnregister)
	assert.Empty(t, th.queue, "注册 / 注销帧不进命令队列")
	th.mu.Unlock()

	a := fakeAgent(16)
	attach(th, a, apigen.AgentStatusReady)
	th.mu.Lock()
	f.s.onReadyLocked(f.ctx, th)
	assert.Empty(t, th.chatUnregister)
	th.mu.Unlock()
	frames := sent(a)
	require.GreaterOrEqual(t, len(frames), 3)
	assert.JSONEq(t, `{"type":"oryn_unregister_secret","secretId":"k"}`, frames[0])
	assert.JSONEq(t, `{"type":"oryn_unregister_secret","secretId":"other"}`, frames[1])
	assert.Equal(t, registerFrame{Type: "oryn_register_secret", SecretID: "k", Value: "global-k"}, decodeRegister(t, frames[2]))

	// 新流已就绪：立即注销，随后重新注册
	th.mu.Lock()
	f.s.requeueUnwrittenLocked(th, slices.Clone(unwritten))
	assert.Empty(t, th.chatUnregister)
	th.mu.Unlock()
	frames = sent(a)
	require.Len(t, frames, 2)
	assert.JSONEq(t, `{"type":"oryn_unregister_secret","secretId":"k"}`, frames[0])
	assert.Equal(t, registerFrame{Type: "oryn_register_secret", SecretID: "k", Value: "global-k"}, decodeRegister(t, frames[1]))
}

// 客户端不能直接下发 oryn_unregister_secret。
func TestUnregisterSecretManaged(t *testing.T) {
	route, _ := RouteCommand(json.RawMessage(`{"type":"oryn_unregister_secret","secretId":"x"}`))
	assert.Equal(t, RouteManaged, route)
}

// RegisterSecrets（宿主工具交出凭据之前）：逐个下发 oryn_register_secret 并等到应答才注册下一个、才返回；失败应答回错误、
// 不再注册后面的；没有在跑的 agent 与工作线程直接报错（调用方据此不交出原值）。
func TestRegisterSecrets(t *testing.T) {
	f := newFixture(t, Config{})
	f.s.SetCoordinator(newFakeCoord())
	th := f.coordThread(f.orb("ready"), KindAssistant, StateIdle)
	a := fakeAgent(16)
	attach(th, a, apigen.AgentStatusReady)
	vals := []secrets.ChatValue{{ID: "w-number", Value: "4111111111111111", Ephemeral: true}, {ID: "w-cvc", Value: "123", Ephemeral: true}}
	answer := func(frame map[string]any, success bool) {
		t.Helper()
		id, _ := frame["id"].(string)
		require.NotEmpty(t, id, "要等应答的注册帧带 id")
		resp := fmt.Sprintf(`{"type":"response","id":%q,"command":"oryn_register_secret","success":%t,"error":"nope"}`, id, success)
		env, err := omprpc.ParseEnvelope([]byte(resp))
		require.NoError(t, err)
		f.s.onResponse(f.ctx, th, env, json.RawMessage(resp))
	}
	pending := func(done chan error) {
		t.Helper()
		select {
		case <-done:
			t.Fatal("应答之前就返回了")
		case <-time.After(20 * time.Millisecond):
		}
	}

	done := make(chan error, 1)
	go func() { done <- f.s.RegisterSecrets(f.ctx, th.id, vals) }()
	first := recvJSON(t, a)
	assert.Equal(t, map[string]any{"type": "oryn_register_secret", "id": first["id"], "secretId": "w-number", "value": "4111111111111111", "ephemeral": true}, first)
	pending(done)
	assert.Empty(t, sent(a), "第一个应答之前不发第二个")
	answer(first, true)
	second := recvJSON(t, a)
	assert.Equal(t, "w-cvc", second["secretId"])
	pending(done)
	answer(second, true)
	require.NoError(t, <-done)

	go func() { done <- f.s.RegisterSecrets(f.ctx, th.id, vals) }()
	answer(recvJSON(t, a), false)
	err := <-done
	require.Error(t, err)
	assert.Contains(t, err.Error(), "nope")
	assert.Empty(t, sent(a), "失败后不再注册")

	idle := f.coordThread(f.orb("ready"), KindAssistant, StateIdle)
	assert.Error(t, f.s.RegisterSecrets(f.ctx, idle.id, vals), "没有在跑的 agent")
	w := f.thread(f.orb("ready"), StateIdle)
	assert.Error(t, f.s.RegisterSecrets(f.ctx, w.id, vals), "工作线程")
}
