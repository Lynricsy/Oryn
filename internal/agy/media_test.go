package agy

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/agy/acp"
	"github.com/Lynricsy/Oryn/internal/agy/conv"
)

const mediaGemini = "gemini-4-carbon"

func mediaCaps(audio, embedded bool) acp.AgentCapabilities {
	return acp.AgentCapabilities{PromptCapabilities: acp.PromptCapabilities{Image: true, Audio: audio, EmbeddedContext: embedded}}
}

func TestMediaBlocks(t *testing.T) {
	t.Parallel()
	blocks := []conv.Block{
		conv.TextBlock("q"),
		{Type: conv.BlockImage, MimeType: "image/png", Data: "SU1H"},
		{Type: conv.BlockAudio, MimeType: "audio/mpeg", Data: "QVVE"},
		{Type: conv.BlockVideo, MimeType: "video/mp4", Data: "VklE"},
		{Type: conv.BlockFile, MimeType: "application/pdf", Data: "UERG"},
	}
	types := func(bs []acp.ContentBlock) (out []string) {
		for _, b := range bs {
			out = append(out, b.Type)
		}
		return out
	}
	for name, c := range map[string]struct {
		caps  acp.AgentCapabilities
		model string
		want  []string
	}{
		"全部支持":      {mediaCaps(true, true), mediaGemini, []string{"text", "image", "audio", "resource", "resource"}},
		"旧版只有内嵌上下文": {mediaCaps(false, true), mediaGemini, []string{"text", "image", "text", "text", "text"}},
		"只有音频":      {mediaCaps(true, false), mediaGemini, []string{"text", "image", "audio", "text", "text"}},
		"模型不认":      {mediaCaps(true, true), "claude-opus-5-5", []string{"text", "image", "text", "text", "text"}},
	} {
		got := mediaBlocks(blocks, c.caps, c.model)
		assert.Equal(t, c.want, types(got), name)
		for i, b := range got[2:] {
			if b.Type == "text" {
				assert.Contains(t, b.Text, blocks[i+2].MimeType+" attachment omitted", name)
				assert.NotContains(t, b.Text, blocks[i+2].Data, name)
			}
		}
	}

	full := mediaBlocks(blocks, mediaCaps(true, true), mediaGemini)
	raw, err := json.Marshal(full[2:4])
	require.NoError(t, err)
	uri := full[3].Resource.URI
	assert.Regexp(t, `^attachment:///[0-9a-f]{16}\.mp4$`, uri)
	assert.JSONEq(t, `[{"type":"audio","mimeType":"audio/mpeg","data":"QVVE"},
		{"type":"resource","resource":{"uri":"`+uri+`","mimeType":"video/mp4","blob":"VklE"}}]`, string(raw))

	degraded, replaced := withoutMedia(full)
	assert.True(t, replaced)
	assert.Equal(t, []string{"text", "image", "text", "text", "text"}, types(degraded))
	assert.Equal(t, "audio", full[2].Type, "原来的块不变")
	_, replaced = withoutMedia(full[:2])
	assert.False(t, replaced)
}

func TestValidateMedia(t *testing.T) {
	t.Parallel()
	audio := func(data string) conv.ContentPart {
		return conv.ContentPart{Type: conv.PartAudio, InputAudio: &conv.InputAudio{Data: data, Format: "mp3"}}
	}
	mp3 := func(chars int) string {
		return base64.StdEncoding.EncodeToString([]byte("ID3" + strings.Repeat("\x00", chars/4*3-3)))
	}
	msg := func(role string, parts ...conv.ContentPart) conv.Message {
		return conv.Message{Role: role, Content: conv.PartsContent(parts...)}
	}
	half := mp3(maxMediaChars / 2)
	const secret = "U0VDUkVU"
	for name, c := range map[string]struct {
		msgs   []conv.Message
		status int // 0 = 通过
	}{
		"图文": {[]conv.Message{
			{Role: "user", Content: conv.TextContent("hi")},
			msg("user", conv.ContentPart{Type: "text", Text: "a"}, conv.ContentPart{Type: "image_url", ImageURL: &conv.ImageURL{URL: "https://x/y.png"}}),
			msg("assistant", conv.ContentPart{Type: "refusal"}),
		}, 0},
		"恰好到总量上限":  {[]conv.Message{msg("user", audio(half)), msg("user", audio(half))}, 0},
		"跨消息累计超限":  {[]conv.Message{msg("user", audio(half)), msg("user", audio(half)), msg("user", audio(mp3(8)))}, http.StatusRequestEntityTooLarge},
		"尾部坏数据":    {[]conv.Message{msg("user", audio(mp3(4000)+secret+"@@@@"))}, http.StatusBadRequest},
		"长度不是四的倍数": {[]conv.Message{msg("user", audio(mp3(4000)+"AA"))}, http.StatusBadRequest},
		"未知类型":     {[]conv.Message{msg("user", conv.ContentPart{Type: secret})}, http.StatusBadRequest},
		"助手消息带媒体":  {[]conv.Message{msg("assistant", audio(mp3(8)))}, http.StatusBadRequest},
		"远端视频": {[]conv.Message{msg("user", conv.ContentPart{Type: conv.PartVideo,
			VideoURL: &conv.VideoURL{URL: "https://x/" + secret}})}, http.StatusBadRequest},
	} {
		err := validateMedia(&conv.ChatRequest{Messages: c.msgs})
		if c.status == 0 {
			assert.NoError(t, err, name)
			continue
		}
		me, ok := errors.AsType[*mediaError](err)
		require.True(t, ok, name)
		assert.Equal(t, c.status, me.status, name)
		assert.NotContains(t, me.msg, secret, name)
	}
}
