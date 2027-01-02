package coord

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/link"
	"github.com/Lynricsy/Oryn/internal/rules"
)

// rules.get：只回调用方自己该照做的正文，别的机器问不到；原话不随它出去。
func TestOnRulesGet(t *testing.T) {
	e := newEnv(t, true)
	x, other := e.newOrb(), e.newOrb()
	alpha := e.project("alpha")
	caller := e.threadOn(x, "", alpha, "")
	get := func(orbID, threadID string) (apigen.LinkCtlRulesGetResult, error) {
		out, err := e.c.onRulesGet(e.ctx, orbID, raw(apigen.LinkCtlRulesGetParams{ThreadID: threadID}))
		if err != nil {
			return apigen.LinkCtlRulesGetResult{}, err
		}
		return out.(apigen.LinkCtlRulesGetResult), nil
	}
	_, err := get(x, caller.ID)
	assert.Equal(t, link.CodeMethodNotFound, ctlCode(t, err), "没接规矩服务")

	svc := rules.New(e.st, nil)
	e.c.SetRules(svc)
	res, err := get(x, caller.ID)
	require.NoError(t, err)
	assert.JSONEq(t, `{"rules":[]}`, string(raw(res)), "一条都没有时是空数组，不是没取到")
	r, err := svc.Create(e.ctx, alpha, apigen.ProjectRuleCreate{Text: "先问我", Topic: new("发版时"), Scope: apigen.ProjectRuleScopeProject})
	require.NoError(t, err)
	res, err = get(x, caller.ID)
	require.NoError(t, err)
	assert.Equal(t, []apigen.LinkCtlRule{{ID: r.ID, Rev: 1, Text: "先问我", Topic: "发版时"}}, res.Rules)

	_, err = get(other, caller.ID)
	assert.Equal(t, CodeForbidden, ctlCode(t, err))
	_, err = get(x, "T-missing")
	assert.Equal(t, CodeForbidden, ctlCode(t, err))
}
