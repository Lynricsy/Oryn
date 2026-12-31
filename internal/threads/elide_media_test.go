package threads

import (
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestElideLiveMediaBlocks(t *testing.T) {
	for _, tc := range []struct{ name, in, want string }{
		{
			"视频保留来源和预览引用",
			`{"type":"message_end","message":{"content":[{"data":"QUJD", "type": "video","videoId":"v1","sourcePath":"local://clip.mp4","preview":{"type":"image","data":"blob:sha256:abc"}}]}}`,
			`{"type":"message_end","message":{"content":[{"data":"", "type": "video","videoId":"v1","sourcePath":"local://clip.mp4","preview":{"type":"image","data":"blob:sha256:abc"},"orynElided":4}]}}`,
		},
		{
			"文件与普通字段同帧",
			`[{"type":"file","name":"a.pdf","data":"JVBERg=="},{"type":"file","data":"blob:sha256:abc"},{"type":"text","data":"note"}]`,
			`[{"type":"file","name":"a.pdf","data":"","orynElided":8},{"type":"file","data":"blob:sha256:abc"},{"type":"text","data":"note"}]`,
		},
		{
			"嵌套音视频和文件不漏出原件",
			`[{"type":"input_audio","input_audio":{"format":"wav","data":"AAAA"}},{"type":"video_url","video_url":{"url":"data:video/mp4;base64,AAAA"}},{"type":"file","file":{"filename":"a.pdf","file_data":"JVBERg=="}}]`,
			`[{"type":"input_audio","input_audio":{"format":"wav","data":"","orynElided":4}},{"type":"video_url","video_url":{"url":"","orynElided":26}},{"type":"file","file":{"filename":"a.pdf","file_data":"","orynElided":8}}]`,
		},
		{
			"只裁媒体的内联网址",
			`{"video_url": "data:video/mp4;base64,AAAA","file_url":"https://example.org/a.pdf","url":"data:text/plain,hello"}`,
			`{"video_url": "","file_url":"https://example.org/a.pdf","url":"data:text/plain,hello","orynElided":26}`,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			assert.Equal(t, tc.want, string(elideLiveMedia([]byte(tc.in))))
		})
	}
}
