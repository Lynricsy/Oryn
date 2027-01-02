package threads

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/agentlink"
	"github.com/Lynricsy/Oryn/internal/quota"
	"github.com/Lynricsy/Oryn/internal/secrets"
)

func heldCommandScene(t *testing.T) *answerScene {
	return heldCommandSceneWith(t, Config{})
}

func heldCommandSceneWith(t *testing.T, cfg Config) *answerScene {
	t.Helper()
	f := newFixture(t, cfg)
	orb := f.orb("ready")
	th := f.thread(orb, StateIdle)
	sc := &answerScene{fixture: f, l: newAgentLink(f, orb), th: th}
	sc.attach("b.1", 0, 1)
	f.agentStatus(th, "ready")
	writeLine(t, sc.st, heldPrompt)
	require.Eventually(t, func() bool { return f.hasUI(th, "ui-1") }, time.Second, time.Millisecond)
	box, err := secrets.New(make([]byte, 32))
	require.NoError(t, err)
	require.NoError(t, f.s.StartHeldAnswers(box, nil, nil, nil))
	_, err = f.s.HoldAnswer(f.ctx, heldInput(t, th.id, "held-dispatch"))
	require.NoError(t, err)
	return sc
}

// 经 WS 使用的两道受理入口，保留每条连接自己的身份和取消时机。
func (sc *answerScene) dispatch(ctx context.Context, conn, key string, frame json.RawMessage) <-chan error {
	result := make(chan error, 1)
	sc.s.DispatchOwnerCommand(ctx, sc.th.id, frame, func(run context.Context) {
		result <- sc.s.CommandKeyed(WithConn(run, conn), sc.th.id, key, frame, noReply)
	})
	return result
}
func (sc *answerScene) nextOwnerFrame() string {
	sc.t.Helper()
	deadline := time.After(2 * time.Second)
	for {
		select {
		case line, ok := <-sc.in:
			require.True(sc.t, ok)
			typ, _, _ := frameHeader(json.RawMessage(line))
			if typ == "follow_up" || typ == "abort" {
				return line
			}
		case <-deadline:
			sc.t.Fatal("未确认的回答挡住了命令")
		}
	}
}

const queuedB = `{"type":"follow_up","message":"B"}`

func TestHeldOwnerTakesOverBeforeAck(t *testing.T) {
	sc := heldCommandSceneWith(t, Config{RecoveryQuota: quota.New(quota.Config{})})
	_, err := sc.fixture.st.DB.Exec(`INSERT INTO thread_recoveries(thread_id,id,file,entry_id,provider,model,phase,reason,since,due_at)
		VALUES (?,'r','m','failed','lab','m','waiting','quota',1,2)`, sc.th.id)
	require.NoError(t, err)
	cmd := sc.dispatch(sc.ctx, "a", "owner-b1", []byte(queuedB))
	n, _ := sc.readAnswer()
	// 受理还可能失败，但核对时已认领的自动接续也不能在回答确认前唤醒环境。
	r, err := sc.fixture.st.Reader().GetThreadRecovery(sc.ctx, sc.th.id)
	require.NoError(t, err)
	sc.setOrb("frozen")
	w := recoveryWorker{s: sc.s, now: sc.s.now}
	require.NoError(t, w.dispatch(sc.ctx, r))
	require.Empty(t, sc.orbs.wakes)
	sc.setOrb("ready")
	select {
	case <-cmd:
		t.Fatal("插话越过了暂存回答")
	default:
	}
	writeLine(t, sc.st, string(agentlink.EncodeAck(n)))
	require.NoError(t, <-cmd)
	require.Equal(t, "B", messageOf(t, sc.nextOwnerFrame()))
	card, err := sc.fixture.st.Reader().GetRecoveryCard(sc.ctx, sc.th.id)
	require.NoError(t, err)
	require.Equal(t, "owner_took_over", card.Reason)
	require.Nil(t, card.DueAt)
}

func TestHeldStopBypassesMissingAck(t *testing.T) {
	for _, tc := range []struct {
		name, conn string
		force      bool
	}{{"same", "a", false}, {"cross", "b", false}, {"force-same", "a", true}, {"force-cross", "b", true}} {
		t.Run(tc.name, func(t *testing.T) {
			sc := heldCommandScene(t)
			g := &stopFixture{fixture: sc.fixture, th: sc.th}
			if tc.force {
				g.oldCore()
				g.begin(1)
			} else {
				g.coreTurn("turn-a")
			}
			b := sc.dispatch(t.Context(), "a", "owner-b1", []byte(queuedB))
			sc.readAnswer() // B 已促成提前送出。对端不确认，强制停也必须能到达同一条流。
			stop := g.abort()
			if tc.force {
				ticket, err := g.ticket(tc.conn, g.turn())
				require.NoError(t, err)
				stop = []byte(forced(g.turn(), ticket))
			}
			end := sc.dispatch(t.Context(), tc.conn, "", stop)
			require.Equal(t, "B", messageOf(t, sc.nextOwnerFrame()))
			require.Equal(t, []string{"abort"}, typesOf([]string{sc.nextOwnerFrame()}))
			require.NoError(t, <-b)
			require.NoError(t, <-end)
		})
	}
}

func TestHeldDisconnectedOwner(t *testing.T) {
	for _, mode := range []string{"closed", "resent"} {
		t.Run(mode, func(t *testing.T) {
			sc := heldCommandScene(t)
			sc.setOrb("waking")
			ctx, disconnect := context.WithCancel(t.Context())
			defer disconnect()
			first := sc.dispatch(ctx, "a", "owner-b1", []byte(queuedB))
			require.Eventually(t, func() bool {
				r, err := sc.fixture.st.Reader().HeldAnswerByKey(sc.ctx, "held-dispatch")
				return err == nil && r.State == "sending"
			}, time.Second, time.Millisecond)
			disconnect()
			var second <-chan error
			if mode == "resent" {
				second = sc.dispatch(t.Context(), "b", "owner-b1", []byte(queuedB))
			}
			sc.setOrb("ready")
			sc.deliverAnswer(0)
			select {
			case err := <-first:
				require.NoError(t, err)
			case <-time.After(2 * time.Second):
				t.Fatal("原消息未受理")
			}
			if second != nil {
				require.NoError(t, <-second)
			}
			// 同一条流的下一条消息作屏障，不能再有第二条 B。
			c := sc.dispatch(t.Context(), "b", "owner-c1", []byte(`{"type":"follow_up","message":"C"}`))
			require.NoError(t, <-c)
			require.Equal(t, "B", messageOf(t, sc.nextOwnerFrame()))
			require.Equal(t, "C", messageOf(t, sc.nextOwnerFrame()))
		})
	}
}
