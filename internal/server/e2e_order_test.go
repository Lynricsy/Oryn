package server

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/config"
	"github.com/Lynricsy/Oryn/internal/threads"
)

// 连发的几条按发出的先后执行。mix 是依次发出的消息：
//
//	P  页面按回车：看到线程空闲发 prompt，看到运行中发 steer        F  页面 Ctrl+Enter：看到运行中发 follow_up
//	H  手机分享（POST messages）                                 A  提问的答复、确认结果
//	C  协调者或别的线程派来的（缺省插话）                          L  协调者写明 steer = false 的
//
// 后缀 i 带一张小图，I 带一张大图，t 带一个文本文件。how 是发出时的情形；「慢页面」表示页面看到的线程状态晚一条。order 为空表示应当按发出的先后。
type orderCase struct {
	how, mix string
	order    []int
}

// backlogOrders 不需要回合停在半途，假 agent 也能跑。
var backlogOrders = []orderCase{
	{how: "停机", mix: "P C P C P"}, {how: "停机", mix: "P C Pi C P"}, {how: "停机", mix: "P P Pi P P"}, {how: "停机", mix: "P P P P P"},
	{how: "停机", mix: "PI P Pi C P"}, {how: "停机", mix: "P Hi P"}, {how: "停机", mix: "P H P"}, {how: "停机", mix: "P A P"},
	{how: "冻结", mix: "P C Pi C P"}, {how: "断线", mix: "P C Pi C P"},
}

var busyOrders = []orderCase{
	{how: "正忙", mix: "P C Pi C P"}, {how: "正忙", mix: "PI P H Pi C"}, {how: "正忙", mix: "H P"}, {how: "正忙", mix: "P H P"},
	{how: "正忙", mix: "P Hi P"}, {how: "正忙", mix: "A P"}, {how: "正忙", mix: "Ht P HI P"},
	{how: "空闲", mix: "P C P C P"}, {how: "空闲", mix: "P C Pi C P"}, {how: "空闲", mix: "PI P P"}, {how: "空闲", mix: "P Hi P"},
	{how: "慢页面", mix: "P P P P P"}, {how: "慢页面", mix: "P C Pi C P"},
	// 写明排在后面的仍在插话之后
	{how: "正忙", mix: "P F P", order: []int{1, 3, 2}}, {how: "正忙", mix: "P L P", order: []int{1, 3, 2}},
}

func orderPNG(side int) []byte {
	img := image.NewRGBA(image.Rect(0, 0, side, side))
	for y := range side {
		for x := range side {
			img.Set(x, y, color.RGBA{uint8(x * y >> 6), uint8(x ^ y), uint8(x + y), 255})
		}
	}
	var b bytes.Buffer
	_ = png.Encode(&b, img)
	return b.Bytes()
}

// orderSends 依次发出 mix，返回各条的正文。
func orderSends(t *testing.T, s *stack, id, mark string, c orderCase) (sent []string) {
	t.Helper()
	ctx, seen := context.Background(), "idle"
	for i, k := range strings.Fields(c.mix) {
		m := fmt.Sprintf("%s%d", mark, i+1)
		sent = append(sent, m)
		var atts []string
		if n := map[byte]int{'i': 64, 'I': 2600, 't': 1}[k[len(k)-1]]; n > 0 {
			owner := id
			if k[0] == 'H' {
				owner = ""
			}
			if n == 1 {
				atts = []string{s.upload("a.txt", owner, []byte("hello\n")).ID}
			} else {
				atts = []string{s.upload("a.png", owner, orderPNG(n)).ID}
			}
		}
		st, err := s.srv.Threads.Get(ctx, id)
		require.NoError(t, err)
		state := string(st.State)
		if c.how == "慢页面" {
			state, seen = seen, state
		}
		switch k[0] {
		case 'H':
			body := map[string]any{"message": m, "key": "share-" + m + "-key"}
			if atts != nil {
				body["attachments"] = atts
			}
			s.rest("POST", "/api/v1/threads/"+id+"/messages", body, nil, 202)
		case 'A', 'C', 'L':
			_, err := s.srv.Threads.Deliver(ctx, id, threads.AutoMessage{Text: m, Steer: k[0] != 'L', InOrder: true}, nil)
			require.NoError(t, err)
		default:
			f := map[string]any{"type": "prompt", "message": m}
			if state == "working" {
				f["type"] = map[byte]string{'P': "steer", 'F': "follow_up"}[k[0]]
			}
			if atts != nil {
				f["orynAttachments"] = atts
			}
			b, _ := json.Marshal(f)
			require.NoError(t, s.srv.Threads.CommandKeyed(ctx, id, "key-"+id+m, b, func(json.RawMessage) {}))
		}
	}
	return sent
}

// orderRan 是会话里依次出现的、带 mark 的正文。
func orderRan(t *testing.T, s *stack, id, mark string) (out []string) {
	t.Helper()
	for _, m := range userTexts(t, s, id, mark) {
		if i := strings.Index(m, mark); i >= 0 && i+len(mark) < len(m) {
			out = append(out, m[i:i+len(mark)+1])
		}
	}
	return out
}

func assertOrder(t *testing.T, s *stack, id, mark string, c orderCase, sent []string) {
	t.Helper()
	want := sent
	if c.order != nil {
		want = nil
		for _, n := range c.order {
			want = append(want, sent[n-1])
		}
	}
	assert.Eventually(t, func() bool { return len(orderRan(t, s, id, mark)) >= len(want) }, 60*time.Second, 50*time.Millisecond)
	s.waitThread(id, 60*time.Second, func(v threadView) bool { return v.State == "idle" })
	assert.Equal(t, want, orderRan(t, s, id, mark))
	assert.Empty(t, copies(t, s, id))
	if t.Failed() {
		logSends(t, s, id)
	}
}

// orderPark 把线程的 orb 停成 how 说的样子。
func orderPark(t *testing.T, s *stack, orb, how string) {
	t.Helper()
	switch how {
	case "停机":
		s.rest("POST", "/api/v1/orbs/"+orb+"/pause", map[string]string{"mode": string(apigen.Stop)}, nil, 202)
		s.waitOrbState(orb, string(apigen.OrbStateStopped), 60*time.Second)
	case "冻结":
		s.rest("POST", "/api/v1/orbs/"+orb+"/pause", map[string]string{"mode": string(apigen.Freeze)}, nil, 202)
		s.waitOrbState(orb, string(apigen.OrbStateFrozen), 60*time.Second)
	case "断线":
		s.srv.Orbs.Kick(orb, "test")
	}
}

func TestFullStackOrder(t *testing.T) {
	t.Setenv("FAKEOMP_NO_ASK", "1")
	s := newStack(t, config.Idle{AgentIdle: config.Duration(time.Hour), UserIdle: config.Duration(time.Hour), StopAfterFrozen: config.Duration(24 * time.Hour)})
	th := s.newThread(map[string]any{"prompt": "hello", "executor": map[string]any{"kind": "new_orb", "provider": "local"}})
	th = s.waitThread(th.ID, 60*time.Second, func(v threadView) bool { return v.State == "idle" && v.OrbID != "" })
	for i, c := range backlogOrders {
		t.Run(c.how+" "+c.mix, func(t *testing.T) {
			mark := fmt.Sprintf("od%d-", i)
			orderPark(t, s, th.OrbID, c.how)
			assertOrder(t, s, th.ID, mark, c, orderSends(t, s, th.ID, mark, c))
		})
	}
}

func TestE2EOrderRealOmp(t *testing.T) {
	r := newResendRig(t)
	for i, c := range append(append([]orderCase{}, backlogOrders...), busyOrders...) {
		t.Run(c.how+" "+c.mix, func(t *testing.T) {
			r.create()
			r.idle(r.id)
			th := r.waitThread(r.id, 60*time.Second, func(v threadView) bool { return v.State == "idle" && v.OrbID != "" })
			mark, hold := fmt.Sprintf("od%d-", i), fmt.Sprintf("hold%d", i)
			if c.how == "正忙" {
				r.orderHold(hold)
			}
			orderPark(t, r.stack, th.OrbID, c.how)
			sent := orderSends(t, r.stack, r.id, mark, c)
			if c.how == "正忙" {
				require.Eventually(t, func() bool { return r.queued(mark) == len(sent) }, 60*time.Second, 50*time.Millisecond, "都进了 omp 的排队区")
				close(r.llm.gate(hold))
			}
			assertOrder(t, r.stack, r.id, mark, c, sent)
		})
	}
}

// orderHold 开一个停在半途的回合。
func (r *resendRig) orderHold(name string) {
	r.t.Helper()
	require.NoError(r.t, r.srv.Threads.Command(context.Background(), r.id, json.RawMessage(`{"type":"prompt","message":"RUN-`+name+`"}`), func(json.RawMessage) {}))
	r.ranAndHeld(name)
}

// ask 发一条命令并返回应答的 data。
func (r *resendRig) ask(frame string) json.RawMessage {
	r.t.Helper()
	ch := make(chan json.RawMessage, 1)
	require.NoError(r.t, r.srv.Threads.Command(threads.WithConn(context.Background(), "page"), r.id, json.RawMessage(frame), func(b json.RawMessage) { ch <- b }))
	select {
	case b := <-ch:
		var m struct {
			Success bool
			Data    json.RawMessage
		}
		require.NoError(r.t, json.Unmarshal(b, &m))
		require.True(r.t, m.Success, "%s → %s", frame, b)
		return m.Data
	case <-time.After(60 * time.Second):
		r.t.Fatal("没有应答：" + frame)
		return nil
	}
}

// queued 是 omp 排队区里（两条队合计）带 mark 的条数。
func (r *resendRig) queued(mark string) (n int) {
	b := r.ask(`{"type":"get_queue"}`)
	var q struct{ Steering, FollowUp []struct{ Text string } }
	_ = json.Unmarshal(b, &q)
	for _, m := range append(q.Steering, q.FollowUp...) {
		if strings.Contains(m.Text, mark) {
			n++
		}
	}
	return n
}

// 插进当前回合、还没被读到的几条：停止那个回合之后，每条要么接着按次序执行，要么完整还给主人。
func TestE2EOrderStopRealOmp(t *testing.T) {
	r := newResendRig(t)
	for i, how := range []string{"积压", "正忙"} {
		t.Run(how, func(t *testing.T) {
			r.create()
			r.idle(r.id)
			th := r.waitThread(r.id, 60*time.Second, func(v threadView) bool { return v.State == "idle" && v.OrbID != "" })
			mark, hold := fmt.Sprintf("st%d-", i), fmt.Sprintf("stop%d", i)
			if how == "积压" {
				orderPark(t, r.stack, th.OrbID, "停机")
				require.NoError(t, r.srv.Threads.Command(context.Background(), r.id, json.RawMessage(`{"type":"prompt","message":"RUN-`+hold+`"}`), func(json.RawMessage) {}))
			} else {
				r.orderHold(hold)
			}
			sent := orderSends(t, r.stack, r.id, mark, orderCase{mix: "P H Pi C P"})
			if how == "积压" {
				r.ranAndHeld(hold)
			}
			// 积压的可能已在工具调用之间交给了模型，不再排队
			require.Eventually(t, func() bool { return r.queued(mark)+len(orderRan(t, r.stack, r.id, mark)) == len(sent) }, 60*time.Second, 50*time.Millisecond, "都交给了 omp")
			turn, err := r.srv.Threads.RunningTurn(context.Background(), r.id)
			require.NoError(t, err)
			require.NotNil(t, turn)
			stop := map[string]any{"type": "abort", "orynTurn": turn.ID}
			if !turn.Verifiable { // 升级前的 omp 不会核对：主人确认「仍然停止」
				stop["orynForce"], _, err = r.srv.Threads.StopTicket(context.Background(), r.id, "page", turn.ID)
				require.NoError(t, err)
			}
			b, _ := json.Marshal(stop)
			r.ask(string(b))
			close(r.llm.gate(hold))
			back := func() (out []string) {
				for _, m := range sent {
					if strings.Contains(strings.Join(copies(t, r.stack, r.id), "\n"), m) {
						out = append(out, m)
					}
				}
				return out
			}
			assert.Eventually(t, func() bool { return len(orderRan(t, r.stack, r.id, mark))+len(back()) >= len(sent) }, 60*time.Second, 50*time.Millisecond)
			r.waitThread(r.id, 60*time.Second, func(v threadView) bool { return v.State == "idle" })
			ran := orderRan(t, r.stack, r.id, mark)
			t.Logf("执行 %v，还回 %v", ran, back())
			assert.ElementsMatch(t, sent, append(append([]string{}, ran...), back()...), "每条恰好一个去向")
			assert.IsIncreasing(t, append([]string{""}, ran...))
			if t.Failed() {
				logSends(t, r.stack, r.id)
			}
		})
	}
}

// 撤回只作用于选中的那条，其余照原来的次序执行。
func TestE2EOrderRecallRealOmp(t *testing.T) {
	r := newResendRig(t)
	r.create()
	r.idle(r.id)
	r.orderHold("recall")
	sent := orderSends(t, r.stack, r.id, "rc-", orderCase{mix: "P H P P"})
	require.Eventually(t, func() bool { return r.queued("rc-") == len(sent) }, 60*time.Second, 50*time.Millisecond)
	var q struct{ Steering []struct{ ID, Text string } }
	require.NoError(t, json.Unmarshal(r.ask(`{"type":"get_queue"}`), &q))
	require.Len(t, q.Steering, len(sent))
	require.Equal(t, sent[1], q.Steering[1].Text)
	r.ask(`{"type":"queue_remove","queueId":"` + q.Steering[1].ID + `"}`)
	close(r.llm.gate("recall"))
	assert.Eventually(t, func() bool { return len(orderRan(t, r.stack, r.id, "rc-")) >= 3 }, 60*time.Second, 50*time.Millisecond)
	r.waitThread(r.id, 60*time.Second, func(v threadView) bool { return v.State == "idle" })
	assert.Equal(t, []string{sent[0], sent[2], sent[3]}, orderRan(t, r.stack, r.id, "rc-"))
}

// 几条正好落在回合结束的那一刻：不被拒、不丢、不乱。
func TestE2EOrderTurnEndRealOmp(t *testing.T) {
	r := newResendRig(t)
	r.create()
	r.idle(r.id)
	for i := range 12 {
		hold, mark := fmt.Sprintf("end%d", i), fmt.Sprintf("en%d-", i)
		r.orderHold(hold)
		close(r.llm.gate(hold))
		time.Sleep(time.Duration(i*8) * time.Millisecond) // 从结束前到结束后各撞一次
		c := orderCase{how: "慢页面", mix: "P H P C P"}
		assertOrder(t, r.stack, r.id, mark, c, orderSends(t, r.stack, r.id, mark, c))
	}
}

// 工具正在跑时从手机分享：不打断那个工具，跑完再交给模型。
func TestE2EOrderShareDuringToolRealOmp(t *testing.T) {
	r := newResendRig(t)
	begun := filepath.Join(t.TempDir(), "begun")
	r.llm.script = map[string]runCall{"slow": {"bash", map[string]any{"i": "x",
		"command": "touch '" + begun + "'; sleep 3; echo slow >> '" + r.llm.file + "'"}}}
	close(r.llm.gate("slow"))
	r.create()
	r.idle(r.id)
	require.NoError(t, r.srv.Threads.Command(context.Background(), r.id, json.RawMessage(`{"type":"prompt","message":"RUN-slow"}`), func(json.RawMessage) {}))
	require.Eventually(t, func() bool { _, err := os.Stat(begun); return err == nil }, 60*time.Second, 20*time.Millisecond, "工具没有开始")
	c := orderCase{how: "正忙", mix: "H Hi"}
	sent := orderSends(t, r.stack, r.id, "tl-", c)
	assert.Zero(t, r.count("slow"), "受理时工具还在跑")
	// 何时读到由 omp 定：有的版本等工具跑完，有的把工具转到后台、立刻就读。两种都不打断工具。
	assertOrder(t, r.stack, r.id, "tl-", c, sent)
	require.Eventually(t, func() bool { return r.count("slow") > 0 }, 60*time.Second, 20*time.Millisecond, "工具被打断了")
	r.idle(r.id)
	assert.Equal(t, 1, r.count("slow"), "工具完整跑完一次")
}

// agent 正等主人作答时从手机分享：不撤掉提问，答完再执行；主人改在页面上接着说（与平时一样会撤掉提问），分享的也不丢。
func TestE2EOrderShareDuringAskRealOmp(t *testing.T) {
	r := newResendRig(t)
	ask := runCall{"ask", map[string]any{"i": "x", "html": `<form><fieldset><legend>Q</legend><label><input type="radio" name="a" value="x"> X</label><label><input type="radio" name="a" value="y"> Y</label></fieldset></form>`}}
	r.llm.script = map[string]runCall{"quiz0": ask, "quiz1": ask}
	for i, end := range []string{"作答", "页面接着说"} {
		t.Run(end, func(t *testing.T) {
			name, mark := fmt.Sprintf("quiz%d", i), fmt.Sprintf("qz%d-", i)
			close(r.llm.gate(name))
			r.create()
			r.idle(r.id)
			require.NoError(t, r.srv.Threads.Command(context.Background(), r.id, json.RawMessage(`{"type":"prompt","message":"RUN-`+name+`"}`), func(json.RawMessage) {}))
			asking := func(v threadView) bool { return v.State == "awaiting_input" }
			r.waitThread(r.id, 60*time.Second, asking)
			sent := orderSends(t, r.stack, r.id, mark, orderCase{how: "提问", mix: "H H"})
			require.Eventually(t, func() bool { return r.queued(mark) == 2 }, 60*time.Second, 50*time.Millisecond)
			assert.Never(t, func() bool {
				st, err := r.srv.Threads.Get(context.Background(), r.id)
				return err == nil && string(st.State) != "awaiting_input"
			}, time.Second, 50*time.Millisecond, "提问还在")
			if end == "作答" {
				ws := r.dialRaw()
				ws.send(map[string]any{"type": "sub", "threadId": r.id, "afterSeq": 0})
				ws.answerAsk(r.id)
			} else {
				require.NoError(t, r.srv.Threads.Command(context.Background(), r.id, json.RawMessage(`{"type":"steer","message":"`+mark+`9"}`), func(json.RawMessage) {}))
				sent = append([]string{mark + "9"}, sent...)
			}
			assertOrder(t, r.stack, r.id, mark, orderCase{}, sent)
		})
	}
}

// 等作答时派来的一条排在后面；控制面重启、主人答完、回合还在跑时又派来一条：不越过先派的。
func TestE2EOrderAskThenRestartRealOmp(t *testing.T) {
	r := newResendRig(t)
	r.llm.script = map[string]runCall{"quiz": {"ask", map[string]any{"i": "x", "html": `<form><fieldset><legend>Q</legend><label><input type="radio" name="a" value="x"> X</label></fieldset></form>`}}}
	r.create()
	r.idle(r.id)
	require.NoError(t, r.srv.Threads.Command(context.Background(), r.id, json.RawMessage(`{"type":"prompt","message":"RUN-quiz"}`), func(json.RawMessage) {}))
	r.waitThread(r.id, 60*time.Second, func(v threadView) bool { return v.State == "awaiting_input" })
	deliver := func(m string, n int) {
		_, err := r.srv.Threads.Deliver(context.Background(), r.id, threads.AutoMessage{Text: m, Steer: true, InOrder: true}, nil)
		require.NoError(t, err)
		require.Eventually(t, func() bool { return r.queued("ar-") == n }, 60*time.Second, 50*time.Millisecond)
	}
	deliver("ar-1", 1)
	r.restart()
	ws := r.dialRaw()
	ws.send(map[string]any{"type": "sub", "threadId": r.id, "afterSeq": 0})
	ws.answerAsk(r.id)
	r.ranAndHeld("quiz") // 答完了，回合停在模型端
	deliver("ar-2", 2)
	close(r.llm.gate("quiz"))
	assertOrder(t, r.stack, r.id, "ar-", orderCase{}, []string{"ar-1", "ar-2"})
}

// agent 正等主人作答时控制面重启，重新接上 agent 之前就来了分享、派活与没写明方式的一条：提问还在、答得了，几条排在后面按序执行。
func TestE2EOrderRestartDuringAskRealOmp(t *testing.T) {
	r := newResendRig(t)
	ask := runCall{"ask", map[string]any{"i": "x", "html": `<form><fieldset><legend>Q</legend><label><input type="radio" name="a" value="x"> X</label></fieldset></form>`}}
	r.llm.script = map[string]runCall{"quiz0": ask, "quiz1": ask}
	for i, how := range []string{"正常关停", "突然被杀"} {
		t.Run(how, func(t *testing.T) {
			name, mark := fmt.Sprintf("quiz%d", i), fmt.Sprintf("rq%d-", i)
			close(r.llm.gate(name))
			r.create()
			r.idle(r.id)
			require.NoError(t, r.srv.Threads.Command(context.Background(), r.id, json.RawMessage(`{"type":"prompt","message":"RUN-`+name+`"}`), func(json.RawMessage) {}))
			asking := func(v threadView) bool { return v.State == "awaiting_input" }
			r.waitThread(r.id, 60*time.Second, asking)

			release := make(chan struct{})
			r.onStart = func() { r.srv.Threads.HookAgentStream(func(uint64) { <-release }) }
			defer func() { r.onStart = nil }()
			if i == 0 {
				r.restart()
			} else {
				r.stack.kill() // r.kill 杀的是 agent
			}
			sent := orderSends(t, r.stack, r.id, mark, orderCase{how: "提问", mix: "H A"})
			sent = append(sent, mark+"3")
			require.NoError(t, r.srv.Threads.CommandKeyed(context.Background(), r.id, "key-"+r.id+mark, json.RawMessage(`{"type":"prompt","message":"`+mark+`3"}`), func(json.RawMessage) {}))
			close(release)
			require.Eventually(t, func() bool { return r.queued(mark) == 3 }, 60*time.Second, 50*time.Millisecond, "三条都排进了 agent")
			v := r.waitThread(r.id, 10*time.Second, asking)
			assert.Equal(t, "awaiting_input", string(v.State), "提问还在")

			ws := r.dialRaw()
			ws.send(map[string]any{"type": "sub", "threadId": r.id, "afterSeq": 0})
			ws.answerAsk(r.id)
			assertOrder(t, r.stack, r.id, mark, orderCase{}, sent)
		})
	}
}

// 回合中途 agent 崩溃：重启后自动续跑一次；崩溃后马上来的几条不丢、不重复、先后不变。
func TestE2EOrderCrashRealOmp(t *testing.T) {
	r := newResendRig(t)
	for i, mix := range []string{"", "P C P"} {
		t.Run("随后发来="+mix, func(t *testing.T) {
			name, mark := fmt.Sprintf("crash%d", i), fmt.Sprintf("cr%d-", i)
			r.create()
			r.idle(r.id)
			require.NoError(t, r.srv.Threads.Command(context.Background(), r.id, json.RawMessage(`{"type":"prompt","message":"RUN-`+name+`"}`), func(json.RawMessage) {}))
			r.ranAndHeld(name)
			r.kill()
			sent := orderSends(t, r.stack, r.id, mark, orderCase{how: "崩溃", mix: mix})
			close(r.llm.gate(name))
			if mix == "" {
				require.Eventually(t, func() bool { return len(userTexts(t, r.stack, r.id, "auto-resume")) == 1 }, 60*time.Second, 50*time.Millisecond, "自动续跑")
			}
			assertOrder(t, r.stack, r.id, mark, orderCase{}, sent)
			assert.LessOrEqual(t, len(userTexts(t, r.stack, r.id, "auto-resume")), 1)
		})
	}
}
