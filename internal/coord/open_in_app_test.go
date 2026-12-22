package coord

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/bots"
	"github.com/Lynricsy/Oryn/internal/refs"
	"github.com/Lynricsy/Oryn/internal/threads"
)

func TestOpenInApp(t *testing.T) {
	var sent []string
	e := newEnv(t, true, func(cfg *Config) {
		cfg.OpenInApp = func(ref, id string) bool {
			sent = append(sent, ref+" "+id)
			return true
		}
	})
	main, err := e.c.EnsureMain(e.ctx, "")
	require.NoError(t, err)
	a := e.withArtifacts()
	e.c.SetRefs(refs.New(refs.Config{Store: e.st, Artifacts: a}))
	art := details(t, e.call(main, ToolCreateArtifact, `{"title":"报告","html":"<p>1</p>"}`, true))["id"].(string)
	item := resultMap(t, e.call(main, ToolItemAdd, `{"icon":"nf-fa-spinner","title":"报告"}`, true))
	require.EqualValues(t, 1, item["number"])
	project := e.project("alpha")
	for _, tc := range []struct{ ref, target string }{
		{"oryn://thread/self", "oryn://thread/" + main.ID},
		{"oryn://project/" + project, "oryn://project/" + project},
		{"oryn://artifact/" + art + "?v=1", "oryn://artifact/" + art + "?v=1"},
		{"oryn://item/1", "oryn://item/1"},
	} {
		t.Run(tc.ref, func(t *testing.T) {
			call := threads.HostToolCall{ThreadID: main.ID, Kind: threads.KindAssistant, Name: ToolOpenInApp,
				ToolCallID: tc.ref, Args: raw(map[string]string{"ref": tc.ref}), OwnerTurn: true}
			sent = nil
			id := details(t, e.c.HostToolCall(e.ctx, call))["id"].(string)
			require.NotEmpty(t, id)
			assert.Equal(t, id, details(t, e.c.HostToolCall(e.ctx, call))["id"])
			assert.Equal(t, []string{tc.target + " " + id}, sent, "重放同一调用不能再打扰另一台设备")
		})
	}

	sent = nil
	for _, ref := range []string{"https://example.org", "oryn://secret/key", "oryn://box/foo", "oryn://thread/missing",
		"oryn://project/current", "oryn://item/2", "oryn://artifact/" + art + "?v=2"} {
		errText(t, e.call(main, ToolOpenInApp, `{"ref":"`+ref+`"}`, true), CodeInvalidTarget)
	}
	_, other := e.specialBot("Ops", bots.CreatedByOwner)
	for _, caller := range []string{other.ID, e.assistant().ID} {
		errText(t, e.c.HostToolCall(e.ctx, threads.HostToolCall{ThreadID: caller, Kind: threads.KindAssistant,
			Name: ToolOpenInApp, Args: raw(map[string]string{"ref": "oryn://item/1"})}), "unknown_tool")
	}
	assert.Empty(t, sent, "无权或无效的请求不得投递")
}

// 只有全局助手主 Bot 的主线在工具表里看得到 open_in_app；受限的一段、它的其它对话与专职 Bot 都没有。
func TestOpenInAppOnlyInPrimaryMain(t *testing.T) {
	e := newEnv(t, true)
	main, err := e.c.EnsureMain(e.ctx, "")
	require.NoError(t, err)
	_, other := e.specialBot("Ops", bots.CreatedByOwner)
	tools := func(id string) []string {
		prof, err := e.c.AgentProfile(e.ctx, id)
		require.NoError(t, err)
		return toolNames(prof.Tools)
	}
	assert.Contains(t, tools(main.ID), ToolOpenInApp)
	assert.Contains(t, tools(other.ID), ToolTellOwner, "专职 Bot 的主线仍有主线工具")
	assert.NotContains(t, tools(other.ID), ToolOpenInApp)
	assert.NotContains(t, tools(e.assistant().ID), ToolOpenInApp)
	restricted := restrictProfile(threads.AgentProfile{Tools: ToolDefs(ToolSet{Main: true, Primary: true})}, false)
	assert.NotContains(t, toolNames(restricted.Tools), ToolOpenInApp, "处理外部内容的一段不能替主人换页")
}

func TestOpenInAppNoActiveDevice(t *testing.T) {
	e := newEnv(t, true, func(cfg *Config) { cfg.OpenInApp = func(string, string) bool { return false } })
	main, err := e.c.EnsureMain(e.ctx, "")
	require.NoError(t, err)
	e.c.SetRefs(refs.New(refs.Config{Store: e.st}))
	errText(t, e.call(main, ToolOpenInApp, `{"ref":"oryn://thread/missing"}`, true), CodeInvalidTarget)
	r := e.call(main, ToolOpenInApp, `{"ref":"oryn://thread/self"}`, true)
	errText(t, r, "no_active_device")
	assert.Contains(t, r.Text, "oryn://thread/"+main.ID)
}
