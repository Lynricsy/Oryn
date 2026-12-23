package orbdrt

import (
	"encoding/json"
	"sync/atomic"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/omprpc"
)

// 会话中途换过模型与思考级别的线程，omp 崩溃自重启后仍用换过的那个：agent.start 的 initFrames 里还是启动时的旧模型，
// 原样重发会把会话切回去，自动续跑就用错了模型。
func TestAgentCrashRestartKeepsSelectedModel(t *testing.T) {
	cp := newFakeCP(t)
	startRuntime(t, cp, nil)
	frames := initFrames(thread1)
	frames[0]["provider"], frames[0]["modelId"], frames[0]["thinkingLevel"] = "anthropic", "claude-opus-5-6", "high"
	var res apigen.LinkCtlAgentStartResult
	require.NoError(t, cp.call(t, "agent.start", apigen.LinkCtlAgentStartParams{
		ThreadID: thread1, SessionDir: "~/.oryn/threads/" + thread1, InitFrames: frames,
	}, &res))

	state := func(from int) (omprpc.ModelState, int) {
		t.Helper()
		st := waitAgentStream(t, cp)
		n, _ := cp.waitNotif(t, from, "agent.status", statusIs(thread1, "ready"))
		fr := readFrames(st)
		if from == 0 {
			sendCmd(t, st, `{"id":"m1","type":"oryn_select_model","provider":"openai","modelId":"gpt-6.3-astra"}`)
			fr.until(t, "response")
			sendCmd(t, st, `{"id":"m2","type":"set_thinking_level","level":"low"}`)
			fr.until(t, "response")
		}
		sendCmd(t, st, `{"id":"g1","type":"get_state"}`)
		got := fr.until(t, "response")
		var r struct {
			Command string          `json:"command"`
			Data    json.RawMessage `json:"data"`
		}
		require.NoError(t, json.Unmarshal(got[len(got)-1], &r))
		require.Equal(t, "get_state", r.Command)
		m, ok := omprpc.ParseModelState(r.Data)
		require.True(t, ok)
		return m, n
	}

	before, n := state(0)
	require.Equal(t, "gpt-6.3-astra", before.ModelID)
	require.NoError(t, killProcess(res.Pid))
	n, _ = cp.waitNotif(t, n, "agent.status", statusIs(thread1, "exited"))

	after, _ := state(n)
	assert.Equal(t, "openai", after.Provider)
	assert.Equal(t, "gpt-6.3-astra", after.ModelID)
	require.NotNil(t, after.Thinking)
	assert.Equal(t, "low", *after.Thinking)
}

// 重启沿用的是常驻模型：计划模式的临时模型、失败的应答、还没有模型的会话都不改变它；「自动」档位按配置值保留。
func TestRestartModelObserved(t *testing.T) {
	const open = `{"type":"open_session","sessionDir":"/s","provider":"anthropic","modelId":"old","thinkingLevel":"high"}`
	reply := func(success, data string) string {
		return `{"type":"response","command":"get_state","success":` + success + `,"data":` + data + `}`
	}
	picked := reply("true", `{"model":{"provider":"openai","id":"new"},"thinkingLevel":"medium","configuredThinkingLevel":"auto"}`)
	const want = `{"type":"open_session","sessionDir":"/s","provider":"openai","modelId":"new","thinkingLevel":"auto"}`
	for name, c := range map[string]struct {
		replies []string
		want    string
	}{
		"没有报过":    {nil, open},
		"换过模型":    {[]string{picked}, want},
		"之后进计划模式": {[]string{picked, reply("true", `{"model":{"provider":"openai","id":"plan"},"thinkingLevel":"max","planModeEnabled":true}`)}, want},
		"之后查询失败":  {[]string{picked, reply("false", `{"model":{"provider":"openai","id":"bad"}}`)}, want},
		"会话没有模型":  {[]string{reply("true", `{"thinkingLevel":"low"}`)}, open},
		"没有思考级别":  {[]string{reply("true", `{"model":{"provider":"openai","id":"new"}}`)}, `{"type":"open_session","sessionDir":"/s","provider":"openai","modelId":"new"}`},
	} {
		t.Run(name, func(t *testing.T) {
			var model atomic.Pointer[omprpc.ModelState]
			p := &proc{model: &model}
			for _, r := range c.replies {
				env, err := omprpc.ParseEnvelope([]byte(r))
				require.NoError(t, err)
				p.observeModel(&env)
			}
			assert.JSONEq(t, c.want, string(withModel([]byte(open), model.Load())))
			const other = `{"type":"set_ask_dialog","enabled":true}`
			assert.Equal(t, other, string(withModel([]byte(other), model.Load())), "其它初始化帧原样发送")
		})
	}
}
