package memory

import (
	"encoding/json"
	"os"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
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

// 出口靠抽取请求的固定格式认来源，格式变了就一律推迟，记忆会写不进去。下面几条由钉住的那版 Hindsight（1.3.2）的
// `_build_user_message` 直接生成；换镜像时先用新版重新生成并通过，再改这里的摘要。
func TestExtractFormatOfPinnedHindsight(t *testing.T) {
	compose, err := os.ReadFile("../../deploy/hindsight/compose.yaml")
	require.NoError(t, err)
	require.Contains(t, string(compose), "hindsight-api:1.3-slim@sha256:751b0d2a75648dce4ea8911c4352c791fcf20728490bdee956c19149a1c2e862",
		"Hindsight 换了镜像：先用新版的 _build_user_message 重新生成下面的请求")
	for name, msg := range map[string]string{
		"无上下文":      "Extract facts from the following chunk.\n\nChunk: 1/1\nEvent Date: Unknown\nContext: none\nMetadata:\n  oryn_write: W\n\nContent:\n预算 123\n\nWrite each fact in the language the Content above is written in.",
		"有上下文":      "Extract facts from the following chunk.\n\nChunk: 1/1\nEvent Date: Unknown\nContext: omp\nMetadata:\n  session_id: S\n\nContent:\n预算 123\n\nWrite each fact in the language the Content above is written in.",
		"带前后块":      "Extract facts from the following chunk.\n\nChunk: 2/3\nEvent Date: Unknown\nContext: omp\nMetadata:\n  session_id: S\n\nBEFORE THIS CHUNK (the end of the previous chunk of the same document). CONTEXT ONLY — NOT part of this chunk. Its facts are extracted from its own chunk, so extracting them here stores them twice. Use it only to understand what the Content refers to: a reply to a question or a list, a choice between options, a pronoun or a name.\n<<<\n前文\n>>>\n\nContent:\n预算 123\n\nAFTER THIS CHUNK (the start of the next chunk of the same document). CONTEXT ONLY — NOT part of this chunk. Its facts are extracted from its own chunk, so extracting them here stores them twice. Use it only to understand what the Content refers to: a reply to a question or a list, a choice between options, a pronoun or a name.\n<<<\n后文\n>>>\n\nExtract facts ONLY from what the Content says. Anything that appears only in the CONTEXT ONLY sections is not a fact of this chunk, even when it is about the user. Write each fact from the Content so it makes sense on its own, naming what it refers to (the option chosen, the item approved, the person meant) instead of 'option 1', 'the cheaper one' or 'her'.\n\nWrite each fact in the language the Content above is written in.",
		"带叙述人与输出语言": "任务说明\n\nExtract facts from the following chunk.\n\nChunk: 1/1\nEvent Date: Unknown\nContext: omp\nMetadata:\n  session_id: S\nNarrator: oryn (the AI agent whose memory this is). By default, first-person statements like \"I did X\" are oryn's own actions → classify as \"assistant\". BUT the Context above takes precedence: if it identifies a different first-person speaker (e.g. a user or customer in a transcript), attribute those statements to that speaker and classify them as \"world\", not \"assistant\".\n\nContent:\n预算 123\n\nExtract only what the extraction instructions above ask for. Anything they leave out must not become a fact.",
	} {
		about, key, val := "omp", "session_id", "S"
		if name == "无上下文" {
			about, key, val = "", writeMark, "W"
		}
		assert.True(t, marked(msg, about, key, val), name)
		parts := extracted(msg)
		require.NotEmpty(t, parts, name)
		assert.Equal(t, letters("预算 123"), parts[len(parts)-1], name)
	}
}
