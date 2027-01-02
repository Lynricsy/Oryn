package threads

import (
	"cmp"
	"context"
	"crypto/rand"
	"encoding/json"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Lynricsy/Oryn/internal/apigen"
)

// 当前回合的标识，与人、助手发起的停止的核对。
//
// 停止请求必须带上发起时看到的回合标识（orynTurn），只对那个回合生效：上一条刚结束、排队的下一条刚开始时，或请求迟到、
// 断线后补发时，都不会停到别的回合。核对分两层：控制面先比一次，帧里带着标识交给 Core，Core 在真正中止的同一刻再比一次
// （oryn-core 的 modes/rpc/oryn-turn.ts）。普通停止缺标识就拒绝；额度接续期间旧客户端的处理见 stopRecoveryLocked。
//
// 标识由 Core 发放（oryn_turn 帧、get_state.orynTurn）。旧 Core 不发，也不核对：控制面按同样的规则自己编一个，只用来告诉
// 用户现在在跑哪一条；停止一律回 stop_unverifiable，由用户当场确认后换一张票强制停止（StopTicket）。强制停止只在换票的
// 那条连接上有效、只发一次、forceStopTTL 后作废，断线不补发。
//
// 控制面自己发起的中止（权限收紧、限额、归档、任务时限等，originAuto）不经过这里。

const (
	orynTurnKey  = "orynTurn"
	orynForceKey = "orynForce"
	// forceStopTTL 是强制停止的票从签发到写进 agent 流的时限。
	forceStopTTL = 5 * time.Second
	// turnTextMax 是回合摘要（开启它的那条输入）的字数上限。
	turnTextMax = 120
)

// 停止被拒绝的错误码（另有 CodeTurnChanged、CodeAgentUnavailable）。
const (
	CodeTurnRequired     = "turn_required"     // 请求没带回合标识
	CodeTurnEnded        = "turn_ended"        // 那个回合已经结束，现在没有回合在跑
	CodeStopUnverifiable = "stop_unverifiable" // agent 不能核对，要用户当场确认
	CodeStopExpired      = "stop_expired"      // 强制停止的票不存在、已用过、过期，或不是这条连接的
)

// activeTurn 是线程当前的回合；id 为空表示没有。
type activeTurn struct {
	id   string
	text string // 开启它的输入，给用户辨认用
	// core 为真表示标识由 Core 发放：中止命令带上它时 Core 会核对。
	core bool
	// continues 非空表示没有回合在跑，但目标或循环（goal / loop）的下一轮已经排好；after 是它自动接着的那个回合：针对那个
	// 回合的停止到这时还算数，由 Core 取消下一轮。
	continues, after string
	// last 是上一个回合的摘要（只在 id 为空时有）。
	last string
	// hasInput 为真表示已有输入开始执行（只用于控制面自己编的标识）：再来一条就是下一个回合。
	hasInput bool
	// was 是 Core 报出标识之前控制面给这个回合编的那个：带着它的停止说的就是这个回合。
	was string
	// first 为真表示证实了开启它的是线程的首条消息：之前没有别的回合。
	first bool
}

// turnGuess 是还没着落的自编标识：新进程的第一条写出时，还不知道它的 Core 发不发标识。Core 不发的，标识照用、停止要用户确认；发的，
// 等那条输入开始执行时对上正文，才认定 Core 的回合就是它（activeTurn.was），对不上就当作换了回合。这期间带着它的停止先不写给 agent，
// 有着落时再核对一次：写早了会不带标识地停掉别的，或让还在准备的那条无声作废。
type turnGuess struct {
	id, sha string
	stops   [][]byte
	// skipped 为真表示等着的时候 Core 报过排好的自动续跑，没有采用。
	skipped bool
}

// stopBind 是一条停止绑定的回合；force 为真表示 Core 不核对、由用户确认过，到 until 为止有效。
type stopBind struct {
	turn  string
	force bool
	until time.Time
	// by 是下发它的协调者；零值时按命令的来源记。
	by Stopper
	// noted 是写出时替它记下的中止者：agent 答复没有中止时撤掉。
	noted Stopper
}

type stopTicket struct {
	conn, turn string
	until      time.Time
}

func errTurnRequired() error {
	return errf(CodeTurnRequired, "没有停止：这个页面或程序的版本太旧，没有说明要停的是哪一条；请刷新页面，或升级 CLI / App 后再试。"+
		"Nothing was stopped: this client is outdated and did not say which turn to stop; refresh the page, or upgrade the CLI / app, and try again.")
}

type connKey struct{}

// WithConn 标明 ctx 属于哪条客户端连接（强制停止的票只在签发它的连接上有效）。
func WithConn(ctx context.Context, conn string) context.Context {
	return context.WithValue(ctx, connKey{}, conn)
}

// takeStop 从中止命令上取下回合标识与强制停止的票。
func takeStop(frame json.RawMessage) (turn, ticket string, out json.RawMessage, err error) {
	var m map[string]json.RawMessage
	if err := json.Unmarshal(frame, &m); err != nil {
		return "", "", nil, errf(RouteInvalidFrame, err.Error())
	}
	for key, dst := range map[string]*string{orynTurnKey: &turn, orynForceKey: &ticket} {
		if raw, ok := m[key]; ok {
			if json.Unmarshal(raw, dst) != nil {
				return "", "", nil, errf(RouteInvalidFrame, key+" must be a string")
			}
			delete(m, key)
		}
	}
	out, err = json.Marshal(m)
	return turn, ticket, out, err
}

func withTurn(frame []byte, turn string) ([]byte, error) {
	var m map[string]json.RawMessage
	if err := json.Unmarshal(frame, &m); err != nil {
		return nil, err
	}
	m[orynTurnKey], _ = json.Marshal(turn)
	return json.Marshal(m)
}

// StopTicket 为 turn 签发一张强制停止的票：用户在 conn 上看着这个回合确认「仍然停止」时调用。回合已经换了、或 agent 能
// 核对（用不着强制）时拒绝。
func (s *Service) StopTicket(ctx context.Context, threadID, conn, turn string) (string, time.Duration, error) {
	if turn == "" {
		return "", 0, errTurnRequired()
	}
	t, err := s.get(ctx, threadID)
	if err != nil {
		return "", 0, err
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if err := s.matchTurnLocked(t, turn); err != nil {
		return "", 0, err
	}
	if t.turn.core || t.turnGuess != nil {
		return "", 0, errf("invalid", "this agent can check which turn to stop; send a normal stop")
	}
	id := rand.Text()
	t.stopTicket = &stopTicket{conn: conn, turn: turn, until: time.Now().Add(forceStopTTL)}
	t.stopTicketID = id
	return id, forceStopTTL, nil
}

// admitStopLocked 受理一条停止：核对回合，返回要登记在命令上的绑定。调用方持有 t.mu。
func (s *Service) admitStopLocked(ctx context.Context, t *thread, turn, ticket string) (*stopBind, error) {
	if ticket != "" {
		tk := t.stopTicket
		valid := tk != nil && ticket == t.stopTicketID && tk.turn == turn && tk.conn == ctx.Value(connKey{}) && time.Now().Before(tk.until)
		t.stopTicket, t.stopTicketID = nil, ""
		if !valid {
			return nil, errf(CodeStopExpired, "nothing was stopped: the confirmation is no longer valid; confirm again")
		}
		b := &stopBind{turn: turn, force: true, until: tk.until}
		if err := s.checkStopLocked(t, b); err != nil {
			return nil, err
		}
		if !s.canDispatchLocked(t) {
			return nil, errAgentUnreachable()
		}
		return b, nil
	}
	if turn == "" {
		return nil, errTurnRequired()
	}
	b := &stopBind{turn: turn}
	if err := s.matchTurnLocked(t, turn); err != nil {
		return nil, err
	}
	if !t.turn.core && !t.guessedLocked(turn) {
		return nil, errf(CodeStopUnverifiable, "nothing was stopped: this environment was created before the upgrade and cannot check which turn to stop; confirm to stop whatever is running now")
	}
	return b, nil
}

func errTurnUnknown() error {
	return errf(CodeAgentUnavailable, "the thread is working, but it is not known yet on which turn; nothing was stopped, try again in a moment")
}

func errAgentUnreachable() error {
	return errf(CodeAgentUnavailable, "the thread's agent cannot be reached right now; nothing was stopped")
}

// guessedLocked 报告 turn 是不是还没着落的自编标识。调用方持有 t.mu。
func (t *thread) guessedLocked(turn string) bool { return t.turnGuess != nil && turn == t.turnGuess.id }

// matchTurnLocked 核对 turn 仍是当前回合。调用方持有 t.mu。
func (s *Service) matchTurnLocked(t *thread, turn string) error {
	if t.turn.after != "" && turn == t.turn.after || t.turn.was != "" && turn == t.turn.was || t.guessedLocked(turn) {
		return nil
	}
	switch t.turn.id {
	case turn:
		return nil
	case "":
		if t.unsynced {
			return errTurnUnknown() // 控制面刚重启、流刚断过：不能说它已经结束
		}
		return errf(CodeTurnEnded, "the turn to stop has already ended; nothing was stopped")
	}
	return errf(CodeTurnChanged, "the turn to stop has already ended and another one is running now; nothing was stopped")
}

// checkStopLocked 在停止写到 agent 流之前再核对一次：受理之后可能排过队、等过附件。调用方持有 t.mu。
func (s *Service) checkStopLocked(t *thread, b *stopBind) error {
	if err := s.matchTurnLocked(t, b.turn); err != nil {
		return err
	}
	if b.force {
		if t.unsynced {
			return errAgentUnreachable()
		}
		if !time.Now().Before(b.until) {
			return errf(CodeStopExpired, "nothing was stopped: the confirmation expired before it reached the agent; confirm again")
		}
	} else if !t.turn.core {
		return errf(CodeStopUnverifiable, "nothing was stopped: this environment cannot check which turn to stop")
	}
	return nil
}

// canDispatchLocked 报告命令此刻能否直接写到 agent 流（与 enqueueLocked 的判据相同）。调用方持有 t.mu。
func (s *Service) canDispatchLocked(t *thread) bool {
	return !t.stopping && t.agentReady() && !orbSuspended(s.orbState(t.orbID)) && !t.forkPending && t.forkEntry == ""
}

// refusedStop 报告应答是不是「回合不对、没有中止」。
func refusedStop(p *pendingCmd, frame []byte) bool {
	if p.stop == nil {
		return false
	}
	var r struct {
		Success bool   `json:"success"`
		Code    string `json:"code"`
	}
	_ = json.Unmarshal(frame, &r)
	return !r.Success && (r.Code == CodeTurnChanged || r.Code == CodeTurnEnded)
}

// undoStopLocked 撤掉没有中止成的停止留下的中止者记录。调用方持有 t.mu。
func (s *Service) undoStopLocked(t *thread, p *pendingCmd) {
	if by := p.stop.noted; by != (Stopper{}) {
		t.stops = slices.DeleteFunc(t.stops, func(st Stopper) bool { return st == by })
	}
}

// RunningTurn 返回线程当前的回合；没有时为 nil。
func (s *Service) RunningTurn(ctx context.Context, threadID string) (*apigen.RunningTurn, error) {
	t, err := s.get(ctx, threadID)
	if err != nil {
		return nil, err
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if turn := t.runningTurn(); turn != nil || !t.stoppableLocked() || !t.live.working && len(t.waitingLocked()) > 0 {
		return turn, nil
	}
	return nil, errTurnUnknown()
}

// StopByAssistant 替全局助手中止 turn 这个回合，等 agent 答复后返回；不是当前回合、或 agent 不能核对时什么也不停。
// cancelled 非空表示没有回合在跑，取消的是目标或循环（goal / loop）排好的下一轮。
func (s *Service) StopByAssistant(ctx context.Context, threadID, turn string) (cancelled string, err error) {
	frame, _ := json.Marshal(map[string]string{"type": "abort", orynTurnKey: turn})
	ch := make(chan json.RawMessage, 1)
	if _, err := s.command(ctx, threadID, frame, func(resp json.RawMessage) { ch <- resp }, originAssistant, autoInfo{}); err != nil {
		return "", err
	}
	wait := time.NewTimer(s.cfg.CallTimeout)
	defer wait.Stop()
	select {
	case resp := <-ch:
		var r struct {
			Success bool      `json:"success"`
			Code    string    `json:"code"`
			Error   string    `json:"error"`
			Data    abortData `json:"data"`
		}
		_ = json.Unmarshal(resp, &r)
		if r.Success {
			return r.Data.Cancelled, nil
		}
		if r.Code == "" {
			r.Code = "agent_error"
		}
		return "", errf(r.Code, r.Error)
	case <-wait.C:
		return "", errf("timeout", "the agent did not confirm the stop in time; it only applies to that turn, so it is safe to try again")
	case <-ctx.Done():
		return "", ctx.Err()
	}
}

// abortData 是 abort 应答的 data。
type abortData struct {
	Cancelled string `json:"orynCancelled"`
}

// onceOnly 报告这条命令是不是只对发出的那一刻有效：强制停止与停掉重试隔着断线再送到，停的可能已是下一轮。
func (p *pendingCmd) onceOnly() bool {
	// 自动恢复由持久记录核对后至多补发一次，流重连不能自行重排。
	return p.stop != nil && p.stop.force || p.cmdType == cmdAbortRetry || p.cmdType == "retry" && p.origin == originAuto
}

// expireOnceLocked 处理重连时要重发的命令：只对当时有效的（onceOnly）不补发，换成一条 Core 不认识的命令——占住它在命令计数里的位置，
// 应答是失败。调用方持有 t.mu。
func expireOnceLocked(t *thread, resend [][]byte) {
	for i, line := range resend {
		_, id, ok := frameHeader(line)
		if !ok || id == "" {
			continue
		}
		if p := t.pending[id]; p != nil && p.onceOnly() {
			resend[i], _ = json.Marshal(map[string]string{"id": id, "type": "oryn_stop_expired"})
		}
	}
}

// ---- 回合的起止 ----

// setTurnLocked 换当前回合并推给订阅的客户端。调用方持有 t.mu。
func (s *Service) setTurnLocked(t *thread, next activeTurn) {
	before := t.runningTurn()
	t.turn = next
	s.pushTurnLocked(t, before)
}

// pushTurnLocked 在当前回合与 before 不同时推给订阅的客户端。调用方持有 t.mu。
func (s *Service) pushTurnLocked(t *thread, before *apigen.RunningTurn) {
	after := t.runningTurn()
	if before == nil && after == nil || before != nil && after != nil && sameTurn(*before, *after) {
		return
	}
	s.out().Turn(t.id, after)
}

func sameTurn(a, b apigen.RunningTurn) bool {
	return a.ID == b.ID && a.Text == b.Text && a.Verifiable == b.Verifiable && deref(a.Continues) == deref(b.Continues) && deref(a.First) == deref(b.First)
}

// runningTurn 是给客户端看的当前回合；没有时为 nil。
func (t *thread) runningTurn() *apigen.RunningTurn {
	if t.turn.id == "" {
		return nil
	}
	turn := &apigen.RunningTurn{ID: t.turn.id, Text: t.turn.text, Verifiable: t.turn.core || t.turnGuess != nil}
	if t.turn.first {
		turn.First = new(true)
	}
	if t.turn.continues != "" {
		turn.Continues = new(apigen.RunningTurnContinues(t.turn.continues))
	}
	return turn
}

// openTurnLocked 用控制面自己编的标识开始一个回合：Core 不发标识，或还不知道它发不发。sha 是开启它的命令的正文。调用方持有 t.mu。
func (s *Service) openTurnLocked(t *thread, next activeTurn, sha string) {
	id := s.turnPrefix + strconv.FormatUint(s.nextTurn.Add(1), 10)
	old := t.turnGuess
	t.turnGuess = nil
	if !t.turnKnown {
		t.turnGuess = &turnGuess{id: id, sha: sha}
	}
	next.id = id
	s.setTurnLocked(t, next)
	s.releaseStopsLocked(t, old)
}

// knowTurnsLocked 记下 Core 发不发标识。不发的，自编的标识就是定下来的。调用方持有 t.mu。
func (s *Service) knowTurnsLocked(t *thread, core bool) {
	t.turnKnown, t.turnCore = true, core
	if !core {
		s.dropGuessLocked(t)
	}
}

// dropGuessLocked 放弃还没着落的自编标识，等着它的停止按现在的回合重新核对。调用方持有 t.mu。
func (s *Service) dropGuessLocked(t *thread) {
	old := t.turnGuess
	if old == nil {
		return
	}
	before := t.runningTurn()
	t.turnGuess = nil
	s.pushTurnLocked(t, before) // 能不能核对变了
	s.releaseStopsLocked(t, old)
}

// placeGuessLocked 在一条输入开始执行之后（它的 message_end：Core 换回合的帧在此之前已经到了）判定自编的标识：正文是开启它的那条的，
// Core 现在的回合就是它。调用方持有 t.mu。
func (s *Service) placeGuessLocked(t *thread, line []byte) {
	if t.turnGuess == nil || !t.turn.core || t.turn.continues != "" {
		return
	}
	if slices.Contains(userTextShas(line), t.turnGuess.sha) {
		t.turn.was = t.turnGuess.id
	}
	s.dropGuessLocked(t)
}

// holdStopLocked 暂存一条要停的回合还没着落的停止，返回真表示先不写给 agent。调用方持有 t.mu。
func (t *thread) holdStopLocked(p *pendingCmd, frame []byte) bool {
	if p.stop.force || !t.guessedLocked(p.stop.turn) {
		return false
	}
	t.turnGuess.stops = append(t.turnGuess.stops, frame)
	return true
}

func (s *Service) releaseStopsLocked(t *thread, g *turnGuess) {
	if g == nil {
		return
	}
	for _, frame := range g.stops {
		if _, id, _ := frameHeader(frame); t.pending[id] != nil {
			s.dispatchLocked(t, frame)
		}
	}
}

// turnFrameLocked 按 agent 的帧推进当前回合；返回真表示这一帧只给控制面看。调用方持有 t.mu。
func (s *Service) turnFrameLocked(t *thread, typ string, line []byte) bool {
	switch typ {
	case "oryn_turn":
		var f struct {
			Turn *string  `json:"turn"`
			Next nextTurn `json:"next"`
		}
		_ = json.Unmarshal(line, &f)
		s.knowTurnsLocked(t, true)
		t.turnFrames++
		s.coreTurnLocked(t, derefStr(f.Turn), f.Next)
		return true
	case "message_start":
		in, ok := parseTurnInput(line)
		if !ok {
			return false
		}
		switch next := t.turn; {
		case t.turnCore: // 换不换回合由 Core 说了算
			return false
		case next.id == "" || in.starts && next.hasInput:
			s.openTurnLocked(t, activeTurn{text: in.text}, "")
		case next.text == "":
			next.text = in.text
			s.setTurnLocked(t, next)
		}
		t.turn.hasInput = t.turn.hasInput || in.starts
	case "message_end":
		// Core 换回合的 oryn_turn 紧跟在那条输入的 message_start 之后：到 message_end 才能把摘要记给新回合
		if !t.turnCore || t.turn.id == "" || t.turn.text != "" && t.turnGuess == nil && t.firstSha == "" {
			return false
		}
		if in, ok := parseTurnInput(line); ok {
			next := t.turn
			next.text = cmp.Or(next.text, in.text)
			if t.firstSha != "" && next.core && next.continues == "" && slices.Contains(userTextShas(line), t.firstSha) {
				next.first, t.firstSha = true, ""
			}
			s.setTurnLocked(t, next)
			s.placeGuessLocked(t, line)
		}
	case "agent_start":
		if !t.turnCore && t.turn.id == "" {
			s.openTurnLocked(t, activeTurn{}, "")
		}
	case "agent_end":
		if !t.turnCore && !t.live.working {
			s.setTurnLocked(t, activeTurn{})
		}
	}
	return false
}

// nextTurn 是 Core 报的、排好还没开始的自动续跑。
type nextTurn struct{ ID, Kind, After string }

// coreTurnLocked 采用 Core 报的回合。调用方持有 t.mu。
func (s *Service) coreTurnLocked(t *thread, id string, next nextTurn) {
	last := t.turn.last
	if t.turn.id != "" {
		last = t.turn.text
	}
	if id == "" && t.turnGuess != nil {
		if !t.turn.core { // 写出的那条还没开始执行，这份状态比它早
			t.turnGuess.skipped = t.turnGuess.skipped || next.ID != ""
			return
		}
		defer s.dropGuessLocked(t) // Core 的回合结束了，那条也没有对上
	}
	if t.turn.core && t.turn.continues == "" && id != t.turn.id {
		t.firstSha = "" // 首条没有对上就换了回合：之后再对上的也不是首个
	}
	switch {
	case id == "" && next.ID != "":
		s.setTurnLocked(t, activeTurn{id: next.ID, text: last, core: true, continues: next.Kind, after: next.After})
	case id == "":
		s.setTurnLocked(t, activeTurn{last: last})
	case id != t.turn.id:
		next := activeTurn{id: id, core: true}
		if !t.turn.core && !t.turn.hasInput {
			next.text = t.turn.text // 刚写出、还没开始执行的那条（beginTurnLocked）
		} else if t.turn.continues != "" {
			next.text = t.turn.text // 自动续跑的还是同一个目标或循环；它的输入是系统提示，不给用户看
		}
		s.setTurnLocked(t, next)
	}
}

// syncTurnLocked 按 get_state 对齐当前回合：重连、控制面重启之后靠它知道现在跑的是哪一个。调用方持有 t.mu。
func (s *Service) syncTurnLocked(t *thread, state json.RawMessage) {
	var st struct {
		IsStreaming *bool           `json:"isStreaming"`
		Turn        json.RawMessage `json:"orynTurn"`
		Next        nextTurn        `json:"orynNext"`
	}
	if json.Unmarshal(state, &st) != nil {
		return
	}
	if len(st.Turn) > 0 {
		var id *string
		_ = json.Unmarshal(st.Turn, &id)
		s.knowTurnsLocked(t, true)
		if id == nil && st.Next.ID == "" && !t.turn.core && !t.turn.hasInput && t.turnGuess == nil {
			// 刚写出的那条还没开始执行，这份状态比它早：摘要留给随后的 oryn_turn
			s.setTurnLocked(t, activeTurn{text: t.turn.text})
			return
		}
		s.coreTurnLocked(t, derefStr(id), st.Next)
		return
	}
	s.knowTurnsLocked(t, false)
	switch streaming := st.IsStreaming != nil && *st.IsStreaming; {
	case streaming && t.turn.id == "":
		s.openTurnLocked(t, activeTurn{}, "")
	case !streaming && !t.live.working:
		s.setTurnLocked(t, activeTurn{})
	}
}

// loseTurnLocked 在丢帧或进程结束后忘掉自己编的标识：缺口里可能换过回合，等 get_state 重新开始。Core 发的留着，由 Core
// 核对；进程结束（ended）时一并清空。调用方持有 t.mu。
func (s *Service) loseTurnLocked(t *thread, ended bool) {
	if ended {
		t.turnCore, t.turnKnown = false, false
	}
	if ended || !t.turn.core {
		s.setTurnLocked(t, activeTurn{})
	}
	t.firstSha = ""
	s.dropGuessLocked(t)
}

// beginTurnLocked 在开启回合的命令写给 agent 时记下它的摘要：准备阶段（agent_start 之前的压缩等）也看得到在跑哪一条。
// Core 自己发标识时等它的 oryn_turn，旧 Core 或还不知道时就编一个。first 为真表示它是线程的首条消息、第一次写出。调用方持有 t.mu。
func (s *Service) beginTurnLocked(t *thread, frame []byte, first bool) {
	var f struct {
		Message string `json:"message"`
	}
	_ = json.Unmarshal(frame, &f)
	sha := textSha(strings.TrimSpace(f.Message))
	if first {
		t.firstSha = sha
	}
	if t.turn.id != "" && t.turn.continues == "" {
		return
	}
	if text := turnText(f.Message); t.turnCore {
		t.turn.text = text
	} else {
		s.openTurnLocked(t, activeTurn{text: text, first: first}, sha)
	}
}

// abandonTurnLocked 处理没有引起执行的命令（失败、本地处理）：beginTurnLocked 记下的作废。Core 发了标识的由它收回。
// 调用方持有 t.mu。
func (s *Service) abandonTurnLocked(t *thread) {
	if t.turn.core {
		return
	}
	g := t.turnGuess
	s.setTurnLocked(t, activeTurn{})
	s.dropGuessLocked(t)
	if g != nil && g.skipped {
		s.refreshStateLocked(t)
	}
}

type startedInput struct {
	text string
	// starts 为真表示它是用户的下一条输入；插话、系统注入、agent 来源的消息并入当前回合（规则同 oryn-turn.ts）。
	starts bool
}

func parseTurnInput(line []byte) (startedInput, bool) {
	var f struct {
		Message struct {
			Role, Attribution   string
			Steering, Synthetic bool
			Content             json.RawMessage
		} `json:"message"`
	}
	if json.Unmarshal(line, &f) != nil || f.Message.Role != "user" && f.Message.Role != "custom" {
		return startedInput{}, false
	}
	m := f.Message
	return startedInput{
		text:   turnText(contentText(m.Content)),
		starts: !m.Steering && !m.Synthetic && (m.Role == "user" || m.Attribution == "user"),
	}, true
}

func contentText(raw json.RawMessage) string {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s
	}
	var blocks []struct{ Type, Text string }
	_ = json.Unmarshal(raw, &blocks)
	for _, b := range blocks {
		if b.Type == "text" && strings.TrimSpace(b.Text) != "" {
			return b.Text
		}
	}
	return ""
}

// turnText 把一条输入压成一行摘要：去掉控制面追加的附件块、改稿块，合并空白，截到 turnTextMax 字。
func turnText(s string) string {
	if i := strings.Index(s, "<oryn-"); i >= 0 {
		s = s[:i]
	}
	s = strings.Join(strings.Fields(s), " ")
	if r := []rune(s); len(r) > turnTextMax {
		return string(r[:turnTextMax]) + "…"
	}
	return s
}

// asQueuedPrompt 把暂持的「中断并发送」改成普通的后续消息：放出来时原来的回合早已结束，不能再去中断那时正在跑的。
func asQueuedPrompt(frame json.RawMessage) (json.RawMessage, error) {
	return setFrameKeys(frame, map[string]any{"type": "prompt", "streamingBehavior": "followUp"})
}
