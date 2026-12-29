package github

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

func (e *testEnv) exhaustFor(d time.Duration) {
	e.fake.Lock()
	defer e.fake.Unlock()
	e.fake.ExhaustedUntil = e.clock.Now().Add(d)
}

func TestIntakeQuota(t *testing.T) {
	for _, restart := range []bool{false, true} {
		t.Run(map[bool]string{false: "等待", true: "重启"}[restart], func(t *testing.T) {
			e := newListenEnv(t)
			e.exhaustFor(40 * time.Minute)
			first := issueCommentEvent(12, true, "alice", "first")
			first["comment"].(map[string]any)["author_association"] = "MEMBER"
			g := e.deliver("issue_comment", first)
			e.deliver("pull_request_review", reviewEvent(12, "owner", "approved", "second"))
			third := reviewCommentEvent(12, "carol", "a.go", 1, "third")
			third["comment"].(map[string]any)["author_association"] = "MEMBER"
			e.deliver("pull_request_review_comment", third)
			if restart {
				e.restart()
			}
			for range 3 {
				e.retryDeliveries()
			}
			assert.Zero(t, e.delivery(g).Attempts)
			require.Zero(t, e.outboxCount(), "额度耗尽不能降级或让主人越过前一条")
			e.permBroken("")
			e.clock.Add(35 * time.Minute)
			e.retryDeliveries()
			require.Zero(t, e.outboxCount(), "恢复时刻前不再查")
			e.retryDeliveries()
			items := eventOf(t, e.flushed()).Items
			require.Len(t, items, 3)
			assert.Equal(t, []string{"first", "second", "third"}, []string{items[0].Body, items[1].Body, items[2].Body})
			assert.Equal(t, []relation{relWriter, relOwner, relExternal}, []relation{items[0].Relation, items[1].Relation, items[2].Relation})
			e.restart()
			e.s.flush(e.ctx)
			assert.Len(t, e.delivered(), 1)
			assert.Empty(t, e.n.posts)
		})
	}
	t.Run("另一仓库同编号", func(t *testing.T) {
		e := newListenEnv(t)
		require.NoError(t, e.st.Q.UpsertGithubPull(e.ctx, db.UpsertGithubPullParams{RepoID: 77, Number: 12, RepoFullName: "up/widgets", State: "open", HtmlUrl: "https://github.com/up/widgets/pull/12"}))
		_, err := e.st.Q.LinkThreadPullViaEgress(e.ctx, db.LinkThreadPullViaEgressParams{ThreadID: e.thr, RepoID: 77, Number: 12, LinkedAt: 1})
		require.NoError(t, err)
		e.exhaustFor(40 * time.Minute)
		g := e.deliver("issue_comment", issueCommentEvent(12, true, "alice", "waiting"))
		e.permBroken("")
		other := issueCommentEvent(12, true, "owner", "other")
		other["repository"] = map[string]any{"id": 77, "full_name": "up/widgets"}
		e.mustHandle("issue_comment", other)
		require.Equal(t, "other", eventOf(t, e.flushed()).Items[0].Body)
		e.retryDeliveries()
		assert.NotEqual(t, "handled", e.delivery(g).Outcome)
	})
	t.Run("触发", func(t *testing.T) {
		e := newTrustEnv(t)
		e.trustRule(apigen.Mention)
		e.exhaustFor(40 * time.Minute)
		ev := issueCommentEvent(7, false, "alice", "@oryn-bot go")
		ev["issue"].(map[string]any)["user"] = who("alice")
		e.settle("issue_comment", ev)
		require.Empty(t, e.ct.created())
		e.permBroken("")
		e.clock.Add(40 * time.Minute)
		e.retryDeliveries()
		require.Len(t, e.ct.created(), 1)
		assert.False(t, e.ct.created()[0].Untrusted)
	})
}

func TestIntakeDuplicate(t *testing.T) {
	t.Run("首条提及不会再回流", func(t *testing.T) {
		e := newTrustEnv(t)
		e.trustRule(apigen.Mention)
		ev := issueCommentEvent(7, false, "alice", "@oryn-bot go")
		e.mustHandle("issue_comment", ev)
		require.Len(t, e.ct.created(), 1)
		e.restart()
		e.s.emitRest(e.ctx, restGUID("issue_comment", "created", "acme/widgets", ev["comment"].(map[string]any)["id"], "2026-12-29T00:00:00Z"), "issue_comment", ev)
		e.drain()
		assert.Zero(t, e.pendingReplies())
	})
	for _, restFirst := range []bool{false, true} {
		t.Run(map[bool]string{true: "轮询先到", false: "webhook先到"}[restFirst], func(t *testing.T) {
			e := newListenEnv(t)
			ev := issueCommentEvent(12, true, "alice", "once")
			webhook := func() { e.deliver("issue_comment", ev) }
			rest := func() {
				e.s.emitRest(e.ctx, restGUID("issue_comment", "created", "acme/widgets", ev["comment"].(map[string]any)["id"], "2026-12-29T00:00:00Z"), "issue_comment", ev)
				e.drain()
			}
			if restFirst {
				webhook, rest = rest, webhook
			}
			webhook()
			require.Equal(t, "once", eventOf(t, e.flushed()).Items[0].Body)
			e.restart()
			rest()
			e.clock.Add(time.Minute)
			e.s.flush(e.ctx)
			assert.Len(t, e.delivered(), 1)
		})
	}
}

func TestIntakeQuotaRestartBeforeReset(t *testing.T) {
	e := newListenEnv(t)
	e.exhaustFor(40 * time.Minute)
	g := e.deliver("issue_comment", issueCommentEvent(12, true, "alice", "one"))
	require.Error(t, e.s.ReplayDelivery(e.ctx, g))
	e.permBroken("")
	e.restart()
	e.deliver("issue_comment", issueCommentEvent(12, true, "owner", "two"))
	e.restart()
	assert.Zero(t, e.outboxCount())
	e.clock.Add(40 * time.Minute)
	e.s.recoverPending(e.ctx)
	e.drain()
	items := eventOf(t, e.flushed()).Items
	require.Len(t, items, 2)
	assert.Equal(t, "one", items[0].Body)
	assert.Equal(t, "two", items[1].Body)
}

func TestIntakeOnlyQuotaHeadExpires(t *testing.T) {
	e := newListenEnv(t)
	e.exhaustFor(48 * time.Hour)
	e.deliver("issue_comment", issueCommentEvent(12, true, "alice", "head"))
	e.deliver("issue_comment", issueCommentEvent(12, true, "owner", "next"))
	e.clock.Add(25 * time.Hour)
	e.permBroken("")
	e.retryDeliveries()
	require.Len(t, e.n.posts, 1)
	assert.Contains(t, e.n.posts[0], "@alice「head」")
	items := eventOf(t, e.flushed()).Items
	require.Len(t, items, 1)
	assert.Equal(t, "next", items[0].Body)
}

func TestIntakeQuotaBounds(t *testing.T) {
	e := newListenEnv(t)
	e.exhaustFor(48 * time.Hour)
	for i := range maxPerLinkPerHour + 2 {
		e.deliver("issue_comment", issueCommentEvent(12, true, "alice", "msg"+itoa(int64(i))))
	}
	require.Len(t, e.n.posts, 1)
	assert.Contains(t, e.n.posts[0], "@alice「msg20」")
	e.clock.Add(24 * time.Hour)
	e.retryDeliveries()
	assert.Empty(t, e.s.waiting)
	assert.Zero(t, e.outboxCount())
	assert.Len(t, e.n.posts, 2, "超时与排满各通知一次")
}
