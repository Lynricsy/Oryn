package threads

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/ids"
	"github.com/Lynricsy/Oryn/internal/link"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

// outcomeRec 记下回告给不看网页的发送方的结局。
type outcomeRec struct {
	mu  sync.Mutex
	got []SendOutcome
}

func (r *outcomeRec) add(_ context.Context, _ bool, batch []SendOutcome) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.got = append(r.got, batch...)
}

func (r *outcomeRec) wait(t *testing.T, want ...bool) {
	t.Helper()
	require.EventuallyWithT(t, func(c *assert.CollectT) {
		r.mu.Lock()
		defer r.mu.Unlock()
		got := []bool{}
		for _, o := range r.got {
			got = append(got, o.Delivered)
		}
		assert.Equal(c, want, got)
	}, 10*time.Second, 5*time.Millisecond)
}

// killed 模拟控制面被强杀后重启：旧服务没有机会收尾。
func (f *fixture) killed() *fixture {
	f.t.Helper()
	s := New(Config{DataDir: f.t.TempDir()}, f.st, f.orbs)
	f.t.Cleanup(s.Close)
	return &fixture{t: f.t, ctx: f.ctx, st: f.st, orbs: f.orbs, sink: f.sink, s: s}
}

// again 重启控制面（kill 为真时是强杀），再接上进程 proc 的 agent。
func again(t *testing.T, f *fixture, id, proc string, kill bool) (*fixture, *agentConn, *outcomeRec, *noticeRec) {
	t.Helper()
	f2 := f.killed
	if !kill {
		f2 = f.restart
	}
	g := f2()
	g.s.sendCheck = 5 * time.Millisecond
	rec, notices := &outcomeRec{}, &noticeRec{}
	g.s.SetSendOutcomes(rec.add)
	g.s.SetSink(notices)
	th, err := g.s.get(g.ctx, id)
	require.NoError(t, err)
	return g, onProc(th, proc, g.s), rec, notices
}

// accept 让 agent 收下 a 上写出的每一条命令（还没读到）。
func (f *fixture) accept(th *thread, a *agentConn) int {
	n := 0
	for _, fr := range sent(a) {
		if typ, _, _ := frameHeader(json.RawMessage(fr)); messageCommands[typ] || typ == "steer_subagent" {
			f.respond(th, fr, true, `{"agentInvoked":true}`)
			n++
		}
	}
	return n
}

func bothRestarts(t *testing.T, run func(t *testing.T, kill bool)) {
	for _, kill := range []bool{false, true} {
		t.Run(map[bool]string{false: "正常重启", true: "强杀"}[kill], func(t *testing.T) { run(t, kill) })
	}
}

// 命令行发的消息不带键，在它报错之后控制面才重新起来：重启前没写给 agent 的（含更换环境期间暂持的）、写出或收下之后进程没了的，
// 都恰好还给主人一份并回告，不执行；读到过的不还。
func TestKeylessSendReturned(t *testing.T) {
	frames := map[string]string{
		"send 与 attach": `{"type":"prompt","message":"命令行发的","streamingBehavior":"steer"}`,
		"send --queue":  `{"type":"prompt","message":"命令行发的","streamingBehavior":"followUp"}`,
		"rpc":           promptText("命令行发的"),
		"rpc steer":     `{"type":"steer","message":"命令行发的"}`,
		"follow_up":     `{"type":"follow_up","message":"命令行发的"}`,
	}
	for _, stage := range []string{"没写出", "暂持", "写出未应答", "收下未读到", "读到"} {
		for name, frame := range frames {
			t.Run(stage+"/"+name, func(t *testing.T) {
				bothRestarts(t, func(t *testing.T, kill bool) {
					f, th := startingThread(t)
					var a *agentConn
					var op string
					switch stage {
					case "没写出":
					case "暂持":
						op = f.startSwap(th.orbID)
					default:
						a = onProc(th, "bootA.1", f.s)
					}
					f.sendKeyed(th.id, "", frame, noReply)
					if stage == "收下未读到" || stage == "读到" {
						require.Equal(t, 1, f.accept(th, a))
					}
					if stage == "读到" {
						f.userEntry(th.id, "e1", "命令行发的")
					}
					g, a2, rec, _ := again(t, f, th.id, "bootA.2", kill)
					if stage == "暂持" {
						th2, err := g.s.get(g.ctx, th.id)
						require.NoError(t, err)
						g.releaseNow(th2, op)
					}
					if stage == "读到" {
						require.Eventually(t, func() bool { return g.openSends(th.id) == 0 }, 10*time.Second, 5*time.Millisecond)
						assert.Empty(t, g.copies(th.id))
					} else {
						g.waitCopies(th.id, "命令行发的")
						rec.wait(t, false)
					}
					assert.Zero(t, countText(sent(a2), "命令行发的"))

					// 再重启一次：不再还一份，也不执行
					h, a3, rec3, _ := again(t, g, th.id, "bootA.3", kill)
					assert.Zero(t, countText(sent(a3), "命令行发的"))
					assert.Len(t, h.copies(th.id), map[bool]int{true: 0, false: 1}[stage == "读到"])
					assert.Empty(t, rec3.got)
				})
			})
		}
	}
}

func (f *fixture) openSends(threadID string) int {
	f.t.Helper()
	var n int
	require.NoError(f.t, f.st.DB.QueryRowContext(f.ctx, `SELECT count(*) FROM thread_sends WHERE thread_id = ? AND frame IS NOT NULL`, threadID).Scan(&n))
	return n
}

// Telegram 的消息按更新编号去重，重启后续投：同一条再送来只执行一次（送达很久以后也是），正文相同、编号不同的两条各执行一次；
// 读到之后才回告「已发送」。
func TestTelegramSendResumes(t *testing.T) {
	bothRestarts(t, func(t *testing.T, kill bool) {
		f, th := startingThread(t)
		send := func(f *fixture, id string) error {
			return f.s.TelegramCommand(f.ctx, th.id, TelegramKeyPrefix+"bot_"+id, prompt("继续"), noReply)
		}
		require.NoError(t, send(f, "1"))
		require.NoError(t, send(f, "2"))
		g, a, rec, _ := again(t, f, th.id, "bootA.1", kill)
		require.NoError(t, send(g, "2")) // 落了库、没来得及向 Telegram 确认
		th2, err := g.s.get(g.ctx, th.id)
		require.NoError(t, err)
		frames := sent(a)
		require.Equal(t, 2, countText(frames, "继续"))
		assert.Empty(t, rec.got, "进了对话才算送达")
		for _, fr := range frames {
			if countText([]string{fr}, "继续") == 1 {
				g.respond(th2, fr, true, `{"agentInvoked":true}`)
				g.s.onFrame(g.ctx, th2, th2.orbID, userStart(t, "继续"))
			}
		}
		rec.wait(t, true) // 第二条的应答由再次送来的那次收下

		// 送达 30 小时之后又受理了别的消息，旧键随之清理；这时再送来的同一条仍认得出，网页的键已经清掉
		g.sendKeyed(th.id, "web-key-1", promptText("网页发的"), noReply)
		_, err = g.st.DB.ExecContext(g.ctx, `UPDATE thread_sends SET created_at = created_at - ?, frame = NULL, state = 'done'`, (30 * time.Hour).Milliseconds())
		require.NoError(t, err)
		g.sendKeyed(th.id, "web-key-2", promptText("别的"), noReply)
		assert.Empty(t, g.sendState(th.id, "web-key-1"))
		g, a, _, _ = again(t, g, th.id, "bootA.1", kill)
		require.NoError(t, send(g, "1"))
		assert.Zero(t, countText(sent(a), "继续"))
		assert.Equal(t, sendDone, g.sendState(th.id, TelegramKeyPrefix+"bot_1"))
		assert.Empty(t, g.copies(th.id))
	})
}

// Telegram 已经回过「已发送」（agent 收下了），还没读到进程就没了：不能停在「已发送」，恰好回告一次没有确认，正文还给主人。
func TestTelegramAcceptedThenLost(t *testing.T) {
	bothRestarts(t, func(t *testing.T, kill bool) {
		f, th := startingThread(t)
		a := onProc(th, "bootA.1", f.s)
		reply := make(lateReply, 1)
		require.NoError(t, f.s.TelegramCommand(f.ctx, th.id, TelegramKeyPrefix+"bot_1", prompt("继续"), reply.fn))
		require.Equal(t, 1, f.accept(th, a))
		require.Equal(t, "ok", reply.code(t))
		g, a2, rec, _ := again(t, f, th.id, "bootA.2", kill)
		g.waitCopies(th.id, "继续")
		rec.wait(t, false)
		assert.Zero(t, countText(sent(a2), "继续"))
		h, _, rec3, _ := again(t, g, th.id, "bootA.3", kill)
		assert.Equal(t, []string{"继续"}, h.copies(th.id))
		assert.Empty(t, rec3.got)
	})
}

// 已经还给主人的 Telegram 消息又取到一次：得到「没有送达」，不执行、不再还一份。
func TestTelegramReturnedNotSentAgain(t *testing.T) {
	f, th := startingThread(t)
	a := onProc(th, "bootA.1", f.s)
	key := TelegramKeyPrefix + "bot_1"
	require.NoError(t, f.s.TelegramCommand(f.ctx, th.id, key, prompt("继续"), noReply))
	require.Equal(t, 1, countText(sent(a), "继续"))
	g, a2, rec, _ := again(t, f, th.id, "bootA.2", true)
	g.waitCopies(th.id, "继续")
	rec.wait(t, false)
	reply := make(lateReply, 1)
	if err := g.s.TelegramCommand(g.ctx, th.id, key, prompt("继续"), reply.fn); err != nil {
		assert.Equal(t, CodeSendReturned, errCode(err))
	} else {
		assert.Equal(t, CodeSendReturned, reply.code(t))
	}
	assert.Zero(t, countText(sent(a2), "继续"))
	assert.Equal(t, []string{"继续"}, g.copies(th.id))
}

// 网页与接口传来的键不能冒充控制面补的键。
func TestReservedKeysRejected(t *testing.T) {
	f, th := startingThread(t)
	for _, key := range []string{keylessPrefix + "abcdefgh", TelegramKeyPrefix + "abcdefgh"} {
		assert.Equal(t, "invalid", errCode(f.s.CommandKeyed(f.ctx, th.id, key, prompt("冒充"), noReply)))
	}
	assert.Zero(t, f.openSends(th.id))
}

// 停下当时的回合再发、发给某个子 agent：换了进程或重启之后，那个对象可能已经换了。网页与命令行发的都只还给主人，写明原来要做什么，
// 正在跑的回合不停，主会话与同名的子 agent 都收不到。
func TestLostTargetReturned(t *testing.T) {
	for cmd, tc := range map[string]struct{ frame, note string }{
		"abort_and_prompt": {`{"type":"abort_and_prompt","message":"改做这个","orynTurn":"A"}`, "没有停止任何回合"},
		"steer_subagent":   {`{"type":"steer_subagent","subagentId":"Scout","message":"改做这个"}`, "子 agent Scout"},
	} {
		for _, key := range []string{"web-key-1", ""} {
			t.Run(cmd+"/键="+key, func(t *testing.T) {
				bothRestarts(t, func(t *testing.T, kill bool) {
					f, th := startingThread(t)
					op := ""
					if cmd == "abort_and_prompt" { // 没有在跑的回合时不受理；更换环境期间受理了、还没写给 agent
						onProc(th, "bootA.1")
						f.s.onFrame(f.ctx, th, th.orbID, []byte(`{"type":"agent_start"}`))
						f.s.onFrame(f.ctx, th, th.orbID, []byte(`{"type":"oryn_turn","turn":"A"}`))
						op = f.startSwap(th.orbID)
					}
					f.sendKeyed(th.id, key, tc.frame, noReply)
					g, a, _, notices := again(t, f, th.id, "bootA.2", kill)
					th2, err := g.s.get(g.ctx, th.id)
					require.NoError(t, err)
					g.s.onFrame(g.ctx, th2, th2.orbID, []byte(`{"type":"oryn_turn","turn":"B"}`))
					if op != "" {
						g.releaseNow(th2, op)
					}
					g.waitCopies(th.id, "改做这个")
					for _, fr := range sent(a) {
						typ, _, _ := frameHeader(json.RawMessage(fr))
						assert.NotContains(t, []string{"abort", "abort_and_prompt", "steer_subagent", "prompt", "steer", "follow_up"}, typ)
					}
					if cmd == "steer_subagent" || key != "" {
						assert.Eventually(t, func() bool { return notices.has(tc.note) }, 10*time.Second, 5*time.Millisecond)
					}
				})
			})
		}
	}
}

// 只重启控制面、agent 进程没换，写出过、没等到应答：不再写出，用同一个键问 Core。没收到过的还给主人一份；收到过的不还，等它读到。
// Core 的键已经忘了时看排队区，都没有才说无法确认。
func TestWrittenAskedNotRewritten(t *testing.T) {
	frames := map[string]string{
		"prompt":           promptText("改做这个"),
		"abort_and_prompt": `{"type":"abort_and_prompt","message":"改做这个","orynTurn":"A"}`,
		"steer_subagent":   `{"type":"steer_subagent","subagentId":"Scout","message":"改做这个"}`,
	}
	for cmd, frame := range frames {
		for _, key := range []string{"", "web-key-1"} {
			if cmd == "prompt" && key != "" {
				continue // 网页的普通消息照旧用同一个键再写一次
			}
			for _, stage := range []string{"没收到过", "排着", "读到了", "键忘了还排着", "键忘了也没排着", "没问成"} {
				if cmd == "steer_subagent" && stage == "键忘了还排着" {
					continue // 子 agent 的排队区不在里面
				}
				t.Run(cmd+"/键="+key+"/"+stage, func(t *testing.T) {
					bothRestarts(t, func(t *testing.T, kill bool) {
						f, th := startingThread(t)
						a := onProc(th, "bootA.1", f.s)
						f.s.onFrame(f.ctx, th, th.orbID, []byte(`{"type":"agent_start"}`))
						f.s.onFrame(f.ctx, th, th.orbID, []byte(`{"type":"oryn_turn","turn":"A"}`))
						sent(a)
						f.sendKeyed(th.id, key, frame, noReply)
						require.Equal(t, 1, countText(sent(a), "改做这个"))
						if strings.HasPrefix(stage, "键忘了") {
							_, err := f.st.DB.ExecContext(f.ctx, `UPDATE thread_sends SET written_at = written_at - ?`, (2 * resendWithin).Milliseconds())
							require.NoError(t, err)
						}

						g, a2, _, _ := again(t, f, th.id, "bootA.1", kill)
						th2, err := g.s.get(g.ctx, th.id)
						require.NoError(t, err)
						ask := func() string {
							var id string
							require.Eventually(t, func() bool {
								for _, fr := range sent(a2) {
									assert.NotContains(t, fr, "改做这个")
									var m struct{ Type, ID, OrynKey string }
									if json.Unmarshal([]byte(fr), &m) == nil && m.OrynKey != "" {
										assert.Equal(t, "get_queue", m.Type)
										id = m.ID
									}
								}
								return id != ""
							}, 10*time.Second, 5*time.Millisecond)
							return id
						}
						answer := func(id, command, rest string) {
							g.s.onFrame(g.ctx, th2, th2.orbID, fmt.Appendf(nil, `{"type":"response","id":%q,"command":%q,%s}`, id, command, rest))
						}
						id := ask()
						assert.Empty(t, g.copies(th.id), "问到之前不下结论")
						if stage == "没问成" {
							answer(id, "get_queue", `"success":false,"error":"`+agentStreamBusy+`"`)
							id = ask()
						}
						queued := ""
						switch stage {
						case "排着", "读到了":
							answer(id, cmd, `"success":true,"data":{"agentInvoked":true}`)
						case "键忘了还排着":
							queued = `{"id":"q1","text":"改做这个"}`
							fallthrough
						default:
							answer(id, "get_queue", `"success":true,"data":{"steering":[],"followUp":[`+queued+`]}`)
						}
						if stage == "读到了" && cmd != "steer_subagent" {
							g.s.onFrame(g.ctx, th2, th2.orbID, userStart(t, "改做这个"))
							assert.Zero(t, g.openSends(th.id))
						}
						if queued != "" || stage == "排着" || stage == "读到了" {
							time.Sleep(50 * time.Millisecond)
							assert.Empty(t, g.copies(th.id))
						} else {
							g.waitCopies(th.id, "改做这个")
							assert.Zero(t, g.openSends(th.id))
						}
						assert.Zero(t, countText(sent(a2), "改做这个"))
					})
				})
			}
		}
	}
}

// 问过之后、结论落库之前控制面又被强杀：再问一次命中的是上次查询的记录，不能当成原命令收到过。Core 照 oryn-command-dedupe.ts 只记第一次
// 执行的应答，重放时换掉 id。断线重连后再问一次也一样。
func TestAskedAgainAfterKill(t *testing.T) {
	const frame = `{"type":"abort_and_prompt","message":"改做这个","orynTurn":"A"}`
	for _, received := range []bool{false, true} {
		t.Run(fmt.Sprintf("收到过=%t", received), func(t *testing.T) {
			f, th := startingThread(t)
			a := onProc(th, "bootA.1", f.s)
			f.s.onFrame(f.ctx, th, th.orbID, []byte(`{"type":"agent_start"}`))
			f.s.onFrame(f.ctx, th, th.orbID, []byte(`{"type":"oryn_turn","turn":"A"}`))
			ran, known := 0, map[string]string{} // Core：执行次数；键 → 第一次执行的应答（不含 id）
			core := func(frames []string) (asked []string) {
				for _, fr := range frames {
					var m struct{ Type, ID, OrynKey string }
					if json.Unmarshal([]byte(fr), &m) != nil || m.OrynKey == "" {
						continue
					}
					if known[m.OrynKey] == "" {
						known[m.OrynKey] = `"command":"get_queue","success":true,"data":{"steering":[],"followUp":[]}`
						if m.Type != "get_queue" {
							ran++
							known[m.OrynKey] = `"command":"` + m.Type + `","success":true,"data":{"agentInvoked":true}`
						}
					}
					asked = append(asked, fmt.Sprintf(`{"type":"response","id":%q,%s}`, m.ID, known[m.OrynKey]))
				}
				return asked
			}
			f.sendKeyed(th.id, "", frame, noReply)
			if frames := sent(a); received {
				require.Len(t, core(frames), 1)
			}
			g := f
			var th2 *thread
			var answers []string
			for range 3 { // 前两次问完就被强杀，应答没有回来
				g, a, _, _ = again(t, g, th.id, "bootA.1", true)
				answers = core(sent(a))
				require.Len(t, answers, 1)
				assert.Empty(t, g.copies(th.id))
			}
			th2, err := g.s.get(g.ctx, th.id)
			require.NoError(t, err)
			g.s.onFrame(g.ctx, th2, th2.orbID, []byte(answers[0]))
			if received {
				assert.Equal(t, 1, ran)
				g.s.onFrame(g.ctx, th2, th2.orbID, userStart(t, "改做这个"))
				time.Sleep(50 * time.Millisecond)
				assert.Empty(t, g.copies(th.id))
			} else {
				g.waitCopies(th.id, "改做这个")
				assert.Zero(t, ran)
			}
			assert.Zero(t, g.openSends(th.id), "没有卡着等待的")
		})
	}
}

// asks 取走写给 agent 的查询的 id；正文一次也不能再写出。
func asks(t *testing.T, frames []string) (ids []string) {
	t.Helper()
	for _, fr := range frames {
		assert.NotContains(t, fr, "改做这个")
		var m struct{ Type, ID, OrynKey string }
		if json.Unmarshal([]byte(fr), &m) == nil && m.OrynKey != "" {
			assert.Equal(t, "get_queue", m.Type)
			ids = append(ids, m.ID)
		}
	}
	return ids
}

const emptyQueue = `{"type":"response","id":%q,"command":"get_queue","success":true,"data":{"steering":[],"followUp":[]}}`

// writtenLost 发一条命令行消息、写给进程 proc，没等到应答控制面就被强杀；返回重启后的一份，agent 还没接上。
func writtenLost(t *testing.T, proc string) (*fixture, *thread) {
	t.Helper()
	f, th := startingThread(t)
	a := onProc(th, proc, f.s)
	f.sendKeyed(th.id, "", promptText("改做这个"), noReply)
	require.Equal(t, 1, countText(sent(a), "改做这个"))
	g := f.killed()
	g.s.sendCheck = 5 * time.Millisecond
	th2, err := g.s.get(g.ctx, th.id)
	require.NoError(t, err)
	return g, th2
}

// 写缓冲满了、查询没写进去：隔一会儿再问，直到问到、进程没了或控制面又重启，都只有一个去向。
func TestAskRetriedWhenStreamFull(t *testing.T) {
	for _, end := range []string{"问到了", "进程退出", "控制面重启"} {
		t.Run(end, func(t *testing.T) {
			g, th := writtenLost(t, "bootA.1")
			a := onProc(th, "bootA.1")
			for range cap(a.out) {
				a.out <- []byte(`{}`)
			}
			th.mu.Lock()
			g.s.onReadyLocked(g.ctx, th)
			th.mu.Unlock()
			time.Sleep(50 * time.Millisecond)
			assert.Empty(t, g.copies(th.id), "没问到，不下结论")
			switch end {
			case "进程退出":
				g.s.onAgentStatus(g.ctx, th.orbID, fmt.Appendf(nil, `{"threadId":%q,"status":"exited"}`, th.id))
				g.waitCopies(th.id, "改做这个")
				time.Sleep(50 * time.Millisecond)
				assert.Empty(t, asks(t, sent(a)), "进程没了就不再问")
				return
			case "控制面重启":
				g, a, _, _ = again(t, g, th.id, "bootA.1", true)
				var err error
				th, err = g.s.get(g.ctx, th.id)
				require.NoError(t, err)
			}
			var ids []string
			require.Eventually(t, func() bool { ids = append(ids, asks(t, sent(a))...); return len(ids) > 0 }, 10*time.Second, 5*time.Millisecond)
			time.Sleep(50 * time.Millisecond)
			require.Empty(t, asks(t, sent(a)), "问出去之后不再重复问")
			g.s.onFrame(g.ctx, th, th.orbID, fmt.Appendf(nil, emptyQueue, ids[0]))
			g.waitCopies(th.id, "改做这个")
			assert.Zero(t, g.openSends(th.id))
		})
	}
}

// 流没断而声明丢了帧：应答可能就在里面，用同一个键重问一次。换流时声明的丢帧早于这条流上的查询，不重问；重连、丢帧与稍后再问
// 碰在一起也只有一个在途。
func TestAskedAgainWhenAnswerLost(t *testing.T) {
	g, th := writtenLost(t, "b.1")
	th.mu.Lock()
	th.agentStatus = apigen.AgentStatusReady
	th.mu.Unlock()
	c1, c2 := net.Pipe()
	cp, err := link.NewConnSession(c1, false)
	require.NoError(t, err)
	orbd, err := link.NewConnSession(c2, true)
	require.NoError(t, err)
	t.Cleanup(func() { _ = cp.Close(); _ = orbd.Close() })
	go func() {
		if st, err := cp.AcceptStream(context.Background()); err == nil {
			g.s.onAgentStream(g.ctx, th.orbID, st.Header, st)
		}
	}()
	st, err := orbd.Open(g.ctx, link.StreamHeader{T: link.StreamAgent, ThreadID: th.id, Proc: "b.1"})
	require.NoError(t, err)
	lines := make(chan string, 256)
	go func() {
		for {
			line, err := st.ReadLine(1 << 20)
			if err != nil {
				return
			}
			lines <- strings.TrimSpace(string(line))
		}
	}()
	write := func(line string) {
		_, err := st.Write([]byte(line + "\n"))
		require.NoError(t, err)
	}
	ask := func() string {
		for {
			select {
			case l := <-lines:
				if ids := asks(t, []string{l}); len(ids) == 1 {
					return ids[0]
				}
			case <-time.After(10 * time.Second):
				t.Fatal("没有等到查询")
			}
		}
	}
	quiet := func() {
		for {
			select {
			case l := <-lines:
				assert.Empty(t, asks(t, []string{l}), "已经有一个在途")
			case <-time.After(100 * time.Millisecond):
				return
			}
		}
	}
	first := ask()
	write(`{"type":"oryn_link_start","seq":1,"lost":true}`)
	th.mu.Lock()
	g.s.onReadyLocked(g.ctx, th)
	for _, r := range th.sends {
		g.s.askLaterLocked(th, r)
	}
	th.mu.Unlock()
	quiet()
	write(`{"type":"oryn_link_start","seq":9,"lost":true}`)
	second := ask()
	require.NotEqual(t, first, second)
	quiet()
	assert.Empty(t, g.copies(th.id), "没问到，不下结论")
	write(fmt.Sprintf(emptyQueue, second))
	g.waitCopies(th.id, "改做这个")
	assert.Zero(t, g.openSends(th.id))
	quiet()
}

// 主人自己停下的：正文照旧还给他，命令行发来的不再发通知；Telegram 那边仍要一个答复。
// 写出后停止、进程随后没了的分不清是谁的缘故，停止被拒的更不是停下的，都照样通知。
func TestOwnerStopNotAnnounced(t *testing.T) {
	stops := map[string]string{"停止": "", "清空排队": `{"type":"queue_clear"}`}
	for _, key := range []string{"", TelegramKeyPrefix + "bot_1"} {
		for _, stage := range []string{"收下后停止", "没写出就停止再重启", "写出后停止再换进程", "停止被拒再换进程", "停止后还排着再换进程", "协调者停止再换进程"} {
			for name, cmd := range stops {
				if cmd != "" && stage != "没写出就停止再重启" || cmd == "" && stage == "没写出就停止再重启" {
					continue
				}
				t.Run(fmt.Sprintf("键=%s/%s/%s", key, stage, name), func(t *testing.T) {
					f, th := startingThread(t)
					rec := &outcomeRec{}
					f.s.SetSendOutcomes(rec.add)
					var a *agentConn
					if cmd == "" {
						a = onProc(th, "bootA.1", f.s)
					}
					require.NoError(t, f.s.commandKeyed(f.ctx, th.id, key, prompt("改做这个"), noReply, f.s.Command))
					if stage == "收下后停止" || stage == "停止后还排着再换进程" {
						require.Equal(t, 1, f.accept(th, a))
					}
					if stage == "协调者停止再换进程" { // 协调者只停自动的回合，与主人的消息撞上时写出的就是这一帧
						th.mu.Lock()
						require.NoError(t, f.s.enqueueLocked(th, []byte(`{"type":"abort"}`), &pendingCmd{cmdType: "abort", origin: originAuto, stops: true}))
						th.mu.Unlock()
					} else if cmd == "" {
						f.abort(th)
						if stage == "停止被拒再换进程" {
							for _, fr := range sent(a) {
								if typ, id, _ := frameHeader(json.RawMessage(fr)); typ == "abort" {
									f.s.onFrame(f.ctx, th, th.orbID, fmt.Appendf(nil, `{"type":"response","id":%q,"command":"abort","success":false,"error":"stale","code":%q}`, id, CodeTurnChanged))
								}
							}
						}
					} else {
						require.NoError(t, f.s.Command(f.ctx, th.id, json.RawMessage(cmd), noReply))
					}
					if stage == "停止后还排着再换进程" {
						f.s.onFrame(f.ctx, th, th.orbID, []byte(`{"type":"queue_update","steering":[],"followUp":[{"id":"q1","text":"改做这个"}]}`))
					}
					g := f
					if stage == "收下后停止" {
						f.s.onFrame(f.ctx, th, th.orbID, []byte(`{"type":"extension_ui_request","id":"u1","method":"set_editor_text","text":"改做这个","prepend":true}`))
					} else {
						g, _, rec, _ = again(t, f, th.id, "bootA.2", true)
					}
					g.waitCopies(th.id, "改做这个")
					if key != "" || strings.HasSuffix(stage, "再换进程") {
						rec.wait(t, false)
						return
					}
					time.Sleep(outcomeWait + 200*time.Millisecond)
					rec.mu.Lock()
					defer rec.mu.Unlock()
					assert.Empty(t, rec.got)
				})
			}
		}
	}
}

// 网页的普通消息与 Telegram 的照旧：同一个进程上用同一个键再写一次（Core 按键去重），不问、不还。
func TestStableKeysRewritten(t *testing.T) {
	for _, key := range []string{"web-key-1", TelegramKeyPrefix + "bot_1"} {
		t.Run(key, func(t *testing.T) {
			bothRestarts(t, func(t *testing.T, kill bool) {
				f, th := startingThread(t)
				a := onProc(th, "bootA.1", f.s)
				require.NoError(t, f.s.commandKeyed(f.ctx, th.id, key, prompt("继续"), noReply, f.s.Command))
				require.Equal(t, 1, countText(sent(a), "继续"))
				g, a2, _, _ := again(t, f, th.id, "bootA.1", kill)
				th2, err := g.s.get(g.ctx, th.id)
				require.NoError(t, err)
				n := 0
				for _, fr := range sent(a2) {
					if countText([]string{fr}, "继续") == 1 {
						assert.Contains(t, fr, `"orynKey":"`+key+`"`)
						g.respond(th2, fr, true, `{"agentInvoked":true}`)
						n++
					}
				}
				assert.Equal(t, 1, n)
				g.s.onFrame(g.ctx, th2, th2.orbID, userStart(t, "继续"))
				assert.Zero(t, g.openSends(th.id))
				assert.Empty(t, g.copies(th.id))
			})
		})
	}
}

// 子 agent 的插话已经被收下、收下它的进程没了：没读到的告诉主人到它的页面取回，不重发；读到的不提。取回后在主输入框，写明原来给谁。
func TestSteeredUnreadIsReported(t *testing.T) {
	bothRestarts(t, func(t *testing.T, kill bool) {
		f, th := startingThread(t)
		a := onProc(th, "bootA.1", f.s)
		for i, m := range []string{"读到的", "没读到的"} {
			f.sendKeyed(th.id, fmt.Sprintf("web-key-%d", i), `{"type":"steer_subagent","subagentId":"Scout","message":"`+m+`"}`, noReply)
		}
		require.Equal(t, 2, f.accept(th, a))
		for file, text := range map[string]string{"s/Scout.jsonl": "读到的", "s/Scout2.jsonl": "没读到的", "s.jsonl": "没读到的"} {
			payload, _ := json.Marshal(map[string]any{"type": "message", "id": "e-" + file, "message": map[string]any{"role": "user", "content": text, "timestamp": 1}})
			_, err := f.st.Q.UpsertEntry(f.ctx, db.UpsertEntryParams{ThreadID: th.id, File: file, EntryID: "e-" + file, Type: "message", Payload: payload})
			require.NoError(t, err)
		}
		g, a2, _, notices := again(t, f, th.id, "bootA.2", kill)
		require.Eventually(t, func() bool { return notices.has("子 agent Scout", "1 条") }, 10*time.Second, 5*time.Millisecond)
		for _, fr := range sent(a2) {
			assert.NotContains(t, fr, "没读到的")
		}
		assert.Empty(t, g.copies(th.id))

		steers, err := g.s.SubagentSteers(g.ctx, th.id, "Scout")
		require.NoError(t, err)
		require.Len(t, steers, 2, "页面按会话记录分出没读到的")
		th2, err := g.s.get(g.ctx, th.id)
		require.NoError(t, err)
		th2.mu.Lock()
		th2.agent = nil // 之后 agent 不在线也取得回
		th2.mu.Unlock()
		require.NoError(t, g.s.CloseSubagentSteer(g.ctx, th.id, "Scout", steers[1].Key, true))
		d, err := g.s.GetComposerDraft(g.ctx, th.id)
		require.NoError(t, err)
		require.Len(t, d.Conflicts, 1)
		assert.Equal(t, "没读到的", d.Conflicts[0].Text)
		assert.True(t, strings.HasSuffix(d.Conflicts[0].Device, "-Scout"))
		assert.False(t, d.Conflicts[0].Auto(), "主人自己写的")

		_, _, _, later := again(t, g, th.id, "bootA.3", kill)
		time.Sleep(50 * time.Millisecond)
		assert.False(t, later.has("子 agent Scout"), "只提一次")
	})
}

// 没有送达的消息里，自动发来的与主人写的按库里的来源分开，不看正文写了什么。
func TestAutoCopiesMarked(t *testing.T) {
	f, th := startingThread(t)
	a := onProc(th, "bootA.1", f.s)
	_, err := f.s.Deliver(f.ctx, th.id, AutoMessage{Text: "自动发来的"}, nil)
	require.NoError(t, err)
	f.sendKeyed(th.id, "web-key-1", promptText("[Oryn message from x] 主人粘贴的"), noReply)
	f.sendKeyed(th.id, "", promptText("命令行发的"), noReply)
	require.Equal(t, 3, f.accept(th, a))
	g, _, rec, notices := again(t, f, th.id, "bootA.2", true)
	g.waitCopies(th.id, "自动发来的", "[Oryn message from x] 主人粘贴的", "命令行发的")
	d, err := g.s.GetComposerDraft(g.ctx, th.id)
	require.NoError(t, err)
	for _, c := range d.Conflicts {
		assert.Equal(t, c.Text == "自动发来的", c.Auto(), c.Text)
	}
	rec.wait(t, false, false) // 自动发来的与命令行发的；主人在网页上发的由页面说明
	assert.True(t, notices.has("自动发来的", "只能复制或丢弃", "刷新页面"))
	assert.False(t, notices.has("自动发来的", "可以取回"))

	// 页面看不到它时照常保存、清空草稿、存过期的副本，都不动它
	auto := func() (n int) {
		d, err := g.s.GetComposerDraft(g.ctx, th.id)
		require.NoError(t, err)
		for _, c := range d.Conflicts {
			if c.Auto() {
				n++
			}
		}
		return n
	}
	for i := range 30 { // 超过冲突副本的上限，旧的会被清掉
		_, err := g.s.PutComposerDraft(g.ctx, th.id, ComposerDraftInput{BaseRev: 0, Text: fmt.Sprint("第", i), Device: fmt.Sprint("dev", i)})
		require.NoError(t, err)
	}
	d, err = g.s.GetComposerDraft(g.ctx, th.id)
	require.NoError(t, err)
	_, err = g.s.PutComposerDraft(g.ctx, th.id, ComposerDraftInput{BaseRev: d.Rev, Device: "dev0"})
	require.NoError(t, err)
	assert.Equal(t, 1, auto())

	// 草稿恰好与副本一字不差：主人自己的算处理过，自动发来的还在，清空草稿之后也在；丢弃照样能删
	_, err = g.st.DB.ExecContext(g.ctx, `DELETE FROM thread_composer_conflicts`)
	require.NoError(t, err)
	for i, dev := range []string{unsentDevice + "tcc_1-unknown", unsentDevice + "tcc_1-unknown" + autoCopy, returnedDevice + "tcc_1-" + returnedMain + autoCopy, returnedDevice + "tcc_1-" + returnedMain, returnedDevice + "tcc_1-Scout"} {
		require.NoError(t, g.st.Q.InsertThreadComposerConflict(g.ctx, db.InsertThreadComposerConflictParams{ThreadID: th.id, ID: fmt.Sprint("tcc_", i), Device: dev, Text: "同一段文字"}))
	}
	for _, text := range []string{"同一段文字", ""} {
		d, err = g.s.GetComposerDraft(g.ctx, th.id)
		require.NoError(t, err)
		_, err = g.s.PutComposerDraft(g.ctx, th.id, ComposerDraftInput{BaseRev: d.Rev, Text: text, Device: "dev0"})
		require.NoError(t, err)
		assert.Equal(t, 2, auto())
		assert.Len(t, g.copies(th.id), 2)
	}
	require.NoError(t, g.s.DeleteComposerConflict(g.ctx, th.id, "tcc_1"))
	assert.Equal(t, 1, auto())

	assert.True(t, ComposerConflict{Device: returnedDevice + ids.New("tcc") + "-" + returnedMain + autoCopy}.Auto())
	assert.False(t, ComposerConflict{Device: returnedDevice + ids.New("tcc") + "-fix" + autoCopy}.Auto(), "子 agent 恰好叫这个名字")
}
