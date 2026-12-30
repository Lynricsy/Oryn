package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Lynricsy/Oryn/internal/omprpc"
)

// 帧与命令的形状取自 oryn-core `packages/coding-agent/src/modes/rpc/`：
// rpc-types.ts（RpcCommand / RpcResponse / RpcReadyFrame / RpcPromptResultFrame /
// RpcSessionSettledFrame / RpcExtensionUIRequest）、rpc-mode.ts（ready 帧、success/error 应答、
// "Unknown command: X"）、rpc-session-events.ts（messageId 与 delta 投影），
// 以及 packages/agent/src/types.ts 的 AgentEvent、packages/ai/src/types.ts 的消息结构。

const fakeVersion = "omp/0.0.0-fakeomp"

type options struct {
	mode       string
	cwd        string
	sessionDir string
	script     string
	delay      time.Duration
	// startupDialog 非空时模拟一个 session_start 等待对话框的扩展（FAKEOMP_STARTUP_DIALOG=<标题>）：
	// ready 之前先发一条 extension_ui_request(select)，等到应答才发 ready（与 omp 一样，启动期间只即时处理
	// 侧通道应答与 set_ask_dialog，其余命令排到启动完成之后）。
	startupDialog string
	// 模拟会话初始化时找不到指定模型，发生在首条提示词送达之前。
	missingModel string
	// systemPrompt 是 --system-prompt（协调档）；首行 `#dump <路径>` 时把参数与环境写到该路径（须在 HOME 内）。
	systemPrompt string
	// args 是原始命令行参数（转储与 `probe args` 用）。
	args []string
	// legacyCore 模拟升级前的 Core（FAKEOMP_LEGACY_CORE=1）：不认识 oryn_select_model / oryn_mark_session_start，
	// 两条命令走 handle 的 default 分支（"Unknown command: <type>"）；也不报回合标识，中止命令不核对 orynTurn。
	legacyCore bool
	// modelUsage（FAKEOMP_MODEL_USAGE=1）：默认回合结束前追加一条分支外的 model_usage{purpose:"title"}（M10 统计测试用）。
	modelUsage bool
	// userFrames（FAKEOMP_USER_FRAMES=1）：开始执行一条消息时像真实 Core 那样发出它的 message_start / message_end；控制面靠它
	// 认出消息已进入会话（被停下的回合没有别的信号）。
	userFrames bool
	// forkFrom（FAKEOMP_FORK=1）：实现 fork_from（copyBranchToNewSession 同形）；默认关，fork_from 走 Unknown command。
	forkFrom bool
	// forkResult（FAKEOMP_FORK_RESULT）：RPC fork 的结果。空 = 照常 fork；busy = 以 session_busy 失败；cancelled = 成功应答但
	// cancelled:true。后两种都不切换会话（同 omp）。
	forkResult string
	// threadID 是本 agent 所在的线程（环境变量 ORYN_THREAD_ID）：提示词里 `as <线程 id> …` 的剧本行只在它相等时执行（M46）。
	threadID string
}

func parseOptions(args []string, getenv func(string) string, stderr io.Writer) (options, bool, error) {
	var o options
	fs := flag.NewFlagSet("fakeomp", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.StringVar(&o.mode, "mode", "rpc-ui", "rpc | rpc-ui")
	fs.StringVar(&o.cwd, "cwd", "", "工作目录")
	fs.StringVar(&o.sessionDir, "session-dir", "", "会话目录")
	fs.StringVar(&o.script, "script", getenv("FAKEOMP_SCRIPT"), "替换默认 prompt 帧序列的脚本文件")
	o.startupDialog = getenv("FAKEOMP_STARTUP_DIALOG")
	o.missingModel = getenv("FAKEOMP_MISSING_MODEL")
	o.legacyCore = getenv("FAKEOMP_LEGACY_CORE") == "1"
	o.modelUsage = getenv("FAKEOMP_MODEL_USAGE") == "1"
	o.userFrames = getenv("FAKEOMP_USER_FRAMES") == "1"
	o.forkFrom = getenv("FAKEOMP_FORK") == "1"
	o.forkResult = getenv("FAKEOMP_FORK_RESULT")
	o.threadID = getenv("ORYN_THREAD_ID")
	delay := 20 * time.Millisecond
	if v := getenv("FAKEOMP_DELAY_MS"); v != "" {
		ms, err := strconv.Atoi(v)
		if err != nil {
			return o, false, fmt.Errorf("FAKEOMP_DELAY_MS: %w", err)
		}
		delay = time.Duration(ms) * time.Millisecond
	}
	fs.DurationVar(&o.delay, "delay", delay, "流式帧间隔")
	// omp 的扩展参数（orbd 以 `-e <path>` 加载 Oryn 扩展）：接受并忽略。
	var extensions multiFlag
	fs.Var(&extensions, "e", "扩展文件（忽略，可重复）")
	fs.Var(&extensions, "extension", "扩展文件（忽略，可重复）")
	// omp 的设置覆盖层（M8：桌面启用时 orbd 以 `--config <desktop.yml>` 注入；M9 协调档的 overlay.yml）：接受并忽略。
	var configs multiFlag
	fs.Var(&configs, "config", "设置覆盖层文件（忽略，可重复）")
	// M9 协调档的开关与 M19 工具执行器的 --no-session：接受并忽略（参数本身经转储与 `probe args` 供测试断言）。
	for _, name := range []string{"no-tools", "allow-mcp", "no-skills", "no-extensions", "no-rules", "no-context-files", "no-lsp", "no-session"} {
		fs.Bool(name, false, "忽略")
	}
	// M13 协调档的内置工具白名单（`--tools read,write`）与全局助手的技能白名单（`--skills oryn`）：接受并忽略。
	fs.String("tools", "", "内置工具白名单（忽略）")
	fs.String("skills", "", "技能白名单（忽略）")
	fs.StringVar(&o.systemPrompt, "system-prompt", "", "系统提示词（首行 #dump <路径> 时写出参数与环境）")
	fs.String("append-system-prompt", "", "追加到系统提示词末尾的文本或文件路径（忽略）")
	o.args = append([]string(nil), args...)
	version := fs.Bool("version", false, "打印版本")
	if err := fs.Parse(args); err != nil {
		return o, false, err
	}
	if *version {
		return o, true, nil
	}
	if o.mode != "rpc" && o.mode != "rpc-ui" {
		return o, false, fmt.Errorf("fakeomp: unsupported --mode %q", o.mode)
	}
	if o.cwd == "" {
		wd, err := os.Getwd()
		if err != nil {
			return o, false, err
		}
		o.cwd = wd
	}
	return o, false, nil
}

// multiFlag 收集可重复的字符串参数。
type multiFlag []string

func (m *multiFlag) String() string     { return strings.Join(*m, ",") }
func (m *multiFlag) Set(v string) error { *m = append(*m, v); return nil }

func run(ctx context.Context, args []string, stdin io.Reader, stdout, stderr io.Writer, getenv func(string) string) int {
	// 协调宿主用离线 grep 预热。用普通文本模拟解压结果，供宿主校验和迁移测试使用。
	if len(args) == 3 && args[0] == "grep" && getenv("PI_NATIVES_DIR") != "" {
		dir := filepath.Join(getenv("PI_NATIVES_DIR"), "fake", "embedded")
		if err := os.MkdirAll(dir, 0o700); err != nil {
			fmt.Fprintln(stderr, err)
			return 1
		}
		if err := os.WriteFile(filepath.Join(dir, "marker.node"), []byte(fakeVersion), 0o600); err != nil {
			fmt.Fprintln(stderr, err)
			return 1
		}
		return 0
	}
	if len(args) == 2 && args[0] == "auth-gateway" && args[1] == "stdio" {
		return authGateway(ctx, stdin, stdout, stderr, getenv)
	}
	opts, showVersion, err := parseOptions(args, getenv, stderr)
	if err != nil {
		fmt.Fprintln(stderr, err)
		return 2
	}
	if showVersion {
		fmt.Fprintln(stdout, fakeVersion)
		return 0
	}
	var script []string
	if opts.script != "" {
		var err error
		if script, err = readScript(opts.script); err != nil {
			fmt.Fprintln(stderr, "fakeomp: read script:", err)
			return 2
		}
	}
	dumpInvocation(opts, getenv, stderr)
	s := &server{
		opts:           opts,
		script:         script,
		out:            stdout,
		protocol:       1,
		sessionDir:     opts.sessionDir,
		messageUpdates: "full",
		subLevel:       "off",
		uiWait:         map[string]chan json.RawMessage{},
		hostWait:       map[string]chan json.RawMessage{},
		hostCalls:      map[string]hostInflight{},
		prompts:        make(chan promptReq, 100),
		terms:          newTerminals(),
		tools:          toolExec{inflight: map[string]context.CancelFunc{}},
	}
	return s.serve(ctx, stdin, stderr)
}

type promptReq struct {
	id      string
	message string
	images  []json.RawMessage
	resume  bool
	// lane 是排在哪一队（"steering" / "followUp"）：get_queue 列得出来，queue_remove 撤得掉。
	lane string
}

type server struct {
	opts   options
	script []string

	outMu    sync.Mutex
	out      io.Writer
	protocol int
	chunkSeq int

	mu             sync.Mutex
	sessionDir     string
	sess           *sessionFile
	provider       string
	modelID        string
	thinking       string
	events         map[string]bool // nil = 全部
	messageUpdates string
	askDialog      bool
	subLevel       string
	msgSeq         int
	uiSeq          int
	uiWait         map[string]chan json.RawMessage
	streaming      bool
	pending        int // 已接受但尚未结束的 prompt 数（含进行中的一个）
	messageCount   int
	cancelTurn     context.CancelFunc
	turnKey        int64 // 当前回合 user 输入的时间戳（oryn_stop_turn 据此核对回合）
	// turnID 是当前回合的标识（oryn_turn 帧、get_state.orynTurn，空 = 没有），中止命令的 orynTurn 与它不一致就拒绝。
	turnID  string
	turnSeq int
	// 宿主工具（M9）：set_host_tools 注册的工具；hostWait 是等待 host_tool_result 的调用（按 host_tool_call 的 id）；
	// hostCalls 是这些调用对应的工具调用（M19：host_tool_update 转成该调用的 tool_execution_update）。
	hostDescs []hostTool
	hostSeq   int
	hostWait  map[string]chan json.RawMessage
	hostCalls map[string]hostInflight

	prompts chan promptReq
	queue   []promptReq // prompts 里还没开始的消息，由 mu 保护
	terms   *terminals
	// tools 是在途的 oryn_tool_call（M19，见 toolexec.go）。
	tools toolExec

	// 命令幂等键（同 Core oryn-command-dedupe.ts）：keyResp 是键 → 已发出的应答，keyByID 是命令 id → 键，
	// keyWait 是键 → 等同一份应答的后续命令 id。由 keyMu 保护（emit 可能在持有 mu 时调用，不能共用）。
	keyMu   sync.Mutex
	keyResp map[string][]byte
	keyByID map[string]string
	keyWait map[string][]string
}

func (s *server) dropQueuedLocked(id string) bool {
	i := slices.IndexFunc(s.queue, func(p promptReq) bool { return p.id == id })
	if i < 0 {
		return false
	}
	s.queue = slices.Delete(s.queue, i, i+1)
	return true
}

func (s *server) takeQueued(id string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.dropQueuedLocked(id)
}

func (s *server) serve(ctx context.Context, stdin io.Reader, stderr io.Writer) int {
	ready := func() {
		s.emit(map[string]any{
			"type":                      "ready",
			"protocolVersion":           1,
			"supportedProtocolVersions": []int{1, 2},
			"maxFrameBytes":             omprpc.MaxFrameBytes,
			"maxReassembledFrameBytes":  omprpc.MaxReassembledBytes,
		})
	}
	startup := s.opts.startupDialog != ""
	if !startup {
		ready()
	}

	turnCtx, cancelAll := context.WithCancel(ctx)
	defer cancelAll()
	workerDone := make(chan struct{})
	go func() {
		defer close(workerDone)
		for p := range s.prompts {
			if !p.resume && !s.takeQueued(p.id) {
				continue // 已被 queue_remove 撤回
			}
			s.runTurn(turnCtx, p)
		}
	}()

	// 唯一的读循环在 ready 之前就开始读（与 omp 相同）；处理协程按序处理，启动期间把普通命令排到启动完成之后。
	lines := make(chan []byte, 64)
	readDone := make(chan error, 1)
	go func() {
		defer close(lines)
		r := omprpc.NewReader(stdin, 256<<20)
		for {
			line, err := r.ReadLine()
			if err != nil {
				if errors.Is(err, omprpc.ErrLineTooLong) {
					s.emit(response{Type: "response", Command: "parse", Error: "Failed to parse command: line too long"})
					continue
				}
				readDone <- err
				return
			}
			lines <- line
		}
	}()
	started := make(chan struct{})
	handlerDone := make(chan struct{})
	go func() {
		defer close(handlerDone)
		starting := startup
		startedCh := started
		var deferred [][]byte
		for {
			select {
			case line, ok := <-lines:
				if !ok {
					return
				}
				if starting {
					var h struct {
						Type string `json:"type"`
					}
					_ = json.Unmarshal(line, &h)
					if h.Type == "extension_ui_response" || h.Type == "set_ask_dialog" {
						s.handle(line)
					} else {
						deferred = append(deferred, line)
					}
					continue
				}
				s.handle(line)
			case <-startedCh:
				starting, startedCh = false, nil
				for _, l := range deferred {
					s.handle(l)
				}
				deferred = nil
			}
		}
	}()
	if !startup {
		close(started)
	} else {
		answer, err := s.startupAsk(ctx, readDone)
		if err != nil {
			fmt.Fprintln(stderr, "fakeomp: startup dialog:", err)
			s.emit(response{Type: "response", Command: "startup", Error: err.Error()})
			return 1
		}
		ready()
		s.emit(map[string]any{"type": "notice", "level": "info", "message": "fakeomp startup dialog answered: " + answer})
		close(started)
	}
	select {
	case err := <-readDone:
		if !errors.Is(err, io.EOF) && !errors.Is(err, io.ErrUnexpectedEOF) {
			fmt.Fprintln(stderr, "fakeomp: read stdin:", err)
		}
		// stdin 关闭：处理完已读入的命令，放弃进行中的回合并退出（omp 同样在 stdin EOF 时收尾退出）。
		<-handlerDone
		cancelAll()
		close(s.prompts)
		<-workerDone
		return 0
	case <-ctx.Done():
		cancelAll()
		return 143
	}
}

// startupAsk 模拟扩展在 session_start 里等待一个 select 对话框：ready 之前发出请求，等到应答或 stdin 结束。
func (s *server) startupAsk(ctx context.Context, readDone <-chan error) (string, error) {
	const id = "startup-dialog"
	ch := make(chan json.RawMessage, 1)
	s.mu.Lock()
	s.uiWait[id] = ch
	s.mu.Unlock()
	s.emit(map[string]any{
		"type": "extension_ui_request", "id": id, "method": "select",
		"title": s.opts.startupDialog, "options": []string{"continue", "abort"},
	})
	select {
	case raw := <-ch:
		var r struct {
			Value *string `json:"value"`
		}
		_ = json.Unmarshal(raw, &r)
		if r.Value == nil {
			return "(cancelled)", nil
		}
		return *r.Value, nil
	case err := <-readDone:
		return "", fmt.Errorf("stdin closed before the startup dialog was answered: %v", err)
	case <-ctx.Done():
		return "", ctx.Err()
	}
}

// response 对应 rpc-mode.ts 的 success()/error()：未设置的 id 被省略。
type response struct {
	ID      string `json:"id,omitempty"`
	Type    string `json:"type"`
	Command string `json:"command"`
	Success bool   `json:"success"`
	Data    any    `json:"data,omitempty"`
	Error   string `json:"error,omitempty"`
	Code    string `json:"code,omitempty"`
}

func (s *server) ok(id, command string, data any) {
	s.emit(response{ID: id, Type: "response", Command: command, Success: true, Data: data})
}

func (s *server) fail(id, command, msg string) {
	s.emit(response{ID: id, Type: "response", Command: command, Success: false, Error: msg})
}

func (s *server) failCode(id, command, code, msg string) {
	s.emit(response{ID: id, Type: "response", Command: command, Success: false, Error: msg, Code: code})
}

// emit 写出一个帧；协议 v2 下超过物理行上限的帧按 rpc_chunk 分块连续写出。
// 带幂等键的命令的应答记下来，并给等同一份应答的后续命令各发一份换过 id 的副本。
func (s *server) emit(frame any) {
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	if err := enc.Encode(frame); err != nil {
		panic(fmt.Sprintf("fakeomp: encode frame: %v", err))
	}
	line := buf.Bytes()
	var copies [][]byte
	if r, ok := frame.(response); ok && r.ID != "" {
		copies = s.keyedResponse(r.ID, line[:len(line)-1])
	}
	s.outMu.Lock()
	defer s.outMu.Unlock()
	s.writeLocked(line)
	for _, c := range copies {
		s.writeLocked(append(c, '\n'))
	}
}

// writeLocked 写出一行（含换行），调用方持有 outMu。
func (s *server) writeLocked(line []byte) {
	if len(line) > omprpc.MaxFrameBytes && s.protocol == 2 {
		s.chunkSeq++
		chunks, err := omprpc.EncodeChunks(line[:len(line)-1], fmt.Sprintf("rpc-%d", s.chunkSeq))
		if err == nil {
			for _, c := range chunks {
				_, _ = s.out.Write(append(c, '\n'))
			}
			return
		}
	}
	_, _ = s.out.Write(line)
}

// keyedResponse 在 id 是带幂等键的命令时记下应答，返回给等同一份应答的命令各一份换过 id 的副本。
func (s *server) keyedResponse(id string, resp []byte) [][]byte {
	s.keyMu.Lock()
	defer s.keyMu.Unlock()
	key, ok := s.keyByID[id]
	if !ok {
		return nil
	}
	delete(s.keyByID, id)
	s.keyResp[key] = append([]byte(nil), resp...)
	var copies [][]byte
	for _, w := range s.keyWait[key] {
		if c, err := omprpc.SetID(resp, w); err == nil {
			copies = append(copies, c)
		}
	}
	delete(s.keyWait, key)
	return copies
}

// dedupeKeyed 处理命令上的 orynKey：键已有应答时发出换过 id 的副本、键在途时排队等同一份应答，都返回 true（不再执行）；
// 否则登记 id → 键并返回 false。没有键（或不是非空字符串）时返回 false。
func (s *server) dedupeKeyed(id string, line []byte) bool {
	var k struct {
		OrynKey any `json:"orynKey"`
	}
	_ = json.Unmarshal(line, &k)
	key, _ := k.OrynKey.(string)
	if key == "" || id == "" {
		return false
	}
	s.keyMu.Lock()
	if s.keyResp == nil {
		s.keyResp, s.keyByID, s.keyWait = map[string][]byte{}, map[string]string{}, map[string][]string{}
	}
	if resp, ok := s.keyResp[key]; ok {
		s.keyMu.Unlock()
		if c, err := omprpc.SetID(resp, id); err == nil {
			s.outMu.Lock()
			s.writeLocked(append(c, '\n'))
			s.outMu.Unlock()
		}
		return true
	}
	defer s.keyMu.Unlock()
	for _, k := range s.keyByID {
		if k == key {
			s.keyWait[key] = append(s.keyWait[key], id)
			return true
		}
	}
	s.keyByID[id] = key
	return false
}

// sessionEventTypes 是受 set_event_filter 约束的会话事件。
var sessionEventTypes = map[string]bool{
	"agent_start": true, "agent_end": true, "turn_start": true, "turn_end": true,
	"message_start": true, "message_update": true, "message_end": true,
	"tool_execution_start": true, "tool_execution_update": true, "tool_execution_end": true, "tool_stream_update": true,
}

// refuseStopLocked 核对中止命令的 orynTurn（oryn-core 的 oryn-turn.ts）：不是当前回合时答复拒绝并返回真。调用方持有 mu。
func (s *server) refuseStopLocked(id, typ string, line []byte) bool {
	var c struct {
		Turn *string `json:"orynTurn"`
	}
	_ = json.Unmarshal(line, &c)
	switch {
	case s.opts.legacyCore || c.Turn == nil || *c.Turn == s.turnID:
		return false
	case s.turnID == "":
		s.failCode(id, typ, "turn_ended", "The turn to stop has already ended; nothing was stopped.")
	default:
		s.failCode(id, typ, "turn_changed", "Another turn is running now; nothing was stopped.")
	}
	return true
}

func turnOrNil(id string) any {
	if id == "" {
		return nil
	}
	return id
}

func (s *server) emitEvent(frame map[string]any) {
	t, _ := frame["type"].(string)
	s.mu.Lock()
	filtered := sessionEventTypes[t] && s.events != nil && !s.events[t]
	s.mu.Unlock()
	if !filtered {
		s.emit(frame)
	}
}

func (s *server) handle(line []byte) {
	env, err := omprpc.ParseEnvelope(line)
	if err != nil {
		s.emit(response{Type: "response", Command: "parse", Error: "Failed to parse command: " + err.Error()})
		return
	}
	id := env.ID
	if s.dedupeKeyed(id, line) {
		return
	}
	switch env.Type {
	case "negotiate_protocol":
		var c struct {
			ProtocolVersion int `json:"protocolVersion"`
		}
		_ = json.Unmarshal(line, &c)
		if c.ProtocolVersion != 2 {
			s.fail(id, env.Type, fmt.Sprintf("Unsupported RPC protocol version: %d", c.ProtocolVersion))
			return
		}
		s.ok(id, env.Type, map[string]int{"protocolVersion": 2})
		s.outMu.Lock()
		s.protocol = 2
		s.outMu.Unlock()

	case "open_session":
		var c struct {
			SessionDir    string `json:"sessionDir"`
			Provider      string `json:"provider"`
			ModelID       string `json:"modelId"`
			ThinkingLevel string `json:"thinkingLevel"`
		}
		if err := json.Unmarshal(line, &c); err != nil || c.SessionDir == "" {
			s.fail(id, env.Type, "open_session requires sessionDir")
			return
		}
		if c.ModelID != "" && c.ModelID == s.opts.missingModel {
			s.fail(id, env.Type, "Model not found: "+c.Provider+"/"+c.ModelID)
			return
		}
		s.mu.Lock()
		if s.streaming {
			s.mu.Unlock()
			s.fail(id, env.Type, "Cannot open a session while the agent is streaming")
			return
		}
		sess, resumed, err := openSessionDir(c.SessionDir, s.opts.cwd, time.Now())
		if err == nil {
			s.sessionDir, s.sess = c.SessionDir, sess
			if c.Provider != "" {
				s.provider, s.modelID = c.Provider, c.ModelID
			} else if resumed && sess.lastProvider != "" && sess.lastModelID != "" {
				s.provider, s.modelID = sess.lastProvider, sess.lastModelID
			}
			if c.ThinkingLevel != "" {
				s.thinking = c.ThinkingLevel
			} else if resumed && sess.lastThinking != "" {
				s.thinking = sess.lastThinking
			}
		}
		s.mu.Unlock()
		if err != nil {
			s.fail(id, env.Type, err.Error())
			return
		}
		s.ok(id, env.Type, map[string]any{"cancelled": false, "resumed": resumed, "sessionId": sess.id, "sessionFile": sess.path})

	case "set_event_filter":
		var c struct {
			Events         *[]string `json:"events"`
			MessageUpdates string    `json:"messageUpdates"`
		}
		_ = json.Unmarshal(line, &c)
		if c.MessageUpdates == "" {
			c.MessageUpdates = "full"
		}
		if c.MessageUpdates != "full" && c.MessageUpdates != "delta" {
			s.fail(id, env.Type, `messageUpdates must be "full" or "delta"`)
			return
		}
		s.mu.Lock()
		s.messageUpdates = c.MessageUpdates
		var events any
		if c.Events == nil {
			s.events = nil
		} else {
			s.events = map[string]bool{}
			for _, e := range *c.Events {
				s.events[e] = true
			}
			events = *c.Events
		}
		s.mu.Unlock()
		s.ok(id, env.Type, map[string]any{"events": events, "messageUpdates": c.MessageUpdates})

	case "set_ask_dialog":
		var c struct {
			Enabled bool `json:"enabled"`
		}
		_ = json.Unmarshal(line, &c)
		s.mu.Lock()
		s.askDialog = c.Enabled
		s.mu.Unlock()
		s.ok(id, env.Type, map[string]bool{"enabled": c.Enabled})

	case "set_subagent_subscription":
		var c struct {
			Level string `json:"level"`
		}
		_ = json.Unmarshal(line, &c)
		if c.Level != "off" && c.Level != "progress" && c.Level != "events" {
			s.fail(id, env.Type, `level must be "off", "progress" or "events"`)
			return
		}
		s.mu.Lock()
		s.subLevel = c.Level
		s.mu.Unlock()
		s.ok(id, env.Type, map[string]string{"level": c.Level})

	case "clear_context":
		// M19 主线每段开头发送：真 omp 在会话文件追加 reset_boundary；这里只确认（转录不变）
		s.ok(id, env.Type, nil)

	case "set_thinking_level":
		var c struct {
			Level string `json:"level"`
		}
		_ = json.Unmarshal(line, &c)
		s.mu.Lock()
		s.thinking = c.Level
		if s.sess != nil && c.Level != "" {
			_, _ = s.sess.appendEntry("thinking_level_change", map[string]any{"thinkingLevel": c.Level}, time.Now())
		}
		s.mu.Unlock()
		s.ok(id, env.Type, map[string]string{"thinkingLevel": c.Level, "thinkingConfigured": c.Level})
	case "set_setting":
		// 控制面只在初始化帧里用它按进程覆盖 advisor.enabled；fakeomp 没有顾问，只按 Core 的形状应答，别的设置照样报错。
		var c struct {
			Path  string `json:"path"`
			Value any    `json:"value"`
		}
		_ = json.Unmarshal(line, &c)
		if c.Path != "advisor.enabled" {
			s.fail(id, env.Type, "Unknown setting path: "+c.Path)
			return
		}
		s.ok(id, env.Type, map[string]any{"path": c.Path, "value": c.Value, "savedValue": c.Value, "advisorEnabled": c.Value, "advisorActive": false})
	case "get_state":
		// 取值与写出在同一把锁里（锁序 mu → outMu）：omp 的应答不会晚于它之后的帧。否则回合结束前取的 isStreaming:true
		// 可能落在 session_settled 之后，控制面会当成又有一个来历不明的回合在跑。
		s.mu.Lock()
		s.ok(id, env.Type, s.stateLocked())
		s.mu.Unlock()

	case "prompt", "follow_up", "steer":
		// steer 没有回合中途的注入点：与 follow_up 一样排成下一回合（应答先于回合帧，结尾的 prompt_result 带 steer 的 id，
		// 控制面按 id 找不到回合，忽略它）
		var c struct {
			Message           string            `json:"message"`
			Images            []json.RawMessage `json:"images"`
			StreamingBehavior string            `json:"streamingBehavior"`
		}
		_ = json.Unmarshal(line, &c)
		if err := s.ensureSession(); err != nil {
			s.fail(id, env.Type, err.Error())
			return
		}
		s.mu.Lock()
		if env.Type == "prompt" && s.pending > 0 && c.StreamingBehavior == "" {
			s.mu.Unlock()
			s.fail(id, env.Type, "Agent is already processing. Specify streamingBehavior ('steer' or 'followUp') to queue the message.")
			return
		}
		if s.pending >= cap(s.prompts) {
			s.mu.Unlock()
			s.fail(id, env.Type, "fakeomp: prompt queue full")
			return
		}
		s.pending++
		req := promptReq{id: id, message: c.Message, images: c.Images, lane: "followUp"}
		if env.Type == "steer" || c.StreamingBehavior == "steer" {
			req.lane = "steering"
		}
		s.queue = append(s.queue, req)
		s.mu.Unlock()
		// 先应答再入队，保证 response 先于该回合的任何事件帧。
		if env.Type == "prompt" {
			s.ok(id, env.Type, map[string]bool{"agentInvoked": true})
		} else {
			s.ok(id, env.Type, nil)
		}
		s.prompts <- req

	case "get_queue":
		lanes := map[string][]any{"steering": {}, "followUp": {}}
		s.mu.Lock()
		for _, p := range s.queue {
			e := map[string]any{"id": p.id, "text": strings.TrimSpace(p.message), "editable": true, "timestamp": time.Now().UnixMilli()}
			if len(p.images) > 0 {
				e["images"] = p.images
			}
			lanes[p.lane] = append(lanes[p.lane], e)
		}
		s.mu.Unlock()
		s.ok(id, env.Type, lanes)

	case "queue_remove":
		var c struct {
			QueueID string `json:"queueId"`
		}
		_ = json.Unmarshal(line, &c)
		s.mu.Lock()
		removed := s.streaming && s.dropQueuedLocked(c.QueueID)
		if removed {
			s.pending--
		}
		s.mu.Unlock()
		if !removed {
			s.fail(id, env.Type, "Unknown queued message id: "+c.QueueID)
			return
		}
		s.ok(id, env.Type, map[string]bool{"removed": true})

	case "switch_leaf", "navigate_tree":
		// 只移动内存里的叶子（之后的条目接在它后面），不写会话文件、不生成分支摘要
		var c struct {
			EntryID string `json:"entryId"`
		}
		_ = json.Unmarshal(line, &c)
		if err := s.ensureSession(); err != nil {
			s.fail(id, env.Type, err.Error())
			return
		}
		s.mu.Lock()
		known := c.EntryID != "" && s.sess.ids[c.EntryID]
		var draft map[string]any
		if known {
			s.sess.leaf = c.EntryID
			// 与 omp 一致：目标是用户消息时叶子移到它之前，正文与图片带回去放进输入框
			if env.Type == "switch_leaf" {
				if parent, d, ok := s.sess.userDraft(c.EntryID); ok {
					s.sess.leaf, draft = parent, d
				}
			}
		}
		leaf := s.sess.leaf
		s.mu.Unlock()
		if !known {
			s.failCode(id, env.Type, "entry_not_found", "Entry not found: "+c.EntryID)
			return
		}
		if env.Type == "switch_leaf" {
			out := map[string]any{"cancelled": false}
			if leaf != "" {
				out["activeLeafId"] = leaf
			}
			maps.Copy(out, draft)
			s.ok(id, env.Type, out)
		} else {
			// 与 omp 的 RpcNavigateTreeResult 一致：不带新叶子，调用方经 get_tree 查询
			s.ok(id, env.Type, map[string]any{"cancelled": false})
		}

	case "get_mention_candidates":
		// 最小子集：工作目录第一层里名字含查询词的文件（快速打开与 `@` 提及用），不管类别与目录浏览
		var c struct {
			Token string `json:"token"`
		}
		_ = json.Unmarshal(line, &c)
		files, err := os.ReadDir(s.opts.cwd)
		if err != nil {
			s.fail(id, env.Type, err.Error())
			return
		}
		items := []map[string]any{}
		for _, f := range files {
			if n := f.Name(); !f.IsDir() && strings.Contains(n, strings.Trim(c.Token, `@"`)) {
				items = append(items, map[string]any{"value": "@" + n + " ", "label": n, "group": "files"})
			}
		}
		s.ok(id, env.Type, map[string]any{"items": items})

	case "get_tree":
		// 应答形状同 omp：{tree: SessionTreeNode[], leafId: string|null}；叶子取内存值（switch_leaf / navigate_tree 只移动它）
		if err := s.ensureSession(); err != nil {
			s.fail(id, env.Type, err.Error())
			return
		}
		s.mu.Lock()
		tree, err := s.sess.tree()
		leaf := nilIfEmpty(s.sess.leaf)
		s.mu.Unlock()
		if err != nil {
			s.fail(id, env.Type, err.Error())
			return
		}
		s.ok(id, env.Type, map[string]any{"tree": tree, "leafId": leaf})

	case "fork":
		// 同 omp RPC fork：给了 entryId 时把到它为止的分支、否则把全部条目拷进同目录的新会话文件（新会话 id），
		// 并切换到新会话；源会话文件不变。
		var c struct {
			EntryID string `json:"entryId"`
		}
		_ = json.Unmarshal(line, &c)
		switch s.opts.forkResult {
		case "busy":
			s.fail(id, env.Type, "Cannot fork the session while it is busy")
			return
		case "cancelled":
			s.ok(id, env.Type, map[string]any{"cancelled": true})
			return
		}
		if err := s.ensureSession(); err != nil {
			s.fail(id, env.Type, err.Error())
			return
		}
		s.mu.Lock()
		var path string
		var err error
		if c.EntryID != "" {
			path, _, err = s.sess.copyBranch(s.opts.cwd, c.EntryID, time.Now())
		} else {
			path, err = s.sess.copyAll(s.opts.cwd, time.Now())
		}
		if err == nil {
			var ns *sessionFile
			if ns, err = loadSession(path); err == nil {
				s.sess = ns
			}
		}
		s.mu.Unlock()
		if err != nil {
			s.fail(id, env.Type, err.Error())
			return
		}
		s.ok(id, env.Type, map[string]any{"cancelled": false})

	case "fork_from":
		// FAKEOMP_FORK=1 时把到 entryId 为止的分支逐字拷进同目录的新会话文件（omp copyBranchToNewSession）；当前会话不变。
		// 默认关：与不支持 fork_from 的 agent 一样回 Unknown command。
		if !s.opts.forkFrom {
			s.fail(id, env.Type, "Unknown command: "+env.Type)
			return
		}
		var c struct {
			EntryID string `json:"entryId"`
		}
		_ = json.Unmarshal(line, &c)
		if err := s.ensureSession(); err != nil {
			s.fail(id, env.Type, err.Error())
			return
		}
		s.mu.Lock()
		path, sid, err := s.sess.copyBranch(s.opts.cwd, c.EntryID, time.Now())
		s.mu.Unlock()
		if err != nil {
			s.fail(id, env.Type, err.Error())
			return
		}
		s.ok(id, env.Type, map[string]any{"sessionPath": path, "sessionId": sid})

	case "abort":
		s.mu.Lock()
		if s.refuseStopLocked(id, env.Type, line) {
			s.mu.Unlock()
			return
		}
		if s.streaming && s.cancelTurn != nil && !s.opts.legacyCore {
			// 真的停了回合才留下记录（oryn-turn.ts 的 orynNotice）
			var c struct {
				Notice map[string]any `json:"orynNotice"`
			}
			_ = json.Unmarshal(line, &c)
			if c.Notice != nil {
				c.Notice["display"], c.Notice["excludeFromContext"] = true, true
				if _, err := s.sess.appendEntry("custom_message", c.Notice, time.Now()); err != nil {
					s.mu.Unlock()
					s.fail(id, env.Type, err.Error())
					return
				}
			}
		}
		if s.cancelTurn != nil {
			s.cancelTurn()
		}
		s.mu.Unlock()
		s.ok(id, env.Type, nil)

	case "abort_and_deliver_queue":
		s.mu.Lock()
		if s.refuseStopLocked(id, env.Type, line) {
			s.mu.Unlock()
			return
		}
		aborted := false
		if s.streaming && s.pending > 1 && s.cancelTurn != nil {
			s.cancelTurn()
			aborted = true
		}
		s.mu.Unlock()
		s.ok(id, env.Type, map[string]bool{"aborted": aborted})

	case "abort_and_restore_queue":
		s.mu.Lock()
		if s.refuseStopLocked(id, env.Type, line) {
			s.mu.Unlock()
			return
		}
		if s.cancelTurn != nil {
			s.cancelTurn()
		}
		s.mu.Unlock()
		s.ok(id, env.Type, map[string]any{"steering": []any{}, "followUp": []any{}})
	case "resume":
		if err := s.ensureSession(); err != nil {
			s.fail(id, env.Type, err.Error())
			return
		}
		s.mu.Lock()
		if s.streaming {
			queued := s.pending > 1
			if s.cancelTurn != nil {
				s.cancelTurn()
			}
			if queued {
				s.mu.Unlock()
				s.ok(id, env.Type, nil)
				return
			}
		} else if s.messageCount == 0 && (s.sess == nil || len(s.sess.ids) == 0) {
			s.mu.Unlock()
			s.fail(id, env.Type, "Nothing to resume")
			return
		}
		if s.pending >= cap(s.prompts) {
			s.mu.Unlock()
			s.fail(id, env.Type, "fakeomp: prompt queue full")
			return
		}
		s.pending++
		s.mu.Unlock()
		s.ok(id, env.Type, nil)
		s.prompts <- promptReq{id: id, resume: true}
	case "extension_ui_response":
		s.mu.Lock()
		ch := s.uiWait[id]
		delete(s.uiWait, id)
		s.mu.Unlock()
		if ch != nil {
			ch <- json.RawMessage(line)
		}

	case "oryn_select_model", "oryn_mark_session_start":
		if s.opts.legacyCore {
			s.fail(id, env.Type, "Unknown command: "+env.Type)
			return
		}
		if env.Type == "oryn_select_model" {
			s.selectModel(id, line)
		} else {
			s.markSessionStart(id, line)
		}

	default:
		if s.handleTerminal(env.Type, id, line) || s.handleHost(env.Type, id, line) || s.handleToolExec(env.Type, id, line) {
			return
		}
		cmd := env.Type
		if cmd == "" {
			cmd = "unknown"
		}
		s.fail(id, cmd, "Unknown command: "+cmd)
	}
}

func (s *server) ensureSession() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.sess != nil {
		return nil
	}
	if s.sessionDir == "" {
		return errors.New("No session is open: pass --session-dir or send open_session")
	}
	sess, _, err := openSessionDir(s.sessionDir, s.opts.cwd, time.Now())
	if err != nil {
		return err
	}
	s.sess = sess
	return nil
}

func (s *server) stateLocked() map[string]any {
	st := map[string]any{
		"thinkingLevel":         nilIfEmpty(s.thinking),
		"isStreaming":           s.streaming,
		"isCompacting":          false,
		"steeringMode":          "one-at-a-time",
		"followUpMode":          "one-at-a-time",
		"interruptMode":         "immediate",
		"cwd":                   s.opts.cwd,
		"sessionId":             "",
		"autoCompactionEnabled": false,
		"autoRetryEnabled":      false,
		"fastModeEnabled":       false,
		"fastModeActive":        false,
		"slowModeSupported":     false,
		"slowModeEnabled":       false,
		"tokensPerSecond":       nil,
		"messageCount":          s.messageCount,
		"queuedMessageCount":    max(s.pending-1, 0),
		"hasPendingAsyncWork":   false,
		"isSettled":             s.pending == 0,
		"queuedMessages":        map[string]any{"steering": []string{}, "followUp": []string{}, "liveSteered": 0},
		"todoPhases":            []any{},
	}
	if !s.opts.legacyCore {
		st["orynTurn"] = turnOrNil(s.turnID)
	}
	if s.sess != nil {
		st["sessionId"] = s.sess.id
		st["sessionFile"] = s.sess.path
	}
	provider, model := s.modelLocked()
	st["model"] = map[string]any{"provider": provider, "id": model, "name": model, "api": "fake"}
	return st
}

func (s *server) modelLocked() (string, string) {
	provider, model := s.provider, s.modelID
	if provider == "" {
		provider = "fake"
	}
	if model == "" {
		model = "fake-model"
	}
	return provider, model
}

func nilIfEmpty(v string) any {
	if v == "" {
		return nil
	}
	return v
}

func randHex(n int) string {
	b := make([]byte, n)
	_, _ = rand.Read(b)
	return hex.EncodeToString(b)
}
