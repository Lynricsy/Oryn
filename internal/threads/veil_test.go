package threads

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/ids"
	"github.com/Lynricsy/Oryn/internal/redact"
	"github.com/Lynricsy/Oryn/internal/secrets"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

const veilKey = "wh-live-5up3rS3cretValue"

type fakeKnown struct{ err error }

func (*fakeKnown) Rev() int64 { return 1 }
func (k *fakeKnown) Load(context.Context) (*secrets.KnownSet, error) {
	if k.err != nil {
		return nil, k.err
	}
	return &secrets.KnownSet{Rev: 1, Redactor: redact.New([]redact.Value{{ID: "k", Secret: veilKey}})}, nil
}

// wireSink 记下发给页面的全部实时帧。
type wireSink struct {
	recSink
	mu     sync.Mutex
	frames []string
}

func (w *wireSink) Frame(_ string, f json.RawMessage) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.frames = append(w.frames, string(f))
}

// text 拼出页面收到的正文增量。
func (w *wireSink) text() string {
	var b strings.Builder
	for _, f := range w.frames {
		var d redact.Delta
		if json.Unmarshal([]byte(f), &d) == nil && d.IsDelta() {
			b.WriteString(d.Event.Delta)
		}
	}
	return b.String()
}

type veilEnv struct {
	*fixture
	known *fakeKnown
	wire  *wireSink
	orbID string
	th    *thread
}

func newVeilEnv(t *testing.T, check bool) *veilEnv {
	f := newFixture(t, Config{})
	e := &veilEnv{fixture: f, known: &fakeKnown{}, wire: &wireSink{}, orbID: f.orb("ready")}
	f.s.SetKnownSecrets(e.known)
	f.s.SetSink(e.wire)
	if check {
		_, err := f.st.DB.ExecContext(f.ctx, `UPDATE orbs SET check_only = 1 WHERE id = ?`, e.orbID)
		require.NoError(t, err)
	}
	id := ids.Thread()
	require.NoError(t, f.st.Q.CreateThread(f.ctx, db.CreateThreadParams{Kind: KindWork, ID: id, OrbID: &e.orbID, TitleSource: "auto",
		State: StateIdle, SessionDir: sessionDirOf(id), CreatedAt: 1, UpdatedAt: 1, Hidden: new(int64(1))}))
	th, err := f.s.get(f.ctx, id)
	require.NoError(t, err)
	e.th = th
	attach(th, fakeAgent(8), "ready")
	return e
}

func (e *veilEnv) send(frames ...string) {
	for _, f := range frames {
		e.s.onFrame(e.ctx, e.th, e.orbID, []byte(f))
	}
}

// snapshot 是刷新或断线重连后页面拿到的在途内容。
func (e *veilEnv) snapshot() string {
	var b []byte
	require.NoError(e.t, e.s.Subscribe(e.ctx, e.th.id, func(s Snapshot) { b, _ = json.Marshal(s) }))
	return string(b)
}

func (e *veilEnv) shown() string { return strings.Join(e.wire.frames, "\n") + "\n" + e.snapshot() }

func textDelta(s string) string {
	b, _ := json.Marshal(s)
	return `{"type":"message_update","message":{"role":"assistant"},"assistantMessageEvent":{"type":"text_delta","contentIndex":0,"delta":` + string(b) + `}}`
}

const msgStart = `{"type":"message_start","message":{"role":"assistant","content":[]}}`

// 密钥在任何位置被切成两段，实时画面和重连后的快照都没有原文，也没有半截。
func TestCheckLiveSplitSecret(t *testing.T) {
	for cut := 1; cut < len(veilKey); cut++ {
		e := newVeilEnv(t, true)
		e.send(`{"type":"agent_start"}`, msgStart, textDelta("值是 "+veilKey[:cut]))
		assert.Equal(t, "值是 ", e.wire.text(), "切在 %d", cut)
		if cut >= 8 {
			assert.NotContains(t, e.snapshot(), veilKey[:cut])
		}
		e.send(textDelta(veilKey[cut:] + " 完\n"))
		assert.Equal(t, "值是 [REDACTED:secret] 完\n", e.wire.text(), "切在 %d", cut)
		assert.NotContains(t, e.shown(), veilKey)
	}
}

// 密钥出现在命令参数里（写参数的过程、参数写完、开始执行），和还没跑完、跑完的输出里。
func TestCheckLiveToolSecret(t *testing.T) {
	e := newVeilEnv(t, true)
	arg := `{\"command\":\"curl -H 'X: `
	e.send(`{"type":"agent_start"}`, msgStart,
		`{"type":"message_update","message":{"role":"assistant"},"assistantMessageEvent":{"type":"toolcall_delta","contentIndex":0,"delta":"`+arg+veilKey[:12]+`"}}`,
		`{"type":"message_update","message":{"role":"assistant"},"assistantMessageEvent":{"type":"toolcall_delta","contentIndex":0,"delta":"`+veilKey[12:]+`' x\"}"}}`,
		`{"type":"message_update","message":{"role":"assistant"},"assistantMessageEvent":{"type":"toolcall_end","contentIndex":0,"toolCall":{"type":"toolCall","id":"c1","name":"bash","arguments":{"command":"echo `+veilKey+`"}}}}`,
		`{"type":"tool_execution_start","toolCallId":"c1","toolName":"bash","args":{"command":"echo `+veilKey+`"}}`,
		`{"type":"tool_execution_update","toolCallId":"c1","toolName":"bash","partialResult":{"content":[{"type":"text","text":"out `+veilKey[:15]+`"}]}}`)
	assert.NotContains(t, e.shown(), veilKey[:12])
	e.send(`{"type":"tool_execution_end","toolCallId":"c1","toolName":"bash","result":{"content":[{"type":"text","text":"out ` + veilKey + `"}]}}`)
	assert.NotContains(t, e.shown(), veilKey[:12])
	assert.Contains(t, e.snapshot(), "echo [REDACTED:secret]")
	assert.Contains(t, e.snapshot(), "out [REDACTED:secret]")
	assert.NotContains(t, e.s.activity[e.th.id], veilKey)
}

// 控制面重启后 agent 补来的增量可能从密钥中间开始：看不到开头就不显示，等整条说完。
func TestCheckLiveResumesInsideSecret(t *testing.T) {
	e := newVeilEnv(t, true)
	e.send(textDelta(veilKey[10:]+" 然后"), textDelta("继续 "))
	assert.Empty(t, e.wire.frames)
	e.send(`{"type":"message_end","message":{"role":"assistant","content":[{"type":"text","text":"` + veilKey + ` 然后继续"}]}}`)
	assert.Contains(t, e.shown(), "[REDACTED:secret] 然后继续")
	assert.NotContains(t, e.shown(), veilKey[10:])
}

// 重新打开、断线重连补发读的都是库里的行。
func TestCheckEntriesHideSecrets(t *testing.T) {
	e := newVeilEnv(t, true)
	lines := []string{
		`{"type":"message","id":"a1","timestamp":"2026-12-27T00:00:00.000Z","message":{"role":"assistant","content":[{"type":"toolCall","id":"c1","name":"bash","arguments":{"command":"echo ` + veilKey + `"}}]}}`,
		`{"type":"message","id":"r1","parentId":"a1","timestamp":"2026-12-27T00:00:01.000Z","message":{"role":"toolResult","toolCallId":"c1","toolName":"bash","content":[{"type":"text","text":"` + veilKey + `"}]}}`,
	}
	e.known.err = errors.New("db closed")
	raw, _ := json.Marshal(map[string]any{"threadId": e.th.id, "file": "s.jsonl", "baseOffset": 0, "endOffset": 10, "lines": lines})
	_, err := e.s.onAppend(e.ctx, e.orbID, raw)
	require.Error(t, err, "读不到密钥时不入库，等重发")

	e.known.err = nil
	res, _ := e.appendLines(e.th, e.orbID, "s.jsonl", 0, lines...)
	assert.True(t, res.Accepted)
	rows, err := e.st.DB.QueryContext(e.ctx, `SELECT payload FROM entries WHERE thread_id = ? ORDER BY seq`, e.th.id)
	require.NoError(t, err)
	defer rows.Close()
	var got []string
	for rows.Next() {
		var p string
		require.NoError(t, rows.Scan(&p))
		assert.True(t, json.Valid([]byte(p)))
		got = append(got, p)
	}
	require.NoError(t, rows.Err())
	require.Len(t, got, 2)
	assert.Contains(t, got[0], "echo [REDACTED:secret]")
	assert.NotContains(t, strings.Join(got, ""), veilKey)
	assert.NotContains(t, e.shown(), veilKey)
}

// 读不到已知密钥时说不准有没有：内容不显示，回合起止照常。
func TestCheckLiveWithoutKnownSecrets(t *testing.T) {
	e := newVeilEnv(t, true)
	e.known.err = errors.New("db closed")
	e.send(`{"type":"agent_start"}`, msgStart, textDelta("值是 "+veilKey+"\n"),
		`{"type":"tool_execution_start","toolCallId":"c1","toolName":"bash","args":{"command":"echo `+veilKey+`"}}`)
	assert.Equal(t, []string{`{"type":"agent_start"}`}, e.wire.frames)
	assert.NotContains(t, e.shown(), veilKey)
}

// 只有检查环境不等人打字。启动和重启都只覆盖本次会话，不能写进主人的配置。
func TestCheckPredictionScope(t *testing.T) {
	for _, check := range []bool{true, false} {
		e := newVeilEnv(t, check)
		var settings []map[string]any
		for _, f := range initFrames(e.th, nil, false) {
			if f["type"] == "set_setting" && f["path"] == "composer.predictions" {
				settings = append(settings, f)
			}
		}
		if check {
			require.Equal(t, []map[string]any{{"type": "set_setting", "path": "composer.predictions", "value": false, "scope": "runtime"}}, settings)
		} else {
			assert.Empty(t, settings)
		}
	}
}

// 普通线程照原样显示。
func TestOrdinaryThreadNotVeiled(t *testing.T) {
	e := newVeilEnv(t, false)
	e.send(`{"type":"agent_start"}`, msgStart, textDelta("值是 "+veilKey))
	assert.Equal(t, "值是 "+veilKey, e.wire.text())
}
