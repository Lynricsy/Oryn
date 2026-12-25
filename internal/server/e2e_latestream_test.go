package server

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"golang.org/x/sys/unix"

	"github.com/Lynricsy/Oryn/internal/config"
	"github.com/Lynricsy/Oryn/internal/threads"
)

// lateStream 扣住旧连接上打开的一条 agent 流：它到了接手的地方，新连接的流已经在用时才放行。
type lateStream struct {
	release func()
	// next 是放行之后又打开的流（控制面放弃了在用的那条，环境端重开）。hold 为真时它先停下，等 resume。
	next   chan struct{}
	resume func()
}

func holdLateStream(t *testing.T, s *stack, orbID, threadID string, holdNext bool) *lateStream {
	t.Helper()
	held, release, resume := make(chan struct{}), make(chan struct{}), make(chan struct{})
	l := &lateStream{next: make(chan struct{}), release: sync.OnceFunc(func() { close(release) }), resume: sync.OnceFunc(func() { close(resume) })}
	var mu sync.Mutex
	n, released := 0, false
	s.srv.Threads.HookAgentStream(func(uint64) {
		mu.Lock()
		n++
		i, late := n, released
		mu.Unlock()
		switch {
		case i == 1:
			close(held)
			<-release
			mu.Lock()
			released = true
			mu.Unlock()
		case late || i == 3:
			select {
			case <-l.next:
			default:
				close(l.next)
			}
			if holdNext {
				<-resume
			}
		}
	})
	t.Cleanup(func() { s.srv.Threads.HookAgentStream(nil); l.release(); l.resume() })
	s.srv.Orbs.Kick(orbID, "test")
	select {
	case <-held:
	case <-time.After(30 * time.Second):
		t.Fatal("旧连接上没有打开 agent 流")
	}
	s.srv.Orbs.Kick(orbID, "test")
	askAgent(t, s, threadID, `{"type":"get_state"}`) // 有应答说明新连接的流已接手
	return l
}

// reopened 报告放行之后环境端有没有重开流（在用的流被顶掉过）。
func (l *lateStream) reopened() bool {
	select {
	case <-l.next:
		return true
	case <-time.After(time.Second):
		return false
	}
}

// countStored 是前 n 条里落库的条数：每四条的第二条要应答、不落库。
func countStored(n int) int { return n - (n+2)/4 }

func askAgent(t *testing.T, s *stack, threadID, frame string) json.RawMessage {
	t.Helper()
	got := make(chan json.RawMessage, 1)
	require.NoError(t, s.srv.Threads.Command(context.Background(), threadID, json.RawMessage(frame), func(b json.RawMessage) { got <- b }))
	select {
	case b := <-got:
		return b
	case <-time.After(30 * time.Second):
		t.Fatal("agent 没有应答 " + frame)
		return nil
	}
}

// procOf 是这台 orb 里某个程序的 pid。
func procOf(t *testing.T, s *stack, orbID, bin string) int {
	t.Helper()
	home := "HOME=" + s.drv.HomeDir(orbID)
	var pids []int
	procs, _ := filepath.Glob("/proc/[0-9]*/exe")
	for _, p := range procs {
		if exe, err := os.Readlink(p); err != nil || exe != bin {
			continue
		}
		env, _ := os.ReadFile(filepath.Join(filepath.Dir(p), "environ"))
		if pid, _ := strconv.Atoi(filepath.Base(filepath.Dir(p))); strings.Contains(string(env), home) {
			pids = append(pids, pid)
		}
	}
	require.Len(t, pids, 1, "应恰好有一个 %s", bin)
	return pids[0]
}

// waitStopped 等进程的每个线程都停住。发出 SIGSTOP 不等于已经停住：正阻塞在读标准输入的线程这时还能把刚写来的内容读走，
// 之后就看不到积压了。
func waitStopped(t *testing.T, pid int) {
	t.Helper()
	require.Eventually(t, func() bool {
		stats, _ := filepath.Glob(fmt.Sprintf("/proc/%d/task/*/stat", pid))
		for _, f := range stats {
			b, err := os.ReadFile(f)
			if err != nil {
				return false
			}
			// 程序名在括号里，可能含空格；状态是最后一个右括号之后的第一个字段
			if st := string(b[strings.LastIndexByte(string(b), ')')+1:]); !strings.HasPrefix(st, " T") {
				return false
			}
		}
		return len(stats) > 0
	}, 20*time.Second, time.Millisecond, "进程没有停住")
}

// unread 是进程标准输入里还没读走的字节数。
func unread(t *testing.T, pid int) int {
	t.Helper()
	f, err := os.OpenFile(fmt.Sprintf("/proc/%d/fd/0", pid), os.O_RDONLY|syscall.O_NONBLOCK, 0)
	require.NoError(t, err)
	defer f.Close()
	n, err := unix.IoctlGetInt(int(f.Fd()), unix.TIOCINQ)
	require.NoError(t, err)
	return n
}

// 新连接的 agent 流已经在用，旧连接上打开的那条这时才轮到处理。不论它落在哪一处，每条消息都恰好执行一次、
// 回执与库里的记录一致、输出不缺不重，停止只作用于发起时的那个回合。
// 采用迟到的流时，环境端会在约 200 毫秒后重开一条并补发，其余各项同样成立；只有「流重开」能看出差别。
func TestFullStackLateStream(t *testing.T) {
	agent, orbd := filepath.Join(binDir, "fakeomp"), filepath.Join(binDir, "orbd")
	for _, cell := range []string{"写出前", "已写出未应答", "应答途中", "输出途中", "停止未应答"} {
		t.Run(cell, func(t *testing.T) {
			s := newStack(t, config.Idle{AgentIdle: config.Duration(time.Hour), UserIdle: config.Duration(time.Hour), StopAfterFrozen: config.Duration(24 * time.Hour)})
			t.Setenv("FAKEOMP_USER_FRAMES", "1")
			if cell == "输出途中" {
				t.Setenv("FAKEOMP_DELAY_MS", "150") // 输出要跨过放行的那一刻
			}
			var created struct {
				Thread threadView `json:"thread"`
			}
			s.rest("POST", "/api/v1/threads", map[string]any{"prompt": "hello", "executor": map[string]any{"kind": "new_orb", "provider": "local"}}, &created, 201)
			th := s.waitThread(created.Thread.ID, 60*time.Second, func(v threadView) bool { return v.State == "idle" })

			signal := func(bin string, sig syscall.Signal) int {
				pid := procOf(t, s, th.OrbID, bin)
				require.NoError(t, syscall.Kill(pid, sig))
				if sig == syscall.SIGSTOP {
					t.Cleanup(func() { _ = syscall.Kill(pid, syscall.SIGCONT) })
					waitStopped(t, pid)
				}
				return pid
			}
			page := newPageView(t, s, th.ID)
			defer func() {
				if t.Failed() {
					logSends(t, s, th.ID)
				}
			}()
			var want []string
			var mu sync.Mutex
			acks := map[string]string{}
			sends := func() string {
				var out string
				require.NoError(t, s.srv.Store.DB.QueryRow(`SELECT COALESCE(group_concat(state), '') FROM (SELECT state FROM thread_sends WHERE thread_id = ? AND key <> 'first-message' ORDER BY seq)`, th.ID).Scan(&out))
				return out
			}
			accepted := func(n int) {
				require.Eventually(t, func() bool { v := sends(); return v != "" && strings.Count(v, ",")+1 >= n }, 20*time.Second, 5*time.Millisecond, "没有受理：%s", sends())
			}
			// 页面发的与派来的交替，派来的一条等应答（不落库）、一条不等；body 接在标记后面
			post := func(n int, body string) {
				for range n {
					i := len(want)
					m := fmt.Sprintf("ls-%d", i)
					want = append(want, m)
					if i%2 == 0 {
						page.ws.send(map[string]any{"type": "cmd", "threadId": th.ID, "id": m, "key": "key-" + th.ID + m, "frame": map[string]any{"type": "prompt", "message": m + body, "streamingBehavior": "followUp"}})
						accepted(countStored(i + 1)) // 走网络：受理了才发下一条
						continue
					}
					ack := func(err error) {
						mu.Lock()
						defer mu.Unlock()
						acks[m] += fmt.Sprint(err)
					}
					if i%4 == 3 {
						ack = nil // 不等应答的派发：落库，由控制面保证送达
					}
					_, err := s.srv.Threads.Deliver(context.Background(), th.ID, threads.AutoMessage{Text: m + body}, ack)
					require.NoError(t, err)
				}
			}
			// piled 等写给停住的 agent 的内容到齐（两次读数相同且都已写出）
			piled := func(pid int) {
				last := 0
				require.Eventually(t, func() bool {
					n := unread(t, pid)
					ok := n > 0 && n == last && !strings.Contains(sends(), "queued")
					last = n
					return ok
				}, 20*time.Second, 50*time.Millisecond, "没有写到 agent")
			}

			l := holdLateStream(t, s, th.OrbID, th.ID, cell == "写出前")
			var reopened, stopped bool
			var stopTurn string
			switch cell {
			case "写出前":
				l.release()
				reopened = l.reopened()
				post(4, "")
				l.resume()
			case "已写出未应答":
				pid := signal(agent, syscall.SIGSTOP)
				post(4, "")
				piled(pid)
				l.release()
				reopened = l.reopened()
				signal(agent, syscall.SIGCONT)
			case "应答途中":
				pid := signal(agent, syscall.SIGSTOP)
				post(4, "")
				piled(pid)
				signal(orbd, syscall.SIGSTOP)
				signal(agent, syscall.SIGCONT)
				require.Eventually(t, func() bool { return len(userTexts(t, s, th.ID, "ls-")) == 4 }, 30*time.Second, 10*time.Millisecond, "agent 没有执行")
				l.release()
				time.Sleep(200 * time.Millisecond) // 环境端停着，看不到它重开流；给放行的那条走完接手的时间
				signal(orbd, syscall.SIGCONT)
				reopened = l.reopened()
			case "输出途中":
				post(1, " "+strings.TrimSpace(strings.Repeat("0123456789 ", 60)))
				page.waitDeltas(5)
				post(3, "")
				l.release()
				reopened = l.reopened()
			case "停止未应答":
				// 要停的那条提问后一直等作答，不停就不会自己结束：后面不论多慢，在跑的都是它
				post(1, " please ask me")
				page.waitFrame("extension_ui_request")
				post(3, "")
				require.Eventually(t, func() bool { return !strings.Contains(sends(), "queued") }, 10*time.Second, 5*time.Millisecond)
				var st struct {
					Data struct {
						Turn string `json:"orynTurn"`
					} `json:"data"`
				}
				require.NoError(t, json.Unmarshal(askAgent(t, s, th.ID, `{"type":"get_state"}`), &st))
				stopTurn = st.Data.Turn
				running, err := s.srv.Threads.RunningTurn(context.Background(), th.ID)
				require.NoError(t, err)
				require.NotNil(t, running)
				require.Equal(t, stopTurn, running.ID)
				require.True(t, strings.HasPrefix(running.Text, "ls-0 "), "在跑的不是要停的那条：%s", running.Text)
				pid := signal(agent, syscall.SIGSTOP)
				page.ws.send(map[string]any{"type": "cmd", "threadId": th.ID, "id": "stop", "frame": map[string]any{"type": "abort", "orynTurn": stopTurn}})
				require.Eventually(t, func() bool { return unread(t, pid) > 0 }, 20*time.Second, 5*time.Millisecond, "停止没有写到 agent")
				l.release()
				reopened = l.reopened()
				signal(agent, syscall.SIGCONT)
				stopped = true
			}
			assert.False(t, reopened, "迟到的流顶掉了在用的流")
			assert.Eventually(t, func() bool { return len(userTexts(t, s, th.ID, "ls-")) >= len(want) }, 60*time.Second, 20*time.Millisecond, "有消息没执行")
			s.waitThread(th.ID, 60*time.Second, func(v threadView) bool { return v.State == "idle" })
			page.settle()
			unanswered := 0
			if stopped {
				unanswered = 1
			}
			assert.Eventually(t, func() bool { return len(page.unanswered(want)) == unanswered }, 20*time.Second, 50*time.Millisecond, "页面上没有答复")

			got := userTexts(t, s, th.ID, "ls-")
			for i := range got {
				got[i], _, _ = strings.Cut(got[i], " ")
			}
			assert.Equal(t, want, got, "agent 实际收到")
			for i, m := range want {
				if i%4 == 3 {
					continue
				}
				if i%2 == 0 {
					assert.Equal(t, []bool{true}, page.res[m], "%s 的回执", m)
				} else {
					mu.Lock()
					assert.Equal(t, "<nil>", acks[m], "%s 的回执", m)
					mu.Unlock()
				}
			}
			state := sends()
			assert.Equal(t, "done,done,done", state, "库里的记录")
			assert.Empty(t, copies(t, s, th.ID), "还给主人的")
			assert.Equal(t, want, page.users(), "页面上的消息")
			unfinished := page.unanswered(want)
			if stopped {
				assert.Equal(t, []bool{true}, page.res["stop"], "停止的回执")
				assert.Equal(t, []string{"ls-0"}, unfinished, "只有发起时那个回合被停")
			} else {
				assert.Empty(t, unfinished, "没答完的")
			}
			full, broken := page.outputs()
			assert.Empty(t, broken, "流式输出缺了或重了")
			t.Logf("%s：流重开=%v 执行=%v 回执=%v/%v 记录=%s 流式完整=%d 没答完=%v", cell, reopened, got, page.res, acks, state, full, unfinished)
		})
	}
}

// pageView 是一个打开着的线程页收到的东西：命令回执、按消息攒起来的流式输出，以及对话条目。
type pageView struct {
	t  *testing.T
	s  *stack
	id string
	ws *wsClient

	res    map[string][]bool
	stream map[string]string // messageId → 收到的 text_delta 相连
	final  map[string]string // messageId → text_end 给出的全文
	deltas int
}

func newPageView(t *testing.T, s *stack, threadID string) *pageView {
	p := &pageView{t: t, s: s, id: threadID, ws: s.dial(), res: map[string][]bool{}, stream: map[string]string{}, final: map[string]string{}}
	p.ws.send(map[string]any{"type": "sub", "threadId": threadID})
	p.ws.until(10*time.Second, func(m wsMsg) bool { return m.Type == "thread.snapshot" })
	return p
}

func (p *pageView) take(m wsMsg) {
	if m.Type == "res" {
		var r struct {
			Success bool `json:"success"`
		}
		_ = json.Unmarshal(m.Response, &r)
		p.res[m.ID] = append(p.res[m.ID], r.Success)
		return
	}
	if m.frameType() != "message_update" {
		return
	}
	var f struct {
		MessageID string `json:"messageId"`
		Event     struct {
			Type    string `json:"type"`
			Delta   string `json:"delta"`
			Content string `json:"content"`
		} `json:"assistantMessageEvent"`
	}
	_ = json.Unmarshal(m.Frame, &f)
	switch f.Event.Type {
	case "text_delta":
		p.stream[f.MessageID] += f.Event.Delta
		p.deltas++
	case "text_end":
		p.final[f.MessageID] = f.Event.Content
	}
}

func (p *pageView) waitDeltas(n int) {
	p.t.Helper()
	from := p.deltas
	p.ws.until(30*time.Second, func(m wsMsg) bool { p.take(m); return p.deltas >= from+n })
}

func (p *pageView) waitFrame(typ string) {
	p.t.Helper()
	p.ws.until(30*time.Second, func(m wsMsg) bool { p.take(m); return m.frameType() == typ })
}

// settle 收完已经推来的消息。
func (p *pageView) settle() {
	p.ws.send(map[string]any{"type": "cmd", "threadId": p.id, "id": "settle", "frame": map[string]any{"type": "get_state"}})
	p.ws.until(20*time.Second, func(m wsMsg) bool { p.take(m); return m.Type == "res" && m.ID == "settle" })
	delete(p.res, "settle")
}

// users 是对话里依次出现的、带标记的用户消息。
func (p *pageView) users() (out []string) {
	for _, m := range p.s.userTexts(p.id) {
		if strings.HasPrefix(m, "ls-") {
			out = append(out, m[:4])
		}
	}
	return out
}

// unanswered 是对话里没有完整答复的消息。
func (p *pageView) unanswered(want []string) (out []string) {
	var b json.RawMessage
	p.s.rest("GET", "/api/v1/threads/"+p.id+"/entries?limit=500", nil, &b, 200)
	all := string(b)
	for _, m := range want {
		if !strings.Contains(all, "You said: "+m) {
			out = append(out, m)
		}
	}
	return out
}

func (p *pageView) outputs() (full int, broken []string) {
	for id, text := range p.final {
		if p.stream[id] == text {
			full++
		} else {
			broken = append(broken, fmt.Sprintf("%s 收到 %d 字，应为 %d 字", id, len(p.stream[id]), len(text)))
		}
	}
	return full, broken
}
