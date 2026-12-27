package egress

import (
	"net/http"
	"testing"

	"github.com/stretchr/testify/assert"
)

// 「换人查」的检查环境：GitHub 上什么都不能写（评论与 review 也不行），不能推送；读照常。
func TestGateCheckOnly(t *testing.T) {
	e := newThreadEnv(t, ThreadGates{CheckOnly: true})
	base := "/gh/api.github.com/repos/acme/widgets"
	gqlURL := "/gh/api.github.com/graphql"
	e.denied("评论", "POST", base+"/issues/3/comments", []byte(`{"body":"looks good"}`), denyCheckOnly)
	e.denied("review", "POST", base+"/pulls/3/reviews", []byte(`{"event":"COMMENT","body":"ok"}`), denyCheckOnly)
	e.denied("建 issue", "POST", base+"/issues", []byte(`{"title":"x"}`), denyCheckOnly)
	e.denied("合并", "PUT", base+"/pulls/3/merge", []byte(`{}`), denyCheckOnly)
	e.denied("删分支", "DELETE", base+"/git/refs/heads/x", nil, denyCheckOnly)
	e.denied("GraphQL 写", "POST", gqlURL, []byte(`{"query":"mutation { addComment(input: {subjectId: \"I_1\", body: \"x\"}) { clientMutationId } }"}`), denyCheckOnly)

	code, out := e.send("GET", "/git/github.com/acme/widgets.git/info/refs?service=git-receive-pack", nil, nil)
	assert.Equal(t, http.StatusForbidden, code)
	assert.Contains(t, out, denyCheckOnly)
	code, _ = e.send("GET", "/git/github.com/acme/widgets.git/info/refs?service=git-upload-pack", nil, nil)
	assert.Equal(t, http.StatusOK, code, "拉取照常")
	code, _ = e.send("GET", base+"/pulls/3", nil, nil)
	assert.NotEqual(t, http.StatusForbidden, code, "读照常")
}
