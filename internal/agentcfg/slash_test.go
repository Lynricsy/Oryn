package agentcfg

import (
	"context"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// omp-home 里的技能与文件命令：技能名取 frontmatter 的 name（缺省目录名），命令名取文件名；描述缺省时技能用
// 「Run <name> skill」、命令用正文第一行；frontmatter 不合法的文件跳过，不在约定位置的文件不算。
func TestSlashCommands(t *testing.T) {
	h, err := NewHome(t.TempDir())
	require.NoError(t, err)
	files := map[string]string{
		"skills/review/SKILL.md":   "---\nname: code-review\ndescription: Review a diff\n---\nbody",
		"skills/plain/SKILL.md":    "no frontmatter",
		"skills/broken/SKILL.md":   "---\nname: [unclosed\n",
		"skills/a/b/SKILL.md":      "---\nname: nested\n---\n",
		"commands/deploy.md":       "---\ndescription: Ship it\nargument-hint: <env>\n---\nDeploy $1",
		"commands/notes.md":        "\n\n  Summarize the meeting notes into action items for the whole team today  \n",
		"commands/sub/inner.md":    "nested commands are not listed",
		"agents/x.md":              "---\nname: x\n---\n",
	}
	for p, c := range files {
		_, err := h.Put(context.Background(), p, []byte(c), 0o644, nil)
		require.NoError(t, err, p)
	}
	defs, err := h.SlashCommands()
	require.NoError(t, err)
	byName := map[string]SlashCommandDef{}
	for _, d := range defs {
		byName[d.Name] = d
	}
	assert.Len(t, byName, 4, defs)
	assert.Equal(t, SlashCommandDef{Name: "skill:code-review", Description: "Review a diff", Hint: "arguments", Source: "skill"}, byName["skill:code-review"])
	assert.Equal(t, SlashCommandDef{Name: "skill:plain", Description: "Run plain skill", Hint: "arguments", Source: "skill"}, byName["skill:plain"])
	assert.Equal(t, SlashCommandDef{Name: "deploy", Description: "Ship it", Hint: "<env>", Source: "file"}, byName["deploy"])
	assert.Equal(t, "Summarize the meeting notes into action items for the whole ...", byName["notes"].Description, "截到 60 个字符")
}
