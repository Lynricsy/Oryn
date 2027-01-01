package coord

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/secrets"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

func TestHeldQuestionPrepare(t *testing.T) {
	e := newEnv(t, true)
	chat := e.spaceChat(e.space("Alpha", ""))
	id := e.ask(chat, `{"question":"选哪些？","options":[{"label":"甲"},{"label":"乙"}],"multi":true}`)
	_, _, err := e.c.PrepareHeldQuestion(e.ctx, "other", id, []int{0}, "")
	assert.Equal(t, CodeNotFound, errCode(err))
	for _, selected := range [][]int{nil, {-1}, {2}} {
		_, _, err := e.c.PrepareHeldQuestion(e.ctx, chat.ID, id, selected, " ")
		assert.Equal(t, CodeInvalid, errCode(err))
	}
	e.clk.Add(questionTTL - 5*time.Second)
	body, immediate, err := e.c.PrepareHeldQuestion(e.ctx, chat.ID, id, []int{1, 0, 1}, "  都选  ")
	require.NoError(t, err)
	assert.JSONEq(t, `{"selected":[0,1],"text":"都选"}`, string(body))
	assert.False(t, immediate)
	e.clk.Add(time.Millisecond)
	_, immediate, err = e.c.PrepareHeldQuestion(e.ctx, chat.ID, id, nil, "再等等")
	require.NoError(t, err)
	assert.True(t, immediate)
	assert.Equal(t, questionPending, e.question(id).State)
}

// 只在交付边界布置在途记录，不启动计时器；分别控制认领、撤回提问和到期的先后。
func (e *env) holdQuestion(threadID, id string) string {
	e.t.Helper()
	heldID := "held-" + id
	n, err := e.st.Q.InsertHeldAnswer(e.ctx, db.InsertHeldAnswerParams{
		ID: heldID, ThreadID: threadID, RequestID: id, Kind: "question", Key: heldID,
		BodyEnc: []byte{1}, HeldAt: 1, SendAt: 3001,
	})
	require.NoError(e.t, err)
	require.EqualValues(e.t, 1, n)
	return heldID
}

func (e *env) claimQuestion(heldID string) {
	e.t.Helper()
	n, err := e.st.Q.ClaimHeldAnswer(e.ctx, db.ClaimHeldAnswerParams{ID: heldID, Now: 3001})
	require.NoError(e.t, err)
	require.EqualValues(e.t, 1, n)
}

func TestHeldQuestionAtomicDelivery(t *testing.T) {
	e := newEnv(t, true)
	sink := &captureDeliver{}
	e.c.autoDeliver = sink.deliver
	chat := e.spaceChat(e.space("Alpha", ""))
	id := e.ask(chat, yesNo)
	body, _, err := e.c.PrepareHeldQuestion(e.ctx, chat.ID, id, []int{1}, " 周一 ")
	require.NoError(t, err)
	heldID := e.holdQuestion(chat.ID, id)
	// 还没认领，置 sent 会影响零行，结卡和待投递消息都必须回滚。
	_, err = e.c.DeliverHeldQuestion(e.ctx, chat.ID, id, heldID, body)
	require.Error(t, err)
	q := e.question(id)
	require.Equal(t, questionPending, q.State)
	assert.Nil(t, q.Message)
	assert.Empty(t, q.Answer)
	e.claimQuestion(heldID)
	reason, err := e.c.DeliverHeldQuestion(e.ctx, chat.ID, id, heldID, body)
	require.NoError(t, err)
	assert.Empty(t, reason)
	held, err := e.st.Q.GetHeldAnswer(e.ctx, heldID)
	require.NoError(t, err)
	assert.Equal(t, "sent", held.State)
	assert.Nil(t, held.BodyEnc)
	q = e.question(id)
	assert.Equal(t, questionAnswered, q.State)
	assert.Equal(t, "周一", q.Answer)
	assert.Equal(t, "[1]", q.Selected)
	assert.Equal(t, q.SettledAt, held.SettledAt)
	reason, err = e.c.DeliverHeldQuestion(e.ctx, chat.ID, id, heldID, body)
	assert.Equal(t, CodeQuestionAnswered, errCode(err))
	assert.Equal(t, apigen.HeldAnswerAnswered, reason)
	e.delivered(id)
	msgs := sink.to(chat.ID)
	require.Len(t, msgs, 1)
	assert.Contains(t, msgs[0].Text, `"selected":["先等等"],"descriptions":["等 CI"],"text":"周一"`)
}

func TestHeldQuestionWithdrawnOrExpired(t *testing.T) {
	e := newEnv(t, true)
	e.c.autoDeliver = (&captureDeliver{}).deliver
	chat := e.spaceChat(e.space("Alpha", ""))
	for _, tc := range []struct {
		state, code string
		reason      apigen.HeldAnswerReason
	}{
		{questionWithdrawn, CodeQuestionWithdrawn, apigen.HeldAnswerWithdrawn},
		{questionExpired, CodeQuestionExpired, apigen.HeldAnswerExpired},
	} {
		id := e.ask(chat, yesNo)
		body, _, err := e.c.PrepareHeldQuestion(e.ctx, chat.ID, id, nil, "周一")
		require.NoError(t, err)
		heldID := e.holdQuestion(chat.ID, id)
		if tc.state == questionWithdrawn {
			r := e.call(chat, ToolWithdrawQuestion, `{"questionId":"`+id+`","reason":"无需回答"}`, true)
			require.False(t, r.IsError, r.Text)
		} else {
			e.clk.Add(questionTTL)
		}
		e.claimQuestion(heldID)
		reason, err := e.c.DeliverHeldQuestion(e.ctx, chat.ID, id, heldID, body)
		assert.Equal(t, tc.code, errCode(err))
		assert.Equal(t, tc.reason, reason)
		q := e.question(id)
		assert.Equal(t, tc.state, q.State)
		assert.Empty(t, q.Answer)
		assert.NotContains(t, deref(q.Message), "周一")
	}
}

func TestHeldQuestionDirectConflict(t *testing.T) {
	e := newEnv(t, true)
	// threads 插入暂存时会用真实时钟再次检查卡片有效期。
	e.clk.Add(time.Since(e.clk.Now()))
	e.c.autoDeliver = (&captureDeliver{}).deliver
	chat := e.spaceChat(e.space("Alpha", ""))
	box, err := secrets.New(make([]byte, 32))
	require.NoError(t, err)
	require.NoError(t, e.th.StartHeldAnswers(box, e.c, nil, nil))
	for _, state := range []string{questionAnswered, questionDismissed} {
		id := e.ask(chat, yesNo)
		var req apigen.HoldAnswerRequest
		req.Key = "held-" + id
		req.Question = &struct {
			ID       apigen.OwnerQuestionID `json:"id"`
			Selected []int                  `json:"selected,omitempty"`
			Text     *string                `json:"text,omitempty"`
			ThreadID apigen.ThreadID        `json:"threadId"`
		}{ThreadID: chat.ID, ID: id, Selected: []int{0}}
		// 模拟直接回答已读到 pending 后，另一台设备才抢到暂存。
		row := e.question(id)
		held, err := e.th.HoldAnswer(e.ctx, req)
		require.NoError(t, err)
		require.Equal(t, apigen.HeldAnswerHeld, held.State)
		var answer questionAnswer
		if state == questionAnswered {
			answer.Text = "直接回答"
		}
		require.ErrorIs(t, e.c.settleQuestion(e.ctx, row, state, answer, "", ""), errQuestionHeld)
		done := make(chan error, 1)
		go func() {
			if state == questionDismissed {
				done <- e.c.DismissQuestion(e.ctx, chat.ID, id)
			} else {
				done <- e.c.AnswerQuestion(e.ctx, chat.ID, id, nil, answer.Text)
			}
		}()
		// 另一份无效回答也要先等，不能跳过入口检查直接返回参数错误。
		ctx, cancel := context.WithTimeout(e.ctx, 100*time.Millisecond)
		err = e.c.AnswerQuestion(ctx, chat.ID, id, nil, "")
		cancel()
		require.ErrorIs(t, err, context.DeadlineExceeded)
		require.Equal(t, questionPending, e.question(id).State)
		undone, err := e.th.UndoHeldAnswer(e.ctx, held.ID)
		require.NoError(t, err)
		require.Equal(t, apigen.HeldAnswerUndone, undone.State)
		select {
		case err := <-done:
			require.NoError(t, err)
		case <-time.After(5 * time.Second):
			t.Fatal("撤回后原来的直接作答没有继续")
		}
		q := e.question(id)
		assert.Equal(t, state, q.State)
		assert.Equal(t, answer.Text, q.Answer)
		assert.Equal(t, "[]", q.Selected)
	}
}
