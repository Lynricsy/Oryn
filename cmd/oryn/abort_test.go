package main

import (
	"bufio"
	"context"
	"io"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
)

func runningTurn(id string, verifiable bool) map[string]any {
	return map[string]any{"id": id, "text": "消息 " + id, "verifiable": verifiable}
}

func agentTurn(id string) map[string]any {
	m := map[string]any{"type": "agent.turn", "threadId": attachThread}
	if id != "" {
		m["turn"] = runningTurn(id, true)
	}
	return m
}

type abortRun struct {
	out  *syncBuf
	in   *io.PipeWriter // nil = 不在终端里
	done chan error
	c    *fakeConn
}

func startAbort(t *testing.T, want string, force, tty bool, turn map[string]any) abortRun {
	t.Helper()
	ws := newFakeWS(t)
	r := abortRun{out: newSyncBuf()}
	p := abortPrompt{out: r.out}
	if tty {
		pr, pw := io.Pipe()
		p.in, r.in = bufio.NewReader(pr), pw
		t.Cleanup(func() { _ = pw.Close() })
	}
	r.done = goErr(func() error { return threadAbort(context.Background(), wsClient(ws), attachThread, want, force, p) })
	if force && !tty {
		return r
	}
	r.c = ws.accept()
	assert.Equal(t, "sub", r.c.next()["type"])
	agent := map[string]any{}
	if turn != nil {
		agent["turn"] = turn
	}
	r.c.send(snapshot("working", 0, map[string]any{"agent": agent}))
	return r
}

func (r abortRun) answer(t *testing.T, line string) {
	t.Helper()
	_, err := io.WriteString(r.in, line+"\n")
	require.NoError(t, err)
}

func (r abortRun) res(m map[string]any, body map[string]any) {
	r.c.send(map[string]any{"type": "res", "threadId": attachThread, "id": m["id"], "response": body})
}

// 先显示正在运行的是哪一条，确认后只停那一条。
func TestThreadAbortConfirms(t *testing.T) {
	r := startAbort(t, "", false, true, runningTurn("A", true))
	r.out.waitFor(t, "停止这一条？")
	assert.Contains(t, r.out.String(), "「消息 A」（A）")
	r.answer(t, "y")
	m := r.c.next()
	assert.Equal(t, map[string]any{"type": "abort", "orynTurn": "A"}, m["frame"])
	r.res(m, map[string]any{"success": true})
	require.NoError(t, recvErr(t, r.done))
	assert.Contains(t, r.out.String(), "已停止：「消息 A」")
}

// 等确认时换成了下一条：不停下一条，重新询问。
func TestThreadAbortAsksAgainWhenTurnChanged(t *testing.T) {
	for name, verifiable := range map[string]bool{"能核对": true, "旧 agent 强制": false} {
		t.Run(name, func(t *testing.T) {
			r := startAbort(t, "", !verifiable, true, runningTurn("A", verifiable))
			r.out.waitFor(t, "[y/N]")
			r.c.send(map[string]any{"type": "agent.turn", "threadId": attachThread, "turn": runningTurn("B", verifiable)})
			r.answer(t, "y")
			m := r.c.next()
			if verifiable {
				assert.Equal(t, "A", m["frame"].(map[string]any)["orynTurn"])
			} else {
				assert.Equal(t, "stop.confirm", m["type"])
				assert.Equal(t, "A", m["turn"])
			}
			r.c.send(map[string]any{"type": "error", "id": m["id"], "code": "turn_changed", "message": "x"})
			r.out.waitFor(t, "「消息 B」（B）")
			r.answer(t, "n")
			assert.EqualError(t, recvErr(t, r.done), "没有停止")
		})
	}
}

// 不在终端里：不带 --turn 什么也不停；带了只停那一个。
func TestThreadAbortNonInteractive(t *testing.T) {
	r := startAbort(t, "", false, false, runningTurn("A", true))
	assert.ErrorContains(t, recvErr(t, r.done), "--turn A")
	r = startAbort(t, "A", false, false, runningTurn("B", true))
	assert.ErrorContains(t, recvErr(t, r.done), "要停的那条已经结束，没有停止")
	r = startAbort(t, "A", false, false, runningTurn("A", true))
	m := r.c.next()
	assert.Equal(t, map[string]any{"type": "abort", "orynTurn": "A"}, m["frame"])
	r.res(m, map[string]any{"success": false, "code": "turn_ended", "error": "x"})
	assert.EqualError(t, recvErr(t, r.done), "那条已经结束，没有停止")
}

// 旧 agent 不能核对：默认不停；--force 当场确认后换票再停，只发一次。不在终端里不能强制。
func TestThreadAbortForce(t *testing.T) {
	r := startAbort(t, "", false, true, runningTurn("A", false))
	assert.ErrorContains(t, recvErr(t, r.done), "--force")
	assert.Error(t, recvErr(t, startAbort(t, "A", true, false, nil).done))

	r = startAbort(t, "A", true, true, runningTurn("A", false))
	r.out.waitFor(t, "仍可能停到下一条")
	r.answer(t, "y")
	m := r.c.next()
	assert.Equal(t, "stop.confirm", m["type"])
	r.c.send(map[string]any{"type": "stop.ticket", "threadId": attachThread, "id": m["id"], "ticket": "tk", "expiresInMs": 5000})
	m = r.c.next()
	assert.Equal(t, map[string]any{"type": "abort", "orynTurn": "A", "orynForce": "tk"}, m["frame"])
	r.res(m, map[string]any{"success": true})
	require.NoError(t, recvErr(t, r.done))
}

// 刚换回合的一小段时间里，停止仍针对用户看到的上一条；空闲之后的第一条直接算当前。
func TestTurnViewTarget(t *testing.T) {
	turn := func(id string) *apigen.RunningTurn { return &apigen.RunningTurn{ID: id} }
	t0 := time.Now()
	var v turnView
	assert.Nil(t, v.target(t0))
	v.set(turn("A"), t0)
	assert.Equal(t, "A", v.target(t0).ID)
	at := t0.Add(time.Minute)
	v.set(nil, at)
	v.set(turn("B"), at.Add(10*time.Millisecond))
	assert.Equal(t, "A", v.target(at.Add(200*time.Millisecond)).ID)
	v.set(turn("C"), at.Add(300*time.Millisecond))
	assert.Equal(t, "A", v.target(at.Add(time.Second)).ID)
	assert.Equal(t, "C", v.target(at.Add(turnGrace+300*time.Millisecond)).ID)
	v.set(nil, at.Add(time.Hour))
	v.set(turn("D"), at.Add(2*time.Hour))
	assert.Equal(t, "D", v.target(at.Add(2*time.Hour)).ID)
	// D 很快就结束：换到 E、F 之后仍算它，不会停到没看清的新回合；过了那一小段才停当前的
	at = at.Add(2 * time.Hour)
	v.set(nil, at.Add(300*time.Millisecond))
	v.set(turn("E"), at.Add(310*time.Millisecond))
	assert.Equal(t, "D", v.target(at.Add(400*time.Millisecond)).ID)
	v.set(turn("F"), at.Add(600*time.Millisecond))
	assert.Equal(t, "D", v.target(at.Add(700*time.Millisecond)).ID)
	assert.Equal(t, "F", v.target(at.Add(turnGrace+600*time.Millisecond)).ID)
}

// attach：快照到来之前的停止不生效，只告诉用户正在运行的是哪一条；停止被拒时说明没有停、现在是哪一条。
func TestAttachAbortBinding(t *testing.T) {
	ws := newFakeWS(t)
	r := startAttach(t, ws, attachOpts{}, true)
	c := ws.accept()
	c.expectSub()
	r.line(t, "/abort")
	r.line(t, "hello") // 与上一行同一条输入流：它发出时上一行必已处理
	c.send(snapshot("working", 0, map[string]any{"agent": map[string]any{"turn": runningTurn("A", true)}}))
	r.errb.waitFor(t, "没有停止。正在运行的是「消息 A」")
	assert.Equal(t, "prompt", c.next()["frame"].(map[string]any)["type"])

	r.line(t, "/abort")
	m := c.next()
	assert.Equal(t, map[string]any{"type": "abort", "orynTurn": "A"}, m["frame"])
	c.send(agentTurn("B"))
	c.send(map[string]any{"type": "error", "threadId": attachThread, "id": m["id"], "code": "turn_changed", "message": "x"})
	r.errb.waitFor(t, "原来那条已经结束，没有停止。正在运行的是「消息 B」")
	r.line(t, "/abort")
	assert.Equal(t, map[string]any{"type": "abort", "orynTurn": "B"}, c.next()["frame"])
	r.line(t, "/quit")
	_, err := r.wait(t)
	require.NoError(t, err)
}

func waitingAgent(keys ...string) map[string]any {
	list := []map[string]any{}
	for _, k := range keys {
		list = append(list, map[string]any{"key": k, "text": "排着 " + k, "dispatched": false})
	}
	return map[string]any{"waiting": list}
}

func recallResult(m map[string]any, status map[string]string) map[string]any {
	results := []map[string]any{}
	for _, k := range m["keys"].([]any) {
		results = append(results, map[string]any{"key": k, "status": status[k.(string)]})
	}
	return map[string]any{"type": "res", "threadId": attachThread, "id": m["id"],
		"response": map[string]any{"type": "response", "success": true, "data": map[string]any{"results": results}}}
}

// 没有回合在跑、有消息排着：先列出，确认后只取回列出的那些，不发停止。
func TestThreadAbortTakesBackWaiting(t *testing.T) {
	ws := newFakeWS(t)
	out := newSyncBuf()
	pr, pw := io.Pipe()
	t.Cleanup(func() { _ = pw.Close() })
	done := goErr(func() error {
		return threadAbort(context.Background(), wsClient(ws), attachThread, "", false, abortPrompt{in: bufio.NewReader(pr), out: out})
	})
	c := ws.accept()
	require.Equal(t, "sub", c.next()["type"])
	c.send(snapshot("provisioning", 0, map[string]any{"agent": waitingAgent("a", "b")}))
	out.waitFor(t, "取回它们、不再执行？")
	_, err := io.WriteString(pw, "y\n")
	require.NoError(t, err)
	m := c.next()
	assert.Equal(t, "waiting.return", m["type"])
	assert.Equal(t, []any{"a", "b"}, m["keys"])
	c.send(recallResult(m, map[string]string{"a": "returned", "b": "handed_over"}))
	require.NoError(t, <-done)
	out.waitFor(t, "已取回 1 条")
	out.waitFor(t, "1 条已经交给 agent，没有取回")
}

// attach：第一次 /abort 只列出，第二次取回当时列出的，之后新排的不算。
func TestAttachAbortTakesBackWaiting(t *testing.T) {
	ws := newFakeWS(t)
	r := startAttach(t, ws, attachOpts{}, true)
	c := ws.accept()
	c.expectSub()
	c.send(snapshot("provisioning", 0, map[string]any{"agent": waitingAgent("a")}))
	r.line(t, "/abort")
	r.errb.waitFor(t, "再输入 /abort 取回它们")
	c.send(map[string]any{"type": "agent.waiting", "threadId": attachThread, "waiting": waitingAgent("a", "b")["waiting"]})
	r.line(t, "/abort")
	m := c.next()
	assert.Equal(t, "waiting.return", m["type"])
	assert.Equal(t, []any{"a"}, m["keys"])
	c.send(recallResult(m, map[string]string{"a": "returned"}))
	r.errb.waitFor(t, "已取回 1 条")
}
