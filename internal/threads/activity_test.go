package threads

import (
	"encoding/json"
	"regexp"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/ids"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

// indexSink 记录 index.patch（IndexUpsert）。
type indexSink struct {
	nopSink
	mu  sync.Mutex
	ups []apigen.Thread
}

func (r *indexSink) IndexUpsert(t apigen.Thread) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.ups = append(r.ups, t)
}

func (r *indexSink) snapshot() []apigen.Thread {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]apigen.Thread(nil), r.ups...)
}

func listActivity(t *testing.T, f *fixture, id string) *string {
	t.Helper()
	all, err := f.s.List(f.ctx, ListFilter{})
	require.NoError(t, err)
	for _, th := range all {
		if th.ID == id {
			return th.Activity
		}
	}
	t.Fatalf("线程 %s 不在列表里", id)
	return nil
}

func TestToolActivity(t *testing.T) {
	long := strings.Repeat("字", 200)
	cases := []struct {
		name, args, intent, want string
	}{
		{"read", `{"path":"a.ts","i":"读 a.ts"}`, "", "读 a.ts"},
		{"read", `{"path":"a.ts"}`, "看\n  入口", "看 入口"},
		{"read", `{"path":"web/src/a.ts"}`, "", "web/src/a.ts"},
		{"grep", `{"pattern":"afterSeq","path":"web"}`, "", "afterSeq · web"},
		{"bash", `{"command":"bun run test\n-- socket"}`, "", "bun run test -- socket"},
		{"web_search", `{"query":"oklch"}`, "", "oklch"},
		{"todo", `{}`, "", "todo"},
		{"x", `not json`, "", "x"},
		{"read", `{"I":"wrong case","path":"a.ts","intent":42}`, "", "a.ts"},
		{"read", `{"i":"old","i":null,"path":"new.ts"}`, "", "new.ts"},
		// 对主人的投递不是在干活
		{"tell_owner", `{"text":"好了"}`, "告诉主人", ""},
		{"render_ui", `{"title":"今天的安排"}`, "", ""},
	}
	for _, c := range cases {
		var args activityArgs
		_ = json.Unmarshal([]byte(c.args), &args)
		assert.Equal(t, c.want, toolActivity(c.name, args, c.intent), "%s %s", c.name, c.args)
	}
	got := toolActivity("read", activityArgs{}, long)
	assert.Equal(t, maxActivityRunes, len([]rune(got)))
	assert.Equal(t, "…", string([]rune(got)[maxActivityRunes-1:]))

	_, activity := decodeAgentFrame("message_update", raw(`{"type":"message_update","assistantMessageEvent":{"type":"toolcall_delta","delta":"{\"i\":\"读"}}`))
	assert.Empty(t, activity, "流式增量里的参数不完整，不取")
	_, activity = decodeAgentFrame("message_update", raw(`{"type":"message_update","assistantMessageEvent":{"type":"toolcall_end","contentIndex":1,"toolCall":{"type":"toolCall","id":"c1","name":"read","arguments":{"path":"s.ts","i":"读 socket.ts"}}}}`))
	assert.Equal(t, "读 socket.ts", activity)
	_, activity = decodeAgentFrame("tool_execution_start", raw(`{"type":"tool_execution_start","toolCallId":"c1","toolName":"bash","args":{"command":"x"},"intent":"跑测试"}`))
	assert.Equal(t, "跑测试", activity)
	_, activity = decodeAgentFrame("message_update", raw(`{"type":"message_update","assistantMessageEvent":{"type":"toolcall_\u0065nd","toolCall":{"name":"read","arguments":{"path":"a.ts"}}}}`))
	assert.Equal(t, "a.ts", activity)
	_, activity = decodeAgentFrame("tool_execution_start", raw(`{"type":"tool_execution_start","toolName":"read","args":42}`))
	assert.Equal(t, "read", activity)
	_, activity = decodeAgentFrame("agent_start", raw(`{"type":"agent_start"}`))
	assert.Empty(t, activity)
}

// working 时记录最近一次工具调用的意图并推送（同值不重复推送），REST 列表同样带出；离开 working 清空。
func TestThreadActivityLifecycle(t *testing.T) {
	f := newFixture(t, Config{})
	sink := &indexSink{}
	f.s.SetSink(sink)
	orb := f.orb("ready")
	th := f.thread(orb, StateIdle)
	attach(th, fakeAgent(8), apigen.AgentStatusReady)
	frame := func(s string) { f.s.onFrame(f.ctx, th, orb, []byte(s)) }

	// idle 时的工具帧不产生活动
	frame(`{"type":"tool_execution_start","toolCallId":"c0","toolName":"read","args":{"path":"x"},"intent":"空闲时"}`)
	assert.Nil(t, listActivity(t, f, th.id))

	frame(`{"type":"agent_start"}`)
	require.Equal(t, StateWorking, th.state)
	n := len(sink.snapshot())

	frame(`{"type":"message_update","assistantMessageEvent":{"type":"toolcall_end","contentIndex":0,"toolCall":{"type":"toolCall","id":"c1","name":"read","arguments":{"path":"s.ts","i":"读 socket.ts 定位重连逻辑"}}}}`)
	ups := sink.snapshot()
	require.Len(t, ups, n+1)
	require.NotNil(t, ups[n].Activity)
	assert.Equal(t, "读 socket.ts 定位重连逻辑", *ups[n].Activity)

	// 同一次调用的 tool_execution_start 给出同一意图：不再推送
	frame(`{"type":"tool_execution_start","toolCallId":"c1","toolName":"read","args":{"path":"s.ts"},"intent":"读 socket.ts 定位重连逻辑"}`)
	assert.Len(t, sink.snapshot(), n+1)
	// 文本增量不影响活动
	frame(`{"type":"message_update","assistantMessageEvent":{"type":"text_delta","contentIndex":0,"delta":"x"}}`)
	assert.Len(t, sink.snapshot(), n+1)

	frame(`{"type":"tool_execution_start","toolCallId":"c2","toolName":"bash","args":{"command":"bun run test"}}`)
	ups = sink.snapshot()
	require.Len(t, ups, n+2)
	assert.Equal(t, "bun run test", *ups[n+1].Activity)
	act := listActivity(t, f, th.id)
	require.NotNil(t, act)
	assert.Equal(t, "bun run test", *act)
	got, err := f.s.Get(f.ctx, th.id)
	require.NoError(t, err)
	require.NotNil(t, got.Activity)

	frame(`{"type":"agent_end"}`)
	require.NotEqual(t, StateWorking, th.state)
	ups = sink.snapshot()
	assert.Nil(t, ups[len(ups)-1].Activity, "离开 working 的 index.patch 不带活动")
	assert.Nil(t, listActivity(t, f, th.id))
}

// 信封无效时整帧丢弃；信封有效时，实时缓冲和活动各自判断自己的字段，互不否决。
func TestOnFrameIndependentDecodeErrors(t *testing.T) {
	f := newFixture(t, Config{})
	th, _, _ := readyThread(f)
	f.frame(th, `{"type":"agent_start"}`)
	start := `{"type":"message_start","messageId":"m1"}`
	f.frame(th, start)
	sink := &termSink{}
	f.s.SetSink(sink)

	f.frame(th, `{"type":"tool_execution_start","id":42,"toolCallId":"invalid","intent":"丢弃"}`)
	delta := `{"type":"message_update","assistantMessageEvent":{"type":"text_delta","delta":"x"}}`
	f.frame(th, delta)
	badEvent := `{"type":"message_update","assistantMessageEvent":{"type":"toolcall_end","toolCall":{"name":42,"intent":"无效"}}}`
	badIntent := `{"type":"tool_execution_start","toolCallId":"c1","toolName":"read","intent":42}`
	f.frame(th, badEvent)
	f.frame(th, badIntent)
	assert.Nil(t, listActivity(t, f, th.id))

	badUpdate := `{"type":"message_update","method":42,"assistantMessageEvent":{"type":"toolcall_end","toolCall":{"name":"read","arguments":{"path":"a.go"}}}}`
	badStart := `{"type":"tool_execution_start","toolCallId":42,"toolName":"read","args":{"path":"b.go"}}`
	f.frame(th, badUpdate)
	assert.Equal(t, "a.go", derefStr(listActivity(t, f, th.id)))
	f.frame(th, badStart)
	assert.Equal(t, "b.go", derefStr(listActivity(t, f, th.id)))
	_, frames, _, _ := sink.snapshot()
	require.Len(t, frames, 5)
	stamped := frames[2] // 开始帧另带收到的时刻，其余原样
	frames[2] = regexp.MustCompile(`,"orynAt":\d+}$`).ReplaceAllString(stamped, "}")
	assert.Equal(t, []string{delta, badEvent, badIntent, badUpdate, badStart}, frames)
	th.mu.Lock()
	defer th.mu.Unlock()
	assert.Equal(t, []json.RawMessage{raw(start), raw(delta), raw(badEvent), raw(stamped)}, th.live.LiveFrames())
}

// Space 与项目同一条规则：工作线程的标题卡图标只填给尚无图标的 Space；协调对话自己的标题不算。
func TestAutoTitleAdoptsSpaceIcon(t *testing.T) {
	f := newFixture(t, Config{})
	orb := f.orb("ready")
	mkThread := func(kind string, space *string) *thread {
		id := ids.Thread()
		require.NoError(t, f.st.Q.CreateThread(f.ctx, db.CreateThreadParams{Kind: kind, ID: id, SpaceID: space, OrbID: &orb, TitleSource: "auto", State: StateIdle, SessionDir: sessionDirOf(id), CreatedAt: 1, UpdatedAt: 1}))
		th, err := f.s.get(f.ctx, id)
		require.NoError(t, err)
		return th
	}
	mkSpace := func(icon *string) (string, *thread) {
		id := ids.New("spc")
		chat := mkThread(KindSpace, &id)
		require.NoError(t, f.st.Q.CreateSpace(f.ctx, db.CreateSpaceParams{ID: id, Name: id, Icon: icon, ThreadID: chat.id, CreatedAt: 1, UpdatedAt: 1}))
		return id, chat
	}
	title := func(th *thread, s string) {
		b, _ := json.Marshal(map[string]any{"type": "session_info_update", "title": s})
		f.s.onFrame(f.ctx, th, orb, b)
	}
	icon := func(space string) *string {
		sp, err := f.st.Q.GetSpace(f.ctx, space)
		require.NoError(t, err)
		return sp.Icon
	}

	empty, chat := mkSpace(nil)
	title(chat, "🗂 PLAN: 协调对话")
	assert.Nil(t, icon(empty), "协调对话的标题不采用")
	title(mkThread(KindWork, &empty), "🧪 FLAKY: 修复不稳定的重连测试")
	require.NotNil(t, icon(empty), "线程没有项目时也采用")
	assert.Equal(t, "🧪", *icon(empty))
	title(mkThread(KindWork, &empty), "🚀 REL: 发布")
	assert.Equal(t, "🧪", *icon(empty), "只填一次")

	manual := "\uf121"
	picked, _ := mkSpace(&manual)
	title(mkThread(KindWork, &picked), "🚀 REL: 发布")
	assert.Equal(t, manual, *icon(picked), "不覆盖手选")
}

// 自动标题带卡片图标：项目尚无图标时采用，已有图标（含先前采用的）不覆盖。
func TestAutoTitleAdoptsProjectIcon(t *testing.T) {
	f := newFixture(t, Config{})
	orb := f.orb("ready")
	mkProject := func(icon *string) string {
		id := ids.New("prj")
		require.NoError(t, f.st.Q.CreateProject(f.ctx, db.CreateProjectParams{ID: id, Name: id, Icon: icon, CreatedAt: 1, UpdatedAt: 1}))
		return id
	}
	mkThread := func(prj string) *thread {
		id := ids.Thread()
		require.NoError(t, f.st.Q.CreateThread(f.ctx, db.CreateThreadParams{Kind: "work", ID: id, ProjectID: &prj, OrbID: &orb, TitleSource: "auto", State: StateIdle, SessionDir: sessionDirOf(id), CreatedAt: 1, UpdatedAt: 1}))
		th, err := f.s.get(f.ctx, id)
		require.NoError(t, err)
		return th
	}
	title := func(th *thread, s string) {
		b, _ := json.Marshal(map[string]any{"type": "session_info_update", "title": s})
		f.s.onFrame(f.ctx, th, orb, b)
	}
	icon := func(prj string) *string {
		p, err := f.st.Q.GetProject(f.ctx, prj)
		require.NoError(t, err)
		return p.Icon
	}

	empty := mkProject(nil)
	th := mkThread(empty)
	title(th, "普通标题")
	assert.Nil(t, icon(empty), "不是卡片格式：不采用")
	title(th, "🧪 FLAKY: 修复不稳定的重连测试")
	require.NotNil(t, icon(empty))
	assert.Equal(t, "🧪", *icon(empty))
	row, err := f.st.Q.GetThread(f.ctx, th.id)
	require.NoError(t, err)
	assert.Equal(t, "🧪 FLAKY: 修复不稳定的重连测试", row.Title, "标题照原样保存")
	title(th, "\U000F0668 WS: 重构重连")
	assert.Equal(t, "🧪", *icon(empty), "只填一次")

	manual := "\uf121"
	picked := mkProject(&manual)
	title(mkThread(picked), "🧪 FLAKY: 另一个")
	assert.Equal(t, manual, *icon(picked), "不覆盖手选")
}
