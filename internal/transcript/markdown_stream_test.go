package transcript

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// 流式导出只在前瞻窗口里攒等结果的条目：结果紧跟调用时照常配对；结果远在窗口之外时，调用按「找不到结果」写出，
// 攒下的条目数始终不超过窗口。
func TestMarkdownStreamWindowBounded(t *testing.T) {
	call := func(i int) Entry {
		p := msg("assistant", []any{map[string]any{"type": "toolCall", "id": fmt.Sprintf("c%d", i), "name": "bash", "arguments": map[string]any{"command": "ls"}}}, nil)
		return Entry{Seq: int64(i), File: "s.jsonl", Type: "message", Payload: p}
	}
	result := func(i int) Entry {
		p := msg("toolResult", []any{map[string]any{"type": "text", "text": fmt.Sprintf("out-%d", i)}}, map[string]any{"toolCallId": fmt.Sprintf("c%d", i)})
		return Entry{Seq: int64(10000 + i), File: "s.jsonl", Type: "message", Payload: p}
	}
	meta := MarkdownMeta{Title: "t", Mode: "live", SharedAt: time.UnixMilli(0)}

	// 紧跟的结果：与整段渲染一致
	var near []Entry
	for i := range 3 {
		near = append(near, call(i), result(i))
	}
	var buf bytes.Buffer
	require.NoError(t, Markdown(&buf, meta, near))
	assert.Contains(t, buf.String(), "out-0")
	assert.Contains(t, buf.String(), "out-2")

	// 结果全部排在 300 个调用之后：窗口满了就先写出最早的调用（不带结果），窗口不再增长
	var out bytes.Buffer
	m := NewMarkdownStream(&out, meta)
	n := markdownWindowEntries + 44
	for i := range n {
		require.NoError(t, m.Add(call(i)))
		assert.LessOrEqual(t, m.held, markdownWindowEntries)
	}
	for i := range n {
		require.NoError(t, m.Add(result(i)))
	}
	require.NoError(t, m.Close())
	s := out.String()
	assert.NotContains(t, s, "out-0\n", "最早的调用已在结果到达前写出")
	assert.Contains(t, s, fmt.Sprintf("out-%d\n", n-1), "仍在窗口里的调用等到了结果")
	assert.Equal(t, n, strings.Count(s, "**▸ bash**"))
	assert.Empty(t, m.queue)
	assert.Empty(t, m.need)
}

// 窗口也按字节计：大 payload 的条目不会因为条数少就无限攒着。
func TestMarkdownStreamWindowBytes(t *testing.T) {
	big := strings.Repeat("x", 1<<20)
	var out bytes.Buffer
	m := NewMarkdownStream(&out, MarkdownMeta{Mode: "live", SharedAt: time.UnixMilli(0)})
	for i := range 20 {
		p := msg("assistant", []any{
			map[string]any{"type": "text", "text": big},
			map[string]any{"type": "toolCall", "id": fmt.Sprintf("c%d", i), "name": "bash", "arguments": map[string]any{}},
		}, nil)
		require.NoError(t, m.Add(Entry{Seq: int64(i), File: "s.jsonl", Type: "message", Payload: json.RawMessage(p)}))
		assert.LessOrEqual(t, m.queued, markdownWindowBytes+(2<<20))
	}
	require.NoError(t, m.Close())
}
