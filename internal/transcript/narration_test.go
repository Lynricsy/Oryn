package transcript

import (
	"bytes"
	"encoding/base64"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// 仿真实签名的明文头：外层 `{1: 4, 2: 信封}`，信封 `{1: 头, 2: 密文}`，头的字段 8 是块类型。同 Web 的 Transcript.test.tsx。
func fakeSignature(kind string) string {
	varint := func(n int) []byte { return []byte{byte(n&0x7f) | 0x80, byte(n >> 7)} }
	header := append([]byte{0x08, 0x24, 0x18, 0x02, 0x38, 0x01, 0x42, byte(len(kind))}, kind...)
	envelope := append([]byte{0x0a, byte(len(header))}, header...)
	envelope = append(append(envelope, 0x12), varint(9000)...)
	envelope = append(envelope, bytes.Repeat([]byte{0xab}, 9000)...)
	out := append([]byte{0x08, 0x04, 0x12}, varint(len(envelope))...)
	return base64.StdEncoding.EncodeToString(append(out, envelope...))
}

// 导出里，agent 在工具调用之间写给用户的话按正文写出；推理、短标题和读不懂的签名仍折进 Thinking。
func TestMarkdownNarrationIsProse(t *testing.T) {
	for _, tc := range []struct {
		name  string
		extra map[string]any
		prose bool
	}{
		{"标记", map[string]any{"narration": true}, true},
		{"进度更新", map[string]any{"progressUpdate": true}, true},
		{"签名", map[string]any{"thinkingSignature": fakeSignature("narration")}, true},
		{"推理签名", map[string]any{"thinkingSignature": fakeSignature("thinking")}, false},
		{"前缀相同的别种类型", map[string]any{"thinkingSignature": fakeSignature("narration_v2")}, false},
		{"截断的签名", map[string]any{"thinkingSignature": fakeSignature("narration")[:20]}, false},
		{"恰好截成 narration 的别种类型", map[string]any{"thinkingSignature": fakeSignature("narration_v2")[:32]}, false},
		{"别家的 JSON 签名", map[string]any{"thinkingSignature": `{"type":"reasoning","id":"narration"}`}, false},
		{"短标题", map[string]any{"thinkingSignature": fakeSignature("narration"), "titles": true}, false},
		{"没有签名", nil, false},
	} {
		block := map[string]any{"type": "thinking", "thinking": "已渲染 4653 帧。"}
		for k, v := range tc.extra {
			block[k] = v
		}
		var out bytes.Buffer
		e := Entry{Seq: 1, File: "s.jsonl", Type: "message", Payload: msg("assistant", []any{block}, nil)}
		require.NoError(t, Markdown(&out, MarkdownMeta{Title: "t", Mode: "live", SharedAt: time.UnixMilli(0)}, []Entry{e}))
		assert.Contains(t, out.String(), "已渲染 4653 帧。", tc.name)
		assert.Equal(t, tc.prose, !strings.Contains(out.String(), "<summary>Thinking</summary>"), tc.name)
	}
}
