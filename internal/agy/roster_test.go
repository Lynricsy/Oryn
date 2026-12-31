package agy

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"os"
	"slices"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/agy/acp"
	"github.com/Lynricsy/Oryn/internal/agy/agyapi"
	"github.com/Lynricsy/Oryn/internal/agy/conv"
)

// agentModel 是 modelAgent 里一个模型的表现。
type agentModel struct {
	levels []string // 空 = 选中它时没有 thought_level
	def    string   // 选中后的当前档位；空 = 沿用上一个模型的
	size   int      // 随 set_config_option 报的窗口；0 = 不报
	late   int      // 应答之后才报的窗口
	fail   bool     // 选不中
}

// modelAgent 是只会 session/set_config_option 的 agent：档位随选中的模型变。
type modelAgent struct {
	values  []string
	models  map[string]agentModel
	current string
	level   string
	sets    []string // 依次选中过的模型
}

func (a *modelAgent) options() []map[string]any {
	out := []map[string]any{{"id": "model", "type": "select", "currentValue": a.current, "options": optionList(a.values)}}
	if m := a.models[a.current]; len(m.levels) > 0 {
		out = append(out, map[string]any{"id": "thought_level", "type": "select", "currentValue": a.level, "options": optionList(m.levels)})
	}
	return out
}

func optionList(values []string) []map[string]any {
	out := make([]map[string]any, len(values))
	for i, v := range values {
		out[i] = map[string]any{"value": v}
	}
	return out
}

func (a *modelAgent) serve(r io.Reader, w io.Writer) {
	usage := func(size int) {
		if size > 0 {
			_, _ = fmt.Fprintf(w, `{"jsonrpc":"2.0","method":"session/update","params":{"sessionId":"s","update":{"sessionUpdate":"usage_update","used":0,"size":%d}}}`+"\n", size)
		}
	}
	sc := bufio.NewScanner(r)
	for sc.Scan() {
		var f struct {
			ID     json.RawMessage
			Params struct{ Value string }
		}
		if json.Unmarshal(sc.Bytes(), &f) != nil {
			return
		}
		value := f.Params.Value
		a.sets = append(a.sets, value)
		m := a.models[value]
		if m.fail {
			_, _ = fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%s,"error":{"code":-32602,"message":"no such model"}}`+"\n", f.ID)
			continue
		}
		a.current = value
		if m.def != "" {
			a.level = m.def
		}
		usage(m.size)
		raw, _ := json.Marshal(a.options())
		_, _ = fmt.Fprintf(w, `{"jsonrpc":"2.0","id":%s,"result":{"configOptions":%s}}`+"\n", f.ID, raw)
		usage(m.late)
	}
}

// inspectAgent 让引擎逐个查看 a 的模型。
func inspectAgent(t *testing.T, a *modelAgent) sighting {
	t.Helper()
	e := &engine{windows: map[string]chan int{}, log: slog.New(slog.DiscardHandler)}
	agentR, connW := io.Pipe()
	connR, agentW := io.Pipe()
	raw, err := json.Marshal(a.options())
	require.NoError(t, err)
	var opts []acp.ConfigOption
	require.NoError(t, json.Unmarshal(raw, &opts))
	done := make(chan struct{})
	go func() {
		defer close(done)
		a.serve(agentR, agentW)
	}()
	c := acp.NewConn(connR, connW, e)
	v := e.inspect(context.Background(), c, "s", opts)
	_ = c.Close()
	<-done
	require.Empty(t, e.windows)
	return v
}

func byID(models []agyapi.Model) map[string]agyapi.Model {
	out := map[string]agyapi.Model{}
	for _, m := range models {
		out[m.ID] = m
	}
	return out
}

func TestInspectReadsEachModel(t *testing.T) {
	t.Parallel()
	a := &modelAgent{
		values:  []string{"gemini-4-carbon", "gemini-helium", "gemini-4-neon", "gemini-5-xenon", "claude-opus-5-5", "gemini-4-argon-disabled"},
		current: "gemini-4-carbon", level: "medium",
		models: map[string]agentModel{
			"gemini-4-carbon": {levels: []string{"low", "medium", "high"}, size: 512_000},
			"gemini-helium":   {levels: []string{"minimal", "low", "medium", "high", "xhigh"}, def: "low", size: 512_000},
			"gemini-4-neon":   {levels: []string{"low", "medium", "high", "xhigh"}, size: 256_000}, // 沿用 helium 的 low
			"gemini-5-xenon":  {size: 300_000},
			"claude-opus-5-5": {fail: true},
		},
	}
	v := inspectAgent(t, a)
	require.Equal(t, []string{"gemini-helium", "gemini-4-neon", "gemini-5-xenon", "claude-opus-5-5", "gemini-4-carbon"}, a.sets, "停用的不碰，最后换回原来的模型")

	got := byID(v.roster(nil, nil))
	require.Len(t, got, 5)
	require.Equal(t, []string{"low", "medium", "high"}, got["gemini-4-carbon"].Efforts)
	require.Equal(t, "medium", got["gemini-4-carbon"].DefaultEffort, "以会话刚建好时的读数为准")
	require.Equal(t, conv.DeclaredContextWindow, got["gemini-4-carbon"].ContextWindow)
	require.Equal(t, []string{"minimal", "low", "medium", "high", "xhigh"}, got["gemini-helium"].Efforts)
	require.Equal(t, "low", got["gemini-helium"].DefaultEffort)
	require.Equal(t, "high", got["gemini-4-neon"].DefaultEffort, "沿用来的档位不当作默认")
	require.Equal(t, 256_000, got["gemini-4-neon"].ContextWindow)
	require.Empty(t, got["gemini-5-xenon"].Efforts, "没有 thought_level 的模型不套别人的档位")
	require.Equal(t, 300_000, got["gemini-5-xenon"].ContextWindow)
	require.Equal(t, conv.ModelMeta("claude-opus-5-5", nil), got["claude-opus-5-5"], "选不中的照表")
}

// 窗口通知迟到时宁可不要，也不算到下一个模型头上；这版 agy 完全不报档位时照表。
func TestInspectLateWindowsAndNoLevels(t *testing.T) {
	t.Parallel()
	a := &modelAgent{
		values: []string{"gemini-4-carbon", "gemini-5-xenon", "gemini-5-argon"}, current: "gemini-4-carbon",
		models: map[string]agentModel{"gemini-5-argon": {size: 300_000}},
	}
	got := byID(inspectAgent(t, a).roster(nil, nil))
	require.Equal(t, conv.FallbackContextWindow, got["gemini-5-xenon"].ContextWindow)
	require.Equal(t, conv.FallbackContextWindow, got["gemini-5-argon"].ContextWindow, "一次没等到之后不再收")
	require.Equal(t, []string{"low", "medium", "high"}, got["gemini-4-carbon"].Efforts)

	// 应答之后马上到的照收
	a = &modelAgent{values: []string{"gemini-5-xenon"}, current: "gemini-5-xenon", models: map[string]agentModel{"gemini-5-xenon": {late: 300_000}}}
	require.Equal(t, 300_000, inspectAgent(t, a).roster(nil, nil)[0].ContextWindow)
}

func TestRosterMediaNeedsHandshake(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		caps acp.PromptCapabilities
		want []string
	}{
		"旧版只有内嵌资源": {acp.PromptCapabilities{Image: true, EmbeddedContext: true}, []string{"text", "image"}},
		"只有音频":     {acp.PromptCapabilities{Image: true, Audio: true}, []string{"text", "image", "audio"}},
		"音频与内嵌资源":  {acp.PromptCapabilities{Image: true, Audio: true, EmbeddedContext: true}, []string{"text", "image", "audio", "video"}},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			v := sighting{values: []string{"gemini-helium", "claude-opus-5-5"}, caps: acp.AgentCapabilities{PromptCapabilities: tc.caps}}
			// 库里旧名单声明过的不算数：agy 可能降级了
			prev := []agyapi.Model{{ID: "gemini-helium", Input: []string{"text", "image", "audio", "video"}}}
			got := v.roster(nil, prev)
			require.Equal(t, tc.want, got[0].Input)
			require.Equal(t, []string{"text", "image"}, got[1].Input)
		})
	}
}

func TestRosterFillsWhatWasNotSeen(t *testing.T) {
	t.Parallel()
	values := []string{"gemini-4-carbon", "gemini-4-hydrogen", "gemini-5-xenon"}
	lmh := []string{"low", "medium", "high"}
	// 旧版本把当前模型的档位套给了所有模型
	prev := []agyapi.Model{
		{ID: "gemini-4-hydrogen", Efforts: lmh, DefaultEffort: "medium", ContextWindow: 440_000},
		{ID: "gemini-5-xenon", Efforts: lmh, DefaultEffort: "high", ContextWindow: 300_000},
		{ID: "gone", Efforts: lmh},
	}
	found := map[string]conv.Discovered{"gemini-4-carbon": {Levels: []string{"low", "high"}, LevelsKnown: true, Default: "low"}}

	got := byID(sighting{values: values, found: found}.roster(nil, prev))
	require.Len(t, got, 3)
	require.Equal(t, []string{"low", "high"}, got["gemini-4-carbon"].Efforts)
	require.Equal(t, lmh, got["gemini-4-hydrogen"].Efforts, "只看过当前模型时其余不动，免得来回变")

	got = byID(sighting{values: values, found: found, full: true}.roster(nil, prev))
	require.Equal(t, []string{"low", "medium", "high", "xhigh"}, got["gemini-4-hydrogen"].Efforts, "逐个看过之后旧值让位给表")
	require.Equal(t, "high", got["gemini-5-xenon"].DefaultEffort, "表外的模型没看成时留着旧值")
	require.Equal(t, 300_000, got["gemini-5-xenon"].ContextWindow)

	learned := map[string]conv.Discovered{"gemini-4-hydrogen": {Levels: []string{"high", "xhigh"}, LevelsKnown: true, Default: "xhigh"}}
	got = byID(sighting{values: values, found: found, full: true}.roster(learned, prev))
	require.Equal(t, "xhigh", got["gemini-4-hydrogen"].DefaultEffort, "本进程看到过的优先于表")
	require.Equal(t, []string{"low", "high"}, found["gemini-4-carbon"].Levels)
	require.Len(t, found, 1, "合并不改动入参")
}

const twoModels = `{"models":[{"value":"gemini-4-carbon"},{"value":"gemini-helium"}]}`

func rosterIDs(s *Service) []string {
	var ids []string
	for _, m := range s.roster() {
		ids = append(ids, m.ID)
	}
	return ids
}

// 点刷新会重新发现名单（父进程没在跑也行）；登出之后不再发现，也不会把名单写回来。
func TestRefreshRediscoversRoster(t *testing.T) {
	t.Parallel()
	e := newEnv(t, "")
	ctx := context.Background()
	require.NotContains(t, rosterIDs(e.svc), "gemini-helium")
	require.NoError(t, os.WriteFile(e.script, []byte(twoModels), 0o600))
	e.eng().restart()
	st, err := e.svc.RefreshQuota(ctx)
	require.NoError(t, err)
	require.Equal(t, "gemini-helium", st.Models[len(st.Models)-1].ID)

	_, err = e.svc.SignOut(ctx)
	require.NoError(t, err)
	news := len(e.frames("session/new"))
	st, err = e.svc.RefreshQuota(ctx)
	require.NoError(t, err)
	require.Empty(t, st.Models)
	require.Len(t, e.frames("session/new"), news)
}

// 父进程换了之后，名单在第一个请求答完后于后台更新一次；之后的请求不再探测。
func TestDiscoverOncePerProcess(t *testing.T) {
	t.Parallel()
	e := newEnv(t, "")
	require.NoError(t, os.WriteFile(e.script, []byte(twoModels), 0o600))
	e.eng().restart()
	idle := func() bool {
		g := e.eng()
		g.mu.Lock()
		defer g.mu.Unlock()
		return !g.discoverDue && g.discovery == nil
	}
	require.Equal(t, 200, e.chat(chatReq(sysMsg(), userMsg("one"))).status)
	eventually(t, func() bool { return idle() && slices.Contains(rosterIDs(e.svc), "gemini-helium") }, "后台应更新名单")
	news := len(e.frames("session/new"))
	require.Equal(t, 200, e.chatAs("orb-1", "conv-2", chatReq(sysMsg(), userMsg("two"))).status)
	require.True(t, idle())
	require.Len(t, e.frames("session/new"), news+1, "只有请求自己的会话")
}
