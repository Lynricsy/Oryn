package orbdrt

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

// 清单和解压目录都在旧版 agent 也写不到的地方。只对同一份 omp 复用原生库。
type coordNative struct {
	Binary, File, SHA256   string
	BinaryStat, ModuleStat coordFileStamp
}

type coordFileStamp struct {
	Dev, Ino           uint64
	Size, Mtime, Ctime int64
}

// 只在宿主独占写入的二进制和原生目录使用。内容变动后即使还原 mtime，ctime 也会变。
func nativeDigest(ctx context.Context, path string, stamp, previous coordFileStamp, digest string) (string, error) {
	if digest != "" && stamp != (coordFileStamp{}) && stamp == previous {
		return digest, nil
	}
	return fileSHA256Ctx(ctx, path)
}

func saveNativeManifest(path string, m coordNative) error {
	b, err := json.Marshal(m)
	if err != nil {
		return err
	}
	return writeFileAtomic(path, b, 0600)
}

func (r *Runtime) coordNatives() string { return filepath.Join(r.coordinatorDir(), "natives") }

// 旧版解压目录只回收已无人打开的原生库；不遍历符号链接，也不清理无关文件。
func (r *Runtime) retireCoordNatives() {
	legacy := filepath.Join(r.ompConfigRoot(), "natives")
	err := filepath.WalkDir(legacy, func(path string, entry fs.DirEntry, err error) error {
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if err != nil {
			return err
		}
		if entry.Type().IsRegular() && strings.HasPrefix(entry.Name(), "pi_natives.") && strings.HasSuffix(entry.Name(), ".node") {
			if err := coordFileIdle(path, true); err != nil {
				return err
			}
			return os.Remove(path)
		}
		return nil
	})
	if err != nil {
		r.log.Warn("旧原生模块保留到下次启动再清理", "err", err)
	}
}

func inspectNative(ctx context.Context, dir string, previous coordNative) (coordNative, error) {
	var m coordNative
	err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			return nil
		}
		fi, err := d.Info()
		if err != nil {
			return err
		}
		if !fi.Mode().IsRegular() || coordMultiLink(fi) || fi.Size() == 0 || !strings.HasSuffix(path, ".node") || m.File != "" {
			return fmt.Errorf("unexpected native file: %s", path)
		}
		m.File, err = filepath.Rel(dir, path)
		if err != nil {
			return err
		}
		m.ModuleStat = coordStamp(fi)
		m.SHA256, err = nativeDigest(ctx, path, m.ModuleStat, previous.ModuleStat, previous.SHA256)
		return err
	})
	if err == nil && m.File == "" {
		err = errors.New("omp did not extract a native module")
	}
	return m, err
}

// 在协调宿主第一次 setup/resume 期间准备，所有并发冷启动共享结果。
func (r *Runtime) prepareCoordNatives(ctx context.Context) error {
	base, dir := r.coordinatorDir(), r.coordNatives()
	meta := filepath.Join(base, "natives.json")
	stage := filepath.Join(base, "native-stage")
	if err := os.RemoveAll(stage); err != nil {
		return err
	}
	fi, err := os.Stat(r.cfg.AgentBin)
	if err != nil {
		return err
	}
	var want coordNative
	if b, err := os.ReadFile(meta); err == nil && json.Unmarshal(b, &want) != nil {
		want = coordNative{}
	}
	stamp := coordStamp(fi)
	hash, err := nativeDigest(ctx, r.cfg.AgentBin, stamp, want.BinaryStat, want.Binary)
	if err != nil {
		return err
	}
	if want.Binary == hash {
		got, err := inspectNative(ctx, dir, want)
		got.Binary, got.BinaryStat = hash, stamp
		if err == nil && got.File == want.File && got.SHA256 == want.SHA256 {
			if got != want {
				return saveNativeManifest(meta, got)
			}
			return nil
		}
		r.log.Warn("协调宿主原生库校验失败，重新解压", "path", dir, "err", err)
	}
	if err := os.Mkdir(stage, 0700); err != nil {
		return err
	}
	defer os.RemoveAll(stage)
	fresh := filepath.Join(stage, "natives")
	if err := os.WriteFile(filepath.Join(stage, "input"), []byte("oryn\n"), 0600); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	cmd := r.bins.command(ctx, r.cfg.AgentBin, "grep", "oryn", "input")
	cmd.Dir = stage
	cmd.Env = []string{"HOME=" + stage, "TMPDIR=" + stage, "PI_NATIVES_DIR=" + fresh, "PATH=/usr/bin:/bin"}
	if out, err := cmd.CombinedOutput(); err != nil {
		if strings.Contains(string(out), "ENOSPC") || strings.Contains(string(out), "No space left on device") {
			return fmt.Errorf("omp grep: %w", syscall.ENOSPC)
		}
		return fmt.Errorf("omp grep: %w: %.1024s", err, out)
	}
	got, err := inspectNative(ctx, fresh, coordNative{})
	if err != nil {
		return err
	}
	got.Binary, got.BinaryStat = hash, stamp
	// 更新不覆盖原 inode，允许备份进程继续读取旧模块。
	err = filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
		if errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		if err != nil || d.IsDir() {
			return err
		}
		return coordFileIdle(path, false)
	})
	if err != nil {
		return err
	}
	// 旧模块从不原地改写。发布中断时下次从可信二进制再准备一次。
	if err := os.RemoveAll(dir); err != nil {
		return err
	}
	if err := os.Rename(fresh, dir); err != nil {
		return err
	}
	return saveNativeManifest(meta, got)
}
