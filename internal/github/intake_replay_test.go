package github

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/threads"
)

func TestReplayComment(t *testing.T) {
	for _, state := range []string{"已送达", "过期", "放弃", "归档换线程"} {
		t.Run(state, func(t *testing.T) {
			e := newListenEnv(t)
			ev := issueCommentEvent(12, true, "alice", "recheck")
			g := e.deliver("issue_comment", ev)
			wantThread := e.thr
			switch state {
			case "过期", "放弃":
				code := "archived"
				if state == "过期" {
					code = "queue_full"
					e.clock.Add(outboxMaxAge)
				}
				e.s.th = &failingThreads{stubThreads: e.th, err: &threads.Error{Code: code}}
				e.clock.Add(time.Minute)
				e.s.flush(e.ctx)
				e.drain()
				e.s.th = e.th
				require.Empty(t, e.delivered())
			default:
				e.flushed()
				if state == "归档换线程" {
					_, err := e.st.DB.ExecContext(e.ctx, `UPDATE threads SET archived_at = 1 WHERE id = ?`, e.thr)
					require.NoError(t, err)
					wantThread = e.workThread(e.prj)
					e.linkPull(wantThread, 12)
				}
			}
			require.Zero(t, e.pendingReplies())
			require.NoError(t, e.s.ReplayDelivery(e.ctx, g))
			require.Error(t, e.s.ReplayDelivery(e.ctx, g), "重放还没处理完")
			e.restart() // 没来得及消费内存任务
			require.Equal(t, "handled", e.delivery(g).Outcome)
			e.s.emitRest(e.ctx, "rest:late", "issue_comment", ev)
			e.drain()
			msg := e.flushed()
			assert.Contains(t, msg, wantThread+"\n[Oryn GitHub event")
			items := eventOf(t, msg).Items
			require.Len(t, items, 1, "重放只增加一次，迟到的轮询不再送")
			assert.Equal(t, "recheck", items[0].Body)
			assert.Equal(t, relWriter, items[0].Relation)
		})
	}
}

func TestReplayFirstSuccessfulDelivery(t *testing.T) {
	e := newListenEnv(t)
	ev := reviewCommentEvent(13, "alice", "file.go", 5, "check")
	g := e.deliver("pull_request_review_comment", ev)
	require.Equal(t, "ignored:no_thread", e.delivery(g).Outcome)
	e.linkPull(e.thr, 13)
	require.NoError(t, e.s.ReplayDelivery(e.ctx, g))
	e.drain()
	require.Equal(t, "check", eventOf(t, e.flushed()).Items[0].Body)
	e.s.emitRest(e.ctx, "rest:late", "pull_request_review_comment", ev)
	e.drain()
	assert.Zero(t, e.pendingReplies(), "手动重放首次送达，轮询不重复送")
	require.NoError(t, e.s.ReplayDelivery(e.ctx, g))
	e.drain()
	assert.Equal(t, "check", eventOf(t, e.flushed()).Items[0].Body)
}

func TestReplayReviewWaitsForQuota(t *testing.T) {
	e := newListenEnv(t)
	ev := reviewEvent(12, "alice", "commented", "hold")
	ev["review"].(map[string]any)["id"] = 501
	g := e.deliver("pull_request_review", ev)
	e.flushed()
	e.clock.Add(permTTL)
	e.exhaustFor(40 * time.Minute)
	require.NoError(t, e.s.ReplayDelivery(e.ctx, g))
	e.drain()
	require.Error(t, e.s.ReplayDelivery(e.ctx, g))
	e.permBroken("")
	e.restart()
	require.Zero(t, e.pendingReplies())
	e.clock.Add(40 * time.Minute)
	e.retryDeliveries()
	assert.Equal(t, "hold", eventOf(t, e.flushed()).Items[0].Body)
	e.setPerm("alice", "read")
	e.clock.Add(permTTL)
	require.NoError(t, e.s.ReplayDelivery(e.ctx, g))
	e.drain()
	assert.Equal(t, "ignored:no_write_access", e.delivery(g).Outcome)
	assert.Zero(t, e.pendingReplies())
}
