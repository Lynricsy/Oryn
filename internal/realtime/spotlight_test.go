package realtime

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/transcript"
)

func TestPrivateSpotlight(t *testing.T) {
	const result = `{"role":"toolResult","content":"visible","details":{"size":9007199254740993,"spotlight":{"request":{"task":"private"}},"toolCommands":[{"inner":{"spotlight":{"original":{"url":"local://3.log"}}}}]}}`
	const want = `{"role":"toolResult","content":"visible","details":{"size":9007199254740993,"toolCommands":[{"inner":{}}]}}`
	e := transcript.Entry{File: "main.jsonl", Type: "message", Payload: json.RawMessage(`{"message":` + result + `}`)}
	pub, ok := transcript.Public(e)
	require.True(t, ok)
	assert.JSONEq(t, `{"message":`+want+`}`, string(pub.Payload))
	assert.Contains(t, string(pub.Payload), "9007199254740993")
	assert.Contains(t, string(e.Payload), "private")
	for kind, field := range map[string]string{"message_end": "message", "tool_execution_end": "result", "tool_execution_update": "partialResult"} {
		prefix := `{"type":"` + kind + `","` + field + `":`
		f, ok := publicFrame(json.RawMessage(prefix + result + `}`))
		require.True(t, ok, kind)
		assert.JSONEq(t, prefix+want+`}`, string(f), kind)
	}
}
