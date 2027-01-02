package rules

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/bots"
	"github.com/Lynricsy/Oryn/internal/store"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

const space1 = "spc_01JCZ0000000000000000000AA"

func newEnv(t *testing.T) (*store.Store, *Service) {
	t.Helper()
	ctx := t.Context()
	st, err := store.Open(context.Background(), t.TempDir())
	require.NoError(t, err)
	t.Cleanup(func() { _ = st.Close() })
	for _, id := range []string{"prj_a", "prj_b"} {
		_, err := st.DB.ExecContext(ctx, `INSERT INTO projects (id, name, created_at, updated_at) VALUES (?, ?, 1, 1)`, id, id)
		require.NoError(t, err)
	}
	_, err = st.DB.ExecContext(ctx, `INSERT INTO threads (id, title, state, kind, session_dir, state_changed_at, created_at, updated_at) VALUES ('T-space', '', 'idle', 'space', '', 1, 1, 1)`)
	require.NoError(t, err)
	_, err = st.DB.ExecContext(ctx, `INSERT INTO spaces (id, name, thread_id, created_at, updated_at) VALUES (?, 'S', 'T-space', 1, 1)`, space1)
	require.NoError(t, err)
	now := time.UnixMilli(1000)
	return st, New(st, func() time.Time { now = now.Add(time.Millisecond); return now })
}

func code(t *testing.T, err error) string {
	t.Helper()
	var e *Error
	require.ErrorAs(t, err, &e)
	return e.Code
}

func create(t *testing.T, s *Service, project string, in apigen.ProjectRuleCreate) apigen.ProjectRule {
	t.Helper()
	r, err := s.Create(t.Context(), project, in)
	require.NoError(t, err)
	return r
}

func texts(t *testing.T, s *Service, th db.Thread) []string {
	t.Helper()
	list, err := s.ForThread(t.Context(), th)
	require.NoError(t, err)
	out := []string{}
	for _, r := range list {
		out = append(out, r.Text)
	}
	return out
}

// 管谁按建线程时记下的来处认：别的 Bot、别的 Space、别的项目、外人触发的线程都拿不到不该拿的。
func TestForThreadScope(t *testing.T) {
	_, s := newEnv(t)
	all := create(t, s, "prj_a", apigen.ProjectRuleCreate{Text: "all", Scope: apigen.ProjectRuleScopeProject})
	create(t, s, "prj_a", apigen.ProjectRuleCreate{Text: "assistant", Scope: apigen.ProjectRuleScopeAssistant})
	create(t, s, "prj_a", apigen.ProjectRuleCreate{Text: "space", Scope: apigen.ProjectRuleScopeSpace, SpaceID: new(space1)})

	th := func(f func(*db.Thread)) db.Thread {
		x := db.Thread{Kind: "work", ProjectID: new("prj_a")}
		f(&x)
		return x
	}
	for name, c := range map[string]struct {
		t    db.Thread
		want []string
	}{
		"主人自己开的":      {th(func(*db.Thread) {}), []string{"all"}},
		"全局助手派的":      {th(func(x *db.Thread) { x.OriginBotID = new(bots.PrimaryID) }), []string{"all", "assistant"}},
		"别的 Bot 派的":   {th(func(x *db.Thread) { x.OriginBotID = new("bot_other") }), []string{"all"}},
		"这个 Space 派的": {th(func(x *db.Thread) { x.SpaceID = new(space1) }), []string{"all", "space"}},
		"别的 Space 派的": {th(func(x *db.Thread) { x.SpaceID = new("spc_other") }), []string{"all"}},
		"别的项目":        {th(func(x *db.Thread) { x.ProjectID = new("prj_b") }), []string{}},
		"没有项目":        {th(func(x *db.Thread) { x.ProjectID = nil }), []string{}},
		"外人触发的":       {th(func(x *db.Thread) { x.Untrusted = true }), []string{}},
		"协调对话":        {th(func(x *db.Thread) { x.Kind = "space" }), []string{}},
	} {
		assert.Equal(t, c.want, texts(t, s, c.t), name)
	}

	own := th(func(*db.Thread) {})
	paused, err := s.Patch(t.Context(), "prj_a", all.ID, apigen.ProjectRulePatch{Rev: all.Rev, State: new(apigen.ProjectRuleStatePaused)})
	require.NoError(t, err)
	assert.Empty(t, texts(t, s, own), "停用的不带")
	_, err = s.Patch(t.Context(), "prj_a", all.ID, apigen.ProjectRulePatch{Rev: paused.Rev, State: new(apigen.ProjectRuleStateActive), Text: new("改过\n的  写法")})
	require.NoError(t, err)
	assert.Equal(t, []string{"改过 的 写法"}, texts(t, s, own), "换行并成空格，不能自己另起一段")
	require.NoError(t, s.Delete(t.Context(), "prj_a", all.ID))
	assert.Empty(t, texts(t, s, own))
}

// agent 提议的在主人点头之前谁也拿不到；转述的来源不能标成核对过。
func TestProposedNeedsOwner(t *testing.T) {
	st, s := newEnv(t)
	own := db.Thread{Kind: "work", ProjectID: new("prj_a")}
	require.NoError(t, st.Q.InsertProjectRule(t.Context(), db.InsertProjectRuleParams{ID: "prl_x", ProjectID: "prj_a", Text: "提议", Scope: "project",
		State: "proposed", Phrases: "[]", Now: 1}))
	assert.Empty(t, texts(t, s, own))
	err := st.Q.InsertProjectRuleSource(t.Context(), db.InsertProjectRuleSourceParams{ID: "prs_x", RuleID: "prl_x", Kind: "relay", Quote: "q", Verified: 1, CreatedAt: 1})
	assert.ErrorContains(t, err, "CHECK", "转述的写不成核对过")

	_, err = s.Patch(t.Context(), "prj_a", "prl_x", apigen.ProjectRulePatch{Rev: 1, State: new(apigen.ProjectRuleStatePaused)})
	assert.Equal(t, CodeInvalid, code(t, err), "没点过头的不能停用")
	r, err := s.Patch(t.Context(), "prj_a", "prl_x", apigen.ProjectRulePatch{Rev: 1, State: new(apigen.ProjectRuleStateActive)})
	require.NoError(t, err)
	assert.Equal(t, []string{"提议"}, texts(t, s, own))
	_, err = s.Patch(t.Context(), "prj_a", "prl_x", apigen.ProjectRulePatch{Rev: r.Rev, State: new(apigen.ProjectRuleStateDeclined)})
	assert.Equal(t, CodeInvalid, code(t, err), "点过头的只能停用或删")
}

// 超了上限不让生效、也不截短；两处同时改，后一个报冲突。
func TestLimitsAndConflict(t *testing.T) {
	_, s := newEnv(t)
	ctx := t.Context()
	long := strings.Repeat("规", MaxText)
	var last apigen.ProjectRule
	for range MaxChars / MaxText {
		last = create(t, s, "prj_a", apigen.ProjectRuleCreate{Text: long, Scope: apigen.ProjectRuleScopeProject})
	}
	_, err := s.Create(ctx, "prj_a", apigen.ProjectRuleCreate{Text: long, Scope: apigen.ProjectRuleScopeProject})
	assert.Equal(t, CodeFull, code(t, err))
	list, err := s.List(ctx, "prj_a")
	require.NoError(t, err)
	assert.Equal(t, MaxChars/MaxText*MaxText, list.Chars, "没放进去的不算，放进去的一字不少")
	for _, r := range list.Rules {
		assert.Equal(t, long, r.Text)
	}

	paused, err := s.Patch(ctx, "prj_a", last.ID, apigen.ProjectRulePatch{Rev: last.Rev, State: new(apigen.ProjectRuleStatePaused)})
	require.NoError(t, err)
	create(t, s, "prj_a", apigen.ProjectRuleCreate{Text: long, Scope: apigen.ProjectRuleScopeProject})
	_, err = s.Patch(ctx, "prj_a", last.ID, apigen.ProjectRulePatch{Rev: paused.Rev, State: new(apigen.ProjectRuleStateActive)})
	assert.Equal(t, CodeFull, code(t, err), "停用的重新打开也要放得下")
	_, err = s.Patch(ctx, "prj_a", last.ID, apigen.ProjectRulePatch{Rev: last.Rev, Text: new("旧页面上的改动")})
	assert.Equal(t, CodeConflict, code(t, err))

	for name, in := range map[string]apigen.ProjectRuleCreate{
		"空的":          {Text: " \n ", Scope: apigen.ProjectRuleScopeProject},
		"太长":          {Text: long + "规", Scope: apigen.ProjectRuleScopeProject},
		"时机太长":        {Text: "a", Topic: new(strings.Repeat("时", MaxTopic+1)), Scope: apigen.ProjectRuleScopeProject},
		"没说哪个 Space":  {Text: "a", Scope: apigen.ProjectRuleScopeSpace},
		"没有的 Space":   {Text: "a", Scope: apigen.ProjectRuleScopeSpace, SpaceID: new("spc_none")},
		"多给了 spaceId": {Text: "a", Scope: apigen.ProjectRuleScopeProject, SpaceID: new(space1)},
	} {
		_, err := s.Create(ctx, "prj_b", in)
		assert.Equal(t, CodeInvalid, code(t, err), name)
	}
	_, err = s.Patch(ctx, "prj_b", last.ID, apigen.ProjectRulePatch{Rev: paused.Rev, Text: new("x")})
	assert.Equal(t, CodeNotFound, code(t, err), "别的项目改不到")
}
