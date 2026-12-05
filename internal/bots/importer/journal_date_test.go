package importer

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

// TestStripJournalDate（M49）：导出的日志原文自带 `[YYYY-MM-DD] `，导入前去掉，免得 WriteBotJournal 再加一次成双前缀；
// 不是日期、去掉后为空的原样保留。
func TestStripJournalDate(t *testing.T) {
	for in, want := range map[string]string{
		"[2026-12-01] 修好了 CI":  "修好了 CI",
		"[2026-12-01] [x] 列表项": "[x] 列表项",
		"[2026-13-01] 不是日期":    "[2026-13-01] 不是日期",
		"[note] 普通文本":          "[note] 普通文本",
		"[2026-12-01] ":        "[2026-12-01] ",
		"没有前缀":                 "没有前缀",
		"[2026-12-01]没有空格":     "[2026-12-01]没有空格",
	} {
		assert.Equal(t, want, stripJournalDate(in), in)
	}
}
