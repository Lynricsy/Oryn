package agy

import (
	"context"
	"errors"
	"strings"
	"time"

	"github.com/Lynricsy/Oryn/internal/agy/acp"
	"github.com/Lynricsy/Oryn/internal/agy/conv"
)

// outcome 是一次响应的结局。
type outcome struct {
	kind  outKind
	text  string         // 发给 omp 的正文（账本里 assistant 那一项）
	calls []*pendingCall // 发给 omp 的工具调用（挂起中）
}

type outKind int

const (
	outDone   outKind = iota // 回合结束，正常收尾
	outParked                // 发出工具调用，回合挂起
	outFailed                // 出错
	outGone                  // 客户端断开
)

// pump 把回合的事件写进这次响应，直到回合结束、工具调用归并窗口到期（挂起）、出错或客户端断开（计划第 3 节「一次响应何时结束」）。
func (s *session) pump(ctx context.Context, t *turn, out responder) outcome {
	var text strings.Builder
	var calls []*pendingCall
	var merge *time.Timer
	var mergeC <-chan time.Time
	defer func() {
		if merge != nil {
			merge.Stop()
		}
	}()
	emit := func(str string) {
		if str == "" {
			return
		}
		out.text(str)
		text.WriteString(str)
		s.produced()
	}
	flush := false
	for {
		s.mu.Lock()
		evs := t.events
		t.events = nil
		s.mu.Unlock()
		for _, ev := range evs {
			switch ev.kind {
			case evText:
				emit(t.filter.Push(ev.text))
			case evThought:
				emit(t.filter.Flush())
				out.thought(ev.text)
				s.produced()
			case evUsage:
				t.used = ev.used
			case evCall:
				emit(t.filter.Flush())
				calls = append(calls, ev.call)
				if mergeC == nil {
					merge = time.NewTimer(s.e.mergeWindow)
					mergeC = merge.C
				}
			case evDone:
				return s.endTurn(ctx, t, out, ev, emit, &text)
			}
		}
		if flush {
			live := calls[:0]
			for _, c := range calls {
				if c.ctx.Err() == nil {
					live = append(live, c)
				}
			}
			calls = live
			if len(calls) > 0 {
				return s.park(t, out, text.String(), calls)
			}
			flush, mergeC = false, nil
		}
		select {
		case <-t.wake:
		case <-mergeC:
			flush = true
		case <-ctx.Done():
			return outcome{kind: outGone}
		}
	}
}

// produced 记下当前会话产出过内容（持有 serial 的处理请求的 goroutine 调用）。
func (s *session) produced() {
	s.everProduced = true
	s.firstGenFails = 0
}

// park 发出归并好的工具调用并把回合挂起。
func (s *session) park(t *turn, out responder, text string, calls []*pendingCall) outcome {
	if rest := t.filter.Flush(); rest != "" {
		out.text(rest)
		text += rest
	}
	tok := s.stepUsage(t, nil, false)
	out.toolCalls(calls)
	out.finish("tool_calls", tok.Usage())
	s.mu.Lock()
	t.parked = true
	if !t.ended {
		t.armHoldLocked(s.e.hold)
	}
	s.mu.Unlock()
	return outcome{kind: outParked, text: text, calls: calls}
}

// endTurn 收尾结束了的回合：认出以通知行结尾的错误，映射 stopReason，报用量。
func (s *session) endTurn(ctx context.Context, t *turn, out responder, ev event, emit func(string), text *strings.Builder) outcome {
	s.mu.Lock()
	if s.turn == t {
		s.turn = nil
	}
	s.mu.Unlock()
	t.stop()
	var failure *conv.Classified
	reason := "stop"
	if ev.err != nil {
		if errors.Is(ev.err, context.Canceled) && ctx.Err() != nil {
			return outcome{kind: outGone}
		}
		c := classify(ev.err)
		failure = &c
	} else {
		rest, nerr := t.filter.End()
		if nerr != nil {
			failure = nerr
		} else {
			emit(rest)
		}
		switch ev.stop {
		case acp.StopMaxTokens, acp.StopMaxTurnRequests:
			reason = "length"
		case acp.StopRefusal:
			reason = "content_filter"
		case acp.StopCancelled:
			if failure == nil {
				c := conv.NewError(conv.KindUpstream, "agy 取消了本轮")
				failure = &c
			}
		}
	}
	if failure != nil {
		s.fail(ctx, *failure, out)
		return outcome{kind: outFailed}
	}
	tok := s.stepUsage(t, ev.usage, true)
	out.finish(reason, tok.Usage())
	return outcome{kind: outDone, text: text.String()}
}

// stepUsage 是这次响应的用量（计划默认 18）：优先读 agy 会话库的 gen_metadata；没有新行时退到 usage_update.used 作输入，
// 回合末用 session/prompt 的 usage 补齐（减去本回合已报过的输入）。费用一律 0。
func (s *session) stepUsage(t *turn, final *acp.Usage, end bool) conv.Tokens {
	if !s.e.genOff.Load() && t.acpID != "" {
		if s.genCursor == -2 {
			s.genCursor = s.e.genMax(t.acpID)
		}
		tok, rows, last, err := s.e.readGen(t.acpID, s.genCursor)
		switch {
		case err != nil:
			if !s.e.genOff.Swap(true) {
				s.e.log.Warn("antigravity: gen_metadata 不合预期，本进程内不再读它", "err", err)
			}
		case rows > 0:
			s.genCursor = last
			t.reported += tok.Input
			return tok
		}
	}
	var tok conv.Tokens
	if end && final != nil {
		tok = conv.Tokens{
			Input: max(0, int(final.InputTokens)-t.reported), CacheRead: int(final.CachedReadTokens), CacheWrite: int(final.CachedWriteTokens),
			Output: int(final.OutputTokens), Reasoning: int(final.ThoughtTokens),
		}
	} else {
		tok.Input = int(t.used)
	}
	t.reported += tok.Input
	return tok
}
