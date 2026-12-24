package realtime

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/Lynricsy/Oryn/internal/threads"
)

// 只测从线程事件到各连接入队的成本，不含网络和压缩。用同一帧分别衡量后台线程与前台观看。
func BenchmarkThreadFanout(b *testing.B) {
	const id = "T-01932f6e-8d1a-7c3b-9f2e-0000000000a1"
	delta := json.RawMessage(`{"type":"message_update","message":{"role":"assistant"},"assistantMessageEvent":{"type":"text_delta","delta":"hello"}}`)
	large := json.RawMessage(`{"type":"tool_stream_update","toolName":"read","data":"` + strings.Repeat("x", 32768) + `"}`)
	terminal := json.RawMessage(`{"type":"terminal_output","data":"` + strings.Repeat("x", 32768) + `"}`)
	entries := []threads.Entry{{Seq: 1, Payload: large}}
	for _, mode := range []string{"idle", "private", "public", "both"} {
		h := &Hub{MaxPending: MaxPendingBytes, TermLag: TermLagBytes}
		owner, viewer := &conn{h: h}, &conn{h: h}
		if mode == "private" || mode == "both" {
			h.subs = map[string]map[*conn]*sub{id: {owner: {}}}
			h.setTermWatch(owner, id, true)
		}
		if mode == "public" || mode == "both" {
			h.pubs = map[string]map[*conn]*pubSub{id: {viewer: {share: openShare("s")}}}
		}
		for name, send := range map[string]func(){
			"delta":    func() { h.Frame(id, delta) },
			"large":    func() { h.Frame(id, large) },
			"terminal": func() { h.TermOutput(id, terminal) },
			"entries":  func() { h.Entries(id, entries, nil, 1) },
		} {
			b.Run(mode+"/"+name, func(b *testing.B) {
				for b.Loop() {
					send()
					owner.queue, owner.pending = owner.queue[:0], 0
					viewer.queue, viewer.pending = viewer.queue[:0], 0
				}
			})
		}
	}
}

func BenchmarkPublicReplay(b *testing.B) {
	h := &Hub{MaxPending: MaxPendingBytes}
	c := &conn{h: h, public: true}
	page := []threads.Entry{{Seq: 1, File: "s.jsonl", EntryID: "e1", Payload: json.RawMessage(`{"text":"` + strings.Repeat("x", 128<<10) + `"}`)}}
	snap := threads.Snapshot{LastSeq: 2, LeafEntryID: new("e1")}
	sub := PublicSub{Backfill: func(context.Context, int64, int64) (BackfillCursor, error) {
		next := page
		return func(context.Context, int, int) ([]threads.Entry, func(), error) {
			out := next
			next = nil
			return out, func() {}, nil
		}, nil
	}}
	mine := &pubSub{buffering: true}
	for b.Loop() {
		if _, err := h.replayPublic(b.Context(), c, sub, mine, 0, snap); err != nil {
			b.Fatal(err)
		}
		c.queue, c.pending = c.queue[:0], 0
	}
}
