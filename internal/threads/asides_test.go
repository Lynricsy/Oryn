package threads

import (
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

const asideKey = "aside-key-1"

func asideFrame(msg string) string {
	return fmt.Sprintf(`{"type":"steer","message":%q,"orynAside":true}`, msg)
}

// workingThread 是主任务正在跑的线程。
func workingThread(t *testing.T) (*fixture, *thread, *agentConn) {
	f := newFixture(t, Config{})
	th := f.thread(f.orb("ready"), StateWorking)
	a := onProc(th, "bootA.1")
	f.frame(th, `{"type":"agent_start"}`)
	th.mu.Lock()
	th.unsynced = false // 已按 get_state 同步过
	th.mu.Unlock()
	return f, th, a
}

func (f *fixture) aside(th *thread, state string) {
	f.frame(th, `{"type":"btw_aside","aside":{"id":"c1","question":"为什么用 A",`+state+`}}`)
}

// asked 发出一条旁问并由 Core 收下。
func asked(t *testing.T) (*fixture, *thread, *agentConn) {
	f, th, a := workingThread(t)
	f.sendKeyed(th.id, asideKey, asideFrame("为什么用 A"), noReply)
	wire := frameOf(sent(a), `"btw_aside"`)
	assert.Contains(t, wire, `"question":"为什么用 A"`)
	assert.Contains(t, wire, `"orynKey":"`+asideKey+`"`)
	assert.NotContains(t, wire, "orynAside")
	assert.NotContains(t, wire, `"message"`)
	f.aside(th, `"status":"running","answer":""`) // Core 先推送这一帧再应答
	f.respond(th, wire, true, `{"accepted":true,"asideId":"c1"}`)
	return f, th, a
}

func (f *fixture) asides(th *thread) (out []apigen.ThreadAside) {
	f.t.Helper()
	require.NoError(f.t, f.s.Subscribe(f.ctx, th.id, func(s Snapshot) { out = s.Asides }))
	return out
}

func (f *fixture) wantAside(th *thread, status, handling string) apigen.ThreadAside {
	f.t.Helper()
	got := f.asides(th)
	require.Len(f.t, got, 1)
	assert.Equal(f.t, status, string(got[0].Status))
	assert.Equal(f.t, handling, string(got[0].Handling))
	return got[0]
}

func TestAsideAnswered(t *testing.T) {
	f, th, _ := asked(t)
	f.aside(th, `"status":"running","answer":""`)
	f.frame(th, `{"type":"btw_aside_delta","asideId":"c1","delta":"因为"}`)
	assert.Equal(t, "因为", f.wantAside(th, asideRunning, asideNone).Answer, "刷新时看得到答到一半的")
	f.aside(th, `"status":"complete","answer":"因为快"`)
	assert.Equal(t, "因为快", f.wantAside(th, asideDone, asideNone).Answer)
	assert.Equal(t, sendDone, f.sendState(th.id, asideKey), "答完就结清，不会再进主任务")

	// 刷新、控制面重启之后还在；没有第二次写给 Core
	f2, a2 := restartOn(t, f, th.id, "bootA.1")
	th2, err := f2.s.get(f2.ctx, th.id)
	require.NoError(t, err)
	assert.Equal(t, "因为快", f2.wantAside(th2, asideDone, asideNone).Answer)
	assert.Empty(t, sentOf(a2, "为什么用 A"))
	assert.Empty(t, f2.copies(th.id))
}

// 模型判断是要求：整理后转给主任务，等它在会话里出现才算送达；进程在那之前没了就把原话放回输入框。
func TestAsideForwarded(t *testing.T) {
	for _, landed := range []bool{true, false} {
		t.Run(fmt.Sprint(landed), func(t *testing.T) {
			f, th, _ := asked(t)
			f.frame(th, `{"type":"btw_aside_delta","asideId":"c1","delta":"<inject>改用 B</inject>好，"}`)
			f.aside(th, `"status":"running","answer":"","delivery":"sending","injectedText":"改用 B"`)
			assert.Contains(t, f.wantAside(th, asideRunning, asideSending).Answer, "好，", "转交途中不清掉答到一半的")
			f.aside(th, `"status":"running","answer":"","delivery":"sent","injectedText":"改用 B"`)
			f.aside(th, `"status":"complete","answer":"<inject>改用 B</inject>好，改用 B","delivery":"sent","injectedText":"改用 B"`)
			got := f.wantAside(th, asideDone, asideSent)
			assert.Equal(t, "改用 B", got.Request)
			assert.Equal(t, "好，改用 B", got.Answer)
			assert.Equal(t, sendAccepted+"+正文", f.sendState(th.id, asideKey))
			if landed {
				f.frame(th, `{"type":"message_start","message":{"role":"custom","customType":"btw-inject","content":"改用 B"}}`)
				assert.Equal(t, sendDone, f.sendState(th.id, asideKey))
			}
			f2, _ := restartOn(t, f, th.id, "bootA.2")
			th2, err := f2.s.get(f2.ctx, th.id)
			require.NoError(t, err)
			if landed {
				assert.Empty(t, f2.copies(th.id))
				f2.wantAside(th2, asideDone, asideSent)
				return
			}
			f2.waitCopies(th.id, "为什么用 A")
			f2.wantAside(th2, asideDone, asideReturned)
		})
	}
}

// 自闭合和空块转发原话，但走的是 btw-inject，不能认成同文的普通引导。
func TestAsideVerbatim(t *testing.T) {
	f, th, _ := asked(t)
	f.aside(th, `"status":"running","answer":"","delivery":"sending","verbatim":true`)
	f.frame(th, string(userStart(t, "为什么用 A")))
	assert.Equal(t, "为什么用 A", f.wantAside(th, asideRunning, asideSending).Request)
	f.aside(th, `"status":"complete","answer":"之前举例 <inject>换一个</inject>。<inject />已转告","delivery":"sent","verbatim":true,"injectedText":"为什么用 A"`)
	got := f.wantAside(th, asideDone, asideSent)
	assert.Equal(t, "之前举例 <inject>换一个</inject>。已转告", got.Answer)
	assert.Equal(t, "为什么用 A", got.Request)
	assert.Equal(t, sendAccepted+"+正文", f.sendState(th.id, asideKey))
	f.frame(th, `{"type":"message_start","message":{"role":"custom","customType":"btw-inject","content":[{"type":"text","text":"为什么用 A"}]}}`)
	assert.Equal(t, sendDone, f.sendState(th.id, asideKey))
}

// 主任务拒收的要求不能显示为已经转交；主人可以另行改为引导。
func TestAsideInjectFailed(t *testing.T) {
	f, th, _ := asked(t)
	f.aside(th, `"status":"running","answer":"","delivery":"sending","injectedText":"为什么用 A","verbatim":true`)
	f.aside(th, `"status":"complete","answer":"<inject/>已收到","delivery":"failed","injectedText":"为什么用 A","verbatim":true`)
	got := f.wantAside(th, asideDone, asideNone)
	assert.Equal(t, "已收到", got.Answer)
	assert.Empty(t, got.Request)
	assert.Equal(t, sendDone, f.sendState(th.id, asideKey))
	assert.Empty(t, f.copies(th.id))
}

// Core 没法旁问（accepted:false、旧版不认识）：同一条改按引导发一次，换一个去重键；应答等引导的那次。
func TestAsideRefusedSteers(t *testing.T) {
	for _, known := range []bool{true, false} {
		t.Run(fmt.Sprint(known), func(t *testing.T) {
			f, th, a := workingThread(t)
			reply := make(lateReply, 4)
			f.sendKeyed(th.id, asideKey, asideFrame("为什么用 A"), reply.fn)
			wire := frameOf(sent(a), `"btw_aside"`)
			if known {
				f.respond(th, wire, true, `{"accepted":false}`)
			} else {
				f.respondErr(th, wire, "Unknown command: btw_aside")
			}
			assert.Empty(t, reply)
			frames := sentOf(a, `"message":"为什么用 A"`)
			require.Len(t, frames, 1)
			assert.Contains(t, frames[0], `"streamingBehavior":"steer"`)
			assert.NotContains(t, frames[0], asideKey)
			assert.NotContains(t, frames[0], "orynAside")
			f.respond(th, frames[0], true, `{}`)
			assert.Equal(t, "ok", reply.code(t))
			assert.Empty(t, f.asides(th), "没有旁问过，不留卡片")
		})
	}
}

// 主人停下回合：Core 交还的放回输入框，只有一份；没答完主任务就结束的，原话转给主任务。
func TestAsideHandedBack(t *testing.T) {
	f, th, _ := asked(t)
	f.aside(th, `"status":"cancelled","answer":"","handBack":"editor"`)
	f.frame(th, `{"type":"btw_aside_restore","messages":[{"text":"为什么用 A"}]}`)
	f.waitCopies(th.id, "为什么用 A")
	f.wantAside(th, asideFailed, asideReturned)

	// Core 先报「已取消」，紧接着才交还：不能先放回输入框
	f, th, _ = asked(t)
	f.aside(th, `"status":"cancelled","answer":""`)
	f.aside(th, `"status":"cancelled","answer":"","handBack":"agent"`)
	f.frame(th, `{"type":"session_settled"}`)
	assert.Equal(t, sendAccepted+"+正文", f.sendState(th.id, asideKey), "原话还没进会话，不能当作送达")
	f.frame(th, string(userStart(t, "为什么用 A")))
	assert.Equal(t, sendDone, f.sendState(th.id, asideKey))
	f.wantAside(th, asideFailed, asideOriginal)
	assert.Empty(t, f.copies(th.id))
}

// 被取消、Core 一直没有交还的：会话静止后放回输入框。
func TestAsideCancelledWithoutHandBack(t *testing.T) {
	f, th, _ := asked(t)
	f.aside(th, `"status":"cancelled","answer":""`)
	f.wantAside(th, asideFailed, asideNone)
	assert.Empty(t, f.copies(th.id))
	f.frame(th, `{"type":"agent_end","messages":[]}`)
	f.frame(th, `{"type":"session_settled"}`)
	f.waitCopies(th.id, "为什么用 A")
	f.wantAside(th, asideFailed, asideReturned)
}

// 还没答完，收下它的进程没了：放回输入框，不写给新进程；会话里有原话的是送达了。
func TestAsideProcessLost(t *testing.T) {
	for _, landed := range []bool{true, false} {
		t.Run(fmt.Sprint(landed), func(t *testing.T) {
			f, th, _ := asked(t)
			if landed {
				f.userEntry(th.id, "u1", "为什么用 A")
			}
			f2, a2 := restartOn(t, f, th.id, "bootA.2")
			th2, err := f2.s.get(f2.ctx, th.id)
			require.NoError(t, err)
			if landed {
				require.Eventually(t, func() bool { return f2.sendState(th.id, asideKey) == sendDone }, 10*time.Second, 5*time.Millisecond)
				f2.wantAside(th2, asideFailed, asideOriginal)
				assert.Empty(t, f2.copies(th.id))
			} else {
				f2.waitCopies(th.id, "为什么用 A")
				f2.wantAside(th2, asideFailed, asideReturned)
			}
			assert.Empty(t, sentOf(a2, "为什么用 A"))
		})
	}
}

// 控制面在旁问途中重启，agent 还是同一个进程：断线期间的帧补来之后照常收尾；连应答都丢了的，用同一个键再写一次。
func TestAsideControlPlaneRestart(t *testing.T) {
	f, th, _ := asked(t)
	f2, a2 := restartOn(t, f, th.id, "bootA.1")
	th2, err := f2.s.get(f2.ctx, th.id)
	require.NoError(t, err)
	f2.aside(th2, `"status":"complete","answer":"因为快"`)
	assert.Equal(t, "因为快", f2.wantAside(th2, asideDone, asideNone).Answer)
	assert.Equal(t, sendDone, f2.sendState(th.id, asideKey))
	assert.Empty(t, sentOf(a2, "为什么用 A"))

	f, th, _ = workingThread(t)
	f.sendKeyed(th.id, asideKey, asideFrame("为什么用 A"), noReply)
	f2, a2 = restartOn(t, f, th.id, "bootA.1")
	th2, err = f2.s.get(f2.ctx, th.id)
	require.NoError(t, err)
	again := sentOf(a2, `"orynKey":"`+asideKey+`"`)
	require.Len(t, again, 1)
	// Core 按键重放当时的应答
	f2.s.onFrame(f2.ctx, th2, th2.orbID, []byte(fmt.Sprintf(`{"type":"response","id":%q,"command":"btw_aside","success":true,"data":{"accepted":true,"asideId":"c1"}}`, frameID(t, again[0]))))
	f2.aside(th2, `"status":"complete","answer":"因为快"`)
	f2.wantAside(th2, asideDone, asideNone)
	assert.Equal(t, sendDone, f2.sendState(th.id, asideKey))
}

// 「改成引导」：正文以库里的问题为准，只能改一次；没转过的才能改。
func TestAsideTurnedIntoSteer(t *testing.T) {
	f, th, a := asked(t)
	steer := func(key string) error {
		id := f.asides(th)[0].ID
		return f.s.CommandKeyed(f.ctx, th.id, key, json.RawMessage(`{"type":"prompt","streamingBehavior":"steer","message":"","orynAsideSteer":"`+id+`"}`), noReply)
	}
	requireCode(t, steer("steer-key-0"), CodeAsideHandled)
	f.aside(th, `"status":"complete","answer":"因为快"`)
	require.NoError(t, steer("steer-key-1"))
	requireCode(t, steer("steer-key-2"), CodeAsideHandled)
	frames := sentOf(a, `"message":"为什么用 A"`)
	require.Len(t, frames, 1)
	assert.NotContains(t, frames[0], "orynAside")
	f.wantAside(th, asideDone, "steered")
	f.respondErr(th, frames[0], "boom")
	f.wantAside(th, asideDone, asideNone)
}

// 只有主人自己、主任务在跑、不是在等回答、没有附件的才旁问；别的照旧直接发给主任务。
func TestAsideOnlyWhenPossible(t *testing.T) {
	for name, tc := range map[string]struct {
		frame string
		prep  func(f *fixture, th *thread)
	}{
		"空闲": {prep: func(f *fixture, th *thread) { f.frame(th, `{"type":"agent_end","messages":[]}`) }},
		"在等回答": {prep: func(f *fixture, th *thread) {
			f.frame(th, `{"type":"extension_ui_request","id":"q1","method":"input","title":"?"}`)
		}},
		"带图片":  {frame: `{"type":"steer","message":"为什么用 A","orynAside":true,"images":[{"type":"image","data":"aGk=","mimeType":"image/png"}]}`},
		"引用密钥": {frame: `{"type":"steer","message":"为什么用 A @s:sec_abc","orynAside":true}`},
	} {
		t.Run(name, func(t *testing.T) {
			f, th, a := workingThread(t)
			if tc.prep != nil {
				tc.prep(f, th)
			}
			frame := tc.frame
			if frame == "" {
				frame = asideFrame("为什么用 A")
			}
			f.sendKeyed(th.id, asideKey, frame, noReply)
			frames := sent(a)
			assert.Empty(t, frameOf(frames, "btw_aside"))
			assert.Equal(t, 1, countText(frames, "为什么用 A")+countText(frames, "为什么用 A @s:sec_abc"))
		})
	}
	f, th, a := workingThread(t)
	_, err := f.s.command(f.ctx, th.id, json.RawMessage(asideFrame("为什么用 A")), noReply, originAuto, autoInfo{})
	require.NoError(t, err)
	assert.Empty(t, sentOf(a, "btw_aside"), "自动消息不会变成旁问")
}

// 主任务先读到转来的要求，旁边的回答还在写：卡片继续更新，写完才结清。
func TestAsideReadBeforeAnswerEnds(t *testing.T) {
	f, th, _ := asked(t)
	f.aside(th, `"status":"running","answer":"","delivery":"sending","injectedText":"改用 B"`)
	f.frame(th, `{"type":"message_start","message":{"role":"custom","customType":"btw-inject","content":"改用 B"}}`)
	f.wantAside(th, asideRunning, asideSent)
	f.aside(th, `"status":"running","answer":"","delivery":"sending","injectedText":"改用 B"`)
	f.wantAside(th, asideRunning, asideSent)
	f.frame(th, `{"type":"btw_aside_delta","asideId":"c1","delta":"已经转告"}`)
	f.aside(th, `"status":"complete","answer":"已经转告","delivery":"sent","injectedText":"改用 B"`)
	assert.Equal(t, "已经转告", f.wantAside(th, asideDone, asideSent).Answer)
	assert.Equal(t, sendDone, f.sendState(th.id, asideKey))
}

// 旁问还在答，又引导了同样的一句：会话里出现的是引导的那条，旁问接着答。
func TestAsideSameTextAsSteer(t *testing.T) {
	f, th, a := asked(t)
	f.sendKeyed(th.id, "steer-key-1", `{"type":"prompt","message":"为什么用 A","streamingBehavior":"steer"}`, noReply)
	f.respond(th, sentOf(a, `"message":"为什么用 A"`)[0], true, `{}`)
	f.frame(th, `{"type":"queue_update","steering":[{"id":"q1","text":"为什么用 A"}],"followUp":[]}`)
	f.frame(th, `{"type":"queue_update","steering":[],"followUp":[]}`)
	f.frame(th, `{"type":"message_start","message":{"role":"user","content":"为什么用 A"}}`)
	assert.Equal(t, sendDone, f.sendState(th.id, "steer-key-1"))
	f.wantAside(th, asideRunning, asideNone)
	f.aside(th, `"status":"complete","answer":"因为快"`)
	assert.Equal(t, "因为快", f.wantAside(th, asideDone, asideNone).Answer)
}

// 写给 Core 的途中流断了、确定没写出：换一条流重新写一次，照样登记、照样结清。
func TestAsideUnwritten(t *testing.T) {
	f, th, a := workingThread(t)
	f.sendKeyed(th.id, asideKey, asideFrame("为什么用 A"), noReply)
	wire := frameOf(sent(a), `"btw_aside"`)
	th.mu.Lock()
	f.s.requeueUnwrittenLocked(th, [][]byte{[]byte(wire)})
	th.mu.Unlock()
	again := sentOf(a, `"btw_aside"`)
	require.Len(t, again, 1)
	assert.JSONEq(t, wire, again[0])
	assert.Equal(t, sendWritten+"+正文", f.sendState(th.id, asideKey))
	f.respond(th, again[0], true, `{"accepted":true,"asideId":"c1"}`)
	f.aside(th, `"status":"complete","answer":"因为快"`)
	f.wantAside(th, asideDone, asideNone)
	assert.Equal(t, sendDone, f.sendState(th.id, asideKey))
}

// 写出后、登记卡片之前控制面重启，Core 已经答完：补来的帧先于就绪到达，照样登记并结清，不再写第二次。
func TestAsideAnsweredWhileDown(t *testing.T) {
	f, th, _ := workingThread(t)
	f.sendKeyed(th.id, asideKey, asideFrame("为什么用 A"), noReply)
	f2 := f.restart()
	th2, err := f2.s.get(f2.ctx, th.id)
	require.NoError(t, err)
	a2 := onProc(th2, "bootA.1")
	f2.aside(th2, `"status":"running","answer":""`)
	f2.aside(th2, `"status":"complete","answer":"因为快"`)
	assert.Equal(t, "因为快", f2.wantAside(th2, asideDone, asideNone).Answer)
	assert.Equal(t, sendDone, f2.sendState(th.id, asideKey))
	th2.mu.Lock()
	f2.s.onReadyLocked(f2.ctx, th2)
	th2.mu.Unlock()
	assert.Empty(t, sentOf(a2, "为什么用 A"))
	assert.Empty(t, f2.copies(th.id))
}

// 命令行发的没有键：重启后只查不重写，查到的是旁问的应答时照旁问处理，Core 没收的与别的没送达的一样放回输入框。
func TestAsideKeylessAsked(t *testing.T) {
	for data, taken := range map[string]bool{`{"accepted":false}`: false, `{"accepted":true,"asideId":"c1"}`: true} {
		t.Run(data, func(t *testing.T) {
			f, th, _ := workingThread(t)
			f.sendKeyed(th.id, "", asideFrame("为什么用 A"), noReply)
			f2, a2 := restartOn(t, f, th.id, "bootA.1")
			th2, err := f2.s.get(f2.ctx, th.id)
			require.NoError(t, err)
			query := frameOf(sent(a2), "nokey_")
			var q struct{ ID, Type string }
			require.NoError(t, json.Unmarshal([]byte(query), &q))
			assert.Equal(t, "get_queue", q.Type)
			f2.frame(th2, `{"type":"response","id":"`+q.ID+`","command":"btw_aside","success":true,"data":`+data+`}`)
			assert.Empty(t, sentOf(a2, `"message":"为什么用 A"`))
			if taken {
				f2.wantAside(th2, asideRunning, asideNone)
				assert.Empty(t, f2.copies(th.id))
				return
			}
			f2.waitCopies(th.id, "为什么用 A")
			assert.Empty(t, f2.asides(th2))
		})
	}
}

// 「改成引导」还没写出就被取回：卡片写已退回。认领与消息落库在同一事务里，落不了库就没有认领。
func TestAsideSteerTakenBack(t *testing.T) {
	f, th, _ := asked(t)
	f.aside(th, `"status":"complete","answer":"因为快"`)
	id := f.asides(th)[0].ID
	require.ErrorIs(t, f.s.st.Tx(f.ctx, func(q *db.Queries) error {
		require.NoError(t, f.s.recordSendTx(f.ctx, q, th.id, newSend{key: "x", frame: []byte(`{}`), asideSteer: id}, 0))
		return errors.ErrUnsupported
	}), errors.ErrUnsupported)
	f.wantAside(th, asideDone, asideNone)

	th.mu.Lock()
	th.agentStatus = apigen.AgentStatusStarting
	th.mu.Unlock()
	f.sendKeyed(th.id, "steer-key-1", `{"type":"prompt","streamingBehavior":"steer","message":"","orynAsideSteer":"`+id+`"}`, noReply)
	f.wantAside(th, asideDone, "steered")
	assert.Equal(t, map[string]string{"steer-key-1": "returned"}, f.returnKeys(th.id, "steer-key-1"))
	f.wantAside(th, asideDone, asideReturned)
	f.waitCopies(th.id, "为什么用 A")
}

// 主人改过写作块再发：改稿要随消息交给主任务，不旁问。
func TestAsideWithPendingDraft(t *testing.T) {
	f, th, a := workingThread(t)
	f.userEntry(th.id, "e1", "写个说明")
	_, err := f.s.PutDraft(f.ctx, th.id, "e1", "0.0", DraftInput{Kind: "doc", Title: "说明", Text: "新"})
	require.NoError(t, err)
	f.sendKeyed(th.id, asideKey, asideFrame("按我改的继续"), noReply)
	assert.Empty(t, sentOf(a, `"btw_aside"`))
	assert.Empty(t, f.asides(th))
}

// 旁问还在答的时候改了写作块，随后停止：原话放回输入框，改稿仍等着随下一条消息交给主任务。
func TestAsideReturnedKeepsDraft(t *testing.T) {
	f, th, a := asked(t)
	f.userEntry(th.id, "e1", "写个说明")
	_, err := f.s.PutDraft(f.ctx, th.id, "e1", "0.0", DraftInput{Kind: "doc", Title: "说明", Text: "新稿"})
	require.NoError(t, err)
	f.aside(th, `"status":"cancelled","answer":"","handBack":"editor"`)
	f.waitCopies(th.id, "为什么用 A")
	f.sendKeyed(th.id, "steer-key-1", `{"type":"prompt","message":"继续","streamingBehavior":"steer"}`, noReply)
	frames := sentOf(a, "继续")
	require.Len(t, frames, 1)
	assert.Contains(t, frames[0], "新稿")
}

// history 应答控制面发来的旁路提问查询，直到 done；返回期间写给 agent 的全部帧。
func (f *fixture) history(th *thread, a *agentConn, ok bool, records string, done func() bool) (wire []string) {
	f.t.Helper()
	require.Eventually(f.t, func() bool {
		for _, w := range sent(a) {
			wire = append(wire, w)
			if strings.Contains(w, `"get_btw_history"`) {
				f.respond(th, w, ok, records)
			}
		}
		return done()
	}, 5*time.Second, 5*time.Millisecond)
	return wire
}

func turn(question, answer, status string, at int64) string {
	b, _ := json.Marshal(map[string]any{"id": "r", "question": question, "answer": answer, "status": status, "createdAt": at})
	return string(b)
}

func records(turns ...string) string { return `{"records":[` + strings.Join(turns, ",") + `]}` }

// resync 丢帧后给出重新同步的第一份快照。
func (f *fixture) resync(th *thread, a *agentConn, settled bool) {
	f.t.Helper()
	f.respond(th, frameOf(sent(a), `"get_state"`), true, fmt.Sprintf(`{"isStreaming":%t,"isSettled":%t}`, !settled, settled))
}

// 结束的帧丢在断线里（环境的帧缓冲溢出、或控制面没记下处理到哪）：重新同步后向 Core 核对。答完的补上回答；没答完的，原话或
// 整理后的要求进了主任务的就是送达，没进的放回输入框；还在答的、排着的不动。任何一种都不再写给 agent。
func TestAsideEndLost(t *testing.T) {
	const q, inject = "为什么用 A", `{"type":"custom_message","id":"m1","parentId":null,"customType":"btw-inject","content":"改用 B：\n   x"}`
	now := time.Now().UnixMilli()
	old := turn(q, "上次的回答", "complete", now-time.Hour.Milliseconds())
	complete, cancelled := records(old, turn(q, "因为快", "complete", now)), records(turn(q, "因", "cancelled", now), old)
	forwarded := records(turn(q, "<inject>改用 B：\n\tx</inject>好", "complete", now))
	for name, tc := range map[string]struct {
		before            string // 断线之前收到的最后一帧
		records, entry    string
		settled           bool
		status, handling  string
		returned, waiting bool
	}{
		"答完":        {records: complete, settled: true, status: asideDone, handling: asideNone},
		"答完，主任务还在跑": {records: complete, status: asideDone, handling: asideNone},
		"整理后转了":     {records: forwarded, entry: inject, settled: true, status: asideDone, handling: asideSent},
		"整理后没进主任务":  {records: forwarded, settled: true, status: asideDone, handling: asideReturned, returned: true},
		"自闭合转原话":    {records: records(turn(q, "<inject/>好", "complete", now)), entry: `{"customType":"btw-inject","content":"为什么用 A"}`, settled: true, status: asideDone, handling: asideSent},
		"旧版空块未转交":   {records: records(turn(q, "<inject> \n </inject>因为快", "complete", now)), settled: true, status: asideDone, handling: asideNone},
		"流式时首块已转交":  {records: records(turn(q, "<inject>改用 B：\n\tx</inject>好<inject/>", "complete", now)), entry: inject, settled: true, status: asideDone, handling: asideSent},
		"取最后完整块":    {records: records(turn(q, "示例 <inject>旧</inject><inject>改用 B：\r\n\t\u001b[31mx\u001b[0m</inject>后面提到 <inject>", "complete", now)), entry: inject, settled: true, status: asideDone, handling: asideSent},
		"原话交给了主任务":  {records: cancelled, entry: "原话", settled: true, status: asideFailed, handling: asideOriginal},
		"原话交给了主任务，只丢了交还那一帧": {before: `"status":"cancelled","answer":"因"`, records: cancelled, entry: "原话", settled: true, status: asideFailed, handling: asideOriginal},
		"停止后没有交给谁":          {records: cancelled, settled: true, status: asideFailed, handling: asideReturned, returned: true},
		"查不到":               {records: records(old), settled: true, status: asideFailed, handling: asideReturned, returned: true},
		"还在答":               {records: records(turn(q, "因", "running", now)), status: asideRunning, handling: asideNone, waiting: true},
		"只有以前同样的问题，可能排在别的后面": {records: records(old), status: asideRunning, handling: asideNone, waiting: true},
	} {
		for _, restart := range []bool{false, true} {
			t.Run(fmt.Sprint(name, "/重启=", restart), func(t *testing.T) {
				f, th, a := asked(t)
				if tc.before != "" {
					f.aside(th, tc.before)
				}
				if restart {
					id := th.id
					f, a = restartOn(t, f, id, "bootA.1")
					var err error
					th, err = f.s.get(f.ctx, id)
					require.NoError(t, err)
				} else {
					f.s.sendCheck = 5 * time.Millisecond
					f.s.onFramesLost(f.ctx, th)
				}
				switch tc.entry {
				case "":
				case "原话":
					f.userEntry(th.id, "e1", q)
				default:
					_, err := f.st.Q.UpsertEntry(f.ctx, db.UpsertEntryParams{ThreadID: th.id, File: "s.jsonl", EntryID: "m1", Type: "custom_message", Payload: []byte(tc.entry)})
					require.NoError(t, err)
				}
				f.resync(th, a, tc.settled)
				if tc.waiting {
					end := time.Now().Add(50 * time.Millisecond)
					f.history(th, a, true, tc.records, func() bool { return time.Now().After(end) })
					f.wantAside(th, tc.status, tc.handling)
					f.aside(th, `"status":"complete","answer":"因为快"`)
					assert.Equal(t, "因为快", f.wantAside(th, asideDone, asideNone).Answer, "之后的帧照常处理")
					assert.Equal(t, sendDone, f.sendState(th.id, asideKey))
					return
				}
				wire := f.history(th, a, true, tc.records, func() bool {
					got := f.asides(th)
					return string(got[0].Status) == tc.status && string(got[0].Handling) == tc.handling
				})
				if tc.status == asideDone && tc.handling == asideNone {
					assert.Equal(t, "因为快", f.asides(th)[0].Answer)
				}
				if tc.returned {
					f.waitCopies(th.id, q)
				} else {
					assert.Equal(t, sendDone, f.sendState(th.id, asideKey))
					assert.Empty(t, f.copies(th.id))
				}
				assert.Empty(t, frameOf(append(wire, sent(a)...), q), "不再写给 agent")
			})
		}
	}
}

// 历史记录里的 inject 只属于最后一轮追问。ready 表示这次自动转交失败，不能把记录中的块当作送达。
func TestAsideRecoverInjectState(t *testing.T) {
	for _, tc := range []struct {
		name, first, followUp, state, handling, request string
	}{
		{"早先的自闭合没有投递证据", "<inject \n/>已转告", "", "ready", asideNone, ""},
		{"追问空块已转交", "", "<inject>\t</inject>已转告", "sent", asideSent, "为什么用 A"},
		{"追问转交失败", "", "<inject>改用 B</inject>已转告", "ready", asideNone, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f, th, _ := asked(t)
			first, follow := "为什么用 A", "另一个问题"
			if tc.followUp != "" {
				first, follow = follow, first
			}
			now := time.Now().UnixMilli()
			record := fmt.Sprintf(`{"question":%q,"status":"complete","answer":%q,"createdAt":%d,"inject":%q,"followUps":[%s]}`,
				first, tc.first, now, tc.state, turn(follow, tc.followUp, "complete", now+1))
			f2, a := restartOn(t, f, th.id, "bootA.1")
			th2, err := f2.s.get(f2.ctx, th.id)
			require.NoError(t, err)
			f2.resync(th2, a, false)
			f2.respond(th2, frameOf(sent(a), `"get_btw_history"`), true, records(record))
			got := f2.wantAside(th2, asideDone, tc.handling)
			assert.Equal(t, "已转告", got.Answer)
			assert.Equal(t, tc.request, got.Request)
			if tc.handling == asideNone {
				assert.Equal(t, sendDone, f2.sendState(th.id, asideKey))
			} else {
				assert.Equal(t, sendAccepted+"+正文", f2.sendState(th.id, asideKey))
			}
			assert.Empty(t, f2.copies(th.id))
		})
	}
}

// 回答先结束、投递结果在重启期间才到，仍要用历史里的 ready 撤销「正在转」。
func TestAsideDeliveryLostAfterAnswer(t *testing.T) {
	f, th, _ := asked(t)
	f.aside(th, `"status":"complete","answer":"<inject/>收到","delivery":"sending","injectedText":"为什么用 A","verbatim":true`)
	f2, a := restartOn(t, f, th.id, "bootA.1")
	th2, err := f2.s.get(f2.ctx, th.id)
	require.NoError(t, err)
	f2.resync(th2, a, false)
	record := fmt.Sprintf(`{"question":"为什么用 A","answer":"<inject/>收到","status":"complete","createdAt":%d,"inject":"ready"}`, time.Now().UnixMilli())
	f2.respond(th2, frameOf(sent(a), `"get_btw_history"`), true, records(record))
	got := f2.wantAside(th2, asideDone, asideNone)
	assert.Equal(t, "收到", got.Answer)
	assert.Empty(t, got.Request)
	assert.Equal(t, sendDone, f2.sendState(th.id, asideKey))
}

// 查询没有结果时不下结论，之后还能再问：Core 答不出、应答前又断线。
func TestAsideCheckFails(t *testing.T) {
	f, th, a := asked(t)
	f.s.sendCheck = 5 * time.Millisecond
	f.s.onFramesLost(f.ctx, th)
	f.resync(th, a, true)
	n, until := 0, time.Now().Add(100*time.Millisecond)
	for _, w := range f.history(th, a, false, `null`, func() bool { return time.Now().After(until) }) {
		n += strings.Count(w, `"get_btw_history"`)
	}
	assert.Positive(t, n)
	f.wantAside(th, asideRunning, asideNone)
	assert.Empty(t, f.copies(th.id))

	f.s.onFramesLost(f.ctx, th)
	f.resync(th, a, false)
	lost := frameOf(sent(a), `"get_btw_history"`)
	require.NotEmpty(t, lost)
	f.s.onFramesLost(f.ctx, th)
	f.resync(th, a, false)
	f.history(th, a, true, records(turn("为什么用 A", "因为快", "complete", time.Now().UnixMilli())), func() bool { return string(f.asides(th)[0].Status) == asideDone })
	assert.Equal(t, sendDone, f.sendState(th.id, asideKey))
}

// Core 报静止之后才交还刚要开始答的那条：等得到，不会既放回输入框又执行。
func TestAsideHandedBackAfterSettled(t *testing.T) {
	f, th, a := asked(t)
	f.s.sendCheck = 100 * time.Millisecond
	f.s.onFramesLost(f.ctx, th)
	f.resync(th, a, true)
	f.respond(th, frameOf(sent(a), `"get_btw_history"`), true, records())
	f.wantAside(th, asideRunning, asideNone)
	f.aside(th, `"status":"cancelled","answer":"","handBack":"agent"`)
	f.frame(th, `{"type":"agent_start"}`)
	time.Sleep(300 * time.Millisecond)
	f.wantAside(th, asideFailed, asideOriginal)
	assert.Empty(t, f.copies(th.id))
}

// 重放的应答说收下了：没见过它的帧、或只见过第一帧的，结果都可能一起丢了，立刻核对。
func TestAsideAcceptedAfterEnd(t *testing.T) {
	for _, opened := range []bool{false, true} {
		t.Run(fmt.Sprint(opened), func(t *testing.T) {
			f, th, a := workingThread(t)
			f.sendKeyed(th.id, asideKey, asideFrame("为什么用 A"), noReply)
			wire := frameOf(sent(a), `"btw_aside"`)
			if opened {
				f.aside(th, `"status":"running","answer":""`)
				f.s.onFramesLost(f.ctx, th)
				first := sent(a)
				if again := frameOf(first, `"btw_aside"`); again != "" {
					wire = again
				}
				f.respond(th, frameOf(first, `"get_state"`), true, `{"isStreaming":true,"isSettled":false}`)
				f.respond(th, frameOf(sent(a), `"get_btw_history"`), true, records())
			}
			f.respond(th, wire, true, `{"accepted":true,"asideId":"c1"}`)
			f.respond(th, frameOf(sent(a), `"get_btw_history"`), true, records(turn("为什么用 A", "因为快", "complete", time.Now().UnixMilli())))
			assert.Equal(t, "因为快", f.wantAside(th, asideDone, asideNone).Answer)
			assert.Equal(t, sendDone, f.sendState(th.id, asideKey))
		})
	}
}
