//go:build linux

package fsarchive

import (
	"compress/gzip"
	"encoding/gob"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"

	"golang.org/x/sys/unix"
)

// 镜像基线：镜像构建的最后一步记下根文件系统里每个条目的类型、权限、属主、大小、修改时间（秒：镜像层只保证到秒）与链接目标。
// 之后一个系统文件与它的基线相同，就是镜像自带的，重建 orb 会原样再有；不同或不在基线里的都是用户的内容。

// baseEntry 是一个条目的基线。
type baseEntry struct {
	Mode, UID, GID uint32
	Size, Mtime    int64
	Target         string
}

func baseOf(st *unix.Stat_t, target string) baseEntry {
	b := baseEntry{Mode: st.Mode, UID: st.Uid, GID: st.Gid, Target: target}
	if st.Mode&unix.S_IFMT != unix.S_IFDIR { // 目录的大小与时间随内容变，不算改动
		b.Size, b.Mtime = st.Size, st.Mtim.Sec
	}
	return b
}

// WriteBaseline 把根目录 root 的基线写到 out（在镜像构建的最后一步以 root 运行）。
func WriteBaseline(root, out string) error {
	mounts, err := mountPoints(root)
	if err != nil {
		return err
	}
	m := map[string]baseEntry{}
	rootPrefix := filepath.Clean(root)
	err = filepath.WalkDir(rootPrefix, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if p == rootPrefix {
			return nil
		}
		rel, err := filepath.Rel(rootPrefix, p)
		if err != nil {
			return err
		}
		if mounts[rel] || systemSkip[rel] || p == out {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		st, target, err := lstat(p)
		if err != nil {
			return err
		}
		m[rel] = baseOf(st, target)
		return nil
	})
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(out), 0o755); err != nil {
		return err
	}
	f, err := os.OpenFile(out, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	zw := gzip.NewWriter(f)
	return errors.Join(gob.NewEncoder(zw).Encode(m), zw.Close(), f.Close())
}

func readBaseline(path string) (map[string]baseEntry, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	zr, err := gzip.NewReader(f)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	var m map[string]baseEntry
	if err := gob.NewDecoder(zr).Decode(&m); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return m, nil
}

// lstat 返回条目的状态与符号链接目标。
func lstat(p string) (*unix.Stat_t, string, error) {
	var st unix.Stat_t
	if err := unix.Lstat(p, &st); err != nil {
		return nil, "", &fs.PathError{Op: "lstat", Path: p, Err: err}
	}
	if st.Mode&unix.S_IFMT != unix.S_IFLNK {
		return &st, "", nil
	}
	target, err := os.Readlink(p)
	return &st, target, err
}
