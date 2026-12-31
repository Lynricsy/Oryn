package transcript

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestMediaTranscript(t *testing.T) {
	content := json.RawMessage(`[{"type":"audio","data":"AAAA"},{"type":"text","text":"compare"},{"type":"video","sourcePath":"local://clip.mp4","videoId":"v1","preview":{"type":"image","data":"BBBB"}},{"type":"file","data":"CCCC"}]`)
	user := Entry{Type: "message", Payload: msg("user", content, nil)}
	role, line := LineText(user)
	assert.Equal(t, "user", role)
	assert.Equal(t, "<audio>\ncompare\n<video>\n<file>", line)

	call := Entry{Type: "message", Payload: msg("assistant", json.RawMessage(`[{"type":"toolCall","id":"c","name":"read","arguments":{}}]`), nil)}
	result := Entry{Type: "message", Payload: msg("toolResult", content, map[string]any{"toolName": "read", "toolCallId": "c"})}
	var md strings.Builder
	require.NoError(t, Markdown(&md, MarkdownMeta{}, []Entry{user, call, result}))
	assert.Contains(t, md.String(), "compare\n\n*[audio]*\n*[video]*\n*[file]*")
	assert.Contains(t, md.String(), "[audio]\ncompare\n[video]\n[file]")
	for _, raw := range []string{"AAAA", "BBBB", "CCCC", "local://"} {
		assert.NotContains(t, md.String(), raw)
	}
}

func TestFileMentionLineText(t *testing.T) {
	e := Entry{Type: "message", Payload: json.RawMessage(`{"message":{"role":"fileMention","files":[{"path":"a.mp4","image":{"type":"image","data":"AAAA"},"video":{"type":"video","sourcePath":"local://a.mp4"}},{"path":"b.wav","audio":{"type":"audio","data":"BBBB"}},{"path":"c.pdf","content":"private"}]}}`)}
	role, line := LineText(e)
	assert.Equal(t, "fileMention", role)
	assert.Equal(t, "<video>\n<audio>\n<file>", line)
	var md strings.Builder
	require.NoError(t, Markdown(&md, MarkdownMeta{}, []Entry{e}))
	assert.Contains(t, md.String(), "*[video]*\n*[audio]*\n*[file]*")
	assert.NotContains(t, md.String(), "private")
}
