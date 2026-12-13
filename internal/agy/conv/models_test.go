package conv

import (
	"bytes"
	"encoding/json"
	"testing"

	"github.com/Lynricsy/Oryn/internal/agy/agyapi"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestModelMeta(t *testing.T) {
	t.Parallel()
	carbon := ModelMeta("gemini-4-carbon", nil)
	assert.Equal(t, agyapi.Model{ID: "gemini-4-carbon", Name: "Gemini 4 Carbon", Efforts: []string{"low", "medium", "high"},
		DefaultEffort: "medium", ContextWindow: DeclaredContextWindow, MaxTokens: 262_144, Input: []string{"text", "image"}}, carbon)
	assert.Equal(t, "high", ModelMeta("gemini-4-neon", nil).DefaultEffort)
	oss := ModelMeta("gpt-oss-120b-medium", nil)
	assert.Empty(t, oss.Efforts)
	assert.Empty(t, oss.DefaultEffort)
	assert.Equal(t, 131_072, oss.ContextWindow)
	assert.Equal(t, []string{"text"}, oss.Input)
	// agy 报的档位优先。
	assert.Equal(t, []string{"low", "high"}, ModelMeta("gemini-4-carbon", []string{"low", "high"}).Efforts)
	assert.Equal(t, "low", ModelMeta("gemini-4-carbon", []string{"low", "high"}).DefaultEffort)

	unknown := ModelMeta("gemini-5-xenon", []string{"low", "medium"})
	assert.Equal(t, "Gemini 5 Xenon", unknown.Name)
	assert.Equal(t, FallbackContextWindow, unknown.ContextWindow)
	assert.Equal(t, "medium", unknown.DefaultEffort)
	assert.Equal(t, []string{"text"}, unknown.Input)
	assert.Empty(t, ModelMeta("x", nil).Efforts)
}

func TestRoster(t *testing.T) {
	t.Parallel()
	ids := func(ms []agyapi.Model) map[string][]string {
		out := map[string][]string{}
		for _, m := range ms {
			out[m.ID] = m.Efforts
		}
		return out
	}
	// 裸 id 与 thought_level。
	assert.Equal(t, map[string][]string{
		"gemini-4-carbon":     {"low", "medium", "high"},
		"gemini-3.8-flash":    {"low", "medium", "high"},
		"gpt-oss-120b-medium": nil,
	}, ids(Roster([]string{"gemini-4-carbon", "gemini-3.8-flash", "gpt-oss-120b-medium", "gemini-4-argon-disabled"}, []string{"low", "medium", "high"})))
	// 只广播带档位后缀的值：按后缀并成一个模型。
	got := Roster([]string{"gemini-4-hydrogen-low", "gemini-4-hydrogen-high", "gemini-4-carbon"}, nil)
	require.Len(t, got, 2)
	assert.Equal(t, "gemini-4-hydrogen", got[0].ID)
	assert.Equal(t, []string{"low", "high"}, got[0].Efforts)
	assert.Equal(t, "gemini-4-carbon", got[1].ID)
}

func TestAgyModelValueAndEffort(t *testing.T) {
	t.Parallel()
	assert.Equal(t, "gemini-4-carbon", AgyModelValue("gemini-4-carbon", "high", "medium", nil))
	assert.Equal(t, "gemini-4-carbon", AgyModelValue("gemini-4-carbon", "high", "medium", []string{"gemini-4-carbon", "gemini-4-carbon-high"}))
	adv := []string{"gemini-4-hydrogen-medium", "gemini-4-hydrogen-high"}
	assert.Equal(t, "gemini-4-hydrogen-high", AgyModelValue("gemini-4-hydrogen", "high", "medium", adv))
	assert.Equal(t, "gemini-4-hydrogen-medium", AgyModelValue("gemini-4-hydrogen", "xhigh", "medium", adv))
	assert.Equal(t, "gemini-4-hydrogen", AgyModelValue("gemini-4-hydrogen", "low", "low", adv))

	e := []string{"low", "medium", "high"}
	for req, want := range map[string]string{"": "medium", "high": "high", "minimal": "low", "none": "low", "xhigh": "high", "max": "high", "persistent": "medium", "bogus": "medium"} {
		assert.Equal(t, want, MapEffort(req, e, "medium"), req)
	}
	assert.Equal(t, "low", MapEffort("", []string{"low", "high"}, "medium"))
	assert.Empty(t, MapEffort("high", nil, ""))
}

func TestContentWire(t *testing.T) {
	t.Parallel()
	var req ChatRequest
	body := `{"model":"m","stream":true,"messages":[
		{"role":"system","content":"S"},
		{"role":"user","content":[{"type":"text","text":"a"},{"type":"image_url","image_url":{"url":"data:image/png;base64,AAEC"}},{"type":"image_url","image_url":{"url":"https://x/y.png"}},{"type":"input_audio"}]},
		{"role":"assistant","content":null,"tool_calls":[{"id":"c1","type":"function","function":{"name":"read","arguments":"{}"}}]},
		{"role":"tool","tool_call_id":"c1","content":"r"}],
		"tool_choice":"none","reasoning_effort":"high"}`
	require.NoError(t, json.Unmarshal([]byte(body), &req))
	require.Len(t, req.Messages, 4)
	assert.False(t, req.Messages[0].Content.IsParts)
	assert.Equal(t, "S", req.Messages[0].Content.Text)
	u := req.Messages[1].Content
	assert.True(t, u.IsParts)
	assert.Equal(t, []Block{TextBlock("a"), {Type: BlockImage, MimeType: "image/png", Data: "AAEC"}, TextBlock("[image: https://x/y.png]")}, u.Blocks())
	assert.Equal(t, "a", u.PlainText())
	assert.Empty(t, req.Messages[2].Content.Blocks())
	mode, _ := ParseToolChoice(req.ToolChoice)
	assert.Equal(t, ToolChoiceNone, mode)
	// 原始 JSON 原样保留（含未知段）。
	out, err := json.Marshal(req.Messages[1])
	require.NoError(t, err)
	assert.Contains(t, string(out), `{"type":"input_audio"}`)
	// 自己构造的消息按字段编码。
	out, err = json.Marshal(Message{Role: RoleAssistant, Content: TextContent("hi")})
	require.NoError(t, err)
	assert.JSONEq(t, `{"role":"assistant","content":"hi"}`, string(out))
	assert.Error(t, json.Unmarshal([]byte(`{"role":"user","content":42}`), &Message{}))
}

func TestStreamChunks(t *testing.T) {
	t.Parallel()
	s := Stream{ID: "chatcmpl-1", Model: "gemini-4-carbon", Created: 7}
	var buf bytes.Buffer
	require.NoError(t, WriteSSE(&buf, s.Reasoning("think <a&b>")))
	require.NoError(t, WriteSSE(&buf, s.Text("hi")))
	require.NoError(t, WriteSSE(&buf, s.ToolCall(1, ToolCall{ID: "call_X", Function: FunctionCall{Name: "read", Arguments: `{"p":1}`}})))
	require.NoError(t, WriteSSE(&buf, s.Finish(FinishToolCalls)))
	require.NoError(t, WriteSSE(&buf, s.Usage(Tokens{Input: 10, CacheRead: 5, CacheWrite: 1, Output: 3, Reasoning: 2}.Usage())))
	require.NoError(t, WriteDone(&buf))
	want := `data: {"id":"chatcmpl-1","object":"chat.completion.chunk","created":7,"model":"gemini-4-carbon","choices":[{"index":0,"delta":{"role":"assistant","reasoning_content":"think <a&b>"},"finish_reason":null}]}

data: {"id":"chatcmpl-1","object":"chat.completion.chunk","created":7,"model":"gemini-4-carbon","choices":[{"index":0,"delta":{"role":"assistant","content":"hi"},"finish_reason":null}]}

data: {"id":"chatcmpl-1","object":"chat.completion.chunk","created":7,"model":"gemini-4-carbon","choices":[{"index":0,"delta":{"role":"assistant","tool_calls":[{"index":1,"id":"call_X","type":"function","function":{"name":"read","arguments":"{\"p\":1}"}}]},"finish_reason":null}]}

data: {"id":"chatcmpl-1","object":"chat.completion.chunk","created":7,"model":"gemini-4-carbon","choices":[{"index":0,"delta":{},"finish_reason":"tool_calls"}]}

data: {"id":"chatcmpl-1","object":"chat.completion.chunk","created":7,"model":"gemini-4-carbon","choices":[],"usage":{"prompt_tokens":16,"completion_tokens":5,"total_tokens":21,"prompt_tokens_details":{"cached_tokens":5,"cache_write_tokens":1},"completion_tokens_details":{"reasoning_tokens":2}}}

data: [DONE]

`
	assert.Equal(t, want, buf.String())
	assert.Equal(t, FinishStop, FinishReason("end_turn"))
	assert.Equal(t, FinishLength, FinishReason("max_tokens"))
	assert.Equal(t, FinishContentFilter, FinishReason("refusal"))
}
