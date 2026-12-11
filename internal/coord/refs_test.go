package coord

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/refs"
)

// refs.list：调用方须是本 orb 上的工作线程（runner 的常驻 orb 同样适用）；thread 类是自己加 thread.list 的线程（与 thread.pull
// 同一规则），project 类是所属项目；kind 不认得 → invalid_params；没接引用服务 → coordinator_unavailable。
func TestOnRefsList(t *testing.T) {
	e := newEnv(t, true)
	alpha := e.project("alpha")
	x := e.newOrb()
	parent := e.threadOn(e.newOrb(), "", "", "")
	caller := e.threadOn(x, parent.ID, alpha, "")
	sibling := e.threadOn(e.newOrb(), "", alpha, "")
	e.threadOn(e.newOrb(), "", e.project("beta"), "") // 别的项目，不列

	list := func(orbID, threadID string, kind *string) (apigen.LinkCtlRefsListResult, error) {
		out, err := e.c.onRefsList(e.ctx, orbID, raw(apigen.LinkCtlRefsListParams{ThreadID: threadID, Kind: kind}))
		if err != nil {
			return apigen.LinkCtlRefsListResult{}, err
		}
		return out.(apigen.LinkCtlRefsListResult), nil
	}

	_, err := list(x, caller.ID, nil)
	assert.Equal(t, CodeCoordinatorUnavailable, ctlCode(t, err), "没接引用服务")

	e.c.SetRefs(refs.New(refs.Config{Store: e.st, Threads: e.c}))
	res, err := list(x, caller.ID, new("thread"))
	require.NoError(t, err)
	got := map[string]string{}
	for _, it := range res.Items {
		got[it.Ref] = *it.Detail
	}
	assert.Equal(t, map[string]string{
		"oryn://thread/" + caller.ID:  "this thread",
		"oryn://thread/" + parent.ID:  "parent · idle",
		"oryn://thread/" + sibling.ID: "project · idle",
	}, got)
	assert.Equal(t, "oryn://thread/"+caller.ID, res.Items[0].Ref, "自己在最前")

	res, err = list(x, caller.ID, new("project"))
	require.NoError(t, err)
	require.Len(t, res.Items, 1)
	assert.Equal(t, apigen.LinkCtlRefItem{Ref: "oryn://project/" + alpha, Kind: "project", Title: "alpha"}, res.Items[0])

	_, err = list(x, caller.ID, new("item"))
	assert.Equal(t, "invalid_params", ctlCode(t, err), "事项不列")
	_, err = list(e.newOrb(), caller.ID, nil)
	assert.Equal(t, CodeForbidden, ctlCode(t, err), "调用方不属于发起 link 的 orb")
	_, err = list(x, "T-missing", nil)
	assert.Equal(t, CodeForbidden, ctlCode(t, err), "调用方线程不存在")

	// Runner 上的工作线程：同样以 runner 的常驻 orb 校验
	_, runnerOrb, err := e.orbs.AddRunner("laptop", []apigen.RunnerDir{{Path: "/w/app", Name: "app"}}, nil)
	require.NoError(t, err)
	rt := e.threadOn(runnerOrb, "", alpha, "")
	res, err = list(runnerOrb, rt.ID, new("thread"))
	require.NoError(t, err)
	assert.Equal(t, "oryn://thread/"+rt.ID, res.Items[0].Ref)
}
