package memory

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
)

// 请求与 Hindsight 1.3.2 拼出来的一样；after 为空表示最后一块。
func extractRequest(before, chunk, after string) []byte {
	m := extractHead + "\n\nChunk: 2 of 3\nEvent Date: Monday\nContext: 会话"
	if before != "" {
		m += "\n\nBEFORE THIS CHUNK (the end of the previous chunk). CONTEXT ONLY\n<<<\n" + before + "\n>>>"
	}
	m += extractBody + chunk
	if after != "" {
		m += extractAfter + "the start of the next chunk). CONTEXT ONLY\n<<<\n" + after + "\n>>>"
	}
	m += "\n\nExtract facts ONLY from what the Content says. Anything else is not a fact.\n\nReturn valid json only."
	b, _ := json.Marshal(map[string]any{"messages": []any{map[string]any{"role": "system", "content": "s"}, map[string]any{"role": "user", "content": m}}})
	return b
}

// 比对只放行整块都来自同一份内容的请求。漏判就是外发，所以每种都配一个「多了别处的几个字」的反例。
func TestExtractedMatchesWholeChunk(t *testing.T) {
	const doc = "第一段说到 web-02 上的服务，\n\n第二段 \"引号\"、\\转义\\ 与 tab\t混排。\n好的。\n\n最后 The deploy runs at 03:00, 别改。"
	in := func(body []byte, text string) bool {
		parts := extracted(userText(body))
		for _, p := range parts {
			if !strings.Contains(letters(text), p) {
				return false
			}
		}
		return len(parts) > 0
	}
	for name, chunk := range map[string]string{
		"整份": doc, "切在句子中间": doc[strings.Index(doc, "上的"):strings.Index(doc, "转义")], "很短": "好的。",
		"换行与空白变了": strings.Join(strings.Fields(doc), "  "), "含空行": "第一段说到 web-02 上的服务，\n\n第二段",
	} {
		assert.True(t, in(extractRequest("", chunk, ""), doc), name)
		assert.True(t, in(extractRequest("第一段说到", chunk, "最后\n\nThe deploy"), doc), name+"，带前后片段")
		assert.False(t, in(extractRequest("", chunk+"\n\n别处的话", ""), doc), name+"，多出一段")
		assert.False(t, in(extractRequest("别处的话", chunk, ""), doc), name+"，前面的片段是别处的")
		assert.False(t, in(extractRequest("", chunk, "别处\n\n的话"), doc), name+"，后面的片段是别处的")
	}
	assert.False(t, in([]byte(`{"messages":[{"role":"user","content":"`+"第一段说到"+`"}]}`), doc), "格式不认识时不放行")
	assert.False(t, in([]byte(`不是 JSON`), doc))
}
