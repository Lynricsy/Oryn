package agentcfg

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestParseAdvisor(t *testing.T) {
	for _, tc := range []struct {
		name, config string
		want         AdvisorSettings
	}{
		{"空配置按缺省关", "", AdvisorSettings{}},
		{"开且有 advisor 角色", "advisor:\n  enabled: true\nmodelRoles:\n  advisor: anthropic/claude\n  slow: openai/gpt-5\n",
			AdvisorSettings{Enabled: true, Model: "anthropic/claude"}},
		{"没有 advisor 角色时取 slow", "advisor: { enabled: false }\nmodelRoles: { slow: [a/x, b/y] }\n", AdvisorSettings{Model: "a/x, b/y"}},
		{"字符串 true 不算开", "advisor:\n  enabled: \"true\"\n", AdvisorSettings{}},
		{"YAML 不合法按缺省", "advisor: [", AdvisorSettings{}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, ParseAdvisor([]byte(tc.config)))
		})
	}
}
