package threads

import (
	"bytes"
	"encoding/json"
	"sort"
	"strconv"
	"time"
)

// 线程状态（全端统一枚举，见计划 C4）。
const (
	StateProvisioning  = "provisioning"
	StateAwaitingInput = "awaiting_input"
	StateWorking       = "working"
	StateError         = "error"
	StateIdle          = "idle"
)

// pendingMethods 是需要用户作答、进入 pendingUi 槽的 extension_ui_request 方法
// （`askDialog` / `form` 是 set_ask_dialog{enabled, form} 开启后 ask 工具与表单的请求形态；
// `searchSelect` 要 set_ask_dialog{searchSelect} 才发出，Oryn 不开，不在这里）。
var pendingMethods = map[string]bool{"select": true, "confirm": true, "input": true, "editor": true, "ask": true, "askDialog": true, "form": true}

// displayMethods 是只做展示、按 key 覆盖的 extension_ui_request 方法（扩展的页脚状态行与编辑器上下方的小部件）。
// 它们不待答，但重新订阅的客户端需要当前值：按 key 保留最新帧，空内容即删除。
var displayMethods = map[string]bool{"setStatus": true, "setWidget": true}

// doneToolsCap 是记住的已完成工具调用 id 数：迟到帧紧跟在 toolResult 条目之后到达，只需覆盖最近的一批。
const doneToolsCap = 256

// ingestedCap 是记住的最近已入库主会话条目 id 数：提交帧晚于条目到达时据此立即清除，只需覆盖最近的一批。
const ingestedCap = 256

// askTool 是 Core 向主人提问的工具名。
const askTool = "ask"

type toolSlot struct {
	seq    int // 首次出现的顺序，快照按此排序
	name   string
	at     time.Time // 开始执行的时刻
	start  json.RawMessage
	update json.RawMessage
	stream json.RawMessage
	end    json.RawMessage
}

// fromAsk 判断表单请求是不是正在执行的 ask 工具发出的：Core 把调用参数里的 html 原样放进请求帧。
func (l *Live) fromAsk(frame json.RawMessage) bool {
	var req struct {
		Method string `json:"method"`
		HTML   string `json:"html"`
		// 只有扩展自己的表单可以取消
		Declinable bool `json:"declinable"`
	}
	if json.Unmarshal(frame, &req) != nil || req.Method != "form" || req.HTML == "" || req.Declinable {
		return false
	}
	for _, slot := range l.tools {
		if slot.name != askTool || slot.end != nil {
			continue
		}
		var start struct {
			Args struct {
				HTML string `json:"html"`
			} `json:"args"`
		}
		if json.Unmarshal(slot.start, &start) == nil && start.Args.HTML == req.HTML {
			return true
		}
	}
	return false
}

type uiSlot struct {
	seq   int
	frame json.RawMessage
}

// subSlot 是一个子 agent 的最新帧。Core 的子 agent 帧把字段放在 `payload` 里：lifecycle 的 id 在
// `payload.id`，progress 的在 `payload.progress.id`；`index` 只是该 agent 在自己那次 task 调用里的序号，
// 嵌套派发的子 agent 也从 0 编号，不能当键。
type subSlot struct {
	seq        int // 首次出现的顺序，快照按此排序
	frame      json.RawMessage
	parentTool string // 派发它的 task 工具调用 id（嵌套时属于上级子 agent 的会话）
	parentID   string // 嵌套派发时上级子 agent 的 id；根上为空
}

type subagentPayload struct {
	ID               string `json:"id"`
	Agent            string `json:"agent"`
	Description      string `json:"description"`
	Status           string `json:"status"` // lifecycle：started / completed / failed / aborted
	ParentToolCallID string `json:"parentToolCallId"`
	ParentSubagentID string `json:"parentSubagentId"`
	Progress         struct {
		ID                string `json:"id"`
		Agent             string `json:"agent"`
		Description       string `json:"description"`
		Status            string `json:"status"` // pending / running / completed / failed / aborted
		LastIntent        string `json:"lastIntent"`
		CurrentToolIntent string `json:"currentToolIntent"`
	} `json:"progress"`
}

// Live 是单个线程的实时缓冲：只保存尚未被已提交条目覆盖的在途帧，以及推导线程状态所需的标志。
// 非并发安全，由调用方加锁。
type Live struct {
	seq int

	openMessage []json.RawMessage
	openID      string // openMessage 的 messageId
	openEntry   string // 提交帧（oryn_entry_committed）报的条目 id（"" = 还没报）
	// ingested / ingestedOrder 是最近已入库的主会话条目 id（按入库顺序，至多 ingestedCap 个）：
	// 条目先于提交帧到达时，提交帧据此立即清除在途消息。条目通道不受帧缺口影响，Reset 不清。
	ingested      map[string]struct{}
	ingestedOrder []string

	// tools 的槽位只由 tool_execution_start 开：没有槽位时的 update / stream / end 一律丢弃。它们属于已被 toolResult
	// 清除的调用（后台任务的调用立即返回，任务却按原 toolCallId 继续推进度，可持续几十分钟），或 Reset 丢掉 start 的调用；
	// 重建出的槽位等不到下一条 toolResult，会以「运行中」一直留在快照里，直到 agent 进程结束。
	tools map[string]*toolSlot
	// doneTools / doneOrder 是最近已被 toolResult 条目清除的工具调用（按清除顺序，至多 doneToolsCap 个）：
	// 帧与条目经不同通道到达，晚于 toolResult 条目的 start 不得重开槽位。
	doneTools map[string]struct{}
	doneOrder []string
	// asks 是最近一条 assistant 消息里还没答完的提问（ask 调用的 id）：从消息写完起算，不等它开始执行（见 CutInSafe）。
	asks map[string]struct{}
	// batch 是写完的 assistant 消息数：每条消息的工具调用是一批。
	batch     int
	subagents map[string]*subSlot // 子 agent id → 最新帧
	// roster 是尚未结束的子 agent（侧栏的 Thread.subagents，见 subagents.go）。与 subagents 不同，父 task 调用的结果
	// 入库时不清：后台派发的调用立即返回，子 agent 却还在跑；终态的 lifecycle 帧才移出。
	roster    map[string]*rosterSlot
	pendingUI map[string]uiSlot
	displays  map[string]uiSlot // 方法 + key → 最新的 setStatus / setWidget 帧

	PlanProposal json.RawMessage
	Queue        json.RawMessage
	// ComposerPrediction 是最近一次 oryn_composer_prediction 帧的 choices（空表示没有预测），进快照供迟到的客户端显示。
	ComposerPrediction []string
	State              json.RawMessage

	agentEverReady   bool
	working          bool
	promptError      bool
	restartExhausted bool
	// crashed：agent 在回合中途崩溃、这一轮被中断且没有自动续跑（Thread.error 的 agent_crashed）；下一个 agent_start 清除。
	crashed      bool
	pendingAsync bool
	// idlePlan 是 Core 最近报的空闲压缩计划；idleCompactingSince 是它最近一次转为 compacting 的时刻。
	idlePlan            idlePlan
	idleCompactingSince time.Time
}

// idlePlan 是 Core（rpc-ui）报的空闲压缩计划（session_settled / oryn_idle_maintenance 帧与 get_state 的
// idleMaintenance）：compactionAt 是压缩到点的 epoch 毫秒（0 = 没有排），compacting 表示空闲压缩正在执行。
type idlePlan struct {
	CompactionAt int64 `json:"compactionAt"`
	Compacting   bool  `json:"compacting"`
}

const (
	// idleHoldGrace 是到点之后再挡多久：Core 到点即开始压缩并推 compacting，这段覆盖帧在途与定时器的抖动；
	// Core 再也不报（进程已不在）时也只多挡这么久。
	idleHoldGrace = 2 * time.Minute
	// idleHoldMaxAhead 是认可的最远计划：Core 的空闲压缩延迟至多 1 小时（1h 缓存约 54 分钟），更远的当作异常值不挡。
	idleHoldMaxAhead = 61 * time.Minute
	// idleCompactingMax 是压缩进行中最多挡多久，防 Core 漏报结束。
	idleCompactingMax = 15 * time.Minute
)

// setIdlePlan 记录 Core 报的空闲压缩计划。
func (l *Live) setIdlePlan(p idlePlan) {
	if p.Compacting && !l.idlePlan.Compacting {
		l.idleCompactingSince = time.Now()
	}
	l.idlePlan = p
}

// MaintenanceHeld 报告空闲压缩计划是否要求暂不冻结：压缩正在执行，或已排好、尚未到点（含 idleHoldGrace）。
// 1h 缓存过期前的那次压缩要在 orb 醒着时执行；冻结会让它错过缓存，解冻后 Core 也不会再冷压缩。
func (l *Live) MaintenanceHeld(now time.Time) bool {
	if l.idlePlan.Compacting && now.Sub(l.idleCompactingSince) < idleCompactingMax {
		return true
	}
	if l.idlePlan.CompactionAt == 0 {
		return false
	}
	due := time.UnixMilli(l.idlePlan.CompactionAt)
	return now.Before(due.Add(idleHoldGrace)) && due.Sub(now) <= idleHoldMaxAhead
}

// NewLive 返回空缓冲。
func NewLive() *Live {
	return &Live{
		tools:     map[string]*toolSlot{},
		doneTools: map[string]struct{}{},
		subagents: map[string]*subSlot{},
		roster:    map[string]*rosterSlot{},
		pendingUI: map[string]uiSlot{},
		displays:  map[string]uiSlot{},
		ingested:  map[string]struct{}{},
	}
}

// frameHead 是帧里实时缓冲关心的字段。
type frameHead struct {
	Type        string            `json:"type"`
	ID          string            `json:"id"`
	Method      string            `json:"method"`
	TargetID    string            `json:"targetId"`
	ToolCallID  string            `json:"toolCallId"`
	ToolName    string            `json:"toolName"`
	Status      string            `json:"status"`
	IsTerminal  *bool             `json:"isTerminal"`
	Payload     json.RawMessage   `json:"payload"`
	StatusKey   string            `json:"statusKey"`
	StatusText  string            `json:"statusText"`
	WidgetKey   string            `json:"widgetKey"`
	WidgetLines []json.RawMessage `json:"widgetLines"`
	MessageID   string            `json:"messageId"`
	EntryID     string            `json:"entryId"`
	subagent    *subagentPayload
}

type messageHead struct {
	Role       string `json:"role"`
	ToolCallID string `json:"toolCallId"`
}

// Effect 描述一帧对外可见的副作用，供线程服务决定是否刷新状态 / 广播。
type Effect struct {
	// UIResolved 为被 cancel 撤销的 pendingUi id。
	UIResolved string
	// UIRequested 为本帧新加入 pendingUi 的请求 id（已存在的 id 重复到达不算）。
	UIRequested string
	// PlanProposed 为真表示本帧是 plan_proposal 且此前没有未决提案。
	PlanProposed bool
	// RefreshState 为真时应向 agent 发 get_state 刷新 State。
	RefreshState bool
	// AgentActivity 为真表示 agent 有活动（用于 orb 空闲计时）。
	AgentActivity bool
	// Settled 为真表示收到 session_settled。
	Settled bool
}

// orynAtKey 是控制面加在帧顶层的时刻（毫秒）：只加在页面要据此走表的帧上，随实时缓冲一起重放，因此刷新、重连、
// 换设备看到的是同一个起点。
const orynAtKey = "orynAt"

// stampFrame 给要走表的帧记上收到的时刻：工具开始、待答请求、思考块的开始与结束。其余帧原样返回。
func stampFrame(frame json.RawMessage, h *frameHead, now int64) json.RawMessage {
	if h == nil {
		return frame
	}
	switch h.Type {
	case "tool_execution_start":
	case "extension_ui_request":
		if !pendingMethods[h.Method] {
			return frame
		}
	case "message_update":
		// 增量帧很密，不为它们再解码一次
		if !bytes.Contains(frame, []byte(`"thinking_start"`)) && !bytes.Contains(frame, []byte(`"thinking_end"`)) {
			return frame
		}
	default:
		return frame
	}
	end := bytes.LastIndexByte(frame, '}')
	out := make([]byte, 0, len(frame)+len(`,"":`)+len(orynAtKey)+20)
	out = append(out, frame[:end]...)
	out = append(out, `,"`+orynAtKey+`":`...)
	out = strconv.AppendInt(out, now, 10)
	return append(out, frame[end:]...)
}

func decodeLiveFrame(frame json.RawMessage) *frameHead {
	var h frameHead
	if json.Unmarshal(frame, &h) != nil {
		return nil
	}
	if h.Type == "subagent_lifecycle" || h.Type == "subagent_progress" {
		var p subagentPayload
		if json.Unmarshal(h.Payload, &p) == nil {
			h.subagent = &p
		}
	}
	return &h
}

// ApplyFrame 处理一条 omp 逻辑帧（response 帧不应传入）。
func (l *Live) ApplyFrame(frame json.RawMessage) Effect {
	return l.applyFrame(frame, decodeLiveFrame(frame))
}

func (l *Live) applyFrame(frame json.RawMessage, h *frameHead) Effect {
	if h == nil {
		return Effect{}
	}
	l.seq++
	eff := Effect{AgentActivity: true}
	switch h.Type {
	case "message_start":
		l.openMessage = []json.RawMessage{frame}
		l.openID, l.openEntry = h.MessageID, ""
	case "message_update":
		if l.openMessage != nil {
			l.openMessage = append(l.openMessage, frame)
		}
	case "message_end":
		if len(l.openMessage) > 0 {
			// message_end 已携带完整消息，折叠掉中间成百上千条 message_update 增量帧，
			// 避免迟到订阅者的 Snapshot.Agent.Live 膨胀至数 MB。
			l.openMessage = []json.RawMessage{l.openMessage[0], frame}
		}
		l.noteAsks(frame)
	case "oryn_entry_committed":
		// 紧跟 message_end，不单独算活动
		eff.AgentActivity = false
		if h.MessageID == "" || h.EntryID == "" || l.openMessage == nil || h.MessageID != l.openID {
			break // 那条消息已被顶替或被 Reset 丢弃
		}
		if _, ok := l.ingested[h.EntryID]; ok {
			l.clearMessage()
			break
		}
		// 条目还没入库：记下映射，并让本帧随在途消息带给迟到的订阅者
		l.openEntry = h.EntryID
		l.openMessage = append(l.openMessage, frame)
	case "tool_execution_start", "tool_execution_update", "tool_stream_update", "tool_execution_end":
		// todo 清单只在 get_state 里：回合中途改了清单也要刷新，否则回合内（重新）订阅的客户端拿到的快照 state
		// 还是上次刷新（多为上一回合结束）时的旧清单，待办面板显示为空或过时，直到回合结束
		if h.Type == "tool_execution_end" && h.ToolName == "todo" {
			eff.RefreshState = true
		}
		if h.ToolCallID == "" {
			break
		}
		if h.Type == "tool_execution_end" {
			delete(l.asks, h.ToolCallID)
		}
		t := l.tools[h.ToolCallID]
		if t == nil {
			if h.Type != "tool_execution_start" {
				break
			}
			if _, done := l.doneTools[h.ToolCallID]; done {
				break
			}
			t = &toolSlot{seq: l.seq, name: h.ToolName, at: time.Now()}
			l.tools[h.ToolCallID] = t
		}
		switch h.Type {
		case "tool_execution_start":
			t.start = frame
		case "tool_execution_update":
			t.update = frame
		case "tool_stream_update":
			t.stream = frame
		case "tool_execution_end":
			t.end = frame
		}
	case "subagent_lifecycle", "subagent_progress":
		p := h.subagent
		if p == nil {
			break
		}
		id := p.ID
		if id == "" {
			id = p.Progress.ID
		}
		if id == "" {
			break
		}
		s := l.subagents[id]
		if s == nil {
			s = &subSlot{seq: l.seq}
			l.subagents[id] = s
		}
		s.frame = frame
		if p.ParentToolCallID != "" {
			s.parentTool = p.ParentToolCallID
		}
		if p.ParentSubagentID != "" {
			s.parentID = p.ParentSubagentID
		}
		l.noteSubagent(id, h.Type == "subagent_lifecycle", p)
	case "extension_ui_request":
		switch {
		case pendingMethods[h.Method] && h.ID != "":
			if _, ok := l.pendingUI[h.ID]; !ok {
				eff.UIRequested = h.ID
			}
			l.pendingUI[h.ID] = uiSlot{seq: l.seq, frame: frame}
		case h.Method == "cancel" && h.TargetID != "":
			if _, ok := l.pendingUI[h.TargetID]; ok {
				delete(l.pendingUI, h.TargetID)
				eff.UIResolved = h.TargetID
			}
		case displayMethods[h.Method]:
			// 与客户端一致：空的 statusText / widgetLines 表示移除该 key
			key, empty := h.Method+"\x00"+h.StatusKey, h.StatusText == ""
			if h.Method == "setWidget" {
				key, empty = h.Method+"\x00"+h.WidgetKey, len(h.WidgetLines) == 0
			}
			if empty {
				delete(l.displays, key)
			} else {
				l.displays[key] = uiSlot{seq: l.seq, frame: frame}
			}
		}
	case "plan_proposal":
		eff.PlanProposed = l.PlanProposal == nil
		l.PlanProposal = frame
	case "queue_update":
		l.Queue = frame
	case "oryn_composer_prediction":
		var p struct {
			Choices []string `json:"choices"`
		}
		if json.Unmarshal(frame, &p) == nil {
			l.ComposerPrediction = p.Choices
		}
	case "oryn_idle_maintenance":
		// Core（rpc-ui）报的空闲压缩计划变化：只是排程通知，不算 agent 活动。
		eff.AgentActivity = false
		var p idlePlan
		if json.Unmarshal(frame, &p) == nil {
			l.setIdlePlan(p)
		}
	case "agent_start":
		l.working = true
		l.promptError = false
		// 新回合让旧预测失效；Core 也会推撤回帧，这里不依赖它的先后。
		l.ComposerPrediction = nil
		// 新回合让本段的空闲压缩计划作废（Core 同样会推撤回帧）。
		l.setIdlePlan(idlePlan{})
	case "agent_end":
		if h.IsTerminal == nil || *h.IsTerminal {
			l.working = false
		}
		eff.RefreshState = true
	case "prompt_result":
		l.promptError = h.Status == "error"
	case "session_settled":
		eff.Settled = true
		// rpc-ui 的 Core 在同一帧里带上本段的空闲压缩计划：静止与计划同时生效，闸门不会先看到可冻结（缺省即无计划）。
		var settled struct {
			IdleMaintenance idlePlan `json:"idleMaintenance"`
		}
		_ = json.Unmarshal(frame, &settled)
		l.setIdlePlan(settled.IdleMaintenance)
		// session_settled 与 get_state.isSettled 同一判定：此刻已没有能再唤醒会话的后台任务。后台任务在回合之间
		// 结束（完成后结果被 await 消费、被 oryn_cancel_job 取消等）不会再有 state 帧，pendingAsync 在这里复位；
		// 再刷新一次 state，让快照里的 state 也跟上（只在此前判为有后台任务时，不给每个回合多加一次查询）。
		if l.pendingAsync {
			l.pendingAsync = false
			eff.RefreshState = true
		}
	case "model_changed", "thinking_level_changed", "goal_updated", "config_update", "todo_auto_clear":
		eff.RefreshState = true
	default:
		eff.AgentActivity = h.Type != "notice"
	}
	return eff
}

// ApplyEntry 处理一条已提交的会话条目，清除被它覆盖的在途帧。entryID 只对主会话文件的条目传入（子会话传 ""）：
// 在途消息由提交帧报的条目 id 接替，不再按 (role, timestamp) 猜。
func (l *Live) ApplyEntry(entryID, entryType string, payload json.RawMessage) {
	if entryID != "" {
		if _, ok := l.ingested[entryID]; !ok {
			l.ingested[entryID] = struct{}{}
			l.ingestedOrder = append(l.ingestedOrder, entryID)
			if len(l.ingestedOrder) > ingestedCap {
				delete(l.ingested, l.ingestedOrder[0])
				l.ingestedOrder = l.ingestedOrder[1:]
			}
		}
		if l.openEntry == entryID {
			l.clearMessage()
		}
	}
	if entryType != "message" {
		return
	}
	var e struct {
		Message messageHead `json:"message"`
	}
	if json.Unmarshal(payload, &e) != nil {
		return
	}
	if m := e.Message; m.Role == "toolResult" && m.ToolCallID != "" {
		l.clearTool(m.ToolCallID)
	}
}

// clearMessage 丢弃在途消息及其提交映射。
func (l *Live) clearMessage() {
	l.openMessage, l.openID, l.openEntry = nil, "", ""
}

// noteAsks 记下 assistant 消息里的提问。上一条消息的调用此时都已结束，整个换掉。
func (l *Live) noteAsks(frame json.RawMessage) {
	var f struct {
		Message struct {
			Role    string `json:"role"`
			Content []struct {
				Type string `json:"type"`
				ID   string `json:"id"`
				Name string `json:"name"`
			} `json:"content"`
		} `json:"message"`
	}
	// user 消息的 content 可以是字符串，解析失败时 Role 已取到或为空，都不是 assistant
	if _ = json.Unmarshal(frame, &f); f.Message.Role != "assistant" {
		return
	}
	l.asks = nil
	l.batch++
	for _, c := range f.Message.Content {
		if c.Type == "toolCall" && c.Name == askTool {
			if l.asks == nil {
				l.asks = map[string]struct{}{}
			}
			l.asks[c.ID] = struct{}{}
		}
	}
}

// cutInSettle 是一个工具跑了多久才算「还会再跑一会儿」。插话写到 Core 要时间，转眼就结束的工具赶不上：等插话到了，模型
// 已经在写下一条回复，那条回复提问就会被取消。
const cutInSettle = 300 * time.Millisecond

// CutInSafe 报告自动消息现在插话会不会打断 agent 的提问。Core 收到插话时，正在问的、以及这条插话被读到之前才问出的
// 提问都会被取消；插话只在一批工具调用结束时才被读到。所以只有这一批里没有没答完的提问、又有工具已经跑了一会儿时才
// 安全：模型还在写回复时，下一步可能就是提问。
func (l *Live) CutInSafe(now time.Time) bool {
	if len(l.asks) > 0 {
		return false
	}
	for _, t := range l.tools {
		if t.end == nil && t.name != askTool && now.Sub(t.at) >= cutInSettle {
			return true
		}
	}
	return false
}

func (l *Live) clearTool(id string) {
	delete(l.asks, id)
	delete(l.tools, id)
	if _, ok := l.doneTools[id]; !ok {
		l.doneTools[id] = struct{}{}
		l.doneOrder = append(l.doneOrder, id)
		if len(l.doneOrder) > doneToolsCap {
			delete(l.doneTools, l.doneOrder[0])
			l.doneOrder = l.doneOrder[1:]
		}
	}
	// 父工具结束时清掉它派发的子 agent，以及这些子 agent 再派发的各级下级（下级的 task 调用在子会话里，
	// 主会话不会有它们的 toolResult）
	gone := map[string]bool{}
	for sid, s := range l.subagents {
		if s.parentTool == id && s.parentID == "" {
			gone[sid] = true
		}
	}
	for changed := len(gone) > 0; changed; {
		changed = false
		for sid, s := range l.subagents {
			if !gone[sid] && gone[s.parentID] {
				gone[sid] = true
				changed = true
			}
		}
	}
	for sid := range gone {
		delete(l.subagents, sid)
	}
}

// HasUI 报告 UI 请求是否仍待答。
func (l *Live) HasUI(id string) bool {
	_, ok := l.pendingUI[id]
	return ok
}

// Seq 返回已处理的帧序号：单调递增，Reset 不归零。
func (l *Live) Seq() int { return l.seq }

// UIRequest 返回仍待答的 UI 请求帧及其到达时的帧序号。
func (l *Live) UIRequest(id string) (json.RawMessage, int, bool) {
	s, ok := l.pendingUI[id]
	return s.frame, s.seq, ok
}

// WidgetLines 返回 key 当前 setWidget 帧的 widgetLines；没有该 key 或行不全是字符串时 ok=false。
func (l *Live) WidgetLines(key string) ([]string, bool) {
	s, ok := l.displays["setWidget\x00"+key]
	if !ok {
		return nil, false
	}
	var w struct {
		WidgetLines []string `json:"widgetLines"`
	}
	if json.Unmarshal(s.frame, &w) != nil {
		return nil, false
	}
	return w.WidgetLines, true
}

// ResolveUI 移除一个待答 UI 请求；返回是否存在（用于「先到先得」）。
func (l *Live) ResolveUI(id string) bool {
	if _, ok := l.pendingUI[id]; !ok {
		return false
	}
	delete(l.pendingUI, id)
	return true
}

// PendingUIIDs 返回全部待答请求 id（无序）。
func (l *Live) PendingUIIDs() []string {
	out := make([]string, 0, len(l.pendingUI))
	for id := range l.pendingUI {
		out = append(out, id)
	}
	return out
}

// RunState 是 get_state 应答里与运行 / 静止判定相关的字段（缺失为 nil）。
type RunState struct {
	IsStreaming *bool `json:"isStreaming"`
	IsSettled   *bool `json:"isSettled"`
}

// SetState 记录最新 get_state 应答的 data，返回其中的运行 / 静止字段。
// 「回合进行中」只由 agent_start / agent_end 驱动，不看这里的 isStreaming：agent_end 之后的刷新可能在 omp 清掉
// isStreaming 之前作答，据此置 working 会让线程永远停在 working（之后没有帧再纠正）。漏掉 agent_start 只会发生在
// gap / 重启 / agent 重启，那时由线程服务按 thread.unsynced 以这份快照双向恢复。
func (l *Live) SetState(state json.RawMessage) RunState {
	l.State = state
	var s struct {
		HasPendingAsyncWork bool     `json:"hasPendingAsyncWork"`
		IdleMaintenance     idlePlan `json:"idleMaintenance"`
		RunState
	}
	_ = json.Unmarshal(state, &s)
	l.pendingAsync = s.HasPendingAsyncWork
	// 重连 / gap 后由这份快照恢复空闲压缩计划（没有该字段的 Core 即无计划）。
	l.setIdlePlan(s.IdleMaintenance)
	return s.RunState
}

// SetWorking 以权威快照（重新同步后的 get_state）覆盖「回合进行中」标志。
func (l *Live) SetWorking(w bool) { l.working = w }

// AgentReady 标记 agent 至少就绪过一次。
func (l *Live) AgentReady() { l.agentEverReady = true; l.restartExhausted = false }

// RestartExhausted 标记 agent 重启耗尽。
func (l *Live) RestartExhausted() { l.restartExhausted = true; l.working = false }

// SetCrashed 标记 / 清除「回合被 agent 崩溃打断、没有自动续跑」（见 crashresume.go）。
func (l *Live) SetCrashed(v bool) { l.crashed = v }

// Reset 丢弃全部在途帧（live.reset / agent 流丢帧 / agent 重启）；保留就绪与错误标志。展示类 UI 一并丢弃：agent 重启后
// 新进程从零开始；gap 后同一进程由 orbd 在新流上重放当前值（见 orbdrt pendingUI）。
func (l *Live) Reset() {
	l.clearMessage()
	l.tools = map[string]*toolSlot{}
	l.doneTools, l.doneOrder, l.asks = map[string]struct{}{}, nil, nil
	l.subagents = map[string]*subSlot{}
	l.roster = map[string]*rosterSlot{}
	l.pendingUI = map[string]uiSlot{}
	l.displays = map[string]uiSlot{}
	l.PlanProposal = nil
	l.ComposerPrediction = nil
	l.working = false
}

// ProcessEnded 在 Reset 之外再丢弃只属于旧进程的状态：后台任务随进程结束，之后不会再有 session_settled 或 get_state
// 来复位 pendingAsync；旧进程的 get_state 快照也不再成立，由下一个进程就绪后的 get_state 重新给出；Core 的排队项只在
// 旧进程内存里，随之消失，空闲的新进程也不会再发 queue_update 纠正（WS1-06）；空闲压缩的定时器同样随进程消失。
// agent 流丢帧是同一进程丢帧，不调用这里（gap 之后同一进程的 get_state 会重新同步，队列仍在）。
func (l *Live) ProcessEnded() {
	l.Reset()
	l.pendingAsync = false
	l.State = nil
	l.Queue = nil
	l.setIdlePlan(idlePlan{})
}

// Status 按 C4 规则推导线程状态。orbReady = orb 当前处于 ready；busy = 线程服务另有在途投递（回合即将开始，算 working）；
// host 是控制面发起的待答请求（thread.hostUI）。其中的控制面确认卡（cfm_：M19 确认卡、M42 守门人卡）不阻塞 agent：
// agent 在跑时线程是 working，回合结束后才因它们处于 awaiting_input（M42），这样卡亮着时也有 working → awaiting_input
// 的「回合结束」。agent 自己的待答请求、视图阻塞作答（vwa_，agent 的工具调用在等它）与计划提案仍优先于 working。
func (l *Live) Status(orbReady, busy bool, host map[string]json.RawMessage) string {
	switch {
	case !orbReady && !l.agentEverReady:
		return StateProvisioning
	case l.blocked(host):
		return StateAwaitingInput
	case l.working || l.pendingAsync:
		return StateWorking
	case len(l.pendingUI) > 0 && !busy:
		return StateAwaitingInput // 只剩确认卡
	case l.promptError || l.restartExhausted || l.crashed:
		return StateError
	case busy:
		return StateWorking
	}
	return StateIdle
}

// blocked 报告是否有阻塞 agent 的待答：计划提案，或 host 里控制面确认卡之外的待答请求。
func (l *Live) blocked(host map[string]json.RawMessage) bool {
	if l.PlanProposal != nil {
		return true
	}
	for id := range l.pendingUI {
		if !isHostCard(host, id) {
			return true
		}
	}
	return false
}

// cardsOnly 报告待答的是否只有控制面确认卡（至少一张、没有阻塞 agent 的待答）。
func (l *Live) cardsOnly(host map[string]json.RawMessage) bool {
	return len(l.pendingUI) > 0 && !l.blocked(host)
}

// Quiescent 表示没有待答 UI 与计划提案（停机前提之一）。
func (l *Live) Quiescent() bool { return len(l.pendingUI) == 0 && l.PlanProposal == nil && !l.working }

// PendingUI 按到达顺序返回待答请求帧。
func (l *Live) PendingUI() []json.RawMessage { return slotFrames(l.pendingUI) }

// DisplayUI 按到达顺序返回各 key 当前的 setStatus / setWidget 帧。
func (l *Live) DisplayUI() []json.RawMessage { return slotFrames(l.displays) }

func slotFrames(m map[string]uiSlot) []json.RawMessage {
	s := make([]uiSlot, 0, len(m))
	for _, v := range m {
		s = append(s, v)
	}
	sort.Slice(s, func(i, j int) bool { return s[i].seq < s[j].seq })
	out := make([]json.RawMessage, len(s))
	for i, v := range s {
		out[i] = v.frame
	}
	return out
}

// Subagents 按首次出现顺序返回各子 agent 的最新帧。
func (l *Live) Subagents() []json.RawMessage {
	slots := make([]*subSlot, 0, len(l.subagents))
	for _, s := range l.subagents {
		slots = append(slots, s)
	}
	sort.Slice(slots, func(i, j int) bool { return slots[i].seq < slots[j].seq })
	out := make([]json.RawMessage, len(slots))
	for i, s := range slots {
		out[i] = s.frame
	}
	return out
}

// LiveFrames 返回叠加层帧（在途消息全部帧 + 运行中工具的各槽），供迟到订阅者重放。
func (l *Live) LiveFrames() []json.RawMessage {
	out := append([]json.RawMessage(nil), l.openMessage...)
	ts := make([]*toolSlot, 0, len(l.tools))
	for _, t := range l.tools {
		ts = append(ts, t)
	}
	sort.Slice(ts, func(i, j int) bool { return ts[i].seq < ts[j].seq })
	for _, t := range ts {
		for _, f := range []json.RawMessage{t.start, t.update, t.stream, t.end} {
			if f != nil {
				out = append(out, f)
			}
		}
	}
	return out
}
