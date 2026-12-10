package threads

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"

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
}

func (f *fakeChatSecrets) ThreadSecrets(_ context.Context, _ string, mentions []string) ([]secrets.ChatValue, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.calls = append(f.calls, mentions)
	return f.vals, nil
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

	require.NoError(t, f.s.Command(f.ctx, th.id, json.RawMessage(`{"type":"prompt","message":"plain text, mail a@s:x"}`), noReply))
	require.NoError(t, f.s.Command(f.ctx, th.id, json.RawMessage(`{"type":"get_state"}`), noReply))
	assert.Empty(t, fake.calls, "没有 @s:<id> 的帧不读库")
	_ = sent(a)

	for _, typ := range []string{"prompt", "steer", "follow_up", "abort_and_prompt"} {
		fake.calls = nil
		msg := `{"type":"` + typ + `","message":"use @s:e-abc123 and (@s:github-token) twice @s:e-abc123"}`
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
