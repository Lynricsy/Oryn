package orbdrt

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/orbsock"
)

// M53：github.prepare 带 mount 时在该关联仓库里执行、按关联项目的门禁现查（github_gates 带 mount）并上报该仓库的 HEAD；
// 没挂载或克隆失败的挂载名回 invalid_params，什么都不执行。
func TestGithubPrepareLinkedMount(t *testing.T) {
	main := newPrepRepo(t)
	main.commit("a.txt", "feat: a")
	linked := newPrepRepo(t)
	head := linked.commit("b.txt", "feat: b")
	cp := newFakeCP(t)
	rt := startRuntime(t, cp, nil)
	cp.waitNotif(t, 0, "hello", nil)
	setWorkdir(rt, main.dir)
	dir := rt.linkedMountDir("core")
	require.NoError(t, os.MkdirAll(filepath.Dir(dir), 0o755))
	require.NoError(t, os.Rename(linked.dir, dir))
	require.NoError(t, rt.writeLinkedArtifacts([]linkedRecord{
		{Mount: "core", Path: dir, Ok: true},
		{Mount: "broken", Path: rt.linkedMountDir("broken"), Error: "git clone: boom"},
	}))

	fg := &fakeGates{}
	fg.set(apigen.GitHubGates{Push: true, CheckCmd: new("pwd")}, hashA)
	reports := make(chan apigen.LinkCtlGithubPrepareReportParams, 4)
	cp.extra = func(method string, params json.RawMessage) (any, bool, error) {
		switch method {
		case string(apigen.MethodGithubCall):
			return fg.handle(params)
		case string(apigen.MethodGithubPrepareReport):
			var p apigen.LinkCtlGithubPrepareReportParams
			_ = json.Unmarshal(params, &p)
			reports <- p
			return apigen.LinkCtlOkResult{Ok: true}, true, nil
		}
		return nil, false, nil
	}

	raw, err := sockCall(t, rt, orbsock.MethodGithubPrepare, orbsock.GithubPrepareParams{ThreadID: libThread, Level: "push", Mount: "core"}, nil)
	require.NoError(t, err)
	var res PrepareResult
	require.NoError(t, json.Unmarshal(raw, &res))
	require.True(t, res.OK, "%+v", res)
	assert.Equal(t, head, res.SHA, "关联仓库的 HEAD")
	assert.Equal(t, map[string]any{"mount": "core"}, fg.lastQuery().Params)
	assert.Equal(t, head, recvReport(t, reports).Sha)

	for _, m := range []string{"nope", "broken", "../x"} {
		_, err := sockCall(t, rt, orbsock.MethodGithubPrepare, orbsock.GithubPrepareParams{ThreadID: libThread, Level: "push", Mount: m}, nil)
		assert.Equal(t, orbsock.CodeInvalidParams, sockErrCode(err), m)
	}
	assert.Equal(t, 1, fg.queryCount(), "无效挂载不现查门禁")
	assert.Empty(t, reports)
}
