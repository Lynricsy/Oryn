package threads

import (
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Lynricsy/Oryn/internal/agentlink"
	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/glyph"
	"github.com/Lynricsy/Oryn/internal/link"
	"github.com/Lynricsy/Oryn/internal/omprpc"
	"github.com/Lynricsy/Oryn/internal/orbs"
	"github.com/Lynricsy/Oryn/internal/store/db"
	"github.com/Lynricsy/Oryn/internal/transcript"
)

// agentConn 是一条 agent 流：写方向经独立 goroutine 串行写出，避免持锁时被背压阻塞。
// 流上第一行是 hello；命令行经 tx 编号、留到 orbd 确认为止（见 internal/agentlink）。
type agentConn struct {
	// started 为真表示这条流已经收到过 oryn_link_start。只由读循环用。
	started bool
	st      *link.Stream
	out     chan []byte
	done    chan struct{}
	once    sync.Once
	// stopped 在写循环退出后关闭；unsent 是写循环退出时没写完帧体的那一帧（换行一定没发出），只在 stopped 之后读。
	stopped chan struct{}
	unsent  []byte
	// tx 是线程的命令日志（nil：测试替身，不编号）；hello 与 resend 是写循环开头写出的 hello 行与上一条流没确认的命令行。
	tx     *cmdTx
	hello  []byte
	resend [][]byte
	// ctl 是待写的控制行（帧确认）；readDone 在读循环退出后关闭。
	ctl      chan []byte
	readDone chan struct{}
	// acked 是已在这条流上确认的帧序号；ackArmed 为真表示有一次定时确认在等；rxOf 读当前已处理的帧序号。
	ackMu    sync.Mutex
	acked    uint64
	ackArmed bool
	rxOf     func() uint64
}

const (
	agentOutBuffer = 1024
	// 已处理帧比上次确认多出 ackEvery 帧时立即确认，否则最迟 ackDelay 后确认。
	ackEvery = 128
	ackDelay = 250 * time.Millisecond
)

var frameEnd = []byte{'\n'}

func newAgentConn(st *link.Stream, tx *cmdTx, hello []byte, resend [][]byte, rxOf func() uint64) *agentConn {
	a := &agentConn{st: st, out: make(chan []byte, agentOutBuffer), done: make(chan struct{}), stopped: make(chan struct{}),
		tx: tx, hello: hello, resend: resend, ctl: make(chan []byte, 4), readDone: make(chan struct{}), rxOf: rxOf, acked: rxOf()}
	go a.writeLoop()
	return a
}

func (a *agentConn) writeLoop() {
	defer close(a.stopped)
	if _, err := a.st.Write(append(a.hello, '\n')); err != nil {
		a.close()
		return
	}
	// 上一条流没确认的命令行：失败时它们仍在日志里，下一条流再按 cmdRx 判定
	for _, line := range a.resend {
		if _, err := a.st.Write(line); err != nil {
			a.close()
			return
		}
		if _, err := a.st.Write(frameEnd); err != nil {
			a.close()
			return
		}
	}
	for {
		select {
		case <-a.done:
			return
		case line := <-a.ctl:
			if _, err := a.st.Write(append(line, '\n')); err != nil {
				a.close()
				return
			}
		case line := <-a.out:
			var seq uint64
			if a.tx != nil {
				seq = a.tx.begin(line)
			}
			// 帧体与换行分开写：帧体没写完就失败时换行一定没发出，orbd 读到的只是流尾的残行（按流结束丢弃），
			// 这一帧确定没有送达，撤回编号、可以重发；换行写失败时这一行留在日志里，送达与否由下一条流的 cmdRx 判定。
			if _, err := a.st.Write(line); err != nil {
				if a.tx != nil {
					a.tx.abort(seq)
				}
				a.unsent = line
				a.close()
				return
			}
			if _, err := a.st.Write(frameEnd); err != nil {
				a.close()
				return
			}
		}
	}
}

// noteRx 在读循环处理完帧序号 rx 后调用：攒够 ackEvery 帧立即确认，否则最迟 ackDelay 后确认。
// ctl 满时放弃这一次，下一次确认覆盖它。
func (a *agentConn) noteRx(rx uint64) {
	a.ackMu.Lock()
	defer a.ackMu.Unlock()
	if rx >= a.acked+ackEvery {
		a.ackLocked(rx)
		return
	}
	if a.ackArmed {
		return
	}
	a.ackArmed = true
	time.AfterFunc(ackDelay, func() {
		a.ackMu.Lock()
		defer a.ackMu.Unlock()
		a.ackArmed = false
		if rx := a.rxOf(); rx > a.acked {
			a.ackLocked(rx)
		}
	})
}

func (a *agentConn) ackLocked(rx uint64) {
	select {
	case a.ctl <- agentlink.EncodeAck(rx):
		a.acked = rx
	default:
	}
}

// cmdLine 是已写上 agent 流、orbd 尚未确认读入的一行命令。
type cmdLine struct {
	seq  uint64
	line []byte
}

// cmdTx 跨流存活，随进程换代清空。
type cmdTx struct {
	mu   sync.Mutex
	proc string
	seq  uint64    // 已分配的最大序号
	log  []cmdLine // 未确认的行，序号连续递增
}

// rebind 在新流挂上时调用：proc 与上一条流相同时丢弃 orbd 已读入（seq <= cmdRx）的行（read）、返回其余待重发；
// 不同时清空，序号从 cmdRx 续起。
func (x *cmdTx) rebind(proc string, cmdRx uint64) (resend, read [][]byte) {
	x.mu.Lock()
	defer x.mu.Unlock()
	if proc != x.proc {
		x.proc, x.seq, x.log = proc, cmdRx, nil
		return nil, nil
	}
	read = x.ackLocked(cmdRx)
	for _, c := range x.log {
		resend = append(resend, c.line)
	}
	return resend, read
}

// begin 在写帧体之前分配序号并记入日志。
func (x *cmdTx) begin(line []byte) uint64 {
	x.mu.Lock()
	defer x.mu.Unlock()
	x.seq++
	x.log = append(x.log, cmdLine{seq: x.seq, line: line})
	return x.seq
}

// abort 撤回帧体没写完的那一行（一定是日志末尾）。
func (x *cmdTx) abort(seq uint64) {
	x.mu.Lock()
	defer x.mu.Unlock()
	if n := len(x.log); n > 0 && x.log[n-1].seq == seq {
		x.log[n-1] = cmdLine{}
		x.log = x.log[:n-1]
		x.seq--
	}
}

// ack 丢弃并返回 orbd 已读入（seq <= cmdRx）的行。
func (x *cmdTx) ack(cmdRx uint64) [][]byte {
	x.mu.Lock()
	defer x.mu.Unlock()
	return x.ackLocked(cmdRx)
}

func (x *cmdTx) ackLocked(cmdRx uint64) (read [][]byte) {
	n := 0
	for n < len(x.log) && x.log[n].seq <= cmdRx {
		read = append(read, x.log[n].line)
		n++
	}
	if n > 0 {
		clear(x.log[:n])
		x.log = x.log[n:]
	}
	return read
}

// unwritten 关闭流、等写循环退出，按原顺序返回确定没有写出的帧（写到一半的那帧与仍在 out 里的帧）。
// 调用方须保证此后不再有 send；写循环可能卡在链路写超时上，不得持有 t.mu 调用。
func (a *agentConn) unwritten() [][]byte {
	a.close()
	<-a.stopped
	var frames [][]byte
	if a.unsent != nil {
		frames = append(frames, a.unsent)
	}
	for {
		select {
		case f := <-a.out:
			frames = append(frames, f)
		default:
			return frames
		}
	}
}

// send 非阻塞地排入一条命令帧；缓冲满或已关闭时返回 false。
func (a *agentConn) send(line []byte) bool {
	select {
	case <-a.done:
		return false
	default:
	}
	select {
	case a.out <- line:
		return true
	default:
		return false
	}
}

// closed 报告流已经关闭：写进去的不会再写出。
func (a *agentConn) closed() bool {
	select {
	case <-a.done:
		return true
	default:
		return false
	}
}

func (a *agentConn) close() {
	a.once.Do(func() {
		close(a.done)
		_ = a.st.Close()
	})
}

// pendingCmd 是已注入 id、等待应答的命令。
type pendingCmd struct {
	cmdType                 string
	checkRecovery, tookOver bool
	credentialProvider      string
	// aside 为真表示这次写给 Core 的是旁问（asides.go）。
	aside bool
	// taggedSha 是带标签的投递写出时正文的摘要（见 markTaggedLocked）。
	taggedSha string
	// ownerReply 见 AutoMessage.OwnerReply。
	ownerReply bool
	// denies 是拒绝审批时附的说明对应的那条审批：没写出、重新排队的帧里已经没有它，再下发时仍要核对。
	denies string
	// sent 为真表示已交给 agent 流的写循环（排队中的命令在流断开时不算失败；流结束时确定没写出的帧改回未下发、重新排队）。
	sent bool
	// stops 为真表示这条命令会中止回合（abortCommands 之外的，见 StopTurn）。
	stops bool
	// on 是写给的那条 agent 流：流开头声明丢帧时，只有写在更早的流上的命令才等不到应答（见 failPendingLocked）。
	on *agentConn
	// reply 把应答交给发起方（WS 连接）；internal 用于服务内部调用。二者至多其一。
	reply    func(json.RawMessage)
	internal chan json.RawMessage
	// after 在应答到达后、持有线程锁时执行（如 get_state 刷新缓冲）。
	after func(t *thread, resp omprpc.Envelope, data json.RawMessage)
	// onDrop 在命令没等到应答就被结算为失败（agent 流结束、线程删除，见 failPendingLocked）时、持有线程锁执行。
	onDrop func(t *thread)
	// refreshesState 标记控制面内部刷新缓存 state 的 get_state（refreshStateLocked）：它在途时缓存的 state 已知过时，
	// 快照省略 state，让订阅方自己补拉（见 stateRefreshPendingLocked）。
	refreshesState bool
	// check 为真表示它是自动核对发的（statecheck.go）：应答不算 agent 有进展，否则看门狗永远等不到卡死的回合。
	check bool
	// leafBefore / revBefore 是 switch_leaf / navigate_tree 受理时的叶子与转录版本：
	// 之后得到的新叶子与 leafBefore 不同即视为切换了分支；若在此期间 oryn-leaf 入库已将叶子切到位并推进过版本，则不重复推进。
	leafBefore *string
	revBefore  int64
	// id 是注入的命令 id；origin 区分客户端命令与自动化投递（Deliver）。
	id     string
	origin cmdOrigin
	// tag 非空时这条消息是带标签的自动化投递，恰好结算一次 TurnEnded（契约 C1）；结算后清空。
	tag string
	// extraTags 是随这条 prompt 一起结算的其余标签（崩溃续跑接手多个被打断投递时，见 crashresume.go）：受理成功后
	// 登记为等终态 agent_end（同 steer），本地处理按 completed 结算，失败（含进程退出时的合成失败）随 tag 一起按 error 结算。
	extraTags []string
	// source 非零时是这条消息的来源（segsource.go），不按 origin 推：崩溃续跑继承被打断的回合。
	source inputSource
	// omfg 是客户端发起的 omfg 命令在保存位置对话框里的作答记录（M12.2，admitOmfgLocked / noteOmfgChoiceLocked）；
	// 其它命令为 nil。授权随命令结束（应答、失败、删除）一起消失。
	omfg *omfgChoice
	// drafts 是这条消息附上的改稿送达标记；命令在入队前失败时据此回滚（见 failCmd）。
	drafts []draftMark
	// composer 是这条消息认领的输入框草稿（orynDraft）；命令在入队前失败时据此还原（见 failCmd）。
	composer *composerMark
	// unattended 表示没有发起方可以报错（首条提示词、放出的暂持消息、撤回重排的消息）：重新判定时只去掉不可发送的附件。
	unattended bool
	// stop 非 nil 时这是人或助手发起的停止，只对它绑定的回合生效（runturn.go）。
	stop *stopBind
	// requeued 表示它是没到达上一个进程、放回队首重发的（requeueFrontLocked）。
	requeued bool
	// recall 表示它是撤回的一步，不等 t.recalling。
	recall bool
	// proc 非空时只能写给这个 Core 进程：Core 的队列 id 每个进程从头数，换了进程指的就是另一条。
	proc string
	// imageRefs 是写出时内联图片的来源（帧上的已经去掉）：没写出去、换一条流重发时据此重新判定。
	imageRefs []string
	// rewrite 为真表示这条消息之前就写给过这个进程、结果未知，这是用同一个键再写一次：这次失败不说明之前那次没有执行。
	rewrite bool
	// send 是这条消息在 thread_sends 里的记录（见 outbox.go）；queueChange 是它对 Core 排队区的改动。
	send        *outSend
	queueChange *queueChange
	// steerKey 是给子 agent 的插话的登记（见 withheld_subagent.go）。
	steerKey string
	// steerResend 是补发撤回的插话时用的标识（见 resendSteer）：重发同一条不重复投递。
	steerResend string
	// sentKey 是带附件的消息写出时的登记（见 withheld_sent.go）。
	sentKey string
	// onSendFailure 只在命令确定没有写入 agent 流时调用；已经下发但应答丢失不能判为拒绝。
	onSendFailure func(t *thread, reason string)
}

// responseHead 是应答中本包关心的字段。
type responseHead struct {
	Success bool            `json:"success"`
	Data    json.RawMessage `json:"data"`
}

// ---- agent 启动 ----

// initFrames 按 C4 第 3 步构造 agent 初始化帧；M3 起在 set_subagent_subscription 之后开启终端
// （terminal_configure：pty:true 的命令与 agent 的 terminal 工具落到 omp 的终端宿主，由 Terminal 面板作答）。
// terminal 为假时（M11b：runner 没上报 terminal 特性）不发 terminal_configure。
// 协调线程（prof 非 nil）只有 open_session、set_event_filter、set_host_tools 与可选的思考级别：不开 ask 对话框、
// 子 agent 订阅与终端。主线（M19）与研究员对话（M26）在 open_session 之后无条件先 clear_context：orbd 崩溃自重启会
// 原样复用这份 initFrames，若按首次启动时的空库状态省略它，进程跑完一轮后崩溃自重启就会把旧上下文带进新进程。
// 每次启动都是新的一段（接着做被重启打断的一轮时除外，见 startAgent），模型只看到 reset_boundary 之后的内容（转录保留）；主线跨段要记的事在系统提示词的「主线近况」里；
// 研究员的每次运行互不相干。
func initFrames(t *thread, prof *AgentProfile, terminal bool) []apigen.OmpFrame {
	// 线程常驻的模型与思考级别随 open_session 一起交给 Core：会话处于计划模式（续接的计划会话，或 plan.defaultOnStartup
	// 刚把新会话带进计划模式）时 Core 不覆盖计划模型，而是把它们改作进入前基线、退出计划模式时恢复。
	// 不能单独再发 set_thinking_level：那会直接改掉计划思考级别。
	open := apigen.OmpFrame{"type": "open_session", "sessionDir": t.sessionDir}
	if m := parseModel(t.model); m != nil {
		open["provider"], open["modelId"] = m.Provider, m.ID
	}
	if t.thinking != nil && *t.thinking != "" {
		open["thinkingLevel"] = *t.thinking
	}
	var frames []apigen.OmpFrame
	if prof != nil {
		tools := prof.Tools
		if tools == nil {
			tools = []apigen.OmpFrame{}
		}
		frames = []apigen.OmpFrame{open}
		if t.main || t.research != "" {
			frames = append(frames, apigen.OmpFrame{"type": "clear_context"})
		}
		frames = append(frames,
			apigen.OmpFrame{"type": "set_event_filter", "events": nil, "messageUpdates": "delta"},
			apigen.OmpFrame{"type": "set_host_tools", "tools": tools},
		)
		if prof.Advisor != nil {
			// open_session 与 clear_context 不清 runtime 覆盖（只有 new_session / switch_session 会）
			frames = append(frames, apigen.OmpFrame{"type": "set_setting", "path": "advisor.enabled", "value": *prof.Advisor, "scope": "runtime"})
		}
	} else {
		frames = []apigen.OmpFrame{
			open,
			{"type": "set_event_filter", "events": nil, "messageUpdates": "delta"},
			// 不开 form：Core 发原始 html 帧（图片、内联 SVG 原样保留）。form:true 的 sections 帧把图片换成 alt 文字，
			// 前端只能从运行中的 ask 工具参数里找回 HTML，经 eval 等间接调用的 ask 就丢图。
			{"type": "set_ask_dialog", "enabled": true},
			{"type": "set_subagent_subscription", "level": "progress"},
		}
		if terminal {
			frames = append(frames, apigen.OmpFrame{"type": "terminal_configure", "interactiveCommands": true, "agentTools": true})
		}
		if t.veiled != nil {
			// 检查环境没有人打字，不让 Core 在交出结论后再预测下一句。重启也只覆盖当前会话。
			frames = append(frames, apigen.OmpFrame{"type": "set_setting", "path": "composer.predictions", "value": false, "scope": "runtime"})
		}
	}
	// thread:// 由控制面应答（threaduri.go）。runner 线程不登记：runner 跑的 Core 随那台机器的 orbd 版本而定，
	// 不保证认这条命令，初始化帧失败会让 agent 启动失败
	if t.cwd == "" {
		frames = append(frames, hostURISchemesFrame())
	}
	return frames
}

// coordinatorProfile 为协调线程取 AgentProfile：所在 orb 必须是声明了 coordinator 特性的协调宿主
// （只在实现出错时不满足）。普通线程返回 nil。
func (s *Service) coordinatorProfile(ctx context.Context, t *thread, orbID string) (*AgentProfile, error) {
	if t.kind == KindWork {
		return nil, nil
	}
	if s.coord == nil {
		return nil, errors.New("coordinator is not configured")
	}
	if !s.orbs.HasFeature(orbID, orbs.FeatureCoordinator) {
		return nil, fmt.Errorf("orb %s is not a coordinator host", orbID)
	}
	prof, err := s.coord.AgentProfile(ctx, t.id)
	if err != nil {
		return nil, err
	}
	return &prof, nil
}

// startAgent 在线程所在 orb 上执行 agent.start（orbd 侧幂等）。fork copy 时先复制会话目录。
func (s *Service) startAgent(ctx context.Context, threadID string) {
	t, err := s.get(ctx, threadID)
	if err != nil {
		return
	}
	t.mu.Lock()
	if t.starting || t.stopping || t.orbID == "" {
		t.startAgain = t.starting
		t.mu.Unlock()
		return
	}
	t.starting, t.startAgain = true, false
	t.variantKnown, t.startVariantSet, t.streamSeen = false, false, false
	orbID, copyFrom := t.orbID, t.copyFrom
	if t.agentStatus != apigen.AgentStatusReady {
		s.setAgentStatusLocked(t, apigen.AgentStatusStarting)
	}
	s.watchStartLocked(t)
	linkGen := s.orbs.LinkGen(orbID)
	t.mu.Unlock()
	defer func() {
		t.mu.Lock()
		t.starting = false
		// 这次启动发给了已经断开的 link，新 link 就绪时的启动又因它还没收尾而让开了：补上
		if t.startAgain && t.orbID == orbID && s.orbs.LinkGen(orbID) != linkGen {
			s.go_(func(ctx context.Context) { s.startAgent(ctx, threadID) })
		}
		if t.wakeAfterStart {
			t.wakeAfterStart = false
			s.wakeAfterRefreshLocked(t)
		}
		t.mu.Unlock()
	}()

	s.orbs.FlushOmpApply(ctx)
	ctl, ok := s.orbs.Ctl(orbID)
	if !ok {
		return
	}
	prof, err := s.coordinatorProfile(ctx, t, orbID)
	if err != nil {
		slog.Warn("threads: 协调线程无法启动 agent", "thread", t.id, "orb", orbID, "err", err)
		s.markFailed(ctx, t, err)
		return
	}
	terminal := prof == nil && s.terminalEnabled(orbID)
	var mem *apigen.LinkCtlAgentMemory
	var projectID *apigen.ProjectID
	var projectCfg *apigen.LinkCtlProjectConfig
	if prof == nil {
		// M16：协调对话不接入记忆；查询出错时不启用、照常启动
		mem = s.agentMemory(ctx, t.id, orbID)
		// M21：runner 线程的项目层随 agent.start 交付；读不到时不带着缺了项目层的配置启动
		if projectID, projectCfg, err = s.runnerProjectConfig(ctx, t.id, orbID); err != nil {
			slog.Warn("threads: 读取 runner 线程的项目层失败", "thread", t.id, "orb", orbID, "err", err)
			s.markFailed(ctx, t, err)
			return
		}
	}
	lang := s.ownerLanguage(ctx)
	// M33：视图工具只给工作线程主 agent（协调档的助手由宿主工具表下发）
	viewTools := prof == nil && s.ownerGenerativeUI(ctx)
	t.mu.Lock()
	params := apigen.LinkCtlAgentStartParams{ThreadID: t.id, SessionDir: t.sessionDir, Env: map[string]string{}, InitFrames: initFrames(t, prof, terminal)}
	cut := s.turnCutLocked(ctx, t)
	if cut && t.main {
		// 接着做被重启打断的一轮：要看得到那一段的内容
		params.InitFrames = slices.DeleteFunc(params.InitFrames, func(f apigen.OmpFrame) bool { return f["type"] == "clear_context" })
	}
	// runner 线程（M11b）：agent 在线程的工作目录里启动
	params.Cwd = t.cwd
	params.Memory = mem
	params.ProjectID, params.ProjectConfig = projectID, projectCfg
	params.Language = &lang
	if cut {
		params.Interrupted = new(true)
	}
	if prof != nil {
		t.startVariant, t.startVariantSet = prof.Variant, true
		profile := apigen.AgentProfileCoordinator
		params.Profile, params.SystemPrompt = &profile, &prof.SystemPrompt
		if prof.Web {
			web := true
			params.Web = &web
			params.Skills = slices.Clone(prof.Skills)
		}
		if prof.Variant != "" {
			v := apigen.LinkCtlAgentStartParamsVariant(prof.Variant)
			params.Variant = &v
		}
		if prof.MCPToken != "" && (prof.Web || prof.Variant == string(apigen.AgentVariantResearchPrivate)) {
			tok := prof.MCPToken
			params.McpToken = &tok
		}
	}
	if prof == nil {
		if t.appendSystemPrompt != "" {
			ap := t.appendSystemPrompt
			params.AppendSystemPrompt = &ap
		}
		if t.allowedTools != nil {
			tools := slices.Clone(t.allowedTools)
			if tools == nil {
				tools = []string{}
			}
			params.Tools = &tools
		}
		if t.hidden { // 隐藏的工作线程只有换人查的检查对话
			params.Bare = new(true)
		} else if viewTools {
			params.ViewTools = &viewTools
		}
	}
	t.mu.Unlock()
	if prof != nil && !s.prepareCoordinator(ctx, ctl, t, orbID, prof) {
		return
	}
	if copyFrom != "" {
		// 复制可能远长于 agent.start，用独立的期限，agent.start 另起自己的期限。期限到了 orbd 随 ctl.cancel 撤下这个
		// 等待者，在途复制再保留一段时间：其间的重试（重连后重新调度）接上它，不会再起一份；复制写在暂存目录里，
		// 完成才发布，放弃时不留半份目标。
		cpctx, cpcancel := context.WithTimeout(ctx, forkCopyTimeout)
		err := ctl.Call(cpctx, "fs.copyTree", apigen.LinkCtlFsCopyTreeParams{From: sessionDirOf(copyFrom), To: t.sessionDir}, nil)
		cpcancel()
		if err != nil {
			slog.Warn("threads: 复制会话目录失败", "thread", t.id, "from", copyFrom, "err", err)
			if ctx.Err() == nil && !errors.Is(err, link.ErrCtlClosed) {
				s.markFailed(ctx, t, err)
			}
			return
		}
		t.mu.Lock()
		srcOrb := ""
		if t.forkOp != nil {
			srcOrb = t.forkOp.SrcOrb
		}
		t.mu.Unlock()
		if srcOrb != orbID { // 与源线程同一台 orb（共用环境的回退路径）时那些文件是源线程自己的
			s.dropCopiedAttachments(ctx, t, copyFrom, srcOrb, orbID)
		}
		t.mu.Lock()
		t.copyFrom = ""
		// 复制完成才推进持久化阶段：重启在此之前发生时会重新复制（agent 尚未启动，覆盖是安全的）
		var next *forkOp
		if t.forkEntry != "" && t.forkOp != nil {
			next = &forkOp{Stage: forkStageFork, Src: t.forkOp.Src, SrcOrb: t.forkOp.SrcOrb, ForkAt: t.forkEntry}
		}
		err = s.setForkOpLocked(ctx, t, next)
		t.mu.Unlock()
		if err != nil {
			return
		}
	}
	cctx, cancel := context.WithTimeout(ctx, s.cfg.AgentStartTimeout)
	defer cancel()
	t.mu.Lock()
	if t.deleting {
		// 复制等准备期间线程已在删除：删除的 agent.stop 可能已经发过，不再启动
		t.mu.Unlock()
		return
	}
	// 此后到达的 starting / ready 才属于这次 agent.start 的监督器（见 onAgentStatus）；应答表明仍是原监督器时恢复
	prevSince := t.statusSinceStart
	t.statusSinceStart, t.exitSkipped, t.exitDropped = false, false, false
	t.mu.Unlock()
	var res apigen.LinkCtlAgentStartResult
	if err := ctl.Call(cctx, "agent.start", params, &res); err != nil {
		slog.Warn("threads: agent.start 失败", "thread", t.id, "orb", orbID, "err", err)
		t.mu.Lock()
		// 等应答期间发过 agent.stop（删除、刷新停止）：orbd 作废了在途的启动，这不是启动失败
		stopped := t.deleting || t.stopping || t.wakeAfterStart
		t.mu.Unlock()
		if !stopped && !errors.Is(err, link.ErrCtlClosed) && !errors.Is(err, context.Canceled) && !s.orbWentDown(ctx, orbID) {
			s.markFailed(ctx, t, err)
		}
		return
	}
	t.mu.Lock()
	if t.deleting {
		// 等应答期间线程开始删除：删除的 agent.stop 可能早于这次启动到达 orbd，补发一次；不再登记 SSH 公钥
		t.mu.Unlock()
		sctx, scancel := context.WithTimeout(ctx, 10*time.Second)
		if err := ctl.Call(sctx, "agent.stop", apigen.LinkCtlAgentStopParams{ThreadID: t.id, GraceSeconds: 5}, nil); err != nil {
			slog.Debug("threads: 删除线程后补发 agent.stop 失败", "thread", t.id, "err", err)
		}
		scancel()
		return
	}
	// M26：协调宿主报回在跑的 agent 实际使用的变体（幂等应答时是已有监督器的那个）
	t.variant, t.variantKnown = "", true
	if res.Variant != nil {
		t.variant = *res.Variant
	}
	t.mu.Unlock()
	if res.SSHPublicKey != nil && s.runnerAgent != nil {
		// M21：runner 线程的 SSH 公钥。每代监督器一把，幂等的 agent.start 对同一监督器返回同一把（同值刷新）——此时
		// orbd 只唤醒现有监督器、不会重报 starting / ready，要恢复发起前的归属，否则它之后的结束会被当成旧监督器迟到的
		// 结束而不注销。等待应答期间这一代若已结束（新一代：报过 starting / ready 之后的结束；同一代：任何结束），不再
		// 登记。判定与登记 / 注销都在 t.mu 内，与 onAgentStatus 的注销互斥。
		key := *res.SSHPublicKey
		t.mu.Lock()
		same := key == t.sshKey
		t.sshKey = key
		if same {
			t.statusSinceStart = t.statusSinceStart || prevSince
		}
		if t.deleting || t.exitDropped || (same && t.exitSkipped) {
			s.dropThreadKey(t.id)
		} else if err := s.runnerAgent.RegisterThreadKey(t.id, orbID, key); err != nil {
			slog.Warn("threads: 登记 runner 线程的 SSH 公钥失败", "thread", t.id, "orb", orbID, "err", err)
		}
		t.mu.Unlock()
	}
	slog.Debug("threads: agent 已启动", "thread", t.id, "pid", res.Pid)
}

// orbWentDown 报告 orb 此刻（库里的当前行）是否正在或已经停机 / 冻结 / 失败 / 删除。agent.start 失败时据此区分：orb 在
// 启动途中被停下（回收的维护唤醒失败后停机、空闲冻结），orbd 作废了在途的启动，这不是 agent 启动失败——下次唤醒照常
// 启动；orb 本身 failed 时线程已由 orb_failed 报错，不再叠一层 agent_failed。
func (s *Service) orbWentDown(ctx context.Context, orbID string) bool {
	r, err := s.st.Q.GetOrbStateSeq(ctx, orbID)
	return err == nil && orbGoingDown(r.State)
}

// ownerLanguage 读取全局语言设置；尚未初始化所有者或读取异常时回退到 zh-CN。
func (s *Service) ownerLanguage(ctx context.Context) apigen.LanguageCode {
	if s.st == nil {
		return apigen.ZhCN
	}
	v, err := s.st.Q.GetOwnerLanguage(ctx)
	if err != nil {
		return apigen.ZhCN
	}
	lang := apigen.LanguageCode(v)
	if !lang.Valid() {
		return apigen.ZhCN
	}
	return lang
}

// ownerGenerativeUI 读取生成式 UI 总开关；尚未初始化所有者或读取异常时按开启处理（缺省开启）。
func (s *Service) ownerGenerativeUI(ctx context.Context) bool {
	if s.st == nil {
		return true
	}
	v, err := s.st.Q.GetOwnerGenerativeUI(ctx)
	return err != nil || v == 1
}

// forkCopyTimeout 是 fork 复制源线程会话目录（fs.copyTree）的等待上限；orbd 自己另有复制总时限。
const forkCopyTimeout = 10 * time.Minute

// prepareCoordinator 是协调线程每次 agent.start 之前的两步（M13 4.5 / 4.3）：以 prof.Setup 对协调宿主重跑一次
// setup.run，把受管的 omp 文件（助手可能用 write 改过）还原；再把文件库同步进宿主。setup.run 失败时线程进入
// failed 并返回 false（不带着可能被改过的配置启动）；同步失败只记日志（附件路径暂时读不到，不影响对话）。
func (s *Service) prepareCoordinator(ctx context.Context, ctl *link.Ctl, t *thread, orbID string, prof *AgentProfile) bool {
	if prof.Setup != nil {
		sctx, cancel := context.WithTimeout(ctx, s.cfg.AgentStartTimeout)
		err := ctl.Call(sctx, string(apigen.MethodSetupRun), *prof.Setup, nil)
		cancel()
		if err != nil {
			slog.Warn("threads: 协调宿主还原受管文件失败", "thread", t.id, "orb", orbID, "err", err)
			if !errors.Is(err, link.ErrCtlClosed) && !errors.Is(err, context.Canceled) {
				s.markFailed(ctx, t, err)
			}
			return false
		}
	}
	if s.lib != nil {
		// 新建对话时首条消息随线程落库，不经过 withLibraryFiles。
		limit := time.Second
		t.mu.Lock()
		var first json.RawMessage
		if t.first != nil {
			first = t.first.frame
		}
		t.mu.Unlock()
		if len(first) > 0 && slices.ContainsFunc(blockRefs(frameText(first)), isLibraryRef) {
			limit = attachmentSyncWait
		}
		s.waitForLibrary(ctx, t.id, orbID, limit)
	}
	return true
}

// markFailed 把线程标为 failed（agent 没能启动）并记下原因，供 Thread.error / 状态事件的 agent_failed 使用。
func (s *Service) markFailed(ctx context.Context, t *thread, cause error) {
	t.mu.Lock()
	s.markFailedLocked(ctx, t, cause)
	t.mu.Unlock()
}

// markFailedLocked 同 markFailed，调用方持有 t.mu。
func (s *Service) markFailedLocked(ctx context.Context, t *thread, cause error) {
	reason := failReason(cause)
	t.failed = true
	if t.firstUnsent() {
		t.first.startFailed = true
	}
	s.mu.Lock()
	prev, had := s.agentFail[t.id]
	s.agentFail[t.id] = reason
	s.mu.Unlock()
	// agent 没能启动：不会有在跑的回合，也不会再有 get_state 来重新同步
	t.live.SetWorking(false)
	t.settled, t.unsynced = true, false
	s.notifyReadyWaiters(t, apigen.AgentStatusExited)
	// 排队等它就绪的只读查询不会再有应答，也不能让它们阻止静止
	s.dropPassiveLocked(t, "agent failed to start")
	// 已是 error（例如重试再次失败）时状态不变，原因变了仍要推送 Thread.error
	if !s.recompute(ctx, t) && (!had || prev != reason) {
		s.publish(ctx, t.id)
	}
}

// clearFailedLocked 清除线程的 failed 标记与 agent 失败原因。调用方持有 t.mu。
func (s *Service) clearFailedLocked(t *thread) {
	t.failed = false
	s.mu.Lock()
	delete(s.agentFail, t.id)
	s.mu.Unlock()
}

// agentFailReason 返回线程 agent 没能启动的原因；ok 为假表示线程未处于 failed。
func (s *Service) agentFailReason(id string) (reason string, ok bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	reason, ok = s.agentFail[id]
	return reason, ok
}

// failReason 把 agent 启动失败的错误转成 Thread.error.reason：orbd 回的 ctl 错误取 `code: message`，其余取 err.Error()。
func failReason(err error) string {
	var ce *link.CtlError
	switch {
	case errors.As(err, &ce):
		return ce.Code + ": " + ce.Message
	case err != nil:
		return err.Error()
	}
	return ""
}

// sessionDirOf 是线程在 orb 内的会话目录（契约 §3：控制面只发 `~/…`）。
func sessionDirOf(threadID string) string { return "~/.oryn/threads/" + threadID }

// ownThread 校验 threadId 属于发起 link 的 orb。确属别的 orb 时关闭 link；以下两种只回 foreign_thread，orbd 据此把线程
// 移出登记表（不删会话目录），不再续传——否则每次重连都会被踢，orb 永远到不了 ready：
//   - 已被删除的线程（orb 磁盘上还留着它的会话目录，下次 hello 仍会报上来）；
//   - 已完成的搬迁从这台 orb 换走的线程（ThreadSwappedAway：被换下的旧 orb 登记表里仍有它们，重连时会报上来）。
//
// 快照派生的新 orb 不会报上源 orb 的线程：orbd 登记表带 orbId，不符即整体忽略（orbdrt/registry.go），不需要这里豁免。
func (s *Service) ownThread(ctx context.Context, orbID, threadID string) (*thread, error) {
	t, err := s.get(ctx, threadID)
	switch {
	case errors.Is(err, ErrNotFound):
		slog.Info("threads: orb 报上了已删除的线程，令其放弃", "orb", orbID, "thread", threadID)
		return nil, &link.CtlError{Code: "foreign_thread", Message: "thread no longer exists"}
	case err != nil:
		return nil, &link.CtlError{Code: "internal", Message: "thread lookup failed"}
	}
	t.mu.Lock()
	owner := t.orbID
	t.mu.Unlock()
	if owner == orbID {
		return t, nil
	}
	swapped, err := s.st.Q.ThreadSwappedAway(ctx, db.ThreadSwappedAwayParams{OrbID: orbID, ThreadID: threadID})
	if err != nil {
		return nil, &link.CtlError{Code: "internal", Message: "thread lookup failed"}
	}
	if swapped {
		slog.Info("threads: 被换下的 orb 报上了已搬走的线程，令其放弃", "orb", orbID, "thread", threadID, "owner", owner)
		return nil, &link.CtlError{Code: "foreign_thread", Message: "thread has moved to another orb"}
	}
	slog.Warn("threads: orb 访问不属于它的线程，关闭 link", "orb", orbID, "thread", threadID)
	s.orbs.Kick(orbID, "thread "+threadID+" does not belong to this orb")
	return nil, &link.CtlError{Code: "forbidden", Message: "thread does not belong to this orb"}
}

// ---- agent.status / 丢帧 ----

func (s *Service) onAgentStatus(ctx context.Context, orbID string, params json.RawMessage) {
	var p apigen.LinkCtlAgentStatusParams
	if json.Unmarshal(params, &p) != nil {
		return
	}
	t, err := s.ownThread(ctx, orbID, p.ThreadID)
	if err != nil {
		return
	}
	// 回合中途崩溃时要读续跑设置（读库），在拿线程锁之前读
	autoResume := p.Status == "exited" && p.Interrupted != nil && *p.Interrupted && s.AgentAutoResume(ctx, t.id)
	t.mu.Lock()
	defer t.mu.Unlock()
	// 两条 link 的通知各自处理，旧 link 上最后几条可能排在新 link 的后面：新 link 连上时 orbd 已重报当前状态，旧的作废
	if at := (statusLink{orbID, orbs.LinkFrom(ctx)}); at.gen != 0 {
		if at.orb == t.statusLink.orb && at.gen < t.statusLink.gen {
			slog.Info("threads: 忽略旧 link 上迟到的 agent 状态", "thread", t.id, "orb", orbID, "status", p.Status)
			return
		}
		t.statusLink = at
	}
	switch p.Status {
	case "starting":
		s.procReplacedLocked(ctx, t)
		s.setAgentStatusLocked(t, apigen.AgentStatusStarting)
		t.statusSinceStart = true
	case "ready":
		t.statusSinceStart = true
		s.agentUpLocked(ctx, t)
	case "exited":
		endReason, resume, neverReady := "agent_exited", (*crashResume)(nil), !t.procReady
		if !t.stopping && p.RestartsLeft != nil {
			endReason, resume = s.onAgentCrashedLocked(t, p, autoResume)
		} else {
			s.dropCrashResumeLocked(t)
		}
		s.setAgentStatusLocked(t, apigen.AgentStatusExited)
		s.endProcLocked(t, endReason)
		t.crashResume = resume
		if p.RestartsLeft == nil || *p.RestartsLeft <= 0 {
			if t.statusSinceStart {
				// orbd 的监督器已结束（停止，或重启次数用尽）：私钥随之删除，runner 线程的 SSH 公钥失效（M21）。
				// 还会重启的崩溃不动：自重启沿用同一把密钥。最近一次 agent.start 之后还没收到过 starting / ready 时，
				// 这是旧监督器迟到的结束（见 thread.statusSinceStart），不动可能已登记的新公钥。
				s.dropThreadKey(t.id)
				t.exitDropped = true
			} else {
				t.exitSkipped = true
			}
		}
		switch {
		case t.stopping || p.RestartsLeft == nil:
			// 有意停止，不是故障：控制面的 agent.stop（RefreshAgent、删除线程、fork 回退），或 orbd 收到 shutdown /
			// SIGTERM（orb 停机、删除；协调宿主的冻结就是结束进程）。orbd 只在崩溃时带 restartsLeft。
			// 下一条命令经唤醒路径重新 agent.start。
			t.live.SetWorking(false)
			t.settled, t.unsynced = true, false
			s.dropPassiveLocked(t, "agent stopped")
			if !t.stopping && (t.queueNeedsWake() || len(t.msgOrder) > 0) && !orbGoingDown(s.orbState(t.orbID)) {
				s.wake(t.id, t.orbID)
			}
		case p.RestartsLeft != nil && *p.RestartsLeft > 0:
			// orbd 会重启它：重启后的 get_state 给出权威的运行 / 静止状态；监督器仍在，SSH 公钥照旧有效
			t.unsynced = true
			s.stopStartRetryLocked(t)
		default:
			// 不会再有进程：没有在跑的回合；排队等它就绪的只读查询随之结束
			t.live.RestartExhausted()
			t.settled, t.unsynced = true, false
			s.dropPassiveLocked(t, "agent restarts exhausted")
			if neverReady {
				// 一直没能就绪：按启动失败报错，页面才有原因与重试；否则全新的线程会一直停在准备中
				code := "unknown"
				if p.ExitCode != nil {
					code = strconv.FormatInt(int64(*p.ExitCode), 10)
				}
				msg := "agent exited before it was ready (exit code " + code + ")"
				if why := initFailure(p.StderrTail); why != "" {
					msg += ": " + why
				}
				s.markFailedLocked(ctx, t, errors.New(msg))
			}
		}
		s.notifyReadyWaiters(t, apigen.AgentStatusExited)
		if p.StderrTail != nil {
			exit := any("unknown")
			if p.ExitCode != nil {
				exit = *p.ExitCode
			}
			slog.Warn("threads: agent 退出", "thread", t.id, "exitCode", exit, "stderr", *p.StderrTail)
		}
	}
	s.recompute(ctx, t)
}

// initFailure 从 stderr 末尾取 orbd 写下的初始化失败原因（internal/orbdrt 的监督循环），没有时为空。
func initFailure(tail *string) string {
	const mark = "orbd: agent init failed: "
	if tail == nil {
		return ""
	}
	i := strings.LastIndex(*tail, mark)
	if i < 0 {
		return ""
	}
	why, _, _ := strings.Cut((*tail)[i+len(mark):], "\n")
	return why
}

// endProcLocked 结算已结束的 agent 进程留下的一切：已下发未应答的命令按失败结束，仍在跟踪的回合不会再有
// prompt_result（规则 6），以 reason（agent_exited；回合中途崩溃为 agent_crashed）结算；丢弃实时缓冲与只属于旧进程的标记。
// 忘掉它的进程代（rxProc）：新进程的 ready 可能先于它的 agent 流到达（ctl 与 agent 流是两条通道），下一条流的
// 进程代不同时不能再当作「旧进程没报 exited 就换了代」结算一次。调用方持有 t.mu。
func (s *Service) endProcLocked(t *thread, reason string) {
	t.procReady, t.wasBusy = false, false
	t.rxProc = ""
	s.orphanSentLocked(context.Background(), t)
	s.failPendingLocked(t, agentExitedReason, false)
	s.endAllTurnsLocked(t, TurnError, reason)
	t.lastYield = nil
	t.forgetAnswersLocked()
	s.resetLiveLocked(t)
	s.broadcastLiveResetLocked(t, true)
	s.loseTurnLocked(t, true)
	resetSegmentLocked(t)
	t.source, t.sourceSeen, t.waiting = sourceNone, false, nil
	resetTurnTagLocked(t, true)
	t.sessionStartPending = false
	cancelHostCallsLocked(t)
	resetConfigMarksLocked(t) // 新进程读的就是新配置（M13 6.3）
}

// onTerminalGap 处理 orbd 的 terminal.gap：其帧缓冲溢出时丢弃过该线程的 terminal_output，
// 观看终端的客户端须经 terminal_snapshot 重同步。实时缓冲与线程状态不受影响。
func (s *Service) onTerminalGap(ctx context.Context, orbID string, params json.RawMessage) {
	var p apigen.LinkCtlTerminalGapParams
	if json.Unmarshal(params, &p) != nil {
		return
	}
	t, err := s.ownThread(ctx, orbID, p.ThreadID)
	if err != nil {
		return
	}
	s.out().TermLagged(t.id)
}

// framesLostReason 是丢帧时给未决命令合成的失败：命令可能执行过，应答没有回来。
const framesLostReason = "agent frames lost while disconnected"

// onFramesLost 处理 orbd 在 oryn_link_start 里声明的丢帧（缓冲溢出，或控制面没有这个 orbd 进程的处理位置）：
// 同一进程的帧不连续，等 get_state 重新同步。midStream 为真表示不是换流时声明的，是这条流中途丢的。
func (s *Service) onFramesLost(ctx context.Context, t *thread) {
	t.mu.Lock()
	// 同一进程会在新流上重放仍待答的交互：只挂起、不解决，重新同步后再核对
	s.suspendLiveLocked(t)
	// 断连期间的帧（含应答、agent_end / session_settled）可能已丢失：等 get_state 重新同步
	t.unsynced = true
	if t.agent != nil && t.agent.started {
		// 不是换流时声明的，是这条流中途丢的：在途的状态查询可能等不到应答了，留着会一直挡住核对与冻结，下面另问一次
		maps.DeleteFunc(t.pending, func(_ string, p *pendingCmd) bool { return p.refreshesState && p.sent })
	}
	s.loseTurnLocked(t, false)
	// 缺口里可能丢了 user 输入：当前回合归属不明
	resetTurnTagLocked(t, false)
	t.forgetAnswersLocked()
	loseSourceLocked(t)
	// 已下发的带标签消息仍在 agent 里执行：转为等 prompt_result / 重新同步，不按失败结算
	s.trackLostLocked(t)
	s.failPendingLocked(t, framesLostReason, false)
	s.broadcastLiveResetLocked(t, false)
	s.recompute(ctx, t)
	t.mu.Unlock()
	s.refreshState(t)
}

// onReadyLocked 在 agent 可接收命令时下发排队命令并刷新 state。调用方持有 t.mu。
func (s *Service) onReadyLocked(ctx context.Context, t *thread) {
	if t.stopping || !t.agentReady() {
		return
	}
	if t.first != nil && t.first.retiring {
		if err := s.returnArchivedFirstLocked(t); err != nil {
			slog.Error("threads: 首条任务退回失败，暂不下发", "thread", t.id, "err", err)
			return
		}
	}
	// 状态与流都到位才算就绪（二者经不同的 yamux 流到达，先后不定）
	t.live.AgentReady()
	t.deliveryWakeAfter = time.Time{}
	t.advisorReadyLocked()
	s.notifyReadyWaiters(t, apigen.AgentStatusReady)
	// Core 可能刚重启（内存里的注册已丢）：先补注册本线程引用过的对话密钥，再下发任何命令
	s.registerChatSecretsLocked(t, nil)
	// fork copy：副本 agent 在 fork 成功之前还开着复制来的源会话（同一个会话 id），任何别的命令都不能先于它执行
	if t.forkPending || (t.forkEntry != "" && t.failed) {
		// fork 在途，或上次 fork 失败（线程处于 error，重启 agent 后重试）：其余命令继续排队
		return
	}
	if t.forkEntry != "" {
		s.sendForkLocked(ctx, t)
		return
	}
	if s.recallFirstLocked(ctx, t) {
		return
	}
	s.dispatchReadyLocked(ctx, t)
	notifyAgentReady(s.observer(), t.id)
}

// sendForkLocked 向就绪的副本 agent 下发 fork（fork copy / 回退路径，见 forkAtWhole）并挂起其余命令：只有成功且未取消的
// 应答才清除持久化的 fork 阶段、放行排队的命令；失败或被取消时线程进入 error（fork_failed），阶段保留，重启 agent 后重试。
// 调用方持有 t.mu 且 agent 就绪。
func (s *Service) sendForkLocked(ctx context.Context, t *thread) {
	entry := t.forkEntry
	t.forkEntry = ""
	cmd := map[string]string{"type": "fork"}
	if entry != forkAtWhole {
		cmd["entryId"] = entry
	}
	frame, _ := json.Marshal(cmd)
	id := s.newCmdID()
	frame, _ = omprpc.SetID(frame, id)
	t.pending[id] = &pendingCmd{cmdType: "fork",
		onSendFailure: func(t *thread, _ string) {
			// 没写进 agent 流（流正在断开）：下次就绪时重发
			t.forkPending, t.forkEntry = false, entry
		},
		onDrop: func(t *thread) {
			// 没等到应答（流断开、进程退出）：不知道是否已生效，下次就绪时重发（再 fork 一次仍是新会话 id）
			t.forkPending, t.forkEntry = false, entry
		},
		after: func(t *thread, env omprpc.Envelope, data json.RawMessage) {
			t.forkPending = false
			if undelivered(env) {
				// 进程在 fork 到达前退出：重启后的进程就绪时重发
				t.forkEntry = entry
				return
			}
			var r struct {
				Cancelled bool `json:"cancelled"`
			}
			_ = json.Unmarshal(data, &r)
			if !env.OK() || r.Cancelled {
				why := "cancelled by the agent"
				if !env.OK() {
					why = env.ErrorText()
				}
				slog.Warn("threads: fork copy 的 fork 没有完成，排队命令暂缓", "thread", t.id, "entry", entry, "reason", why)
				t.forkEntry = entry
				s.markFailedLocked(context.Background(), t, fmt.Errorf("fork copy: agent fork failed: %s", why))
				return
			}
			_ = s.setForkOpLocked(context.Background(), t, nil)
			if t.agentReady() && !t.stopping {
				s.dispatchReadyLocked(context.Background(), t)
			}
		}}
	t.forkPending = true
	s.dispatchLocked(t, frame)
}

// dispatchReadyLocked 是 agent 就绪（且没有待完成的 fork）之后的下发：会话起点记录、挂起的配置帧与排队命令。
// 调用方持有 t.mu 且 agent 就绪。
func (s *Service) dispatchReadyLocked(ctx context.Context, t *thread) {
	if st := s.orbState(t.orbID); st == "freezing" || st == "stopping" {
		// 冻结闸门已提交、容器即将暂停：写进流的命令要等解冻才会被处理。排队；队列里有用户命令时请求唤醒
		// （orbs 在暂停完成后执行）；orb 回到非暂停状态时 handleOrbEvent 下发队列。只有只读查询时不唤醒：
		// 它们不是用户交互，唤醒会让停机 / 冻结刚完成就被撤销。
		// 其余「暂停」状态出现在这里只可能是缓存滞后：agent 能上报就绪，说明进程在跑。
		s.recheckResumedLocked(ctx, t)
		if t.queueNeedsWake() {
			s.wake(t.id, t.orbID)
		}
		return
	}
	explicit := parseModel(t.model) != nil
	if (t.main || t.research != "" || t.hidden) && !t.queueNeedsWake() && len(t.msgOrder) == 0 && len(t.pendingModelSync) == 0 {
		// 常驻空跑（主线 / 备用 / 研究员）当前没有待发非只读命令：延迟标记，避免每次重启经 ensureOnDisk() 落盘废文件；
		// 预先记住就绪前的 explicitModel，防止随后 get_state 回写 t.model 把 startup 误判成 manual。
		t.sessionStartPending = true
		t.sessionStartExplicit = explicit
	} else {
		t.sessionStartPending = false
		s.markSessionStartLocked(t, explicit)
	}
	// M13 6.3：先补发挂起的 reload_plugins（例如冻结期间改了配置），再下发待同步的模型/档位与排队命令
	s.reloadPluginsLocked(t)
	s.flushModelSyncLocked(t)
	ownerFirst := t.resumeCoveredLocked()
	q := t.queue
	t.queue = nil
	t.rewriting = true
	s.rewriteSendsLocked(ctx, t)
	t.rewriting = false
	if len(q) > 0 {
		// 重写的比 q 里的早。orb 还记作挂起时它们会先排进队列，不能让 q 越过去
		q, t.queue = append(t.queue, q...), nil
	}
	for _, f := range q {
		s.dispatchLocked(t, f)
	}
	s.startWaitingSendsLocked(ctx, t) // 首条消息在 q 里，先于重启前排着的；重启后受理的命令会先触发它（command）
	s.refreshStateLocked(t)
	s.watchSendsLocked(t)
	s.resumeCrashLocked(t, ownerFirst) // 排在 get_state 之后（见 resumeCrashLocked）
}

// flushModelSyncLocked 下发主线离线/重启前挂起的显式模型与思考档位切换帧（位于用户排队消息与 get_state 之前）。
// 最后一条到达 agent 后清除持久化的 startup_frames；若进程在送达前退出（undelivered），保留帧以便下次就绪重发。
// 调用方持有 t.mu 且 agent 就绪。
func (s *Service) flushModelSyncLocked(t *thread) {
	if len(t.pendingModelSync) == 0 {
		return
	}
	frames := t.pendingModelSync
	t.pendingModelSync = nil
	last := len(frames) - 1
	for i, f := range frames {
		typ, _, ok := frameHeader(f)
		if !ok {
			continue
		}
		id := s.newCmdID()
		line, err := omprpc.SetID(append([]byte(nil), f...), id)
		if err != nil {
			continue
		}
		rem := append([]json.RawMessage(nil), frames[i:]...)
		isLast := i == last
		t.pending[id] = &pendingCmd{cmdType: typ, origin: originAuto, after: func(t *thread, env omprpc.Envelope, _ json.RawMessage) {
			if undelivered(env) {
				// 进程在送达前退出：保留尚未送达的帧，下次就绪继续应用
				if len(t.pendingModelSync) == 0 {
					t.pendingModelSync = rem
				}
				return
			}
			if !isLast {
				return
			}
			if err := s.st.Q.SetThreadStartupFrames(context.Background(), db.SetThreadStartupFramesParams{StartupFrames: nil, ID: t.id}); err != nil {
				slog.Warn("threads: 清除主线模型同步帧失败", "thread", t.id, "err", err)
			}
		}}
		s.dispatchLocked(t, line)
	}
}

// markSessionStartLocked 让 Core 记下新会话的模型来源（oryn_mark_session_start）。在下发排队命令之前写入 agent 流，
// 记录因此落在第一条用户消息之前。会话是否全新由 Core 判断（有消息或已有记录即不写），所以每次就绪都发。
// explicitModel = 本次 open_session 是否带了模型：线程从未就绪过时它等于「建线程时显式选了模型」；之后的就绪里
// 线程行已被 get_state 回写、恒为真，但那时会话已有记录或消息，Core 不会再写。
// 旧 Core 应答 "Unknown command"，按失败忽略。不放进 initFrames：orbd 要求每个 initFrame 成功。
// 直接写流而不经 enqueueLocked：后者在 orb 状态缓存滞后时会把它排到队尾、落在排队的 prompt 之后。调用方持有 t.mu。
func (s *Service) markSessionStartLocked(t *thread, explicitModel bool) {
	frame, _ := json.Marshal(map[string]any{"type": "oryn_mark_session_start", "explicitModel": explicitModel})
	id := s.newCmdID()
	frame, err := omprpc.SetID(frame, id)
	if err != nil {
		return
	}
	threadID := t.id
	t.pending[id] = &pendingCmd{cmdType: "oryn_mark_session_start", after: func(_ *thread, env omprpc.Envelope, _ json.RawMessage) {
		if !env.OK() {
			// 旧 Core（Unknown command）或进程退出：之后的回合没有来源记录，回合头回落，方向安全
			slog.Debug("threads: oryn_mark_session_start 未生效", "thread", threadID, "err", env.ErrorText())
		}
	}}
	s.dispatchLocked(t, frame)
}

func (s *Service) notifyReadyWaiters(t *thread, st apigen.AgentStatus) {
	for _, ch := range t.readyWaiters {
		select {
		case ch <- st:
		default:
		}
	}
	t.readyWaiters = nil
}

// failPendingLocked 以合成的失败应答结束已下发的未决命令（agent 退出或流断开后它们不会再有应答）；
// all 为真时连同排队中的命令与消息顺序队列里等待的消息一起结束（线程删除；仍在投递的消息由 runDelivery 结束）。
// 落库的消息不在这里下结论：同一个进程只是丢了应答的，用同一个键再写一次；进程退出的等核对会话记录（见 outbox.go）。
func (s *Service) failPendingLocked(t *thread, reason string, all bool) {
	var again []*outSend
	for id, p := range t.pending {
		if !p.sent && !all {
			continue
		}
		if reason == framesLostReason && p.on == t.agent {
			// 就写在眼下这条流上（换流之后、收到丢帧声明之前）：丢的是更早的帧，它的应答还会来
			continue
		}
		if r := p.send; r != nil && !all && r.openIn(t) {
			r.inFlight = false
			if reason == framesLostReason {
				again = append(again, r)
			}
			s.endTagged(t.id, p, TurnEvent{Status: TurnUnknown}) // 写给它了，不知道执行没有：核对会话记录之后才有结论
			delete(t.pending, id)
			if p.onDrop != nil {
				p.onDrop(t)
			}
			continue
		}
		resp, _ := json.Marshal(map[string]any{"type": "response", "id": id, "command": p.cmdType, "success": false, "error": reason})
		s.deliver(p, resp)
		s.failTagged(t.id, p, reason)
		delete(t.pending, id)
		if p.onDrop != nil {
			p.onDrop(t)
		}
	}
	if all {
		for _, sl := range t.msgOrder {
			if sl.ready && sl.frame != nil {
				s.failCmd(t, sl.p, reason)
			}
		}
		t.msgOrder = nil
	}
	// 旧进程已发出的切换命令全部终止，不把旧代留下的跳叶记录带给后续新命令。
	t.ingestedLeafJumps = nil
	slices.SortFunc(again, func(a, b *outSend) int { return cmp.Compare(a.writtenAt, b.writtenAt) })
	for _, r := range again {
		s.resumeSendLocked(context.Background(), t, r, false)
	}
	s.watchSendsLocked(t)
}

// dropPassiveLocked 以 agent_unavailable 结束排队中的只读查询：它们在 provisioning / 恢复途中排队，随后 orb 进入
// 挂起 / 失败 / 删除，或 agent 最终没能启动 / 重启耗尽，不会再有 agent 处理它们（也不让它们阻止静止）。
// 用户命令留在队列里等唤醒 / 重试。why 说明原因（如 "orb frozen"）。调用方持有 t.mu。
func (s *Service) dropPassiveLocked(t *thread, why string) {
	kept := t.queue[:0]
	for _, f := range t.queue {
		typ, id, ok := frameHeader(f)
		if !ok || !passiveCommand(typ) {
			kept = append(kept, f)
			continue
		}
		if p := t.pending[id]; p != nil {
			delete(t.pending, id)
			resp, _ := json.Marshal(map[string]any{"type": "response", "id": id, "command": typ, "success": false, "code": "agent_unavailable",
				"error": fmt.Sprintf("%s: agent is not running (%s); read-only queries do not wake the orb", typ, why)})
			s.deliver(p, resp)
		}
	}
	clear(t.queue[len(kept):])
	t.queue = kept
}

func (s *Service) deliver(p *pendingCmd, resp json.RawMessage) {
	switch {
	case p.reply != nil:
		p.reply(resp)
	case p.internal != nil:
		select {
		case p.internal <- resp:
		default:
		}
	}
}

// ---- agent 流 ----

// HookAgentStream 仅供测试：fn 在 link 上打开的 agent 流排队接手之前调用，可以在里面等更新的 link 先接上；nil = 不用。
func (s *Service) HookAgentStream(fn func(link uint64)) {
	if fn == nil {
		s.hookAgentStream.Store(nil)
		return
	}
	s.hookAgentStream.Store(&fn)
}

// lateStreamLocked 报告 ctx 所属 link 上的 agent 流轮到接手时是否已经过时：线程换了 orb，或 orb 换了新的 link。它不能顶掉
// 在用的流；没收完的帧由 orbd 在新流上补发。调用方持有 t.mu。
func (s *Service) lateStreamLocked(ctx context.Context, t *thread, orbID string) bool {
	gen := orbs.LinkFrom(ctx)
	return t.orbID != orbID || gen != 0 && gen < s.orbs.LinkGen(orbID)
}

func (s *Service) onAgentStream(ctx context.Context, orbID string, h link.StreamHeader, st *link.Stream) {
	t, err := s.ownThread(ctx, orbID, h.ThreadID)
	if err != nil {
		return
	}
	boot, _, ok := agentlink.SplitProc(h.Proc)
	if !ok {
		slog.Warn("threads: agent 流没有进程代，orbd 版本过旧", "thread", t.id, "orb", orbID, "proc", h.Proc)
		s.markFailed(ctx, t, errors.New("orbd is too old for this control plane (agent stream has no proc); rebuild the orb or upgrade the runner"))
		return
	}

	if fn := s.hookAgentStream.Load(); fn != nil {
		(*fn)(orbs.LinkFrom(ctx))
	}
	// 换流：旧流的写循环与读循环都停下后，命令日志与已处理的帧序号才是确定的。等待期间不持 t.mu（读循环可能正要取它）。
	t.streamGate.Lock()
	t.mu.Lock()
	late := s.lateStreamLocked(ctx, t, orbID)
	t.mu.Unlock()
	if late {
		t.streamGate.Unlock()
		slog.Info("threads: 忽略迟到的 agent 流", "thread", t.id, "orb", orbID)
		return
	}
	if old := t.stream; old != nil {
		// close 只半关闭写方向；旧流的读方向可能还开着（orbd 没关它），读超时让读循环处理完已缓冲的帧后立即退出
		old.close()
		_ = old.st.SetReadDeadline(time.Now())
		<-old.stopped
		<-old.readDone
	}
	t.mu.Lock()
	if t.orbID != orbID { // 等旧流停下时线程换了 orb
		t.mu.Unlock()
		t.streamGate.Unlock()
		return
	}
	if t.rxBoot != boot {
		// orbd 换了进程：帧序号从头算，没有可续的位置
		t.rxBoot = boot
		t.rxSeq.Store(0)
	}
	if t.rxProc != "" && t.rxProc != h.Proc && t.procReady {
		s.procReplacedLocked(ctx, t) // 新流先于 starting 到达
		if t.agentStatus == apigen.AgentStatusReady {
			s.setAgentStatusLocked(t, apigen.AgentStatusStarting) // 那是旧进程的就绪
		}
	} else if t.rxProc != "" && t.rxProc != h.Proc && len(t.live.PendingUIIDs()) > 0 {
		// 从没就绪过的旧进程也可能有待答请求（扩展的 session_start）：新进程不认识它们
		s.resetLiveLocked(t)
		s.broadcastLiveResetLocked(t, true)
	}
	t.rxProc = h.Proc
	resend, read := t.tx.rebind(h.Proc, h.CmdRx)
	s.answersReadLocked(t, read)
	expireOnceLocked(t, resend)
	ac := newAgentConn(st, &t.tx, agentlink.EncodeHello(t.rxSeq.Load()), resend, t.rxSeq.Load)
	t.stream = ac
	t.agent, t.streamSeen = ac, true
	s.watchStartLocked(t)
	s.flushAnswersLocked(t)
	s.onReadyLocked(ctx, t)
	s.recompute(ctx, t)
	t.mu.Unlock()
	t.streamGate.Unlock()
	defer ac.close()

	r := omprpc.NewReader(st, omprpc.MaxReassembledBytes+4096)
read:
	for {
		line, err := r.ReadLine()
		if err != nil {
			if !errors.Is(err, io.EOF) && !errors.Is(err, link.ErrCtlClosed) && ctx.Err() == nil {
				slog.Debug("threads: agent 流结束", "thread", t.id, "err", err)
			}
			break
		}
		switch agentlink.ControlType(line) {
		case "":
		case agentlink.TypeStart:
			m, err := agentlink.Decode[agentlink.Start](line)
			if err != nil || m.Seq == 0 {
				slog.Warn("threads: agent 流的 oryn_link_start 无效", "thread", t.id, "line", string(line))
				break read
			}
			if m.Lost {
				s.onFramesLost(ctx, t)
				if ac.started { // 不是换流时声明的：这条流上写出的查询也可能没了应答
					s.reaskSends(t)
				}
			}
			t.rxSeq.Store(m.Seq - 1)
			ac.started = true
			continue
		case agentlink.TypeAck:
			if m, err := agentlink.Decode[agentlink.Ack](line); err == nil {
				if read := t.tx.ack(m.Rx); len(read) > 0 {
					t.mu.Lock()
					s.answersReadLocked(t, read)
					t.mu.Unlock()
				}
			}
			continue
		default:
			continue
		}
		if !ac.started {
			slog.Warn("threads: agent 流在 oryn_link_start 之前收到帧", "thread", t.id)
			break
		}
		t.rxSeq.Add(1)
		s.onFrame(ctx, t, orbID, line)
		ac.noteRx(t.rxSeq.Load())
	}
	close(ac.readDone)
	t.mu.Lock()
	if t.agent == ac {
		// 已写出命令的应答由 orbd 缓冲，重连后在新流上补发，因此这里不结束它们
		t.agent = nil
		s.recompute(ctx, t)
	}
	t.mu.Unlock()
	// 此后不会再有帧送进 ac；确定没写出的帧没有离开控制面，放回去重发
	if frames := ac.unwritten(); len(frames) > 0 {
		t.mu.Lock()
		if s.requeueUnwrittenLocked(t, frames) {
			s.recompute(ctx, t)
		}
		t.mu.Unlock()
	}
}

// requeueUnwrittenLocked 放回流结束时确定没写出的帧：命令改回未下发，可用的流已就绪（重连先于旧流收尾）时立即下发，
// 否则按原顺序排在队首，等就绪由 onReadyLocked 下发。已结束的命令（未决表里已没有它，如放弃等待的内部调用、
// 进程退出时已按失败结束的命令）不再重发；侧通道应答本无未决项，照样放回，其中提问的作答由 t.answering 保管（uideliver.go）。
// 没写出的 oryn_unregister_secret 记回 t.chatUnregister（排在原有待发项之前）：它不带 id、也不在客户端可发的侧通道里，
// 丢掉的话存活的 Core 重连后仍持有已删除的值；就绪时（或此刻已就绪则立即）先注销、再补注册线程引用。
// 没写出的 oryn_register_secret 照常丢弃：补注册会按线程引用重新写出。返回是否放回了帧。调用方持有 t.mu。
func (s *Service) requeueUnwrittenLocked(t *thread, frames [][]byte) bool {
	kept := frames[:0]
	var unregister []string
	for _, f := range frames {
		typ, id, ok := frameHeader(f)
		if !ok {
			continue
		}
		if typ == "extension_ui_response" {
			if d := t.answerOf(f); d != nil {
				d.sent = false
			}
			continue
		}
		if typ == "oryn_unregister_secret" {
			var u unregisterSecretFrame
			if json.Unmarshal(f, &u) == nil && u.SecretID != "" && !slices.Contains(unregister, u.SecretID) {
				unregister = append(unregister, u.SecretID)
			}
			continue
		}
		if p := t.pending[id]; id != "" && p != nil {
			if p.onceOnly() {
				// 没写出去就作废
				delete(t.pending, id)
				s.failCmdWith(t, p, errAgentUnreachable().Error(), errAgentUnreachable())
				continue
			}
			p.sent = false
			if p.send != nil {
				s.unwriteSendLocked(t, p.send)
			}
			if p.aside {
				f = asUnwritten(f)
			}
		} else if !sideChannelTypes[typ] {
			continue
		}
		kept = append(kept, f)
	}
	s.flushAnswersLocked(t)
	ready := !t.stopping && t.agentReady() && !orbSuspended(s.orbState(t.orbID)) && !t.recalling
	if len(unregister) > 0 {
		for _, id := range t.chatUnregister {
			if !slices.Contains(unregister, id) {
				unregister = append(unregister, id)
			}
		}
		t.chatUnregister = unregister
		if ready {
			// 新流的就绪补注册可能已先于这里写出：先注销，再把仍有效的引用（含回落值）重新注册
			_ = s.registerChatSecretsLocked(t, nil)
		}
	}
	if len(kept) == 0 {
		return len(unregister) > 0
	}
	if ready {
		for _, f := range kept {
			s.dispatchLocked(t, f)
		}
		return true
	}
	t.queue = append(kept, t.queue...)
	return true
}

func (s *Service) onFrame(ctx context.Context, t *thread, orbID string, line []byte) {
	line = transcript.WithoutTrace(line)
	env, err := omprpc.ParseEnvelope(line)
	if err != nil {
		return
	}
	frame := json.RawMessage(line)
	if !env.IsResponse() { // 应答在 onResponse 里记：自动核对的不算
		t.lastFrameAt.Store(s.now())
	}
	// 终端输出走热路径：不进实时缓冲、不算 agent 活动（开着 dev server 的 orb 仍能冻结）、不重算状态，
	// 也不取线程锁——它是可丢弃、可经 terminal_snapshot 重同步的流。
	if env.Type == "terminal_output" {
		s.out().TermOutput(t.id, frame)
		return
	}
	if env.IsResponse() {
		s.onResponse(ctx, t, env, frame)
		return
	}
	// 音频块与 data URL 在实时帧里裁掉（见 elideLiveMedia）：其后的实时缓冲、广播、observer 与活动都只拿改写后的帧
	line = elideLiveMedia(line)
	frame = line
	shown := true
	if t.veiled != nil {
		frame, shown = s.veilFrame(ctx, t, env.Type, frame)
	}
	var h *frameHead
	var activity string
	if shown {
		h, activity = decodeAgentFrame(env.Type, frame)
	}
	var title string
	if env.Type == "session_info_update" {
		var info struct {
			Title *string `json:"title"`
		}
		_ = json.Unmarshal(line, &info)
		title = cleanTitle(derefStr(info.Title))
	}

	t.mu.Lock()
	if env.Type == "oryn_turn" {
		s.turnFrameLocked(t, env.Type, line)
		t.mu.Unlock()
		return
	}
	if env.Type == "extension_ui_request" && s.takeBackDroppedLocked(t, line) {
		t.mu.Unlock()
		return
	}
	if strings.HasPrefix(env.Type, btwAside) {
		s.asideFrameLocked(t, env.Type, line)
		t.mu.Unlock()
		return
	}
	if h != nil && h.Type == "extension_ui_request" && h.Method == "form" {
		if _, ended := t.answered.by(h.ID); ended {
			t.mu.Unlock()
			return
		}
	}
	if h != nil && h.Type == "tool_execution_start" && h.ToolName == askTool {
		// 丢帧恢复可能与尚在缓冲里的原开始帧重叠，不广播第二次，也不重置工具时钟。
		if slot := t.live.tools[h.ToolCallID]; slot != nil && slot.start != nil {
			t.mu.Unlock()
			return
		}
	}
	if !t.unsynced { // 断线后补来的帧是之前发生的，收到的时刻不是它的时刻：不记，页面就不显示时长
		frame = stampFrame(frame, h, s.now())
	}
	t.check.noteFrame(env.Type, t.live.working)
	if h != nil && s.results.Load() != nil && t.kind == KindWork {
		t.result.frame(h, frame)
	}
	eff := t.live.applyFrame(frame, h)
	s.turnFrameLocked(t, env.Type, line)
	switch env.Type {
	case "agent_start":
		t.settled, t.resettle, t.began = false, false, true
		if s.RecoveryEnabled() && t.kind == KindWork {
			if err := s.st.Q.MarkRecoveryActivity(ctx, t.id); err != nil {
				slog.Warn("记录额度接续活动失败", "thread", t.id, "err", err)
			}
		}
		s.clearCrashLocked(t)
		resetTurnTagLocked(t, false)
		t.advisorTurnStartLocked()
		t.releaseQueue = false
		beginRunLocked(t)
	case "tool_execution_start":
		s.cutInSoonLocked(t)
	case "tool_execution_end":
		s.cutInLocked(t) // 提问答完，同一批里还有别的工具在跑
	case "queue_update":
		s.releaseQueueLocked(t)
		t.noteCutInsLocked()
		s.cutInLocked(t)
		bindSendsLocked(t, line)
		s.bindQueuedLocked(ctx, t, line)
		s.recheckQueueLocked(ctx, t, line)
	case "message_start":
		onMessageStartLocked(t, line)
		noteInputTurnLocked(t, line)
		noteTurnKeyLocked(t, line)
		beginInputLocked(t, line)
		s.noteSendTakenLocked(t, line)
		s.noteTakenLocked(ctx, t, line)
	case "session_settled":
		s.settledLocked(ctx, t)
	case "host_tool_call":
		if t.kind != KindWork {
			s.hostToolCallLocked(t, line)
		}
	case "host_tool_cancel":
		if t.kind != KindWork {
			cancelHostCallLocked(t, line)
		}
	case "host_uri_request":
		s.hostURIRequestLocked(t, line)
	case "host_uri_cancel":
		cancelHostURILocked(t, line)
	case "btw_record":
		notifySideFiles(s.observer(), t.id)
	case "session_info_update":
		if title != "" {
			t.titlePending = false
			if n, err := s.st.Q.SetThreadAutoTitle(ctx, db.SetThreadAutoTitleParams{Title: title, UpdatedAt: s.now(), ID: t.id}); err == nil && n > 0 {
				s.publish(ctx, t.id)
				notifyTitle(s.observer(), t.id)
			}
			s.adoptTitleIcon(ctx, t.id, title)
		}
	case "available_commands_update":
		s.cacheSlashCommandsLocked(ctx, t, line)
	case "agent_end":
		s.onAgentEndLocked(t, line)
		clearTurnKeyLocked(t, line)
		onRunEndLocked(t, line)
		s.advisorTurnEndLocked(t, line)
	case "advisor_yielded", "advisor_cost_changed", "advisor_catchup_start":
		s.advisorEventLocked(t, env.Type)
	case "prompt_result":
		notStarted := s.voidPromptLocked(t, line)
		s.onPromptResultLocked(t, line, notStarted)
		finishInputLocked(t, line)
		if notStarted {
			s.notStartedLocked(t, env)
		} else if t.voidedLocked(line) {
			t.result.stopped = true
			dropInputLocked(t, env.ID)
			s.settledLocked(ctx, t)
		}
	}
	if shown {
		s.out().Frame(t.id, frame)
	}
	if eff.UIResolved != "" {
		s.out().UIResolved(t.id, eff.UIResolved)
		s.observer().InputResolved(t.id, eff.UIResolved)
		t.answered.end(eff.UIResolved)
		if d := t.answering[eff.UIResolved]; d != nil {
			// agent 先撤下了请求：途中的作答用不上了
			s.settleAnswerLocked(t, d, ErrUIExpired)
		}
	}
	if eff.askRecognized != "" {
		s.askRecognizedLocked(t, eff.askRecognized)
	}
	if eff.UIRequested != "" {
		s.observer().InputRequested(InputEvent{ThreadID: t.id, RequestID: eff.UIRequested, Frame: frame, Ask: t.live.forms.StartFor(eff.UIRequested) != nil})
		s.flushAnswersLocked(t)
	}
	if eff.PlanProposed {
		s.observer().InputRequested(InputEvent{ThreadID: t.id, RequestID: PlanRequestID, Frame: frame, Plan: true})
	}
	if eff.RefreshState {
		s.refreshStateLocked(t)
	}
	s.recompute(ctx, t)
	if t.state == StateWorking {
		s.setActivityLocked(ctx, t, activity)
	}
	if (env.Type == "subagent_lifecycle" || env.Type == "subagent_progress") && s.syncSubagentsLocked(t) {
		s.publish(ctx, t.id)
	}
	t.mu.Unlock()
	if eff.AgentActivity {
		s.touchAgent(orbID)
	}
}

// settledLocked 在 Core 报告会话静止时结束这段活动。调用方持有 t.mu。
func (s *Service) settledLocked(ctx context.Context, t *thread) {
	if t.live.working && !t.unsynced && !t.openingLocked() {
		t.live.working = false // 没开始就被中止的一轮没有 agent_end
		s.abandonTurnLocked(t)
	}
	t.settled = true
	if !t.unsynced { // 重启后重放的可能是上一回合的：等 get_state 说现在静止了再结清
		s.dropSentLocked(ctx, t)
	}
	resetSegmentLocked(t)
	restSourceLocked(t)
	resetTurnTagLocked(t, true)
	t.crashResumed = false
	if t.refresh {
		s.stopForRefreshLocked(t)
	}
	s.reloadPluginsLocked(t) // M13 6.3：补发会话忙时挂起的 reload_plugins
	notifySessionSettled(s.observer(), t.id)
}

// adoptTitleIcon 在 omp 自动标题带卡片图标（`<图标> <代码>: <标题>`）时，把该图标写入线程所属的、尚无图标的项目与
// Space（各只填一次，不覆盖手选）。两者都没有实时推送：前端在列表下次刷新时看到。
func (s *Service) adoptTitleIcon(ctx context.Context, threadID, title string) {
	card, ok := glyph.ParseTitleCard(title)
	if !ok {
		return
	}
	row, err := s.st.Q.GetThread(ctx, threadID)
	if err != nil {
		return
	}
	if row.ProjectID != nil {
		if _, err := s.st.Q.AdoptProjectIcon(ctx, db.AdoptProjectIconParams{Icon: &card.Icon, UpdatedAt: s.now(), ID: *row.ProjectID}); err != nil {
			slog.Warn("threads: 写入项目图标失败", "thread", threadID, "project", *row.ProjectID, "err", err)
		}
	}
	if row.SpaceID != nil && row.Kind == KindWork {
		if _, err := s.st.Q.AdoptSpaceIcon(ctx, db.AdoptSpaceIconParams{Icon: &card.Icon, UpdatedAt: s.now(), ID: *row.SpaceID}); err != nil {
			slog.Warn("threads: 写入 Space 图标失败", "thread", threadID, "space", *row.SpaceID, "err", err)
		}
	}
}

// voidedLocked 报告 prompt_result 说的是不是一条被中止、之后会话已经静止的 prompt，而线程还算在忙。还在准备（转码图片、压缩上下文）时
// 就被中止的，Core 没有 agent_start，也就没有 agent_end 与 session_settled，要靠它收尾。调用方持有 t.mu。
func (t *thread) voidedLocked(line []byte) bool {
	var f promptResultFrame
	return t.live.working && !t.unsynced && json.Unmarshal(line, &f) == nil && f.Status == TurnAborted && f.SessionSettled && !t.openingLocked()
}

// openingLocked 报告有没有写给 agent、还没应答的命令会开启回合：Core 在收到它之前报的静止不算数。调用方持有 t.mu。
func (t *thread) openingLocked() bool {
	for _, p := range t.pending {
		if p.sent && (p.cmdType == "prompt" || p.cmdType == "abort_and_prompt" || p.cmdType == "resume") {
			return true
		}
	}
	return false
}

// notStartedLocked 处理没有开启回合的 prompt / resume：被拒、本地处理的斜杠命令，或先受理、开始之前又失败的（没有模型、没有凭据、
// 到了花费上限）。Core 不发 agent_start，也就没有 agent_end 与 session_settled，下发时乐观置上的 working 在这里撤下。已经有回合在跑的
// 不动：它不会再发 agent_start，撤下就一直显示空闲，直到它结束。调用方持有 t.mu。
func (s *Service) notStartedLocked(t *thread, env omprpc.Envelope) {
	if t.began && t.live.working {
		return
	}
	t.live.working = false
	s.abandonTurnLocked(t)
	dropInputLocked(t, env.ID)
	s.resettleLocked(t, env)
}

// onResponse 把应答交给发起方，并处理少数会改变线程状态的应答。
func (s *Service) onResponse(ctx context.Context, t *thread, env omprpc.Envelope, frame json.RawMessage) {
	if t.veiled != nil {
		if red, err := s.veil.load(ctx); err == nil {
			frame = red.Raw(frame)
		} else {
			frame, _ = json.Marshal(map[string]any{"type": "response", "id": env.ID, "command": env.Command, "success": false, "error": "stored secrets could not be loaded"})
		}
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	p := t.pending[env.ID]
	if p == nil || !p.check {
		t.lastFrameAt.Store(s.now())
	}
	if p == nil {
		return
	}
	delete(t.pending, env.ID)
	var r responseHead
	_ = json.Unmarshal(frame, &r)
	if messageCommands[p.cmdType] && !r.Success {
		dropInputLocked(t, env.ID) // 没被受理：不会作为 user 输入出现
	}
	answerInputLocked(t, env.ID, r.Success)
	refused := refusedStop(p, frame)
	if refused {
		s.undoStopLocked(t, p)
	}
	if !r.Success {
		s.dropSent(p)
	}
	if r.Success && p.queueChange != nil {
		s.applyQueueChangeLocked(t, *p.queueChange, r.Data)
		if p.cmdType == "abort_and_restore_queue" {
			s.unsendDrafts(ctx, t.id, r.Data)
		}
	}
	local := false
	switch p.cmdType {
	case "set_session_oauth_account":
		var result struct{ Changed bool }
		if r.Success && p.credentialProvider != "" && json.Unmarshal(r.Data, &result) == nil && result.Changed {
			s.RecoveryCredentials(p.credentialProvider, false, false)
		}
	case "switch_leaf":
		// Core 的应答在叶子为 null（回退到了根上的用户消息之前）时省略 activeLeafId：成功、未取消、也不是要求先重开
		// ask 的应答（reopenAsk，叶子没动）时，缺省即是明确的空分支
		var d struct {
			Cancelled    bool            `json:"cancelled"`
			Aborted      bool            `json:"aborted"`
			ReopenAsk    json.RawMessage `json:"reopenAsk"`
			ActiveLeafID *string         `json:"activeLeafId"`
		}
		if r.Success && json.Unmarshal(r.Data, &d) == nil && !d.Cancelled && !d.Aborted && (len(d.ReopenAsk) == 0 || string(d.ReopenAsk) == "null") {
			leaf := orEmptyLeaf(d.ActiveLeafID)
			if !t.consumeIngestedLeafJumpLocked(leaf, p.revBefore) && !eqPtr(leaf, p.leafBefore) {
				s.switchLeafLocked(ctx, t, leaf, true)
			}
			s.draftsFollowLeafLocked(ctx, t)
		} else {
			t.pruneIngestedLeafJumpsLocked()
		}
	case "navigate_tree":
		// omp 的 navigate_tree 应答（RpcNavigateTreeResult）不带新叶子：成功且确有移动（非 cancelled / aborted）时
		// 另发内部查询取真实叶子
		var d struct {
			Cancelled bool `json:"cancelled"`
			Aborted   bool `json:"aborted"`
		}
		if r.Success && json.Unmarshal(r.Data, &d) == nil && !d.Cancelled && !d.Aborted {
			s.queryLeafLocked(t, p.leafBefore, p.revBefore)
		} else {
			t.pruneIngestedLeafJumpsLocked()
		}
	case "abort":
		// 主人停下回合后 Core 不再自己执行排着的 follow-up；本该是插话的照旧接着处理
		if r.Success {
			s.promoteCutInLocked(t)
		}
	case "plan_approval":
		if r.Success {
			t.live.PlanProposal = nil
			s.out().PlanResolved(t.id)
			s.observer().InputResolved(t.id, PlanRequestID)
		}
	case "prompt", "abort_and_prompt":
		var d struct {
			AgentInvoked *bool `json:"agentInvoked"`
		}
		_ = json.Unmarshal(r.Data, &d)
		local = d.AgentInvoked != nil && !*d.AgentInvoked
		if refused {
			// 换了回合、没有中断也没有发送：现在跑的那个回合不受影响
		} else if !r.Success || local {
			dropInputLocked(t, env.ID) // 本地处理（agentInvoked:false）不开回合
			answerInputLocked(t, env.ID, false)
			noteRefusedLocked(t, p, env, local)
			s.notStartedLocked(t, env)
		}
	case "resume":
		if !r.Success {
			noteRefusedLocked(t, p, env, false)
			s.notStartedLocked(t, env)
		}
	case "oryn_cancel_job":
		// 取消在 Core 里同步生效（任务立即不再计入 hasPendingAsyncWork）。随后的 session_settled 通常会复位 pendingAsync；
		// 这里按应答再刷新一次，不把复位只押在那一帧上。
		if r.Success && t.live.pendingAsync {
			s.refreshStateLocked(t)
		}
	case "set_todos":
		// 面板编辑的清单同样只在 get_state 里：刷新快照用的 state，重新订阅时不回退到编辑前的清单
		if r.Success {
			s.refreshStateLocked(t)
		}
	case "omfg":
		// M12.2：用户发起的 omfg 保存成功后回写中央配置，回写结果并进应答再交付
		if s.omfgSaveLocked(t, p, env, frame, r) {
			return
		}
	}
	if p.after != nil {
		p.after(t, env, r.Data)
	}
	if undelivered(env) && s.driftSendLocked(t, p) {
		s.recompute(ctx, t)
		return
	}
	if undelivered(env) && s.requeueSendLocked(t, p) {
		// 进程在它到达之前退出：重启后的进程就绪时再发，结果由重排的那条给出
		s.recompute(ctx, t)
		return
	}
	if !undelivered(env) && s.asideRefusedLocked(t, p, env.Command, r) {
		s.recompute(ctx, t)
		return
	}
	s.answerSendLocked(t, p, r.Success, local)
	s.recompute(ctx, t)
	s.deliver(p, frame)
	s.settleResponseLocked(t, p, env, r)
	// 静止时等着重启（refreshLocked）但当时还有在途命令（如 session_settled 触发的 get_state）：最后一条应答到了就停，
	// 不能等到下一回合的 session_settled，否则下一条消息仍由旧 agent（旧的 AgentProfile）处理。
	if t.refresh {
		s.stopIfQuiescentLocked(t)
	}
}

// ---- 命令下发 ----

// agentStreamBusy 是命令没能写进 agent 流时合成失败应答的错误文本。
const agentStreamBusy = "agent stream busy"

// dispatchLocked 把已注入 id 的命令写到 agent 流。调用方持有 t.mu 且 agent 就绪。
func (s *Service) dispatchLocked(t *thread, frame []byte) {
	var h struct {
		Type              string `json:"type"`
		ID                string `json:"id"`
		StreamingBehavior string `json:"streamingBehavior"`
	}
	_ = json.Unmarshal(frame, &h)
	denies := deniesOf(frame)
	if p := t.pending[h.ID]; denies == "" && p != nil {
		denies = p.denies
	}
	if denies != "" && !t.awaitsAnswerLocked(denies) {
		// 排着的时候审批已经在别处处理：说明不发
		if p := t.pending[h.ID]; p != nil {
			delete(t.pending, h.ID)
			if p.onSendFailure != nil {
				p.onSendFailure(t, ErrUIResolved.Error())
			}
			s.failCmdWith(t, p, ErrUIResolved.Error(), ErrUIResolved)
		}
		return
	}
	aside := false
	if ask, _ := asideFlags(frame); ask {
		if p := t.pending[h.ID]; p != nil && p.send != nil && t.asideOpenLocked() {
			aside, p.aside = true, true
		} else {
			// 排着的时候主任务已经停下，或在等主人回答
			frame = plainSteer(frame)
			h.Type, h.StreamingBehavior = "prompt", "steer"
			if p != nil {
				p.cmdType, p.aside = h.Type, false
				if p.send != nil {
					p.send.cmdType = h.Type
					s.asideClosedLocked(t, p.send)
				}
			}
		}
	}
	if aside {
		// 不进主会话，不参与下面的先后次序
	} else if h.Type == "prompt" && h.StreamingBehavior == "" {
		// 受理时线程空闲，写出时前面可能已有别的消息开始了回合（准备期间连发、两端同时发）：排在它后面。忙不忙由 Core 收到时判断，
		// 没写忙时怎么办的会被它拒收
		frame = append([]byte(`{"streamingBehavior":"followUp",`), bytes.TrimLeft(frame, " \t\r\n")[1:]...)
		h.StreamingBehavior = "followUp"
	} else if p := t.pending[h.ID]; p != nil && p.origin == originUser && (h.Type == "steer" || h.StreamingBehavior == "steer") && denies == "" && t.queuedBehind() {
		// Core 先交插话、再交排在后面的：前面还有系统排到后面的，这条插话也排过去，否则次序会反。
		// 附在审批上的说明除外：它要和拒绝一起被读到
		h.Type, h.StreamingBehavior, p.cmdType = "prompt", "followUp", "prompt"
		frame = mustSetKeys(frame, map[string]any{"type": h.Type, "streamingBehavior": h.StreamingBehavior})
	} else if p != nil && p.origin == originAuto && (h.Type == "steer" || h.StreamingBehavior == "steer") && t.kind == KindWork {
		if t.cutInReadyLocked() {
			t.cutInBatch = t.live.batch
		} else {
			// 现在插话会取消 agent 正在问、或接着要问主人的问题：先排在后面，等到不会打断提问时再提到前面（cutInLocked）
			h.Type, h.StreamingBehavior, p.cmdType = "prompt", "followUp", "prompt"
			frame = mustSetKeys(frame, map[string]any{"type": h.Type, "streamingBehavior": h.StreamingBehavior})
			t.cutIns = append(t.cutIns, cutIn{text: cutInText(frame)})
			s.cutInSoonLocked(t)
		}
	}
	if p := t.pending[h.ID]; p != nil && p.send != nil {
		p.send.behind = h.Type == "prompt" && h.StreamingBehavior == "followUp"
	}
	if p := t.pending[h.ID]; p != nil && p.stop != nil {
		if t.holdStopLocked(p, frame) {
			return
		}
		err := s.checkStopLocked(t, p.stop)
		if err == nil && !p.stop.force {
			turn := p.stop.turn
			if turn == t.turn.was {
				turn = t.turn.id
			}
			frame, err = withTurn(frame, turn)
		}
		if err != nil {
			delete(t.pending, h.ID)
			if p.onSendFailure != nil {
				p.onSendFailure(t, err.Error())
			}
			s.failCmdWith(t, p, err.Error(), err)
			return
		}
	}
	if p := t.pending[h.ID]; p != nil && p.proc != "" && p.proc != t.rxProc {
		delete(t.pending, h.ID)
		s.failCmdWith(t, p, undeliveredError, nil)
		return
	}
	if s.firstElsewhereLocked(t, h.ID) {
		return
	}
	if p := t.pending[h.ID]; p != nil && h.Type == "set_loop_mode" {
		if err := s.checkLoopConditionLocked(t, frame); err != nil {
			delete(t.pending, h.ID)
			if p.onSendFailure != nil {
				p.onSendFailure(t, err.Error())
			}
			s.failCmdWith(t, p, err.Error(), err)
			return
		}
	}
	first := t.first != nil && t.first.p != nil && t.first.p == t.pending[h.ID] && !t.first.written
	if err := s.markFirstLocked(t, t.pending[h.ID]); err != nil {
		slog.Warn("threads: 首条消息没有写给 agent", "thread", t.id, "err", err)
		p := t.pending[h.ID]
		delete(t.pending, h.ID)
		if p.onSendFailure != nil {
			p.onSendFailure(t, err.Error())
		}
		s.failCmdWith(t, p, err.Error(), err)
		return
	}
	if p := t.pending[h.ID]; attachmentCommands[h.Type] || p != nil && len(frameImageRefs(frame)) > 0 {
		// 受理、投递之后又有打码：写进流的这一刻重新判定
		checked, err := s.recheckLocked(t, h.Type, frame, p)
		if err != nil {
			delete(t.pending, h.ID)
			s.unwriteFirstCmdLocked(t, p)
			if p.onSendFailure != nil {
				p.onSendFailure(t, err.Error())
			}
			s.failCmdWith(t, p, err.Error(), err)
			return
		}
		frame = checked
	}
	if p := t.pending[h.ID]; abortCommands[h.Type] || p != nil && p.stops {
		s.markStoppedLocked(t)
	}
	if attachmentCommands[h.Type] {
		err := s.markSendLocked(t, h.ID, frame, t.pending[h.ID])
		if err == nil {
			err = s.markTaggedLocked(t, frame, t.pending[h.ID])
		}
		if err != nil {
			if none := (errNotResumed{}); errors.As(err, &none) {
				r := t.pending[h.ID].send
				s.withdrawLocked(t, r)
				s.endResumeLocked(t, r, none.why)
				return
			}
			slog.Warn("threads: 消息没有写给 agent", "thread", t.id, "err", err)
			if p := t.pending[h.ID]; p != nil {
				delete(t.pending, h.ID)
				s.unwriteFirstCmdLocked(t, p)
				if p.onSendFailure != nil {
					p.onSendFailure(t, err.Error())
				}
				s.failCmdWith(t, p, err.Error(), err)
			}
			return
		}
	}
	if t.sessionStartPending && h.Type != "oryn_mark_session_start" && !passiveCommand(h.Type) {
		t.sessionStartPending = false
		s.markSessionStartLocked(t, t.sessionStartExplicit)
	}
	if p := t.pending[h.ID]; p != nil && changesQueue[h.Type] {
		p.queueChange = &queueChange{}
		_ = json.Unmarshal(frame, p.queueChange)
		p.queueChange.rev = t.queueRev
	}
	frame = withoutImageRefs(frame)
	if key := attemptKey(frame); key != "" {
		frame = mustSetKeys(frame, map[string]any{orynKeyField: key, orynAttemptKey: nil})
	}
	if id := deniesOf(frame); id != "" {
		if p := t.pending[h.ID]; p != nil {
			p.denies = id
		}
		frame = mustSetKeys(frame, map[string]any{orynDeniesKey: nil})
	}
	if keptOf(frame) != (keptCopy{}) {
		frame = mustSetKeys(frame, map[string]any{orynKeptKey: nil})
	}
	// 正文里的 @s:<id> 要求 Core 先有真值：注册帧排在命令之前（Core 串行处理命令）；注册没写全就不写出命令
	fail := s.registerMentionedSecretsLocked(t, h.Type, frame)
	if aside {
		frame, h.Type = asWritten(frame), btwAside
	} else if _, id := asideFlags(frame); id != "" {
		frame = mustSetKeys(frame, map[string]any{orynAsideSteerKey: nil})
	}
	if fail == "" && !t.agent.send(frame) {
		fail = agentStreamBusy
	}
	if fail != "" {
		if p := t.pending[h.ID]; p != nil {
			delete(t.pending, h.ID)
			s.dropSent(p)
			if s.driftSendLocked(t, p) {
				return
			}
			s.unwriteFirstCmdLocked(t, p)
			if p.send != nil {
				s.unwriteSendLocked(t, p.send)
			}
			if p.onSendFailure != nil {
				p.onSendFailure(t, fail)
			}
			left := s.leaveSendLocked(t, p.send)
			s.failCmdWith(t, p, fail, nil) // 连同认领的输入框草稿一起还原
			if !left {
				s.failTaggedInput(t.id, p.inputKey(), p.taggedSha, fail)
			}
		}
		return
	}
	auto := false
	p := t.pending[h.ID]
	if p != nil {
		p.sent, p.on = true, t.agent
		auto = p.origin == originAuto && !p.ownerReply
		if p.origin == originAuto && messageCommands[h.Type] {
			if r := s.results.Load(); r != nil && strings.HasPrefix(p.tag, r.backTag) {
				t.result.extend = true
			}
			// 自动化消息开启（或并入）的这段活动：宿主工具调用记为 auto 来源
			t.autoActive = true
		}
	}
	noteDispatchLocked(t, h.Type, h.ID, frame, p)
	noteOriginLocked(t, h.Type, p)
	noteInputLocked(t, h.Type, h.ID, frame, p)
	if messageCommands[h.Type] {
		// 静止后的第一条消息决定 autoOnly，其后的逐条取与；任何新消息都让此前的 [SILENT] 失效
		if t.segMsgs {
			t.autoOnly = t.autoOnly && auto
		} else {
			t.autoOnly, t.segMsgs = auto, true
		}
		t.quiet = false
	} else if t.kind == KindSpace && p != nil && p.origin == originUser && (h.Type == "resume" || h.Type == "retry") {
		// 主人让协调者继续或重试：不沿用上一段活动的来源（工作线程不改，见 onAgentEndLocked 的沉默判定）
		t.autoOnly, t.segMsgs = false, true
	}
	switch h.Type {
	case "prompt", "abort_and_prompt", "resume":
		s.beginTurnLocked(t, frame, first)
		t.check.marks++
		// prompt / resume 的应答先于 agent_start 到达；乐观地进入 working，避免中间闪现 idle
		if !t.live.working {
			t.live.working, t.began = true, false
		}
		t.settled, t.resettle = false, false
		t.quiet = false
	}
}

// enqueueLocked 登记未决命令并下发或排队；返回错误码（queue_full）或 nil。调用方持有 t.mu。
func (s *Service) enqueueLocked(t *thread, frame []byte, p *pendingCmd) error {
	var h struct {
		ID string `json:"id"`
	}
	_ = json.Unmarshal(frame, &h)
	if h.ID == "" {
		id := s.newCmdID()
		var err error
		if frame, err = omprpc.SetID(frame, id); err != nil {
			return errf(RouteInvalidFrame, err.Error())
		}
		h.ID = id
	}
	// 刷新停止期间旧 agent 不再接新命令；orb 冻结 / 停机 / 唤醒途中，旧流也可能失效。先排队，
	// 等待可用的流，由 onReadyLocked 下发。fork copy 的 fork 还没成功时同样排队（见 sendForkLocked）。
	if !t.stopping && t.agentReady() && !orbSuspended(s.orbState(t.orbID)) && !t.forkPending && t.forkEntry == "" && (!t.recalling || p != nil && p.recall) {
		if err := s.admitRecoveryLocked(s.ctx, t, p, s.st.Q); err != nil {
			return err
		}
		if p != nil {
			t.pending[h.ID] = p
		}
		if p != nil && !p.recall && messageCommands[p.cmdType] && t.queueNeedsWake() {
			// orb 刚从唤醒中变过来、排着的还没下发：排到它们后面，按就绪流程一起下发
			t.queue = append(t.queue, frame)
			if !t.rewriting {
				s.onReadyLocked(s.ctx, t)
			}
			return nil
		}
		s.dispatchLocked(t, frame)
		return nil
	}
	if p != nil && p.cmdType == cmdAbortRetry {
		return errAgentUnreachable() // 不排到恢复之后（见 onceOnly）
	}
	if p != nil && p.recall {
		// 撤回的一步不排队：就绪后要先撤回完才放行队列，排在里面就互相等着。没做完的留有记录，就绪时重新来（recallFirstLocked）
		return errf("agent_error", undeliveredError)
	}
	if len(t.queue) >= queueLimit {
		return errf("queue_full", fmt.Sprintf("thread command queue is full (%d)", queueLimit))
	}
	if err := s.admitRecoveryLocked(s.ctx, t, p, s.st.Q); err != nil {
		return err
	}
	if p != nil {
		t.pending[h.ID] = p
	}
	// 不在这里清 settled：排队的命令由 len(t.queue) 阻止静止；会开启回合的 prompt / abort_and_prompt 在下发时
	// （dispatchLocked）清 settled。其余命令（get_state 等查询）下发后不会有回合，也就不会有 session_settled——
	// 在这里清 settled 会让它永远为 false，orb 永不冻结。
	t.queue = append(t.queue, frame)
	return nil
}

// queueNeedsWake 报告排队的命令里是否有值得唤醒 orb 的（只读查询之外的命令）。调用方持有 t.mu。
func (t *thread) queueNeedsWake() bool {
	for _, f := range t.queue {
		if typ, _, ok := frameHeader(f); !ok || !passiveCommand(typ) {
			return true
		}
	}
	return false
}

// passiveLocked 处理客户端的只读查询（见 passiveCommand）：agent 可接收命令时直接下发；agent 尚未就绪但会自行就绪时
// 排队，就绪后由 onReadyLocked 下发——包括新线程的 orb 仍在 provisioning 各阶段（requested / spawning / connecting /
// setting_up / resuming）、orb 在恢复途中、agent 正在启动或等 link 重连、agent 退出后等 orbd 重启它。只有确定不会自行
// 就绪时才立即拒绝（agentWontStart），免得查询在队列里滞留、阻止静止。从不唤醒 orb、不记用户交互、不清未读。
// 调用方持有 t.mu。
func (s *Service) passiveLocked(t *thread, line []byte, p *pendingCmd) error {
	st := s.orbState(t.orbID)
	if (!t.agentReady() || orbSuspended(st)) && s.agentWontStart(t, st) {
		return errf("agent_unavailable", fmt.Sprintf("%s: agent is not running (orb %s); read-only queries do not wake the orb", p.cmdType, st))
	}
	return s.enqueueLocked(t, line, p)
}

// agentWontStart 报告在没有用户交互（唤醒 / 重试）的情况下 agent 是否不会再就绪：orb 正在或已经挂起 / 失败 / 删除，
// 线程 failed 或 agent 重启耗尽，或 orb 已就绪却没有任何人在启动 agent（例如未自动启动的归档线程、agent 已退出且不再重启）。
// 调用方持有 t.mu。
func (s *Service) agentWontStart(t *thread, orbState string) bool {
	if orbGoingDown(orbState) || t.failed || t.live.restartExhausted {
		return true
	}
	if orbState != orbStateReady || t.starting || t.queueNeedsWake() {
		// orb 尚未就绪（provisioning / 恢复途中）、agent 正在启动，或队列里有用户命令（已请求唤醒）：会自行就绪
		return false
	}
	switch t.agentStatus {
	case apigen.AgentStatusStarting, apigen.AgentStatusReady:
		return false
	case apigen.AgentStatusExited:
		// 退出后仍有重启次数时 orbd 会重启它（onAgentStatus 置 unsynced）
		return !t.unsynced
	}
	return true
}

func (s *Service) newCmdID() string { return s.cmdIDPrefix + strconv.FormatUint(s.nextID.Add(1), 10) }

// setAgentStatusLocked 改 agent 进程状态，变了就推给已订阅的客户端（快照 agent.status 的增量）：订阅时 agent 还没就绪的
// 客户端（新线程、orb 冻结或控制面重启后唤醒）靠 ready 去拉 state 与命令表，否则模型一直显示未知，要等下一个回合。
// 调用方持有 t.mu。
func (s *Service) setAgentStatusLocked(t *thread, st apigen.AgentStatus) {
	if (st == apigen.AgentStatusStarting || st == apigen.AgentStatusReady) && t.firstUnsent() {
		t.first.startFailed = false
	}
	if t.agentStatus == st {
		return
	}
	t.agentStatus = st
	s.out().AgentStatus(t.id, st)
	s.watchStartLocked(t)
}

// refreshStateLocked 向 agent 发 get_state 并把结果写入实时缓冲。调用方持有 t.mu。
func (s *Service) refreshStateLocked(t *thread) { s.queryStateLocked(t, false) }

// queryStateLocked 同 refreshStateLocked；check 为真时另核对运行 / 静止（statecheck.go）。调用方持有 t.mu。
func (s *Service) queryStateLocked(t *thread, check bool) {
	if !t.agentReady() {
		return
	}
	frame, turns, marks := []byte(`{"type":"get_state"}`), t.turnFrames, t.check.marks
	_ = s.enqueueLocked(t, frame, &pendingCmd{cmdType: "get_state", refreshesState: true, check: check, after: func(t *thread, env omprpc.Envelope, data json.RawMessage) {
		if !env.OK() || len(data) == 0 {
			return
		}
		if check && t.check.marks != marks {
			return // 问的期间换过回合：答的可能是上一个的状态，下一轮核对再问
		}
		// 真实应答（不是 gap / 退出时合成的失败）：gap 后重放的交互必然先于它到达
		s.reconcileGapUILocked(t)
		s.reconcileAnswersLocked(t)
		rs := t.live.SetState(data)
		if t.turnFrames == turns { // Core 先算好状态、晚一步才写出：这期间报过换回合的，以那一帧为准，否则刚开始的回合会被清掉、停不了
			defer s.syncTurnLocked(t, data)
		}
		if rs.IsStreaming != nil && *rs.IsStreaming && t.source == sourceNone && len(t.waiting) == 0 {
			loseSourceLocked(t) // 正在跑，却没看到是谁开始的
		}
		if check {
			s.compareStateLocked(t, rs)
		}
		if t.unsynced {
			s.loseAsidesLocked(t)
			// 重新同步（重启 / gap / agent 重启）后的第一份快照：以它恢复 working 与 settled（CP10）
			// 查询之后已经写出了新的 prompt（崩溃续跑、排队的消息）：它马上开始回合，不在中途闪成空闲
			flying := t.promptInFlightLocked()
			if rs.IsStreaming != nil && (*rs.IsStreaming || !flying) {
				t.live.SetWorking(*rs.IsStreaming)
				t.began = *rs.IsStreaming
			}
			if rs.IsSettled != nil && !(*rs.IsSettled && flying) {
				if t.settled = *rs.IsSettled; t.settled { // 断连、重启期间静止的，补上结清
					s.dropSentLocked(context.Background(), t)
					notifySessionSettled(s.observer(), t.id)
				}
			}
			t.unsynced = false
			if rs.IsStreaming != nil && *rs.IsStreaming {
				s.reopenToolsLocked(t)
			}
			// M13 6.3：重新同步前静止状态未知，挂起的 reload_plugins 在这里补发
			defer s.reloadPluginsLocked(t)
			if rs.IsStreaming != nil && !*rs.IsStreaming && rs.IsSettled != nil && *rs.IsSettled {
				restSourceLocked(t)
				// 断连期间回合已结束、帧已丢：仍在跟踪的投递得不到 prompt_result（规则 7）
				s.endAllTurnsLocked(t, TurnUnknown, "")
			}
		} else if t.resettle && rs.IsSettled != nil && *rs.IsSettled {
			t.settled, t.resettle = true, false
			s.dropSentLocked(context.Background(), t)
			defer s.reloadPluginsLocked(t)
		}
		s.syncModelLocked(t, data)
	}})
}

// resettleLocked 在 prompt / resume 没有开始回合（被拒，或是 /context 这类本地命令）时调用：下发时清了 settled，而 Core 对它们不发
// session_settled，不恢复的话 orb 永不冻结。是否静止问 Core（可能还有后台任务在跑）；还有别的消息在途时由它们的结局决定，进程已退出的
// 由下一个进程的 get_state 决定。调用方持有 t.mu。
func (s *Service) resettleLocked(t *thread, env omprpc.Envelope) {
	if t.settled || t.unsynced || undelivered(env) {
		return
	}
	if t.promptInFlightLocked() {
		return
	}
	t.resettle = true
	s.refreshStateLocked(t)
}

// promptInFlightLocked 报告有没有已写给 agent、还没应答的消息命令。调用方持有 t.mu。
func (t *thread) promptInFlightLocked() bool {
	for _, p := range t.pending {
		if p.sent && (messageCommands[p.cmdType] || p.cmdType == "resume") {
			return true
		}
	}
	return false
}

// stateRefreshPendingLocked 报告是否有内部刷新 state 的 get_state 在途：期间缓存的 state 已过时（例如 todo 工具刚改了清单），
// 应答只写缓存、不推送给订阅方，所以这时订阅拿到的快照不能带旧 state。调用方持有 t.mu。
func (t *thread) stateRefreshPendingLocked() bool {
	for _, p := range t.pending {
		if p.refreshesState {
			return true
		}
	}
	return false
}

// queryLeafLocked 在 navigate_tree 成功后向 agent 发内部 get_tree，以应答的 leafId（即 sessionManager.getLeafId()，
// 与 switch_leaf 应答的 activeLeafId 同源）按受理时的叶子 leafBefore 走 switchLeafLocked。
// 选 get_tree 而非 get_messages_page：后者的应答（pageRpcMessages）只有 {messages, nextCursor?, totalMessages}，
// 叶子只编码在不透明的游标里，分支消息不超过 limit 时连游标都没有；且流式中回 session_busy。get_tree 直接给出
// leafId、不做忙碌检查，代价是整棵树随应答回传——它只在用户手动跳转时发一次。
// 内部命令：没有 reply，应答不交给任何 WS 客户端；发起方的 navigate_tree 应答已照常送达，不等这次查询。
// 查询失败（未送达、agent 退出）时不改叶子，之后入库的新条目照常推进它。调用方持有 t.mu。
func (s *Service) queryLeafLocked(t *thread, leafBefore *string, revBefore int64) {
	frame := []byte(`{"type":"get_tree"}`)
	_ = s.enqueueLocked(t, frame, &pendingCmd{cmdType: "get_tree", revBefore: revBefore, after: func(t *thread, env omprpc.Envelope, data json.RawMessage) {
		defer t.pruneIngestedLeafJumpsLocked()
		var d struct {
			LeafID json.RawMessage `json:"leafId"`
		}
		if !env.OK() || json.Unmarshal(data, &d) != nil || len(d.LeafID) == 0 {
			slog.Debug("threads: navigate_tree 后查询叶子失败", "thread", t.id, "err", env.ErrorText())
			return
		}
		var leaf *string
		if json.Unmarshal(d.LeafID, &leaf) != nil {
			return
		}
		// leafId 为 null：导航退到了根之前，空分支
		leaf = orEmptyLeaf(leaf)
		if t.consumeIngestedLeafJumpLocked(leaf, revBefore) || (eqPtr(leaf, t.leaf) && t.transcriptRev > revBefore) || eqPtr(leaf, leafBefore) {
			return
		}
		s.switchLeafLocked(context.Background(), t, leaf, true)
	}})
}

func (s *Service) refreshState(t *thread) {
	t.mu.Lock()
	s.refreshStateLocked(t)
	t.mu.Unlock()
}

// syncModelLocked 把 state 中的模型与思考级别写回线程行（agent 重启时 open_session 沿用）。
// 计划模式期间的活动模型与思考级别是临时切换，不得覆盖常驻线程行。
func (s *Service) syncModelLocked(t *thread, state json.RawMessage) {
	if t.refresh || t.stopping {
		return
	}
	st, ok := omprpc.ParseModelState(state)
	if !ok {
		return
	}
	t.planMode = st.PlanMode
	if st.PlanMode {
		return
	}
	var model *string
	if st.ModelID != "" {
		model = modelString(&apigen.ModelRef{Provider: st.Provider, ID: st.ModelID})
	}
	thinking := st.Thinking
	if eqPtr(model, t.model) && eqPtr(thinking, t.thinking) {
		return
	}
	t.model, t.thinking = model, thinking
	ctx := context.Background()
	if err := s.st.Q.SetThreadModel(ctx, db.SetThreadModelParams{Model: model, ThinkingLevel: thinking, UpdatedAt: s.now(), ID: t.id}); err == nil {
		s.publish(ctx, t.id)
	}
}

func eqPtr(a, b *string) bool {
	if a == nil || b == nil {
		return a == b
	}
	return *a == *b
}

// Command 处理客户端 `cmd`：路由检查、注入 id、下发或排队（orb 未就绪时触发唤醒）。只读查询（passiveCommand）
// 不算用户交互：从不唤醒 orb，orb 挂起时直接拒绝（见 passiveLocked）。协调线程只接受白名单内的命令。
// reply 收到 omp 应答（id 仍为注入值，由调用方换回客户端 id）。
func (s *Service) Command(ctx context.Context, threadID string, frame json.RawMessage, reply func(json.RawMessage)) error {
	_, err := s.command(ctx, threadID, frame, reply, originUser, autoInfo{})
	return err
}

// SetModel 以自动化来源（不清未读、不记用户交互）给线程下发 set_model 与 set_thinking_level（M15 R14：GitHub 评论里的
// `/model`、`/thinking` 指令）。m 为零值时不改模型，thinking 为空时不改思考级别；两者都空时什么也不发。orb 未就绪时
// 与其它命令一样排队并唤醒；模型与级别的落库随 agent 状态同步（见 syncModelLocked）。
func (s *Service) SetModel(ctx context.Context, threadID string, m apigen.ModelRef, thinking string) error {
	var frames []json.RawMessage
	if m.Provider != "" && m.ID != "" {
		f, _ := json.Marshal(map[string]string{"type": "set_model", "provider": m.Provider, "modelId": m.ID})
		frames = append(frames, f)
	}
	if thinking != "" {
		f, _ := json.Marshal(map[string]string{"type": "set_thinking_level", "level": thinking})
		frames = append(frames, f)
	}
	for _, f := range frames {
		if _, err := s.command(ctx, threadID, f, nil, originAuto, autoInfo{}); err != nil {
			return err
		}
	}
	return nil
}

// Abort 以自动化来源中止线程正在进行的回合（abort 帧；M15 R25 的任务时限）。agent 没有就绪或线程不在工作中时什么也不做：
// 不为一次中止唤醒 orb，也不把 abort 排进队列等到下一个回合才生效。
func (s *Service) Abort(ctx context.Context, threadID string) error {
	t, err := s.get(ctx, threadID)
	if err != nil {
		return err
	}
	t.mu.Lock()
	working := t.stoppableLocked()
	t.mu.Unlock()
	if !working {
		return nil
	}
	_, err = s.command(ctx, threadID, json.RawMessage(`{"type":"abort"}`), nil, originAuto, autoInfo{})
	return err
}

// stoppableLocked 报告线程是否有能中止的活动。调用方持有 t.mu。
func (t *thread) stoppableLocked() bool {
	return t.agentReady() && (t.state == StateWorking || t.state == StateAwaitingInput)
}

// sshSelfManaged 报告线程当前的 orb 是否自管 SSH 主机：只有不支持 omphome-apply 的旧版 runner（用那台机器自己的
// ssh.json）；M21 起支持它的 runner 与 orb 一样由 Oryn 下发。没有 orb 或读不到 orb 行时按受管处理。
func (s *Service) sshSelfManaged(ctx context.Context, t *thread) bool {
	t.mu.Lock()
	orbID := t.orbID
	t.mu.Unlock()
	return s.orbSSHSelfManaged(ctx, orbID)
}

// orbSSHSelfManaged 报告该 orb 上的线程是否自己管理 SSH 主机目录：只有不支持 omp-home 下发的旧版 runner 是。
func (s *Service) orbSSHSelfManaged(ctx context.Context, orbID string) bool {
	if orbID == "" {
		return false
	}
	o, err := s.st.Q.GetOrb(ctx, orbID)
	if err != nil || !orbs.IsRunner(o) {
		return false
	}
	_, feats := s.orbs.Features(orbID)
	return !slices.Contains(feats, orbs.FeatureOmpHomeApply)
}

// command 是 Command 与 Deliver 的共同主体。originAuto（自动化投递）不清未读、不通知 Seen、不记用户交互
// （记 agent 活动），唤醒逻辑相同。auto 是自动投递记下的标签与另一方（只由 Deliver 给出）；帧上的 orynTag 一律删除丢弃。
// 返回已登记的未决命令（只读查询与带附件的命令返回 nil）。用户发出的消息命令会带上尚未交给 agent 的写作块改稿
// （见 takePendingDrafts）；命令未被受理时撤销送达标记。
func (s *Service) command(ctx context.Context, threadID string, frame json.RawMessage, reply func(json.RawMessage), origin cmdOrigin, auto autoInfo) (_ *pendingCmd, err error) {
	route, cmdType := RouteCommand(frame)
	switch route {
	case RouteInvalidFrame:
		return nil, errf(RouteInvalidFrame, "frame must be an omp command object with a type")
	case RouteManaged:
		return nil, errf(RouteManaged, cmdType+" is managed by Oryn")
	case RouteUseOrynFork:
		return nil, errf(RouteUseOrynFork, "use POST /api/v1/threads/{id}/fork")
	}
	// 客户端不能伪造投递标签：帧上的 orynTag 删除并丢弃
	_, frame = takeTag(frame)
	var stopTurn, stopTicket string
	bound := abortCommands[cmdType] && origin != originAuto
	if bound {
		if stopTurn, stopTicket, frame, err = takeStop(frame); err != nil {
			return nil, err
		}
	}
	// 输入框草稿认领（orynDraft）一律从帧上取下，只有用户发出的消息才认领
	claim, frame, err := takeComposerClaim(frame)
	if err != nil {
		return nil, err
	}
	ids, frame, err := takeAttachments(cmdType, frame)
	if err != nil {
		return nil, err
	}
	files, frame, err := takeIDList(cmdType, frame, orynFilesKey)
	if err != nil {
		return nil, err
	}
	t, err := s.get(ctx, threadID)
	if err != nil {
		return nil, err
	}
	if frame, err = s.identifyImages(ctx, threadID, frame); err != nil {
		return nil, err
	}
	var aside bool
	cmdType, frame, aside = s.admitAside(ctx, t, cmdType, frame, origin, len(ids)+len(files) > 0)
	key := ""
	if attachmentCommands[cmdType] {
		key = frameKey(frame)
	}
	// 控制面重启前就有了结果的消息：按那次的结果答复
	if resp, done, err := s.settledSend(ctx, threadID, key, cmdType); err != nil || done {
		if err == nil && reply != nil {
			reply(resp)
		}
		return nil, err
	}
	// 打过码、还没恢复的原图不受理（先于改稿与草稿认领：被拒时两者都不动）
	if err := CheckWithheld(ctx, s.st.Q, threadID, slices.Concat(ids, files, known(frameImageRefs(frame)))); err != nil {
		return nil, err
	}
	// 人和助手发起的停止只停带来的那个回合（同样先于认领）；控制面自己的中止不带标识
	var stop *stopBind
	recoverable := s.RecoveryEnabled() && t.kind == KindWork
	checkRecovery := recoverable && !bound && replacesRecovery(cmdType)
	if recoverable && messageCommands[cmdType] {
		var m struct{ Message *string }
		if json.Unmarshal(frame, &m) != nil || m.Message == nil {
			return nil, errf(RouteInvalidFrame, "message must be a string")
		}
	}
	if bound || recoverable && cmdType == cmdAbortRetry && origin == originUser {
		t.mu.Lock()
		var onlyWait bool
		if recoverable && origin == originUser {
			onlyWait, err = s.stopRecoveryLocked(ctx, t, cmdType, &stopTurn, stopTicket)
		}
		if bound && !onlyWait && err == nil {
			stop, err = s.admitStopLocked(ctx, t, stopTurn, stopTicket)
		}
		t.mu.Unlock()
		if err != nil {
			return nil, err
		}
		if onlyWait {
			if reply != nil {
				reply(sendOK(cmdType))
			}
			return nil, nil
		}
	} else if checkRecovery && origin == originUser {
		// 等暂存回答时先挡住自动接续。真正受理才删登记，拒绝时只解除抢先保护。
		t.recoveryHolds.Add(1)
		defer t.recoveryHolds.Add(-1)
	}
	if h := s.heldAnswers.Load(); origin == originUser && h != nil {
		if abortCommands[cmdType] {
			if err := h.stop(ctx, threadID); err != nil {
				return nil, err
			}
		} else if messageCommands[cmdType] {
			if err := h.flush(ctx, threadID); err != nil {
				return nil, err
			}
		}
	}
	if id := deniesOf(frame); id != "" {
		t.mu.Lock()
		open := t.awaitsAnswerLocked(id)
		t.mu.Unlock()
		if !open {
			return nil, ErrUIResolved
		}
	}
	steers := ""
	if messageCommands[cmdType] && origin == originUser {
		if steers, frame, err = s.asideSteer(ctx, threadID, key, frame); err != nil {
			return nil, err
		}
	}
	var drafts []draftMark
	if messageCommands[cmdType] && origin == originUser {
		written := frame // 主人写的原文：改稿块、附件块还没追加
		defer func() {
			if err == nil {
				s.ownerMessaged(context.WithoutCancel(ctx), t, written, ids)
			}
		}()
		// 改稿块必须早于附件块追加（附件块保持在消息最后）；读库失败不阻断用户消息
		var block string
		var marks []draftMark
		var derr error
		if !aside { // 旁问到不了主任务：受理判定之后才改的留给下一条消息
			block, marks, derr = s.takePendingDrafts(ctx, threadID)
		}
		if derr != nil {
			slog.Warn("threads: 读取待送达改稿失败", "thread", threadID, "err", derr)
		} else if block != "" {
			drafts = marks
			defer func() {
				if err != nil {
					s.restoreDrafts(context.WithoutCancel(ctx), threadID, drafts)
				}
			}()
			if frame, err = appendMessage(frame, block); err != nil {
				return nil, errf(RouteInvalidFrame, err.Error())
			}
		}
	}
	if t.kind != KindWork {
		if !coordinatorAllowed(t.kind, cmdType) {
			return nil, errf(CodeCoordinatorRestricted, cmdType+" is not available in coordinator conversations")
		}
		if t.kind == KindSpace && cmdType == "prompt" {
			if slash, denied := spaceDeniedSlash(frame); denied {
				return nil, errf(CodeCoordinatorRestricted, slash+" is not available in Space conversations")
			}
		}
		if len(ids) > 0 {
			return nil, errf(CodeCoordinatorRestricted, "coordinator conversations do not accept attachments")
		}
		if err := s.ensureCoordOrb(ctx, t); err != nil {
			return nil, err
		}
		if len(files) > 0 {
			// 助手对话与 Space 协调对话（M52）引用文件库：绑定到本对话，消息末尾追加沙箱路径的附件块
			if frame, err = s.withLibraryFiles(ctx, t, frame, files); err != nil {
				return nil, err
			}
		}
	} else if len(files) > 0 {
		return nil, errf("invalid", orynFilesKey+" is only accepted in assistant and Space conversations")
	}
	// M18：orb 线程的 SSH 主机由 Oryn 集中管理并下发，agent 自己改 ssh.json 会被下一次下发覆盖；
	// 旧版 runner 的线程管理的是那台机器自己的 ssh.json，照常放行。
	if t.kind == KindWork && sshManageCommand(cmdType, frame) && !s.sshSelfManaged(ctx, t) {
		return nil, errf(RouteManaged, sshManagedMessage)
	}
	if !messageCommands[cmdType] || origin != originUser {
		claim = nil
	}
	p := &pendingCmd{cmdType: cmdType, reply: reply, origin: origin, tag: auto.tag, ownerReply: auto.ownerReply, drafts: drafts, stop: stop, checkRecovery: checkRecovery}
	if checkRecovery {
		defer func() {
			if err == nil && p.tookOver {
				s.Publish(s.ctx, t.id)
			}
		}()
	}
	send := newSend{key: key, frame: frame, attachments: ids, origin: origin, tag: auto.tag, peer: auto.peer, asideSteer: steers}
	if claim != nil || key != "" {
		// 同一版已发出 → 拒绝；主草稿仍是这一版 → 清空。正文与认领同一事务落库（见 outbox.go）。命令没能受理时一起撤销
		//（rev 期间没变才还原内容）
		if p.composer, err = s.claimComposerDraft(ctx, threadID, claim, send); err != nil {
			return nil, err
		}
		defer func() {
			if err != nil {
				s.dropSend(t, p.send, key)
				if steers != "" {
					s.setAside(threadID, steers, asideNone)
				}
				s.restoreComposerDraft(context.WithoutCancel(ctx), threadID, p.composer)
			}
		}()
		if steers != "" {
			s.pushAside(ctx, threadID, steers)
		}
	}
	if len(ids) > 0 {
		return nil, s.commandWithAttachments(ctx, t, frame, ids, p, send)
	}
	id := s.newCmdID()
	line, err := omprpc.SetID(frame, id)
	if err != nil {
		return nil, errf(RouteInvalidFrame, err.Error())
	}
	if !passiveCommand(cmdType) {
		// M39：维护期间的用户活动取消回收（先于入队）；只读查询不算用户交互
		s.abortReclaim(ctx, s.threadOrb(t))
	}
	t.mu.Lock()
	if s.RecoveryEnabled() && origin == originUser && cmdType == "set_session_oauth_account" {
		if model := parseModel(t.model); model != nil {
			p.credentialProvider = model.Provider
		}
	}
	var hold bool
	var restore string
	if t.orbID == "" {
		// 没有 orb：挂在已保存的工作区上时消息暂持并启动恢复（M39，workspace.go），其余命令按恢复状态报错
		a, gerr := s.restoreGateLocked(ctx, t, cmdType)
		if gerr != nil {
			t.mu.Unlock()
			return nil, gerr
		}
		hold, restore = true, a
	} else if h, gerr := s.swapGateLocked(ctx, t, cmdType); gerr != nil {
		t.mu.Unlock()
		return nil, gerr
	} else {
		hold = h
	}
	orbID := t.orbID
	if hold {
		// 搬迁 / 恢复期间暂持（见 swaphold.go）：不下发、不唤醒，搬迁结束时按受理顺序放出
		if err := s.holdLocked(ctx, t, frame, nil, p); err != nil {
			t.mu.Unlock()
			return nil, err
		}
		if origin == originUser {
			s.clearUnreadLocked(ctx, t)
			s.observer().Seen(t.id)
		}
		s.beginRestoreLocked(ctx, t, restore)
		t.mu.Unlock()
		return p, nil
	}
	if passiveCommand(cmdType) {
		err := s.passiveLocked(t, line, &pendingCmd{cmdType: cmdType, reply: reply})
		t.mu.Unlock()
		return nil, err
	}
	if err := s.boxStoppedLocked(ctx, orbID); err != nil {
		// 停着的 box 不受理命令：消息不进队列（后台唤醒会被闸门挡下，命令只会一直挂着）
		t.mu.Unlock()
		return nil, err
	}
	if cmdType == "queue_clear" && origin == originUser { // 停止只针对它带来的回合；排着的由 ReturnWaiting 取回
		s.returnResumedLocked(t)
		s.stopQueuedLocked(ctx, t)
	}
	s.startWaitingSendsLocked(ctx, t) // 重启前排着的先于这一条
	p.id = id
	if cmdType == "switch_leaf" || cmdType == "navigate_tree" {
		p.leafBefore, p.revBefore = copyStr(t.leaf), t.transcriptRev
	}
	if cmdType == "omfg" {
		if err := admitOmfgLocked(t, p); err != nil {
			t.mu.Unlock()
			return nil, err
		}
	}
	trackSendLocked(t, p, send)
	if messageCommands[cmdType] && len(t.msgOrder) > 0 {
		// 前面有仍在投递附件的消息：按受理顺序排在它后面
		sl, err := s.reserveMsgLocked(t, p, false)
		if err != nil {
			t.mu.Unlock()
			return nil, err
		}
		s.readyMsgLocked(t, sl, line, p)
	} else if err := s.enqueueLocked(t, line, p); err != nil {
		t.mu.Unlock()
		return nil, err
	}
	if cmdType == "terminal_resize" {
		// omp 不为 resize 发帧：由控制面告知其它窗口（含发起方）当前尺寸归属
		var rz struct {
			TerminalID string `json:"terminalId"`
			Cols       int    `json:"cols"`
			Rows       int    `json:"rows"`
		}
		if json.Unmarshal(frame, &rz) == nil && rz.TerminalID != "" && rz.Cols > 0 && rz.Rows > 0 {
			s.out().TermResized(t.id, rz.TerminalID, rz.Cols, rz.Rows)
		}
	}
	needWake := !t.agentReady() || s.orbState(orbID) != orbStateReady // 冻结的 orb 上 agent 流仍在，但进程已暂停
	if origin == originUser {
		s.clearUnreadLocked(ctx, t)
		t.startStopped = false // 停止之后主人又有动作（例如开目标模式）：要 agent 起来处理
		if messageCommands[cmdType] {
			t.crashResumed = false // 主人开始新的一轮：它再被崩溃打断时可以重新自动续跑
		}
	}
	s.recompute(ctx, t)
	if origin == originUser {
		s.observer().Seen(t.id)
	}
	t.mu.Unlock()
	if origin == originUser {
		s.touchUser(orbID)
	} else {
		s.touchAgent(orbID)
	}
	if needWake {
		s.wakeCommand(threadID, orbID, p)
	}
	return p, nil
}

// ---- 消息附件（M3 计划 5.3）----

// orynAttachmentsKey 是客户端在 prompt / steer / follow_up / abort_and_prompt / steer_subagent 帧上携带附件 id 的 Oryn 扩展字段；
// 控制面在下发前删除它（omp 永远看不到），投递完成后把附件块追加到 message 末尾。
const orynAttachmentsKey = "orynAttachments"

// messageCommands 是消息命令（都有 message 字段）：可以带附件，且按受理顺序下发（见 thread.msgOrder）。
var messageCommands = map[string]bool{"prompt": true, "steer": true, "follow_up": true, "abort_and_prompt": true}

// attachmentCommands 是可以带附件的命令：消息命令，加上引导子 agent（`steer_subagent` 同样有 message 字段，
// 附件块追加在它末尾；它不是主会话的用户输入，不进消息命令的草稿、回合与崩溃续跑逻辑）。
var attachmentCommands = map[string]bool{"prompt": true, "steer": true, "follow_up": true, "abort_and_prompt": true, "steer_subagent": true}

// takeAttachments 取出并删除帧上的 orynAttachments，返回附件 id 与去掉该字段后的帧；没有该字段时原样返回。
func takeAttachments(cmdType string, frame json.RawMessage) ([]string, json.RawMessage, error) {
	return takeIDList(cmdType, frame, orynAttachmentsKey)
}

// takeIDList 取出并删除帧上的 id 列表扩展字段 key（orynAttachments / orynFiles），返回 id 与去掉该字段后的帧；
// 没有该字段时原样返回。只有 attachmentCommands 可以带非空列表，列表须满足 checkIDList。
func takeIDList(cmdType string, frame json.RawMessage, key string) ([]string, json.RawMessage, error) {
	var m map[string]json.RawMessage
	if json.Unmarshal(frame, &m) != nil {
		return nil, frame, nil // RouteCommand 已校验过帧
	}
	raw, has := m[key]
	if !has {
		return nil, frame, nil
	}
	delete(m, key)
	var ids []string
	if string(raw) != "null" {
		if err := json.Unmarshal(raw, &ids); err != nil {
			return nil, nil, errf(RouteInvalidFrame, key+" must be an array of ids")
		}
	}
	if len(ids) > 0 && !attachmentCommands[cmdType] {
		return nil, nil, errf(RouteInvalidFrame, cmdType+" does not accept "+key)
	}
	if err := checkIDList(key, ids); err != nil {
		return nil, nil, err
	}
	out, err := json.Marshal(m)
	if err != nil {
		return nil, nil, errf(RouteInvalidFrame, err.Error())
	}
	return ids, out, nil
}

// checkIDList 校验一条消息携带的 id 列表：互不相同且非空。
func checkIDList(key string, ids []string) error {
	seen := make(map[string]bool, len(ids))
	for _, id := range ids {
		if id == "" || seen[id] {
			return errf("invalid", key+" must be distinct, non-empty ids")
		}
		seen[id] = true
	}
	return nil
}

// attachmentBlockHead 是附件块的固定开头（前端据此识别并渲染为附件芯片）。
const attachmentBlockHead = transcript.AttachmentBlockHead

// attachmentBlock 构造追加到消息末尾的附件块。
func attachmentBlock(d []DeliveredAttachment) string {
	var b strings.Builder
	b.WriteString("\n\n")
	b.WriteString(attachmentBlockHead)
	for _, a := range d {
		m := a.Mime
		if m == "" {
			m = "application/octet-stream"
		}
		fmt.Fprintf(&b, "- %s (%s, %d bytes)\n", a.Path, m, a.Size)
	}
	b.WriteString("</oryn-attachments>")
	return b.String()
}

// appendMessage 把 text 追加到帧的 message 字段（缺省为空串；空消息时去掉前导空行）。
func appendMessage(frame []byte, text string) ([]byte, error) {
	var m map[string]json.RawMessage
	if err := json.Unmarshal(frame, &m); err != nil {
		return nil, err
	}
	var msg string
	if raw, ok := m["message"]; ok {
		if err := json.Unmarshal(raw, &msg); err != nil {
			return nil, fmt.Errorf("message must be a string")
		}
	}
	if msg == "" {
		text = strings.TrimLeft(text, "\n")
	}
	b, _ := json.Marshal(msg + text)
	m["message"] = b
	return json.Marshal(m)
}

// codedError 是带业务错误码的错误（internal/attachments.Error 实现）。
type codedError interface{ Coded() (code, message string) }

// bodiedError 是带专用响应体的业务错误（internal/desktop.Error 实现）。
type bodiedError interface{ ErrorBody() any }

// asThreadErr 把附件服务、浏览器 Profile 服务的业务错误转成本包的 *Error（API 据错误码映射状态）。
func asThreadErr(err error) error {
	var c codedError
	if errors.As(err, &c) {
		code, msg := c.Coded()
		e := errf(code, msg)
		var b bodiedError
		if errors.As(err, &b) {
			e.Body = b.ErrorBody()
		}
		return e
	}
	return err
}

// commandWithAttachments 处理带附件的客户端命令：受理时即在消息顺序队列里占位，记用户交互、必要时唤醒，
// 等 agent 就绪后投递附件、追加附件块，再按受理顺序入队；投递失败时以合成的失败应答结束该命令，并向线程广播一条 notice。
func (s *Service) commandWithAttachments(ctx context.Context, t *thread, frame []byte, ids []string, p *pendingCmd, send newSend) error {
	cmdType := p.cmdType
	if s.attach == nil {
		return errf("invalid", "attachments are not supported")
	}
	s.abortReclaim(ctx, s.threadOrb(t)) // M39：维护期间的用户活动取消回收（先于入队）
	t.mu.Lock()
	if t.orbID == "" {
		// 没有 orb：同 command，挂在已保存的工作区上时暂持（附件随帧持久化，恢复后再投递）并启动恢复（M39）
		a, err := s.restoreGateLocked(ctx, t, cmdType)
		if err == nil {
			err = s.holdLocked(ctx, t, frame, ids, p)
		}
		if err == nil {
			s.clearUnreadLocked(ctx, t)
			s.observer().Seen(t.id)
			s.beginRestoreLocked(ctx, t, a)
		}
		t.mu.Unlock()
		return err
	}
	orbID := t.orbID
	if err := s.boxStoppedLocked(ctx, orbID); err != nil {
		t.mu.Unlock()
		return err
	}
	if hold, err := s.swapGateLocked(ctx, t, cmdType); err != nil {
		t.mu.Unlock()
		return err
	} else if hold {
		err := s.holdLocked(ctx, t, frame, ids, p)
		if err == nil {
			s.clearUnreadLocked(ctx, t)
			s.observer().Seen(t.id)
		}
		t.mu.Unlock()
		return err
	}
	trackSendLocked(t, p, send)
	if err := s.startDeliveryLocked(t, frame, ids, p, false, false, s.cfg.ProvisionTimeout); err != nil {
		t.mu.Unlock()
		return err
	}
	needWake := !t.agentReady() || s.orbState(orbID) != orbStateReady
	s.clearUnreadLocked(ctx, t)
	s.recompute(ctx, t)
	s.observer().Seen(t.id)
	t.mu.Unlock()
	s.touchUser(orbID)
	if needWake {
		s.wakeCommand(t.id, orbID, p)
	}
	return nil
}

// requeueFrontLocked 把没到达 agent、要重发的命令放回队首。「未送达」不一定按写出的顺序到，彼此之间仍按受理顺序排。
// 调用方持有 t.mu。
func (t *thread) requeueFrontLocked(id string, line []byte, p *pendingCmd) {
	p.requeued = true
	order, i := t.sendOrder(p), 0
	for ; i < len(t.queue); i++ {
		_, prev, _ := frameHeader(t.queue[i])
		if q := t.pending[prev]; q == nil || !q.requeued || t.sendOrder(q) > order {
			break
		}
	}
	t.pending[id] = p
	t.queue = slices.Insert(t.queue, i, line)
}

// sendOrder 返回命令在受理顺序里的位置；首批命令先于所有消息，为 -1。调用方持有 t.mu。
func (t *thread) sendOrder(p *pendingCmd) int {
	if p == nil || p.send == nil {
		return -1
	}
	return slices.Index(t.sends, p.send)
}

// reserveMsgLocked 给 p 在消息顺序队列里占一个位置（front 时插到最前：重排的先于其后受理的消息，彼此之间按受理顺序）。
// 调用方持有 t.mu。
func (s *Service) reserveMsgLocked(t *thread, p *pendingCmd, front bool) (*msgSlot, error) {
	if !front && len(t.queue)+len(t.msgOrder) >= queueLimit {
		return nil, errf("queue_full", fmt.Sprintf("thread command queue is full (%d)", queueLimit))
	}
	if err := s.admitRecoveryLocked(s.ctx, t, p, s.st.Q); err != nil {
		return nil, err
	}
	sl := &msgSlot{p: p, front: front, order: t.sendOrder(p)}
	if front {
		i := 0
		for i < len(t.msgOrder) && t.msgOrder[i].front && t.msgOrder[i].order <= sl.order {
			i++
		}
		t.msgOrder = slices.Insert(t.msgOrder, i, sl)
	} else {
		t.msgOrder = append(t.msgOrder, sl)
	}
	return sl, nil
}

// readyMsgLocked 让 sl 可下发（frame 为 nil 表示该消息已失败、出队时跳过），并按受理顺序把队首起连续就绪的
// 消息交给 enqueueLocked（下发或进 t.queue）。调用方持有 t.mu。
func (s *Service) readyMsgLocked(t *thread, sl *msgSlot, frame []byte, p *pendingCmd) {
	sl.frame, sl.p, sl.ready = frame, p, true
	for len(t.msgOrder) > 0 && t.msgOrder[0].ready {
		head := t.msgOrder[0]
		t.msgOrder[0] = nil
		t.msgOrder = t.msgOrder[1:]
		if head.frame == nil {
			continue
		}
		if err := s.enqueueLocked(t, head.frame, head.p); err != nil {
			if head.p.onSendFailure != nil {
				head.p.onSendFailure(t, err.Error())
			}
			s.failCmd(t, head.p, err.Error())
		}
	}
}

// startDeliveryLocked 在消息顺序队列里占位（front 时占最前）、登记一次在途投递并在后台执行。fallback 为真（新建线程的
// 首条提示词、放出的暂持消息，没有可以同步报错的发起方）时投递失败仍发送命令，message 末尾注明失败原因；受理后才打码的
// 只去掉不可发送的附件（见 deliverRemaining）。调用方持有 t.mu。
// 不在这里清 settled：在途投递由 deliveries 阻止静止，命令入队 / 下发时各自维护 settled。
func (s *Service) startDeliveryLocked(t *thread, frame []byte, ids []string, p *pendingCmd, fallback, front bool, wait time.Duration) error {
	sl, err := s.reserveMsgLocked(t, p, front)
	if err != nil {
		return err
	}
	t.deliveries++
	p.unattended = fallback
	s.go_(func(ctx context.Context) { s.runDelivery(ctx, t, sl, frame, ids, p, fallback, wait) })
	return nil
}

func (s *Service) runDelivery(ctx context.Context, t *thread, sl *msgSlot, frame []byte, ids []string, p *pendingCmd, fallback bool, wait time.Duration) {
	var final []byte
	var note, reason string
	var err error
	if fallback {
		final, note, reason, err = s.deliverRemaining(ctx, t, frame, ids, wait)
	} else {
		var text string
		if text, err = s.deliverAttachments(ctx, t, ids, wait); err == nil {
			final, err = appendMessage(frame, text)
		}
		if err != nil && ctx.Err() == nil {
			reason = "attachment delivery failed: " + err.Error()
			slog.Warn("threads: 附件投递失败", "thread", t.id, "err", err)
		}
	}
	if err != nil && ctx.Err() != nil {
		// 服务关闭取消了投递（不是投递失败）：不发降级提示词、不确认首批命令——持久化的首批命令留待重启后续作；
		// 槽位保持占用，其后的消息不会越过它。
		t.mu.Lock()
		t.deliveries--
		t.mu.Unlock()
		if !fallback && p.send == nil {
			s.failCmd(t, p, "control plane is shutting down")
		}
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	t.deliveries--
	s.mu.Lock()
	live := s.threads[t.id] == t
	s.mu.Unlock()
	if !live {
		s.failCmd(t, p, "thread deleted")
		return
	}
	if t.takenBackLocked(p) { // 投递附件期间取回了，或不再续投
		s.readyMsgLocked(t, sl, nil, nil)
		s.recompute(ctx, t)
		return
	}
	s.warnOwner(t.id, note)
	if reason != "" {
		notice, _ := json.Marshal(map[string]string{"type": "notice", "level": "error", "message": reason, "source": "oryn"})
		s.out().Frame(t.id, notice)
	}
	if err != nil {
		s.failCmdWith(t, p, reason, err)
		s.readyMsgLocked(t, sl, nil, nil)
	} else {
		s.readyMsgLocked(t, sl, final, p)
	}
	needWake := !t.agentReady() || s.orbState(t.orbID) != orbStateReady
	s.recompute(ctx, t)
	if needWake && t.orbID != "" && (len(t.queue) > 0 || len(t.pending) > 0) {
		s.wake(t.id, t.orbID)
	}
}

// takenBackLocked 报告一条还在投递附件的消息是不是已经取回，或不再续投。调用方持有 t.mu。
func (t *thread) takenBackLocked(p *pendingCmd) bool {
	return p.send != nil && !p.send.openIn(t) || t.firstReturned && p.cmdType == "prompt" && p.send == nil && !p.recall
}

// failCmd 以合成的失败应答结束尚未入队的命令（带标签时按 error 结算）；随命令附上的改稿撤销送达标记，
// 认领的输入框草稿还原。
func (s *Service) failCmd(t *thread, p *pendingCmd, reason string) { s.failCmdWith(t, p, reason, nil) }

// failCmdWith 同 failCmd；cause 带错误码时应答带上它，附件不可发送（attachment_withheld）时另带附件 id。
func (s *Service) failCmdWith(t *thread, p *pendingCmd, reason string, cause error) {
	if s.driftSendLocked(t, p) || s.leaveSendLocked(t, p.send) {
		return
	}
	if len(p.drafts) > 0 {
		s.restoreDrafts(context.Background(), t.id, p.drafts)
	}
	restored := s.restoreComposerDraft(context.Background(), t.id, p.composer)
	if p.send != nil {
		s.refuseSendLocked(t, p.send, restored)
	}
	m := map[string]any{"type": "response", "id": s.newCmdID(), "command": p.cmdType, "success": false, "error": reason}
	var te *Error
	if errors.As(cause, &te) {
		m["code"], m["error"] = te.Code, te.Message
		if b, ok := te.Body.(apigen.AttachmentRefsError); ok {
			m["code"], m["attachmentIds"] = b.Code, b.AttachmentIds
		}
	}
	resp, _ := json.Marshal(m)
	s.deliver(p, resp)
	s.failTaggedAs(t.id, p, reason, true)
}

// deliverAttachments 等 agent 与 orb 就绪后把附件投递到 orb，返回要追加到消息末尾的附件块。
func (s *Service) deliverAttachments(ctx context.Context, t *thread, ids []string, wait time.Duration) (string, error) {
	if s.attach == nil {
		return "", errors.New("attachments are not supported")
	}
	if err := s.waitAgentReady(ctx, t, wait); err != nil {
		return "", err
	}
	t.mu.Lock()
	orbID := t.orbID
	t.mu.Unlock()
	// 投递时限由实现按附件总字节决定（见 Attachments.Deliver）
	if err := s.noteCopies(t.id, orbID, ids); err != nil {
		return "", err
	}
	d, err := s.attach.Deliver(ctx, orbID, t.id, ids)
	if nerr := s.noteCopies(t.id, orbID, ids); err == nil {
		err = nerr
	}
	// 写的途中又打了码：那次删除可能先于写完。失败的也可能已经写了几个
	t.mu.Lock()
	s.clearCopiesLocked(t)
	t.mu.Unlock()
	if err != nil {
		return "", err
	}
	return attachmentBlock(d), nil
}

// waitAgentReady 等到线程的 agent 可接收命令且 orb 为 ready（在途投递使线程不静止，此后 orb 不会被冻结）。
// agent 就绪 / 退出时经 readyWaiters 提前醒来；orb 状态变化（解冻）靠周期复查。
func (s *Service) waitAgentReady(ctx context.Context, t *thread, timeout time.Duration) error {
	return s.waitReady(ctx, t, timeout, false)
}

func (s *Service) waitReady(ctx context.Context, t *thread, timeout time.Duration, restore bool) error {
	deadline := time.NewTimer(timeout)
	defer deadline.Stop()
	tick := time.NewTicker(200 * time.Millisecond)
	defer tick.Stop()
	var ch chan apigen.AgentStatus
	defer func() {
		// TH1-12：超时或 ctx 取消时摘除未触发的等待通道，防止 readyWaiters 持续泄漏。
		if ch == nil {
			return
		}
		t.mu.Lock()
		for i, w := range t.readyWaiters {
			if w == ch {
				t.readyWaiters = append(t.readyWaiters[:i], t.readyWaiters[i+1:]...)
				break
			}
		}
		t.mu.Unlock()
	}()
	for {
		t.mu.Lock()
		st := s.orbState(t.orbID)
		switch {
		case restore && t.orbID == "" && t.restoring:
			// 还原成功后会改绑并启动 agent，失败时 restoring 会撤销。
		case t.orbID == "":
			t.mu.Unlock()
			return s.noOrbErr(ctx, t.id)
		case st == orbStateDeleted || st == "deleting":
			t.mu.Unlock()
			return errors.New("thread has no orb")
		case st == orbStateFailed:
			t.mu.Unlock()
			return errors.New("orb failed")
		case t.agentReady() && st == orbStateReady:
			t.mu.Unlock()
			return nil
		case t.startIdleLocked():
			t.mu.Unlock()
			return errors.New("the owner stopped the agent before it started")
		}
		if ch == nil {
			ch = make(chan apigen.AgentStatus, 1)
			t.readyWaiters = append(t.readyWaiters, ch)
		}
		t.mu.Unlock()
		select {
		case <-ch:
			ch = nil
		case <-tick.C:
		case <-deadline.C:
			// 协调宿主在 setup/resume 内部重试，尚不能启动 agent。普通环境仍按投递总时限处理。
			if t.kind != KindWork && (st == "setting_up" || st == "resuming") {
				deadline.Reset(timeout)
				continue
			}
			return fmt.Errorf("agent not ready within %s", timeout)
		case <-ctx.Done():
			return ctx.Err()
		}
	}
}

// call 向线程 agent 发送一条内部命令并等待应答（必要时唤醒 orb）。
func (s *Service) call(ctx context.Context, t *thread, frame []byte) (omprpc.Envelope, json.RawMessage, error) {
	return s.callWith(ctx, t, frame, &pendingCmd{})
}

func (s *Service) callWith(ctx context.Context, t *thread, frame []byte, p *pendingCmd) (omprpc.Envelope, json.RawMessage, error) {
	ch := make(chan json.RawMessage, 1)
	t.mu.Lock()
	orbID := t.orbID
	if orbID == "" {
		t.mu.Unlock()
		return omprpc.Envelope{}, nil, s.noOrbErr(ctx, t.id)
	}
	var typ struct {
		Type string `json:"type"`
	}
	_ = json.Unmarshal(frame, &typ)
	id := s.newCmdID()
	line, err := omprpc.SetID(frame, id)
	if err != nil {
		t.mu.Unlock()
		return omprpc.Envelope{}, nil, errf(RouteInvalidFrame, err.Error())
	}
	p.cmdType, p.internal = typ.Type, ch
	err = s.enqueueLocked(t, line, p)
	needWake := !t.agentReady() || s.orbState(orbID) != orbStateReady // 冻结的 orb 上 agent 流仍在，但进程已暂停
	t.mu.Unlock()
	if err != nil {
		return omprpc.Envelope{}, nil, err
	}
	if needWake {
		s.wake(t.id, orbID)
	}
	return s.awaitCall(ctx, t, id, typ.Type, ch)
}

// awaitCall 等一条 internal 命令的应答（至多 CallTimeout）；失败应答与超时都是错误。
func (s *Service) awaitCall(ctx context.Context, t *thread, id, typ string, ch <-chan json.RawMessage) (omprpc.Envelope, json.RawMessage, error) {
	cctx, cancel := context.WithTimeout(ctx, s.cfg.CallTimeout)
	defer cancel()
	select {
	case resp := <-ch:
		env, err := omprpc.ParseEnvelope(resp)
		if err != nil {
			return env, nil, err
		}
		var r responseHead
		_ = json.Unmarshal(resp, &r)
		if !env.OK() {
			return env, r.Data, errf("agent_error", fmt.Sprintf("%s: %s", typ, env.ErrorText()))
		}
		return env, r.Data, nil
	case <-cctx.Done():
		s.abandonCall(t, id)
		return omprpc.Envelope{}, nil, errf("timeout", typ+" timed out")
	}
}

// abandonCall 撤下调用方已放弃等待的内部命令：不在未决表与队列里留着它（agent 一直不应答时，它会让线程永远不算静止，
// 等着重启的 agent 也就停不下来）。迟到的应答按未知 id 丢弃。
func (s *Service) abandonCall(t *thread, id string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if _, ok := t.pending[id]; !ok {
		return
	}
	delete(t.pending, id)
	for i, f := range t.queue {
		if _, fid, ok := frameHeader(f); ok && fid == id {
			t.queue = append(t.queue[:i], t.queue[i+1:]...)
			break
		}
	}
	s.recompute(context.Background(), t)
	if t.refresh {
		s.stopIfQuiescentLocked(t)
	}
}

// MCPServerStatus 是 omp get_mcp_servers 应答里一个 MCP 服务器的状态（只取用到的字段）。
type MCPServerStatus struct {
	Name      string `json:"name"`
	Status    string `json:"status"` // connected / connecting / disconnected
	ToolCount int    `json:"toolCount"`
}

// MCPServers 向线程 agent 查询 MCP 服务器的连接状态（M26：MCP 运行投递前等所选服务器就绪）；agent 没起时按当前
// Profile 启动它。
func (s *Service) MCPServers(ctx context.Context, threadID string) ([]MCPServerStatus, error) {
	t, err := s.get(ctx, threadID)
	if err != nil {
		return nil, err
	}
	if t.kind != KindWork {
		if err := s.ensureCoordOrb(ctx, t); err != nil {
			return nil, err
		}
	}
	_, data, err := s.call(ctx, t, []byte(`{"type":"get_mcp_servers"}`))
	if err != nil {
		return nil, err
	}
	var r struct {
		Servers []MCPServerStatus `json:"servers"`
	}
	if err := json.Unmarshal(data, &r); err != nil {
		return nil, fmt.Errorf("get_mcp_servers: %w", err)
	}
	return r.Servers, nil
}

// ReconnectMCP 让 agent 正在运行、且 orb 在 users（orbID → mcp.json 服务器名，orbs.MCPRouteUsers 的结果）里的线程逐个
// 服务器重连（M43：控制面完成 OAuth 授权后，之前因 401 断开的 MCP 连接不必等会话重启）。不唤醒 orb、不启动 agent；
// 命令在后台发出，失败只记日志。
func (s *Service) ReconnectMCP(users map[string][]string) {
	if len(users) == 0 {
		return
	}
	s.reconnectMCP(func(t *thread) []string { return users[t.orbID] })
}

// ReconnectAssistantMCP 让协调宿主 orbID 上 agent 正在运行、且在 threadIDs 里的助手对话（kind = assistant）重连服务器
// names：某些 Bot 的 MCP 访问规则变了，只刷新这些 Bot 的对话的工具清单。同样不唤醒、失败只记日志。
func (s *Service) ReconnectAssistantMCP(orbID string, threadIDs map[string]bool, names []string) {
	if orbID == "" || len(threadIDs) == 0 || len(names) == 0 {
		return
	}
	s.reconnectMCP(func(t *thread) []string {
		if t.orbID != orbID || t.kind != KindAssistant || !threadIDs[t.id] {
			return nil
		}
		return names
	})
}

// reconnectMCP 对 pick 给出非空服务器名的已加载线程逐个发 mcp_action reconnect（pick 在 t.mu 下调用）。
func (s *Service) reconnectMCP(pick func(t *thread) []string) {
	for _, t := range s.loadedThreads() {
		t.mu.Lock()
		names := pick(t)
		live := len(names) > 0 && t.agentReady() && s.orbState(t.orbID) == orbStateReady
		t.mu.Unlock()
		if !live {
			continue
		}
		s.go_(func(ctx context.Context) {
			for _, name := range names {
				frame, err := json.Marshal(map[string]string{"type": "mcp_action", "name": name, "action": "reconnect"})
				if err != nil {
					continue
				}
				if _, _, err := s.call(ctx, t, frame); err != nil {
					slog.Warn("threads: MCP 重连失败", "thread", t.id, "server", name, "err", err)
				}
			}
		})
	}
}

// wake 唤醒线程所在 orb；orb 已就绪但 agent 未运行时直接启动 agent。调用方可能持有 t.mu，因此全部在后台进行。
func (s *Service) wake(threadID, orbID string) {
	s.wakeCommand(threadID, orbID, nil)
}

func (s *Service) wakeCommand(threadID, orbID string, p *pendingCmd) {
	s.go_(func(ctx context.Context) {
		s.abortReclaim(ctx, orbID) // M39：维护期间的唤醒取消回收（命令入口已同步取消过一次，这里兜住其余入口）
		if s.orbState(orbID) == orbStateReady {
			s.startAgent(ctx, threadID)
			if _, up := s.orbs.Ctl(orbID); up {
				return
			}
			// 断了线：可能连不回来了，让 orbs 过一会儿重新拉起
		}
		err := s.orbs.Wake(ctx, orbID)
		if err != nil && p != nil && p.tookOver {
			if t, e := s.get(ctx, threadID); e == nil {
				t.mu.Lock()
				if !p.sent && p.send != nil && p.send.openIn(t) && p.send.state == sendQueued {
					s.warnOwner(t.id, "环境没能唤醒，消息还没发出去。仍在排队，可以取回。")
				}
				t.mu.Unlock()
			}
		}
		if errors.Is(err, orbs.ErrRunnerOffline) {
			// runner 离线：命令留在队列里，runner 重新接入（→ ready）时由 orb 事件触发启动并按序下发
			slog.Debug("threads: runner 离线，命令排队等它重连", "thread", threadID, "orb", orbID)
		} else if errors.Is(err, orbs.ErrBoxStopped) {
			// box 被停下：启动后 orb 回到 ready，由 orb 事件触发启动
			slog.Debug("threads: box 已停止，等它启动", "thread", threadID, "orb", orbID)
		} else if errors.Is(err, orbs.ErrOrbLost) {
			// 机器已经不在：命令留在队列里，等主人重新查找到它，或换到新的 orb 上
			slog.Debug("threads: orb 的机器已经不在，命令排队等主人处理", "thread", threadID, "orb", orbID)
		} else if err != nil {
			slog.Warn("threads: 唤醒 orb 失败", "orb", orbID, "err", err)
		}
	})
}

// orbLostMessage 是机器已经不在的 orb 拒绝唤醒 / 自动投递时的说明。
const orbLostMessage = "the machine of this thread's environment is gone; the owner has to look for it again or continue in a new environment"

// boxStoppedMessage 是停着的 box 拒绝命令 / 唤醒时的说明。
const boxStoppedMessage = "this box is stopped; start it from the Boxes page"

// boxStoppedLocked 在 orb 不是 ready 且它是一台被闸门挡住的 box 时返回 box_stopped（M23）。只在 orb 不是 ready 时才查库：
// 普通线程的每条命令不多一次读。调用方持有 t.mu。
func (s *Service) boxStoppedLocked(ctx context.Context, orbID string) error {
	if s.orbState(orbID) != orbStateReady && s.orbs.BoxStopped(ctx, orbID) {
		return errf(CodeBoxStopped, boxStoppedMessage)
	}
	return nil
}

// scheduleStart 在后台启动线程的 agent。先同步把 agentStatus 标为 starting：从此刻到 startAgent 取得线程锁之间
// 到达的只读查询（新线程页面打开时的 terminal_list 等）排队等就绪，而不是被当作「没人在启动 agent」拒绝。
func (s *Service) scheduleStart(threadID string) {
	if t, err := s.get(s.ctx, threadID); err == nil {
		t.mu.Lock()
		s.scheduleStartLocked(t)
		t.mu.Unlock()
	}
}

func (s *Service) scheduleStartLocked(t *thread) {
	if t.startIdleLocked() {
		return // 主人停止之后没有再发消息
	}
	if !t.stopping && t.orbID != "" && t.agentStatus != apigen.AgentStatusReady {
		s.setAgentStatusLocked(t, apigen.AgentStatusStarting)
	}
	s.go_(func(ctx context.Context) { s.startAgent(ctx, t.id) })
}

// scheduleWorkStart 是环境就绪、建线程补查两条自动启动路径的共同决策点。
// 和归档、撤销、写出共用线程锁。重连不能取消已在启动或由 orbd 退避重试的进程。
func (s *Service) scheduleWorkStart(t *thread, busy bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.archivedAt != nil && !busy {
		if t.firstUnsent() && !t.starting && t.agentStatus == apigen.AgentStatusNone {
			if err := s.returnArchivedFirstLocked(t); err != nil {
				slog.Error("threads: 环境就绪时归档任务未能退回", "thread", t.id, "err", err)
				return
			}
			// 只在本次明确放弃启动时结束附件等待。重启加载时无法断定旧监督器已退出。
			t.startStopped = true
			s.notifyReadyWaiters(t, apigen.AgentStatusNone)
			s.recompute(s.ctx, t)
		}
		return
	}
	s.scheduleStartLocked(t)
}

// Wake 对应 `POST threads/{id}/wake`。
func (s *Service) Wake(ctx context.Context, threadID string) error {
	t, err := s.get(ctx, threadID)
	if err != nil {
		return err
	}
	if t.kind != KindWork {
		if err := s.ensureCoordOrb(ctx, t); err != nil {
			return err
		}
	}
	t.mu.Lock()
	orbID := t.orbID
	t.startStopped = false
	t.mu.Unlock()
	if orbID == "" {
		// 没有 orb：挂在已保存的工作区上时启动（或加入）恢复（M39）
		return s.wakeRestore(ctx, t)
	}
	s.abortReclaim(ctx, orbID) // M39：打开线程的显式唤醒（Wake）算用户活动，取消正在进行的回收
	s.touchUser(orbID)
	if s.orbState(orbID) == orbStateReady {
		s.scheduleStart(threadID)
		if _, up := s.orbs.Ctl(orbID); up {
			return nil
		}
	}
	if err := s.orbs.Wake(ctx, orbID); errors.Is(err, orbs.ErrRunnerOffline) {
		return errf(CodeRunnerOffline, "runner is offline; messages will be delivered when it reconnects")
	} else if errors.Is(err, orbs.ErrBoxStopped) {
		return errf(CodeBoxStopped, boxStoppedMessage)
	} else if errors.Is(err, orbs.ErrOrbLost) {
		return errf(CodeOrbLost, orbLostMessage)
	} else if err != nil {
		return err
	}
	return nil
}

// ErrUIResolved 表示 UI 请求已被其它客户端作答（先到先得）。
var ErrUIResolved = &Error{Code: "ui_resolved", Message: "ui request already resolved"}

// ErrUIExpired 表示没有人作答，UI 请求自己结束了（过期、撤回、回合停下或进程退出）：这次作答没有生效，什么都没执行。
var ErrUIExpired = &Error{Code: "ui_expired", Message: "ui request expired or was withdrawn; nothing was executed"}

// UIExpired 报告请求是不是没有人作答就结束了；控制面重启前结束的不知道，返回假。
func (s *Service) UIExpired(ctx context.Context, threadID, id string) bool {
	t, err := s.get(ctx, threadID)
	if err != nil {
		return false
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.answered.ended(id)
}

// UIResponse 提交一次作答并等到有结论（见 UIResponseKeyed），最多等 answerReplyWait。
func (s *Service) UIResponse(ctx context.Context, threadID string, frame json.RawMessage) error {
	wait, err := s.UIResponseKeyed(ctx, threadID, "", frame)
	if err != nil {
		return err
	}
	wctx, cancel := context.WithTimeout(ctx, answerReplyWait)
	defer cancel()
	if err = wait(wctx); err != nil && wctx.Err() != nil && ctx.Err() == nil {
		return errAnswerUnconfirmed()
	}
	return err
}

func noWait(context.Context) error { return nil }

// UIResponseKeyed 处理客户端 `ui.response`：只接受侧通道应答（RouteSideChannel），普通命令必须走 Command 的路由检查。
// 登记之后立即返回，wait 等到结论：nil = 受理。extension_ui_response 先到先得，交到发起请求的 agent 进程之后才算受理，
// 才移除请求并广播 ui.resolved；交不到时请求仍待答，可以重新提交（uideliver.go）。orb 暂停 / 恢复途中先唤醒、等它回来。
// key 是这次作答的幂等键（可为空）：客户端没等到回执时用同一个键重发，途中的并入同一次，已受理的照样返回 nil，不再下发；
// 被别的作答答掉返回 ErrUIResolved。
func (s *Service) UIResponseKeyed(ctx context.Context, threadID, key string, frame json.RawMessage) (wait func(context.Context) error, err error) {
	return s.uiResponse(ctx, threadID, key, frame, "", false)
}

func (s *Service) uiResponse(ctx context.Context, threadID, key string, frame json.RawMessage, heldID string, replay bool) (wait func(context.Context) error, err error) {
	if key != "" && !keyPattern.MatchString(key) {
		return nil, errf("invalid", "key must be 8-64 characters of [A-Za-z0-9_-]")
	}
	typ, id, ok := RouteSideChannel(frame)
	if !ok {
		return nil, errf(RouteInvalidFrame, "frame must be a side-channel response (extension_ui_response, host_tool_result, host_tool_update, host_uri_result) with an id")
	}
	t, err := s.get(ctx, threadID)
	if err != nil {
		return nil, err
	}
	if t.kind != KindWork && typ != "extension_ui_response" {
		// 宿主工具的结果只由控制面写回；客户端不能冒充
		return nil, errf(CodeCoordinatorRestricted, typ+" is not accepted in coordinator conversations")
	}
	t.mu.Lock()
	isUI := typ == "extension_ui_response"
	if h := s.heldAnswers.Load(); h != nil && isUI && heldID == "" {
		if receipt := h.pending(threadID, id); receipt != nil {
			t.mu.Unlock()
			// WS 读循环只登记；等待和重新竞争在调用方的送达协程中进行。
			return func(ctx context.Context) error {
				if err := receipt.wait(ctx); err != nil {
					return err
				}
				next, err := s.UIResponseKeyed(ctx, threadID, key, frame)
				if err != nil {
					return err
				}
				return next(ctx)
			}, nil
		}
	}
	if d := t.answering[id]; isUI && d != nil {
		mine := d.same(key, frame)
		t.mu.Unlock()
		return func(ctx context.Context) error {
			if err := d.wait(ctx); err != nil || mine {
				return err
			}
			return ErrUIResolved
		}, nil
	}
	if isUI && key != "" && slices.Contains(t.voided, UIAnswer{RequestID: id, Key: key}) { // 客户端核对时说过没收到：迟到的原件不再受理
		t.mu.Unlock()
		return nil, errAnswerUndelivered()
	}
	if isUI && !t.live.HasUI(id) {
		if _, answered := t.answered.by(id); answered || t.orbID == "" || !s.awaitingReplay(t) {
			err := t.goneAnswerLocked(id, key)
			t.mu.Unlock()
			return noWait, err
		}
	}
	if req, ok := t.hostUI[id]; isUI && ok {
		if approvesLate(req, frame, s.now()) {
			// 过了批准截止：照样交给协调层去作废、告知对话，但不当作受理
			t.answered.end(id)
			s.answerHostUILocked(ctx, t, id, frame)
			t.mu.Unlock()
			return nil, ErrUIExpired
		}
		s.recordAnswerLocked(t, id, key)
		// 控制面发起的请求（M19 确认卡）：应答交给协调层，不写 agent 流，也不需要 orb
		s.answerHostUILocked(ctx, t, id, frame)
		t.mu.Unlock()
		return noWait, nil
	}
	orbID := t.orbID
	if orbID == "" {
		t.mu.Unlock()
		return nil, s.noOrbErr(ctx, t.id)
	}
	orbState := s.orbState(orbID)
	live := t.agent != nil && !orbSuspended(orbState)
	wait = noWait
	switch {
	case isUI:
		d := s.holdAnswerLocked(t, id, key, frame, heldID, replay)
		if live && !d.sent && t.answering[id] == d && t.live.HasUI(id) && !t.agent.closed() {
			s.settleAnswerLocked(t, d, errf("agent_busy", "agent stream busy"))
		}
		wait = d.wait
	case live:
		if !t.agent.send(append([]byte(nil), frame...)) {
			t.mu.Unlock()
			return nil, errf("agent_busy", "agent stream busy")
		}
	case len(t.queue) >= queueLimit:
		t.mu.Unlock()
		return nil, errf("queue_full", "thread command queue is full")
	default:
		t.queue = append(t.queue, append([]byte(nil), frame...))
	}
	needWake := !live && (!t.agentReady() || orbState != orbStateReady)
	s.clearUnreadLocked(ctx, t)
	s.recompute(ctx, t)
	s.observer().Seen(t.id)
	t.mu.Unlock()
	s.touchUser(orbID)
	if needWake {
		s.wake(threadID, orbID)
	}
	return wait, nil
}

// WakeForDelivery 补上主线投递因变体未知而没走到 Deliver 的唤醒。只唤醒，不排消息、不中止进程，
// 调用方仍须核对实际变体。agent.start 幂等，已有监督器时只补开流、报回它的变体。
func (s *Service) WakeForDelivery(ctx context.Context, threadID string) {
	t, err := s.get(ctx, threadID)
	if err != nil || !t.main {
		return
	}
	if err := s.ensureCoordOrb(ctx, t); err != nil {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.starting || t.stopping || t.deleting || t.variantKnown && t.agent != nil {
		return
	}
	now := time.Now()
	if now.Before(t.deliveryWakeAfter) {
		return
	}
	// 变体刚报回来、首条流还在路上，或监督器正退避重启：先给它一个正常的启动核对周期。
	// 流断过、环境已暂停、启动失败或被主人停止后又有新消息的，立即唤醒。
	wait := t.deliveryWakeAfter.IsZero() && !t.failed && !t.startStopped && s.orbState(t.orbID) == orbStateReady &&
		(t.variantKnown && !t.streamSeen || t.agentStatus == apigen.AgentStatusExited && t.unsynced)
	t.deliveryWakeAfter = now.Add(s.startCheck)
	if !wait {
		s.wake(t.id, t.orbID)
	}
}

// KeepWarm 让线程的 agent 处于能立即应答的状态（全局助手主线常驻用；orb 就绪后由 handleOrbEvent 启动的线程才适用）：
// orb 没在运行就唤醒（含停机的），orb 就绪而 agent 没有进程（从没起过、或被有意停掉）就启动，可以反复调用。下列情况
// 什么也不做：agent 正在启动或已上报 ready
// （流可能还在路上）；崩溃后 orbd 正在重启它；刚建、还没启动过 agent 的线程（provisioning，由创建路径与 orb 就绪事件负责启动）。
// 不计为用户交互。与 Focus 一样，失败（orb failed、agent 没能启动、重启耗尽）不自动重试，只由显式重试恢复，免得每轮
// 检查都重新拉起一个起不来的进程。
func (s *Service) KeepWarm(ctx context.Context, threadID string) error {
	t, err := s.get(ctx, threadID)
	if err != nil {
		return err
	}
	if t.kind != KindWork {
		if err := s.ensureCoordOrb(ctx, t); err != nil {
			return err
		}
	}
	t.mu.Lock()
	orbID := t.orbID
	wakeOrb, start := false, false
	if orbID != "" && !t.failed && !t.starting && !t.stopping && !t.startIdleLocked() {
		switch st := s.orbState(orbID); {
		case st == orbStateFailed:
		case st != orbStateReady:
			// 只唤醒 orb：就绪事件按 handleOrbEvent 的规则启动主线、刚建的线程。这里若走 wake，orb 恰好在其间就绪时
			// 会和就绪事件各发一次 agent.start
			wakeOrb = true
		default:
			// 没就绪过就被有意停掉的（RefreshAgent 换变体、配置）线程仍是 provisioning，但创建路径与就绪事件都已走完，要在这里启动
			start = (t.agentStatus == apigen.AgentStatusNone && t.state != StateProvisioning) ||
				(t.agentStatus == apigen.AgentStatusExited && !t.unsynced && !t.live.restartExhausted)
		}
	}
	t.mu.Unlock()
	switch {
	case wakeOrb:
		s.go_(func(ctx context.Context) {
			if err := s.orbs.Wake(ctx, orbID); err != nil {
				slog.Debug("threads: 常驻检查唤醒 orb 失败", "thread", threadID, "orb", orbID, "err", err)
			}
		})
	case start:
		// 同步记为 starting：下一轮检查不会在 agent.start 发出前再启动一次
		s.scheduleStart(threadID)
	}
	return nil
}

// AgentVariant 返回线程在跑的 agent 的启动变体（M26，见 AgentProfile.Variant）：known 为真表示 orbd 对当前这次 agent.start
// 的应答已到、没有在启动或停止中、agent 流已接上；此时 variant 是该进程实际使用的变体（空 = 没有变体）。
// 线程不存在时 known 为假。
func (s *Service) AgentVariant(ctx context.Context, id string) (variant string, known bool) {
	t, err := s.get(ctx, id)
	if err != nil {
		return "", false
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	return t.variant, t.variantKnown && !t.starting && !t.stopping && t.agent != nil
}

// AgentCold 报告线程的 agent 是否已经停了且没有待下发的命令（M26）：没有进程、不在启动或停止中、队列与在途命令都为空，
// 且 agent 状态为 none，或为 exited 且已同步（与 KeepWarm 的 cold 判定读同一组字段）。为真时下一条投递必然启动新的一代
// agent，并以届时的 AgentProfile 启动。线程不存在时为假。
func (s *Service) AgentCold(ctx context.Context, id string) bool {
	t, err := s.get(ctx, id)
	if err != nil {
		return false
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.starting || t.stopping || t.agent != nil || len(t.queue) > 0 || len(t.pending) > 0 || len(t.msgOrder) > 0 {
		return false
	}
	return t.agentStatus == apigen.AgentStatusNone || (t.agentStatus == apigen.AgentStatusExited && !t.unsynced)
}

// Focus 记录连接当前查看的线程（空串 = 无）：清未读、记用户交互、按配置唤醒。失败（orb failed、agent 没能启动）
// 不因 focus 自动重试，只由显式重试（`POST threads/{id}/wake`，即横幅的「重试」）恢复。
// 停机（stopping / stopped）的 orb 也不因 focus 唤醒：冷启动代价高，打开线程页只读浏览文件（offline fs）即可；
// 发消息、作答、`POST threads/{id}/wake` 照常唤醒。
func (s *Service) Focus(ctx context.Context, connID, threadID string) {
	s.Presence.Focus(connID, threadID)
	if threadID == "" {
		return
	}
	t, err := s.get(ctx, threadID)
	if err != nil {
		return
	}
	t.mu.Lock()
	orbID := t.orbID
	s.clearUnreadLocked(ctx, t)
	// 与命令准入相同的判定：冻结中的 orb 上 agent 流仍在、agentReady 仍为真，但进程已暂停
	needWake := false
	if orbID != "" && !t.failed {
		st := s.orbState(orbID)
		needWake = st != orbStateFailed && !orbStopped(st) && (!t.agentReady() || st != orbStateReady) && !t.startIdleLocked()
	}
	s.observer().Seen(t.id)
	t.mu.Unlock()
	s.touchUser(orbID)
	if s.wakeOnFocus() && needWake {
		s.wake(threadID, orbID)
	}
}

func (s *Service) clearUnreadLocked(ctx context.Context, t *thread) {
	if !t.unread {
		return
	}
	t.unread = false
	if err := s.st.Q.SetThreadUnread(ctx, db.SetThreadUnreadParams{Unread: false, ID: t.id}); err == nil {
		s.publish(ctx, t.id)
	}
}

// RenameSession 在用户改名后通知 agent（set_session_name）。
func (s *Service) renameSession(t *thread, name string) {
	frame, _ := json.Marshal(map[string]string{"type": "set_session_name", "name": name})
	t.mu.Lock()
	if t.orbID != "" {
		_ = s.enqueueLocked(t, frame, &pendingCmd{cmdType: "set_session_name"})
	}
	t.mu.Unlock()
}

// isMainFile 报告条目文件是否为主会话文件（而非子 agent 转录）。
func isMainFile(file string) bool { return !IsSubagentFile(file) && strings.HasSuffix(file, ".jsonl") }
