package threads

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
)

// traceSink 记下发给网页的帧与条目原文。
type traceSink struct {
	nopSink
	frames   []string
	payloads []string
}

func (s *traceSink) Frame(_ string, f json.RawMessage) { s.frames = append(s.frames, string(f)) }
func (s *traceSink) Entries(_ string, es []Entry, _ *string, _ int64) {
	for _, e := range es {
		s.payloads = append(s.payloads, string(e.Payload))
	}
}

// 命令的执行轨迹不下发给网页：运行中的更新、落盘时的推送与打开线程时的补发都不带；库里仍是完整内容。
func TestShellTraceNotSentToClients(t *testing.T) {
	f := newFixture(t, Config{})
	orb := f.orb("ready")
	th := f.thread(orb, StateIdle)
	attach(th, fakeAgent(8), apigen.AgentStatusReady)
	sink := &traceSink{}
	f.s.SetSink(sink)
	const details = `"details":{"orynPseudo":{"v":1},"trace":{"v":1,"history":[{"text":"HEAVY"}]},"exitCode":0}`

	f.s.onFrame(f.ctx, th, orb, []byte(`{"type":"tool_execution_update","toolCallId":"c1","toolName":"bash","partialResult":{"content":[],`+details+`}}`))
	f.appendLines(th, orb, "2026-01-01T00-00-00-000Z_s.jsonl", 0,
		`{"type":"message","id":"r1","parentId":null,"message":{"role":"toolResult","toolCallId":"c1","toolName":"bash","content":[],`+details+`,"timestamp":1}}`)
	page, err := f.s.EntriesRange(f.ctx, th.id, 0, 100, 10)
	require.NoError(t, err)
	for _, e := range page {
		sink.payloads = append(sink.payloads, string(e.Payload))
	}

	require.Len(t, sink.frames, 1)
	require.Len(t, sink.payloads, 2)
	for _, got := range append(sink.frames, sink.payloads...) {
		assert.Contains(t, got, `"details":{"orynPseudo":{"v":1},"exitCode":0}`)
		assert.True(t, json.Valid([]byte(got)))
	}
	var raw string
	require.NoError(t, f.st.DB.QueryRow(`SELECT CAST(payload AS TEXT) FROM entries WHERE thread_id = ? AND entry_id = 'r1'`, th.id).Scan(&raw))
	assert.Contains(t, raw, "HEAVY")
}
