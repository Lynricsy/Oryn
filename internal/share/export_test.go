package share_test

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/share"
)

func TestExportMixedEscapes(t *testing.T) {
	e := newEnv(t)
	e.thread(tid, "导出测试", nil)
	marker := strings.Repeat("X", 24)
	seq := e.add(tid, "s.jsonl", "r1", "", "message", map[string]any{
		"message": json.RawMessage(`{"role":"toolResult","toolName":"lookup","toolCallId":"c1",
			"content":[{"type":"text","text":"sk-` + marker + `"}],
			"details":{"nested":[{"other":"\u0067hp_` + marker + `","same":"\u0073k-` + marker + `",
				"plain":"fixture-one","escaped":"fixture\/two"}]}}`),
	})
	e.leaf(tid, "r1")
	for _, format := range []apigen.ExportThreadParamsFormat{apigen.ThreadExportMarkdown, apigen.ThreadExportJSON, apigen.ThreadExportHTML} {
		t.Run(string(format), func(t *testing.T) {
			secrets := fakeSecrets{"one": "fixture-one"}
			svc := share.New(share.Config{}, e.st, e.th, e.hub, e.att, e.orbs, secrets)
			p := apigen.ExportThreadParams{Format: format}
			_, err := svc.Export(e.ctx, tid, 0, p)
			var first *share.ExportConflict
			require.ErrorAs(t, err, &first)
			require.Len(t, first.Scan.Findings, 3)
			counts := map[apigen.ShareFindingRule]int{}
			for _, f := range first.Scan.Findings {
				require.Equal(t, seq, f.Seq)
				require.Equal(t, "r1", f.EntryID)
				require.Equal(t, new("lookup"), f.Tool)
				counts[f.Rule] = f.Count
			}
			require.Equal(t, map[apigen.ShareFindingRule]int{
				apigen.ShareFindingRuleAPIKeySk: 2, apigen.ShareFindingRuleGithubToken: 1, apigen.ShareFindingRuleVaultSecret: 1,
			}, counts)

			// 条目和下载字节不变，仅新增一条解码后才能命中的密钥库规则。
			p.AcknowledgeFindings, p.AckToken = new(true), &first.ScanToken
			secrets["two"] = "fixture/two"
			_, err = svc.Export(e.ctx, tid, 0, p)
			var updated *share.ExportConflict
			require.ErrorAs(t, err, &updated)
			require.NotEqual(t, first.ScanToken, updated.ScanToken)
			require.Len(t, updated.Scan.Findings, 4)
			var names []string
			for _, f := range updated.Scan.Findings {
				if f.Rule == apigen.ShareFindingRuleVaultSecret {
					require.Equal(t, 1, f.Count)
					names = append(names, *f.SecretName)
				}
			}
			require.ElementsMatch(t, []string{"one", "two"}, names)
			p.AckToken = &updated.ScanToken
			data, err := svc.Export(e.ctx, tid, 0, p)
			require.NoError(t, err)
			if format == apigen.ThreadExportJSON {
				require.Contains(t, string(data), `\u0067hp_`+marker)
			}
		})
	}
}
