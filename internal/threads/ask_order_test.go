package threads

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/require"
)

type askObserver struct {
	recObserver
	matched []string
}

func (o *askObserver) AskRecognized(ev InputEvent) { o.matched = append(o.matched, ev.RequestID) }

func TestAskReplayKeepsSingleTool(t *testing.T) {
	const start = `{"type":"tool_execution_start","toolName":"ask","toolCallId":"c","args":{"html":"A"}}`
	const form = `{"type":"extension_ui_request","method":"form","id":"a","html":"A"}`
	f := newFixture(t, Config{})
	th, _, o := readyThread(f)
	sink := &traceSink{}
	f.s.SetSink(sink)
	f.frame(th, start)
	f.frame(th, form)
	first := sink.frames[0]
	require.Contains(t, first, "orynAt")
	f.frame(th, start)
	f.frame(th, form)
	n := 0
	for _, line := range sink.frames {
		typ, _, _ := frameHeader(json.RawMessage(line))
		if typ == "tool_execution_start" {
			n++
		}
	}
	require.Equal(t, 1, n)
	require.NoError(t, f.s.Subscribe(t.Context(), th.id, func(s Snapshot) {
		require.Len(t, s.Agent.Live, 1)
		require.Equal(t, first, string(s.Agent.Live[0]))
		require.Len(t, s.Agent.PendingUI, 1)
	}))
	require.Len(t, o.snapshot().inputs, 1)
	// 旧 orbd 在缺口后只有请求，没有开始帧；仍然能在对话中回答。
	f.s.onFramesLost(f.ctx, th)
	f.frame(th, form)
	last := o.snapshot().inputs
	require.Len(t, last, 2)
	require.False(t, last[1].Ask)
	require.Len(t, f.s.PendingRequests()[th.id], 1)
}

func TestAskReplayAfterAnswer(t *testing.T) {
	const form = `{"type":"extension_ui_request","method":"form","id":"a","html":"A"}`
	for _, mode := range []string{"answered", "cancelled"} {
		t.Run(mode, func(t *testing.T) {
			f := newFixture(t, Config{})
			th, _, o := readyThread(f)
			f.frame(th, form)
			if mode == "answered" {
				require.NoError(t, f.s.UIResponse(t.Context(), th.id, json.RawMessage(`{"type":"extension_ui_response","id":"a","data":{"x":"ok"}}`)))
			} else {
				f.frame(th, `{"type":"extension_ui_request","method":"cancel","targetId":"a"}`)
			}
			f.frame(th, `{"type":"tool_execution_start","toolName":"ask","toolCallId":"c","args":{"html":"A"}}`)
			f.frame(th, form)
			require.Empty(t, f.s.PendingRequests()[th.id])
			require.Len(t, o.snapshot().inputs, 1)
		})
	}
}

func TestAskReplayFromTranscript(t *testing.T) {
	f := newFixture(t, Config{})
	th, _, _ := readyThread(f)
	f.appendLines(th, th.orbID, "s.jsonl", 0, msgLine("u1", "", "user", 1), `{"type":"message","id":"m1","parentId":"u1","message":{"role":"assistant","stopReason":"toolUse","content":[{"type":"toolCall","id":"q","name":"ask","arguments":{"html":"A"}}],"timestamp":2}}`)
	o := &askObserver{}
	f.s.AddObserver(o)
	f.frame(th, `{"type":"extension_ui_request","method":"form","id":"a","html":"A"}`)
	th.mu.Lock()
	f.s.reopenToolsLocked(th)
	th.mu.Unlock()
	require.Equal(t, []string{"a"}, o.matched, "旧 orbd 只重放了表单，转录补的开始也要生效")
}

func TestAskFrameOrder(t *testing.T) {
	req := func(id, html string) string {
		raw, _ := json.Marshal(map[string]string{"type": "extension_ui_request", "method": "form", "id": id, "html": html})
		return string(raw)
	}
	start := func(id, html string) string {
		raw, _ := json.Marshal(map[string]any{"type": "tool_execution_start", "toolCallId": id, "toolName": "ask", "args": map[string]string{"html": html}})
		return string(raw)
	}
	const cancel = `{"type":"extension_ui_request","method":"cancel","targetId":"a"}`
	for _, tc := range []struct {
		name   string
		frames []string
		late   []string
		early  bool
	}{
		{"请求在先", []string{req("a", "A"), start("one", "A"), start("one", "A")}, []string{"a"}, false},
		{"开始在先", []string{start("one", "A"), req("a", "A")}, nil, true},
		{"中间取消", []string{req("a", "A"), cancel, start("one", "A")}, nil, false},
		{"两问和扩展", []string{req("a", "A"), req("b", "B"), req("ext", "form"), start("two", "B"), start("one", "A")}, []string{"b", "a"}, false},
		{"同文不猜", []string{req("a", "A"), req("b", "A"), start("one", "A")}, nil, false},
		{"子任务进展不是父调用", []string{req("a", "A"), `{"type":"subagent_progress","payload":{"progress":{"id":"child","event":` + start("one", "A") + `}}}`}, nil, false},
		{"已结束调用重放", []string{req("a", "A"), start("one", "A"), cancel, `{"type":"tool_execution_end","toolCallId":"one","toolName":"ask"}`, req("b", "A"), start("one", "A")}, []string{"a"}, false},
		{"一个调用不认第二份", []string{req("a", "A"), start("one", "A"), cancel, req("b", "A")}, []string{"a"}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t, Config{})
			th, _, _ := readyThread(f)
			o := &askObserver{}
			f.s.AddObserver(o)
			for _, frame := range tc.frames {
				f.frame(th, frame)
			}
			require.Equal(t, tc.late, o.matched)
			for _, ev := range o.snapshot().inputs {
				require.Equal(t, tc.early, ev.Ask, ev.RequestID)
			}
		})
	}
}
