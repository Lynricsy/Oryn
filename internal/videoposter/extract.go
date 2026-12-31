// Package videoposter 从不可信的视频 blob 提取单帧封面。
package videoposter

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image/jpeg"
	"os"
	"os/exec"
	"runtime"
	"strings"
	"time"

	"github.com/Lynricsy/Oryn/internal/sandbox"
)

// ErrUnavailable 表示当前主机缺少 ffmpeg 或不能安全隔离解码进程。
var ErrUnavailable = errors.New("video poster extraction unavailable")

// Extract 从本地普通文件提取长边不超过 960 像素的 JPEG。没有 ffmpeg 或无法隔离时不解码。
func Extract(ctx context.Context, path, mime string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	var format string
	mediaType, _, _ := strings.Cut(mime, ";")
	switch strings.ToLower(strings.TrimSpace(mediaType)) {
	case "video/mp4", "video/quicktime", "video/x-m4v":
		format = "mov"
	case "video/webm", "video/x-matroska":
		format = "matroska"
	case "video/ogg":
		format = "ogg"
	default:
		return nil, errors.New("unsupported video type")
	}
	bin, err := exec.LookPath("ffmpeg")
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrUnavailable, err)
	}
	programs, err := sandbox.ExecPaths(bin)
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrUnavailable, err)
	}
	info, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, errors.New("video is not a regular file")
	}

	var data []byte
	done := make(chan struct{})
	go func() {
		defer close(done)
		runtime.LockOSThread() // 隔离不可逆，不解锁，让线程随 goroutine 一起结束。
		if cause := restrict(path, programs); cause != nil {
			err = fmt.Errorf("%w: %w", ErrUnavailable, cause)
			return
		}
		data, err = decode(ctx, programs[0], path, format)
	}()
	<-done
	return data, err
}

func decode(ctx context.Context, bin, path, format string) ([]byte, error) {
	// 前 90 帧里挑首个不是黑场的画面。保留一份首帧排在候选帧之后，
	// 全黑或只有一帧的短片也能出图，不必二次解码。
	const filter = "split[scan][first];" +
		"[scan]trim=end_frame=90,blackframe=amount=0,metadata=mode=select:key=lavfi.blackframe.pblack:value=98:function=less[visible];" +
		"[first]trim=end_frame=1[fallback];" +
		"[visible][fallback]concat=n=2:v=1:a=0,scale='min(iw,960)':'min(ih,960)':force_original_aspect_ratio=decrease"
	// 必须可寻址，MP4 的索引可能在末尾。显式指定 file 和解封装器，不探测播放列表。
	cmd := exec.CommandContext(ctx, bin,
		"-nostdin", "-v", "error", "-cpucount", "1", "-filter_threads", "1", "-max_alloc", "100663296",
		"-protocol_whitelist", "file", "-f", format, "-max_streams", "32", "-max_pixels", "16777216",
		"-threads", "1", "-i", "file:"+path, "-map", "0:V:0", "-map_metadata", "-1",
		"-vf", filter, "-frames:v", "1", "-c:v", "mjpeg", "-q:v", "3", "-threads", "1", "-f", "image2pipe", "pipe:1")
	cmd.Env = []string{"LC_ALL=C"}
	cmd.WaitDelay = 250 * time.Millisecond
	var out output
	cmd.Stdout = &out
	err := cmd.Run()
	if ctx.Err() != nil {
		return nil, ctx.Err()
	}
	if err != nil {
		if cmd.Process == nil {
			return nil, fmt.Errorf("%w: %w", ErrUnavailable, err)
		}
		return nil, fmt.Errorf("ffmpeg: %w", err)
	}
	cfg, err := jpeg.DecodeConfig(bytes.NewReader(out))
	if err != nil || cfg.Width > 960 || cfg.Height > 960 || !bytes.HasSuffix(out, []byte{0xff, 0xd9}) {
		return nil, errors.New("invalid video poster")
	}
	return out, nil
}

type output []byte

func (o *output) Write(p []byte) (int, error) {
	if len(*o)+len(p) > 2<<20 {
		return 0, errors.New("video poster too large")
	}
	*o = append(*o, p...)
	return len(p), nil
}
