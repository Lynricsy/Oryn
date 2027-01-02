package threads

import (
	"bytes"
	"context"
	"encoding/json"
	"time"

	"github.com/Lynricsy/Oryn/internal/apigen"
)

// 提问的作答只有交到发起它的 agent 进程才算受理：orbd 确认读入那一行之前请求保持待答，不广播 ui.resolved，也不给作答方成功的回执。
// 环境突然死掉后 orb 还会显示就绪一阵子，这时写给它（或排着等它）的作答随进程一起作废：新进程不认识旧的请求 id。
//
//	等着写出 → 写给了眼下的 agent 流 → orbd 确认读入：受理
//	等着写出超过 answerWait 还没有流：撤回，作答方可以重新提交
//	进程先结束：没有送达
//
// 途中只有内存里的这一份，受理了的记下键（uianswers.go），重启后仍按第一次的结果答复。控制面重启后客户端用同一个键
// 重发；请求还没由 orbd 重放时先等着，重放了再写，核对完仍没有就是已经结束：可能已经交到，只说无法确认，不再下发。
//
// 客户端等不到回执时不能当作没送达：先用原来的键核对（CheckUIResponse）。没收到过的明确答复，之后迟到的原件也不再受理。

const (
	// CodeAnswerUndelivered 表示作答没有送达、之后也不会再送：提问若还在，可以重新提交。
	CodeAnswerUndelivered = "answer_undelivered"
	// CodeAnswerUnconfirmed 表示无法确认这次作答有没有被收下：提问已经结束，或到时限仍没有确认。
	CodeAnswerUnconfirmed = "answer_unconfirmed"
	// defaultAnswerWait 是作答等 agent 流的时限，短于客户端等回执的 20 秒：客户端总能先拿到明确的结果。
	defaultAnswerWait = 15 * time.Second
	// answerReplyWait 是没有实时连接可以补发结果的入口（通知、Telegram）等回执的上限。
	answerReplyWait = 20 * time.Second
)

func errAnswerUndelivered() error {
	return errf(CodeAnswerUndelivered, "the answer was not delivered: the thread's agent could not be reached")
}

func errAnswerUnconfirmed() error {
	return errf(CodeAnswerUnconfirmed, "whether the answer was received is unknown")
}

// goneAnswerLocked 答复提问已经不在时用 key 交来（或核对）的作答：就是答掉它的那次返回 nil，被别的作答答掉的是 ErrUIResolved，
// 没有人作答就结束的是 ErrUIExpired；不知道它怎么结束的（进程没了、控制面重启过），也就不知道这次有没有交到。调用方持有 t.mu。
func (t *thread) goneAnswerLocked(id, key string) error {
	by, ok := t.answered.by(id)
	switch {
	case t.answered.ended(id):
		return ErrUIExpired
	case ok && key != "" && by == key:
		return nil
	case ok:
		return ErrUIResolved
	case key == "" && !t.answered.unsure(id):
		return ErrUIResolved
	}
	return errAnswerUnconfirmed()
}

// CheckUIResponse 核对用 key 交过的作答到了哪一步，不下发：受理了返回 nil，途中的等它的结论；没收到过、提问还在的是
// answer_undelivered，此后迟到的原件也不再受理；提问已经不在、查不出来的是 answer_unconfirmed。
func (s *Service) CheckUIResponse(ctx context.Context, threadID, key string, frame json.RawMessage) (wait func(context.Context) error, err error) {
	typ, id, ok := RouteSideChannel(frame)
	if !ok || typ != "extension_ui_response" || !keyPattern.MatchString(key) {
		return nil, errf(RouteInvalidFrame, "check needs an extension_ui_response with an id and a key")
	}
	t, err := s.get(ctx, threadID)
	if err != nil {
		return nil, err
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if d := t.answering[id]; d != nil && d.key == key {
		return d.wait, nil
	}
	if !t.live.HasUI(id) {
		return noWait, t.goneAnswerLocked(id, key)
	}
	t.voided.add(id, key)
	return nil, errAnswerUndelivered()
}

// uiDelivery 是一次还没有结果的作答；字段由 t.mu 保护，err 在 done 关闭之后可读。
type uiDelivery struct {
	id, key string
	// frame 原样交给 agent 流，orbd 确认读入时按它的首字节地址对上命令日志里的那一行。
	frame        []byte
	sent         bool
	heldID       string // 第一次交给流前必须落库的暂存标识。
	firstAttempt bool   // 从 held 首次认领的作答，重放时没等到请求就确定没有交过。
	// waking 表示还没等到环境就绪；deadline 是环境就绪之后等 agent 流的截止时间，从就绪（登记时已就绪则从登记）算起。
	waking   bool
	deadline time.Time
	timer    *time.Timer
	done     chan struct{}
	err      error
}

func (d *uiDelivery) wait(ctx context.Context) error {
	select {
	case <-d.done:
		return d.err
	case <-ctx.Done():
		return ctx.Err()
	}
}

// same 报告这是不是同一次作答：键相同，或（没带键的重发）内容一字不差。
func (d *uiDelivery) same(key string, frame []byte) bool {
	return key != "" && d.key == key || bytes.Equal(d.frame, frame)
}

// holdAnswerLocked 登记一次作答并立即尝试写出。调用方持有 t.mu。
func (s *Service) holdAnswerLocked(t *thread, id, key string, frame json.RawMessage, heldID string, replay bool) *uiDelivery {
	d := &uiDelivery{id: id, key: key, frame: bytes.Clone(frame), done: make(chan struct{}), heldID: heldID, firstAttempt: heldID != "" && !replay}
	if t.answering == nil {
		t.answering = map[string]*uiDelivery{}
	}
	t.answering[id] = d
	d.waking = s.orbState(t.orbID) != orbStateReady
	d.deadline = time.Now().Add(s.answerWait)
	d.timer = time.AfterFunc(s.answerWait, func() { s.expireAnswer(t, d) })
	s.flushAnswersLocked(t)
	return d
}

// startAnswerWaitLocked 在环境就绪时给等着它的作答从头计时。调用方持有 t.mu。
func (s *Service) startAnswerWaitLocked(t *thread) {
	for _, d := range t.answering {
		if d.waking {
			d.startWait(s.answerWait)
		}
	}
}

func (d *uiDelivery) startWait(wait time.Duration) {
	d.waking = false
	d.deadline = time.Now().Add(wait)
	d.timer.Reset(wait)
}

// expireAnswer 撤回过了截止时间还没写出的作答。环境正在恢复的继续等；写出了的不能撤回，等 orbd 确认或进程结束。
func (s *Service) expireAnswer(t *thread, d *uiDelivery) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.answering[d.id] != d {
		return
	}
	st := s.orbState(t.orbID)
	left := time.Until(d.deadline)
	switch {
	case d.sent:
		d.timer.Reset(s.answerWait)
	case st != orbStateReady && !orbGoingDown(st):
		d.waking = true
		d.timer.Reset(s.answerWait)
	case st == orbStateReady && d.waking: // 状态缓存已是就绪，就绪事件还没轮到这条线程
		d.startWait(s.answerWait)
	case st == orbStateReady && left > 0: // 就绪前就到点、刚轮到的那一次
		d.timer.Reset(left)
	default:
		s.settleAnswerLocked(t, d, errAnswerUndelivered())
	}
}

// flushAnswersLocked 把等着的作答写给 agent 流，不等它就绪：扩展的 session_start 可能正等着作答才能就绪（OD1）。
// 请求还没重放的留着等。调用方持有 t.mu。
func (s *Service) flushAnswersLocked(t *thread) {
	if len(t.answering) == 0 || t.agent == nil || orbSuspended(s.orbState(t.orbID)) {
		return
	}
	for _, d := range t.answering {
		if d.sent || !t.live.HasUI(d.id) {
			continue
		}
		if d.heldID != "" {
			// 先提交再交给写循环。标记与实际写出之间退出也要按不确定处理。
			n, err := s.st.Q.MarkHeldAttempt(s.ctx, d.heldID)
			if err != nil || n != 1 {
				s.settleAnswerLocked(t, d, errAnswerUndelivered())
				continue
			}
			d.heldID = ""
		}
		if !t.agent.send(d.frame) {
			continue
		}
		d.sent = true
		if t.agent.tx == nil { // 不编号的流没有确认
			s.settleAnswerLocked(t, d, nil)
		}
	}
}

// answersReadLocked 受理 orbd 确认读入的作答；lines 是刚从命令日志里去掉的行。调用方持有 t.mu。
func (s *Service) answersReadLocked(t *thread, lines [][]byte) {
	for _, line := range lines {
		if d := t.answerOf(line); d != nil {
			s.settleAnswerLocked(t, d, nil)
		}
	}
}

// answerOf 返回以 line 这一行写出的作答，没有时为 nil。调用方持有 t.mu。
func (t *thread) answerOf(line []byte) *uiDelivery {
	for _, d := range t.answering {
		if &d.frame[0] == &line[0] {
			return d
		}
	}
	return nil
}

// failAnswersLocked 在进程结束时结束写给它、或等着写给它的作答：写出了而没等到确认的，不知道它结束前有没有收到。调用方持有 t.mu。
func (s *Service) failAnswersLocked(t *thread) {
	for _, d := range t.answering {
		if d.sent {
			t.answered.doubt(d.id)
			s.settleAnswerLocked(t, d, errAnswerUnconfirmed())
		} else {
			s.settleAnswerLocked(t, d, errAnswerUndelivered())
		}
	}
}

// reconcileAnswersLocked 在重新同步之后结束请求没有重现的作答：可能是断开前已经交到的这一份，也可能是在别处答掉的。
// 调用方持有 t.mu。
func (s *Service) reconcileAnswersLocked(t *thread) {
	for _, d := range t.answering {
		if !t.live.HasUI(d.id) {
			if d.firstAttempt && !d.sent {
				s.settleAnswerLocked(t, d, ErrUIExpired)
				continue
			}
			t.answered.doubt(d.id)
			s.settleAnswerLocked(t, d, errAnswerUnconfirmed())
		}
	}
}

// settleAnswerLocked 给一次作答下结论；err 为 nil 时受理：移除请求并广播。调用方持有 t.mu。
func (s *Service) settleAnswerLocked(t *thread, d *uiDelivery, err error) {
	delete(t.answering, d.id)
	d.timer.Stop()
	if err == nil {
		// 先记 omfg 的保存位置选择：要读仍待答的请求帧（标题、选项）
		noteOmfgChoiceLocked(t, d.id, d.frame)
		s.recordAnswerLocked(t, d.id, d.key)
		t.live.ResolveUI(d.id)
		s.out().UIResolved(t.id, d.id)
		s.obs.Load().inputResolved(t.id, d.id, apigen.ResolutionAnswered)
		s.recompute(s.ctx, t)
	}
	d.err = err
	close(d.done)
}

// awaitingReplay 报告 orbd 还可能重放这条线程的待答请求：重新同步没有完成，而进程没有确定不在。调用方持有 t.mu。
func (s *Service) awaitingReplay(t *thread) bool {
	return t.unsynced && t.agentStatus != apigen.AgentStatusExited && !orbGoingDown(s.orbState(t.orbID))
}

// orynDeniesKey 是主人拒绝审批时附的说明上那条审批的 id：说明先送到、拒绝随后交。审批已经不在时不受理（ErrUIResolved），
// 免得别处已经批了，这里还留下一句「不要做」。写给 Core 之前去掉。
const orynDeniesKey = "orynDenies"

func deniesOf(frame []byte) string {
	if !bytes.Contains(frame, []byte(`"`+orynDeniesKey+`"`)) {
		return ""
	}
	var f struct {
		ID string `json:"orynDenies"`
	}
	_ = json.Unmarshal(frame, &f)
	return f.ID
}

// awaitsAnswerLocked 报告请求还等着作答：还挂着，也没有一份作答正在送。调用方持有 t.mu。
func (t *thread) awaitsAnswerLocked(id string) bool {
	return t.live.HasUI(id) && t.answering[id] == nil
}
