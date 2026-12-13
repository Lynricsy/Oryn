package threads

import (
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
)

func TestElideLiveMedia(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want string // 空表示原样返回同一切片
	}{
		{
			name: "工具结果里的音频块",
			in:   `{"type":"tool_execution_end","toolCallId":"c1","toolName":"tts","result":{"content":[{"type":"text","text":"ok"},{"type":"audio","data":"UklGRiQAAABXQVZF","mimeType":"audio/wav","durationMs":1200}]},"isError":false}`,
			want: `{"type":"tool_execution_end","toolCallId":"c1","toolName":"tts","result":{"content":[{"type":"text","text":"ok"},{"type":"audio","data":"","mimeType":"audio/wav","durationMs":1200,"orynElided":16}]},"isError":false}`,
		},
		{
			name: "data 在 type 之前也能识别",
			in:   `{"type":"tool_execution_update","toolCallId":"c1","partialResult":{"content":[{"data":"AAAA","type":"audio"}]}}`,
			want: `{"type":"tool_execution_update","toolCallId":"c1","partialResult":{"content":[{"data":"","type":"audio","orynElided":4}]}}`,
		},
		{
			name: "blob 引用不动",
			in:   `{"type":"message_end","message":{"role":"toolResult","content":[{"type":"audio","data":"blob:sha256:0f1e","mimeType":"audio/wav"}]}}`,
		},
		{
			name: "图片块不动，同帧音频照裁",
			in:   `{"type":"message_end","message":{"content":[{"type":"image","data":"iVBORw0KGgo=","mimeType":"image/png"},{"type":"audio","data":"AAAA","mimeType":"audio/wav"}]}}`,
			want: `{"type":"message_end","message":{"content":[{"type":"image","data":"iVBORw0KGgo=","mimeType":"image/png"},{"type":"audio","data":"","mimeType":"audio/wav","orynElided":4}]}}`,
		},
		{
			name: "只有图片块",
			in:   `{"type":"message_end","message":{"content":[{"type":"image","data":"iVBORw0KGgo=","mimeType":"image/png"}]}}`,
		},
		{
			name: "video_read 的帧与音频 data URL",
			in:   `{"type":"tool_execution_end","toolCallId":"v1","toolName":"video_read","result":{"content":[],"providerMetadata":{"output":{"frames":[{"timestamp_seconds":1,"image_url":"data:image/jpeg;base64,/9j/"},{"timestamp_seconds":2,"image_url":"https://x/a.jpg"}],"audio":{"start_seconds":1,"audio_url":"data:audio/wav;base64,UklG"}}}}}`,
			want: `{"type":"tool_execution_end","toolCallId":"v1","toolName":"video_read","result":{"content":[],"providerMetadata":{"output":{"frames":[{"timestamp_seconds":1,"image_url":"","orynElided":27},{"timestamp_seconds":2,"image_url":"https://x/a.jpg"}],"audio":{"start_seconds":1,"audio_url":"","orynElided":26}}}}}`,
		},
		{
			name: "同一对象两个键累加",
			in:   `{"type":"x","o":{"image_url":"data:a","audio_url":"data:bc"}}`,
			want: `{"type":"x","o":{"image_url":"","audio_url":"","orynElided":13}}`,
		},
		{
			name: "数字精度、转义与空白原样保留",
			in:   `{"type":"message_end", "timestamp":1794477601000,"n":12345678901234567,"f":1.50,"e":1e400,"t":"<a href=\"x\">&amp;</a>","message":{"content":[{"type":"audio","data":"AAAA"} ]}}`,
			want: `{"type":"message_end", "timestamp":1794477601000,"n":12345678901234567,"f":1.50,"e":1e400,"t":"<a href=\"x\">&amp;</a>","message":{"content":[{"type":"audio","data":"","orynElided":4} ]}}`,
		},
		{
			name: "转义过的 data 按解码后字节数计",
			in:   `{"type":"audio","data":"A\u00e9\/"}`,
			want: `{"type":"audio","data":"","orynElided":4}`,
		},
		{
			name: "data 不是字符串不动",
			in:   `{"type":"x","c":[{"type":"audio","data":null}]}`,
		},
		{
			name: "非音频对象的 data 不动",
			in:   `{"type":"x","c":[{"type":"text","data":"AAAA"},{"kind":{"type":"audio"}},{"type":"audio","url":"data:x"}]}`,
		},
		{
			name: "没有特征",
			in:   `{"type":"message_update","assistantMessageEvent":{"type":"text_delta","delta":"hi"}}`,
		},
		{
			name: "非法 JSON",
			in:   `{"type":"x","c":[{"type":"audio","data":"AAAA"}`,
		},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			in := []byte(c.in)
			got := elideLiveMedia(in)
			if c.want == "" {
				require.Len(t, got, len(in))
				assert.Same(t, &in[0], &got[0], "原样返回同一切片")
				return
			}
			assert.Equal(t, c.want, string(got))
		})
	}
}

// 经 onFrame 进入实时缓冲与广播的都是裁过的帧。
func TestOnFrameElidesLiveMedia(t *testing.T) {
	f := newFixture(t, Config{})
	sink := &termSink{}
	f.s.SetSink(sink)
	orb := f.orb("ready")
	th := f.thread(orb, StateIdle)
	attach(th, fakeAgent(8), apigen.AgentStatusReady)
	big := strings.Repeat("QUJD", 1<<16)

	f.frame(th, `{"type":"agent_start"}`)
	f.frame(th, `{"type":"tool_execution_start","toolCallId":"c1","toolName":"tts","args":{}}`)
	f.frame(th, `{"type":"tool_execution_update","toolCallId":"c1","toolName":"tts","partialResult":{"content":[{"type":"audio","data":"`+big+`","mimeType":"audio/wav"}]}}`)

	_, frames, _, _ := sink.snapshot()
	require.NotEmpty(t, frames)
	last := frames[len(frames)-1]
	assert.Equal(t, `{"type":"tool_execution_update","toolCallId":"c1","toolName":"tts","partialResult":{"content":[{"type":"audio","data":"","mimeType":"audio/wav","orynElided":262144}]}}`, last)

	th.mu.Lock()
	defer th.mu.Unlock()
	require.NotNil(t, th.live.tools["c1"])
	assert.Equal(t, last, string(th.live.tools["c1"].update), "实时缓冲里留的是裁过的帧")
}
