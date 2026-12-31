package memory

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestOpaqueMedia(t *testing.T) {
	for _, typ := range []string{"audio", "audio_url", "input_audio", "video", "video_url", "input_video", "input_video_reference", "file", "input_file", "file_url"} {
		t.Run(typ, func(t *testing.T) {
			assert.True(t, opaque([]byte(`{"messages":[{"role":"user","content":[{"type":"`+typ+`","data":"AAAA"}]}]}`)))
			assert.True(t, opaque([]byte(`{"input":[{"role":"user","content":[{"type":"`+typ+`","data":"AAAA"}]}]}`)))
		})
	}
	assert.False(t, opaque([]byte(`{"messages":[{"content":[{"type":"text","text":"video_url"}]}]}`)))
}
