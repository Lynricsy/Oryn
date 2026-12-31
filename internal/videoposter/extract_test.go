package videoposter_test

import (
	"bytes"
	"context"
	"image"
	"image/jpeg"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/sandbox"
	"github.com/Lynricsy/Oryn/internal/videoposter"
)

func TestExtract(t *testing.T) {
	if abi, err := sandbox.Probe(); err != nil || abi < 3 {
		t.Skip("需要 Landlock ABI ≥ 3")
	}
	ffmpeg, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("需要 ffmpeg")
	}
	encoders, err := exec.CommandContext(t.Context(), ffmpeg, "-hide_banner", "-encoders").Output()
	require.NoError(t, err)
	for _, tc := range []struct {
		name, mime, format, codec, source string
		size                              image.Point
		black                             bool
	}{
		{"黑场开头且索引在末尾", "video/mp4", "mp4", "mpeg4", "color=red:s=1280x720:r=10:d=1,drawbox=c=black:t=fill:enable='lt(n,5)'", image.Pt(960, 540), false},
		{"单帧竖屏", "video/x-matroska", "matroska", "mpeg4", "color=red:s=600x1200:r=25:d=0.04", image.Pt(480, 960), false},
		{"全黑短片", "video/quicktime", "mov", "mpeg4", "color=black:s=96x64:r=25:d=0.04", image.Pt(96, 64), true},
		{"WebM", "video/webm; codecs=vp8", "webm", "libvpx", "color=red:s=96x64:d=0.2", image.Pt(96, 64), false},
		{"Ogg", "video/ogg", "ogg", "libtheora", "color=red:s=96x64:d=0.2", image.Pt(96, 64), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if !bytes.Contains(encoders, []byte(" "+tc.codec+" ")) {
				t.Skipf("生成样片需要 %s", tc.codec)
			}
			path := filepath.Join(t.TempDir(), "blob")
			cmd := exec.CommandContext(t.Context(), ffmpeg, "-v", "error", "-f", "lavfi", "-i", tc.source, "-threads", "1", "-c:v", tc.codec, "-f", tc.format, path)
			out, err := cmd.CombinedOutput()
			require.NoError(t, err, "%s", out)

			data, err := videoposter.Extract(t.Context(), path, tc.mime)
			require.NoError(t, err)
			img, err := jpeg.Decode(bytes.NewReader(data))
			require.NoError(t, err)
			require.Equal(t, tc.size, img.Bounds().Size())
			r, g, b, _ := img.At(tc.size.X/2, tc.size.Y/2).RGBA()
			if tc.black {
				require.Less(t, r, uint32(0x1000))
			} else {
				require.Greater(t, r, uint32(0xe000), "封面应跳过黑场")
			}
			require.Less(t, g+b, uint32(0x2000))

			// 将可解码的视频伪装成另一种容器，不能通过自动探测绕过指定解封装器。
			if tc.mime == "video/mp4" {
				_, err = videoposter.Extract(t.Context(), path, "video/ogg")
				require.Error(t, err)
				require.NotErrorIs(t, err, videoposter.ErrUnavailable)
			}
		})
	}
}

func TestExtractUnavailable(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	_, err := videoposter.Extract(ctx, "blob", "video/mp4")
	require.ErrorIs(t, err, context.Canceled)

	t.Setenv("PATH", t.TempDir())
	_, err = videoposter.Extract(t.Context(), "blob", "video/mp4")
	require.ErrorIs(t, err, videoposter.ErrUnavailable)
	_, err = videoposter.Extract(t.Context(), "blob", "audio/ogg")
	require.Error(t, err)
	require.NotErrorIs(t, err, videoposter.ErrUnavailable)
}
