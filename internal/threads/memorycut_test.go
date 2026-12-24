package threads

import (
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/memory"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

// 忘掉线程之后，哪些消息被读到时算新内容的开头：主人、别的线程、定时任务发来的算；崩溃续跑这类系统通知会插进旧回合，不算；
// 忘掉之前就受理的也不算。
func TestForgottenThreadOpensOnNewMessage(t *testing.T) {
	f := newFixture(t, Config{})
	th := f.thread(f.orb("ready"), StateIdle)
	a := onProc(th, "bootA.1")
	at := int64(1_800_000_000_000)
	read := func(text string) {
		t.Helper()
		at++
		b, err := json.Marshal(map[string]any{"type": "message_start", "message": map[string]any{"role": "user", "content": text, "timestamp": at}})
		require.NoError(t, err)
		f.s.onFrame(f.ctx, th, th.orbID, b)
	}
	opens := func() int {
		t.Helper()
		cut, err := f.st.Q.GetMemoryCut(f.ctx, dbCut(th.id))
		require.NoError(t, err)
		rows, err := f.st.Q.ListMemoryCutOpens(f.ctx, cut.ID)
		require.NoError(t, err)
		return len(rows)
	}
	ack := func() {
		for _, fr := range sent(a) {
			f.respond(th, fr, true, `{"agentInvoked":true}`)
		}
	}
	f.sendKeyed(th.id, "cut-key-old", promptText("忘掉前就排着的"), noReply)
	require.NoError(t, memory.Cut(f.ctx, f.st.Q, th.id, memory.CutAgent, "owner", time.Now()))
	ack()
	read("忘掉前就排着的")
	assert.Zero(t, opens())

	want := 0
	for i, c := range []struct {
		text string
		auto bool
		open bool
	}{
		{"主人说的话", false, true},
		{"[Oryn] 主人自己打的方括号", false, true},
		{"[Oryn] This conversation now runs in a new environment.", true, false},
		{"[Oryn auto-resume · automatic] crashed", true, false},
		{"[Oryn watchdog · automatic] no progress", true, false},
		{"[Oryn message from thread \"x\" (T-1) — sent by an agent] 做这件事", true, true},
		{"[Oryn scheduled run · 09:00] 到点了", true, true},
	} {
		if c.auto {
			_, err := f.s.Deliver(f.ctx, th.id, AutoMessage{Text: c.text}, nil)
			require.NoError(t, err)
		} else {
			f.sendKeyed(th.id, fmt.Sprint("cut-key-", i), promptText(c.text), noReply)
		}
		ack()
		assert.Equal(t, want, opens(), "受理了还没读到")
		read(c.text)
		if c.open {
			want++
		}
		assert.Equal(t, want, opens(), c.text)
	}
}

func dbCut(id string) db.GetMemoryCutParams {
	return db.GetMemoryCutParams{ThreadID: id, Scope: memory.CutAgent}
}
