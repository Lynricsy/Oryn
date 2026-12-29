package main

import (
	"bufio"
	"bytes"
	"cmp"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/spf13/cobra"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/transcript"
	"github.com/Lynricsy/Oryn/internal/uiprompt"
)

// `oryn thread attach`（M5 计划 4.2）：挂到线程上流式打印转录并可交互。
// 终端可能长期无人值守，首连和重连都只订阅，不标记已读，也不抑制通知。

const (
	exitAttachAwaiting = 3
	exitAttachError    = 4
	// attachRedials 是连续重连的上限。
	attachRedials = 5
	// attachCommitWait 是线程已结束、但已报提交（oryn_entry_committed）的条目迟迟未入库时最多再等多久。
	attachCommitWait = 5 * time.Second
)

// dialogMethods 是需要作答的 extension_ui_request 方法（其余如 notify / setStatus 不阻塞 agent）。
var dialogMethods = map[string]bool{
	"select": true, "confirm": true, "input": true, "editor": true, "form": true, "ask": true, "askDialog": true,
}

type attachOpts struct {
	threadID string
	// tail 是补发后打印的最近消息数；<0 = 全部。
	tail       int
	json       bool
	exitOnIdle bool
	// in 非 nil 时逐行读取输入（stdin 是终端或管道，且未给 --no-input）。
	in io.Reader
	// pipeIn：输入来自管道，EOF 只结束输入、不退出（终端上 EOF 即退出）。
	pipeIn    bool
	out, errw io.Writer
	// tty：主任务只在终端流式输出，管道等条目提交；? 的回答不进转录，两者都流式输出。
	tty     bool
	dial    func(ctx context.Context) (*wsConn, error)
	backoff func(attempt int) time.Duration
	// send 是 agent 工作时普通输入怎样发：aside 旁问、steer 引导（空 = 引导）、queue 排队。
	send string
}

const desktopAskHint = "需要在电脑上完成操作，请在 Oryn 中打开当前线程的「桌面」面板。"

type attachAsk struct {
	frame   json.RawMessage
	desktop bool
}

// attacher 是一次 attach 的本地状态（跨重连保留）。
type attacher struct {
	o attachOpts

	entries []transcript.Entry
	leaf    *string // nil = 未知；"" = 空分支（见 transcript.ActiveBranch）
	lastSeq int64
	rev     *int64

	snapSeq    int64 // 当前订阅快照的 lastSeq
	subscribed bool  // 本连接已收到快照
	backfilled bool  // 本连接的补发已完成
	tailed     bool  // 首次补发的 tail 已打印

	printed  map[string]bool // file + entryId
	ended    map[string]bool // messageId → 文本是否已流式打印：见过 message_end、还没收到提交帧
	awaiting map[string]bool // entryId → 同上：提交帧已到、条目还没入库

	streaming  bool   // 本次附着后见过 message_start 的在途 assistant 消息
	streamed   bool   // 这条主消息已经打印过文本，换行或切换到旁问不影响去重
	line       string // 当前未换行的输出前缀
	lastPrefix string // 连续输出的来源，正文里的换行不打断它
	pendingCR  bool   // 增量末尾的回车可能与下一段的换行组成 CRLF
	textEnded  bool   // 主任务文本块已结束，工具阶段到来的旁问不用等下一次换行
	btw        map[string]*btwAnswer
	btwQueue   []*btwAnswer // 主任务行中暂存，按首次待打印的顺序刷出
	btwSeq     int
	questions  map[string]string // 尚未收到应答的 ? 命令 id → 问题

	pending    map[string]attachAsk // 未决的待答请求
	pendOrder  []string
	askPrinted map[string]bool

	plan        json.RawMessage // 未决的 plan_proposal 帧（nil = 无）
	planPrinted bool

	turn turnView // 当前回合与该停哪一个（abort.go）
	// waiting 是还没送出的消息；listed 是上次 /abort 列给用户看的，再输入一次就取回这些；recallID 是等着应答的取回请求。
	waiting, listed []apigen.WaitingMessage
	recallID        string
	askTurn         bool // 收到快照之前用户要求过停止

	state       string
	queuedCount int // 来自 queue_update 的待投递队列总数（忙时空回车走 abort_and_deliver_queue）
	turnSeen    bool
	cmdSeq      int
	// unconfirmed 是发出去还没有等到应答的消息、命令与代码（命令 id）；answered 是答过、还没有撤下的提问 id。连接断开时据此提醒。
	unconfirmed map[string]bool
	answered    string
	settleAt    time.Time
	// asides 是打印过的旁问与当时的去向。
	asides map[string]apigen.ThreadAsideHandling
	// queued 是本连接收到快照之前读到的输入行：待答请求 / 计划状态要等快照才建立，提前处理会把审批词当成普通消息发出。
	queued []string
}

func newAttacher(o attachOpts) *attacher {
	if o.backoff == nil {
		o.backoff = func(n int) time.Duration { return min(time.Duration(1<<(n-1))*500*time.Millisecond, 8*time.Second) }
	}
	return &attacher{
		o: o, printed: map[string]bool{}, ended: map[string]bool{}, awaiting: map[string]bool{},
		pending: map[string]attachAsk{}, askPrinted: map[string]bool{}, unconfirmed: map[string]bool{},
	}
}

// runAttach 返回退出码：0 线程进入 idle（或用户退出），3 awaiting_input，4 error；连接失败返回错误。
func runAttach(ctx context.Context, o attachOpts) (int, error) {
	return newAttacher(o).run(ctx)
}

func (a *attacher) run(ctx context.Context) (int, error) {
	var lines chan string
	if a.o.in != nil {
		lines = make(chan string)
		go func() {
			defer close(lines)
			sc := bufio.NewScanner(a.o.in)
			sc.Buffer(make([]byte, 64<<10), 1<<20)
			for sc.Scan() {
				select {
				case lines <- sc.Text():
				case <-ctx.Done():
					return
				}
			}
		}()
	}
	fails := 0
	for {
		conn, err := a.o.dial(ctx)
		if err == nil {
			var code int
			var done bool
			code, done, err = a.session(ctx, conn, lines)
			conn.ws.CloseNow()
			if done {
				return code, err
			}
			if a.subscribed {
				fails = 0
			}
		}
		if ctx.Err() != nil {
			return 0, nil
		}
		a.endLine()
		a.interruptBtw("连接断开，回答可能不完整")
		fails++
		if fails > attachRedials {
			return 1, fmt.Errorf("连接已断开: %w", err)
		}
		if n := len(a.unconfirmed); n > 0 {
			fmt.Fprintf(a.o.errw, "上一条没有确认（%d 条），没有自动重发：可能已经执行，也可能没有。请先看对话；没送达的消息会放在网页里这条线程的输入框上方\n", n)
			clear(a.unconfirmed)
		}
		fmt.Fprintf(a.o.errw, "连接断开，重连中（%d/%d）…\n", fails, attachRedials)
		select {
		case <-ctx.Done():
			return 0, nil
		case <-time.After(a.o.backoff(fails)):
		}
	}
}

// session 处理一条连接直到断开（done=false）或 attach 结束（done=true）。
func (a *attacher) session(ctx context.Context, conn *wsConn, lines chan string) (int, bool, error) {
	defer a.endLine()
	a.subscribed, a.backfilled, a.streaming = false, false, false
	sub := map[string]any{"type": "sub", "threadId": a.o.threadID, "afterSeq": a.lastSeq}
	if a.rev != nil {
		sub["transcriptRev"] = *a.rev
	}
	if err := conn.send(ctx, sub); err != nil {
		return 0, false, err
	}
	type result struct {
		m   wsEnvelope
		err error
	}
	msgs := make(chan result, 64)
	rctx, cancel := context.WithCancel(ctx)
	defer cancel()
	go func() {
		for {
			m, err := conn.read(rctx)
			select {
			case msgs <- result{m, err}:
			case <-rctx.Done():
				return
			}
			if err != nil {
				return
			}
		}
	}()
	for {
		var timeout <-chan time.Time
		if !a.settleAt.IsZero() {
			timeout = time.After(time.Until(a.settleAt))
		}
		select {
		case <-ctx.Done():
			a.endLine()
			return 0, true, nil
		case <-timeout:
			return a.exitCode(), true, nil
		case line, ok := <-lines:
			if !ok {
				if a.o.pipeIn {
					// 管道输入结束：继续查看，不再读输入
					lines = nil
					a.endLine()
					fmt.Fprintln(a.o.errw, "（输入已结束，继续查看；Ctrl-C 退出）")
					continue
				}
				a.endLine()
				return 0, true, nil
			}
			if !a.subscribed {
				if stopLine(line) {
					// 还不知道正在运行的是哪一条：不记下这次停止，等快照到了告诉用户，由他再停一次
					a.askTurn = true
				} else {
					a.queued = append(a.queued, line)
				}
				continue
			}
			if quit, err := a.input(ctx, conn, line); quit || err != nil {
				return 0, err == nil, err
			}
		case r := <-msgs:
			if r.err != nil {
				return 0, false, r.err
			}
			code, done, err := a.handle(ctx, conn, r.m)
			if done || err != nil {
				a.endLine()
				return code, true, err
			}
			if quit, err := a.drainQueued(ctx, conn); quit || err != nil {
				return 0, err == nil, err
			}
		}
	}
}

// drainQueued 在本连接收到快照后按序处理此前缓存的输入行。
func (a *attacher) drainQueued(ctx context.Context, conn *wsConn) (bool, error) {
	for a.subscribed && len(a.queued) > 0 {
		line := a.queued[0]
		a.queued = a.queued[1:]
		if quit, err := a.input(ctx, conn, line); quit || err != nil {
			return quit, err
		}
	}
	return false, nil
}

// ---- 服务端消息 ----

type snapshotMsg struct {
	Thread        apigen.Thread        `json:"thread"`
	LastSeq       int64                `json:"lastSeq"`
	LeafEntryID   *string              `json:"leafEntryId"`
	TranscriptRev int64                `json:"transcriptRev"`
	FullReplay    bool                 `json:"fullReplay"`
	Asides        []apigen.ThreadAside `json:"asides"`
	Agent         struct {
		PendingUI    []json.RawMessage       `json:"pendingUi"`
		PlanProposal json.RawMessage         `json:"planProposal"`
		Turn         *apigen.RunningTurn     `json:"turn"`
		Waiting      []apigen.WaitingMessage `json:"waiting"`
	} `json:"agent"`
}

type entriesMsg struct {
	Entries     []transcript.Entry `json:"entries"`
	LastSeq     int64              `json:"lastSeq"`
	LeafEntryID *string            `json:"leafEntryId"`
}

func (a *attacher) handle(ctx context.Context, conn *wsConn, m wsEnvelope) (int, bool, error) {
	mine := m.ThreadID == a.o.threadID
	if a.o.json && mine {
		switch m.Type {
		case "thread.snapshot", "entries", "frame", "ui.resolved", "plan.resolved":
			fmt.Fprintf(a.o.out, "%s\n", m.Raw)
		}
	}
	switch m.Type {
	case "index", "index.patch":
		var idx struct {
			Threads []apigen.Thread `json:"threads"`
			Upsert  []apigen.Thread `json:"upsert"`
			Remove  []string        `json:"remove"`
		}
		if json.Unmarshal(m.Raw, &idx) != nil {
			return 0, false, nil
		}
		for _, id := range idx.Remove {
			if id == a.o.threadID {
				return 1, true, errors.New("线程已被删除")
			}
		}
		for _, t := range append(idx.Threads, idx.Upsert...) {
			if t.ID == a.o.threadID {
				a.setState(string(t.State))
			}
		}
	case "thread.snapshot":
		if !mine {
			return 0, false, nil
		}
		var s snapshotMsg
		if err := json.Unmarshal(m.Raw, &s); err != nil {
			return 1, true, err
		}
		if s.FullReplay {
			a.entries, a.lastSeq = nil, 0
		}
		rev := s.TranscriptRev
		a.rev, a.snapSeq, a.subscribed = &rev, s.LastSeq, true
		if s.LeafEntryID != nil {
			a.leaf = s.LeafEntryID
		}
		clear(a.pending)
		a.pendOrder = nil
		for _, f := range s.Agent.PendingUI {
			a.uiRequest(f)
		}
		if a.answered != "" { // 答过之后断过线
			if _, still := a.pending[a.answered]; still {
				fmt.Fprintln(a.o.errw, "断线前的回答没有送到，请重新回答")
			} else {
				fmt.Fprintln(a.o.errw, "无法确认断线前的回答有没有送到，提问已经不在了，请看对话")
			}
			a.answered = ""
		}
		first := a.asides == nil
		if first {
			a.asides = map[string]apigen.ThreadAsideHandling{}
		}
		for _, v := range s.Asides {
			if first && v.Status != apigen.ThreadAsideStatusRunning {
				a.asides[v.ID] = v.Handling // 挂上之前的不打印
			} else if !a.o.json { // 断线期间答完的
				a.showAside(v)
			}
		}
		a.setPlan(s.Agent.PlanProposal)
		a.turn.set(s.Agent.Turn, time.Now())
		a.waiting = s.Agent.Waiting
		a.tellTurn()
		a.setState(string(s.Thread.State))
		if a.lastSeq >= a.snapSeq {
			a.finishBackfill()
		}
	case "entries":
		if !mine {
			return 0, false, nil
		}
		var e entriesMsg
		if err := json.Unmarshal(m.Raw, &e); err != nil {
			return 1, true, err
		}
		a.addEntries(e)
	case "frame":
		if mine {
			a.frame(m.Frame)
		}
	case "ui.resolved":
		if mine {
			a.resolve(m.RequestID)
		}
	case "plan.resolved":
		if mine {
			a.setPlan(nil)
		}
	case "agent.waiting":
		if mine {
			var u apigen.WsServerAgentWaiting
			if json.Unmarshal(m.Raw, &u) == nil {
				a.waiting = u.Waiting
			}
		}
	case "agent.turn":
		if mine {
			var u apigen.WsServerAgentTurn
			if json.Unmarshal(m.Raw, &u) == nil {
				a.turn.set(u.Turn, time.Now())
			}
		}
	case "live.reset":
		// 服务端已清空待答请求与计划提案（仍有效的 hostUI 请求随后重发）；askPrinted 保留，重发的同一请求不重复打印
		if mine {
			a.endLine()
			a.streaming = false
			a.interruptBtw("回答可能不完整，请重新提问")
			// 缺口里可能丢了提交帧；awaiting 保留（条目通道不受帧缺口影响）
			clear(a.ended)
			clear(a.pending)
			a.pendOrder = nil
			a.setPlan(nil)
		}
	case "transcript.reset":
		if !mine {
			return 0, false, nil
		}
		var r struct {
			TranscriptRev int64 `json:"transcriptRev"`
		}
		_ = json.Unmarshal(m.Raw, &r)
		a.endLine()
		a.entries, a.lastSeq, a.rev, a.subscribed, a.backfilled = nil, 0, &r.TranscriptRev, false, false
		if err := conn.send(ctx, map[string]any{"type": "sub", "threadId": a.o.threadID, "afterSeq": 0, "transcriptRev": r.TranscriptRev}); err != nil {
			return 0, false, err
		}
	case "res":
		delete(a.unconfirmed, m.ID)
		var r struct {
			Success bool   `json:"success"`
			Error   string `json:"error"`
			Code    string `json:"code"`
		}
		if q, ok := a.questions[m.ID]; ok {
			delete(a.questions, m.ID)
			if json.Unmarshal(m.Response, &r) == nil && !r.Success {
				a.btwFailed(q, r.Error)
			}
			break
		}
		if mine && a.recalled(m) {
			break
		}
		if mine && cancelledNext(m.Response) {
			a.endLine()
			fmt.Fprintln(a.o.errw, cancelledNextText)
		}
		if mine && json.Unmarshal(m.Response, &r) == nil && !r.Success {
			a.endLine()
			if !a.stopRefused(r.Code) {
				fmt.Fprintf(a.o.errw, "agent 拒绝了命令: %s\n", termText(r.Error))
			}
		}
	case "error":
		delete(a.unconfirmed, m.ID)
		if q, ok := a.questions[m.ID]; ok {
			delete(a.questions, m.ID)
			a.btwFailed(q, cmp.Or(m.Message, m.Code))
			break
		}
		switch {
		case m.ID != "":
			a.endLine()
			if !a.stopRefused(m.Code) {
				fmt.Fprintf(a.o.errw, "命令失败: %s (%s)\n", termText(m.Message), termText(m.Code))
			}
		case mine && m.Code == "ui_resolved":
			// ui.response 不带 id：待答先到先得，落败的应答收到此错误，不是订阅失败（请求的撤销随 ui.resolved / live.reset 到达）
			a.answered = ""
			a.endLine()
			fmt.Fprintln(a.o.errw, "该请求已被其它客户端作答或已撤回")
		case mine && a.answered != "":
			// 同样是 ui.response 的错误：没有交到 agent，或无法确认
			_, still := a.pending[a.answered]
			a.answered = ""
			a.endLine()
			if still {
				fmt.Fprintf(a.o.errw, "这次回答没有送到，请重新回答: %s (%s)\n", m.Message, m.Code)
			} else {
				fmt.Fprintf(a.o.errw, "无法确认这次回答有没有送到，请看对话: %s (%s)\n", m.Message, m.Code)
			}
		case mine:
			return 1, true, &apiError{Code: m.Code, Message: m.Message}
		}
	}
	return a.checkExit()
}

func (a *attacher) addEntries(e entriesMsg) {
	if e.LeafEntryID != nil {
		a.leaf = e.LeafEntryID
	}
	for _, en := range e.Entries {
		if en.Seq <= a.lastSeq {
			continue
		}
		a.entries = append(a.entries, en)
		a.lastSeq = en.Seq
		streamed := false
		if transcript.IsMainFile(en.File) {
			streamed = a.awaiting[en.EntryID]
			delete(a.awaiting, en.EntryID)
		}
		if a.backfilled {
			a.printEntry(en, streamed)
		}
	}
	a.lastSeq = max(a.lastSeq, e.LastSeq)
	if !a.backfilled && a.subscribed && a.lastSeq >= a.snapSeq {
		a.finishBackfill()
	}
}

// finishBackfill：首次连接打印活动分支的最后 tail 条消息并把其余标为已见；重连时打印补发到的新条目。
// 两种情况最后都打印快照恢复的待答请求与计划（askPrinted / planPrinted 去重，同一请求或提案只打印一次）。
func (a *attacher) finishBackfill() {
	a.backfilled = true
	if a.tailed {
		for _, e := range a.entries {
			a.printEntry(e, false)
		}
	} else {
		a.printTail()
	}
	for _, id := range a.pendOrder {
		a.printAsk(id)
	}
	a.printPlan()
}

// printTail 是首次补发的输出：活动分支上最后 tail 条消息，其余条目标为已见。
func (a *attacher) printTail() {
	a.tailed = true
	var show []transcript.Entry
	for _, e := range transcript.ActiveBranch(a.entries, a.leaf) {
		if len(a.entryLines(e)) > 0 {
			show = append(show, e)
		}
	}
	if a.o.tail >= 0 && len(show) > a.o.tail {
		show = show[len(show)-a.o.tail:]
	}
	for _, e := range a.entries {
		a.printed[e.File+"\x00"+e.EntryID] = true
	}
	if !a.o.json {
		for _, e := range show {
			for _, l := range a.entryLines(e) {
				fmt.Fprintln(a.o.out, attachText(l))
			}
		}
	}
}

// printEntry 打印一条新到达的主会话条目（每个 entryId 一次）；streamed 为真表示其文本已流式打印过，只补工具调用行。
func (a *attacher) printEntry(e transcript.Entry, streamed bool) {
	k := e.File + "\x00" + e.EntryID
	if a.printed[k] || !transcript.IsMainFile(e.File) {
		return
	}
	a.printed[k] = true
	if a.o.json {
		return
	}
	lines := a.entryLines(e)
	if streamed && len(lines) > 0 && strings.HasPrefix(lines[0], "[assistant] ") {
		lines = lines[1:]
	}
	if len(lines) == 0 {
		return
	}
	a.endLine()
	for _, l := range lines {
		fmt.Fprintln(a.o.out, attachText(l))
	}
}

// entryLines 把消息条目渲染为输出行；非消息条目返回 nil。
func (a *attacher) entryLines(e transcript.Entry) []string {
	m, ok := transcript.ParseMessage(e)
	if !ok {
		return nil
	}
	var out []string
	switch m.Role {
	case "user":
		text := m.Text
		if text == "" {
			if m.Images > 0 {
				text = "<image>"
			} else {
				// 只有音视频或文件的消息也要留在历史里。
				_, text = transcript.LineText(e)
			}
		}
		if text != "" {
			out = append(out, "[user] "+text)
		}
	case "assistant":
		if m.Text != "" {
			out = append(out, "[assistant] "+m.Text)
		}
		for _, tc := range m.ToolCalls {
			out = append(out, fmt.Sprintf("[tool %s] %s", tc.Name, argSummary(tc.Args)))
		}
	case "toolResult":
		status := "ok"
		if m.IsError {
			status = "error"
		}
		out = append(out, fmt.Sprintf("[tool %s] %s", m.ToolName, status))
	default:
		if role, text := transcript.LineText(e); text != "" {
			out = append(out, "["+role+"] "+text)
		}
	}
	return out
}

// argSummary 是工具调用参数的单行摘要：优先意图 / 命令 / 路径 / 模式，否则紧凑 JSON。
func argSummary(args json.RawMessage) string {
	var m map[string]any
	if json.Unmarshal(args, &m) == nil {
		for _, k := range []string{"i", "intent", "command", "path", "pattern", "query", "url"} {
			if s, ok := m[k].(string); ok && s != "" {
				return transcript.Snippet(s, 120)
			}
		}
	}
	return transcript.Snippet(string(args), 120)
}

// ---- 实时帧 ----

func (a *attacher) frame(raw json.RawMessage) {
	var f struct {
		Type      string             `json:"type"`
		ID        string             `json:"id"`
		Method    string             `json:"method"`
		Target    string             `json:"targetId"`
		Steering  []string           `json:"steering"`
		FollowUp  []string           `json:"followUp"`
		MessageID string             `json:"messageId"`
		EntryID   string             `json:"entryId"`
		Aside     apigen.ThreadAside `json:"aside"`
		Message   *struct {
			Role string `json:"role"`
		} `json:"message"`
		Event *struct {
			Type  string `json:"type"`
			Delta string `json:"delta"`
		} `json:"assistantMessageEvent"`
	}
	if json.Unmarshal(raw, &f) != nil {
		return
	}
	assistant := f.Message != nil && f.Message.Role == "assistant"
	switch f.Type {
	case "agent_start":
		a.turnSeen = true
	case "agent_end":
		if a.line == assistantPrefix {
			a.endLine()
		}
		a.queuedCount = 0
		// 回合内会落盘的消息都已报过提交帧：其余的不会落盘，不再等
		clear(a.ended)
	case "btw_record", "btw_delta":
		if !a.o.json {
			a.btwFrame(raw)
		}
	case "oryn_aside":
		if a.backfilled && !a.o.json {
			a.showAside(f.Aside)
		}
	case "queue_update":
		a.queuedCount = len(f.Steering) + len(f.FollowUp)
	case "message_start":
		a.streaming = assistant && a.backfilled && a.o.tty && !a.o.json
		a.streamed = false
	case "message_update":
		if !a.streaming || f.Event == nil {
			return
		}
		switch f.Event.Type {
		case "text_delta":
			if f.Event.Delta != "" {
				a.textEnded = false
				a.writeDelta(assistantPrefix, f.Event.Delta)
				a.streamed = true
			}
		case "text_end":
			// 块边界不是换行；只有实际插入旁问时才结束主行。
			a.textEnded = true
			if a.line == assistantPrefix && len(a.btwQueue) > 0 {
				a.finishLine()
				a.flushBtw()
			}
		}
	case "message_end":
		if f.MessageID != "" {
			a.ended[f.MessageID] = a.streaming && a.streamed
		}
		if a.lastPrefix == assistantPrefix {
			if a.line == "" { // 正文自带末尾换行，仍保留原来的消息分隔换行
				fmt.Fprintln(a.o.out)
			}
			a.endLine()
		}
		a.streaming = false
	case "oryn_entry_committed":
		streamed, ok := a.ended[f.MessageID]
		if !ok {
			return
		}
		delete(a.ended, f.MessageID)
		if f.EntryID == "" || a.ingested(f.EntryID) {
			return
		}
		a.awaiting[f.EntryID] = streamed
	case "extension_ui_request":
		if f.Method == "cancel" {
			a.resolve(f.Target)
			return
		}
		if dialogMethods[f.Method] && f.ID != "" {
			a.uiRequest(raw)
			if a.backfilled {
				a.printAsk(f.ID)
			}
		}
	case "plan_proposal":
		a.setPlan(raw)
		if a.backfilled {
			a.printPlan()
		}
	}
}

// ingested 报告主会话条目 id 是否已经入库（提交帧晚于条目到达时不必再等）。
func (a *attacher) ingested(entryID string) bool {
	for i := len(a.entries) - 1; i >= 0 && i >= len(a.entries)-50; i-- {
		if e := a.entries[i]; e.EntryID == entryID && transcript.IsMainFile(e.File) {
			return true
		}
	}
	return false
}

func (a *attacher) uiRequest(frame json.RawMessage) {
	var f struct {
		ID string `json:"id"`
	}
	if json.Unmarshal(frame, &f) != nil || f.ID == "" {
		return
	}
	if _, ok := a.pending[f.ID]; !ok {
		a.pendOrder = append(a.pendOrder, f.ID)
	}
	// 桌面请求仍占据待答位置，避免把输入误投给更早的请求或当作普通消息发出。
	c, _ := uiprompt.SingleChoice(frame, uiprompt.Labels{})
	a.pending[f.ID] = attachAsk{frame: frame, desktop: uiprompt.IsDesktopAsk(frame, c)}
}

func (a *attacher) resolve(id string) {
	if id == a.answered {
		a.answered = ""
	}
	if _, ok := a.pending[id]; !ok {
		return
	}
	delete(a.pending, id)
	for i, p := range a.pendOrder {
		if p == id {
			a.pendOrder = append(a.pendOrder[:i], a.pendOrder[i+1:]...)
			break
		}
	}
}

// latestPending 是最近一个未决请求（输入行作答它）。
func (a *attacher) latestPending() attachAsk {
	if len(a.pendOrder) == 0 {
		return attachAsk{}
	}
	return a.pending[a.pendOrder[len(a.pendOrder)-1]]
}

func (a *attacher) printAsk(id string) {
	ask, ok := a.pending[id]
	if !ok || a.askPrinted[id] || a.o.json {
		return
	}
	a.askPrinted[id] = true
	p := uiprompt.Describe(ask.frame, uiprompt.Labels{Yes: "是", No: "否"})
	a.endLine()
	fmt.Fprintf(a.o.out, "[ask] %s\n", p.Title)
	if ask.desktop {
		fmt.Fprintln(a.o.out, desktopAskHint)
		return
	}
	if p.Body != "" {
		fmt.Fprintln(a.o.out, p.Body)
	}
	for i, o := range p.Options {
		fmt.Fprintf(a.o.out, "  %d) %s\n", i+1, o)
	}
	switch {
	case !p.Supported:
		fmt.Fprintln(a.o.out, "（这个请求无法在命令行作答，请在 Web 端处理）")
	case a.o.in == nil:
		fmt.Fprintln(a.o.out, "（等待作答）")
	case len(p.Options) > 0 && p.FreeText:
		fmt.Fprintln(a.o.out, "（输入编号选择，或直接输入文字作答）")
	case len(p.Options) > 0:
		fmt.Fprintln(a.o.out, "（输入编号选择）")
	default:
		fmt.Fprintln(a.o.out, "（输入文字作答）")
	}
}

// ---- 计划审批 ----

// planProposal 是 plan_proposal 帧中本命令关心的字段（omp RpcPlanProposalFrame）。
type planProposal struct {
	Title       string   `json:"title"`
	PlanContent string   `json:"planContent"`
	Options     []string `json:"options"`
}

// approveOptions 是可直接按名字输入的批准选项（save 要带路径，refine 改为直接输入意见）。
var approveOptions = map[string]bool{"execute": true, "compact": true, "keep_context": true}

// setPlan 记下未决提案（nil / null / 无法解析 = 无）；提案变化时重新打印。
func (a *attacher) setPlan(raw json.RawMessage) {
	var p planProposal
	if len(raw) == 0 || json.Unmarshal(raw, &p) != nil || string(raw) == "null" {
		raw = nil
	}
	if !bytes.Equal(raw, a.plan) {
		a.planPrinted = false
	}
	a.plan = raw
}

func (a *attacher) printPlan() {
	if a.plan == nil || a.planPrinted || a.o.json {
		return
	}
	a.planPrinted = true
	var p planProposal
	_ = json.Unmarshal(a.plan, &p)
	a.endLine()
	fmt.Fprintf(a.o.out, "[plan] %s\n", p.Title)
	if body := strings.TrimRight(p.PlanContent, "\n"); body != "" {
		fmt.Fprintln(a.o.out, body)
	}
	for i, o := range p.Options {
		fmt.Fprintf(a.o.out, "  %d) %s\n", i+1, o)
	}
	if a.o.in == nil {
		fmt.Fprintln(a.o.out, "（等待审批）")
	} else {
		fmt.Fprintln(a.o.out, `（输入编号；save 需写成 "save <路径>"，相对路径按 agent 工作目录解析；其它文字作为修改意见发回）`)
	}
}

// planAnswer 把一行输入转成 plan_approval 命令（字段同 Web 的计划对话框）；hint 非空表示不发送、提示用户。
func planAnswer(p planProposal, line string) (frame map[string]any, hint string) {
	choice, numbered := line, false
	if n, err := strconv.Atoi(line); err == nil && len(p.Options) > 0 {
		if n < 1 || n > len(p.Options) {
			return nil, fmt.Sprintf("请输入选项编号（1-%d）或修改意见", len(p.Options))
		}
		choice, numbered = p.Options[n-1], true
	}
	if rest, ok := strings.CutPrefix(choice, "save "); ok && !numbered {
		// 输入行已去掉首尾空白，rest 非空；相对路径由 Core 按会话工作目录解析
		return map[string]any{"type": "plan_approval", "approved": true, "option": "save", "savePath": strings.TrimSpace(rest)}, ""
	}
	switch {
	case choice == "refine":
		return nil, "请直接输入修改意见"
	case choice == "save":
		return nil, `save 需写成 "save <路径>"`
	case numbered || approveOptions[choice]:
		return map[string]any{"type": "plan_approval", "approved": true, "option": choice}, ""
	}
	return map[string]any{"type": "plan_approval", "approved": false, "feedback": line}, ""
}

func attachText(s string) string {
	s = strings.ReplaceAll(s, "\r\n", "\n")
	return strings.Map(func(r rune) rune {
		if r != '\n' && r != '\t' && isTermControl(r) {
			return ' '
		}
		return r
	}, s)
}

const assistantPrefix = "[assistant] "

func (a *attacher) writeDelta(prefix, text string) {
	if a.lastPrefix != prefix {
		a.endLine()
	}
	if a.pendingCR && !strings.HasPrefix(text, "\n") {
		fmt.Fprint(a.o.out, " ")
	}
	text, cr := strings.CutSuffix(text, "\r")
	for part := range strings.Lines(attachText(text)) {
		if a.lastPrefix != prefix {
			a.finishLine()
			fmt.Fprint(a.o.out, prefix)
			a.lastPrefix = prefix
		}
		fmt.Fprint(a.o.out, part)
		a.line = prefix
		if strings.HasSuffix(part, "\n") {
			a.line = ""
			if prefix == assistantPrefix {
				a.flushBtw()
			}
		}
	}
	a.pendingCR = cr
}

// finishLine 结束当前行。没有别的输出插入时，同一消息的下一段沿用原来的前缀。
func (a *attacher) finishLine() {
	a.pendingCR = false
	if a.line != "" {
		fmt.Fprintln(a.o.out)
		a.line = ""
	}
}

// endLine 切换到其他输出，恢复流式文本时重新标注来源。
func (a *attacher) endLine() {
	if a.line == assistantPrefix {
		a.finishLine()
		a.flushBtw()
	}
	a.finishLine()
	a.lastPrefix = ""
}

// ---- 输入 ----

// input 处理一行输入；quit 为真表示用户要求退出。
func (a *attacher) input(ctx context.Context, conn *wsConn, line string) (bool, error) {
	line = strings.TrimSpace(line)
	if line == "" {
		if a.state == string(apigen.ThreadStateWorking) && a.queuedCount > 0 && a.plan == nil {
			if a.latestPending().frame == nil {
				return false, a.stop(ctx, conn, "abort_and_deliver_queue")
			}
		}
		return false, nil
	}
	switch line {
	case "/quit":
		a.endLine()
		return true, nil
	case "/abort":
		return false, a.stop(ctx, conn, "abort")
	}
	if ask := a.latestPending(); ask.frame != nil {
		if ask.desktop {
			fmt.Fprintln(a.o.errw, desktopAskHint)
			return false, nil
		}
		resp, err := uiprompt.AnswerText(ask.frame, line)
		switch {
		case errors.Is(err, uiprompt.ErrNeedOption):
			fmt.Fprintf(a.o.errw, "请输入选项编号（1-%d）\n", len(uiprompt.Describe(ask.frame, uiprompt.Labels{}).Options))
			return false, nil
		case errors.Is(err, uiprompt.ErrUnsupported):
			fmt.Fprintln(a.o.errw, "这个请求无法在命令行作答，请在 Web 端处理")
			return false, nil
		case err != nil:
			fmt.Fprintf(a.o.errw, "无法作答: %v\n", err)
			return false, nil
		}
		a.answered = a.pendOrder[len(a.pendOrder)-1]
		return false, conn.send(ctx, map[string]any{"type": "ui.response", "threadId": a.o.threadID, "frame": resp})
	}
	if a.plan != nil {
		var p planProposal
		_ = json.Unmarshal(a.plan, &p)
		frame, hint := planAnswer(p, line)
		if hint != "" {
			fmt.Fprintln(a.o.errw, hint)
			return false, nil
		}
		return false, a.cmd(ctx, conn, frame)
	}
	if line == "." {
		return false, a.cmd(ctx, conn, map[string]any{"type": "resume"})
	}
	if strings.HasPrefix(line, "!!") {
		cmd := strings.TrimSpace(line[2:])
		if cmd == "" {
			return false, nil
		}
		return false, a.cmd(ctx, conn, map[string]any{"type": "bash", "command": cmd, "excludeFromContext": true})
	}
	if strings.HasPrefix(line, "!") {
		cmd := strings.TrimSpace(line[1:])
		if cmd == "" {
			return false, nil
		}
		return false, a.cmd(ctx, conn, map[string]any{"type": "bash", "command": cmd})
	}
	if pyLen := attachPythonPrefixLen(line); pyLen > 0 {
		code := strings.TrimSpace(line[pyLen:])
		if code == "" {
			return false, nil
		}
		frame := map[string]any{"type": "eval", "language": "python", "code": code}
		if pyLen == 2 {
			frame["excludeFromContext"] = true
		}
		return false, a.cmd(ctx, conn, frame)
	}
	if strings.HasPrefix(line, "?") && !strings.HasPrefix(line, "??") {
		if q := strings.TrimSpace(line[1:]); q != "" {
			return false, a.cmd(ctx, conn, map[string]any{"type": "btw", "question": q})
		}
		return false, nil
	}
	if strings.HasPrefix(line, "->") || strings.HasPrefix(line, "=>") {
		if body := strings.TrimSpace(line[2:]); body != "" {
			return false, a.cmd(ctx, conn, map[string]any{"type": "follow_up", "message": body})
		}
		return false, nil
	}
	send := a.o.send
	for _, mode := range attachSends {
		if body, ok := strings.CutPrefix(line, "/"+mode+" "); ok && strings.TrimSpace(body) != "" {
			send, line = mode, strings.TrimSpace(body)
			break
		}
	}
	// 斜杠命令只有 prompt 才执行，不能旁问
	if send == "aside" && !strings.HasPrefix(line, "/") {
		// 主任务没在跑、或在等回答时，控制面按普通消息发
		return false, a.cmd(ctx, conn, map[string]any{"type": "steer", "message": line, "orynAside": true})
	}
	behavior := "steer"
	if send == "queue" {
		behavior = "followUp"
	}
	return false, a.cmd(ctx, conn, map[string]any{"type": "prompt", "message": line, "streamingBehavior": behavior})
}

// attachSends 是 --send 的取值，也是单条消息的前缀（/aside、/steer、/queue）。
var attachSends = []string{"aside", "steer", "queue"}

// showAside 打印一条旁问的结果：答完或没答完时一次，之后去向变了再写一行。
func (a *attacher) showAside(v apigen.ThreadAside) {
	if v.ID == "" || v.Status == apigen.ThreadAsideStatusRunning || a.asides[v.ID] == v.Handling {
		return
	}
	first := a.asides[v.ID] == ""
	a.asides[v.ID] = v.Handling
	a.endLine()
	if first && v.Answer != "" {
		fmt.Fprintf(a.o.out, "[旁问] %s\n", attachText(v.Answer))
	}
	fmt.Fprintf(a.o.out, "[旁问] %s\n", asideNotes[v.Handling])
}

var asideNotes = map[apigen.ThreadAsideHandling]string{
	apigen.ThreadAsideHandlingNone:     "没有转给主任务；要它照做，用 /steer <内容> 再发",
	apigen.ThreadAsideHandlingSending:  "正在转给主任务",
	apigen.ThreadAsideHandlingSent:     "已转给主任务",
	apigen.ThreadAsideHandlingOriginal: "没答完，原话已转给主任务",
	apigen.ThreadAsideHandlingReturned: "没答完，也没有转给主任务；原话在网页的输入框上方",
	apigen.ThreadAsideHandlingSteered:  "已改成引导，转给主任务",
}

// attachPythonPrefixLen 识别 `$ ` / `$$ ` Python 前缀（必须紧跟空白，避免误判 `$HOME`）。
func attachPythonPrefixLen(s string) int {
	if len(s) < 2 || s[0] != '$' {
		return 0
	}
	n := 1
	if s[1] == '$' {
		n = 2
	}
	if len(s) <= n {
		return 0
	}
	switch s[n] {
	case ' ', '\t', '\n', '\r':
		return n
	}
	return 0
}
func (a *attacher) cmd(ctx context.Context, conn *wsConn, frame map[string]any) error {
	a.cmdSeq++
	id := "attach-" + strconv.Itoa(a.cmdSeq)
	switch frame["type"] {
	case "btw":
		if a.o.json {
			a.unconfirmed[id] = true
			break
		}
		if a.questions == nil {
			a.questions = make(map[string]string)
		}
		a.questions[id] = frame["question"].(string)
	case "prompt", "steer", "follow_up", "bash", "eval":
		a.unconfirmed[id] = true
	}
	return conn.send(ctx, map[string]any{"type": "cmd", "threadId": a.o.threadID, "id": id, "frame": frame})
}

// ---- --exit-on-idle ----

func (a *attacher) setState(s string) {
	if s == "" {
		return
	}
	a.state = s
	if s == string(apigen.ThreadStateWorking) || s == string(apigen.ThreadStateProvisioning) {
		a.turnSeen = true
	}
}

func (a *attacher) settled() bool {
	switch apigen.ThreadState(a.state) {
	case apigen.ThreadStateIdle, apigen.ThreadStateAwaitingInput, apigen.ThreadStateError:
		return true
	}
	return false
}

func (a *attacher) exitCode() int {
	switch apigen.ThreadState(a.state) {
	case apigen.ThreadStateAwaitingInput:
		return exitAttachAwaiting
	case apigen.ThreadStateError:
		return exitAttachError
	}
	return 0
}

// checkExit：--exit-on-idle 时，见过一个回合（working / agent_start）且补发完成后线程进入 idle / awaiting_input /
// error 即退出；已报提交但尚未入库的条目再等至多 attachCommitWait，保证管道输出里有该回合的最后一条消息。
func (a *attacher) checkExit() (int, bool, error) {
	if !a.o.exitOnIdle || !a.turnSeen || !a.backfilled || !a.settled() || a.waitingBtw() {
		a.settleAt = time.Time{}
		return 0, false, nil
	}
	if len(a.awaiting) == 0 {
		return a.exitCode(), true, nil
	}
	if a.settleAt.IsZero() {
		a.settleAt = time.Now().Add(attachCommitWait)
	}
	return 0, false, nil
}

// ---- 命令 ----

var threadAttachOpts struct {
	tail                           int
	all, noInput, json, exitOnIdle bool
	send                           string
}

var threadAttachCmd = &cobra.Command{
	Use:   "attach <id>",
	Short: "挂到线程上查看输出、发送消息、回答提问或审批计划；不标记已读",
	Long: "退出码（--exit-on-idle）：见到一个回合结束后，线程 idle → 0、awaiting_input → 3、error → 4。\n" +
		"输入：每行一条；有待答请求时作为作答（编号或文字）；有待审批的计划时输入编号或选项名批准，\n" +
		"\"save <路径>\" 保存计划（相对路径按 agent 工作目录解析），其它文字作为修改意见发回；否则是消息。/abort 中断，/quit 退出；\n" +
		"输入「? 问题」单独提问，不转给主任务。回答按编号显示，主任务正在写的行会先写完。\n" +
		"agent 工作时，终端里输入的消息默认旁问：马上得到回答，不打断主任务，每条多一次模型请求；是要求的话会转给主任务。\n" +
		"--send 可以改成引导或排队，单条用 /aside、/steer、/queue 开头；管道输入默认仍是引导。\n" +
		"终端上 EOF 或 Ctrl-C 退出（agent 继续），管道输入结束后继续查看。",
	Args: cobra.ExactArgs(1),
	Run: func(cmd *cobra.Command, args []string) {
		if inOrb() {
			fmt.Fprintln(os.Stderr, "oryn:", errUnavailableInOrb("thread attach"))
			os.Exit(2)
		}
		c, err := newClient()
		if err != nil {
			fmt.Fprintln(os.Stderr, "oryn:", err)
			os.Exit(1)
		}
		o := threadAttachOpts
		if o.send != "" && !slices.Contains(attachSends, o.send) {
			fmt.Fprintln(os.Stderr, "oryn: --send 只能是 "+strings.Join(attachSends, "、"))
			os.Exit(2)
		}
		opts := attachOpts{
			threadID: args[0], tail: o.tail, json: o.json, exitOnIdle: o.exitOnIdle, send: o.send,
			out: os.Stdout, errw: os.Stderr, tty: isTerminal(os.Stdout),
			dial: func(ctx context.Context) (*wsConn, error) { return dialWS(ctx, c) },
		}
		if o.all {
			opts.tail = -1
		}
		if !o.noInput {
			switch {
			case isTerminal(os.Stdin):
				opts.in = os.Stdin
				opts.send = cmp.Or(opts.send, "aside")
			case isPipe(os.Stdin):
				opts.in, opts.pipeIn = os.Stdin, true
			}
		}
		ctx, stop := signal.NotifyContext(cmd.Context(), os.Interrupt, syscall.SIGTERM)
		defer stop()
		code, err := runAttach(ctx, opts)
		if err != nil {
			fmt.Fprintln(os.Stderr, "oryn:", err)
			if code == 0 {
				code = 1
			}
		}
		exitIfNot0(code)
	},
}

// isTerminal 报告 f 是否是字符设备（终端）。
func isTerminal(f *os.File) bool {
	fi, err := f.Stat()
	return err == nil && fi.Mode()&os.ModeCharDevice != 0
}

// isPipe 报告 f 是否是管道（FIFO）。
func isPipe(f *os.File) bool {
	fi, err := f.Stat()
	return err == nil && fi.Mode()&os.ModeNamedPipe != 0
}

func init() {
	f := threadAttachCmd.Flags()
	f.IntVar(&threadAttachOpts.tail, "tail", 10, "先打印活动分支上最近 N 条消息（0 = 不打印）")
	f.BoolVar(&threadAttachOpts.all, "all", false, "先打印全部消息")
	f.BoolVar(&threadAttachOpts.noInput, "no-input", false, "不读取输入")
	f.StringVar(&threadAttachOpts.send, "send", "", "agent 工作时消息怎样发：aside 旁问（终端里的默认值）、steer 引导（管道输入的默认值）、queue 排队")
	f.BoolVar(&threadAttachOpts.json, "json", false, "把该线程的 thread.snapshot / entries / frame / ui.resolved / plan.resolved 原样逐行输出（NDJSON）")
	f.BoolVar(&threadAttachOpts.exitOnIdle, "exit-on-idle", false, "回合结束后退出（idle 0 / awaiting_input 3 / error 4）")
	threadCmd.AddCommand(threadAttachCmd)
}
