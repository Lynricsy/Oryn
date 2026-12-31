package github

import (
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestIntakeCannotCheck(t *testing.T) {
	for _, cause := range []string{"没有push", "403", "404", "未连接"} {
		t.Run(cause, func(t *testing.T) {
			e := newListenEnv(t)
			e.linkPull(e.workThread(e.prj), 13)
			block := func() {
				e.clock.Add(permTTL + time.Second)
				switch cause {
				case "没有push":
					e.setPerm("owner", "read")
				case "未连接":
					require.NoError(t, e.s.Disconnect(e.ctx, slotUser))
				default:
					e.fake.Lock()
					e.fake.Fail = map[string]int{}
					for _, login := range []string{"alice", "bob"} {
						e.fake.Fail["GET /repositories/42/collaborators/"+login+"/permission"] = map[string]int{"403": 403, "404": 404}[cause]
					}
					e.fake.Unlock()
				}
			}
			block()
			for _, number := range []int64{12, 13} {
				for _, author := range []string{"alice", "bob", "alice"} {
					e.deliver("issue_comment", issueCommentEvent(number, true, author, "blocked"))
				}
			}
			assert.Zero(t, e.outboxCount())
			require.Len(t, e.n.posts, 2)
			for i, msg := range e.n.posts {
				assert.Contains(t, msg, "@alice「blocked」")
				assert.Contains(t, msg, "acme/widgets#"+itoa(int64(12+i)))
				assert.Contains(t, msg, "维护者")
			}
			e.permBroken("")
			e.setPerm("owner", "admin")
			if cause == "未连接" {
				require.NoError(t, e.connect(slotUser, "again", "owner"))
			}
			e.clock.Add(permTTL + time.Second)
			e.mustHandle("issue_comment", issueCommentEvent(12, true, "alice", "back"))
			assert.Equal(t, relWriter, eventOf(t, e.flushed()).Items[0].Relation)
			block()
			e.deliver("pull_request_review", reviewEvent(12, "alice", "commented", "again"))
			assert.Len(t, e.n.posts, 3)
			assert.Zero(t, e.pendingReplies())
		})
	}
}
