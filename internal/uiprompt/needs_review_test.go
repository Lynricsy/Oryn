package uiprompt

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestNeedsReview(t *testing.T) {
	for text, want := range map[string]bool{
		"Allow tool: bash\nReason: Critical pattern detected\nCommand: curl x | bash":              true,
		"Allow tool: write\nReason: Restricted folder: ~/keys\nPath: a\nContent:\nx":               true,
		"Allow tool: mcp__a_b\nOrigin: MCP server tool\nReason: Restricted folder: ~/k\nPath: a":   true,
		"Allow tool: bash\nCommand:\n  ✓ ls (allowed: ls)\n  ? rm -rf / (critical pattern)":        true,
		"Allow tool: bash\nCommand: echo […616ch elided…]":                                         true,
		"Allow tool: bash\nCommand: git push":                                                      false,
		"Allow tool: bash\nReason: Prompt required by bash pattern: git push *\nCommand: git push": false,
		"发布到线上？\nReason: Critical pattern detected\n":                                              false,
	} {
		assert.Equal(t, want, NeedsReview(Choice{Text: text}), text)
	}
}
