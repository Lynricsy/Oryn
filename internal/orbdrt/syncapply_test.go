package orbdrt

import (
	"bytes"
	"errors"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
)

// 把一台环境的改动放进另一台：文件、没提交的状态都一样，来源不动；已经有线程的环境不让覆盖。
func TestSyncApply(t *testing.T) {
	srcCP := newFakeCP(t)
	srcRT := startRuntime(t, srcCP, nil)
	src := newOrbHTTP(t, srcCP, srcRT)
	from := newGitFixture(t, srcRT.home)
	setWorkdir(srcRT, from.repo)
	before := gitIn(t, from.home, from.repo, "status", "--porcelain")
	st, _ := syncPrepareReq(src, apigen.OrbSyncPrepareRequest{Have: []string{from.base}, Force: new(true)}, http.StatusOK)
	require.NotNil(t, st.Bundle)
	_, bundle := src.do(http.MethodGet, "/sync/bundle", url.Values{"id": {st.Bundle.ID}}, nil, nil)

	dstCP := newFakeCP(t)
	dstRT := startRuntime(t, dstCP, nil)
	dst := newOrbHTTP(t, dstCP, dstRT)
	repo := filepath.Join(dstRT.home, "workspace", "repo")
	gitIn(t, dstRT.home, dstRT.home, "clone", "-q", from.origin, repo)
	setWorkdir(dstRT, repo)
	writeFile(t, filepath.Join(repo, "left-by-setup.txt"), "x")
	writeFile(t, filepath.Join(repo, "ignored.log"), "cache")

	q := url.Values{"head": {st.Head}, "snapshot": {st.Snapshot}}
	resp, b := dst.do(http.MethodPost, "/sync/apply", q, bytes.NewReader(bundle), nil)
	require.Equal(t, http.StatusOK, resp.StatusCode, string(b))

	assert.Equal(t, from.c1, gitIn(t, dstRT.home, repo, "rev-parse", "HEAD"))
	tree := func(home, dir string) map[string]string {
		out := map[string]string{}
		for _, name := range strings.Split(gitIn(t, home, dir, "ls-files", "--cached", "--others", "--exclude-standard"), "\n") {
			b, err := os.ReadFile(filepath.Join(dir, name))
			if errors.Is(err, os.ErrNotExist) { // 删掉但还没暂存的
				continue
			}
			require.NoError(t, err)
			out[name] = string(b)
		}
		return out
	}
	got := tree(dstRT.home, repo)
	assert.Equal(t, tree(from.home, from.repo), got, "文件一字不差，setup 留下的不混进来")
	assert.Contains(t, got, "new.txt")
	assert.NotEmpty(t, gitIn(t, dstRT.home, repo, "status", "--porcelain"), "没提交的仍显示为没提交")
	kept, err := os.ReadFile(filepath.Join(repo, "ignored.log"))
	require.NoError(t, err)
	assert.Equal(t, "cache", string(kept), "被忽略的依赖留着")
	assert.Equal(t, before, gitIn(t, from.home, from.repo, "status", "--porcelain"), "来源不动")

	resp, b = dst.do(http.MethodPost, "/sync/apply", url.Values{"head": {"main"}, "snapshot": {st.Snapshot}}, nil, nil)
	assert.Equal(t, http.StatusBadRequest, resp.StatusCode, string(b))

	dstRT.mu.Lock()
	dstRT.threads["T-1"] = &thread{}
	dstRT.mu.Unlock()
	resp, b = dst.do(http.MethodPost, "/sync/apply", q, bytes.NewReader(bundle), nil)
	dstRT.mu.Lock()
	delete(dstRT.threads, "T-1")
	dstRT.mu.Unlock()
	assert.Equal(t, "orb_in_use", dst.errCode(resp, b, http.StatusConflict))
}
