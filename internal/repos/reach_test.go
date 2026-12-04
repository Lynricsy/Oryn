package repos

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// TestHeadReachHosted 覆盖托管仓库上的推送核对：分支或标签可达才算已推送，refs/oryn/saved/* 不算；
// 未推送数只在边界可达、列表完整时给出，仓库里存在但到达不了的提交（分支被删）和缺失的提交都算未推送。
func TestHeadReachHosted(t *testing.T) {
	e := newTestEnv(t, nil, nil, nil)
	ctx := context.Background()
	id := e.hostedProject(t, "main")
	_, ok, err := e.svc.HeadReach(ctx, id, "0123456789abcdef0123456789abcdef01234567", "", nil, false)
	require.NoError(t, err)
	assert.False(t, ok, "托管仓库还没建：没有可读的仓库")

	_, err = e.svc.InitHosted(ctx, id, "main", true, testIdentity)
	require.NoError(t, err)
	bare := e.svc.dir(id)
	w := newBaselineWork(t, bare)
	boundary := w.commit(nil) // 推到 refs/heads/c1
	// 线程在 boundary 之上提交两次：x1 推上去后分支被删（对象留在仓库里但到达不了），x2 从没推送
	gitCmd(t, w.dir, "commit", "-q", "--allow-empty", "-m", "x1")
	x1 := gitCmd(t, w.dir, "rev-parse", "HEAD")
	gitCmd(t, w.dir, "push", "-q", "origin", "HEAD:refs/heads/tmp")
	gitCmd(t, w.dir, "push", "-q", "origin", ":refs/heads/tmp")
	gitCmd(t, w.dir, "commit", "-q", "--allow-empty", "-m", "x2")
	x2 := gitCmd(t, w.dir, "rev-parse", "HEAD")
	commits := []string{x2, x1}

	cases := []struct {
		name         string
		head, bound  string
		complete     bool
		wantPushed   bool
		wantUnpushed int
	}{
		{"分支可达", boundary, "", false, true, 0},
		{"边界可达且列表完整：精确计数", x2, boundary, true, false, 2},
		{"列表不完整：不给数", x2, boundary, false, false, -1},
		{"边界本身到达不了：不给数", x2, x1, true, false, -1},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			before := e.clock.Now().UnixMilli()
			r, ok, err := e.svc.HeadReach(ctx, id, c.head, c.bound, commits, c.complete)
			after := e.clock.Now().UnixMilli()
			require.NoError(t, err)
			require.True(t, ok)
			assert.Equal(t, c.wantPushed, r.Pushed)
			assert.Equal(t, c.wantUnpushed, r.Unpushed)
			assert.True(t, r.ReadAt >= before && r.ReadAt <= after, "托管仓库的读数时间是核对时刻：%d 不在 [%d, %d]", r.ReadAt, before, after)
		})
	}

	// 留存的旧值不算推送；打成标签算
	gitCmd(t, w.dir, "push", "-q", "origin", "HEAD:refs/oryn/saved/1/heads/x")
	r, _, err := e.svc.HeadReach(ctx, id, x2, boundary, commits, true)
	require.NoError(t, err)
	assert.False(t, r.Pushed, "refs/oryn/saved 不是远端分支")
	assert.Equal(t, 2, r.Unpushed)
	gitCmd(t, w.dir, "push", "-q", "origin", "HEAD:refs/tags/v1")
	r, _, err = e.svc.HeadReach(ctx, id, x2, boundary, commits, true)
	require.NoError(t, err)
	assert.True(t, r.Pushed)
	assert.Equal(t, 0, r.Unpushed)
}
