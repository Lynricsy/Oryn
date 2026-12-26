package api

import (
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

func TestSpotlightLogRef(t *testing.T) {
	row := db.ListEntriesRangeRow{Type: "message", File: "main/child.jsonl", Payload: []byte(`{"message":{"role":"toolResult","details":{"spotlight":{"original":{"url":"local://1.log","shapedUrl":"local://12.log"}}}}}`)}
	session, file := spotlightLogRef(row, apigen.GetThreadSpotlightParams{Variant: apigen.GetThreadSpotlightParamsVariantShaped})
	assert.Equal(t, "main", session)
	assert.Equal(t, "12.log", file)
	row.File = "other.jsonl"
	session, file = spotlightLogRef(row, apigen.GetThreadSpotlightParams{Variant: apigen.GetThreadSpotlightParamsVariantOriginal})
	assert.Equal(t, "other", session)
	assert.Equal(t, "1.log", file)
	row.Payload = []byte(`{"message":{"role":"toolResult","details":{"spotlight":{"original":{"url":"local://../1.log"}}}}}`)
	_, file = spotlightLogRef(row, apigen.GetThreadSpotlightParams{Variant: apigen.GetThreadSpotlightParamsVariantOriginal})
	assert.Empty(t, file)
}

func TestSpotlightCommandIndex(t *testing.T) {
	const child = `{"mode":"execute","tool":"samplelines","exitCode":0,"inner":{"spotlight":{"original":{"url":"local://9999.log","shapedUrl":"local://8.log"}}}}`
	const outer = `"spotlight":{"original":{"url":"local://10000.log"}},`
	const calls = `"toolCommands":[{"mode":"help","inner":{"spotlight":{"original":{"url":"local://7.log"}}}},` + child + `,{"mode":"execute","tool":"other","exitCode":0,"args":{"spotlight":{"original":{"url":"local://9.log"}}}}]`
	for _, tc := range []struct {
		name, tool, details string
		index               *int
		variant             apigen.GetThreadSpotlightParamsVariant
		want                string
	}{
		{"内层独有", "bash", calls, new(1), apigen.GetThreadSpotlightParamsVariantOriginal, "9999.log"},
		{"未选择子调用", "bash", calls, nil, apigen.GetThreadSpotlightParamsVariantOriginal, ""},
		{"外层", "bash", outer + calls, nil, apigen.GetThreadSpotlightParamsVariantOriginal, "10000.log"},
		{"内层", "bash", outer + calls, new(1), apigen.GetThreadSpotlightParamsVariantOriginal, "9999.log"},
		{"内层对照稿", "bash", outer + calls, new(1), apigen.GetThreadSpotlightParamsVariantShaped, "8.log"},
		{"不读帮助项", "bash", outer + calls, new(0), apigen.GetThreadSpotlightParamsVariantOriginal, ""},
		{"不读调用参数", "bash", outer + calls, new(2), apigen.GetThreadSpotlightParamsVariantOriginal, ""},
		{"负数", "bash", outer + calls, new(-1), apigen.GetThreadSpotlightParamsVariantOriginal, ""},
		{"越界", "bash", outer + calls, new(3), apigen.GetThreadSpotlightParamsVariantOriginal, ""},
		{"不接受其他工具伪造的命令", "read", calls, new(1), apigen.GetThreadSpotlightParamsVariantOriginal, ""},
		{"设备派发", "write", `"xdev":` + child, new(0), apigen.GetThreadSpotlightParamsVariantOriginal, "9999.log"},
		{"设备越界", "write", `"xdev":` + child, new(1), apigen.GetThreadSpotlightParamsVariantOriginal, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			row := db.ListEntriesRangeRow{Type: "message", File: "main/child.jsonl", Payload: []byte(`{"message":{"role":"toolResult","toolName":"` + tc.tool + `","details":{` + tc.details + `}}}`)}
			session, file := spotlightLogRef(row, apigen.GetThreadSpotlightParams{Variant: tc.variant, CommandIndex: tc.index})
			assert.Equal(t, tc.want, file)
			if file != "" {
				assert.Equal(t, "main", session)
			}
		})
	}
}
