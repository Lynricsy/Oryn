package threads

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/secrets"
)

// gatedSecrets 读对话密钥时停在 entered，直到 ctx 取消（控制面退出时读库就是这样失败的）。
type gatedSecrets struct{ entered chan struct{} }

func (g *gatedSecrets) ThreadSecrets(ctx context.Context, _ string, _ []string) ([]secrets.ChatValue, error) {
	select {
	case g.entered <- struct{}{}:
	default:
	}
	<-ctx.Done()
	return nil, ctx.Err()
}

func (g *gatedSecrets) ThreadSecretsStrict(ctx context.Context, id string) ([]secrets.ChatValue, error) {
	return g.ThreadSecrets(ctx, id, nil)
}

// messageOrder 是写给 agent 的消息，按先后。
func messageOrder(frames []string) []string {
	out := []string{}
	for _, fr := range frames {
		var m struct{ Message string }
		if json.Unmarshal([]byte(fr), &m) == nil && m.Message != "" {
			out = append(out, m.Message)
		}
	}
	return out
}

// 控制面退出时正要把积压的消息写给 agent：没写出的不算退回、不应答也不留副本，新进程按序各送一次；等着应答的页面用同一个键重发也
// 不会多送。已经写出、没等到应答的不受影响（见 TestResendAfterWritten）。
func TestShutdownKeepsUnwritten(t *testing.T) {
	const n = 5
	for _, tc := range []struct {
		name string
		stop func(f *fixture, th *thread)
	}{
		{"读库之前", func(f *fixture, th *thread) {
			f.s.SetChatSecrets(&gatedSecrets{entered: make(chan struct{}, 1)})
			f.s.Close()
			onProc(th, "bootA.1", f.s)
		}},
		{"读库途中", func(f *fixture, th *thread) {
			g := &gatedSecrets{entered: make(chan struct{}, 1)}
			f.s.SetChatSecrets(g)
			done := make(chan struct{})
			go func() { defer close(done); onProc(th, "bootA.1", f.s) }()
			<-g.entered
			f.s.Close()
			<-done
		}},
		{"流已断开", func(f *fixture, th *thread) {
			f.s.Close()
			a := fakeAgent(64)
			close(a.done)
			attach(th, a, "ready")
			th.mu.Lock()
			th.rxProc = "bootA.1"
			f.s.onReadyLocked(context.Background(), th)
			th.mu.Unlock()
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, th := startingThread(t)
			reply := make(lateReply, 2*n)
			var want []string
			for i := range n {
				text := fmt.Sprintf("第%d条 @s:abc", i+1)
				want = append(want, text)
				f.sendKeyed(th.id, fmt.Sprintf("stop-key-%d", i), promptText(text), reply.fn)
			}
			tc.stop(f, th)
			assert.Empty(t, reply, "没有结论就不应答")
			for i := range n {
				assert.Equal(t, "queued+正文", f.sendState(th.id, fmt.Sprintf("stop-key-%d", i)))
			}

			f2, a := restartReady(t, f, th.id)
			for i, text := range want {
				f2.sendKeyed(th.id, fmt.Sprintf("stop-key-%d", i), promptText(text), reply.fn)
			}
			var got []string
			require.Eventually(t, func() bool { got = append(got, messageOrder(sent(a))...); return len(got) >= n }, 10*time.Second, 5*time.Millisecond)
			assert.Equal(t, want, append(got, messageOrder(sent(a))...))
			assert.Empty(t, f2.copies(th.id))
		})
	}
}

// 不是因为退出、写出前读库就失败的：正文一定有去处——还原到服务端的输入框草稿，或放到输入框上方；等着应答的客户端收到失败。
func TestUnwrittenAlwaysHandedBack(t *testing.T) {
	for _, tc := range []struct {
		name, frame   string
		listening     bool
		draft, copied string
	}{
		{"页面带着草稿的认领", string(resendFrame("prompt", "写不出 @s:abc", 1, "devA")), true, "写不出 @s:abc", ""},
		{"没有认领、没人在等", promptText("写不出 @s:abc"), false, "", "写不出 @s:abc"},
		{"没有认领、客户端等着应答", promptText("写不出 @s:abc"), true, "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFixture(t, Config{})
			th := f.thread(f.orb("ready"), StateIdle)
			a := onProc(th, "bootA.1")
			f.s.SetChatSecrets(&fakeChatSecrets{err: errors.New("database is locked")})
			if tc.draft != "" {
				f.putComposer(th.id, 0, tc.draft, "devA")
			}
			reply := make(lateReply, 1)
			fn := reply.fn
			if !tc.listening {
				fn = nil
			}
			f.sendKeyed(th.id, "fail-key-1", tc.frame, fn)
			assert.Empty(t, messageOrder(sent(a)))
			d, err := f.s.GetComposerDraft(f.ctx, th.id)
			require.NoError(t, err)
			assert.Equal(t, tc.draft, d.Text)
			if tc.copied != "" {
				f.waitCopies(th.id, tc.copied)
			} else {
				assert.Empty(t, f.copies(th.id))
			}
			if tc.listening {
				select {
				case got := <-reply:
					assert.Contains(t, string(got), `"success":false`)
				default:
					t.Fatal("没有告诉客户端")
				}
			}
		})
	}
}

// 重启后 agent 先就绪、orb 还记作唤醒中：写出过、没等到应答的第一条要重写，它不能落到还排着的第二条后面。
func TestRewrittenKeepsOrder(t *testing.T) {
	f := newFixture(t, Config{})
	orb := f.orb("ready")
	th := f.thread(orb, StateIdle)
	a := onProc(th, "bootA.1")
	f.sendKeyed(th.id, "order-key-1", promptText("第一条"), noReply)
	require.Equal(t, []string{"第一条"}, messageOrder(sent(a)))
	th.mu.Lock()
	th.agentStatus = "starting"
	th.mu.Unlock()
	f.sendKeyed(th.id, "order-key-2", promptText("第二条"), noReply)

	f2 := f.restart()
	th2, err := f2.s.get(f2.ctx, th.id)
	require.NoError(t, err)
	f2.s.applyOrbState(orb, "waking", 1<<40, false)
	th2.mu.Lock()
	f2.s.startWaitingSendsLocked(f2.ctx, th2) // 启动续投先把还没写出的排进队列
	th2.mu.Unlock()
	a2 := onProc(th2, "bootA.1", f2.s)
	assert.Equal(t, []string{"第一条", "第二条"}, messageOrder(sent(a2)))
}

// 同上，但重写到一半时 orb 的状态恰好变过来：后面几条不能先走，也不能把已排着的提前放出去。
func TestRewriteKeepsOrderWhenOrbTurnsReady(t *testing.T) {
	f := newFixture(t, Config{})
	orb := f.orb("ready")
	th := f.thread(orb, StateIdle)
	a := onProc(th, "bootA.1")
	want := []string{"第一条", "第二条", "第三条", "第四条"}
	for i, m := range want {
		if i == 3 {
			require.Equal(t, want[:3], messageOrder(sent(a)))
			th.mu.Lock()
			th.agentStatus = "starting"
			th.mu.Unlock()
		}
		f.sendKeyed(th.id, fmt.Sprintf("turn-key-%d", i), promptText(m), noReply)
	}

	f2 := f.restart()
	th2, err := f2.s.get(f2.ctx, th.id)
	require.NoError(t, err)
	f2.s.applyOrbState(orb, "waking", 1<<40, false)
	turned := false
	f2.s.rewrote = func(string) {
		if !turned {
			turned = true
			f2.s.applyOrbState(orb, "ready", 1<<40+1, false)
		}
	}
	th2.mu.Lock()
	f2.s.startWaitingSendsLocked(f2.ctx, th2)
	th2.mu.Unlock()
	a2 := onProc(th2, "bootA.1", f2.s)
	require.True(t, turned, "前置条件：重写途中变过来")
	assert.Equal(t, want, messageOrder(sent(a2)))
}

// orb 唤醒中排下的消息还没下发，orb 的状态刚变过去：这时又来的一条不能越过它们。
func TestLaterMessageDoesNotOvertakeQueue(t *testing.T) {
	f := newFixture(t, Config{})
	orb := f.orb("ready")
	th := f.thread(orb, StateIdle)
	a := onProc(th, "bootA.1")
	f.s.applyOrbState(orb, "waking", 1<<40, false)
	f.sendKeyed(th.id, "pass-key-1", promptText("第一条"), noReply)
	f.sendKeyed(th.id, "pass-key-2", promptText("第二条"), noReply)
	require.Empty(t, messageOrder(sent(a)), "前置条件：唤醒中先排着")
	f.s.applyOrbState(orb, "connecting", 1<<40+1, false)
	f.sendKeyed(th.id, "pass-key-3", promptText("第三条"), noReply)
	th.mu.Lock()
	f.s.onReadyLocked(f.ctx, th)
	th.mu.Unlock()
	assert.Equal(t, []string{"第一条", "第二条", "第三条"}, messageOrder(sent(a)))
}
