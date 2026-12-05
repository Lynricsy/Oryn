package github

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

// M48：规则建的线程的 Bot 来源只看 hand_to_assistant：关着为空，开着归规则的 Bot（NULL / 空串 = 主 Bot）。
func TestTriggerOriginBot(t *testing.T) {
	for _, tc := range []struct {
		name   string
		handed int64
		bot    *string
		want   string
	}{
		{"不交给助手", 0, new("bot_a"), ""},
		{"交给主 Bot", 1, nil, "bot_primary"},
		{"空串按主 Bot", 1, new(""), "bot_primary"},
		{"交给专职 Bot", 1, new("bot_a"), "bot_a"},
	} {
		assert.Equal(t, tc.want, triggerOriginBot(db.GithubTrigger{HandToAssistant: tc.handed, BotID: tc.bot}), tc.name)
	}
}

// M48：触发建的线程带上规则的 Bot 来源——不交给助手时没有，交给助手时归主 Bot 或规则的 Bot。
func TestTriggerFireOriginBot(t *testing.T) {
	e := newTriggerEnv(t)
	require.NoError(t, e.st.Q.InsertBot(e.ctx, db.InsertBotParams{ID: "bot_a", Persona: "p", CreatedAt: 1, UpdatedAt: 1,
		CreatedBy: "owner", ComputerBinding: "shared", ShortID: "sbot_a"}))
	tr := e.trigger(apigen.GitHubTriggerInput{Name: "New", Event: "issue_opened", Prompt: "Look at {{url}}", Announce: new(false)})
	steps := []struct {
		patch apigen.GitHubTriggerPatch
		want  string
	}{
		{apigen.GitHubTriggerPatch{}, ""},
		{apigen.GitHubTriggerPatch{HandToAssistant: new(true)}, "bot_primary"},
		{apigen.GitHubTriggerPatch{BotID: new("bot_a")}, "bot_a"},
	}
	for i, st := range steps {
		_, err := e.s.UpdateTrigger(e.ctx, tr.ID, st.patch)
		require.NoError(t, err)
		g := e.deliver("issues", issuesEvent("opened", issueJSON(int64(i+1), "a", "b", "alice"), "alice", ""))
		require.Equal(t, "handled", e.delivery(g).Outcome)
		created := e.ct.created()
		require.Len(t, created, i+1)
		assert.Equal(t, st.want, created[i].OriginBotID, "第 %d 次", i+1)
	}
}

// M48：发布哨兵建的线程同样按规则的 hand_to_assistant 带 Bot 来源。
func TestReleaseOriginBot(t *testing.T) {
	for _, tc := range []struct {
		name   string
		handed bool
		want   string
	}{
		{"不交给助手", false, ""},
		{"交给主 Bot", true, "bot_primary"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := newReleaseEnv(t)
			_, err := e.s.UpdateTrigger(e.ctx, e.trig.ID, apigen.GitHubTriggerPatch{HandToAssistant: new(tc.handed)})
			require.NoError(t, err)
			sha, oid := relSHA(1), relSHA(0xa1)
			e.setRef("heads/main", sha)
			e.setRef("tags/v1.2.3", oid)
			e.fake.AddTagObject(oid, sha)
			require.Equal(t, "handled", e.fire(e.addRun(sha, bump, "completed", "failure", failingJob("test", "boom"))))
			created := e.ct.created()
			require.Len(t, created, 1)
			assert.Equal(t, tc.want, created[0].OriginBotID)
		})
	}
}
