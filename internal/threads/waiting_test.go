package threads

import (
	"cmp"
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
)

// 没有回合在跑时停止：把主人看到的、还没写给 agent 的消息取回（waiting.go）。

func (f *fixture) waitingKeys(threadID string) []string {
	f.t.Helper()
	keys := []string{}
	for _, m := range f.waiting(threadID) {
		keys = append(keys, m.Key)
	}
	return keys
}

func (f *fixture) waiting(threadID string) []apigen.WaitingMessage {
	f.t.Helper()
	th, err := f.s.get(f.ctx, threadID)
	require.NoError(f.t, err)
	th.mu.Lock()
	defer th.mu.Unlock()
	return th.waitingLocked()
}

// returnKeys 取回 keys，返回每个键的结果。
func (f *fixture) returnKeys(threadID string, keys ...string) map[string]string {
	f.t.Helper()
	res, err := f.s.ReturnWaiting(f.ctx, threadID, keys)
	require.NoError(f.t, err)
	out := map[string]string{}
	for _, r := range res {
		out[r.Key] = string(r.Status)
	}
	return out
}

// 冷启动时排两条、取回、再发一条，然后重启控制面：取回的一条也不送、各还一份，之后发的只送一次。重复请求结果不变，应答方得知没有送达。
func TestReturnWaitingSurvivesRestart(t *testing.T) {
	f, th := startingThread(t)
	var mu sync.Mutex
	var replies []string
	reply := func(b json.RawMessage) { mu.Lock(); defer mu.Unlock(); replies = append(replies, string(b)) }
	f.sendKeyed(th.id, "wait-key-1", promptText("同一句"), reply)
	f.sendKeyed(th.id, "wait-key-2", promptText("同一句"), reply)
	require.Equal(t, []string{"wait-key-1", "wait-key-2"}, f.waitingKeys(th.id))
	want := map[string]string{"wait-key-1": "returned", "wait-key-2": "returned"}
	require.Equal(t, want, f.returnKeys(th.id, "wait-key-1", "wait-key-2"))
	assert.Empty(t, f.waitingKeys(th.id))
	mu.Lock()
	require.Len(t, replies, 2)
	assert.Contains(t, replies[0], CodeSendReturned)
	mu.Unlock()
	f.sendKeyed(th.id, "wait-key-3", promptText("第三条"), noReply)
	assert.Equal(t, want, f.returnKeys(th.id, "wait-key-1", "wait-key-2"), "断线补发的取回只作用于当时看到的")

	f2, a := restartReady(t, f, th.id)
	frames := sent(a)
	assert.Zero(t, countText(frames, "同一句"))
	assert.Equal(t, 1, countText(frames, "第三条"))
	assert.Equal(t, []string{"同一句", "同一句"}, f2.copies(th.id))
	assert.Equal(t, want, f2.returnKeys(th.id, "wait-key-1", "wait-key-2"), "重启后补发也一样")
	assert.Equal(t, []string{"同一句", "同一句"}, f2.copies(th.id))
	assert.Equal(t, CodeSendReturned, errCode(f2.s.CommandKeyed(f2.ctx, th.id, "wait-key-1", prompt("同一句"), noReply)))
}

// 正文相同的几条按键区分；取回时已经写给 agent 的如实答复，不动它、也不影响别的。
func TestReturnWaitingRacesWithDispatch(t *testing.T) {
	f, th := startingThread(t)
	f.sendKeyed(th.id, "race-key-1", promptText("同一句"), noReply)
	f.sendKeyed(th.id, "race-key-2", promptText("同一句"), noReply)
	seen := f.waitingKeys(th.id)
	th.mu.Lock()
	first := th.queue[0]
	th.queue = th.queue[1:]
	th.mu.Unlock()
	a := onProc(th, "bootA.1")
	th.mu.Lock()
	f.s.dispatchLocked(th, first) // 停在两条之间：第一条已写出，第二条还排着
	th.mu.Unlock()
	assert.Equal(t, map[string]string{"race-key-1": "handed_over", "race-key-2": "returned"}, f.returnKeys(th.id, seen...))
	th.mu.Lock()
	f.s.onReadyLocked(f.ctx, th)
	th.mu.Unlock()
	assert.Equal(t, 1, countText(sent(a), "同一句"))
	assert.Equal(t, []string{"同一句"}, f.copies(th.id))
}

// 落库失败时一条也不取回：全部留在队列里照常送达，不能说已停止。
func TestReturnWaitingAllOrNothing(t *testing.T) {
	f, th := startingThread(t)
	f.sendKeyed(th.id, "fail-key-1", promptText("第一条"), noReply)
	f.sendKeyed(th.id, "fail-key-2", promptText("第二条"), noReply)
	_, err := f.st.DB.Exec(`CREATE TRIGGER no_second BEFORE UPDATE ON thread_sends WHEN new.key = 'fail-key-2' AND new.state = 'returned' BEGIN SELECT RAISE(ABORT, 'disk full'); END`)
	require.NoError(t, err)
	_, err = f.s.ReturnWaiting(f.ctx, th.id, []string{"fail-key-1", "fail-key-2"})
	require.Error(t, err)
	assert.Empty(t, f.copies(th.id))
	require.Equal(t, []string{"fail-key-1", "fail-key-2"}, f.waitingKeys(th.id))
	a := onProc(th, "bootA.1", f.s)
	frames := sent(a)
	assert.Equal(t, 1, countText(frames, "第一条"))
	assert.Equal(t, 1, countText(frames, "第二条"))
}

// 助手派来的一起取回：不放进输入框，派发方得知没有送达。送给协调对话的系统通知不列出、不受影响。
func TestReturnWaitingDispatched(t *testing.T) {
	f, th := startingThread(t)
	o := &recObserver{}
	f.s.AddObserver(o)
	_, err := f.s.Deliver(f.ctx, th.id, AutoMessage{Text: "派活", Tag: "gen-1"}, nil)
	require.NoError(t, err)
	got := f.waiting(th.id)
	require.Len(t, got, 1)
	assert.True(t, got[0].Dispatched)
	assert.Equal(t, "派活", got[0].Text)
	assert.Equal(t, map[string]string{got[0].Key: "returned"}, f.returnKeys(th.id, got[0].Key))
	assert.Empty(t, f.copies(th.id))
	o.mu.Lock()
	require.Len(t, o.turns, 1)
	assert.Equal(t, "gen-1", o.turns[0].Tag)
	assert.Equal(t, TurnError, o.turns[0].Status)
	o.mu.Unlock()

	th.mu.Lock()
	th.kind = KindSpace
	th.mu.Unlock()
	_, err = f.s.Deliver(f.ctx, th.id, AutoMessage{Text: "子线程的回报", Tag: "gen-2"}, nil)
	require.NoError(t, err)
	assert.Empty(t, f.waitingKeys(th.id))
	assert.Equal(t, 1, countText(sent(onProc(th, "bootA.1", f.s)), "子线程的回报"))
}

// 新线程的首条消息，以及各种开场模式：取回任务原文，模式不开启，重启后也不发。
func TestReturnWaitingFirstMessage(t *testing.T) {
	for _, mode := range []string{"", StartModePlan, StartModeGoal, StartModeLoop} {
		for _, restart := range []bool{false, true} {
			t.Run(fmt.Sprintf("模式=%s/重启=%t", cmp.Or(mode, "无"), restart), func(t *testing.T) {
				f := newFixture(t, Config{})
				k := &termSink{}
				f.s.SetSink(k)
				out, err := f.s.Create(f.ctx, CreateParams{Prompt: "首条任务", StartMode: mode, Title: "T"})
				require.NoError(t, err)
				got := f.waiting(out.ID)
				require.Len(t, got, 1)
				assert.Equal(t, "首条任务", got[0].Text)
				f.sendKeyed(out.ID, "after-first", promptText("后一条"), noReply)
				require.Equal(t, map[string]string{firstSendKey: "returned"}, f.returnKeys(out.ID, firstSendKey))
				assert.Equal(t, []string{"首条任务"}, f.copies(out.ID))
				_, notices, _, _ := k.snapshot()
				assert.Contains(t, strings.Join(notices, "\n"), startReturnedNotice)

				var a *agentConn
				if restart {
					f, a = restartReady(t, f, out.ID)
				} else {
					th, err := f.s.get(f.ctx, out.ID)
					require.NoError(t, err)
					a = onProc(th, "bootA.1", f.s)
				}
				frames := sent(a)
				all := strings.Join(frames, "\n")
				assert.NotContains(t, all, "首条任务")
				if mode != "" {
					assert.NotContains(t, all, startModeFrame[mode])
				}
				assert.Equal(t, 1, countText(frames, "后一条"))
				assert.Equal(t, map[string]string{firstSendKey: "returned"}, f.returnKeys(out.ID, firstSendKey))
				assert.Equal(t, []string{"首条任务"}, f.copies(out.ID))
			})
		}
	}
}

// 别的线程派出的、发版哨兵的首条提示词（不带标签）退回时标成自动发来的：不能以主人身份再发。主人写的照旧能取回重发。标记不写给 agent。
func TestReturnedFirstPromptNotOwners(t *testing.T) {
	for _, auto := range []bool{true, false} {
		t.Run(fmt.Sprintf("自动=%t", auto), func(t *testing.T) {
			f := newFixture(t, Config{})
			out, err := f.s.Create(f.ctx, CreateParams{Prompt: "首条任务", Title: "T", AutoPrompt: auto})
			require.NoError(t, err)
			require.Equal(t, map[string]string{firstSendKey: "returned"}, f.returnKeys(out.ID, firstSendKey))
			d, err := f.s.GetComposerDraft(f.ctx, out.ID)
			require.NoError(t, err)
			require.Len(t, d.Conflicts, 1)
			assert.Equal(t, "首条任务", d.Conflicts[0].Text)
			assert.Equal(t, auto, d.Conflicts[0].Auto())

			other, err := f.s.Create(f.ctx, CreateParams{Prompt: "送到的", Title: "T", AutoPrompt: auto})
			require.NoError(t, err)
			_, a := restartReady(t, f, other.ID)
			frames := strings.Join(sent(a), "\n")
			assert.Contains(t, frames, "送到的")
			assert.NotContains(t, frames, orynKeptKey)
		})
	}
}

// 首条消息写给 agent 之后控制面重启：不能再当它没送出过。
func TestFirstMessageHandedOverSurvivesRestart(t *testing.T) {
	f := newFixture(t, Config{})
	out, err := f.s.Create(f.ctx, CreateParams{Prompt: "首条任务", Title: "T"})
	require.NoError(t, err)
	th, err := f.s.get(f.ctx, out.ID)
	require.NoError(t, err)
	require.Contains(t, strings.Join(sent(onProc(th, "bootA.1", f.s)), "\n"), "首条任务")
	assert.Empty(t, f.waitingKeys(out.ID))
	f2 := f.restart()
	assert.Empty(t, f2.waitingKeys(out.ID))
	assert.Equal(t, map[string]string{firstSendKey: "handed_over"}, f2.returnKeys(out.ID, firstSendKey))
	assert.Empty(t, f2.copies(out.ID))
}

// 搬迁期间暂持的也能取回，搬完不再发。
func TestReturnWaitingHeld(t *testing.T) {
	f := newFixture(t, Config{})
	th := f.thread(f.orb("ready"), StateIdle)
	a := fakeAgent(16)
	attach(th, a, apigen.AgentStatusReady)
	op := f.startSwap(th.orbID)
	f.sendKeyed(th.id, "held-key-1", promptText("暂持一"), noReply)
	f.sendKeyed(th.id, "held-key-2", promptText("暂持二"), noReply)
	require.Equal(t, []string{"held-key-1", "held-key-2"}, f.waitingKeys(th.id))
	assert.Equal(t, map[string]string{"held-key-1": "returned"}, f.returnKeys(th.id, "held-key-1"))
	f.releaseNow(th, op)
	frames := sent(a)
	assert.Zero(t, countText(frames, "暂持一"))
	assert.Equal(t, 1, countText(frames, "暂持二"))
	assert.Equal(t, []string{"暂持一"}, f.copies(th.id))
}

// autoReplies 记下发起方得到的答复。
type autoReplies struct {
	mu  sync.Mutex
	got []error
}

func (r *autoReplies) ack(err error) { r.mu.Lock(); defer r.mu.Unlock(); r.got = append(r.got, err) }

func (r *autoReplies) list() []error { r.mu.Lock(); defer r.mu.Unlock(); return slices.Clone(r.got) }

// 换环境途中暂持的、发起方自己会重投的消息（GitHub 回流、定时）：主人取回后不再送，发起方恰好得到一次「已有结论」，不然它会再投一次。
// 换完、agent 还没就绪时取回也一样。
func TestReturnWaitingHeldAuto(t *testing.T) {
	for name, released := range map[string]bool{"还在换": false, "换完还没就绪": true} {
		t.Run(name, func(t *testing.T) {
			f, th := startingThread(t)
			o, r := &recObserver{}, &autoReplies{}
			f.s.AddObserver(o)
			op := f.startSwap(th.orbID)
			_, err := f.s.Deliver(f.ctx, th.id, AutoMessage{Text: "有新评论", Tag: "github:turn_1"}, r.ack)
			require.NoError(t, err)
			if released {
				f.releaseNow(th, op)
			}
			got := f.waiting(th.id)
			require.Len(t, got, 1)
			require.Equal(t, map[string]string{got[0].Key: "returned"}, f.returnKeys(th.id, got[0].Key))
			assert.Equal(t, []error{nil}, r.list())
			if !released {
				f.releaseNow(th, op)
			}
			assert.Zero(t, countText(sent(onProc(th, "bootA.1", f.s)), "有新评论"))
			assert.Empty(t, f.copies(th.id))
			assert.Len(t, r.list(), 1, "只答复一次")
			o.mu.Lock()
			require.Len(t, o.turns, 1)
			assert.Equal(t, TurnError, o.turns[0].Status)
			o.mu.Unlock()
			_, a := restartReady(t, f, th.id)
			assert.Zero(t, countText(sent(a), "有新评论"))
		})
	}
}

// 主人取回自己的一条，不带走没点的自动消息：它换完照常送一次，应答也只有一次。
func TestReturnWaitingHeldKeepsOthers(t *testing.T) {
	f, th := startingThread(t)
	r := &autoReplies{}
	op := f.startSwap(th.orbID)
	_, err := f.s.Deliver(f.ctx, th.id, AutoMessage{Text: "有新评论", Tag: "github:turn_1"}, r.ack)
	require.NoError(t, err)
	f.sendKeyed(th.id, "held-key-1", promptText("带键的"), noReply)
	require.NoError(t, f.s.Command(f.ctx, th.id, prompt("不带键的"), nil))
	_, err = f.s.Deliver(f.ctx, th.id, AutoMessage{Text: "派活", Tag: "rep_1"}, nil)
	require.NoError(t, err)
	got := f.waiting(th.id)
	require.Len(t, got, 4)
	res := f.returnKeys(th.id, got[1].Key, got[2].Key, got[3].Key)
	assert.Equal(t, map[string]string{got[1].Key: "returned", got[2].Key: "returned", got[3].Key: "returned"}, res)
	assert.Empty(t, r.list())
	f.releaseNow(th, op)
	frames := sent(onProc(th, "bootA.1", f.s))
	for _, text := range []string{"带键的", "不带键的", "派活"} {
		assert.Zero(t, countText(frames, text), text)
	}
	assert.Equal(t, []string{"带键的", "不带键的"}, f.copies(th.id))
	i := slices.IndexFunc(frames, func(fr string) bool { return countText([]string{fr}, "有新评论") == 1 })
	require.GreaterOrEqual(t, i, 0)
	require.Equal(t, 1, countText(frames, "有新评论"))
	f.respond(th, frames[i], true, `{"agentInvoked":true}`)
	assert.Equal(t, []error{nil}, r.list())
}

// 收件与线程回报（助手一类的对话）、提问结果（不带标签，也会送到工作线程）不列进等待条：取回带不走，发起方不销账，换完各送一次。
func TestReturnWaitingHeldNotListed(t *testing.T) {
	for name, tc := range map[string]struct {
		kind string
		m    AutoMessage
	}{
		"收件":   {KindAssistant, AutoMessage{Text: "正文", Tag: "inr_1"}},
		"线程回报": {KindSpace, AutoMessage{Text: "正文"}},
		"提问结果": {KindWork, AutoMessage{Text: "正文"}},
	} {
		t.Run(name, func(t *testing.T) {
			f, th := startingThread(t)
			th.mu.Lock()
			th.kind = tc.kind
			th.mu.Unlock()
			r := &autoReplies{}
			op := f.startSwap(th.orbID)
			_, err := f.s.Deliver(f.ctx, th.id, tc.m, r.ack)
			require.NoError(t, err)
			th.mu.Lock()
			require.Len(t, th.swapHeld, 1)
			key := heldSendKey(th.swapHeld[0].frame)
			th.mu.Unlock()
			assert.Empty(t, f.waitingKeys(th.id))
			assert.Equal(t, map[string]string{key: "handed_over"}, f.returnKeys(th.id, key))
			assert.Empty(t, r.list(), "没有结论，发起方不能销账")
			f.releaseNow(th, op)
			assert.Equal(t, 1, countText(sent(onProc(th, "bootA.1", f.s)), "正文"))
		})
	}
}

// 取回带图的消息：能发的附件一起放回，打过码的那张不放回。
func TestReturnWaitingAttachments(t *testing.T) {
	f, th := startingThread(t)
	delivered := make(chan struct{})
	f.s.SetAttachments(&stubAttachments{deliver: func(context.Context, []string) ([]DeliveredAttachment, error) {
		<-delivered
		return []DeliveredAttachment{{ID: attPlain, Path: "/tmp/plain.png", Mime: "image/png", Size: 1}}, nil
	}})
	f.attachment(attShot, &th.id)
	f.attachment(attPlain, &th.id)
	f.sendKeyed(th.id, "att-key-1", `{"type":"prompt","message":"看图 [Attachment #1: 机密.png]","orynAttachments":["`+attShot+`","`+attPlain+`"]}`, noReply)
	require.Equal(t, "看图", f.waiting(th.id)[0].Text, "摘要不带附件名")
	_, err := f.setWithheld(th.id, false, []string{attShot}, []string{"mark-1"})
	require.NoError(t, err)
	require.Equal(t, map[string]string{"att-key-1": "returned"}, f.returnKeys(th.id, "att-key-1"))
	d, err := f.s.GetComposerDraft(f.ctx, th.id)
	require.NoError(t, err)
	require.Len(t, d.Conflicts, 1)
	assert.Contains(t, d.Conflicts[0].Text, "看图")
	assert.Contains(t, d.Conflicts[0].State, attPlain)
	assert.NotContains(t, d.Conflicts[0].State, attShot)
	a := onProc(th, "bootA.1", f.s)
	close(delivered) // 取回之后附件才投递完
	require.Eventually(t, func() bool {
		th.mu.Lock()
		defer th.mu.Unlock()
		return th.deliveries == 0 && len(th.msgOrder) == 0
	}, 10*time.Second, 5*time.Millisecond)
	assert.Zero(t, countText(sent(a), "看图"))
}

type waitSink struct {
	nopSink
	mu  sync.Mutex
	got []int
}

func (w *waitSink) Waiting(_ string, m []apigen.WaitingMessage) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.got = append(w.got, len(m))
}

// 还没送出的消息有变化就推给页面，写出后清空。
func TestWaitingPushed(t *testing.T) {
	f, th := startingThread(t)
	k := &waitSink{}
	f.s.SetSink(k)
	f.sendKeyed(th.id, "push-key-1", promptText("一"), noReply)
	f.sendKeyed(th.id, "push-key-2", promptText("二"), noReply)
	f.returnKeys(th.id, "push-key-1")
	onProc(th, "bootA.1", f.s)
	th.mu.Lock()
	f.s.recompute(f.ctx, th)
	th.mu.Unlock()
	k.mu.Lock()
	defer k.mu.Unlock()
	assert.Equal(t, []int{1, 2, 1, 0}, k.got)
}

// 控制面重启后，页面从快照里看到的排队消息写出时照样推一次清空：推送比较的是页面已知的内容，不只是本进程推过的。
func TestWaitingPushedAfterSnapshot(t *testing.T) {
	f, th := startingThread(t)
	f.sendKeyed(th.id, "push-key-1", promptText("一"), noReply)
	f2 := f.restart()
	k := &waitSink{}
	f2.s.SetSink(k)
	th2, err := f2.s.get(f2.ctx, th.id)
	require.NoError(t, err)
	var seen int
	require.NoError(t, f2.s.Subscribe(f2.ctx, th.id, func(s Snapshot) { seen = len(s.Agent.Waiting) }))
	require.Equal(t, 1, seen)
	a := onProc(th2, "bootA.1", f2.s)
	th2.mu.Lock()
	f2.s.recompute(f2.ctx, th2)
	th2.mu.Unlock()
	require.Equal(t, 1, countText(sent(a), "一"))
	k.mu.Lock()
	defer k.mu.Unlock()
	require.NotEmpty(t, k.got, "页面还以为有一条排着")
	assert.Zero(t, k.got[len(k.got)-1])
}

// 首条消息写给 agent 之后同别的消息一样要有去向：没执行就作废的还给主人，执行了的不还；应答丢了、控制面随后重启也一样。
func TestFirstMessageSettled(t *testing.T) {
	const text = "首条任务"
	voided := `{"type":"prompt_result","id":%q,"agentInvoked":true,"status":"aborted"}`
	taken := `{"type":"message_start","message":{"role":"user","content":"首条任务"}}`
	for _, mode := range []string{"", StartModePlan} {
		for name, tc := range map[string]struct {
			stop, restart, taken bool
			end                  string
			want                 []string
			proc                 string // 重启后的进程，空 = 同一个
		}{
			"停止后作废":      {stop: true, end: voided, want: []string{text}},
			"文字交还编辑器":    {stop: true, end: `{"type":"extension_ui_request","id":"u1","method":"set_editor_text","text":"首条任务","prepend":true}`, want: []string{text}},
			"执行到一半停止":    {stop: true, taken: true, end: voided},
			"停止后应答丢了并重启": {stop: true, restart: true, want: []string{text}},
			"已进会话后重启":    {stop: true, taken: true, restart: true},
			"没停过就重启":     {restart: true},
			"写给的进程没了":    {restart: true, proc: "bootA.2", want: []string{text}},
			"执行过、进程没了":   {restart: true, proc: "bootA.2", taken: true},
		} {
			t.Run(cmp.Or(mode, "无")+"/"+name, func(t *testing.T) {
				f := newFixture(t, Config{})
				k := &termSink{}
				f.s.SetSink(k)
				out, err := f.s.Create(f.ctx, CreateParams{Prompt: text, StartMode: mode, Title: "T"})
				require.NoError(t, err)
				th, err := f.s.get(f.ctx, out.ID)
				require.NoError(t, err)
				a := onProc(th, "bootA.1", f.s)
				frames := sent(a)
				if mode != "" {
					i := slices.IndexFunc(frames, func(l string) bool { return strings.Contains(l, startModeFrame[mode]) })
					require.GreaterOrEqual(t, i, 0)
					f.respond(th, frames[i], true, `{"enabled":true}`)
					frames = sent(a)
				}
				i := slices.IndexFunc(frames, func(l string) bool { return strings.Contains(l, text) })
				require.GreaterOrEqual(t, i, 0)
				if tc.stop {
					f.abort(th)
				}
				if tc.taken {
					f.s.onFrame(f.ctx, th, th.orbID, []byte(taken))
				}
				if tc.restart {
					f.setOrbState(th.orbID, "ready")
					f, a = restartOn(t, f, out.ID, cmp.Or(tc.proc, "bootA.1"))
					again := sent(a)
					want := 0
					if !tc.stop && tc.proc == "" {
						want = 1
					}
					if mode != "" && !tc.stop && !tc.taken { // 开场模式先重新确认，提示词随后
						j := slices.IndexFunc(again, func(l string) bool { return strings.Contains(l, startModeFrame[mode]) })
						require.GreaterOrEqual(t, j, 0)
						f.respond(loaded(t, f, out.ID), again[j], true, `{"enabled":true}`)
						again = append(again, sent(a)...)
					}
					assert.Equal(t, want, countText(again, text), "%v", again)
				} else {
					f.respond(th, frames[i], true, `{}`)
					end := tc.end
					if strings.Contains(end, "%q") {
						end = fmt.Sprintf(end, idOf(t, frames[i]))
					}
					f.s.onFrame(f.ctx, th, th.orbID, []byte(end))
				}
				if tc.want != nil {
					f.waitCopies(out.ID, text)
					if !tc.restart {
						require.Eventually(t, func() bool {
							_, notices, _, _ := k.snapshot()
							return strings.Contains(strings.Join(notices, "\n"), startReturnedNotice)
						}, 5*time.Second, time.Millisecond, "客户端要收回发送中的气泡")
					}
				} else if tc.taken {
					assert.Equal(t, sendDone, f.sendState(out.ID, firstSendKey))
				}
				assert.Equal(t, len(tc.want), len(f.copies(out.ID)))
				assert.Empty(t, f.waitingKeys(out.ID))
			})
		}
	}
}

func loaded(t *testing.T, f *fixture, id string) *thread {
	t.Helper()
	th, err := f.s.get(f.ctx, id)
	require.NoError(t, err)
	return th
}
