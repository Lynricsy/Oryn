package coord

import (
	"fmt"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/store/db"
	"github.com/Lynricsy/Oryn/internal/threads"
)

// M42：控制面确认卡（cfm_）亮着时，回合结束是 working → awaiting_input（StateEvent.CardsOnly）。主线照样计一个回合、
// 排静止定时器与回合核查；守门人熔断计数照样复位。agent 自己的待答请求造成的 working → awaiting_input 不算回合结束。
func TestCardsOnlyTurnEnd(t *testing.T) {
	e := newEnv(t, true)
	main, err := e.c.EnsureMain(e.ctx, "")
	require.NoError(t, err)
	fa := &fakeAfter{}
	e.c.cfg.AfterFunc = fa.AfterFunc
	turns := func() int {
		e.c.mu.Lock()
		defer e.c.mu.Unlock()
		return e.c.botMainLocked("").ep.turns
	}
	ev := func(id, prev, st string, cards bool) {
		e.c.StateChanged(threads.StateEvent{ThreadID: id, Prev: prev, State: st, CardsOnly: cards})
	}

	// 主线：agent 自己在等作答，回合没结束
	ev(main.ID, threads.StateAwaitingInput, threads.StateWorking, false)
	ev(main.ID, threads.StateWorking, threads.StateAwaitingInput, false)
	assert.Zero(t, turns())
	assert.Empty(t, fa.durs, "agent 自己的待答请求不排静止定时器")
	// 卡亮着时回合结束
	ev(main.ID, threads.StateAwaitingInput, threads.StateWorking, false)
	ev(main.ID, threads.StateWorking, threads.StateAwaitingInput, true)
	assert.Equal(t, 1, turns(), "只剩确认卡的 awaiting_input 计一个回合")
	assert.Equal(t, []time.Duration{mainIdleStop}, fa.durs, "排静止定时器")
	ev(main.ID, threads.StateAwaitingInput, threads.StateWorking, false)
	assert.Equal(t, 1, fa.stops, "进入 working 取消定时器")

	// 守门人熔断计数：卡亮着时回合结束同样复位
	conv := e.assistant()
	arm := func() {
		e.c.keeper.mu.Lock()
		if e.c.keeper.breakers == nil {
			e.c.keeper.breakers = map[string]*gateBreaker{}
		}
		e.c.keeper.breakers[conv.ID] = &gateBreaker{consecutive: 3, total: 3, tripped: true}
		e.c.keeper.mu.Unlock()
	}
	armed := func() bool {
		e.c.keeper.mu.Lock()
		defer e.c.keeper.mu.Unlock()
		return e.c.keeper.breakers[conv.ID] != nil
	}
	arm()
	ev(conv.ID, threads.StateWorking, threads.StateAwaitingInput, false)
	assert.True(t, armed(), "agent 自己在等作答：回合没结束，不复位")
	ev(conv.ID, threads.StateWorking, threads.StateAwaitingInput, true)
	assert.False(t, armed(), "只剩确认卡：回合结束，复位")
	arm()
	ev(conv.ID, threads.StateWorking, threads.StateError, false)
	assert.False(t, armed(), "出错同样复位")
}

// M42：主线回合核查（tell_owner 送达兜底）在只剩确认卡的 awaiting_input 下照常进行；agent 自己在等作答时不核查。
func TestMainTurnCheckWithCard(t *testing.T) {
	e := newEnv(t, true)
	main, err := e.c.EnsureMain(e.ctx, "")
	require.NoError(t, err)
	_, err = e.st.DB.ExecContext(e.ctx, `UPDATE threads SET state = 'awaiting_input' WHERE id = ?`, main.ID)
	require.NoError(t, err)
	_, err = e.st.DB.ExecContext(e.ctx, `UPDATE bots SET speech_since = 0`)
	require.NoError(t, err)
	e.c.autoDeliver = (&captureDeliver{}).deliver
	cards := false
	e.c.progress = func(id string) (threads.Progress, bool) { return threads.Progress{CardsOnly: cards}, id == main.ID }

	ts := e.c.nowMs()
	n := 0
	say := func(role string, content any) {
		n++
		ts++
		addMainMsg(t, e, main.ID, n, ts, role, content)
		require.NoError(t, e.st.Q.SetThreadLeaf(e.ctx, db.SetThreadLeafParams{LeafEntryID: new(fmt.Sprintf("m%03d", n)), ID: main.ID}))
	}
	messages := func() []db.MainMessage {
		rows, err := e.st.Q.ListMainMessagesSince(e.ctx, db.ListMainMessagesSinceParams{ThreadID: main.ID})
		require.NoError(t, err)
		return rows
	}

	say("user", "把旧的部署删了")
	say("assistant", "已经提交删除，等你在卡上确认。")
	e.c.checkMainTurn(e.ctx, main.ID)
	assert.Empty(t, messages(), "agent 自己在等作答（回合没结束）：不兜底")

	cards = true
	e.c.checkMainTurn(e.ctx, main.ID)
	msgs := messages()
	require.Len(t, msgs, 1, "只剩确认卡：回合已结束，兜底送达")
	assert.Equal(t, "fallback", msgs[0].Source)
	assert.Equal(t, "已经提交删除，等你在卡上确认。", msgs[0].Text)
}
