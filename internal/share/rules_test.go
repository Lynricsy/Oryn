package share_test

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/share"
)

// 随消息送进对话的规矩只有主人在 Oryn 里看得到：公开链接（快照与实时）和三种导出里都没有，条目的链不断。
func TestProjectRulesStayPrivate(t *testing.T) {
	e := newEnv(t)
	e.thread(tid, "Fix", nil)
	const secret = "规矩正文不外传"
	e.add(tid, "s1.jsonl", "u1", "", "message", msg("user", "hi"))
	e.add(tid, "s1.jsonl", "r1", "u1", "custom_message", map[string]any{"customType": "oryn-rules", "display": false, "content": "[Oryn] " + secret,
		"details": map[string]any{"add": []any{map[string]any{"id": "prl_a", "text": secret}}, "gone": []any{}}})
	e.add(tid, "s1.jsonl", "a1", "r1", "message", msg("assistant", "ok"))
	e.leaf(tid, "a1")

	for _, mode := range []apigen.ShareMode{apigen.ShareModeSnapshot, apigen.ShareModeLive} {
		sh, err := e.svc.Create(e.ctx, tid, share.CreateParams{Mode: mode})
		require.NoError(t, err)
		b, err := json.Marshal(e.allEntries(sh.Slug, 10))
		require.NoError(t, err)
		assert.NotContains(t, string(b), secret, mode)
		assert.Contains(t, string(b), `"a1"`, mode)
	}
	for _, format := range []apigen.ExportThreadParamsFormat{apigen.ThreadExportMarkdown, apigen.ThreadExportJSON, apigen.ThreadExportHTML} {
		b, err := e.svc.Export(e.ctx, tid, 0, apigen.ExportThreadParams{Format: format})
		require.NoError(t, err, format)
		assert.NotContains(t, string(b), secret, format)
		assert.Contains(t, string(b), "ok", format)
		if format == apigen.ThreadExportJSON {
			assert.Contains(t, string(b), `"r1"`, "条目还在，只是空了")
		}
	}
}
