package threads

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// 工作线程上报 available_commands_update：记下非内置命令（按项目，无项目记在 ""），后一次上报覆盖前一次。
func TestAvailableCommandsCachedPerProject(t *testing.T) {
	f := newFixture(t, Config{})
	orbID := f.orb("ready")
	th := f.thread(orbID, StateIdle)

	cmds, from, err := f.s.RecentSlashCommands(f.ctx, "")
	require.NoError(t, err)
	assert.Empty(t, cmds)
	assert.Empty(t, from)

	f.s.onFrame(f.ctx, th, orbID, []byte(`{"type":"available_commands_update","commands":[`+
		`{"name":"plan","source":"builtin","description":"Plan"},`+
		`{"name":"skill:review","source":"skill","description":"Review","input":{"hint":"arguments"}},`+
		`{"name":"deploy","source":"file"},`+
		`{"name":"","source":"custom"}]}`))
	cmds, from, err = f.s.RecentSlashCommands(f.ctx, "")
	require.NoError(t, err)
	assert.Equal(t, th.id, from)
	assert.Equal(t, []SlashCommand{
		{Name: "skill:review", Description: "Review", Hint: "arguments", Source: "skill"},
		{Name: "deploy", Source: "file"},
	}, cmds)

	other := f.thread(orbID, StateIdle)
	f.s.onFrame(f.ctx, other, orbID, []byte(`{"type":"available_commands_update","commands":[{"name":"x","source":"extension"}]}`))
	cmds, from, err = f.s.RecentSlashCommands(f.ctx, "")
	require.NoError(t, err)
	assert.Equal(t, other.id, from)
	assert.Equal(t, []SlashCommand{{Name: "x", Source: "extension"}}, cmds)
}
