package threads

import (
	"encoding/json"
	"fmt"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

// resendFrame 是网页发出消息的帧：带本机认领的草稿版本（发送前已自动保存，没有未保存的改动）。
func resendFrame(cmd, msg string, rev int64, device string) json.RawMessage {
	return json.RawMessage(fmt.Sprintf(`{"type":%q,"message":%q,"orynDraft":{"rev":%d,"device":%q,"edited":false}}`, cmd, msg, rev, device))
}

// startingThread 是 agent 还没就绪的线程：消息只能在内存里排队。
func startingThread(t *testing.T) (*fixture, *thread) {
	f := newFixture(t, Config{})
	th := f.thread(f.orb("ready"), StateIdle)
	th.mu.Lock()
	th.agentStatus, th.starting = apigen.AgentStatusStarting, true
	th.mu.Unlock()
	return f, th
}

// restartReady 重启控制面，agent 就绪后返回它的连接。
func restartReady(t *testing.T, f *fixture, id string) (*fixture, *agentConn) {
	return restartOn(t, f, id, "bootA.1")
}

// restartOn 同 restartReady，就绪的 agent 是进程 proc。
func restartOn(t *testing.T, f *fixture, id, proc string) (*fixture, *agentConn) {
	t.Helper()
	f2 := f.restart()
	th, err := f2.s.get(f2.ctx, id)
	require.NoError(t, err)
	return f2, onProc(th, proc)
}

// countText 是 frames 里正文为 msg 的帧数（任何消息命令，含 steer）。
func countText(frames []string, msg string) int {
	n := 0
	for _, fr := range frames {
		var m struct{ Message string }
		if json.Unmarshal([]byte(fr), &m) == nil && m.Message == msg {
			n++
		}
	}
	return n
}

func onProc(th *thread, proc string) *agentConn {
	a := fakeAgent(16)
	attach(th, a, apigen.AgentStatusReady)
	th.mu.Lock()
	th.rxProc = proc
	th.mu.Unlock()
	return a
}

// 草稿已自动保存、点发送、agent 还没就绪时控制面重启：网页用同一个键重发，消息恰好送达一次，不能答「另一台设备已发出」。
// 连着发两条时，先发的那条也一样（发送记录不只留最近一条）。
func TestResendAfterRestartDelivers(t *testing.T) {
	for _, cmd := range []string{"prompt", "steer", "follow_up"} {
		t.Run(cmd, func(t *testing.T) {
			f, th := startingThread(t)
			f.putComposer(th.id, 0, "第一条", "devA")
			first := resendFrame(cmd, "第一条", 1, "devA")
			require.NoError(t, f.s.CommandKeyed(f.ctx, th.id, "resend-key-1", first, noReply))
			f.putComposer(th.id, 2, "第二条", "devA")
			second := resendFrame(cmd, "第二条", 3, "devA")
			require.NoError(t, f.s.CommandKeyed(f.ctx, th.id, "resend-key-2", second, noReply))

			f2, a := restartReady(t, f, th.id)
			f2.putComposer(th.id, 4, "重启后接着写的", "devA")
			require.NoError(t, f2.s.CommandKeyed(f2.ctx, th.id, "resend-key-1", first, noReply))
			require.NoError(t, f2.s.CommandKeyed(f2.ctx, th.id, "resend-key-2", second, noReply))
			// 断线再重连又发一次：不再下发
			require.NoError(t, f2.s.CommandKeyed(f2.ctx, th.id, "resend-key-1", first, noReply))
			frames := sent(a)
			assert.Equal(t, 1, countText(frames, "第一条"), "%v", frames)
			assert.Equal(t, 1, countText(frames, "第二条"), "%v", frames)
			assert.Equal(t, "重启后接着写的", f2.composer(th.id).Text, "重发不动草稿里的新输入")
		})
	}
}

// 真的由另一台设备发出：重启后仍拒绝，不重复下发。
func TestOtherDeviceStillRejectedAfterRestart(t *testing.T) {
	f, th := startingThread(t)
	f.putComposer(th.id, 0, "明天开会", "devA")
	require.NoError(t, f.s.CommandKeyed(f.ctx, th.id, "resend-key-1", resendFrame("prompt", "明天开会", 1, "devA"), noReply))
	f2, a := restartReady(t, f, th.id)
	for i, device := range []string{"devB", "devA"} { // devA：同一设备的另一个标签页，键不同
		err := f2.s.CommandKeyed(f2.ctx, th.id, fmt.Sprintf("other-key-%d", i), resendFrame("prompt", "明天开会", 1, device), noReply)
		requireCode(t, err, CodeDraftAlreadySent)
	}
	assert.Zero(t, countText(sent(a), "明天开会"))
}

// 升级前发出的没有键记录：认不出是不是同一条，答「无法确认」让网页把内容留住，不说成另一台设备已发出，也不下发。
func TestResendWithoutRecordIsUnconfirmed(t *testing.T) {
	f, th := startingThread(t)
	f.putComposer(th.id, 0, "升级前发的", "devA")
	frame := resendFrame("prompt", "升级前发的", 1, "devA")
	require.NoError(t, f.s.CommandKeyed(f.ctx, th.id, "resend-key-1", frame, noReply))
	require.NoError(t, f.st.Q.DeleteThreadSend(f.ctx, db.DeleteThreadSendParams{ThreadID: th.id, Key: "resend-key-1"}))
	f2, a := restartReady(t, f, th.id)
	requireCode(t, f2.s.CommandKeyed(f2.ctx, th.id, "resend-key-1", frame, noReply), CodeDraftSendUnconfirmed)
	assert.Zero(t, countText(sent(a), "升级前发的"))
}

// 命令没能受理：草稿还原，键的记录也撤掉；之后换一条命令发同一版，不会被当成已发出。
func TestRejectedSendLeavesNoRecord(t *testing.T) {
	f, th := startingThread(t)
	_, d := f.putComposer(th.id, 0, "带附件", "devA")
	bad := json.RawMessage(`{"type":"prompt","message":"带附件","orynAttachments":["att_missing"],"orynDraft":{"rev":1,"device":"devA","edited":false}}`)
	require.Error(t, f.s.CommandKeyed(f.ctx, th.id, "resend-key-1", bad, noReply))
	rows, err := f.st.Q.ListThreadSends(f.ctx, db.ListThreadSendsParams{ThreadID: th.id, Key: "resend-key-1", Rev: d.Rev})
	require.NoError(t, err)
	assert.Empty(t, rows)
	now := f.composer(th.id)
	assert.Equal(t, "带附件", now.Text)
	f2, a := restartReady(t, f, th.id)
	require.NoError(t, f2.s.CommandKeyed(f2.ctx, th.id, "resend-key-2", resendFrame("prompt", "带附件", now.Rev, "devA"), noReply))
	assert.Equal(t, 1, countText(sent(a), "带附件"))
}

// 消息已写给 agent、应答还没等到，控制面重启，网页重发。agent 还是同一个进程：再写一次，键相同，由 Core 去重
// （真实 Core 见 TestE2EResendReceivedRealOmp）；agent 也换了进程：收没收到无从确认，不写给新进程，应答带明确的错误码。
// 没有同步过草稿的消息（不带 orynDraft）一样。
func TestResendAfterWritten(t *testing.T) {
	plain := json.RawMessage(`{"type":"prompt","message":"写出过"}`)
	for name, frame := range map[string]json.RawMessage{"有草稿": resendFrame("prompt", "写出过", 1, "devA"), "没有草稿": plain} {
		for _, same := range []bool{true, false} {
			t.Run(fmt.Sprintf("%s/同一进程=%t", name, same), func(t *testing.T) {
				f := newFixture(t, Config{})
				th := f.thread(f.orb("ready"), StateIdle)
				a := onProc(th, "bootA.1")
				f.putComposer(th.id, 0, "写出过", "devA")
				require.NoError(t, f.s.CommandKeyed(f.ctx, th.id, "resend-key-1", frame, noReply))
				require.Equal(t, 1, countText(sent(a), "写出过"))

				proc := "bootA.1"
				if !same {
					proc = "bootA.2"
				}
				f2, a2 := restartOn(t, f, th.id, proc)
				var reply json.RawMessage
				require.NoError(t, f2.s.CommandKeyed(f2.ctx, th.id, "resend-key-1", frame, func(m json.RawMessage) { reply = m }))
				frames := sent(a2)
				if same {
					require.Equal(t, 1, countText(frames, "写出过"))
					assert.Contains(t, fmt.Sprint(frames), `"orynKey":"resend-key-1"`)
					assert.Nil(t, reply)
					return
				}
				assert.Zero(t, countText(frames, "写出过"), "可能已经执行过，不能写给新进程")
				var r struct{ Code string }
				require.NoError(t, json.Unmarshal(reply, &r))
				assert.Equal(t, CodeDraftSendUnconfirmed, r.Code)
			})
		}
	}
}
