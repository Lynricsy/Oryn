package videoposter

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"sync"
	"time"

	"github.com/Lynricsy/Oryn/internal/embedref"
)

// 封面只属于不可变的原文件，和它一起删除，不单独参与引用计数。
const (
	Suffix     = ".poster.jpg"
	TempPrefix = ".blob-"
)

// 文件库和快照共用解码额度。同一路径只排一次；满时跳过预生成，首次查看仍能补。
var (
	decoders  = make(chan struct{}, 2)
	mu        sync.Mutex
	publishMu sync.Mutex
	pending   = make(map[string]chan struct{})
	failed    = make(map[string]time.Time)
)

// Warm 在文件落盘后预生成封面，不阻塞消息入库。ready 非空时先等已发出的 blob.fetch，不主动回源。
func Warm(path, mime string, ready <-chan struct{}) {
	if kind, _ := embedref.KindOfMIME(mime); kind == embedref.Video {
		schedule(path, mime, ready)
	}
}

// Open 打开已授权视频的封面。旧视频没有封面时合并并发请求，某个页面关闭不取消其余读者的任务。
func Open(ctx context.Context, path, mime string) (*os.File, error) {
	if kind, _ := embedref.KindOfMIME(mime); kind != embedref.Video {
		return nil, os.ErrNotExist
	}
	if f, err := os.Open(path + Suffix); !errors.Is(err, os.ErrNotExist) {
		return f, err
	}
	done := schedule(path, mime, nil)
	if done == nil {
		return nil, os.ErrNotExist
	}
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-done:
		return os.Open(path + Suffix)
	}
}

func schedule(path, mime string, ready <-chan struct{}) <-chan struct{} {
	mu.Lock()
	defer mu.Unlock()
	if done := pending[path]; done != nil {
		return done
	}
	if len(pending) >= 32 || time.Now().Before(failed[path]) {
		return nil
	}
	done := make(chan struct{})
	pending[path] = done
	go func() {
		// 只持有文件路径，不持有请求或数据库；排队及解码都有截止时间。
		ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
		defer cancel()
		err := generate(ctx, path, mime, ready)
		mu.Lock()
		defer mu.Unlock()
		delete(pending, path)
		close(done)
		if err != nil && !errors.Is(err, os.ErrNotExist) && !errors.Is(err, context.DeadlineExceeded) {
			// 损坏的快照不能让重复的公开请求持续启动解码器。
			if len(failed) >= 256 {
				clear(failed)
			}
			failed[path] = time.Now().Add(5 * time.Minute)
			if !errors.Is(err, ErrUnavailable) {
				slog.Debug("生成视频封面失败", "err", err)
			}
		}
	}()
	return done
}

func generate(ctx context.Context, path, mime string, ready <-chan struct{}) error {
	if ready != nil {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ready:
		}
	}
	if _, err := os.Stat(path + Suffix); !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if _, err := os.Stat(path); err != nil {
		return err
	}
	select {
	case <-ctx.Done():
		return ctx.Err()
	case decoders <- struct{}{}:
	}
	jpeg, err := Extract(ctx, path, mime)
	<-decoders
	if err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), TempPrefix+"*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, err = f.Write(jpeg)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	// 原件先删、封面后删。与 Remove 互斥复核，防止抽帧期间原件被回收后留下孤儿。
	publishMu.Lock()
	defer publishMu.Unlock()
	if _, err := os.Stat(path); err != nil {
		return err
	}
	return os.Rename(f.Name(), path+Suffix)
}

// Remove 在原件被回收之后清理对应封面。
func Remove(path string) {
	publishMu.Lock()
	defer publishMu.Unlock()
	if err := os.Remove(path + Suffix); err != nil && !errors.Is(err, os.ErrNotExist) {
		slog.Warn("删除视频封面失败", "err", err)
	}
}
