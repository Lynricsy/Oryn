package coord

import (
	"encoding/json"
	"slices"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/bots"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

// M48 方案 6：这个 Bot 能碰到什么。主 Bot / 专职 Bot / 不用电脑三种；不写库（主线已加载的工具组不被清空）；不含凭据值。

const reachSecretValue = "reach-secret-value-9f3a"

// seedReach 写入全局设置：两个密钥（proxy / env）、两台 SSH 主机（一台允许全自动）、GitHub「我的账号」、守门人 allow 档与
// 一条工具级 allow。
func seedReach(t *testing.T, e *env) {
	t.Helper()
	for _, s := range []struct{ id, name, mode string }{{"sec_1", "GH_PAT", "proxy"}, {"sec_2", "NPM_TOKEN", "env"}} {
		require.NoError(t, e.st.Q.InsertSecret(e.ctx, db.InsertSecretParams{ID: s.id, Name: s.name, Mode: s.mode, Secret: true,
			ValueEnc: []byte(reachSecretValue), Hosts: "[]", CreatedAt: 1, UpdatedAt: 1}))
	}
	for _, h := range []struct {
		id, name string
		auto     bool
	}{{"ssh_1", "bastion", true}, {"ssh_2", "db", false}} {
		require.NoError(t, e.st.Q.InsertSshHost(e.ctx, db.InsertSshHostParams{ID: h.id, Name: h.name, Address: "203.0.113.9", Port: 22,
			Username: "u", AuthType: "password", PasswordEnc: []byte(reachSecretValue), Tags: "[]", Enabled: true, AllowAutomation: h.auto,
			CreatedAt: 1, UpdatedAt: 1}))
	}
	require.NoError(t, e.st.Q.UpsertGithubIdentity(e.ctx, db.UpsertGithubIdentityParams{Slot: "user", GithubID: 1, Login: "octo",
		AccessTokenEnc: []byte(reachSecretValue), ConnectedAt: 1, UpdatedAt: 1}))
	g, err := e.c.GateSettings(e.ctx)
	require.NoError(t, err)
	in := g.Settings
	in.Mode = apigen.AssistantGateModeAllow
	in.ToolRules = []apigen.AssistantGateToolRule{
		{Surface: apigen.AssistantGateSurfaceMcp, Target: "gh/merge_pull_request", Decision: apigen.AssistantGateToolDecisionAllow},
		{Surface: apigen.AssistantGateSurfaceMcp, Target: "gh/delete_repo", Decision: apigen.AssistantGateToolDecisionDeny},
	}
	_, err = e.c.PutGateSettings(e.ctx, in)
	require.NoError(t, err)
}

func reachKeys(rs []apigen.BotReachRule) []apigen.BotReachRuleKey {
	out := make([]apigen.BotReachRuleKey, len(rs))
	for i, r := range rs {
		out[i] = r.Key
	}
	return out
}

func reachGroup(r apigen.BotReach, name string) *apigen.BotReachToolGroup {
	for i := range r.ToolGroups {
		if r.ToolGroups[i].Name == name {
			return &r.ToolGroups[i]
		}
	}
	return nil
}

func TestReachBots(t *testing.T) {
	e := newEnv(t, true)
	e.c.SetMachines(newCompMachines())
	e.c.SetOwnerMemory(&fakeOwnerMemory{on: true}, nil)
	seedReach(t, e)
	primaryMain, err := e.c.EnsureMain(e.ctx, "")
	require.NoError(t, err)
	scout, scoutMain := e.specialBot("Scout", bots.CreatedByOwner)
	quiet, quietMain := e.specialBot("Quiet", bots.CreatedByOwner)
	_, err = e.c.SetComputerBinding(e.ctx, quiet.ID, bots.ComputerNone)
	require.NoError(t, err)

	cases := []struct {
		name, botID, mainID string
		private, computer   bool
		pattern             string
	}{
		{name: "主 Bot", botID: bots.PrimaryID, mainID: primaryMain.ID, computer: true, pattern: "bot-*"},
		{name: "专职 Bot", botID: scout.ID, mainID: scoutMain.ID, private: true, computer: true, pattern: bots.SkillPattern(scout)},
		{name: "不用电脑", botID: quiet.ID, mainID: quietMain.ID, private: true, pattern: bots.SkillPattern(quiet)},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			// 主线已加载的组：Reach 不能像 episodeGroups 那样清空它
			loaded := `["artifacts"]`
			require.NoError(t, e.st.Q.SetThreadToolGroups(e.ctx, db.SetThreadToolGroupsParams{ToolGroups: &loaded, ID: tc.mainID}))

			r, err := e.c.Reach(e.ctx, tc.botID)
			require.NoError(t, err)

			assert.Equal(t, loaded, deref(e.row(tc.mainID).ToolGroups), "不写库")
			assert.Equal(t, tc.botID, r.BotID)
			assert.Equal(t, tc.pattern, r.Skills.Pattern)
			assert.Equal(t, apigen.BotReachMemory{Enabled: true, Private: tc.private}, r.Memory)

			require.NotEmpty(t, r.ToolGroups)
			core := r.ToolGroups[0]
			assert.Equal(t, reachCoreGroup, core.Name)
			assert.True(t, core.LoadedByDefault)
			assert.NotContains(t, core.Tools, ToolLoadTools)
			assert.Contains(t, core.Tools, ToolCreateThread)
			for _, g := range r.ToolGroups[1:] {
				assert.False(t, g.LoadedByDefault, g.Name)
			}
			comp := reachGroup(r, "computer")
			enforced, advisory := reachKeys(r.Enforced), reachKeys(r.Advisory)
			if tc.computer {
				require.NotNil(t, comp)
				assert.Contains(t, comp.Tools, ToolComputerStatus)
				require.NotNil(t, comp.Note, "电脑还没启动过")
				assert.Equal(t, apigen.BotReachNoteAfterFirstStart, *comp.Note)
				assert.NotContains(t, enforced, apigen.ReachNoComputer)
				assert.Contains(t, advisory, apigen.ReachComputerActions)
				assert.Equal(t, bots.ComputerShared, deref(r.Computer.Binding))
			} else {
				assert.Nil(t, comp, "不用电脑：没有 computer 组")
				assert.Contains(t, enforced, apigen.ReachNoComputer)
				assert.NotContains(t, advisory, apigen.ReachComputerActions)
				assert.Equal(t, bots.ComputerNone, deref(r.Computer.Binding))
			}
			assert.Equal(t, tc.private, slices.Contains(enforced, apigen.ReachPrivateMemory))
			assert.Equal(t, !tc.private, !slices.Contains(advisory, apigen.ReachPersona), "专职 Bot 有 persona")
			for _, k := range []apigen.BotReachRuleKey{apigen.ReachCredentialsProxy, apigen.ReachWebProxy, apigen.ReachGateReview,
				apigen.ReachSkillsAllowlist, apigen.ReachConfirmOps} {
				assert.Contains(t, enforced, k)
			}
			assert.Contains(t, advisory, apigen.ReachUntrustedContent)
			assert.NotContains(t, advisory, apigen.ReachCustomPrompt, "没有自定义指令")

			// 全局项
			assert.True(t, r.Web.Access)
			assert.Equal(t, apigen.AssistantGateModeAllow, r.Gate.Mode)
			assert.Equal(t, apigen.BotReachGateRuleCounts{Allow: 1, Deny: 1}, r.Gate.RuleCounts)
			assert.Positive(t, r.Gate.QuotaHourly)
			assert.Equal(t, "octo", deref(r.Github.User))
			assert.Nil(t, r.Github.Agent)
			assert.Equal(t, apigen.BotReachSSH{Hosts: []string{"bastion", "db"}, AllowAutomation: []string{"bastion"}}, r.SSH)
			assert.Equal(t, apigen.BotReachSecrets{Names: []string{"GH_PAT"}, EnvNames: []string{"NPM_TOKEN"}}, r.Secrets)
			assert.Equal(t, []apigen.BotReachWarning{
				{Key: apigen.ReachWarnWebOn}, {Key: apigen.ReachWarnGateAllowMode}, {Key: apigen.ReachWarnGateAllowRules},
				{Key: apigen.ReachWarnSSHAutomation, Names: []string{"bastion"}},
			}, r.Warn)

			b, err := json.Marshal(r)
			require.NoError(t, err)
			assert.NotContains(t, string(b), reachSecretValue, "不含凭据值")
			assert.NotContains(t, string(b), "merge_pull_request", "不给守门人规则明细")
		})
	}

	_, err = e.c.Reach(e.ctx, "bot_nope")
	assert.Equal(t, CodeNotFound, errCode(err))
}

// 电脑启动过（工具定义已缓存）后，computer 组带上电脑里的工具，不再注「首次启动后出现」。
func TestReachComputerStarted(t *testing.T) {
	e := newEnv(t, true)
	e.c.SetMachines(newCompMachines())
	_, err := e.c.useComputer(e.ctx, bots.PrimaryID)
	require.NoError(t, err)
	r, err := e.c.Reach(e.ctx, bots.PrimaryID)
	require.NoError(t, err)
	comp := reachGroup(r, "computer")
	require.NotNil(t, comp)
	assert.Nil(t, comp.Note)
	assert.Contains(t, comp.Tools, "computer_bash")
	assert.False(t, r.Memory.Enabled, "没有助手记忆")
	assert.NotContains(t, reachKeys(r.Enforced), apigen.ReachPrivateMemory)
}
