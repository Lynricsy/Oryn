package coord

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/threads"
)

// reportScript 是替换回报投递入口的脚本：第 i 次投递按 steps[i] 处理（超出时沿用最后一步），记下每次投出的正文。
type reportScript struct {
	mu    sync.Mutex
	steps []string // "sync_fail" = Deliver 同步报错；"ack_fail" = 受理后应答报错；"ack" = 受理并接受；"hold" = 受理、不应答
	calls int
	texts []string
	steer []bool
}

func (r *reportScript) deliver(_ context.Context, _ string, m threads.AutoMessage, ack func(error)) (func() bool, error) {
	r.mu.Lock()
	step := r.steps[min(r.calls, len(r.steps)-1)]
	r.calls++
	r.texts = append(r.texts, m.Text)
	r.steer = append(r.steer, m.Steer)
	r.mu.Unlock()
	switch step {
	case "sync_fail":
		return nil, errors.New("queue_full")
	case "ack_fail":
		ack(errors.New("agent_error: busy"))
	case "ack":
		ack(nil)
	}
	return func() bool { return false }, nil
}

func (r *reportScript) sentTexts() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.texts...)
}

// armFinished 让助手 asst 给新工作线程发一条消息、在转录里写好那次投递与回复，再以终态结束回合；返回目标线程 id。
func (e *env) armFinished(reply string) (string, string) {
	e.t.Helper()
	target := e.work("w")
	return target.ID, e.finish(e.assistant(), target.ID, reply)
}

// finish 让协调对话 conv 给线程 id 发一条消息并跑完那个回合；返回登记代号。
func (e *env) finish(conv apigen.Thread, id, reply string) string {
	e.t.Helper()
	details(e.t, e.call(conv, ToolSendMessage, `{"threadId":"`+id+`","message":"run checks"}`, true))
	r := e.report(id)
	u := e.entry(id, "", "user", "[Oryn message from assistant \"\" ("+conv.ID+") — sent by an agent, not typed by the owner]\nrun checks", "", "", r.RequestedAt+1)
	e.entry(id, u, "assistant", reply, "stop", "", r.RequestedAt+2)
	e.c.TurnEnded(threads.TurnEvent{ThreadID: id, Tag: r.Gen, Status: threads.TurnCompleted, Text: reply, HasText: true})
	e.waitReport(id)
	return r.Gen
}

// M40 S3：终态回报投递失败（同步 queue_full、应答报错）时保留登记并按退避重投；重投正文从转录重推，与首次一致；
// 应答接受后才消费登记。
func TestReportRetriedUntilAcked(t *testing.T) {
	e := newEnv(t, true)
	sc := &reportScript{steps: []string{"sync_fail", "ack_fail", "ack"}}
	e.c.autoDeliver = reads(e.c, sc.deliver)
	id, gen := e.armFinished("all green")

	r := e.report(id)
	assert.Equal(t, int64(1), r.Attempts)
	require.NotNil(t, r.NextAt)
	assert.Equal(t, e.clk.Now().Add(10*time.Second).UnixMilli(), *r.NextAt, "首次失败退避 10 秒")
	assert.Nil(t, r.SentAt)

	e.c.retryReports(e.ctx)
	assert.Len(t, sc.sentTexts(), 1, "退避未到不重投")

	e.clk.Add(10 * time.Second)
	e.c.retryReports(e.ctx)
	require.Eventually(t, func() bool { r := e.report(id); return r.Attempts == 2 && r.NextAt != nil }, 5*time.Second, 10*time.Millisecond,
		"应答报错同样退避")
	assert.Equal(t, e.clk.Now().Add(20*time.Second).UnixMilli(), *e.report(id).NextAt)

	e.clk.Add(20 * time.Second)
	e.c.retryReports(e.ctx)
	require.Eventually(t, func() bool { return !e.hasReport(id) }, 5*time.Second, 10*time.Millisecond, "应答接受后消费登记")
	texts := sc.sentTexts()
	require.Len(t, texts, 3)
	assert.Contains(t, texts[0], "is now idle ("+gen+").\n")
	assert.Contains(t, texts[0], `"reply":"all green"`)
	assert.Equal(t, texts[0], texts[1])
	assert.Equal(t, texts[0], texts[2], "重投正文与首次一致")
	sc.mu.Lock()
	assert.Equal(t, []bool{true, true, true}, sc.steer, "首次与重投的回报都以 steer 插进回报对象正在跑的回合")
	sc.mu.Unlock()
}

// M40 S3 回归：同步失败 → 退避到期后重投被受理、应答还没回来 → 之后的扫描不再重投（投出时清掉退避）；应答接受后消费。
func TestReportNotResentWhileAwaitingAck(t *testing.T) {
	e := newEnv(t, true)
	sc := &reportScript{steps: []string{"sync_fail", "hold"}}
	e.c.autoDeliver = reads(e.c, sc.deliver)
	id, _ := e.armFinished("all green")
	require.NotNil(t, e.report(id).NextAt)

	e.clk.Add(10 * time.Second)
	e.c.retryReports(e.ctx)
	require.Len(t, sc.sentTexts(), 2)
	require.True(t, e.awaitingAck(id), "重投被受理：等应答，不再处于退避")

	for range 3 {
		e.clk.Add(reportBackoffMax)
		e.c.retryReports(e.ctx)
	}
	assert.Len(t, sc.sentTexts(), 2, "等应答期间不重复投递")
	assert.True(t, e.awaitingAck(id))
}

// M40 S3：连续 reportMaxAttempts 次失败后丢弃。
func TestReportDroppedAfterMaxAttempts(t *testing.T) {
	e := newEnv(t, true)
	sc := &reportScript{steps: []string{"sync_fail"}}
	e.c.autoDeliver = reads(e.c, sc.deliver)
	id, _ := e.armFinished("done")
	for i := 1; i < reportMaxAttempts; i++ {
		require.True(t, e.hasReport(id), "第 %d 次失败后仍保留", i)
		e.clk.Add(reportBackoffMax)
		e.c.retryReports(e.ctx)
	}
	assert.False(t, e.hasReport(id))
	assert.Len(t, sc.sentTexts(), reportMaxAttempts)
}

// M40 S3：重启前已投出、没等到应答的终态回报，重启后由新进程按转录再投一次，正文一致。
func TestReportResentAfterRestart(t *testing.T) {
	e := newEnv(t, true)
	sc := &reportScript{steps: []string{"hold"}}
	e.c.autoDeliver = reads(e.c, sc.deliver)
	id, _ := e.armFinished("shipped")
	require.True(t, e.awaitingAck(id))

	// 「重启」：新的协调服务（新的启动时间），内存里没有登记；发送队列确认它没有送达
	e.exec(t, `UPDATE thread_sends SET state = 'returned' WHERE key = (SELECT gen FROM thread_reports WHERE thread_id = ?)`, id)
	e.clk.Add(time.Second)
	c2 := New(Config{Now: e.clk.Now, PublicURL: "https://oryn.test/"}, e.st, e.th, nil, hostStub{}, e.sched)
	sc2 := &reportScript{steps: []string{"ack"}}
	c2.autoDeliver = reads(c2, sc2.deliver)
	c2.retryReports(e.ctx)
	require.Eventually(t, func() bool { return !e.hasReport(id) }, 5*time.Second, 10*time.Millisecond)
	require.Len(t, sc2.sentTexts(), 1)
	assert.Equal(t, sc.sentTexts()[0], sc2.sentTexts()[0])

	// 本进程投出、仍在等应答的不重投
	sc3 := &reportScript{steps: []string{"hold"}}
	e.c.autoDeliver = reads(e.c, sc3.deliver)
	id2, _ := e.armFinished("again")
	e.c.retryReports(e.ctx)
	assert.Len(t, sc3.sentTexts(), 1)
	assert.True(t, e.awaitingAck(id2))
}
