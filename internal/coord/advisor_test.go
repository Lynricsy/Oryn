package coord

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/bots"
)

// 按 Bot 开关顾问：没设过跟随全局 config.yml；设过的值进这个 Bot 对话的 Profile（启动时覆盖），其它 Bot 不受影响；
// null 回到跟随全局；已归档的 Bot 不能改。
func TestBotAdvisorOverride(t *testing.T) {
	e := newEnv(t, true)
	e.c.SetAgentConfig(fakeHome{"config.yml": []byte("advisor:\n  enabled: true\nmodelRoles:\n  slow: openai/gpt-5\n")}, nil)
	primary, err := e.c.EnsureMain(e.ctx, "")
	require.NoError(t, err)
	b, mainB := e.specialBot("Ops", bots.CreatedByOwner)

	a, err := e.c.BotAdvisor(e.ctx, b.ID)
	require.NoError(t, err)
	assert.True(t, a.On, "没设过：跟随全局的开")
	assert.True(t, a.Global)
	assert.Nil(t, a.Custom)
	assert.Equal(t, "openai/gpt-5", deref(a.Model), "没配 advisor 角色时取 slow")
	prof, err := e.c.AgentProfile(e.ctx, mainB.ID)
	require.NoError(t, err)
	assert.Nil(t, prof.Advisor, "跟随全局时不覆盖")

	a, err = e.c.SetBotAdvisor(e.ctx, b.ID, new(false))
	require.NoError(t, err)
	assert.False(t, a.On)
	assert.Equal(t, new(true), a.Custom)
	prof, err = e.c.AgentProfile(e.ctx, mainB.ID)
	require.NoError(t, err)
	require.NotNil(t, prof.Advisor)
	assert.False(t, *prof.Advisor, "这个 Bot 的对话启动时关掉顾问")
	prof, err = e.c.AgentProfile(e.ctx, primary.ID)
	require.NoError(t, err)
	assert.Nil(t, prof.Advisor, "别的 Bot 不受影响")

	a, err = e.c.SetBotAdvisor(e.ctx, b.ID, nil)
	require.NoError(t, err)
	assert.True(t, a.On, "回到跟随全局")
	assert.Nil(t, a.Custom)

	_, err = e.c.bots.Archive(e.ctx, b.ID)
	require.NoError(t, err)
	_, err = e.c.SetBotAdvisor(e.ctx, b.ID, new(true))
	assert.ErrorContains(t, err, CodeBotArchived)
	_, err = e.c.BotAdvisor(e.ctx, "bot_missing")
	assert.ErrorContains(t, err, CodeNotFound)
}
