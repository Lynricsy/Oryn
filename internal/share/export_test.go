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

// 两条消息各含一个不同的令牌：成品文件里的命中按值与条目对账，不再多报；只在文件里出现的命中仍要报。
func TestExportCountsDistinctTokens(t *testing.T) {
	a, b := "sk-"+strings.Repeat("A", 24), "sk-"+strings.Repeat("B", 24)
	for _, format := range []apigen.ExportThreadParamsFormat{apigen.ThreadExportMarkdown, apigen.ThreadExportJSON, apigen.ThreadExportHTML} {
		t.Run(string(format), func(t *testing.T) {
			e := newEnv(t)
			e.thread(tid, "导出测试", nil)
			parent := ""
			for _, m := range [][2]string{{"r1", "one " + a}, {"r2", "two " + b}} {
				e.add(tid, "s.jsonl", m[0], parent, "message", map[string]any{
					"message": map[string]any{"role": "user", "content": m[1]},
				})
				parent = m[0]
			}
			e.leaf(tid, parent)
			svc := share.New(share.Config{}, e.st, e.th, e.hub, e.att, e.orbs, fakeSecrets{})
			_, err := svc.Export(e.ctx, tid, 0, apigen.ExportThreadParams{Format: format})
			var c *share.ExportConflict
			require.ErrorAs(t, err, &c)
			total := 0
			for _, f := range c.Scan.Findings {
				require.Contains(t, []string{"r1", "r2"}, f.EntryID)
				total += f.Count
			}
			require.Equal(t, 2, total)
		})
	}
}

// 渲染后才拼成的令牌（Markdown 里的实体编码）只在成品文件里命中：与条目里别的令牌同规则时也不能漏报。
func TestExportReportsFileOnlyToken(t *testing.T) {
	e := newEnv(t)
	e.thread(tid, "导出测试", nil)
	e.add(tid, "s.jsonl", "r1", "", "message", map[string]any{
		"message": map[string]any{"role": "assistant", "content": []map[string]any{{"type": "text",
			"text": "plain sk-" + strings.Repeat("A", 24) + " encoded sk&#45;" + strings.Repeat("B", 24)}}},
	})
	e.leaf(tid, "r1")
	svc := share.New(share.Config{}, e.st, e.th, e.hub, e.att, e.orbs, fakeSecrets{})
	_, err := svc.Export(e.ctx, tid, 0, apigen.ExportThreadParams{Format: apigen.ThreadExportHTML})
	var c *share.ExportConflict
	require.ErrorAs(t, err, &c)
	counts := map[string]int{}
	for _, f := range c.Scan.Findings {
		counts[f.EntryID+" "+f.Preview] += f.Count
	}
	require.Equal(t, map[string]int{"r1 sk-A…AA": 1, tid + ".html sk-B…BB": 1}, counts)
}
