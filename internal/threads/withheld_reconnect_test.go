package threads

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
)

// reconnect 模拟 agent 流断开、再接上：Core 一直在跑，它的排队区还在。
func (q queueScene) reconnect(whileAway func()) queueScene {
	q.th.mu.Lock()
	q.th.agent = nil
	q.th.mu.Unlock()
	whileAway()
	q.a = fakeAgent(16)
	q.th.mu.Lock()
	q.th.agent, q.th.agentStatus = q.a, apigen.AgentStatusReady
	q.s.onReadyLocked(q.ctx, q.th)
	q.th.mu.Unlock()
	return q
}

func (q queueScene) coreQueue(m queueFrame) map[string]any {
	return map[string]any{"steering": []any{map[string]any{"id": "s1", "text": m.Message, "images": m.Images}}, "followUp": []any{}}
}

// 断连期间打码：重连后、放行任何排队的命令之前先撤回 Core 里排着的那条。
func TestWithheldRecallAfterReconnect(t *testing.T) {
	for _, restarted := range []bool{false, true} {
		t.Run(map[bool]string{false: "只是断开", true: "没有写出时的登记"}[restarted], func(t *testing.T) {
			q := newQueueScene(t)
			q.th.mu.Lock()
			q.th.settled = false
			q.th.turnCore, q.th.turn = true, activeTurn{id: "A", core: true}
			q.th.mu.Unlock()
			q.send("steer", "look", attShot, attCat)
			queued := q.recv()
			q.answer(queued, nil)
			<-q.replies
			q = q.reconnect(func() {
				q.redact()
				if restarted { // 写出时的登记不在了（升级前发出的）
					_, err := q.st.DB.Exec("DELETE FROM sent_images")
					require.NoError(t, err)
				}
				require.NoError(t, q.s.Command(q.ctx, q.th.id, json.RawMessage(`{"type":"abort_and_deliver_queue","id":"later","orynTurn":"A"}`), nil))
			})
			var order []string
			var resent queueFrame
			for len(order) == 0 || order[len(order)-1] != "abort_and_deliver_queue" {
				m := q.recv()
				order = append(order, m.Type)
				switch m.Type {
				case "get_queue":
					q.answer(m, q.coreQueue(queued))
				case "queue_remove":
					assert.Equal(t, "s1", m.QueueID)
					q.answer(m, map[string]any{"removed": true})
				case "prompt":
					resent = m
				}
			}
			assert.Subset(t, order, []string{"get_queue", "queue_remove", "prompt"}, "放行会让模型读排队区的命令之前要撤回完：%v", order)
			if restarted { // 不按顺序猜：认不出的都去掉，并写明是第几张
				assert.Empty(t, resent.Images)
				assert.Contains(t, resent.Message, "- 第 1、2 张图片：认不出它是哪个附件")
			} else {
				require.Len(t, resent.Images, 1, "无关的图照常留下：%v", resent)
				assert.Equal(t, "D-"+attCat, resent.Images[0]["data"])
			}
			assert.True(t, strings.HasPrefix(resent.Message, "look"), resent.Message)
			assert.NotContains(t, resent.Message, attShot)
		})
	}
}

// 没打过码的线程重连时不多问一次。
func TestReconnectWithoutRedactionsDoesNotAsk(t *testing.T) {
	q := newQueueScene(t)
	q.send("steer", "look", attCat)
	q.answer(q.recv(), nil)
	<-q.replies
	q = q.reconnect(func() {})
	require.NoError(t, q.s.Command(q.ctx, q.th.id, json.RawMessage(`{"type":"abort_branch_summary"}`), nil))
	for m := q.recv(); m.Type != "abort_branch_summary"; m = q.recv() {
		assert.NotEqual(t, "get_queue", m.Type)
	}
}

// 写到一半流断了、确定没写出去的消息换一条流重发：帧上的来源已经去掉，期间打了码的内联图同样要认出来。
func TestWithheldRequeuedUnwritten(t *testing.T) {
	q := newQueueScene(t)
	b, _ := json.Marshal(map[string]any{"id": "c1", "type": "prompt", "message": "look", "images": []map[string]string{
		{"type": "image", "mimeType": "image/png", "data": "D-SHOT", "orynRef": attShot}, {"type": "image", "mimeType": "image/png", "data": "D-CAT", "orynRef": attCat}}})
	q.th.mu.Lock()
	require.NoError(t, q.s.enqueueLocked(q.th, b, &pendingCmd{cmdType: "prompt", unattended: true}))
	q.th.mu.Unlock()
	written := recvFrame(t, q.a)
	q = q.reconnect(func() {
		q.redact()
		q.th.mu.Lock()
		q.s.requeueUnwrittenLocked(q.th, [][]byte{[]byte(written)})
		q.th.mu.Unlock()
	})
	var m queueFrame
	for m = q.recv(); m.Type != "prompt"; m = q.recv() {
		if m.Type == "get_queue" {
			q.answer(m, map[string]any{"steering": []any{}, "followUp": []any{}})
		}
	}
	require.Len(t, m.Images, 1, "%v", m)
	assert.Equal(t, "D-CAT", m.Images[0]["data"])
}

// 撤回到一半 agent 重启：新进程的队列编号从头数，同号的是别的消息，不能去动它；收下它的进程没了的不重发，去掉被禁的图之后
// 还给主人，恰好一份。
func TestRecallNeverTouchesTheNextProcess(t *testing.T) {
	const lost, removed, resentUnanswered, accepted = "没有结果", "移走了还没补发", "补发了没等到应答", "补发的已收下还没读到"
	for _, stage := range []string{lost, removed, resentUnanswered, accepted} {
		t.Run(stage, func(t *testing.T) {
			q := newQueueScene(t)
			rec := &noticeRec{}
			q.s.SetSink(rec)
			q.th.mu.Lock()
			q.th.rxProc = "p1"
			q.th.settled = false
			q.th.mu.Unlock()
			q.send("steer", "look", attShot, attCat)
			queued := q.recv()
			q.answer(queued, nil)
			<-q.replies
			q.redact()
			m := q.recv()
			for ; m.Type != "get_queue"; m = q.recv() {
			}
			q.answer(m, q.coreQueue(queued))
			remove := q.recv()
			require.Equal(t, "queue_remove", remove.Type)
			_, err := q.st.DB.Exec("CREATE TABLE zz_recalled AS SELECT * FROM recalled_messages")
			require.NoError(t, err)
			if stage != lost {
				q.answer(remove, map[string]any{"removed": true})
				resent := q.recv()
				require.Equal(t, "prompt", resent.Type)
				if stage == accepted {
					q.answer(resent, nil)
				}
			}
			q = q.reconnect(func() {
				if stage == removed { // 移走之后、补发写出之前控制面退出
					_, err := q.st.DB.Exec("DELETE FROM thread_sends; INSERT INTO recalled_messages SELECT * FROM zz_recalled; UPDATE recalled_messages SET removed = 1")
					require.NoError(t, err)
					q.th.mu.Lock()
					q.th.pending, q.th.sends = map[string]*pendingCmd{}, nil
					q.th.mu.Unlock()
				}
				q.th.mu.Lock()
				q.s.endProcLocked(q.th, "agent_exited")
				q.th.rxProc = "p2"
				q.th.mu.Unlock()
			})
			require.NoError(t, q.s.Command(q.ctx, q.th.id, json.RawMessage(`{"type":"abort_branch_summary"}`), nil))
			resent := 0
			for m := q.recv(); m.Type != "abort_branch_summary"; m = q.recv() {
				switch m.Type {
				case "get_queue": // 新进程里同号的是别的消息
					q.answer(m, map[string]any{"steering": []any{map[string]any{"id": "s1", "text": "innocent"}}, "followUp": []any{}})
				case "queue_remove":
					t.Fatalf("按旧编号动了新进程的队列：%v", m)
				case "prompt":
					resent++
					require.Len(t, m.Images, 1)
					assert.Equal(t, "D-"+attCat, m.Images[0]["data"])
				}
			}
			assert.Zero(t, resent, "收下它的进程没了，不自动发给新的")
			var d ComposerDraft
			require.Eventually(t, func() bool {
				d, err = q.s.GetComposerDraft(q.ctx, q.th.id)
				return err == nil && len(d.Conflicts) > 0
			}, 10*time.Second, 5*time.Millisecond)
			require.Len(t, d.Conflicts, 1)
			assert.Contains(t, d.Conflicts[0].Text, "look")
			assert.Contains(t, d.Conflicts[0].State, attCat)
			assert.NotContains(t, d.Conflicts[0].State, attShot, "被禁的图不放回")
			require.Eventually(t, func() bool {
				rec.mu.Lock()
				defer rec.mu.Unlock()
				return slices.ContainsFunc(rec.list, func(s string) bool { return strings.Contains(s, "无法确认") }) == (stage != removed)
			}, 10*time.Second, 5*time.Millisecond)
		})
	}
}

// agent 就绪之前补放的排队区变化不能把补撤回卡住：它的查询若排在就绪前的队列里，就绪后的补撤回又等着它，主人的命令就一直发不出去。
func TestQueueUpdateBeforeReadyDoesNotBlock(t *testing.T) {
	q := newQueueScene(t)
	q.redact()
	q.th.mu.Lock()
	q.th.settled = false
	q.th.agent = nil
	q.th.mu.Unlock()
	update, _ := json.Marshal(map[string]any{"type": "queue_update", "steering": []any{map[string]any{"id": "s1", "text": "look", "images": []any{map[string]any{"type": "image", "data": "D", "mimeType": "image/png"}}}}, "followUp": []any{}})
	q.s.onFrame(q.ctx, q.th, q.th.orbID, update)
	time.Sleep(50 * time.Millisecond)
	require.NoError(t, q.s.Command(q.ctx, q.th.id, json.RawMessage(`{"type":"abort_branch_summary"}`), nil))
	q = q.reconnect(func() {})
	for m := q.recv(); m.Type != "abort_branch_summary"; m = q.recv() {
		if m.Type == "get_queue" {
			q.answer(m, map[string]any{"steering": []any{}, "followUp": []any{}})
		}
	}
}

// 连不上 agent 时「不等了」直接报错：排到恢复之后，停掉的可能是下一轮的重试。
func TestAbortRetryNotQueuedWhileUnreachable(t *testing.T) {
	q, _ := steered(t)
	q = q.restarted()
	err := q.s.Command(q.ctx, q.th.id, json.RawMessage(`{"type":"abort_retry"}`), noReply)
	assert.Equal(t, CodeAgentUnavailable, stopCode(err))
	q.th.mu.Lock()
	defer q.th.mu.Unlock()
	assert.Empty(t, q.th.queue)
}
