package agentcfg

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestKeyChanges(t *testing.T) {
	const base = "theme: dark\nmodelRoles:\n  default: a/one\n  smol: a/two\nold: 1\nlist: [x]\n"
	const cur = "# 主人的说明\ntheme: light # 白天\nmodelRoles:\n  default: a/one\n  smol: a/two\nold: 1\nlist: [x]\nonlyCentral: true\n"
	const mine = "list:\n  - x\n  - y\ntheme: blue\nmodelRoles:\n  smol: a/two\n  default: b/new\nadvisor:\n  enabled: true\n"

	cs, err := KeyChanges([]byte(base), []byte(cur), []byte(mine))
	require.NoError(t, err)
	got := map[string][3]any{}
	for _, c := range cs {
		got[strings.Join(c.Path, ".")] = [3]any{c.Cur, c.Mine, c.Conflict}
	}
	assert.Equal(t, map[string][3]any{
		"theme":              {"theme: light # 白天", "theme: blue", true},
		"modelRoles.default": {"modelRoles:\n  default: a/one", "modelRoles:\n  default: b/new", false},
		"list":               {"list: [x]", "list:\n  - x\n  - y", false},
		"advisor.enabled":    {"", "advisor:\n  enabled: true", false},
		"old":                {"old: 1", "", false},
	}, got, "键的顺序与写法不同不算改动")

	out, err := ApplyKeys([]byte(cur), cs)
	require.NoError(t, err)
	assert.Equal(t, "# 主人的说明\ntheme: blue # 白天\nmodelRoles:\n  default: b/new\n  smol: a/two\nlist:\n  - x\n  - y\nonlyCentral: true\nadvisor:\n  enabled: true\n", string(out))

	// 空的项目配置：只写进选中的键
	cs, err = KeyChanges([]byte(base), nil, []byte(mine))
	require.NoError(t, err)
	for _, c := range cs {
		if strings.Join(c.Path, ".") == "modelRoles.default" {
			out, err = ApplyKeys(nil, []KeyChange{c})
			require.NoError(t, err)
		}
	}
	assert.Equal(t, "modelRoles:\n  default: b/new\n", string(out))

	for _, bad := range []string{"a: [", "- a\n", "just text\n"} {
		_, err := KeyChanges(nil, nil, []byte(bad))
		assert.ErrorIs(t, err, ErrNotMapping, bad)
	}
}
