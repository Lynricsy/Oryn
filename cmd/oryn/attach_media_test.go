package main

import (
	"encoding/json"
	"testing"

	"github.com/stretchr/testify/assert"

	"github.com/Lynricsy/Oryn/internal/transcript"
)

func TestAttachMediaEntry(t *testing.T) {
	a := &attacher{}
	for _, tc := range []struct{ name, content, want string }{
		{"纯媒体消息", `[{"type":"audio","data":"AAAA"},{"type":"video","sourcePath":"local://clip.mp4"}]`, "[user] <audio>\n<video>"},
		{"图片和文字", `[{"type":"image","data":"AAAA"},{"type":"text","text":"look"}]`, "[user] look"},
		{"纯图片消息", `[{"type":"image","data":"AAAA"}]`, "[user] <image>"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := transcript.Entry{Type: "message", Payload: json.RawMessage(`{"message":{"role":"user","content":` + tc.content + `}}`)}
			assert.Equal(t, []string{tc.want}, a.entryLines(e))
		})
	}
}
