package github

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/store/storetest"
)

func TestFlushIdentityReadFailure(t *testing.T) {
	for _, persistent := range []bool{false, true} {
		t.Run(map[bool]string{false: "临时故障", true: "达到提醒上限"}[persistent], func(t *testing.T) {
			e := newListenEnv(t)
			e.mustHandle("issue_comment", issueCommentEvent(12, true, "alice", "first"))
			e.mustHandle("issue_comment", issueCommentEvent(12, true, "owner", "second"))
			restore := storetest.Break(t, e.st, "github_identities")
			for i, wait := range []time.Duration{debounce, 30 * time.Second, time.Minute, 2 * time.Minute} {
				e.clock.Add(wait)
				e.s.flush(e.ctx)
				e.s.flush(e.ctx)
				assert.Empty(t, e.delivered())
				assert.Equal(t, 2, e.pendingReplies())
				if i < 2 {
					assert.Empty(t, e.n.posts)
				} else {
					require.Len(t, e.n.posts, 1)
					assert.Contains(t, e.n.posts[0], "acme/widgets#12")
					assert.Contains(t, e.n.posts[0], "@alice「first」")
					assert.Contains(t, e.n.posts[0], "重试")
				}
				if !persistent {
					break
				}
			}
			restore()
			e.s.flush(e.ctx)
			require.Empty(t, e.delivered(), "退避期内不空转")
			e.clock.Add(4 * time.Minute)
			e.s.flush(e.ctx)
			e.s.flush(e.ctx)
			require.Len(t, e.delivered(), 1)
			items := eventOf(t, e.delivered()[0]).Items
			require.Len(t, items, 2)
			assert.Equal(t, []relation{relWriter, relOwner}, []relation{items[0].Relation, items[1].Relation})
			assert.Zero(t, e.pendingReplies())
		})
	}
}

func TestIntakeStore(t *testing.T) {
	for _, table := range []string{"github_identities", "projects"} {
		t.Run(table, func(t *testing.T) {
			e := newListenEnv(t)
			restore := storetest.Break(t, e.st, table)
			g := e.deliver("issue_comment", issueCommentEvent(12, true, "owner", "retry me"))
			assert.Equal(t, "pending", e.delivery(g).Outcome)
			restore()
			e.retryDeliveries()
			e.retryDeliveries()
			items := eventOf(t, e.flushed()).Items
			require.Len(t, items, 1)
			assert.Equal(t, "retry me", items[0].Body)
			assert.Equal(t, relOwner, items[0].Relation)
			assert.Empty(t, e.n.posts)
		})
		t.Run(table+"超限", func(t *testing.T) {
			e := newListenEnv(t)
			for i := range 2 {
				restore := storetest.Break(t, e.st, table)
				g := e.deliver("pull_request_review", reviewEvent(12, "alice", "commented", "read this"))
				e.retryDeliveries()
				assert.Len(t, e.n.posts, i)
				e.retryDeliveries()
				assert.EqualValues(t, 3, e.delivery(g).Attempts)
				e.settle("issue_comment", issueCommentEvent(12, true, "owner", "also lost"))
				require.Len(t, e.n.posts, i+1)
				assert.Contains(t, e.n.posts[i], "@alice「read this」")
				assert.Contains(t, e.n.posts[i], "acme/widgets#12")
				assert.Contains(t, e.n.posts[i], "GitHub")
				assert.NotContains(t, e.n.posts[i], "SQL")
				restore()
				e.mustHandle("issue_comment", issueCommentEvent(12, true, "owner", "recovered"))
				items := eventOf(t, e.flushed()).Items
				require.Len(t, items, 1)
				assert.Equal(t, "recovered", items[0].Body)
			}
		})
	}
}
