package threads

import (
	"context"
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/agentlink"
	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/link"
)

const (
	askFrame    = `{"type":"extension_ui_request","id":"ui-1","method":"select","title":"选一个","options":["甲","乙"]}`
	answerFrame = `{"type":"extension_ui_response","id":"ui-1","value":"乙"}`
)

// answer 提交一次作答并等到结论。
func (f *fixture) answer(th *thread, key, frame string) error {
	f.t.Helper()
	return <-f.answerAsync(th, key, frame)
}

func (f *fixture) answerAsync(th *thread, key, frame string) <-chan error {
	f.t.Helper()
	out := make(chan error, 1)
	wait, err := f.s.UIResponseKeyed(f.ctx, th.id, key, json.RawMessage(frame))
	if err != nil {
		out <- err
		return out
	}
	go func() {
		ctx, cancel := context.WithTimeout(f.ctx, 10*time.Second)
		defer cancel()
		out <- wait(ctx)
	}()
	return out
}

func answerCode(t *testing.T, ch <-chan error) string {
	t.Helper()
	select {
	case err := <-ch:
		if err == nil {
			return ""
		}
		var te *Error
		require.ErrorAs(t, err, &te)
		return te.Code
	case <-time.After(5 * time.Second):
		t.Fatal("作答没有结论")
		return ""
	}
}

func noAnswerYet(t *testing.T, ch <-chan error) {
	t.Helper()
	select {
	case err := <-ch:
		t.Fatalf("还没送达就有了结论：%v", err)
	case <-time.After(50 * time.Millisecond):
	}
}

func (f *fixture) uiResolved() []string {
	f.sink.mu.Lock()
	defer f.sink.mu.Unlock()
	return append([]string(nil), f.sink.uiResolved...)
}

func (f *fixture) hasUI(th *thread, id string) bool {
	th.mu.Lock()
	defer th.mu.Unlock()
	return th.live.HasUI(id)
}

// answerScene 是一条真实 agent 流上停在提问的线程。
type answerScene struct {
	*fixture
	l     *agentLink
	th    *thread
	st    *link.Stream
	in    <-chan string
	ended chan struct{}
}

func newAnswerScene(t *testing.T) *answerScene {
	f := newFixture(t, Config{})
	orb := f.orb("ready")
	th := f.thread(orb, StateIdle)
	sc := &answerScene{fixture: f, l: newAgentLink(f, orb), th: th}
	sc.attach("b.1", 0, 1)
	f.agentStatus(th, "ready")
	writeLine(t, sc.st, askFrame)
	require.Eventually(t, func() bool { return f.hasUI(th, "ui-1") }, 5*time.Second, 5*time.Millisecond)
	return sc
}

// attach 以进程代 proc 开一条流；cmdRx 是 orbd 已读入的命令行数。
func (sc *answerScene) attach(proc string, cmdRx, seq uint64) {
	sc.t.Helper()
	sc.st, sc.in, sc.ended = sc.l.open(sc.th, proc, cmdRx)
	require.Equal(sc.t, agentlink.TypeHello, agentlink.ControlType([]byte(nextLine(sc.t, sc.in))))
	writeLine(sc.t, sc.st, string(agentlink.EncodeStart(seq, false)))
}

// setOrb 把 orb 改成 state 并送达状态事件。
func (sc *answerScene) setOrb(state string) {
	sc.t.Helper()
	_, err := sc.fixture.st.DB.ExecContext(sc.ctx, `UPDATE orbs SET state = ? WHERE id = ?`, state, sc.l.orb)
	require.NoError(sc.t, err)
	sc.s.handleOrbEvent(sc.ctx, OrbEvent{OrbID: sc.l.orb, Kind: orbEventResync})
}

// expire 让途中作答的时限现在就到。
func (sc *answerScene) expire() {
	sc.t.Helper()
	sc.th.mu.Lock()
	d := sc.th.answering["ui-1"]
	sc.th.mu.Unlock()
	require.NotNil(sc.t, d, "作答已经有了结论")
	sc.s.expireAnswer(sc.th, d)
}

// readAnswers 读走流上的行，返回到第一份作答为止读到的命令行数。
func (sc *answerScene) readAnswer() (n uint64, frame string) {
	sc.t.Helper()
	for {
		line := nextLine(sc.t, sc.in)
		if agentlink.ControlType([]byte(line)) != "" {
			continue
		}
		n++
		if typ, _, _ := frameHeader(json.RawMessage(line)); typ == "extension_ui_response" {
			return n, line
		}
	}
}

// cut 断开 agent 流：环境死掉与普通断线在控制面看来都是这样开始的，orb 仍显示就绪。
func (sc *answerScene) cut() {
	sc.t.Helper()
	_ = sc.st.Close()
	waitEnded(sc.t, sc.ended)
}

// 环境已经死掉而 orb 还显示就绪：作答不算受理，时限内没有流就明确报没有送达，提问仍待答、可以重新提交。
func TestAnswerToDeadEnvironmentIsNotAccepted(t *testing.T) {
	sc := newAnswerScene(t)
	sc.s.answerWait = 100 * time.Millisecond
	sc.cut()

	assert.Equal(t, CodeAnswerUndelivered, answerCode(t, sc.answerAsync(sc.th, "key-first", answerFrame)))
	assert.Empty(t, sc.uiResolved(), "没有送达就不能宣布已作答")
	assert.True(t, sc.hasUI(sc.th, "ui-1"), "提问留着")

	// 撤回的不会在之后又冒出来；同一个键重新提交照常送达一次
	sc.attach("b.1", 0, 2)
	again := sc.answerAsync(sc.th, "key-first", answerFrame)
	n, frame := sc.readAnswer()
	assert.Equal(t, answerFrame, frame)
	writeLine(t, sc.st, string(agentlink.EncodeAck(n)))
	assert.Empty(t, answerCode(t, again))
	assert.Equal(t, []string{"ui-1"}, sc.uiResolved())
}

// 环境死后等着的作答：换成新进程时按没有送达结束，不写给不认识这个请求的新进程。
func TestAnswerFailsWhenProcessIsReplaced(t *testing.T) {
	sc := newAnswerScene(t)
	sc.cut()
	waiting := sc.answerAsync(sc.th, "key-first", answerFrame)
	noAnswerYet(t, waiting)

	sc.attach("c.1", 0, 1)
	assert.Equal(t, CodeAnswerUndelivered, answerCode(t, waiting))
	assert.Empty(t, sc.uiResolved())
	assert.False(t, sc.hasUI(sc.th, "ui-1"), "提问随旧进程结束")
	assertNoAnswerOn(t, sc.in)
}

func assertNoAnswerOn(t *testing.T, in <-chan string) {
	t.Helper()
	for deadline := time.After(200 * time.Millisecond); ; {
		select {
		case line, ok := <-in:
			if !ok {
				return
			}
			assert.NotContains(t, line, "extension_ui_response")
		case <-deadline:
			return
		}
	}
}

// 作答已写上流、环境随即死掉：orbd 没有确认读入，不能算受理；进程没换时在新流上补发，只交到一次。
func TestAnswerCutMidSubmit(t *testing.T) {
	for _, tc := range []struct {
		name, proc string
		read       bool // orbd 断开前其实读到了
		code       string
	}{
		{name: "环境死掉", proc: "c.1", code: CodeAnswerUnconfirmed},
		{name: "同一进程没读到", proc: "b.1"},
		{name: "同一进程读到了、确认丢失", proc: "b.1", read: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			sc := newAnswerScene(t)
			o := &recObserver{}
			sc.s.AddObserver(o)
			sent := sc.answerAsync(sc.th, "key-first", answerFrame)
			n, _ := sc.readAnswer()
			noAnswerYet(t, sent)
			assert.Empty(t, sc.uiResolved())
			assert.Empty(t, o.snapshot().reasons)
			sc.cut()

			rx := uint64(0)
			if tc.proc == "b.1" {
				rx = n - 1
			}
			if tc.read {
				rx = n
			}
			sc.attach(tc.proc, rx, 2)
			if tc.proc == "b.1" && !tc.read {
				_, frame := sc.readAnswer()
				assert.Equal(t, answerFrame, frame)
				noAnswerYet(t, sent)
				writeLine(t, sc.st, string(agentlink.EncodeAck(n)))
			}
			assert.Equal(t, tc.code, answerCode(t, sent))
			assertNoAnswerOn(t, sc.in)
			if tc.code == "" {
				assert.Equal(t, []string{"ui-1"}, sc.uiResolved())
				assert.Equal(t, []apigen.WsServerNotificationsResolvedReason{apigen.ResolutionAnswered}, o.snapshot().reasons)
			} else {
				assert.Empty(t, sc.uiResolved())
				assert.NotContains(t, o.snapshot().reasons, apigen.ResolutionAnswered)
				// 它退出前可能已经照做：再点也不能说「没有执行」
				sc.agentStatus(sc.th, "ready")
				sc.answerState(false)
				assert.False(t, sc.s.UIExpired(sc.ctx, sc.th.id, "ui-1"))
				assert.Equal(t, tc.code, answerCode(t, sc.answerAsync(sc.th, "key-first", answerFrame)), "同一个键重试")
				assert.Equal(t, tc.code, answerCode(t, sc.answerAsync(sc.th, "", answerFrame)), "通知上再点")
			}
		})
	}
}

// 途中的重复提交并入同一次；另一端的作答等同一个结果，采用了先到的才报已被作答。
func TestAnswerDuplicatesShareOneDelivery(t *testing.T) {
	sc := newAnswerScene(t)
	first := sc.answerAsync(sc.th, "key-first", answerFrame)
	again := sc.answerAsync(sc.th, "key-first", answerFrame)
	other := sc.answerAsync(sc.th, "key-other", `{"type":"extension_ui_response","id":"ui-1","value":"甲"}`)
	n, frame := sc.readAnswer()
	assert.Equal(t, answerFrame, frame)
	noAnswerYet(t, other)
	writeLine(t, sc.st, string(agentlink.EncodeAck(n)))
	assert.Empty(t, answerCode(t, first))
	assert.Empty(t, answerCode(t, again))
	assert.Equal(t, ErrUIResolved.Code, answerCode(t, other))
	assert.Empty(t, answerCode(t, sc.answerAsync(sc.th, "key-first", answerFrame)), "回执丢失后重发")
	assertNoAnswerOn(t, sc.in)
	assert.Equal(t, []string{"ui-1"}, sc.uiResolved())
}

// 两端同时作答而环境已死：没有谁被采用，两端都得到没有送达。
func TestAnswerBothEndsFailTogether(t *testing.T) {
	sc := newAnswerScene(t)
	sc.cut()
	first := sc.answerAsync(sc.th, "key-first", answerFrame)
	other := sc.answerAsync(sc.th, "key-other", `{"type":"extension_ui_response","id":"ui-1","value":"甲"}`)
	sc.attach("c.1", 0, 1)
	assert.Equal(t, CodeAnswerUndelivered, answerCode(t, first))
	assert.Equal(t, CodeAnswerUndelivered, answerCode(t, other))
}

// 控制面重启后，客户端的重发可能先于 orbd 重放提问到达：等重放之后送达一次；核对完提问没有重现的说明无法确认，不谎称别处答过。
func TestAnswerAfterControlPlaneRestart(t *testing.T) {
	for _, replayed := range []bool{true, false} {
		f := newFixture(t, Config{})
		orb := f.orb("ready")
		th := f.thread(orb, StateAwaitingInput)
		sc := &answerScene{fixture: f, l: newAgentLink(f, orb), th: th}
		resent := f.answerAsync(th, "key-first", answerFrame)
		noAnswerYet(t, resent)

		sc.attach("b.1", 3, 1)
		if replayed {
			writeLine(t, sc.st, askFrame)
			n, frame := sc.readAnswer()
			assert.Equal(t, answerFrame, frame)
			writeLine(t, sc.st, string(agentlink.EncodeAck(3+n)))
			assert.Empty(t, answerCode(t, resent))
			assert.Equal(t, []string{"ui-1"}, f.uiResolved())
			continue
		}
		f.agentStatus(th, "ready")
		sc.answerState(false)
		assert.Equal(t, CodeAnswerUnconfirmed, answerCode(t, resent))
		assertNoAnswerOn(t, sc.in)
	}
}

// orb 冻结时作答：唤醒后交给原来的进程，送达之前不宣布已作答。
func TestAnswerWakesFrozenOrb(t *testing.T) {
	sc := newAnswerScene(t)
	sc.setOrb("waking")
	answer := sc.answerAsync(sc.th, "key-first", answerFrame)
	for range 3 {
		sc.expire()
	}
	noAnswerYet(t, answer)
	assert.Empty(t, sc.uiResolved())

	// 环境刚就绪、作答还没放行时恰好到时限：不撤回
	sc.s.applyOrbState(sc.l.orb, orbStateReady, 1, false)
	sc.expire()
	sc.setOrb("ready")
	n, _ := sc.readAnswer()
	writeLine(t, sc.st, string(agentlink.EncodeAck(n)))
	assert.Empty(t, answerCode(t, answer))
	assert.Equal(t, []string{"ui-1"}, sc.uiResolved())
	assertNoAnswerOn(t, sc.in)
}

// 环境就绪之后 agent 流才接上：时限从就绪算起，等环境用掉的时间不算；就绪后一直没有流，照样报没有送达。
func TestAnswerWaitsForStreamAfterWake(t *testing.T) {
	for _, connects := range []bool{true, false} {
		sc := newAnswerScene(t)
		sc.setOrb("waking")
		sc.cut()
		answer := sc.answerAsync(sc.th, "key-first", answerFrame)
		sc.setOrb("ready")
		if !connects {
			// 时限从就绪起只算一次：第一次到点就下结论，不因为等过唤醒而再加一轮
			sc.th.mu.Lock()
			sc.th.answering["ui-1"].deadline = time.Now()
			sc.th.mu.Unlock()
			sc.expire()
			assert.Equal(t, CodeAnswerUndelivered, answerCode(t, answer))
			assert.True(t, sc.hasUI(sc.th, "ui-1"), "提问留着")
			continue
		}
		// 就绪前就到点、刚轮到的那一次：不撤回
		sc.expire()
		noAnswerYet(t, answer)
		sc.attach("b.1", 0, 2)
		n, _ := sc.readAnswer()
		writeLine(t, sc.st, string(agentlink.EncodeAck(n)))
		assert.Empty(t, answerCode(t, answer))
		assertNoAnswerOn(t, sc.in)
	}
}

// deliverAnswer 读走一份作答并确认，返回它。
func (sc *answerScene) deliverAnswer(before uint64) string {
	sc.t.Helper()
	n, frame := sc.readAnswer()
	writeLine(sc.t, sc.st, string(agentlink.EncodeAck(before+n)))
	return frame
}

func (f *fixture) checkAnswer(th *thread, key, frame string) string {
	f.t.Helper()
	out := make(chan error, 1)
	wait, err := f.s.CheckUIResponse(f.ctx, th.id, key, json.RawMessage(frame))
	if err == nil {
		err = wait(f.ctx)
	}
	out <- err
	return answerCode(f.t, out)
}

// 已受理而回执丢了：用原来的键核对、重发都答第一次的结果，控制面重启过也一样；agent 只收到一次。
func TestAnswerReceiptLostIsReplayed(t *testing.T) {
	for _, restart := range []bool{false, true} {
		sc := newAnswerScene(t)
		lost := sc.answerAsync(sc.th, "key-first", answerFrame)
		assert.Equal(t, answerFrame, sc.deliverAnswer(0))
		assert.Empty(t, answerCode(t, lost)) // 客户端没收到这个回执
		f, th := sc.fixture, sc.th
		if restart {
			f = f.restart()
			th = f.loaded(th.id)
		}
		assert.Empty(t, f.checkAnswer(th, "key-first", answerFrame))
		assert.Empty(t, answerCode(t, f.answerAsync(th, "key-first", answerFrame)))
		assert.Equal(t, "ui_resolved", f.checkAnswer(th, "key-other", answerFrame))
		assertNoAnswerOn(t, sc.in)
	}
}

// 途中核对的等同一个结论，不另发一份。
func TestAnswerCheckJoinsDelivery(t *testing.T) {
	sc := newAnswerScene(t)
	sent := sc.answerAsync(sc.th, "key-first", answerFrame)
	checked := make(chan string, 1)
	go func() { checked <- sc.checkAnswer(sc.th, "key-first", answerFrame) }()
	assert.Equal(t, answerFrame, sc.deliverAnswer(0))
	assert.Empty(t, answerCode(t, sent))
	assert.Empty(t, <-checked)
	assertNoAnswerOn(t, sc.in)
}

// 服务端没收到就断线：核对明确说没有送达、提问还在；断线前写出的原件迟到了也不执行，换个键重新提交只交到一次。
func TestAnswerNeverReceived(t *testing.T) {
	sc := newAnswerScene(t)
	assert.Equal(t, CodeAnswerUndelivered, sc.checkAnswer(sc.th, "key-first", answerFrame))
	assert.True(t, sc.hasUI(sc.th, "ui-1"))
	assert.Equal(t, CodeAnswerUndelivered, answerCode(t, sc.answerAsync(sc.th, "key-first", answerFrame)), "迟到的原件")
	again := sc.answerAsync(sc.th, "key-again", answerFrame)
	assert.Equal(t, answerFrame, sc.deliverAnswer(0))
	assert.Empty(t, answerCode(t, again))
	assertNoAnswerOn(t, sc.in)
	assert.Equal(t, []string{"ui-1"}, sc.uiResolved())
}

// 已交给 agent、控制面还没记下结果就被强杀：重启后不再下发，如实说无法确认。
func TestAnswerHandedOverBeforeCrash(t *testing.T) {
	sc := newAnswerScene(t)
	_ = sc.answerAsync(sc.th, "key-first", answerFrame)
	n, frame := sc.readAnswer()
	assert.Equal(t, answerFrame, frame)

	f := sc.restart()
	th := f.loaded(sc.th.id)
	assert.Equal(t, CodeAnswerUnconfirmed, f.checkAnswer(th, "key-first", answerFrame), "还没重新同步")
	resent := f.answerAsync(th, "key-first", answerFrame)
	after := &answerScene{fixture: f, l: newAgentLink(f, sc.l.orb), th: th}
	after.attach("b.1", n, 2) // orbd 读到过，不再重放这条提问
	f.agentStatus(th, "ready")
	after.answerState(false)
	assert.Equal(t, CodeAnswerUnconfirmed, answerCode(t, resent))
	assert.Equal(t, CodeAnswerUnconfirmed, f.checkAnswer(th, "key-first", answerFrame))
	assertNoAnswerOn(t, after.in)
}

// answerState 应答下一条 get_state。
func (sc *answerScene) answerState(streaming bool) {
	sc.t.Helper()
	for {
		line := nextLine(sc.t, sc.in)
		if typ, id, _ := frameHeader(json.RawMessage(line)); typ == "get_state" {
			writeLine(sc.t, sc.st, fmt.Sprintf(`{"type":"response","command":"get_state","success":true,"id":%q,"data":{"isStreaming":%t,"isSettled":%t}}`, id, streaming, !streaming))
			return
		}
	}
}

func (f *fixture) loaded(id string) *thread {
	f.t.Helper()
	th, err := f.s.get(f.ctx, id)
	require.NoError(f.t, err)
	return th
}
