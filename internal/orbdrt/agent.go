package orbdrt

import (
	"bytes"
	"context"
	crand "crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/Lynricsy/Oryn/internal/agentlink"
	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/childproc"
	"github.com/Lynricsy/Oryn/internal/link"
	"github.com/Lynricsy/Oryn/internal/omprpc"
	"github.com/Lynricsy/Oryn/internal/orbsock"
	"github.com/Lynricsy/Oryn/internal/procgroup"
)

const (
	// maxBufferedFrames 是断连期间每线程排队的 omp 帧上限（C2）。
	maxBufferedFrames = 32 << 20
	// termHighWater / termLowWater：帧缓冲 ≥8MiB 时丢弃 terminal_output，回落到 ≤1MiB 后发一次 terminal.gap（M3 2.1）。
	termHighWater = 8 << 20
	termLowWater  = 1 << 20
	// maxCommandLine 是 agent 流上单条命令帧的上限（含内联图片）。
	maxCommandLine = 128 << 20
	// stderrTailLines 是 `exited` 上报的 stderr 尾部行数。
	stderrTailLines = 20
	// stableReady 是 agent 保持就绪多久后重置崩溃重启计数。
	stableReady = time.Minute
	// envRoleTools 是工作线程按 subagent 配置启动时传入 oryn-orb.ts 扩展的工具白名单 JSON 数组环境变量名；
	// 未设置表示不限制，空数组 "[]" 表示禁用全部工具（由 orbd 在 p.Env 之后写入，防止用户密钥覆盖）。
	envRoleTools = "ORYN_ROLE_TOOLS"
	// envBare 为 1 时 oryn-orb.ts 不追加 orb 操作说明（换人查的检查对话）。
	envBare = "ORYN_BARE"
	// envLanguage 是全局语言设置（控制面在 agent.start 下发，约束 omp 标题生成与工具调用 intent 的语言）。
	envLanguage = "ORYN_LANGUAGE"
	// envViewTools 是视图工具契约文件（view-tools.json）的绝对路径（M33）：控制面在 agent.start 下发 viewTools 为真时设置，
	// oryn-orb.ts 读到它才注册 render_ui / render_html；协调宿主不设。
	envViewTools = "ORYN_VIEW_TOOLS"
	// initIDPrefix 标记 orbd 自己发出的初始化命令；其应答不转发给控制面。
	initIDPrefix = "orbd-"
)

// ---- 帧缓冲 ----

type outItem struct {
	seq   uint64
	epoch int
	data  []byte
	// droppable：terminal_output 帧。积压时可丢弃，客户端靠 terminal_snapshot 重同步。
	droppable bool
}

// terminalOutputPrefix 是 omp terminal_output 帧的固定开头（rpc-terminal.ts `#flush` 以 type 起头）。
// 前缀不符只会退化为「不丢弃」。
var terminalOutputPrefix = []byte(`{"type":"terminal_output"`)

func isTerminalOutput(frame []byte) bool { return bytes.HasPrefix(frame, terminalOutputPrefix) }

// outbox 是 omp → 控制面的帧队列：帧带序号，写出后保留到控制面确认（oryn_link_ack）为止，
// 新流上从控制面确认的位置之后重写（见 internal/agentlink）。超过 32MiB 时整体丢弃并记 lost，
// 下一次 oryn_link_start 向控制面声明。单帧本身超过整个预算时同样丢弃（连同已排队的帧）：预算对单帧同样生效。
// 可丢弃帧（终端输出）在队列 ≥ termHighWater 时直接丢弃并记 termGap，不分配序号，不影响其它帧。
type outbox struct {
	mu    sync.Mutex
	items []outItem // 未确认的帧，seq 连续递增
	sent  int       // items[:sent] 已写上当前流
	size  int
	seq   uint64 // 已分配的最大序号
	lost  bool   // 溢出丢过帧，尚未在流上声明
	// termGap：丢弃过终端输出、尚未发 terminal.gap。
	termGap bool
}

func (o *outbox) push(it outItem) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.pushLocked(it)
}

func (o *outbox) pushLocked(it outItem) {
	if it.droppable && o.size >= termHighWater {
		o.termGap = true
		return
	}
	o.seq++
	it.seq = o.seq
	if len(it.data) > maxBufferedFrames {
		o.items, o.sent, o.size, o.lost = nil, 0, 0, true
		return
	}
	if o.size+len(it.data) > maxBufferedFrames {
		o.items, o.sent, o.size, o.lost = nil, 0, 0, true
	}
	o.items = append(o.items, it)
	o.size += len(it.data)
}

// takeTermGap 在丢弃过终端输出且队列已回落到 ≤ low 时清除标记并返回 true（调用方随即发 terminal.gap）。
func (o *outbox) takeTermGap(low int) bool {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.termGap && o.size <= low {
		o.termGap = false
		return true
	}
	return false
}

// markTermGap 恢复 termGap（terminal.gap 没能发出时，留到下一次再报）。
func (o *outbox) markTermGap() {
	o.mu.Lock()
	o.termGap = true
	o.mu.Unlock()
}

// first 返回首个未确认帧：它决定 agent 流的进程代（旧代的帧确认完之前不换流）。
func (o *outbox) first() (outItem, bool) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if len(o.items) == 0 {
		return outItem{}, false
	}
	return o.items[0], true
}

// next 返回当前流上下一帧待写的帧。溢出丢帧尚未声明（lost）时不给帧：之后的帧必须排在 start{lost:true} 之后，
// 否则控制面会按丢帧前的位置给它编号（forward 的 takeLost 与 next 分两次取锁，溢出可能落在两者之间）。
func (o *outbox) next() (outItem, bool) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.lost || o.sent >= len(o.items) {
		return outItem{}, false
	}
	return o.items[o.sent], true
}

// advance 记录 it 已写上当前流（仅当它仍是下一帧；期间溢出清空或流被重置时不误记）。
func (o *outbox) advance(it outItem) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if o.sent < len(o.items) && o.items[o.sent].seq == it.seq {
		o.sent++
	}
}

// ack 丢弃序号 ≤ rx 的队首帧（控制面已处理）。
func (o *outbox) ack(rx uint64) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.ackLocked(rx)
}

func (o *outbox) ackLocked(rx uint64) {
	n := 0
	for n < len(o.items) && o.items[n].seq <= rx {
		o.size -= len(o.items[n].data)
		n++
	}
	if n == 0 {
		return
	}
	clear(o.items[:n])
	o.items = o.items[n:]
	o.sent = max(o.sent-n, 0)
}

// resume 在新流收到 hello 后调用：丢弃控制面已处理（≤ rx）的帧，其余全部重写。
// 返回新流上首帧的序号，以及 rx 与它之间是否有帧没有送达。
func (o *outbox) resume(rx uint64) (start uint64, lost bool) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.ackLocked(rx)
	o.sent = 0
	start = o.seq + 1
	if len(o.items) > 0 {
		start = o.items[0].seq
	}
	o.lost = false
	return start, start != rx+1
}

// takeLost 在溢出丢过帧时清除标记，返回下一帧待写帧的序号（调用方随即在流上声明 start{seq, lost:true}）。
func (o *outbox) takeLost() (start uint64, ok bool) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if !o.lost {
		return 0, false
	}
	o.lost = false
	if o.sent < len(o.items) {
		return o.items[o.sent].seq, true
	}
	return o.seq + 1, true
}

// ---- 线程 ----

// thread 汇集一个线程在 orb 内的全部状态：会话目录 tailer、帧缓冲与 agent 流转发、agent 监督器。
type thread struct {
	r        *Runtime
	ctx      context.Context // 线程寿命；dropThread 时取消
	cancel   context.CancelFunc
	id       string
	dir      string
	out      outbox
	poke     chan struct{}
	tail     *tailer
	snapshot pendingSnapshot

	mu     sync.Mutex
	sup    *supervisor
	proc   *proc // 当前存活进程
	epoch  int   // 每次拉起进程加一；agent 流按 epoch 切换
	status *apigen.LinkCtlAgentStatusParams
	// cmdRx：按进程代（epoch）计的、在该代各条 agent 流上已读入的命令行数（流头 cmdRx，见 internal/agentlink）。
	cmdRx map[int]uint64
}

func newThread(r *Runtime, id, dir string) *thread {
	t := &thread{r: r, id: id, dir: dir, poke: make(chan struct{}, 1), cmdRx: map[int]uint64{}}
	t.tail = newTailer(t)
	return t
}

func (t *thread) wake() {
	select {
	case t.poke <- struct{}{}:
	default:
	}
}

func (t *thread) agentRunning() bool {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.proc != nil
}

func (t *thread) lastStatus() *apigen.LinkCtlAgentStatusParams {
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.status
}

func (t *thread) setStatus(s apigen.LinkCtlAgentStatusParams) {
	s.ThreadID = t.id
	t.mu.Lock()
	t.status = &s
	t.mu.Unlock()
	t.r.notify("agent.status", s)
}

func (t *thread) procForEpoch(e int) *proc {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.proc != nil && t.proc.epoch == e {
		return t.proc
	}
	return nil
}

type agentStream struct {
	s     *link.Stream
	c     *conn
	epoch int
	// announced 表示已在这条流上报过 ready：ready 只在「当前进程代的流已打开、旧代帧已写完」之后上报，
	// 控制面收到 ready 时下发的排队命令因此一定落到当前进程上。
	announced bool
	// hello 收到控制面的 oryn_link_hello（容量 1）；pumpCommands 返回时关闭。
	hello chan agentlink.Hello
	// closed：forward 已放弃这条流（由 t.mu 保护）。此后读到的命令行不计数、不处理，控制面会在新流上重发。
	closed bool
	// cmdAcked 是已在这条流上确认过的命令行数（仅 forward 访问）。
	cmdAcked uint64
}

// helloTimeout 是新 agent 流等控制面 oryn_link_hello 的时限。
const helloTimeout = 10 * time.Second

// 仅供测试的钩子：testHookAgentInitialized 在 agent 进程完成初始化之后调用。
var testHookAgentInitialized func(t *thread)

// newBoot 生成 orbd 进程标识（8 字节随机数的十六进制）。
func newBoot() string {
	var b [8]byte
	_, _ = crand.Read(b[:]) // crypto/rand.Read 不会失败
	return hex.EncodeToString(b[:])
}

// forward 维持 agent 流：有存活进程或未确认的帧且 link 可用时保持一条流，
// 按序写出缓冲帧；进程换代（重启）或 link 重连时重开新流，从控制面确认的位置续发。
func (t *thread) forward(ctx context.Context) {
	var st *agentStream
	closeSt := func() {
		if st != nil {
			t.mu.Lock()
			st.closed = true
			t.mu.Unlock()
			_ = st.s.Close()
			st = nil
		}
	}
	defer closeSt()
	for {
		changed := t.r.changedCh()
		c := t.r.current()
		if st != nil && st.c != c {
			closeSt()
		}
		if st != nil && st.pumpExited() {
			// 控制面关了这条流（读方向结束）：重开一条，从它确认的位置续发。
			closeSt()
			if !sleepOr(ctx, c.done, 200*time.Millisecond) {
				return
			}
			continue
		}
		first, hasFirst := t.out.first()
		t.mu.Lock()
		p := t.proc
		t.mu.Unlock()
		target := -1
		switch {
		case hasFirst:
			target = first.epoch
		case p != nil:
			target = p.epoch
		}
		if st != nil && st.epoch != target {
			closeSt()
		}
		if c != nil && target >= 0 && st == nil {
			t.mu.Lock()
			for e := range t.cmdRx {
				if e < target {
					delete(t.cmdRx, e)
				}
			}
			cmdRx := t.cmdRx[target]
			t.mu.Unlock()
			s, err := c.sess.Open(ctx, link.StreamHeader{
				T: link.StreamAgent, ThreadID: t.id, Proc: agentlink.Proc(t.r.boot, target), CmdRx: cmdRx,
			})
			if err != nil {
				if ctx.Err() != nil {
					return
				}
				t.r.log.Warn("open agent stream failed", "thread", t.id, "err", err)
				if !sleepOr(ctx, c.done, 200*time.Millisecond) {
					return
				}
				continue
			}
			st = &agentStream{s: s, c: c, epoch: target, hello: make(chan agentlink.Hello, 1)}
			sp := t.procForEpoch(target)
			go t.pumpCommands(st, sp)
			h, ok := t.awaitHello(ctx, st, c)
			if ok {
				start, lost := t.out.resume(h.Rx)
				// 控制面没处理到的帧已丢（溢出或控制面丢了状态）：重放仍待答的交互，重复的请求按 id 去重，无副作用。
				if lost && sp != nil && sp.isReady() {
					t.replayUI(sp)
				}
				if err := writeLine(st.s, agentlink.EncodeStart(start, lost)); err != nil {
					t.r.log.Debug("agent stream write failed", "thread", t.id, "err", err)
					ok = false
				}
			}
			if !ok {
				closeSt()
				if !sleepOr(ctx, c.done, 200*time.Millisecond) {
					return
				}
				continue
			}
		}
		if st != nil {
			if err := t.writeControl(st); err != nil {
				t.r.log.Debug("agent stream write failed", "thread", t.id, "err", err)
				closeSt()
				if !sleepOr(ctx, c.done, 200*time.Millisecond) {
					return
				}
				continue
			}
		}
		// 丢弃过终端输出且积压已回落：通知控制面（转为 term.lagged，客户端以快照重同步）。发不出去则留待下次。
		// 积压在控制面确认后才回落，此时转发器可能已因帧全部确认而关流，因此只要求 link 在。
		if c != nil && t.out.takeTermGap(termLowWater) {
			if err := c.ctl.Notify(string(apigen.MethodTerminalGap), apigen.LinkCtlTerminalGapParams{ThreadID: t.id}); err != nil {
				t.out.markTermGap()
			}
		}
		// 流属于当前进程代且该进程已完成初始化：在这条流上报 ready（每条流一次）。
		if st != nil && !st.announced {
			if sp := t.procForEpoch(st.epoch); sp != nil && sp.isReady() {
				st.announced = true
				t.setStatus(apigen.LinkCtlAgentStatusParams{Status: apigen.LinkCtlAgentStatusParamsStatusReady})
			}
		}
		if st != nil {
			if it, ok := t.out.next(); ok && it.epoch == st.epoch {
				if err := writeLine(st.s, it.data); err != nil {
					t.r.log.Debug("agent stream write failed", "thread", t.id, "err", err)
					closeSt()
					if !sleepOr(ctx, c.done, 200*time.Millisecond) {
						return
					}
					continue
				}
				t.out.advance(it)
				continue
			}
		}
		var cdone <-chan struct{}
		if c != nil {
			cdone = c.done
		}
		select {
		case <-t.poke:
		case <-changed:
		case <-cdone:
		case <-ctx.Done():
			return
		}
	}
}

// awaitHello 等控制面在新流上写 oryn_link_hello；pump 已退出、超时或 link 结束时返回 false。
func (t *thread) awaitHello(ctx context.Context, st *agentStream, c *conn) (agentlink.Hello, bool) {
	tm := time.NewTimer(helloTimeout)
	defer tm.Stop()
	select {
	case h, ok := <-st.hello:
		return h, ok
	case <-c.done:
	case <-ctx.Done():
	case <-tm.C:
		t.r.log.Warn("agent stream: no oryn_link_hello from control plane", "thread", t.id)
	}
	return agentlink.Hello{}, false
}

// pumpExited 报告这条流的 pumpCommands 是否已返回（hello 已取走后 st.hello 只会被关闭）。
func (st *agentStream) pumpExited() bool {
	select {
	case _, ok := <-st.hello:
		return !ok
	default:
		return false
	}
}

// writeControl 在写帧之前写出待发的控制行：新读入命令的确认，以及溢出丢帧后的 start{lost:true}。
func (t *thread) writeControl(st *agentStream) error {
	t.mu.Lock()
	n := t.cmdRx[st.epoch]
	t.mu.Unlock()
	if n > st.cmdAcked {
		if err := writeLine(st.s, agentlink.EncodeAck(n)); err != nil {
			return err
		}
		st.cmdAcked = n
	}
	if seq, ok := t.out.takeLost(); ok {
		if sp := t.procForEpoch(st.epoch); sp != nil && sp.isReady() {
			t.replayUI(sp)
		}
		if err := writeLine(st.s, agentlink.EncodeStart(seq, true)); err != nil {
			return err
		}
	}
	return nil
}

// replayUI 把仍待答的交互重新排进帧缓冲（控制面可能已丢了它们）。
func (t *thread) replayUI(sp *proc) {
	for _, f := range sp.ui.replay() {
		t.out.push(outItem{epoch: sp.epoch, data: f})
	}
}

// sleepOr 等待 d、done 关闭或 ctx 结束；ctx 结束时返回 false。
func sleepOr(ctx context.Context, done <-chan struct{}, d time.Duration) bool {
	tm := time.NewTimer(d)
	defer tm.Stop()
	select {
	case <-tm.C:
	case <-done:
	case <-ctx.Done():
		return false
	}
	return true
}

// writeLine 只由 forward 串行调用；帧体只读，末尾余量归写方使用。
// 普通帧在 ReadLine 去掉换行后恰有余量，直接补回，不再复制整帧。
func writeLine(w io.Writer, data []byte) error {
	_, err := w.Write(append(data, '\n'))
	return err
}

// sideChannelTypes 是 omp 在命令队列之外即时处理的侧通道应答（oryn-core rpc-mode.ts
// `dispatchRpcControlFrame`：extension_ui_response、host_tool_result、host_tool_update、host_uri_result）。
// omp 在启动期间（session_start 可能在等一个对话框）就已在读这些帧，因此它们不等初始化完成。
var sideChannelTypes = map[string]bool{
	"extension_ui_response": true,
	"host_tool_result":      true,
	"host_tool_update":      true,
	"host_uri_result":       true,
}

type cmdHead struct {
	Type string `json:"type"`
	ID   string `json:"id"`
}

func parseCmdHead(line []byte) cmdHead {
	var h cmdHead
	_ = json.Unmarshal(line, &h)
	return h
}

// pumpCommands 读控制面写来的行：第一行必须是 oryn_link_hello（投给 st.hello），之后的控制行处理确认，
// 命令行计数（流头 cmdRx）后原样写入 omp stdin。侧通道应答立即写入（启动期间也是）；普通命令进入进程的命令队列，
// 进程完成初始化后依次写入。读循环从不阻塞，因此排队的命令不会挡住其后的侧通道应答。
// 流所属的进程代已退出（或 p 为 nil）时，普通命令得到一条合成的失败应答，而不是被静默丢弃。
func (t *thread) pumpCommands(st *agentStream, p *proc) {
	defer func() {
		close(st.hello)
		t.wake()
	}()
	rd := omprpc.NewReader(st.s, maxCommandLine)
	line, err := rd.ReadLine()
	if err != nil {
		return
	}
	if agentlink.ControlType(line) != agentlink.TypeHello {
		t.r.log.Warn("agent stream: first line is not oryn_link_hello", "thread", t.id)
		return
	}
	h, err := agentlink.Decode[agentlink.Hello](line)
	if err != nil {
		t.r.log.Warn("agent stream: bad oryn_link_hello", "thread", t.id, "err", err)
		return
	}
	st.hello <- h
	for {
		line, err := rd.ReadLine()
		tooLong := errors.Is(err, omprpc.ErrLineTooLong)
		if err != nil && !tooLong {
			return
		}
		if !tooLong {
			if typ := agentlink.ControlType(line); typ != "" {
				if typ == agentlink.TypeAck {
					if a, err := agentlink.Decode[agentlink.Ack](line); err == nil {
						t.out.ack(a.Rx)
						t.wake()
					}
				}
				continue
			}
		}
		// 命令行：计数后才处理。流已被放弃时不计数、不处理（控制面按流头 cmdRx 在新流上重发）。
		t.mu.Lock()
		if st.closed {
			t.mu.Unlock()
			return
		}
		t.cmdRx[st.epoch]++
		t.mu.Unlock()
		t.wake() // 让 forward 发确认
		if tooLong {
			t.r.log.Warn("command frame too long; dropped", "thread", t.id)
			continue
		}
		h := parseCmdHead(line)
		if p == nil {
			t.rejectUndelivered(h)
			continue
		}
		if sideChannelTypes[h.Type] {
			select {
			case <-p.exited:
				continue
			default:
			}
			if h.Type == "extension_ui_response" {
				p.ui.observeIn(line)
				if d := t.r.desk; d != nil {
					d.observeAgentCommand(line)
				}
			}
			if err := p.w.WriteRaw(line); err != nil {
				t.r.log.Debug("write omp stdin failed", "thread", t.id, "err", err)
			}
			continue
		}
		select {
		case <-p.exited:
			t.rejectUndelivered(h)
			continue
		default:
		}
		if !p.cmds.push(queuedCommand{head: h, line: line}) {
			t.rejectUndelivered(h)
		}
	}
}

// drainCommands 等进程完成初始化后按序写入排队的普通命令；进程在此之前（或之后）退出时，
// 剩余命令一律得到合成的失败应答。
func (t *thread) drainCommands(p *proc, q *cmdQueue) {
	select {
	case <-p.readyCh:
	case <-p.exited:
	}
	for {
		cmd, ok := q.pop()
		if !ok {
			return
		}
		select {
		case <-p.exited:
			t.rejectUndelivered(cmd.head)
			continue
		default:
		}
		if cmd.head.Type == "plan_approval" {
			p.ui.observeIn(cmd.line)
		}
		if err := p.w.WriteRaw(cmd.line); err != nil {
			t.r.log.Debug("write omp stdin failed", "thread", t.id, "err", err)
		}
	}
}

// rejectUndelivered 为没能送达进程的命令合成一条失败应答（经当前进程代的流回到控制面），
// 让发起方得到明确结果而不是永远等待。侧通道应答与无 id 的帧没有应答可言，直接丢弃。
func (t *thread) rejectUndelivered(h cmdHead) {
	if h.ID == "" || sideChannelTypes[h.Type] {
		return
	}
	resp, err := json.Marshal(map[string]any{
		"type": "response", "id": h.ID, "command": h.Type, "success": false,
		"error": undeliveredError,
	})
	if err != nil {
		return
	}
	t.mu.Lock()
	epoch := t.epoch
	t.mu.Unlock()
	t.out.push(outItem{epoch: epoch, data: resp})
	t.wake()
}

// undeliveredError 是合成失败应答的错误文本。控制面（internal/threads durable.go 的 undeliveredError）按原文匹配它
// 来重排启动 prompt：改动须两边同步。
const undeliveredError = "agent process exited before the command was delivered"

type queuedCommand struct {
	head cmdHead
	line []byte
}

// cmdQueue 是不设上限的 FIFO（控制面侧已限制排队命令数）；close 之后 pop 在取完剩余项后返回 false。
type cmdQueue struct {
	mu     sync.Mutex
	items  []queuedCommand
	closed bool
	signal chan struct{}
}

func newCmdQueue() *cmdQueue { return &cmdQueue{signal: make(chan struct{}, 1)} }

// push 入队；队列已关闭（进程已退出）时不入队并返回 false。
func (q *cmdQueue) push(cmd queuedCommand) bool {
	q.mu.Lock()
	if q.closed {
		q.mu.Unlock()
		return false
	}
	q.items = append(q.items, cmd)
	q.mu.Unlock()
	q.notify()
	return true
}

func (q *cmdQueue) close() {
	q.mu.Lock()
	q.closed = true
	q.mu.Unlock()
	q.notify()
}

func (q *cmdQueue) notify() {
	select {
	case q.signal <- struct{}{}:
	default:
	}
}

func (q *cmdQueue) pop() (queuedCommand, bool) {
	for {
		q.mu.Lock()
		if len(q.items) > 0 {
			cmd := q.items[0]
			q.items[0] = queuedCommand{}
			q.items = q.items[1:]
			q.mu.Unlock()
			return cmd, true
		}
		closed := q.closed
		q.mu.Unlock()
		if closed {
			return queuedCommand{}, false
		}
		<-q.signal
	}
}

// ---- agent.start / agent.stop ----

func (r *Runtime) agentStart(p apigen.LinkCtlAgentStartParams) (apigen.LinkCtlAgentStartResult, error) {
	if !validThreadID(p.ThreadID) {
		return apigen.LinkCtlAgentStartResult{}, ctlErr(link.CodeInvalidParams, "invalid threadId %q", p.ThreadID)
	}
	if !r.cfg.Coordinator && p.Profile != nil && *p.Profile != "" {
		return apigen.LinkCtlAgentStartResult{}, ctlErr(link.CodeInvalidParams, "profile %q is only available on the coordinator host", *p.Profile)
	}
	if !r.cfg.Coordinator && p.Variant != nil && *p.Variant != "" {
		return apigen.LinkCtlAgentStartResult{}, ctlErr(link.CodeInvalidParams, "variant %q is only available on the coordinator host", *p.Variant)
	}
	if r.cfg.Coordinator && p.Memory != nil {
		return apigen.LinkCtlAgentStartResult{}, ctlErr(link.CodeInvalidParams, "memory is not available on the coordinator host")
	}
	if r.cfg.Coordinator && ((p.AppendSystemPrompt != nil && *p.AppendSystemPrompt != "") || p.Tools != nil) {
		return apigen.LinkCtlAgentStartResult{}, ctlErr(link.CodeInvalidParams, "appendSystemPrompt and tools are only available for work threads")
	}
	// 受理即登记启动预约：此后到达的 agent.stop / 停机作废它，准备完成后不再拉起进程。
	resv := r.reserveStart(p.ThreadID)
	defer r.releaseStart(resv)
	if resv.cancelled.Load() {
		return apigen.LinkCtlAgentStartResult{}, ctlErr("failed", "start agent: %v", errStartCancelled)
	}
	dir := filepath.Join(r.home, ".oryn", "threads", p.ThreadID)
	if p.SessionDir != "" {
		dir = r.resolvePath(p.SessionDir)
	}
	var (
		args []string
		cwd  string
		env  map[string]string
		// projID / projDir：runner 上本线程项目层的项目 id 与按内容寻址的目录（M21；不带 projectConfig 时为空）。
		projID, projDir string
		// sshDir：runner 上本线程的 SSH 目录（M21；没有 SSH 网关时为空）。
		sshDir string
		// variant：协调宿主本次的启动变体（M26；省略时为空）。
		variant string
	)
	switch {
	case r.cfg.Coordinator:
		var err error
		if args, cwd, env, variant, err = r.coordinatorAgentSpec(p, dir); err != nil {
			return apigen.LinkCtlAgentStartResult{}, err
		}
	case r.runner != nil:
		// M21：首个 omphome.apply 之前不起 agent（否则它会以空的 ~/.oryn/omp/agent 运行、没有模型）。
		if !r.ompHomeApplied() {
			return apigen.LinkCtlAgentStartResult{}, ctlErr(CodeConfigPending, "等待控制面下发 omp 配置")
		}
		// runner：cwd 必填且在声明的目录或已登记的 worktree 之内；会话目录只能在 $HOME/.oryn/threads 之下。
		if p.Cwd == "" {
			return apigen.LinkCtlAgentStartResult{}, ctlErr(CodeDirNotServed, "cwd is required on a runner")
		}
		if _, ok := r.allowed(p.Cwd); !ok {
			return apigen.LinkCtlAgentStartResult{}, ctlErr(CodeDirNotServed, "%q is not inside a directory served by this runner", p.Cwd)
		}
		cwd = filepath.Clean(p.Cwd)
		if _, err := r.underThreads(dir); err != nil {
			return apigen.LinkCtlAgentStartResult{}, ctlErr(link.CodeInvalidParams, "sessionDir: %v", err)
		}
		if p.ProjectConfig != nil {
			if p.ProjectID != nil {
				projID = *p.ProjectID
			}
			var release func()
			var err error
			if projDir, release, err = r.runnerProjectDir(projID, p.ProjectConfig); err != nil {
				return apigen.LinkCtlAgentStartResult{}, err
			}
			defer release()
		}
	default:
		cwd = r.currentWorkdir()
		if p.Cwd != "" {
			cwd = r.resolvePath(p.Cwd)
		}
	}
	for _, d := range []string{dir, cwd} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			return apigen.LinkCtlAgentStartResult{}, ctlErr("failed", "%v", err)
		}
	}
	if err := r.reg.add(p.ThreadID, dir); err != nil {
		r.log.Warn("persist thread registry failed", "err", err)
	}
	t := r.thread(p.ThreadID, dir)

	frames := make([][]byte, 0, len(p.InitFrames))
	for i, f := range p.InitFrames {
		b, err := json.Marshal(f)
		if err != nil {
			return apigen.LinkCtlAgentStartResult{}, ctlErr(link.CodeInvalidParams, "initFrames[%d]: %v", i, err)
		}
		frames = append(frames, r.fixOpenSession(b, dir))
	}
	if !r.cfg.Coordinator {
		env = r.agentEnv(cwd, p.ThreadID, p.Env)
		// M16：记忆的环境变量在 p.Env 之后设置，env 模式的密钥覆盖不了；覆盖层排在项目层 --config 之后、桌面覆盖层之前。
		memOverlay := r.applyMemory(env, p.ThreadID, p.Memory)
		if r.runner == nil {
			args = r.orbAgentArgs(env, cwd, dir, memOverlay)
		} else {
			// runner 只加载 orbd 自带的扩展（ORYN_RUNNER=1 时只注册 artifact / 文件库工具与 Runner 的指引）。
			args = []string{"--mode", "rpc-ui", "--cwd", cwd, "--session-dir", dir, "-e", runnerExtensionPath(r.home)}
			// M21：独立的 omp 配置根（与用户自己的 ~/.omp 无关）并屏蔽用户级发现源（~/.agents、~/.claude 等）；
			// 在 p.Env 之后设置，env 模式的密钥覆盖不了。会改 agent 目录或 profile 的变量一律去掉。
			env["PI_CONFIG_DIR"] = runnerOmpConfigDir
			env["ORYN_ISOLATE_USER_SOURCES"] = "1"
			for _, k := range []string{"PI_CODING_AGENT_DIR", "PI_PROFILE", "OMP_PROFILE"} {
				delete(env, k)
			}
			// M21：线程自己的 SSH 密钥（网关据此认出线程）与本机网关端口，同样在 p.Env 之后设置、不可覆盖；
			// ORYN_SSH_KEY 由监督器创建时补上（每代监督器一把，见 startSpec.sshDir）。没有网关时一并去掉。
			delete(env, envSSHKey)
			delete(env, envSSHPort)
			if port := r.sshPort(); port != 0 {
				sshDir = r.threadSSHDir(p.ThreadID)
				env[envSSHPort] = strconv.Itoa(port)
				if projDir != "" {
					r.refreshRunnerSSHConfig() // 本项目的主机名进 bash 用的 SSH 配置
				}
			}
			if projDir != "" {
				// runner（M21）：本线程项目的那一版项目层（按内容寻址的目录，见 runnerproject.go），规则同 orb。
				args = r.applyProjectRoot(env, args, projDir)
			} else {
				delete(env, envCentralConfig)
				delete(env, envProjectConfigRoot)
			}
			if memOverlay != "" {
				args = append(args, "--config", memOverlay)
			}
		}
		args = append(args, "--config", r.toolChangesOverlayPath())
		if r.browserRelay != nil {
			if _, statePath, overlayPath, berr := r.browserRelay.ensureThreadFront(p.ThreadID); berr == nil {
				args = append(args, "--config", overlayPath)
				env[envBrowserRelayState] = statePath
			} else {
				r.log.Warn("prepare thread browser-relay front failed", "thread", p.ThreadID, "err", berr)
			}
		}
		// 防止 p.Env（用户 env 密钥）伪造或覆盖线程角色的工具白名单
		delete(env, envRoleTools)
		delete(env, envLanguage)
		if p.Language != nil && *p.Language != "" {
			env[envLanguage] = string(*p.Language)
		}
		delete(env, envViewTools)
		if p.ViewTools != nil && *p.ViewTools {
			env[envViewTools] = r.viewToolsPath()
		}
		delete(env, envBare)
		if p.Bare != nil && *p.Bare {
			env[envBare] = "1"
			args = append(args, "--no-skills")
		}
		if p.AppendSystemPrompt != nil && *p.AppendSystemPrompt != "" {
			promptFile := filepath.Join(dir, "role-prompt.md")
			if err := writeFileAtomic(promptFile, []byte(*p.AppendSystemPrompt), 0o600); err != nil {
				return apigen.LinkCtlAgentStartResult{}, ctlErr("failed", "write role prompt: %v", err)
			}
			args = append(args, "--append-system-prompt", promptFile)
		}
		if p.Tools != nil {
			clean := make([]string, 0, len(*p.Tools))
			seen := make(map[string]bool, len(*p.Tools))
			for _, name := range *p.Tools {
				if s := strings.TrimSpace(name); s != "" && !seen[s] {
					seen[s] = true
					clean = append(clean, s)
				}
			}
			b, err := json.Marshal(clean)
			if err != nil {
				return apigen.LinkCtlAgentStartResult{}, ctlErr("failed", "marshal role tools: %v", err)
			}
			// 工作线程始终经 -e 加载 oryn-orb.ts（omp 19.2.0 起禁止 --no-tools 与 -e 同传）；
			// 显式 tools: [] 与非空白名单统一交由 oryn-orb.ts 在 session_start / session_switch 经 setActiveTools 生效。
			env[envRoleTools] = string(b)
			if !seen["report_issue"] {
				// omp 19.2.0 在禁用 bash 时会把默认开启的 report_issue 提升为顶层工具；白名单未显式允许时关掉 Auto-QA。
				env["PI_AUTO_QA"] = "0"
			}
		}
	}
	var confine func() error
	if r.cfg.Coordinator {
		confine = func() error { return r.confineCoordinator(p.ThreadID, dir) }
	}
	pid, sshPub, running, err := t.start(resv, startSpec{
		args:        args,
		cwd:         cwd,
		env:         envList(env),
		initFrames:  frames,
		projectDir:  projDir,
		sshDir:      sshDir,
		variant:     variant,
		interrupted: p.Interrupted != nil && *p.Interrupted,
		confine:     confine,
	})
	if projID != "" {
		// 同一项目没有运行中 agent 引用的旧版本（本次的目录仍在启动名单里，不会被删）。
		r.pruneRunnerProject(projID)
	}
	if err != nil {
		return apigen.LinkCtlAgentStartResult{}, ctlErr("failed", "start agent: %v", err)
	}
	// 线程登记之前已启动、因此没拿到 PUBLIC_URL 的 portal 服务，此时重启一次补上。
	if !r.cfg.Coordinator && r.runner == nil {
		go r.svc.refreshPublicURLs()
	}
	res := apigen.LinkCtlAgentStartResult{Pid: pid}
	if sshPub != "" {
		res.SSHPublicKey = &sshPub
	}
	// M26：报回在跑的监督器实际使用的变体（幂等返回时是已有的那个，不是本次请求的）；控制面据此判断主线是否受限。
	if running != "" {
		res.Variant = &running
	}
	return res, nil
}

// agentEnv 是工作线程 omp 的基础环境（orb 与 runner 共用）：基础环境 + setup 环境 + 登录 shell，再加 Oryn 自己的变量。
// extra 是 agent.start 下发的环境（env 模式密钥）。swap.probe 用同一份基础环境在会话副本上拉起 omp。
func (r *Runtime) agentEnv(cwd, threadID string, extra map[string]string) map[string]string {
	env := r.baseEnv()
	for k, v := range r.setupEnvSnapshot() {
		env[k] = v
	}
	// agent 以登录 shell 的环境启动（setup 写进 ~/.profile 的开发环境由此生效）；Oryn 自己的变量与
	// agent.start 下发的环境（env 模式密钥）在其后覆盖。
	env = loginEnv(r.ctx, cwd, env)
	env["PI_RPC_EMIT_TITLE"] = "1"
	env["PI_NOTIFICATIONS"] = "off"
	// Core 19 起 RPC 默认不要求工具调用带 intent；Web 的工具卡与后台任务标题要显示它
	env["PI_INTENT_TRACING"] = "1"
	// Core oryn-v19.0.1-4 起：Web 自带 Symbols Nerd Font，标题卡片用 Nerd 字形而不是 emoji（rpc 宿主缺省只给 emoji）
	env["ORYN_NERD_GLYPHS"] = "1"
	env["ORYN_THREAD_ID"] = threadID
	if r.sshLn != nil {
		env["ORYN_SSH"] = "1" // M18：orb 扩展据此注册 ssh_exec_many 与 SSH 提示
	}
	// artifact 工具（M14，oryn-orb.ts）经这个控制口发 artifact.call：orb 是 orbd.sock，runner 是只认这一个方法的 runner.sock。
	sock := orbsock.Path(r.home)
	if r.runner != nil {
		sock = orbsock.RunnerPath(r.home)
	}
	env["ORYN_ARTIFACT_SOCK"] = sock
	for k, v := range extra {
		env[k] = v
	}
	// 删除审批以实际线程根为准，不能被登录环境或下发的环境变量切换成另一类机器。
	if r.runner != nil {
		env["ORYN_RUNNER"] = "1"
		env["ORYN_RUNNER_WORKDIR"] = cwd
	} else {
		delete(env, "ORYN_RUNNER")
		delete(env, "ORYN_RUNNER_WORKDIR")
	}
	r.applyManagedStencil(env)
	return env
}

// orbAgentArgs 是 orb 形态（非 runner、非协调宿主）工作线程 omp 的启动参数：rpc-ui、工作目录与会话目录、orb 环境说明扩展、
// 项目级中央配置（M12.2，C1）、记忆覆盖层（memOverlay 为空时不加）、关联仓库覆盖层（M53，把已挂载的关联仓库加进额外工作区根；
// omp 在 RPC 模式下监视它，中途挂载不用重启）与桌面覆盖层（高于用户的全局 / 项目设置）。
// env 须已合并 agent.start 下发的环境：项目层的变量在其后设置，env 密钥不能覆盖。swap.probe 用同一组参数在会话副本上拉起 omp。
func (r *Runtime) orbAgentArgs(env map[string]string, cwd, dir, memOverlay string) []string {
	args := []string{"--mode", "rpc-ui", "--cwd", cwd, "--session-dir", dir, "-e", r.extensionPath()}
	args = r.applyProjectConfig(env, args)
	if memOverlay != "" {
		args = append(args, "--config", memOverlay)
	}
	if p, err := r.ensureLinkedOverlay(); err == nil {
		args = append(args, "--config", p)
	} else {
		r.log.Warn("prepare linked repositories overlay failed", "err", err)
	}
	if r.desk != nil {
		// 桌面覆盖层：browser 工具附着到桌面上的 Chromium、启用 computer 工具。
		args = append(args, "--config", r.desktopOverlayPath())
	}
	return args
}

// fixOpenSession 把 open_session 帧里 `~/…` 或相对形式的 sessionDir 换成本机绝对路径，
// 缺省时填入线程会话目录（omp 不展开 `~`）。
func (r *Runtime) fixOpenSession(frame []byte, dir string) []byte {
	var m map[string]json.RawMessage
	if json.Unmarshal(frame, &m) != nil {
		return frame
	}
	var typ, sd string
	_ = json.Unmarshal(m["type"], &typ)
	if typ != "open_session" {
		return frame
	}
	_ = json.Unmarshal(m["sessionDir"], &sd)
	want := dir
	if sd != "" {
		want = r.resolvePath(sd)
	}
	if want == sd {
		return frame
	}
	m["sessionDir"], _ = json.Marshal(want)
	out, err := json.Marshal(m)
	if err != nil {
		return frame
	}
	return out
}

func (r *Runtime) agentStop(p apigen.LinkCtlAgentStopParams) (apigen.LinkCtlAgentStopResult, error) {
	// 先作废在途的启动，再停已发布的监督器（顺序见 startResv）
	r.cancelStarts(p.ThreadID)
	t := r.lookupThread(p.ThreadID)
	if t == nil {
		return apigen.LinkCtlAgentStopResult{}, nil
	}
	grace := time.Duration(p.GraceSeconds) * time.Second
	if grace <= 0 {
		grace = DefaultStopGrace
	}
	return apigen.LinkCtlAgentStopResult{ExitCode: t.stopAgent(grace)}, nil
}

// cwd 返回线程最近一次启动 agent 的工作目录；本进程里还没启动过时为空串。
func (t *thread) cwd() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.sup == nil {
		return ""
	}
	return t.sup.spec.cwd
}

type startSpec struct {
	args       []string
	cwd        string
	env        []string
	initFrames [][]byte
	// projectDir 是 runner 上这个 agent 所用的项目层目录（M21，清理时据此保留）；orb 为空。
	projectDir string
	// sshDir 非空时（M21，runner 且 SSH 网关在监听）是线程的 SSH 目录 `$HOME/.oryn/threads/<线程>/ssh`：监督器创建时在
	// 其下按公钥指纹另建一个子目录生成线程密钥，agent 环境的 ORYN_SSH_KEY 指向它；崩溃自重启沿用同一把（同一路径），
	// 监督器彻底结束时删掉该子目录。每代监督器的路径不同：Core 的 ssh 连接复用目录按 ORYN_SSH_KEY 的值哈希，
	// 新一代不会撞上旧一代脱离进程组残留的 master。
	sshDir string
	// variant 是协调宿主上这个 agent 的启动变体（M26；省略时为空），崩溃自重启沿用，agent.start 应答据此报回。
	variant string
	// interrupted：上一个进程死在回合中途、没人收尾（见 LinkCtlAgentStartParams.interrupted）。
	interrupted bool
	// confine 非 nil 时在启动 omp 的线程上调用，只收紧这一个 omp（协调宿主，见 confineCoordinator）；失败就不启动。
	confine func() error
}

// errStartCancelled：agent.start 准备期间线程被停止（agent.stop）或 agent 全部停止（停机），不再拉起进程。
var errStartCancelled = errors.New("stopped while starting")

// start 拉起监督器，返回 pid、线程 SSH 公钥（没有时为空）与监督器的启动变体（没有时为空）；
// 已有活动监督器时幂等返回当前 pid、该监督器的公钥与变体（本次 spec 被忽略）。
// 启动预约 resv 已被作废时返回 errStartCancelled（在 t.mu 下判定，与 stopAgent 互斥）。
func (t *thread) start(resv *startResv, spec startSpec) (int, string, string, error) {
	t.mu.Lock()
	if resv.cancelled.Load() {
		t.mu.Unlock()
		return 0, "", "", errStartCancelled
	}
	if s := t.sup; s != nil && !s.finished() {
		pid := 0
		if t.proc != nil {
			pid = t.proc.pid
		}
		pub, variant := s.sshPub, s.spec.variant
		t.mu.Unlock()
		t.wake() // 没有 agent 流时由转发器重开
		return pid, pub, variant, nil
	}
	s := &supervisor{t: t, spec: spec, stopCh: make(chan struct{}), done: make(chan struct{})}
	if spec.sshDir != "" {
		// 在 t.mu 下生成：并发的 agent.start 要么看到带公钥的新监督器，要么自己创建
		key, pub, err := writeThreadSSHKey(spec.sshDir)
		if err != nil {
			t.mu.Unlock()
			return 0, "", "", fmt.Errorf("thread ssh key: %w", err)
		}
		s.sshKey, s.sshPub = key, pub
		s.spec.env = append(slices.Clone(spec.env), envSSHKey+"="+key)
	}
	t.sup = s
	t.mu.Unlock()
	if spec.interrupted {
		// 上一个 orbd 连同 agent 一起被杀，没人给会话收尾：此刻没有进程在写会话
		s.markInterrupted(-1, "")
	}
	p, err := s.spawn()
	if err != nil {
		t.mu.Lock()
		if t.sup == s {
			t.sup = nil
		}
		t.mu.Unlock()
		s.dropSSHKey()
		close(s.done)
		return 0, "", "", err
	}
	go s.run(p)
	return p.pid, s.sshPub, spec.variant, nil
}

// stopAgent 请求优雅停止并返回退出码；没有监督器时返回 0。
func (t *thread) stopAgent(grace time.Duration) int {
	t.mu.Lock()
	s := t.sup
	t.mu.Unlock()
	if s == nil {
		return 0
	}
	return s.stop(grace)
}

// ---- 监督器 ----

type supervisor struct {
	t        *thread
	spec     startSpec
	stopOnce sync.Once
	stopCh   chan struct{}
	done     chan struct{}
	lastExit int
	// model 是各代进程最近一次 get_state 报出的常驻模型与思考级别；崩溃自重启时改写 open_session（见 withModel），
	// 否则会话中途切换过的模型会退回 agent.start 时的那个。
	model atomic.Pointer[omprpc.ModelState]
	// sshKey / sshPub 是监督器创建时生成的线程私钥路径与公钥（spec.sshDir 为空时为空）；创建后不变。
	sshKey, sshPub string
}

// dropSSHKey 删掉监督器的密钥子目录（监督器彻底结束时，先于关闭 done）。
func (s *supervisor) dropSSHKey() {
	if s.sshKey == "" {
		return
	}
	if err := os.RemoveAll(filepath.Dir(s.sshKey)); err != nil {
		s.t.r.log.Warn("remove thread ssh key failed", "thread", s.t.id, "err", err)
	}
}

func (s *supervisor) finished() bool {
	select {
	case <-s.done:
		return true
	default:
		return false
	}
}

func (s *supervisor) stopped() bool {
	select {
	case <-s.stopCh:
		return true
	default:
		return false
	}
}

func (s *supervisor) stop(grace time.Duration) int {
	s.stopOnce.Do(func() { close(s.stopCh) })
	s.t.mu.Lock()
	p := s.t.proc
	s.t.mu.Unlock()
	if p != nil {
		_ = p.stdin.Close()
		tm := time.NewTimer(grace)
		select {
		case <-p.exited:
		case <-tm.C:
			s.t.r.log.Warn("agent did not exit in time; killing", "thread", s.t.id, "grace", grace)
			p.kill()
		}
		tm.Stop()
	}
	<-s.done
	return s.lastExit
}

// maxStallDelay 是启动被拖住（startStalled）后重试间隔的封顶。
const maxStallDelay = time.Minute

// errInitTimeout：进程还在，但在 InitTimeout 内没有就绪。
var errInitTimeout = errors.New("timed out")

// startStalled 报告一次没能就绪是不是被慢磁盘拖住了：迟迟没有就绪，或 agent.db 被别的 omp 锁着而退出（那边多半正卡在落盘）。
// 磁盘缓过来就能启动，不算崩溃。
func startStalled(initErr error, stderrTail string) bool {
	return errors.Is(initErr, errInitTimeout) || strings.Contains(stderrTail, "SQLITE_BUSY") || strings.Contains(stderrTail, "database is locked")
}

// run 是监督循环：初始化 → 等待退出 → 重启。崩溃按 1s/2s/4s 重启至多 3 次；启动被拖住的不占这 3 次，间隔从 1s 起逐次加倍、
// 封顶 maxStallDelay，试到就绪或被停止；连续 StallLimit 都没能就绪就按重启用尽停下。
func (s *supervisor) run(p *proc) {
	t := s.t
	defer func() {
		s.dropSSHKey()
		close(s.done)
		t.wake()
	}()
	attempt, stalls := 0, 0
	var stalledSince time.Time // 上次就绪之后第一次被拖住的时刻
	var spawnErr error
	for {
		code, tail, midTurn, stalled := -1, "", false, false
		var readyAt time.Time
		if p != nil {
			err := s.initialize(p)
			if err == nil {
				readyAt, stalls = time.Now(), 0
				// ready 由转发器在当前进程代的流上报（见 forward）：此处只唤醒它。
				t.wake()
				if h := testHookAgentInitialized; h != nil {
					h(t)
				}
			} else if !s.stopped() {
				t.r.log.Warn("agent init failed", "thread", t.id, "err", err)
				p.stderr.add("orbd: agent init failed: " + err.Error())
				p.kill()
			} else {
				p.kill()
			}
			<-p.exited
			t.r.turns.stop(t.id)
			code, tail = p.exitCode, p.stderr.String()
			midTurn = p.turnActive.Load()
			stalled = err != nil && startStalled(err, tail)
			if d := t.r.desk; d != nil {
				d.agentExited(t.id)
			}
		} else {
			tail = "orbd: spawn agent: " + spawnErr.Error()
		}
		s.lastExit = code
		if s.stopped() {
			t.setStatus(apigen.LinkCtlAgentStatusParams{Status: apigen.LinkCtlAgentStatusParamsStatusExited, ExitCode: &code})
			return
		}
		if !readyAt.IsZero() && time.Since(readyAt) >= stableReady {
			attempt = 0
		}
		left := len(t.r.cfg.RestartDelays) - attempt
		if stalled {
			if stalls == 0 {
				stalledSince = time.Now()
			}
			if time.Since(stalledSince) < t.r.cfg.StallLimit {
				left = max(left, 1) // 还会再试：控制面不能当作重启用尽
			} else {
				left = 0
			}
		}
		t.r.log.Warn("agent exited", "thread", t.id, "code", code, "restartsLeft", left, "midTurn", midTurn, "stalled", stalled)
		st := apigen.LinkCtlAgentStatusParams{
			Status: apigen.LinkCtlAgentStatusParamsStatusExited, ExitCode: &code, StderrTail: &tail, RestartsLeft: &left,
		}
		if midTurn {
			// 回合中途崩溃：重启前（没有进程在写会话）给会话收尾，再上报，控制面据此提示并决定是否续跑。
			s.markInterrupted(code, tail)
			st.Interrupted = &midTurn
		}
		t.setStatus(st)
		if left <= 0 {
			return
		}
		var delay time.Duration
		if stalled {
			delay = min(time.Second<<min(stalls, 6), maxStallDelay)
			stalls++
		} else {
			delay = t.r.cfg.RestartDelays[attempt]
			attempt++
		}
		tm := time.NewTimer(delay)
		select {
		case <-tm.C:
		case <-s.stopCh:
			tm.Stop()
			s.reportStopped(code)
			return
		}
		p, spawnErr = s.spawn()
		if p == nil && s.stopped() {
			s.reportStopped(code)
			return
		}
	}
}

// markInterrupted 给回合中途崩溃的会话收尾（见 crashmark.go）；失败只记日志：提示与续跑由控制面照常处理。
func (s *supervisor) markInterrupted(code int, tail string) {
	t := s.t
	path, err := latestSessionFile(openSessionDir(s.spec.initFrames, t.dir))
	if err == nil && path == "" {
		return // 还没落盘任何会话条目：没有可收尾的
	}
	var tools []interruptedTool
	if err == nil {
		tools, err = markInterrupted(path, code, tail, time.Now())
	}
	if err != nil {
		t.r.log.Warn("mark interrupted session failed", "thread", t.id, "err", err)
		return
	}
	t.r.log.Info("marked interrupted session", "thread", t.id, "file", filepath.Base(path), "interruptedTools", len(tools))
}

// reportStopped 在崩溃重启的退避中被停止时补报终态：此前的 exited 带着 restartsLeft > 0，控制面据此保留了线程的 SSH
// 公钥（M21）；不补报的话公钥与 Core 留下的 ssh master 一直有效，直到下一代启动或 runner 离线。
func (s *supervisor) reportStopped(code int) {
	s.t.setStatus(apigen.LinkCtlAgentStatusParams{Status: apigen.LinkCtlAgentStatusParamsStatusExited, ExitCode: &code})
}

// spawn 启动一个 omp 进程（C4 第 1 步）。
func (s *supervisor) spawn() (*proc, error) {
	t := s.t
	if s.stopped() {
		return nil, errors.New("stopped")
	}
	t.r.turns.drop(t.id)
	inR, inW, err := os.Pipe()
	if err != nil {
		return nil, err
	}
	outR, outW, err := os.Pipe()
	if err != nil {
		inR.Close()
		inW.Close()
		return nil, err
	}
	errR, errW, err := os.Pipe()
	if err != nil {
		inR.Close()
		inW.Close()
		outR.Close()
		outW.Close()
		return nil, err
	}
	cmd := t.r.bins.command(context.Background(), t.r.cfg.AgentBin, s.spec.args...)
	cmd.Dir = s.spec.cwd
	cmd.Env = s.spec.env
	cmd.Stdin, cmd.Stdout, cmd.Stderr = inR, outW, errW
	cmd.WaitDelay = 2 * time.Second
	stdout := &procgroup.Pipe{Reader: outR, Done: make(chan struct{})}
	stderr := &procgroup.Pipe{Reader: errR, Done: make(chan struct{})}
	// Pdeathsig：orbd 意外死亡时 omp 随之退出，不留下拿着断管的孤儿（新 orbd 会自己拉起新的 agent）。
	group, waited, err := childproc.StartGroup(cmd, s.spec.confine, stdout, stderr)
	inR.Close()
	outW.Close()
	errW.Close()
	if err != nil {
		inW.Close()
		outR.Close()
		errR.Close()
		return nil, err
	}
	t.mu.Lock()
	t.epoch++
	p := &proc{
		epoch:      t.epoch,
		pid:        cmd.Process.Pid,
		group:      group,
		cmd:        cmd,
		stdin:      inW,
		w:          omprpc.NewWriter(inW, 0),
		readyCh:    make(chan struct{}),
		sawReady:   make(chan struct{}),
		exited:     make(chan struct{}),
		stdoutDone: stdout.Done,
		waiters:    map[string]chan omprpc.Envelope{},
		stderr:     &lineRing{max: stderrTailLines},
		cmds:       newCmdQueue(),
		model:      &s.model,
		tools:      roleToolsOf(cmd.Env),
	}
	go t.drainCommands(p, p.cmds)
	t.proc = p
	t.mu.Unlock()
	t.setStatus(apigen.LinkCtlAgentStatusParams{Status: apigen.LinkCtlAgentStatusParamsStatusStarting})
	t.wake()

	go p.readStdout(t, outR)
	go func() {
		defer close(stderr.Done)
		p.stderr.consume(errR)
	}()
	go func() {
		<-waited
		p.exitCode = exitCodeOf(cmd.ProcessState)
		_ = inW.Close()
		t.mu.Lock()
		if t.proc == p {
			t.proc = nil
		}
		t.mu.Unlock()
		close(p.exited)
		// 进程的命令队列随之关闭：drainCommands 给剩余命令合成失败应答后退出，此后 push 一律拒收。
		p.cmds.close()
		t.wake()
	}()
	return p, nil
}

func waitOrClose(done <-chan struct{}, f *os.File) {
	tm := time.NewTimer(2 * time.Second)
	defer tm.Stop()
	select {
	case <-done:
	case <-tm.C:
		_ = f.Close()
		<-done
	}
	_ = f.Close()
}

func exitCodeOf(ps *os.ProcessState) int {
	if ps == nil {
		return -1
	}
	if ws, ok := ps.Sys().(syscall.WaitStatus); ok && ws.Signaled() {
		return 128 + int(ws.Signal())
	}
	return ps.ExitCode()
}

// initialize 执行 C4 第 2–3 步：等 ready → negotiate_protocol v2 → 依次发送 initFrames 并等待应答。
func (s *supervisor) initialize(p *proc) error {
	timeout := s.t.r.cfg.InitTimeout
	tm := time.NewTimer(timeout)
	defer tm.Stop()
	select {
	case <-p.sawReady:
	case <-p.exited:
		return errors.New("agent exited before ready")
	case <-s.stopCh:
		return errors.New("stopped")
	case <-tm.C:
		return fmt.Errorf("%w waiting for ready", errInitTimeout)
	}
	if err := s.call(p, []byte(`{"type":"negotiate_protocol","protocolVersion":2}`), initIDPrefix+"negotiate"); err != nil {
		return err
	}
	model := s.model.Load()
	for i, f := range s.spec.initFrames {
		if err := s.call(p, withModel(f, model), fmt.Sprintf("%sinit-%d", initIDPrefix, i)); err != nil {
			return err
		}
	}
	close(p.readyCh)
	return nil
}

// withModel 把 open_session 帧的模型与思考级别换成 m；m 为 nil（还没有报过）或其它帧原样返回。
// 字段的取舍与控制面 initFrames 一致：没有思考级别时不带 thinkingLevel。
func withModel(frame []byte, m *omprpc.ModelState) []byte {
	if m == nil {
		return frame
	}
	var f map[string]any
	if json.Unmarshal(frame, &f) != nil || f["type"] != "open_session" {
		return frame
	}
	f["provider"], f["modelId"] = m.Provider, m.ModelID
	delete(f, "thinkingLevel")
	if m.Thinking != nil && *m.Thinking != "" {
		f["thinkingLevel"] = *m.Thinking
	}
	out, err := json.Marshal(f)
	if err != nil {
		return frame
	}
	return out
}

func (s *supervisor) call(p *proc, frame []byte, id string) error {
	frame, err := omprpc.SetID(frame, id)
	if err != nil {
		return err
	}
	var typ struct {
		Type string `json:"type"`
	}
	_ = json.Unmarshal(frame, &typ)
	ch := make(chan omprpc.Envelope, 1)
	p.mu.Lock()
	p.waiters[id] = ch
	p.mu.Unlock()
	defer func() {
		p.mu.Lock()
		delete(p.waiters, id)
		p.mu.Unlock()
	}()
	if err := p.w.WriteRaw(frame); err != nil {
		return fmt.Errorf("%s: write: %w", typ.Type, err)
	}
	tm := time.NewTimer(s.t.r.cfg.InitTimeout)
	defer tm.Stop()
	select {
	case env := <-ch:
		if !env.OK() {
			return fmt.Errorf("%s failed: %s", typ.Type, env.ErrorText())
		}
		return nil
	case <-p.exited:
		return fmt.Errorf("%s: agent exited", typ.Type)
	case <-s.stopCh:
		return errors.New("stopped")
	case <-tm.C:
		return fmt.Errorf("%s: %w", typ.Type, errInitTimeout)
	}
}

// ---- 进程 ----

// roleToolsOf 取启动环境里的角色工具白名单；没有时为 nil。
func roleToolsOf(env []string) []string {
	var tools []string
	for _, kv := range env {
		if v, ok := strings.CutPrefix(kv, envRoleTools+"="); ok {
			_ = json.Unmarshal([]byte(v), &tools) // 值由 startAgent 写
		}
	}
	return tools
}

type proc struct {
	epoch int
	pid   int
	group *procgroup.Group
	cmd   *exec.Cmd
	stdin io.WriteCloser
	w     *omprpc.Writer

	readyCh    chan struct{} // 初始化成功
	sawReady   chan struct{} // 读到 ready 帧
	exited     chan struct{}
	stdoutDone chan struct{}
	exitCode   int
	stderr     *lineRing
	// turnActive：收到过 agent_start、还没有终结的 agent_end（与控制面 threads/live.go 同一判定）。
	// 进程崩溃时据此判断回合是否被打断（readStdout 读完全部输出后 exited 才关闭，读它时已是终值）。
	turnActive atomic.Bool
	// cmds 是这个进程的普通命令队列（跨 agent 流共用，保证命令按读入顺序写进 stdin）。
	cmds *cmdQueue
	// model 指向监督器的 model，readStdout 写入。
	model *atomic.Pointer[omprpc.ModelState]
	// tools 是按角色启动时的工具白名单；nil = 不限。
	tools []string

	mu      sync.Mutex
	waiters map[string]chan omprpc.Envelope

	ui pendingUI // 待答交互，新 agent 流上重放
}

func (p *proc) isReady() bool {
	select {
	case <-p.readyCh:
		return true
	default:
		return false
	}
}

func (p *proc) kill() { _ = p.group.Kill() }

// readStdout 解码 omp stdout（含 rpc_chunk 重组）：ready 帧与 orbd 初始化命令的应答由本地消费，
// 其余帧进入线程帧缓冲。
func (p *proc) readStdout(t *thread, r io.Reader) {
	defer close(p.stdoutDone)
	dec := omprpc.NewDecoder(r)
	readySeen := false
	for {
		frame, err := dec.Next()
		if err != nil {
			if omprpc.IsRecoverable(err) {
				t.r.log.Warn("bad omp frame", "thread", t.id, "err", err)
				continue
			}
			return
		}
		env, err := omprpc.ParseEnvelope(frame)
		if err != nil {
			continue
		}
		if env.Type == omprpc.TypeReady && !readySeen {
			readySeen = true
			close(p.sawReady)
			continue
		}
		if env.IsResponse() && strings.HasPrefix(env.ID, initIDPrefix) {
			p.mu.Lock()
			ch := p.waiters[env.ID]
			p.mu.Unlock()
			if ch != nil {
				ch <- env
			}
			continue
		}
		switch env.Type {
		case "extension_ui_request":
			// 先改写再登记待答：新 agent 流重放的也是改写后的帧
			frame = t.localizeAskImages(frame)
			p.ui.observeOut(frame)
		case "plan_proposal":
			p.ui.observeOut(frame)
		case "message_end":
			p.ui.messageEnd(frame)
		case "tool_execution_start", "tool_execution_end":
			// 不为无关工具再次解码整份结果。
			if bytes.Contains(frame, []byte(`"ask"`)) {
				p.ui.observeOut(frame)
			}
		case omprpc.TypeResponse:
			if p.ui.awaitingApproval(env.ID) {
				p.ui.observeOut(frame)
			}
			p.observeModel(&env)
		}
		p.observeTurn(env.Type, frame)
		if d := t.r.desk; d != nil {
			d.observeAgentFrame(t.id, env.Type, frame)
		}
		t.out.push(outItem{epoch: p.epoch, data: frame, droppable: isTerminalOutput(frame)})
		t.wake()
	}
}

// observeModel 从 get_state 的应答记下会话的常驻模型：控制面每次收到 model_changed / thinking_level_changed 都会查一次。
// 计划模式的临时模型不记；还没有模型的会话也不记，重启仍用 agent.start 给的。
func (p *proc) observeModel(env *omprpc.Envelope) {
	if env.Command != "get_state" || !env.OK() {
		return
	}
	var r struct {
		Data json.RawMessage `json:"data"`
	}
	if json.Unmarshal(env.Raw, &r) != nil {
		return
	}
	if m, ok := omprpc.ParseModelState(r.Data); ok && !m.PlanMode && m.ModelID != "" {
		p.model.Store(&m)
	}
}

// observeTurn 按 agent_start / agent_end 维护 turnActive；isTerminal=false 的 agent_end（中间结束，回合会继续）不结束回合。
func (p *proc) observeTurn(typ string, frame []byte) {
	switch typ {
	case "agent_start":
		p.turnActive.Store(true)
	case "agent_end":
		var h struct {
			IsTerminal *bool `json:"isTerminal"`
		}
		if json.Unmarshal(frame, &h) == nil && (h.IsTerminal == nil || *h.IsTerminal) {
			p.turnActive.Store(false)
		}
	}
}

// lineRing 保存最近 max 行文本。
type lineRing struct {
	mu    sync.Mutex
	max   int
	lines []string
}

func (l *lineRing) add(line string) {
	if len(line) > 2048 {
		line = line[:2048] + "…"
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	l.lines = append(l.lines, line)
	if len(l.lines) > l.max {
		l.lines = l.lines[len(l.lines)-l.max:]
	}
}

func (l *lineRing) consume(r io.Reader) {
	rd := omprpc.NewReader(r, 64<<10)
	for {
		line, err := rd.ReadLine()
		if err != nil {
			if errors.Is(err, omprpc.ErrLineTooLong) {
				continue
			}
			return
		}
		l.add(string(bytes.ToValidUTF8(line, []byte("?"))))
	}
}

func (l *lineRing) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return strings.Join(l.lines, "\n")
}
