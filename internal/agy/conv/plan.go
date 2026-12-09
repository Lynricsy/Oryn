package conv

// State 是会话的状态（计划第 3 节）。
type State string

const (
	StateNone     State = "none"     // 没有会话也没有账本
	StateIdle     State = "idle"     // 没有进行中的回合
	StateRunning  State = "running"  // 正在向某次 HTTP 响应输出（同一个键上的请求串行，PlanTurn 不会见到）
	StateParked   State = "parked"   // 有挂起的工具调用，回合仍在 agy 里进行
	StateDetached State = "detached" // 挂起超时已取消本轮，等迟到的工具结果
	StateClosed   State = "closed"   // worker 已回收，账本在盘上
)

// PlanKind 是规划结果的大类。
type PlanKind string

const (
	PlanContinue PlanKind = "continue" // 续在现有会话上
	PlanRebuild  PlanKind = "rebuild"  // 关掉旧会话，新会话重放
)

// ContinueMode 是续接的三种方式。
type ContinueMode string

const (
	// ModePrompt：尾部是纯输入，发一条 session/prompt。
	ModePrompt ContinueMode = "prompt"
	// ModeRelease：挂起中，尾部以覆盖全部挂起调用的工具结果开头：先 steer（图片、大文本、结果之后的输入），
	// 再逐个放行 MCP 调用，同一个回合继续输出。
	ModeRelease ContinueMode = "release"
	// ModeLate：脱钩后，迟到结果文案 + 结果 + 尾部输入，另起一轮。
	ModeLate ContinueMode = "late"
)

// 重建原因。
const (
	ReasonNoSession     = "没有可续接的会话"
	ReasonDiverged      = "历史与账本不一致"
	ReasonNothingNew    = "请求没有新内容"
	ReasonPartialResult = "工具结果没有覆盖全部挂起调用"
	ReasonUnexpected    = "尾部有无法续接的消息"
)

// PlanInput 是 PlanTurn 的输入。
type PlanInput struct {
	Ledger   []Entry
	State    State
	Pending  []string // 挂起中的调用 id（parked / detached）
	Messages []Message
}

// Plan 是 PlanTurn 的结果。
type Plan struct {
	Kind   PlanKind
	Mode   ContinueMode // Kind 为 continue 时有效
	Reason string       // Kind 为 rebuild 时有效
	// Resume 为真时会话已回收（closed），先 session/resume 再续接。
	Resume bool
	// From 是新增区间的起点：Messages[From:] 是账本之外的新消息。
	From int
	// Results 是要放行（release）或作为迟到结果送入（late）的工具结果，按挂起顺序。
	Results []Message
	// Input 是工具结果之后的尾部输入（user 消息）。
	Input []Message
}

// PlanTurn 对账并决定这次请求怎样续接（照 Core 的 reconcile.ts 的 planTurn，加上挂起与脱钩两种状态）：
//   - 账本是请求消息的真前缀才可能续接；
//   - idle / closed：尾部全是输入 → prompt（closed 时先 resume）；
//   - parked：尾部以恰好覆盖全部挂起调用的工具结果开头、其后全是输入 → release；
//   - detached：同上 → late；
//   - 其余全部重建，包括只覆盖了一部分挂起调用的情况。
func PlanTurn(in PlanInput) Plan {
	rebuild := func(reason string) Plan { return Plan{Kind: PlanRebuild, Reason: reason} }
	if in.State == StateNone || in.State == StateRunning || len(in.Ledger) == 0 {
		return rebuild(ReasonNoSession)
	}
	if len(in.Messages) < len(in.Ledger) {
		return rebuild(ReasonDiverged)
	}
	for i, e := range in.Ledger {
		if !e.Holds(in.Messages[i]) {
			return rebuild(ReasonDiverged)
		}
	}
	from := len(in.Ledger)
	tail := in.Messages[from:]
	if len(tail) == 0 {
		return rebuild(ReasonNothingNew)
	}
	switch in.State {
	case StateIdle, StateClosed:
		if len(in.Pending) > 0 || !allInput(tail) {
			return rebuild(ReasonUnexpected)
		}
		return Plan{Kind: PlanContinue, Mode: ModePrompt, Resume: in.State == StateClosed, From: from, Input: tail}
	case StateParked, StateDetached:
		if len(in.Pending) == 0 {
			return rebuild(ReasonUnexpected)
		}
		n := 0
		for n < len(tail) && tail[n].Role == RoleTool {
			n++
		}
		results, ok := coverPending(tail[:n], in.Pending)
		if !ok {
			return rebuild(ReasonPartialResult)
		}
		if !allInput(tail[n:]) {
			return rebuild(ReasonUnexpected)
		}
		mode := ModeRelease
		if in.State == StateDetached {
			mode = ModeLate
		}
		return Plan{Kind: PlanContinue, Mode: mode, From: from, Results: results, Input: tail[n:]}
	}
	return rebuild(ReasonNoSession)
}

// coverPending 检查工具结果恰好覆盖全部挂起调用（每个一条、没有多余），按挂起顺序返回。
func coverPending(results []Message, pending []string) ([]Message, bool) {
	if len(results) != len(pending) {
		return nil, false
	}
	byID := make(map[string]Message, len(results))
	for _, m := range results {
		if _, dup := byID[m.ToolCallID]; dup {
			return nil, false
		}
		byID[m.ToolCallID] = m
	}
	out := make([]Message, 0, len(pending))
	for _, id := range pending {
		m, ok := byID[id]
		if !ok {
			return nil, false
		}
		out = append(out, m)
	}
	return out, true
}

// allInput 报告 msgs 是否全是可以直接作为 agy 输入的 user 消息。
func allInput(msgs []Message) bool {
	for _, m := range msgs {
		if m.Role != RoleUser {
			return false
		}
	}
	return true
}

// ToolNames 从 assistant 消息的工具调用里收集 call id → 工具名（OpenAI 的 tool 消息不带工具名）。
func ToolNames(msgs []Message) map[string]string {
	out := map[string]string{}
	for _, m := range msgs {
		if m.Role != RoleAssistant {
			continue
		}
		for _, c := range m.ToolCalls {
			out[c.ID] = c.Function.Name
		}
	}
	return out
}
