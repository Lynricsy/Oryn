package threads

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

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

// restartOn 同 restartReady，就绪的 agent 是进程 proc。核对间隔调短：等的是结论，不是固定时长。
func restartOn(t *testing.T, f *fixture, id, proc string) (*fixture, *agentConn) {
	t.Helper()
	f2 := f.restart()
	f2.s.sendCheck = 5 * time.Millisecond
	th, err := f2.s.get(f2.ctx, id)
	require.NoError(t, err)
	return f2, onProc(th, proc, f2.s)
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

// onProc 接上进程 proc 的 agent 流；给了 ready 时走就绪流程（下发排着的消息）。
func onProc(th *thread, proc string, ready ...*Service) *agentConn {
	a := fakeAgent(64)
	attach(th, a, apigen.AgentStatusReady)
	th.mu.Lock()
	defer th.mu.Unlock()
	th.rxProc = proc
	for _, s := range ready {
		s.onReadyLocked(context.Background(), th)
	}
	return a
}

// lateReply 收下一条命令的应答：应答可能在后台才给出。
type lateReply chan json.RawMessage

func (r lateReply) fn(m json.RawMessage) { r <- m }

func (r lateReply) code(t *testing.T) string {
	t.Helper()
	select {
	case m := <-r:
		var v struct {
			Success bool
			Code    string
		}
		require.NoError(t, json.Unmarshal(m, &v))
		if v.Success {
			return "ok"
		}
		return v.Code
	case <-time.After(10 * time.Second):
		t.Fatal("没有等到应答")
		return ""
	}
}

// sendState 是一条消息在库里的状态与是否还留着正文。
func (f *fixture) sendState(threadID, key string) string {
	f.t.Helper()
	rows, err := f.st.Q.ListThreadSends(f.ctx, db.ListThreadSendsParams{ThreadID: threadID, Key: key, Rev: -1})
	require.NoError(f.t, err)
	if len(rows) == 0 {
		return ""
	}
	if rows[0].Frame != nil {
		return rows[0].State + "+正文"
	}
	return rows[0].State
}

// copies 是还给主人的正文（输入框上方的副本），按放回的先后。
func (f *fixture) copies(threadID string) []string {
	f.t.Helper()
	d, err := f.s.GetComposerDraft(f.ctx, threadID)
	require.NoError(f.t, err)
	out := []string{}
	for _, c := range d.Conflicts {
		out = append(out, c.Text)
	}
	return out
}

func (f *fixture) waitCopies(threadID string, want ...string) {
	f.t.Helper()
	require.EventuallyWithT(f.t, func(c *assert.CollectT) { assert.ElementsMatch(c, want, f.copies(threadID)) }, 10*time.Second, 5*time.Millisecond)
}

// abort 停止眼下的回合：先让 agent 报上回合标识，停止带着它。
func (f *fixture) abort(th *thread) {
	f.t.Helper()
	f.s.onFrame(f.ctx, th, th.orbID, []byte(`{"type":"oryn_turn","turn":"A"}`))
	require.NoError(f.t, f.s.Command(f.ctx, th.id, json.RawMessage(`{"type":"abort","orynTurn":"A"}`), noReply))
}

func (f *fixture) sendKeyed(threadID, key, frame string, reply func(json.RawMessage)) {
	f.t.Helper()
	require.NoError(f.t, f.s.CommandKeyed(f.ctx, threadID, key, json.RawMessage(frame), reply))
}

func promptText(msg string) string { return string(prompt(msg)) }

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
	assert.Equal(t, 1, countText(sent(a), "明天开会"), "只有续投的那一次")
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

// 消息已写给 agent、应答还没等到，控制面重启。agent 还是同一个进程：用同一个键再写一次，由 Core 去重（真实 Core 见
// TestE2EResendReceivedRealOmp）；换了进程：会话里有它就是送达了，没有就无法确认，不写给新进程，正文还给主人。网页这时用同一个键重发，
// 得到的是同一个结论，不会多写一次。没有同步过草稿的消息（不带 orynDraft）一样。
func TestResendAfterWritten(t *testing.T) {
	for name, frame := range map[string]string{"有草稿": string(resendFrame("prompt", "写出过", 1, "devA")), "没有草稿": promptText("写出过")} {
		for _, tc := range []struct{ how, proc, want string }{{"同一进程", "bootA.1", ""}, {"换了进程、会话里有", "bootA.2", "ok"}, {"换了进程、会话里没有", "bootA.2", CodeSendReturned}} {
			t.Run(name+"/"+tc.how, func(t *testing.T) {
				f := newFixture(t, Config{})
				th := f.thread(f.orb("ready"), StateIdle)
				a := onProc(th, "bootA.1")
				f.putComposer(th.id, 0, "写出过", "devA")
				f.sendKeyed(th.id, "resend-key-1", frame, noReply)
				require.Equal(t, 1, countText(sent(a), "写出过"))
				if tc.want == "ok" {
					f.userEntry(th.id, "u1", "写出过")
				}

				f2, a2 := restartOn(t, f, th.id, tc.proc)
				reply := make(lateReply, 4)
				f2.sendKeyed(th.id, "resend-key-1", frame, reply.fn)
				if tc.want == "" {
					frames := sent(a2)
					require.Equal(t, 1, countText(frames, "写出过"))
					assert.Contains(t, fmt.Sprint(frames), `"orynKey":"resend-key-1"`)
					assert.Empty(t, reply)
					return
				}
				assert.Equal(t, tc.want, reply.code(t))
				assert.Zero(t, countText(sent(a2), "写出过"), "可能已经执行过，不能写给新进程")
				if tc.want == "ok" {
					assert.Equal(t, sendDone, f2.sendState(th.id, "resend-key-1"))
					assert.Empty(t, f2.copies(th.id))
				} else {
					assert.Equal(t, sendReturned, f2.sendState(th.id, "resend-key-1"))
					assert.Equal(t, []string{"写出过"}, f2.copies(th.id))
				}

				// 再重启一次、再重发一次：结论不变，也不会多出一份
				f3, a3 := restartOn(t, f2, th.id, "bootA.3")
				err := f3.s.CommandKeyed(f3.ctx, th.id, "resend-key-1", json.RawMessage(frame), reply.fn)
				if tc.want == "ok" {
					require.NoError(t, err)
					assert.Equal(t, "ok", reply.code(t))
				} else {
					requireCode(t, err, CodeSendReturned)
					assert.Len(t, f3.copies(th.id), 1)
				}
				assert.Zero(t, countText(sent(a3), "写出过"))
			})
		}
	}
}

// Core 只在进程内记最近 512 个键：写出太久，或其后又写出很多条，就不能再指望它去重，按无法确认处理。
func TestResendBeyondCoreDedupe(t *testing.T) {
	for name, age := range map[string]func(f *fixture, id string){
		"太久": func(f *fixture, id string) {
			_, err := f.st.DB.Exec(`UPDATE thread_sends SET written_at = written_at - ?`, (resendWithin + time.Second).Milliseconds())
			require.NoError(f.t, err)
		},
		"其后太多条": func(f *fixture, id string) {
			_, err := f.st.DB.Exec(`WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM n WHERE i <= ?)
				INSERT INTO thread_sends (thread_id, key, rev, proc, written_at, created_at) SELECT ?, 'later-' || i, 0, 'bootA.1', s.written_at + 1, s.created_at
				FROM n, thread_sends AS s WHERE s.key = 'resend-key-1'`, resendNewer, id)
			require.NoError(f.t, err)
		},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t, Config{})
			th := f.thread(f.orb("ready"), StateIdle)
			onProc(th, "bootA.1")
			f.sendKeyed(th.id, "resend-key-1", promptText("写出过"), noReply)
			age(f, th.id)
			f2, a := restartReady(t, f, th.id)
			f2.waitCopies(th.id, "写出过")
			assert.Zero(t, countText(sent(a), "写出过"))
		})
	}
}

// 给子 agent 的插话：没写出过的续投；写出后换了进程，那个子 agent 已经不在，正文还给主人。
func TestResendSubagentSteer(t *testing.T) {
	f := newFixture(t, Config{})
	th := f.thread(f.orb("ready"), StateIdle)
	a := onProc(th, "bootA.1")
	frame := `{"type":"steer_subagent","subagentId":"Scout","message":"看这里"}`
	f.sendKeyed(th.id, "resend-key-1", frame, noReply)
	require.Equal(t, 1, countText(sent(a), "看这里"))
	f2, a2 := restartOn(t, f, th.id, "bootA.2")
	reply := make(lateReply, 1)
	f2.sendKeyed(th.id, "resend-key-1", frame, reply.fn)
	assert.Equal(t, CodeSendReturned, reply.code(t))
	assert.Zero(t, countText(sent(a2), "看这里"))
	assert.Equal(t, []string{"看这里"}, f2.copies(th.id))

	// 控制面没有重启，进程在它到达之前就退出了：确定没有送到，同样不交给下一个进程里同名的子 agent
	th2, err := f2.s.get(f2.ctx, th.id)
	require.NoError(t, err)
	f2.sendKeyed(th.id, "resend-key-2", `{"type":"steer_subagent","subagentId":"Scout","message":"没送到"}`, noReply)
	for _, fr := range sent(a2) {
		if countText([]string{fr}, "没送到") == 1 {
			f2.respondErr(th2, fr, undeliveredError)
		}
	}
	f2.waitCopies(th.id, "看这里", "没送到")
	assert.Zero(t, countText(sent(onProc(th2, "bootA.3", f2.s)), "没送到"))
}

// 消息带的图后来打了码、控制面又重启：原图不再写出。没写出过的去掉那张图后续投一次；写给过 agent 的用同一个键再写时也已去图。
func TestResendWithheldImage(t *testing.T) {
	for _, written := range []bool{true, false} {
		t.Run(fmt.Sprintf("写出过=%t", written), func(t *testing.T) {
			f := newFixture(t, Config{})
			th := f.thread(f.orb("ready"), StateIdle)
			if written {
				onProc(th, "bootA.1")
			} else {
				th.mu.Lock()
				th.agentStatus, th.starting = apigen.AgentStatusStarting, true
				th.mu.Unlock()
			}
			f.attachment(attShot, &th.id)
			f.attachment(attPlain, &th.id)
			f.sendKeyed(th.id, "resend-key-1", `{"type":"prompt","message":"看图","images":[{"type":"image","mimeType":"image/png","data":"aGk=","orynRef":"`+attShot+`"},{"type":"image","mimeType":"image/png","data":"eW8=","orynRef":"`+attPlain+`"}]}`, noReply)
			f.s.recallWait = 0
			_, err := f.setWithheld(th.id, false, []string{attShot}, []string{"m1"})
			require.NoError(t, err)

			f2, a := restartReady(t, f, th.id)
			// 就绪后先问 Core 的排队区（撤回断连期间打的码），答复之后才放行
			var got string
			require.Eventually(t, func() bool {
				for _, fr := range sent(a) {
					if strings.Contains(fr, `"get_queue"`) {
						th2, err := f2.s.get(f2.ctx, th.id)
						require.NoError(t, err)
						f2.respond(th2, fr, true, `{"steering":[],"followUp":[]}`)
					}
					if strings.Contains(fr, "看图") {
						got = fr
					}
				}
				return got != ""
			}, 10*time.Second, 5*time.Millisecond)
			assert.NotContains(t, got, "aGk=")
			assert.Contains(t, got, "eW8=", "无关的图照常")
			assert.Contains(t, got, `"orynKey":"resend-key-1"`)
			require.NoError(t, f2.s.CommandKeyed(f2.ctx, th.id, "resend-key-1", prompt("看图"), noReply))
			assert.Zero(t, countText(sent(a), "看图"))
		})
	}
}

// 搬迁期间暂存的消息本来就在库里，重启后网页又重发：两份带同一个键、写给同一个进程，由 Core 去重。
func TestResendWhileHeld(t *testing.T) {
	f := newFixture(t, Config{})
	orb := f.orb("ready")
	th := f.thread(orb, StateIdle)
	onProc(th, "bootA.1")
	op := f.startSwap(orb)
	frame := json.RawMessage(`{"type":"prompt","message":"搬迁时发的"}`)
	require.NoError(t, f.s.CommandKeyed(f.ctx, th.id, "resend-key-1", frame, noReply))
	f2, a := restartOn(t, f, th.id, "bootB.1")
	require.NoError(t, f2.s.CommandKeyed(f2.ctx, th.id, "resend-key-1", frame, noReply))
	th2, err := f2.s.get(f2.ctx, th.id)
	require.NoError(t, err)
	f2.releaseNow(th2, op)
	frames := sent(a)
	require.NotZero(t, countText(frames, "搬迁时发的"))
	for _, fr := range frames {
		if countText([]string{fr}, "搬迁时发的") > 0 {
			assert.Contains(t, fr, `"orynKey":"resend-key-1"`)
		}
	}
}

// 控制面重启后，新流一接上就写出重发的那条，随后流开头才声明丢过帧：丢的是更早的帧，这条的应答还会来，不动它。
// 写在更早的流上、应答确实丢了的，用同一个键再问一次 Core。
func TestResendBeforeStreamDeclaresLoss(t *testing.T) {
	f := newFixture(t, Config{})
	th := f.thread(f.orb("ready"), StateIdle)
	onProc(th, "bootA.1")
	f.sendKeyed(th.id, "resend-key-1", promptText("写出过"), noReply)
	f2, a := restartReady(t, f, th.id)
	th2, err := f2.s.get(f2.ctx, th.id)
	require.NoError(t, err)
	reply := make(lateReply, 1)
	f2.sendKeyed(th.id, "resend-key-1", promptText("写出过"), reply.fn)
	require.Equal(t, 1, countText(sent(a), "写出过"))
	f2.s.onFramesLost(f2.ctx, th2)
	assert.Zero(t, countText(sent(a), "写出过"))

	b := onProc(th2, "bootA.1") // 又换了一条流，这回应答真的丢了
	f2.s.onFramesLost(f2.ctx, th2)
	frames := sent(b)
	require.Equal(t, 1, countText(frames, "写出过"))
	assert.Empty(t, reply)
	for _, fr := range frames {
		if countText([]string{fr}, "写出过") == 1 {
			f2.respond(th2, fr, true, `{"agentInvoked":true}`)
		}
	}
	assert.Equal(t, "ok", reply.code(t))
}

// 页面已经关掉：重启前没写出过的消息照受理顺序各送达一次，不需要网页重发；附件随后投递，仍排在原来的位置。
func TestQueuedSurvivesRestartWithoutPage(t *testing.T) {
	f, th := startingThread(t)
	deliver := &stubAttachments{deliver: func(_ context.Context, ids []string) ([]DeliveredAttachment, error) {
		return []DeliveredAttachment{{ID: ids[0], Path: "/" + ids[0]}}, nil
	}}
	f.s.SetAttachments(deliver)
	f.attachment(attPlain, nil)
	f.sendKeyed(th.id, "queued-key-1", promptText("一"), noReply)
	f.sendKeyed(th.id, "queued-key-2", `{"type":"follow_up","message":"二","orynAttachments":["`+attPlain+`"]}`, noReply)
	f.sendKeyed(th.id, "queued-key-3", promptText("三"), noReply)
	_, err := f.s.Deliver(f.ctx, th.id, AutoMessage{Text: "四", Tag: "gen-1"}, nil)
	require.NoError(t, err)
	stale, err := f.st.Q.ListUnboundAttachmentsBefore(f.ctx, 10)
	require.NoError(t, err)
	assert.Empty(t, stale, "排着的消息还要用的附件不能清掉")

	f2 := f.restart()
	f2.s.SetAttachments(deliver)
	th2, err := f2.s.get(f2.ctx, th.id)
	require.NoError(t, err)
	a := onProc(th2, "bootA.1", f2.s)
	var texts, frames []string
	require.Eventually(t, func() bool {
		for _, fr := range sent(a) {
			if typ, _, _ := frameHeader(json.RawMessage(fr)); messageCommands[typ] {
				frames, texts = append(frames, fr), append(texts, strings.SplitN(frameText([]byte(fr)), "\n", 2)[0])
			}
		}
		return len(texts) == 4
	}, 10*time.Second, 5*time.Millisecond)
	assert.Equal(t, []string{"一", "二", "三", "四"}, texts)
	assert.Contains(t, frames[1], "/"+attPlain)

	// 收下、读到之后不再续投
	for i, fr := range frames {
		f2.respond(th2, fr, true, `{"agentInvoked":true}`)
		f2.s.onFrame(f2.ctx, th2, th2.orbID, userStart(t, frameText([]byte(frames[i]))))
	}
	assert.Equal(t, sendDone, f2.sendState(th.id, "queued-key-2"))
	open, err := f2.st.Q.ListOpenThreadSends(f2.ctx, th.id)
	require.NoError(t, err)
	assert.Empty(t, open)
}

func userStart(t *testing.T, text string) []byte {
	t.Helper()
	b, err := json.Marshal(map[string]any{"type": "message_start", "message": map[string]any{"role": "user", "content": []map[string]any{{"type": "text", "text": text}}}})
	require.NoError(t, err)
	return b
}

// agent 收下的消息可能还在它内存里排着：进程退出时会话里没有的还给主人，读到过的不提示。正文相同的两条各算各的。
func TestAcceptedLostWithProcess(t *testing.T) {
	f := newFixture(t, Config{})
	f.s.sendCheck = 5 * time.Millisecond
	th := f.thread(f.orb("ready"), StateIdle)
	a := onProc(th, "bootA.1")
	for i, text := range []string{"相同", "相同", "读到了"} {
		f.sendKeyed(th.id, fmt.Sprintf("accept-key-%d", i), promptText(text), noReply)
	}
	for _, fr := range sent(a) {
		f.respond(th, fr, true, `{"agentInvoked":true}`)
	}
	assert.Equal(t, "accepted+正文", f.sendState(th.id, "accept-key-0"), "收下不等于读到")
	f.s.onFrame(f.ctx, th, th.orbID, userStart(t, "读到了"))
	assert.Equal(t, sendDone, f.sendState(th.id, "accept-key-2"))
	f.userEntry(th.id, "u1", "相同")
	f.crashExit(th, 1)
	f.waitCopies(th.id, "相同")
	require.Eventually(t, func() bool { return f.sendState(th.id, "accept-key-0") == sendDone }, 10*time.Second, 5*time.Millisecond)
	assert.Equal(t, sendReturned, f.sendState(th.id, "accept-key-1"))
}

// 收下消息的进程没了，而会话记录正在整文件重发、那一条还没重发到：不下结论。重发到了就是送达，不还给主人；重发完也没有的才还。
func TestLostWithProcessWaitsForResentFile(t *testing.T) {
	f := newFixture(t, Config{})
	f.s.sendCheck = 5 * time.Millisecond
	th := f.thread(f.orb("ready"), StateIdle)
	a := onProc(th, "bootA.1")
	for i, text := range []string{"读到了", "没读到"} {
		f.sendKeyed(th.id, fmt.Sprintf("resent-key-%d", i), promptText(text), noReply)
	}
	for _, fr := range sent(a) {
		f.respond(th, fr, true, `{"agentInvoked":true}`)
	}
	f.userEntry(th.id, "u1", "读到了")
	raw, err := json.Marshal(apigen.LinkCtlEntriesResetParams{ThreadID: th.id, File: "s.jsonl"})
	require.NoError(t, err)
	f.s.onReset(f.ctx, th.orbID, raw)
	f.crashExit(th, 1)
	time.Sleep(100 * time.Millisecond) // 十几次核对都不能下结论
	assert.Empty(t, f.copies(th.id))
	assert.Equal(t, "accepted+正文", f.sendState(th.id, "resent-key-0"))

	f.userEntry(th.id, "u1", "读到了")
	f.s.onResetDone(f.ctx, th.orbID, raw)
	f.waitCopies(th.id, "没读到")
	assert.Equal(t, sendDone, f.sendState(th.id, "resent-key-0"))
}

// 会话静止说明 agent 的队列空了：收下的都执行过。之后进程退出不再提示。
func TestAcceptedDoneWhenSettled(t *testing.T) {
	f := newFixture(t, Config{})
	th := f.thread(f.orb("ready"), StateIdle)
	a := onProc(th, "bootA.1")
	f.sendKeyed(th.id, "accept-key-1", promptText("/展开成别的正文"), noReply)
	f.respond(th, sent(a)[0], true, `{"agentInvoked":true}`)
	f.s.onFrame(f.ctx, th, th.orbID, []byte(`{"type":"session_settled"}`))
	assert.Equal(t, sendDone, f.sendState(th.id, "accept-key-1"))
}

// 主人从 agent 的排队区移走的不再提示；改过的，还给主人的是改后的正文。
func TestOwnerQueueChanges(t *testing.T) {
	f := newFixture(t, Config{})
	f.s.sendCheck = 5 * time.Millisecond
	rec := &noticeRec{}
	f.s.SetSink(rec)
	th := f.thread(f.orb("ready"), StateIdle)
	a := onProc(th, "bootA.1")
	for i, text := range []string{"不要了", "改之前", "没动"} {
		f.sendKeyed(th.id, fmt.Sprintf("queue-key-%d", i), promptText(text), noReply)
	}
	for _, fr := range sent(a) {
		f.respond(th, fr, true, `{"agentInvoked":true}`)
	}
	f.s.onFrame(f.ctx, th, th.orbID, []byte(`{"type":"queue_update","steering":[{"id":"q2","text":"改之前"}],"followUp":[{"id":"q1","text":"不要了"},{"id":"q3","text":"没动"}]}`))
	require.NoError(t, f.s.Command(f.ctx, th.id, json.RawMessage(`{"type":"queue_remove","queueId":"q1"}`), noReply))
	require.NoError(t, f.s.Command(f.ctx, th.id, json.RawMessage(`{"type":"queue_edit","queueId":"q2","text":"改之后"}`), noReply))
	for _, fr := range sent(a) {
		f.respond(th, fr, true, `null`)
	}
	assert.Equal(t, sendDone, f.sendState(th.id, "queue-key-0"))
	assert.Equal(t, []string{`{"queueIds":["q1"],"type":"queue_removed"}`}, rec.removed(), "只有移走的才推给页面")
	f.crashExit(th, 1)
	f.waitCopies(th.id, "改之后", "没动")
}

// 命令到达之前进程已经退出：确定没有执行过，自动排给下一个进程，不必主人动手。
func TestUndeliveredGoesToNextProcess(t *testing.T) {
	f := newFixture(t, Config{})
	th := f.thread(f.orb("ready"), StateIdle)
	a := onProc(th, "bootA.1")
	reply := make(lateReply, 1)
	f.sendKeyed(th.id, "undeliv-key-1", promptText("没到"), reply.fn)
	f.sendKeyed(th.id, "undeliv-key-2", promptText("后一条"), noReply)
	first := sent(a)
	f.respondErr(th, first[1], undeliveredError)
	f.respondErr(th, first[0], undeliveredError)
	assert.Empty(t, reply)
	assert.Equal(t, "queued+正文", f.sendState(th.id, "undeliv-key-1"))
	f.crashExit(th, 1)
	b := onProc(th, "bootA.2", f.s)
	var got []string
	for _, fr := range sent(b) {
		if typ, _, _ := frameHeader(json.RawMessage(fr)); typ == "prompt" {
			got = append(got, frameText([]byte(fr)))
		}
	}
	assert.Equal(t, []string{"没到", "后一条"}, got)
}

// agent 明确拒绝：页面还开着就由页面放回输入框，关掉了就留一份在输入框上方。
func TestRefusedAfterAccept(t *testing.T) {
	for _, open := range []bool{true, false} {
		t.Run(fmt.Sprintf("页面开着=%t", open), func(t *testing.T) {
			f := newFixture(t, Config{})
			th := f.thread(f.orb("ready"), StateIdle)
			a := onProc(th, "bootA.1")
			conn, closePage := context.WithCancel(f.ctx)
			defer closePage()
			require.NoError(t, f.s.CommandKeyed(conn, th.id, "refuse-key-1", prompt("被拒"), noReply))
			if !open {
				closePage()
			}
			f.respondErr(th, sent(a)[0], "no model configured")
			if open {
				assert.Equal(t, sendReturned, f.sendState(th.id, "refuse-key-1"))
				assert.Empty(t, f.copies(th.id))
				return
			}
			f.waitCopies(th.id, "被拒")
		})
	}
}

// 重启后线程已归档：排着的不再发送，正文还给主人。
func TestArchivedThreadReturnsQueued(t *testing.T) {
	f, th := startingThread(t)
	f.sendKeyed(th.id, "archive-key-1", promptText("还没发"), noReply)
	_, err := f.st.DB.Exec(`UPDATE threads SET archived_at = 1 WHERE id = ?`, th.id)
	require.NoError(t, err)
	f2, a := restartReady(t, f, th.id)
	f2.waitCopies(th.id, "还没发")
	assert.Zero(t, countText(sent(a), "还没发"))
}

type gateCoordinator struct {
	Coordinator
	allow bool
}

func (g gateCoordinator) MayResume(context.Context, string, string, string) bool { return g.allow }

// 协调者派发的消息：重启后续投并照常结算；送不到（发起方没有权限了、无法确认）时按失败结算，协调者不会一直等。
// 自己等应答的发起方（收件箱、定时、GitHub）重启后会自己重投，这里不再存一份。
func TestAutoDeliverySurvivesRestart(t *testing.T) {
	for name, tc := range map[string]struct {
		written, allow bool
		want           string
	}{"没写出过": {false, true, ""}, "没有权限了": {false, false, returnError[returnForbidden]}, "写出后换了进程": {true, true, "?"}} {
		t.Run(name, func(t *testing.T) {
			f, th := startingThread(t)
			if tc.written {
				onProc(th, "bootA.1")
				th.mu.Lock()
				th.starting = false
				th.mu.Unlock()
			}
			_, err := f.s.Deliver(f.ctx, th.id, AutoMessage{Text: "派活", Tag: "gen-1"}, nil)
			require.NoError(t, err)
			_, err = f.s.Deliver(f.ctx, th.id, AutoMessage{Text: "自己会重投", Tag: "gen-2"}, func(error) {})
			require.NoError(t, err)

			f2 := f.restart()
			f2.s.sendCheck = 5 * time.Millisecond
			o := &recObserver{}
			f2.s.AddObserver(o)
			f2.s.SetCoordinator(gateCoordinator{allow: tc.allow})
			th2, err := f2.s.get(f2.ctx, th.id)
			require.NoError(t, err)
			a := onProc(th2, "bootA.2", f2.s)
			frames := sent(a)
			assert.Zero(t, countText(frames, "自己会重投"))
			if tc.want == "" {
				require.Equal(t, 1, countText(frames, "派活"))
				return
			}
			assert.Zero(t, countText(frames, "派活"))
			require.Eventually(t, func() bool { return len(o.turnEvents()) == 1 }, 10*time.Second, 5*time.Millisecond)
			want := TurnEvent{ThreadID: th.id, Tag: "gen-1", Status: TurnError, Error: tc.want, NotRun: true}
			if tc.written { // 不知道执行没有，不算失败
				want = TurnEvent{ThreadID: th.id, Tag: "gen-1", Status: TurnUnknown}
			}
			assert.Equal(t, want, o.turnEvents()[0])
			assert.Empty(t, f2.copies(th.id), "主人没有写过它")
		})
	}
}

// 启动时没有人打开线程，排着消息的也要唤醒。
func TestResumeSendsWakesThread(t *testing.T) {
	f := newFixture(t, Config{})
	th := f.thread(f.orb("ready"), StateIdle)
	th.mu.Lock()
	th.agentStatus, th.starting = apigen.AgentStatusStarting, true
	th.mu.Unlock()
	f.sendKeyed(th.id, "wake-key-1", promptText("醒来再发"), noReply)
	f.setOrbState(th.orbID, "stopped")
	f2 := f.restart()
	f2.s.ResumeSends()
	select {
	case id := <-f2.orbs.wakes:
		assert.Equal(t, th.orbID, id)
	case <-time.After(10 * time.Second):
		t.Fatal("没有唤醒")
	}
}

// 收下消息的进程随 orb 一起没了，线程之后也没有再启动：不等下一次启动，直接核对并还给主人。
func TestWrittenReturnedWhenOrbGone(t *testing.T) {
	f := newFixture(t, Config{})
	th := f.thread(f.orb("ready"), StateIdle)
	onProc(th, "bootA.1")
	f.sendKeyed(th.id, "gone-key-1", promptText("写出过"), noReply)
	f.setOrbState(th.orbID, "stopped")
	f2 := f.restart()
	f2.s.sendCheck = 5 * time.Millisecond
	f2.s.ResumeSends()
	f2.waitCopies(th.id, "写出过")
}

// orb 冻结着：进程还在，不下结论。
func TestWrittenKeptWhileFrozen(t *testing.T) {
	f := newFixture(t, Config{})
	th := f.thread(f.orb("ready"), StateIdle)
	onProc(th, "bootA.1")
	f.sendKeyed(th.id, "frozen-key-1", promptText("写出过"), noReply)
	f.setOrbState(th.orbID, "frozen")
	f2 := f.restart()
	f2.s.sendCheck = time.Millisecond
	th2, err := f2.s.get(f2.ctx, th.id)
	require.NoError(t, err)
	time.Sleep(50 * time.Millisecond) // 几十次核对都不能下结论
	assert.Equal(t, "written+正文", f2.sendState(th.id, "frozen-key-1"))
	a := onProc(th2, "bootA.1", f2.s)
	assert.Zero(t, countText(sent(a), "写出过"), "冻结途中不写")
}

// 控制面重启后只为主人还在等的消息叫醒 orb，别的还给主人并说明原因，一次也不叫醒。
func TestResumeOnlyWhatOwnerWaitsFor(t *testing.T) {
	event := func(f *fixture, orb, to, reason string, at time.Duration) {
		t.Helper()
		_, err := f.st.DB.Exec(`INSERT INTO orb_events (orb_id, ts, from_state, to_state, detail) VALUES (?, ?, 'ready', ?, ?)`,
			orb, time.Now().Add(at).UnixMilli(), to, `{"reason":"`+reason+`"}`)
		require.NoError(t, err)
	}
	age := func(f *fixture, d time.Duration) {
		t.Helper()
		_, err := f.st.DB.Exec(`UPDATE thread_sends SET created_at = ?`, time.Now().Add(-d).UnixMilli())
		require.NoError(t, err)
	}
	for name, tc := range map[string]struct {
		before func(f *fixture, th *thread) // 控制面停下之前或停机期间发生的事
		state  string
		why    returnReason // 空 = 照常续投
	}{
		"照常":           {state: "stopped"},
		"因空闲停下":        {before: func(f *fixture, th *thread) { event(f, th.orbID, "stopping", "idle", time.Second) }, state: "stopped"},
		"主人先停的机器再发的消息": {before: func(f *fixture, th *thread) { event(f, th.orbID, "stopping", "manual", -time.Minute) }, state: "stopped"},
		"主人停过又叫醒了": {before: func(f *fixture, th *thread) {
			event(f, th.orbID, "stopping", "manual", time.Second)
			event(f, th.orbID, "waking", "", 2*time.Second)
			event(f, th.orbID, "stopping", "idle", 3*time.Second)
		}, state: "stopped"},
		"发出之后主人停了机器": {before: func(f *fixture, th *thread) { event(f, th.orbID, "stopping", "manual", time.Second) }, state: "stopped", why: returnStopped},
		"主人冻结后又因空闲停机": {before: func(f *fixture, th *thread) {
			event(f, th.orbID, "freezing", "manual", time.Second)
			event(f, th.orbID, "stopping", "idle", 2*time.Second)
		}, state: "stopped", why: returnStopped},
		"box 停着": {before: func(f *fixture, th *thread) { f.orbs.boxStopped = map[string]bool{th.orbID: true} }, state: "stopped", why: returnStopped},
		"发出之后清空了排队": {before: func(f *fixture, th *thread) {
			require.NoError(t, f.s.Command(f.ctx, th.id, json.RawMessage(`{"type":"queue_clear"}`), nil))
		}, state: "stopped", why: returnStopped},
		"线程已归档": {before: func(f *fixture, th *thread) {
			_, err := f.st.DB.Exec(`UPDATE threads SET archived_at = 1 WHERE id = ?`, th.id)
			require.NoError(t, err)
		}, state: "stopped", why: returnArchived},
		"机器已删除": {before: func(f *fixture, th *thread) {
			_, err := f.st.DB.Exec(`UPDATE threads SET orb_id = NULL WHERE id = ?`, th.id)
			require.NoError(t, err)
		}, state: "stopped", why: returnNoOrb},
		"机器正在删除":   {state: "deleting", why: returnNoOrb},
		"机器起不来":    {state: "failed", why: returnFailed},
		"放了 59 分钟": {before: func(f *fixture, th *thread) { age(f, 59*time.Minute) }, state: "stopped"},
		"放了 61 分钟": {before: func(f *fixture, th *thread) { age(f, 61*time.Minute) }, state: "stopped", why: returnExpired},
	} {
		t.Run(name, func(t *testing.T) {
			f, th := startingThread(t)
			f.sendKeyed(th.id, "verdict-key-1", promptText("排着的"), noReply)
			if tc.before != nil {
				tc.before(f, th)
			}
			f.setOrbState(th.orbID, tc.state)
			f2 := f.restart()
			for len(f2.orbs.wakes) > 0 {
				<-f2.orbs.wakes
			}
			f2.s.ResumeSends()
			if tc.why == "" {
				select {
				case id := <-f2.orbs.wakes:
					assert.Equal(t, th.orbID, id)
				case <-time.After(10 * time.Second):
					t.Fatal("没有叫醒")
				}
				assert.Empty(t, f2.copies(th.id))
				return
			}
			f2.waitCopies(th.id, "排着的")
			d, err := f2.s.GetComposerDraft(f2.ctx, th.id)
			require.NoError(t, err)
			assert.True(t, strings.HasSuffix(d.Conflicts[0].Device, "-"+string(tc.why)), d.Conflicts[0].Device)
			f2.s.Close() // 后台都结束了再数
			assert.Empty(t, f2.orbs.wakes)
		})
	}
}

// 停下之后又发的那条照常续投，停下之前排着的不再送。
func TestStopOnlyHoldsEarlierMessages(t *testing.T) {
	f, th := startingThread(t)
	f.sendKeyed(th.id, "stop-key-1", promptText("停之前"), noReply)
	require.NoError(t, f.s.Command(f.ctx, th.id, json.RawMessage(`{"type":"queue_clear"}`), nil))
	f.sendKeyed(th.id, "stop-key-2", promptText("停之后"), noReply)
	f2, a := restartReady(t, f, th.id)
	f2.waitCopies(th.id, "停之前")
	frames := sent(a)
	assert.Zero(t, countText(frames, "停之前"))
	assert.Equal(t, 1, countText(frames, "停之后"))
}

// 一次次重启又一次次叫不醒：叫醒满次数后还给主人，不再叫醒。
func TestResumeGivesUp(t *testing.T) {
	f, th := startingThread(t)
	f.sendKeyed(th.id, "retry-key-1", promptText("叫不醒"), noReply)
	f.setOrbState(th.orbID, "stopped")
	for i := range maxResumes {
		f.setOrbState(th.orbID, "stopped") // 上次没起来，又停了
		f = f.restart()
		for len(f.orbs.wakes) > 0 {
			<-f.orbs.wakes
		}
		f.s.ResumeSends()
		select {
		case <-f.orbs.wakes:
		case <-time.After(10 * time.Second):
			t.Fatalf("第 %d 次没有叫醒", i+1)
		}
	}
	f.setOrbState(th.orbID, "stopped")
	f = f.restart()
	f.s.ResumeSends()
	f.waitCopies(th.id, "叫不醒")
	f.s.Close()
	assert.Empty(t, f.orbs.wakes)
}

// 很多线程都有没送达的消息时，同时叫醒的不超过 resumeParallel 个；一个就绪了才轮到下一个，最后都轮到。
func TestResumeLimitsParallelWakes(t *testing.T) {
	f, _ := startingThread(t)
	const n = resumeParallel*2 + 1
	byOrb := map[string]string{}
	for i := range n {
		th := f.thread(f.orb("ready"), StateIdle)
		th.mu.Lock()
		th.agentStatus, th.starting = apigen.AgentStatusStarting, true
		th.mu.Unlock()
		f.sendKeyed(th.id, fmt.Sprintf("many-key-%d", i), promptText("排着的"), noReply)
		f.setOrbState(th.orbID, "stopped")
		byOrb[th.orbID] = th.id
	}
	f2 := f.restart()
	for len(f2.orbs.wakes) > 0 {
		<-f2.orbs.wakes
	}
	f2.s.cfg.ProvisionTimeout = time.Minute
	f2.s.ResumeSends()
	next := func() string {
		select {
		case id := <-f2.orbs.wakes:
			return id
		case <-time.After(10 * time.Second):
			t.Fatal("没有轮到下一个")
			return ""
		}
	}
	var up []string
	for range resumeParallel {
		up = append(up, next())
	}
	time.Sleep(300 * time.Millisecond)
	require.Empty(t, f2.orbs.wakes, "没有就绪之前不叫醒更多的")
	for done := resumeParallel; len(up) > 0; {
		orb := up[0]
		up = up[1:]
		th, err := f2.s.get(f2.ctx, byOrb[orb])
		require.NoError(t, err)
		f2.setOrbState(orb, "ready")
		f2.s.applyOrbState(orb, orbStateReady, 1<<40, false)
		onProc(th, "bootA.1", f2.s)
		if done < n {
			up = append(up, next())
			done++
		}
	}
}

// 升级之前的发送记录没有正文，旧版本放出的暂持帧不知道放了多久：都不当成等着送达的消息。
func TestUpgradeResumesNothing(t *testing.T) {
	f, th := startingThread(t)
	_, err := f.st.DB.Exec(`INSERT INTO thread_sends (thread_id, key, rev, proc, written_at, created_at) VALUES (?, 'old-key-1', 1, '', 0, ?)`, th.id, time.Now().UnixMilli())
	require.NoError(t, err)
	_, err = f.st.DB.Exec(`UPDATE threads SET startup_frames = ? WHERE id = ?`,
		encodeStartup([]json.RawMessage{mustSetKeys(prompt("旧版放出的"), map[string]any{orynHeldKey: false, orynHoldIDKey: "hld_old"})}), th.id)
	require.NoError(t, err)
	f.setOrbState(th.orbID, "stopped")
	f2 := f.restart()
	for len(f2.orbs.wakes) > 0 {
		<-f2.orbs.wakes
	}
	f2.s.ResumeSends()
	_, err = f2.s.get(f2.ctx, th.id)
	require.NoError(t, err)
	f2.waitCopies(th.id, "旧版放出的")
	f2.s.Close()
	assert.Empty(t, f2.orbs.wakes)
}

// 写出了、应答丢了的消息，会话里先出现了它：记录随之结清，等着应答的重发也要得到答复，否则网页一直停在「发送中」。
func TestTakenAnswersWaitingResend(t *testing.T) {
	f := newFixture(t, Config{})
	th := f.thread(f.orb("ready"), StateIdle)
	onProc(th, "bootA.1")
	f.sendKeyed(th.id, "taken-key-1", promptText("读到了"), noReply)
	require.Equal(t, sendWritten+"+正文", f.sendState(th.id, "taken-key-1"))

	f2 := f.restart()
	th2, err := f2.s.get(f2.ctx, th.id)
	require.NoError(t, err)
	onProc(th2, "bootA.1") // 流先接上，还没走就绪流程
	reply := make(lateReply, 2)
	require.NoError(t, f2.s.CommandKeyed(f2.ctx, th.id, "taken-key-1", json.RawMessage(promptText("读到了")), reply.fn))
	f2.s.onFrame(f2.ctx, th2, th2.orbID, []byte(`{"type":"message_start","message":{"role":"user","content":"读到了"}}`))
	assert.Equal(t, sendDone, f2.sendState(th.id, "taken-key-1"))
	assert.Equal(t, "ok", reply.code(t))
}

// Core 收下之后、还没排进队列就被中止丢掉的消息：正文还给主人，不再把文字另外塞进开着的输入框；扩展自己改编辑器的帧照常转发。
func TestDroppedByCoreGivenBack(t *testing.T) {
	f := newFixture(t, Config{})
	th := f.thread(f.orb("ready"), StateIdle)
	a := onProc(th, "bootA.1")
	f.sendKeyed(th.id, "drop-key-1", promptText("被丢掉"), noReply)
	f.respond(th, sent(a)[0], true, `{"agentInvoked":true}`)
	editor := func(text string) bool {
		th.mu.Lock()
		defer th.mu.Unlock()
		b, _ := json.Marshal(map[string]any{"type": "extension_ui_request", "id": "1", "method": "set_editor_text", "text": text, "prepend": true})
		return f.s.takeBackDroppedLocked(th, b)
	}
	f.abort(th)
	assert.False(t, editor("扩展写的"))
	assert.True(t, editor("被丢掉"))
	f.waitCopies(th.id, "被丢掉")
	assert.Equal(t, sendReturned, f.sendState(th.id, "drop-key-1"))
	assert.False(t, editor("被丢掉"), "只还一份")
}

// 开始之前就被 Core 拒绝：没有可用的模型时，Core 先答成功、把文字交还编辑器，再以同一个 id 答失败并发 prompt_result，不发
// agent_start（真实 Core 抓到的次序）；到了花费上限时不答失败，agentInvoked 还是 true。线程停在出错，正文带着原因还给主人，
// 之后还能接着发、冻结环境。
func TestNotStartedStopsThread(t *testing.T) {
	const noModel = `No model selected.\n\nUse /login, set an API key environment variable, or create /x/agent.db`
	for name, tc := range map[string]struct{ refuse, result, why string }{
		"没有模型": {`{"type":"response","id":%q,"command":"prompt","success":false,"error":"` + noModel + `"}`,
			`{"type":"prompt_result","id":%q,"agentInvoked":false,"status":"error","sessionSettled":true,"error":{"message":"` + noModel + `","retryable":false}}`, "-nomodel"},
		"花费上限": {"", `{"type":"prompt_result","id":%q,"agentInvoked":true,"status":"error","error":{"code":"cost_cap","message":"cost cap reached"}}`, "-failed"},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t, Config{})
			th := f.thread(f.orb("ready"), StateIdle)
			a := onProc(th, "bootA.1")
			f.sendKeyed(th.id, "refused-key-1", promptText("第一条"), noReply)
			written := sent(a)[0]
			id := idOf(t, written)
			f.respond(th, written, true, `{}`)
			f.s.onFrame(f.ctx, th, th.orbID, []byte(`{"type":"extension_ui_request","id":"u","method":"set_editor_text","text":"第一条","prepend":true}`))
			for _, frame := range []string{tc.refuse, tc.result} {
				if frame != "" {
					f.s.onFrame(f.ctx, th, th.orbID, fmt.Appendf(nil, frame, id))
				}
			}
			f.waitCopies(th.id, "第一条")
			assert.Equal(t, sendReturned, f.sendState(th.id, "refused-key-1"))
			copies, err := f.st.Q.ListThreadComposerConflicts(f.ctx, th.id)
			require.NoError(t, err)
			require.Len(t, copies, 1)
			assert.Contains(t, copies[0].Device, tc.why)
			th.mu.Lock()
			defer th.mu.Unlock()
			assert.Equal(t, StateError, th.state)
			assert.True(t, th.live.Quiescent())
			assert.True(t, th.resettle, "向 Core 核对静止，环境才能冻结")
		})
	}
}

// 还在准备（转码图片、压缩上下文）时被停下：真实 Core 只发 aborted 的 prompt_result，没有 agent_start、agent_end 与 session_settled。
// 没有回合在跑就回到空闲；后面还有一条在准备、或已经有回合在跑时，仍是运行中。
func TestStoppedWhilePreparingReturnsToIdle(t *testing.T) {
	const aborted = `{"type":"prompt_result","id":%q,"agentInvoked":true,"status":"aborted","sessionSettled":%t}`
	for name, tc := range map[string]struct {
		next     bool // 停止之后又发了一条
		answered bool // 它已经应答、还在准备（「中断并发送」不等准备完就应答）
		started  bool // 控制面以为它开始过：准备途中重新同步过
		want     string
	}{
		"没有别的":      {want: StateIdle},
		"又发了一条":     {next: true, want: StateWorking},
		"又发的一条在准备":  {next: true, answered: true, want: StateWorking},
		"准备途中重新同步过": {started: true, want: StateIdle},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFixture(t, Config{})
			th := f.thread(f.orb("ready"), StateIdle)
			a := onProc(th, "bootA.1")
			f.sendKeyed(th.id, "prep-key-1", promptText("带图的"), noReply)
			written := sent(a)[0]
			f.abort(th)
			if tc.next {
				f.sendKeyed(th.id, "prep-key-2", promptText("第二条"), noReply)
			}
			f.respond(th, written, true, `{}`)
			if tc.answered {
				all := sent(a)
				f.respond(th, all[len(all)-1], true, `{}`)
			}
			th.mu.Lock()
			th.began = tc.started
			th.mu.Unlock()
			f.s.onFrame(f.ctx, th, th.orbID, fmt.Appendf(nil, aborted, idOf(t, written), !tc.answered))
			th.mu.Lock()
			defer th.mu.Unlock()
			assert.Equal(t, tc.want, th.state)
			assert.Equal(t, tc.want == StateIdle, th.settled, "静止了环境才能冻结")
			if tc.want == StateIdle {
				assert.Equal(t, sourceNone, th.source, "主人停下的这一轮不算进下一段活动")
				assert.Empty(t, th.stops)
			}
		})
	}
}

// 模板展开后对不上，只看它自己的信号：应答之前写过停止、又没有别的证明的，按无法确认还给主人。期间别的消息排了队、开了回合，
// 目标或循环自动续跑，都不算它执行过。它先受理、或自己的 prompt_result 说跑完了的，不还。
func TestVoidedSlashCommand(t *testing.T) {
	const (
		tplA, tplC = "/review 看看", "/review 再看看"
		other      = "普通消息"
		stop       = "stop"
		start      = `{"type":"agent_start"}`
		settled    = `{"type":"session_settled"}`
		// 展开后的正文与自动续跑的输入都对不上任何一条
		expanded = `{"type":"message_start","message":{"role":"user","content":"展开后的正文"}}`
		loop     = `{"type":"message_start","message":{"role":"user","content":"继续下一轮"}}`
		queued   = `{"type":"queue_update","steering":[{"id":"q1","text":"普通消息"}],"followUp":[]}`
		began    = `{"type":"message_start","message":{"role":"user","content":"普通消息"}}`
	)
	done, kept := []string(nil), []string{tplA}
	// 步骤：send X / ack X / result X <结局>，其余是写给 agent 的停止或 agent 发来的帧。
	for name, tc := range map[string]struct {
		steps []string
		want  []string
	}{
		"没有痕迹":       {[]string{"send A", stop, "ack A", "result A aborted", settled}, kept},
		"期间普通消息排了队":  {[]string{"send A", stop, "send B", queued, "ack B", "ack A", "result A aborted"}, kept},
		"期间普通消息开了回合": {[]string{"send A", stop, "send B", start, began, "ack B", "ack A", "result A aborted", settled}, kept},
		"期间自动续跑开了回合": {[]string{"send A", stop, start, loop, "ack A", "result A aborted", settled}, kept},
		"没有等到结局就静止":  {[]string{"send A", stop, start, loop, "ack A", settled}, kept},
		"两条模板都作废":    {[]string{"send A", "send C", stop, start, loop, "ack A", "ack C", "result A aborted", "result C aborted", settled}, []string{tplA, tplC}},
		"正常执行期间也有别的": {[]string{"send A", "ack A", start, expanded, "send B", queued, "ack B", began, "result A completed", settled}, done},
		"执行到一半停止":    {[]string{"send A", "ack A", start, expanded, "send B", queued, "ack B", stop, "result A aborted", settled}, done},
		"停止之后照样跑完":   {[]string{"send A", stop, "ack A", start, expanded, "result A completed", settled}, done},
	} {
		for _, cmd := range []string{"prompt", "steer"} {
			if cmd == "steer" && name == "停止之后照样跑完" {
				continue // 插话没有自己的 prompt_result，分不清，按无法确认处理
			}
			t.Run(name+"/"+cmd, func(t *testing.T) {
				f := newFixture(t, Config{})
				th := f.thread(f.orb("ready"), StateIdle)
				a := onProc(th, "bootA.1")
				texts := map[string]string{"A": tplA, "B": other, "C": tplC}
				lines := map[string]string{}
				var out []string // 写给 agent 的全部帧
				for _, step := range tc.steps {
					w := strings.Fields(step)
					switch w[0] {
					case "send":
						typ := cmd
						if w[1] == "B" {
							typ = "steer"
						}
						f.sendKeyed(th.id, "slash-key-"+w[1], fmt.Sprintf(`{"type":%q,"message":%q}`, typ, texts[w[1]]), noReply)
						for _, line := range sent(a) {
							out = append(out, line)
							if strings.Contains(line, "slash-key-"+w[1]) {
								lines[w[1]] = line
							}
						}
						require.NotEmpty(t, lines[w[1]], "没有写给 agent")
					case "ack":
						f.respond(th, lines[w[1]], true, `{}`)
					case "result":
						if cmd == "prompt" {
							f.s.onFrame(f.ctx, th, th.orbID, fmt.Appendf(nil, `{"type":"prompt_result","id":%q,"agentInvoked":true,"status":%q}`, idOf(t, lines[w[1]]), w[2]))
						}
					case stop:
						f.abort(th)
					default:
						f.s.onFrame(f.ctx, th, th.orbID, []byte(step))
					}
				}
				f.waitCopies(th.id, tc.want...)
				if tc.want == nil {
					assert.Equal(t, sendDone, f.sendState(th.id, "slash-key-A"))
				}
				out = append(out, sent(a)...)
				for k := range lines {
					assert.Equal(t, 1, countText(out, texts[k]), "%s 只写给 agent 一次", k)
				}
			})
		}
	}
}

// 续投的普通 prompt 前面可能已有别的消息开始了回合：没写忙时怎么办的改成排队，写了的不动。
func TestResumedPromptsQueueBehindEachOther(t *testing.T) {
	f, th := startingThread(t)
	f.sendKeyed(th.id, "many-key-1", promptText("一"), noReply)
	f.sendKeyed(th.id, "many-key-2", `{"type":"prompt","message":"二","streamingBehavior":"steer"}`, noReply)
	f2, a := restartReady(t, f, th.id)
	got := map[string]string{}
	require.Eventually(t, func() bool {
		for _, fr := range sent(a) {
			var m struct{ Type, Message, StreamingBehavior string }
			if json.Unmarshal([]byte(fr), &m) == nil && m.Message != "" {
				got[m.Message] = m.Type + "/" + m.StreamingBehavior
			}
		}
		return len(got) == 2
	}, 10*time.Second, 5*time.Millisecond)
	assert.Equal(t, map[string]string{"一": "prompt/followUp", "二": "prompt/followUp"}, got, "插话不能抢在前面那条之前")
	assert.Empty(t, f2.copies(th.id))
}

// 停止已写给 agent、消息还没有结局时控制面重启：停止可能已把它作废，不再写出，也不当作已经送达。会话里有它的算送达；没有的正文与附件
// 还给主人。模板在会话里认不出来，Core 其实收下了也多一次提示，但不会执行第二次。
func TestStoppedSendSurvivesRestart(t *testing.T) {
	deliver := &stubAttachments{deliver: func(_ context.Context, ids []string) ([]DeliveredAttachment, error) {
		return []DeliveredAttachment{{ID: ids[0], Path: "/" + ids[0]}}, nil
	}}
	for name, tc := range map[string]struct {
		text, inSession string // inSession 是 Core 收下时写进会话的正文；空 = 与写出的相同
		att             bool
	}{
		"普通正文": {text: "停下的"},
		"模板":   {text: "/review 看看", inSession: "展开后的正文"},
		"带附件":  {text: "看这张", att: true},
	} {
		for _, cmd := range []string{"prompt", "steer"} {
			for _, acked := range []bool{false, true} {
				if acked && cmd == "steer" {
					continue // 插话的应答到了就有结论，见 TestVoidedByAbortGivenBack
				}
				for _, taken := range []bool{false, true} {
					t.Run(fmt.Sprintf("%s/%s/应答过=%t/收下了=%t", name, cmd, acked, taken), func(t *testing.T) {
						f := newFixture(t, Config{})
						f.s.SetAttachments(deliver)
						th := f.thread(f.orb("ready"), StateIdle)
						a := onProc(th, "bootA.1")
						m := map[string]any{"type": cmd, "message": tc.text}
						if tc.att {
							f.attachment(attPlain, nil)
							m["orynAttachments"] = []string{attPlain}
						}
						frame, err := json.Marshal(m)
						require.NoError(t, err)
						f.sendKeyed(th.id, "stopped-key-1", string(frame), noReply)
						line := recvFrame(t, a)
						f.abort(th)
						require.Contains(t, recvFrame(t, a), `"abort"`)
						if taken {
							text := tc.inSession
							if text == "" {
								text = frameText([]byte(line))
							}
							f.userEntry(th.id, "u1", text)
						}
						if acked {
							f.respond(th, line, true, `{}`)
							require.Equal(t, sendAccepted+"+正文", f.sendState(th.id, "stopped-key-1"))
						}

						f2 := f.restart()
						f2.s.sendCheck = 5 * time.Millisecond
						f2.s.SetAttachments(deliver)
						th2, err := f2.s.get(f2.ctx, th.id)
						require.NoError(t, err)
						a2 := onProc(th2, "bootA.1", f2.s)
						f2.s.onFrame(f2.ctx, th2, th2.orbID, []byte(`{"type":"session_settled"}`))
						require.Eventually(t, func() bool {
							open, err := f2.st.Q.ListOpenThreadSends(f2.ctx, th.id)
							return err == nil && len(open) == 0
						}, 10*time.Second, 5*time.Millisecond, "没有结论")
						if taken && tc.inSession == "" {
							assert.Equal(t, sendDone, f2.sendState(th.id, "stopped-key-1"))
							assert.Empty(t, f2.copies(th.id))
						} else {
							f2.waitCopies(th.id, tc.text)
							if tc.att {
								d, err := f2.s.GetComposerDraft(f2.ctx, th.id)
								require.NoError(t, err)
								assert.Contains(t, d.Conflicts[0].State, attPlain, "附件一起还")
							}
						}
						for _, fr := range sent(a2) {
							assert.NotContains(t, fr, "stopped-key-1", "不能再写给 agent")
						}
					})
				}
			}
		}
	}
}

// 控制面没重启、只是断线丢了应答的一样：写过停止的不再写。
func TestStoppedSendNotRewrittenAfterLostFrames(t *testing.T) {
	f := newFixture(t, Config{})
	f.s.sendCheck = 5 * time.Millisecond
	th := f.thread(f.orb("ready"), StateIdle)
	onProc(th, "bootA.1")
	f.sendKeyed(th.id, "stopped-key-1", promptText("停下的"), noReply)
	f.abort(th)
	b := onProc(th, "bootA.1")
	f.s.onFramesLost(f.ctx, th)
	f.waitCopies(th.id, "停下的")
	assert.Zero(t, countText(sent(b), "停下的"))
}

// Core 还在准备时遇到中止而作废的消息：steer / follow_up 照样答成功，prompt 另有一条 aborted 的 prompt_result。都还给主人。
// 先进了排队区、进了会话，或之后没有中止过的，不还。
func TestVoidedByAbortGivenBack(t *testing.T) {
	const text = "作废的"
	for _, cmd := range []string{"prompt", "steer", "follow_up"} {
		for name, tc := range map[string]struct {
			before string
			abort  bool
			want   string
		}{
			"作废":    {abort: true, want: sendReturned},
			"没有中止过": {want: sendAccepted + "+正文"},
			"已进排队区": {before: `{"type":"queue_update","steering":[{"id":"q1","text":"作废的"}],"followUp":[]}`, abort: true, want: sendAccepted + "+正文"},
			"已进会话":  {before: `{"type":"message_start","message":{"role":"user","content":"作废的"}}`, abort: true, want: sendDone},
		} {
			t.Run(cmd+"/"+name, func(t *testing.T) {
				f := newFixture(t, Config{})
				th := f.thread(f.orb("ready"), StateIdle)
				a := onProc(th, "bootA.1")
				frame := fmt.Sprintf(`{"type":%q,"message":%q}`, cmd, text)
				f.sendKeyed(th.id, "void-key-1", frame, noReply)
				if tc.abort {
					f.abort(th)
				}
				if tc.before != "" {
					f.s.onFrame(f.ctx, th, th.orbID, []byte(tc.before))
				}
				line := sent(a)[0]
				f.respond(th, line, true, `{}`)
				if cmd == "prompt" {
					f.s.onFrame(f.ctx, th, th.orbID, fmt.Appendf(nil, `{"type":"prompt_result","id":%q,"agentInvoked":true,"status":"aborted"}`, idOf(t, line)))
				}
				if tc.want == sendReturned {
					f.waitCopies(th.id, text)
				}
				assert.Equal(t, tc.want, f.sendState(th.id, "void-key-1"))
			})
		}
	}
}
