package github

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/store/storetest"
)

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
