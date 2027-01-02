package threads

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/store/db"
)

func TestRecoveryCommands(t *testing.T) {
	data, err := os.ReadFile("../../web/src/lib/recovery-commands.json")
	require.NoError(t, err)
	var cases map[string]string
	require.NoError(t, json.Unmarshal(data, &cases))
	for cmd, want := range cases {
		got := "keep"
		switch {
		case abortCommands[cmd] || cmd == cmdAbortRetry:
			got = "stop"
		case replacesRecovery(cmd):
			got = "take"
		}
		require.Equal(t, want, got, cmd)
	}
}

func TestRecoveryStopWinsWake(t *testing.T) {
	for _, kind := range []string{"box", "frozen"} {
		t.Run(kind, func(t *testing.T) {
			l := newRecoveryLab(t)
			th, a, _ := l.waiting()
			state := "frozen"
			if kind == "box" {
				state = "stopped"
				_, err := l.st.DB.Exec(`UPDATE orbs SET box=1 WHERE id=?`, th.orbID)
				require.NoError(t, err)
			}
			l.setOrbState(th.orbID, state)
			l.s.applyOrbState(th.orbID, state, 1234, false)
			r, err := l.w.prepareFor(l.ctx, th.id, "lab")
			require.NoError(t, err)
			require.NotNil(t, r)
			// 已经拿到名额，停机事务抢先提交。没有手动暂停事件可供兜底判断。
			require.NoError(t, l.st.Q.CancelOrbRecoveries(l.ctx, &th.orbID))
			require.NoError(t, l.w.dispatch(l.ctx, *r))
			require.Empty(t, l.orbs.wakes)
			require.Empty(t, sent(a))
			o, err := l.st.Reader().GetOrb(l.ctx, th.orbID)
			require.NoError(t, err)
			require.Equal(t, state, o.State)
		})
	}
}

func TestRecoverySameKey(t *testing.T) {
	for _, cmd := range []string{"prompt", "steer", "follow_up", "abort", "abort_and_prompt"} {
		t.Run(cmd, func(t *testing.T) {
			l := newRecoveryLab(t)
			th, a, _ := l.waiting()
			g := &stopFixture{fixture: l.fixture, th: th, a: a}
			g.coreTurn("one")
			frame := json.RawMessage(fmt.Sprintf(`{"type":%q,"message":"first","orynTurn":"one"}`, cmd))
			send := func() error { return l.s.CommandKeyed(l.ctx, th.id, "resend-001", frame, noReply) }
			require.NoError(t, send())
			first := recvFrame(t, a)
			card, err := l.st.Reader().GetRecoveryCard(l.ctx, th.id)
			require.NoError(t, err)
			require.Nil(t, card.DueAt)
			_, err = l.st.DB.Exec(`UPDATE thread_recoveries SET id='next',phase='waiting',reason='quota',since=1,due_at=2 WHERE thread_id=?`, th.id)
			require.NoError(t, err)
			require.NoError(t, send())
			require.Equal(t, "next", l.load(th).ID)
			l.respond(th, first, true, `{}`)
			require.NoError(t, send())
			require.Equal(t, "next", l.load(th).ID)
			require.Empty(t, sent(a))
		})
	}
}

func TestRecoveryRejectedCommand(t *testing.T) {
	for _, reason := range []string{"invalid_frame", "archived", "queue_full", "box_stopped", "invalid_draft"} {
		t.Run(reason, func(t *testing.T) {
			l := newRecoveryLab(t)
			th, a, r := l.waiting()
			frame := `{"type":"prompt","message":"take over"}`
			switch reason {
			case "invalid_frame":
				frame = `{"type":"prompt","message":42}`
			case "archived":
				th.mu.Lock()
				th.archivedAt = new(l.now)
				th.mu.Unlock()
			case "queue_full":
				th.mu.Lock()
				th.stopping = true
				th.queue = make([][]byte, queueLimit)
				th.mu.Unlock()
			case "box_stopped":
				l.setOrbState(th.orbID, "stopped")
				l.s.applyOrbState(th.orbID, "stopped", 1000, false)
				l.orbs.mu.Lock()
				l.orbs.boxStopped = map[string]bool{th.orbID: true}
				l.orbs.mu.Unlock()
			case "invalid_draft":
				frame = string(resendFrame("prompt", "invalid", 999, "d"))
			}
			err := l.s.CommandKeyed(l.ctx, th.id, "owner-reject", []byte(frame), noReply)
			require.Error(t, err)
			require.Equal(t, r, l.load(th))
			require.Empty(t, sent(a))
			require.Empty(t, l.orbs.wakes)
		})
	}
}

func TestRecoveryLegacyStop(t *testing.T) {
	for _, stage := range []string{"写前", "写后", "旧回合后重按"} {
		t.Run(stage, func(t *testing.T) {
			l := newRecoveryLab(t)
			th, a, _ := l.waiting()
			g := &stopFixture{fixture: l.fixture, th: th, a: a}
			if stage != "写前" {
				l.dispatch(th, a)
				g.coreTurn("current")
			}
			stop := `{"type":"abort"}`
			if stage == "旧回合后重按" {
				_, err := g.command(l.ctx, `{"type":"abort","orynTurn":"old"}`)
				requireCode(t, err, CodeTurnChanged)
				require.Empty(t, sent(a))
				_, err = l.st.Reader().GetThreadRecovery(l.ctx, th.id)
				require.ErrorIs(t, err, sql.ErrNoRows)
				stop = `{"type":"abort","orynTurn":"current"}`
			}
			ch, err := g.command(l.ctx, stop)
			require.NoError(t, err)
			if stage == "写前" {
				select {
				case resp := <-ch:
					require.Contains(t, string(resp), `"success":true`)
				default:
					t.Fatal("只撤等待也要确认")
				}
				require.Empty(t, sent(a))
				l.step(th)
				require.Empty(t, sent(a))
			} else {
				require.Contains(t, recvFrame(t, a), `"orynTurn":"current"`)
			}
			_, err = l.st.Reader().GetThreadRecovery(l.ctx, th.id)
			require.ErrorIs(t, err, sql.ErrNoRows)
		})
	}
}

func TestRecoveryAutoDelivery(t *testing.T) {
	for _, phase := range []string{"checking", "waiting", "queued", "resuming"} {
		t.Run(phase, func(t *testing.T) {
			l := newRecoveryLab(t)
			th, a, _ := l.waiting()
			at := l.now + 3600000
			var when *int64
			want := "还没定"
			if phase != "checking" {
				when = &at
				want = time.UnixMilli(at).UTC().Format(time.RFC3339)
			}
			_, err := l.st.DB.Exec(`UPDATE thread_recoveries SET phase=?,attempt=2,resume_at=? WHERE thread_id=?`, phase, when, th.id)
			require.NoError(t, err)
			before := l.load(th)
			for _, m := range []AutoMessage{{Text: "任务", Peer: "source", Tag: "rep_1"}, {Text: "插话", Steer: true}, {Text: "定时", Tag: "srn_1", OwnerRefs: true}, {Text: "退改", Tag: "review_1", Key: "review_001", OwnerReply: true}} {
				_, err = l.s.Deliver(l.ctx, th.id, m, nil)
				requireCode(t, err, CodeQuotaWaiting)
				require.ErrorContains(t, err, want)
			}
			require.Equal(t, before, l.load(th))
			require.Empty(t, sent(a))
			require.Empty(t, l.orbs.wakes)
		})
	}
}

func TestRecoveryStoppedBudget(t *testing.T) {
	for _, stage := range []string{"三轮", "一天", "主人接管", "中间成功"} {
		t.Run(stage, func(t *testing.T) {
			l := newRecoveryLab(t)
			th, a, r := l.waiting()
			since := l.now - 10000
			attempt := 3
			if stage == "一天" {
				since = l.now - recoveryHorizon.Milliseconds()
				attempt = 1
			}
			_, err := l.st.DB.Exec(`UPDATE thread_recoveries SET phase='stopped',reason='attempt_limit',due_at=NULL,attempt=?,since=? WHERE thread_id=?`, attempt, since, th.id)
			require.NoError(t, err)
			if stage == "主人接管" {
				err = l.s.Command(l.ctx, th.id, []byte(queuedB), noReply)
			} else {
				_, err = l.s.Deliver(l.ctx, th.id, AutoMessage{Text: "new"}, nil)
			}
			require.NoError(t, err)
			l.respond(th, recvFrame(t, a), true, `{}`)
			l.frame(th, `{"type":"agent_start"}`)
			c, err := l.st.Reader().GetEntryCursor(l.ctx, db.GetEntryCursorParams{ThreadID: th.id, File: r.File})
			require.NoError(t, err)
			_, end := l.appendLines(th, th.orbID, r.File, c.ByteOffset, msgLine("u2", "failed", "user", 2))
			parent := "u2"
			if stage == "中间成功" {
				_, end = l.appendLines(th, th.orbID, r.File, end, `{"type":"message","id":"success","parentId":"u2","message":{"role":"assistant","stopReason":"stop"}}`, msgLine("u3", "success", "user", 3))
				parent = "u3"
			}
			l.appendLines(th, th.orbID, r.File, end, fmt.Sprintf(`{"type":"message","id":"f2","parentId":%q,"message":{"role":"assistant","provider":"lab","model":"m","stopReason":"error","errorStatus":429}}`, parent))
			row := l.load(th)
			if stage == "中间成功" || stage == "主人接管" {
				require.Zero(t, row.Attempt)
				require.Greater(t, row.Since, since)
			} else {
				require.Equal(t, since, row.Since)
				require.EqualValues(t, attempt, row.Attempt)
				require.Nil(t, row.DueAt)
			}
		})
	}
}

func TestRecoveryFullStreamReturnsMessage(t *testing.T) {
	l := newRecoveryLab(t)
	th, a, _ := l.waiting()
	for range cap(a.out) {
		a.out <- []byte(`{"type":"get_state"}`)
	}
	reply := make(chan json.RawMessage, 1)
	err := l.s.CommandKeyed(l.ctx, th.id, "full-001", []byte(queuedB), func(b json.RawMessage) { reply <- b })
	require.NoError(t, err)
	select {
	case b := <-reply:
		require.Contains(t, string(b), `"success":false`)
		require.Contains(t, string(b), agentStreamBusy)
	case <-time.After(time.Second):
		t.Fatal("已经接管却没有回传未送达")
	}
	_, err = l.st.Reader().GetThreadRecovery(l.ctx, th.id)
	require.ErrorIs(t, err, sql.ErrNoRows)
	require.Empty(t, l.waitingKeys(th.id))
}

func TestRecoveryWakeFailureVisible(t *testing.T) {
	l := newRecoveryLab(t)
	th, _, _ := l.waiting()
	l.setOrbState(th.orbID, "frozen")
	l.s.applyOrbState(th.orbID, "frozen", 1000, false)
	sink := &termSink{}
	l.s.SetSink(sink)
	l.orbs.wakeErr = errors.New("untrusted-provider-text")
	require.NoError(t, l.s.CommandKeyed(context.Background(), th.id, "wake-001", []byte(queuedB), noReply))
	require.Eventually(t, func() bool {
		sink.mu.Lock()
		defer sink.mu.Unlock()
		return strings.Contains(strings.Join(sink.frames, ""), "没发出去")
	}, time.Second, time.Millisecond)
	require.Equal(t, []string{"wake-001"}, l.waitingKeys(th.id))
	sink.mu.Lock()
	defer sink.mu.Unlock()
	require.NotContains(t, strings.Join(sink.frames, ""), "untrusted-provider-text")
}
