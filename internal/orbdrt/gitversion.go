package orbdrt

import (
	"context"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"hash"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"syscall"

	"github.com/Lynricsy/Oryn/internal/apigen"
)

const (
	maxGitBlobBytes = 512 << 20
	// 限制冷缓存轮询的总读取量；命中的文件不占预算，后续轮询可继续补齐。
	gitBlobReadBudget = 1 << 30
)

type gitBlobEntry struct {
	info os.FileInfo
	oid  string
}

// 每个 Runtime 共享，键用实际仓库下的绝对路径，避免主仓库与挂载串用。
type gitBlobCache struct {
	mu      sync.Mutex
	entries map[string]gitBlobEntry
}

// 一次请求共用根目录、读取预算和流式缓冲区。零散的文件读取失败不影响 git 结果。
type gitBlobScan struct {
	root      *os.Root
	cache     *gitBlobCache
	remaining int64
	sha256    bool
	buf       []byte
}

func (r *Runtime) worktreeVersions(ctx context.Context, top string, rng gitRange, files []apigen.GitFileChange) {
	root, err := os.OpenRoot(top)
	if err != nil {
		return
	}
	defer root.Close()
	scan := gitBlobScan{root: root, cache: &r.gitBlobs, remaining: gitBlobReadBudget, sha256: len(rng.from) == 64}
	for i := range files {
		if ctx.Err() != nil {
			return
		}
		f := &files[i]
		if f.Status == apigen.GitFileChangeStatusDeleted {
			continue
		}
		if fi, err := root.Lstat(f.Path); err == nil {
			f.ContentVersion = scan.version(ctx, f.Path, fi)
		}
	}
}

func sameGitBlob(a, b os.FileInfo) bool {
	return os.SameFile(a, b) && a.Size() == b.Size() && a.ModTime().Equal(b.ModTime()) && sameGitChangeTime(a, b)
}

func (s *gitBlobScan) version(ctx context.Context, path string, before os.FileInfo) *string {
	if !before.Mode().IsRegular() || before.Size() > maxGitBlobBytes {
		return nil
	}
	var key string
	c := s.cache
	if gitBlobCacheEnabled {
		key = filepath.Join(s.root.Name(), path)
		c.mu.Lock()
		entry, ok := c.entries[key]
		c.mu.Unlock()
		if ok && (len(entry.oid) == 64) == s.sha256 && sameGitBlob(before, entry.info) {
			return &entry.oid
		}
	}
	if before.Size() > s.remaining {
		return nil
	}
	// 不跟随仓库外的链接；文件被换成管道也不能卡住请求。
	f, err := s.root.OpenFile(path, os.O_RDONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return nil
	}
	defer f.Close()
	if fi, err := f.Stat(); err != nil || !sameGitBlob(before, fi) {
		return nil
	}
	s.remaining -= before.Size()
	var h hash.Hash
	if s.sha256 {
		h = sha256.New()
	} else {
		h = sha1.New() // Git 对象格式，不用于认证。
	}
	fmt.Fprintf(h, "blob %d\x00", before.Size())
	if s.buf == nil {
		s.buf = make([]byte, 32<<10)
	}
	for left := before.Size(); left > 0; {
		if ctx.Err() != nil {
			return nil
		}
		chunk := s.buf[:min(left, int64(len(s.buf)))]
		if _, err := io.ReadFull(f, chunk); err != nil {
			return nil
		}
		h.Write(chunk)
		left -= int64(len(chunk))
	}
	if after, err := s.root.Lstat(path); err != nil || !sameGitBlob(before, after) {
		return nil
	}
	oid := hex.EncodeToString(h.Sum(nil))
	if !gitBlobCacheEnabled {
		return &oid
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.entries == nil {
		c.entries = make(map[string]gitBlobEntry)
	}
	if len(c.entries) >= maxGitFiles*maxStatusRuns {
		for k := range c.entries {
			delete(c.entries, k)
			break
		}
	}
	c.entries[key] = gitBlobEntry{before, oid}
	return &oid
}

func (r *Runtime) diffVersion(ctx context.Context, top string, rng gitRange, path string, before os.FileInfo) *string {
	if !rng.worktree {
		return r.commitBlob(ctx, top, rng.to, path)
	}
	if before == nil {
		return nil
	}
	root, err := os.OpenRoot(top)
	if err != nil {
		return nil
	}
	defer root.Close()
	// 生成 patch 期间文件被重写时，不能把新的版本贴到旧的 patch 上。
	after, err := root.Lstat(path)
	if err != nil || !sameGitBlob(before, after) {
		return nil
	}
	scan := gitBlobScan{root: root, cache: &r.gitBlobs, remaining: maxGitBlobBytes, sha256: len(rng.from) == 64}
	return scan.version(ctx, path, after)
}

// 单文件 commit diff 可能仅重命名，patch 中不一定有 index 行。只取目标树的精确路径。
func (r *Runtime) commitBlob(ctx context.Context, top, commit, path string) *string {
	out, truncated, err := r.gitOK(ctx, top, nil, 64<<10, "ls-tree", "-z", commit, "--", literal(path))
	if err != nil || truncated {
		return nil
	}
	header, name, _ := strings.Cut(string(out), "\t")
	fields := strings.Fields(header)
	if len(fields) != 3 || fields[1] != "blob" || name != path+"\x00" {
		return nil
	}
	return &fields[2]
}
