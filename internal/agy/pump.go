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
		t.stepOut = true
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
				t.stepOut = true
				s.produced()
			case evUsage:
				t.used = ev.used
			case evCall:
				emit(t.filter.Flush())
				calls = append(calls, ev.call)
				t.stepOut = true
				s.produced()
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

// produced 记下当前会话产出过内容（持有 serial 的处理请求的 goroutine 调用），结束「首次生成连续裸限流」的计数。
func (s *session) produced() {
	s.everProduced = true
	s.firstGenFails = 0
}

// park 发出归并好的工具调用并把回合挂起：回合的 orb 名额与保活引用都留着，之后的输出算新的一步。
func (s *session) park(t *turn, out responder, text string, calls []*pendingCall) outcome {
	if rest := t.filter.Flush(); rest != "" {
		out.text(rest)
		text += rest
	}
	tok := s.stepUsage(t, nil, false)
	out.toolCalls(calls)
	out.finish(conv.FinishToolCalls, tok.Usage())
	t.stepOut = false
	s.mu.Lock()
	t.parked = true
	if !t.ended {
		t.armHoldLocked(s.e.hold)
	}
	s.mu.Unlock()
	return outcome{kind: outParked, text: text, calls: calls}
}

// endTurn 收尾结束了的回合（有读者的那条路径）：与无人看管的收尾共用 verdict 与 fail，另外写响应、报用量。
func (s *session) endTurn(ctx context.Context, t *turn, out responder, ev event, emit func(string), text *strings.Builder) outcome {
	if ev.err != nil && errors.Is(ev.err, context.Canceled) && ctx.Err() != nil {
		return outcome{kind: outGone}
	}
	failure, trusted, reason, rest := s.verdict(t, ev)
	s.finalize(t)
	if failure != nil {
		s.fail(ctx, *failure, out, trusted, t.gen)
		return outcome{kind: outFailed}
	}
	emit(rest)
	tok := s.stepUsage(t, ev.usage, true)
	out.finish(reason, tok.Usage())
	s.firstGenFails = 0
	return outcome{kind: outDone, text: text.String()}
}

// stepUsage 是这次响应的用量（计划默认 18）：优先读 agy 会话库的 gen_metadata（游标在回合开始前定好）；没有新行时
// 退到 usage_update.used 作输入，回合末用 session/prompt 的 usage 补齐，逐字段减去本回合已报过的（含经会话库报过的）。
// 费用一律 0。
func (s *session) stepUsage(t *turn, final *acp.Usage, end bool) conv.Tokens {
	if !s.e.genOff.Load() && t.acpID != "" {
		tok, rows, last, err := s.e.readGen(t.acpID, s.genCursor)
		switch {
		case err != nil:
			if !s.e.genOff.Swap(true) {
				s.e.log.Warn("antigravity: gen_metadata 不合预期，本进程内不再读它", "err", err)
			}
		case rows > 0:
			s.genCursor = last
			t.reported = addTokens(t.reported, tok)
			return tok
		}
	}
	var tok conv.Tokens
	if end && final != nil {
		r := t.reported
		tok = conv.Tokens{
			Input: unreported(final.InputTokens, r.Input), CacheRead: unreported(final.CachedReadTokens, r.CacheRead),
			CacheWrite: unreported(final.CachedWriteTokens, r.CacheWrite), Output: unreported(final.OutputTokens, r.Output),
			Reasoning: unreported(final.ThoughtTokens, r.Reasoning),
		}
	} else {
		tok.Input = int(t.used)
	}
	t.reported = addTokens(t.reported, tok)
	return tok
}

// unreported 是回合累计 total 里还没报过的部分。
func unreported(total int64, reported int) int { return max(0, int(total)-reported) }

func addTokens(a, b conv.Tokens) conv.Tokens {
	return conv.Tokens{
		Input: a.Input + b.Input, CacheRead: a.CacheRead + b.CacheRead, CacheWrite: a.CacheWrite + b.CacheWrite,
		Output: a.Output + b.Output, Reasoning: a.Reasoning + b.Reasoning,
	}
}
