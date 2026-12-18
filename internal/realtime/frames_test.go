package realtime

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func BenchmarkFrameFanout(b *testing.B) {
	for _, tc := range []struct {
		name    string
		private int
		public  bool
		term    bool
		watch   bool
	}{
		{name: "None"},
		{name: "Private", private: 1},
		{name: "Private8", private: 8},
		{name: "PublicOnly", public: true},
		{name: "TermUnwatched", private: 1, term: true},
		{name: "TermWatched", private: 1, term: true, watch: true},
	} {
		b.Run(tc.name, func(b *testing.B) {
			h := &Hub{MaxPending: MaxPendingBytes, TermLag: TermLagBytes, subs: map[string]map[*conn]*sub{"T": {}}}
			var receivers []*conn
			for range tc.private {
				c := &conn{h: h}
				h.subs["T"][c] = &sub{}
				h.setTermWatch(c, "T", tc.watch)
				if !tc.term || tc.watch {
					receivers = append(receivers, c)
				}
			}
			if tc.public {
				c := &conn{h: h, public: true}
				h.pubs = map[string]map[*conn]*pubSub{"T": {c: {}}}
				receivers = append(receivers, c)
			}
			send := h.Frame
			frame := json.RawMessage(`{"type":"message_update","message":{"role":"assistant"},"assistantMessageEvent":{"type":"text_delta","delta":"hello"}}`)
			if tc.term {
				send = h.TermOutput
				frame = json.RawMessage(`{"type":"terminal_output","terminalId":"t","data":"line"}`)
			}
			for b.Loop() {
				send("T", frame)
				for _, c := range receivers {
					if len(c.queue) != 1 {
						b.Fatalf("queued %d frames, want one", len(c.queue))
					}
					c.queue, c.pending = c.queue[:0], 0
				}
			}
		})
	}
}

func TestFrameFanoutDuringReplay(t *testing.T) {
	h := &Hub{MaxPending: MaxPendingBytes}
	owner, guest := &conn{h: h}, &conn{h: h, public: true}
	ps := &pubSub{buffering: true}
	h.pubs = map[string]map[*conn]*pubSub{"T": {guest: ps}}
	end := json.RawMessage(`{"type":"agent_end","messages":[{"display":false,"text":"private"}]}`)
	h.Frame("T", end)
	require.Len(t, ps.buf, 1)
	assert.JSONEq(t, `{"type":"frame","frame":{"type":"agent_end"}}`, string(ps.buf[0]))
	s := &sub{buffering: true}
	h.subs = map[string]map[*conn]*sub{"T": {owner: s}}
	h.Frame("T", json.RawMessage(`{"type":"extension_ui_request","id":"r"}`))
	h.Frame("T", end)
	require.Len(t, s.buf, 2)
	assert.JSONEq(t, `{"type":"frame","threadId":"T","frame":{"type":"extension_ui_request","id":"r"}}`, string(s.buf[0]))
	assert.JSONEq(t, `{"type":"frame","threadId":"T","frame":`+string(end)+`}`, string(s.buf[1]))
	require.Len(t, ps.buf, 2)
	assert.Equal(t, ps.buf[0], ps.buf[1])
	assert.Equal(t, len(ps.buf[0])+len(ps.buf[1]), guest.pending)
	assert.Equal(t, len(s.buf[0])+len(s.buf[1]), owner.pending)
}

func TestTerminalWatchDuringReplay(t *testing.T) {
	const tid = `T-"x`
	const frame = `{"type":"terminal_output","data":"x"}`
	const want = `{"type":"frame","threadId":"T-\"x","frame":` + frame + `}`
	h := &Hub{MaxPending: MaxPendingBytes, TermLag: len(want)}
	c := &conn{h: h}
	s := &sub{buffering: true}
	h.subs = map[string]map[*conn]*sub{tid: {c: s}}
	require.True(t, h.setTermWatch(c, tid, true))
	h.TermOutput(tid, json.RawMessage(frame))
	h.TermOutput(tid, json.RawMessage(frame)) // 已达软限，关闭观看并暂存 lagged
	h.TermLagged(tid)
	h.TermOutput(tid, json.RawMessage(frame))
	require.Len(t, s.buf, 2)
	assert.Equal(t, want, string(s.buf[0]))
	assert.JSONEq(t, `{"type":"term.lagged","threadId":"T-\"x"}`, string(s.buf[1]))
	assert.Equal(t, len(want)+len(s.buf[1]), c.pending)
	h.unsubscribe(c, tid, s)
	assert.Zero(t, c.pending)
}

func TestHomeComposerDraftPrivateBroadcast(t *testing.T) {
	h := &Hub{MaxPending: MaxPendingBytes}
	a, b, guest := &conn{h: h}, &conn{h: h}, &conn{h: h, public: true}
	h.conns = map[*conn]struct{}{a: {}, b: {}}
	h.pubs = map[string]map[*conn]*pubSub{"home": {guest: {}}}
	h.ComposerDraft("T-other", 1, "a", "saved")
	h.ComposerDraft("home", 2, "b", "saved")
	for _, c := range []*conn{a, b} {
		require.Len(t, c.indexBuf, 1)
		assert.JSONEq(t, `{"type":"composer.draft","threadId":"home","rev":2,"device":"b","cause":"saved"}`, string(c.indexBuf[0]))
	}
	assert.Zero(t, guest.pending)
}

func TestIndexPatchAfterEmptyBroadcast(t *testing.T) {
	h := &Hub{MaxPending: MaxPendingBytes}
	h.IndexRemove("first")
	c := &conn{h: h}
	h.conns = map[*conn]struct{}{c: {}}
	h.IndexRemove("second")
	require.Len(t, c.indexBuf, 1)
	assert.JSONEq(t, `{"type":"index.patch","rev":2,"upsert":[],"remove":["second"]}`, string(c.indexBuf[0]))
}
