//go:build linux

package main

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"golang.org/x/sys/unix"
)

// 不用可复用的普通 mount ID。内核不给唯一挂载编号时拒绝预验。
type identity struct {
	Boot                        string
	Mount, Device, Inode, Links uint64
	Size, MtimeNS, CtimeNS      int64
}

type evidence struct {
	Path, SHA256 string
	Identity     identity
}

type reference struct{ Path, Record, Digest string }
type disks struct {
	Live, Saved, New     reference
	OldSHA256, NewSHA256 string
}

func identify(f *os.File) (identity, error) {
	boot, err := os.ReadFile("/proc/sys/kernel/random/boot_id")
	if err != nil {
		return identity{}, err
	}
	var s unix.Stat_t
	if err := unix.Fstat(int(f.Fd()), &s); err != nil {
		return identity{}, err
	}
	var x unix.Statx_t
	if err := unix.Statx(int(f.Fd()), "", unix.AT_EMPTY_PATH, unix.STATX_MNT_ID_UNIQUE, &x); err != nil {
		return identity{}, err
	}
	if x.Mask&unix.STATX_MNT_ID_UNIQUE == 0 || x.Mnt_id == 0 || s.Mode&unix.S_IFMT != unix.S_IFREG || s.Size <= 0 {
		return identity{}, errors.New("要求非空普通文件及支持 STATX_MNT_ID_UNIQUE 的内核")
	}
	return identity{strings.TrimSpace(string(boot)), x.Mnt_id, uint64(s.Dev), s.Ino, uint64(s.Nlink), s.Size, s.Mtim.Nano(), s.Ctim.Nano()}, nil
}

func openDisk(path string) (*os.File, error) {
	if err := canonical(path); err != nil {
		return nil, err
	}
	fd, err := unix.Open(path, unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, err
	}
	return os.NewFile(uintptr(fd), path), nil
}

func (e evidence) check() error {
	f, err := openDisk(e.Path)
	if err != nil {
		return err
	}
	defer f.Close()
	id, err := identify(f)
	if err != nil {
		return err
	}
	if id != e.Identity {
		return fmt.Errorf("盘身份已变，需要重新完整预验：%s", e.Path)
	}
	return nil
}

func measure(path string, read func(io.Writer, *os.File) (int64, error)) (evidence, error) {
	f, err := openDisk(path)
	if err != nil {
		return evidence{}, err
	}
	defer f.Close()
	before, err := identify(f)
	if err != nil {
		return evidence{}, err
	}
	h := sha256.New()
	n, err := read(h, f)
	if err != nil {
		return evidence{}, err
	}
	after, err := identify(f)
	if err != nil {
		return evidence{}, err
	}
	if n != before.Size || before != after {
		return evidence{}, errors.New("完整读取期间盘发生变化")
	}
	// 描述符未变也可能路径已被替换。
	e := evidence{path, fmt.Sprintf("%x", h.Sum(nil)), before}
	return e, e.check()
}

func readDisk(path, record string) error {
	e, err := measure(path, func(w io.Writer, f *os.File) (int64, error) {
		start := time.Now()
		buf := make([]byte, 1<<20)
		var count int64
		for {
			n, err := f.Read(buf)
			if n > 0 {
				if _, e := w.Write(buf[:n]); e != nil {
					return count, e
				}
				count += int64(n)
				time.Sleep(time.Duration(float64(count)/(30<<20)*float64(time.Second)) - time.Since(start))
			}
			if err == io.EOF {
				return count, nil
			}
			if err != nil {
				return count, err
			}
		}
	})
	if err != nil {
		return err
	}
	if err := publish(record, e); err != nil {
		return err
	}
	data, err := os.ReadFile(record)
	if err != nil {
		return err
	}
	fmt.Println(digest(data), record, e.SHA256)
	return nil
}

// 启动时只检查身份，不自动重读大盘。清单摘要来自独立保管的准入记录。
func checkDisks(path, want string) error {
	var list disks
	if err := verified(path, want, &list); err != nil {
		return err
	}
	seen := map[[2]uint64]bool{}
	for i, ref := range []reference{list.Live, list.Saved, list.New} {
		var e evidence
		if err := verified(ref.Record, ref.Digest, &e); err != nil {
			return err
		}
		key := [2]uint64{e.Identity.Device, e.Identity.Inode}
		if e.Path != ref.Path || seen[key] || len(e.SHA256) != 64 {
			return errors.New("三份盘必须分别预验且与路径一致")
		}
		seen[key] = true
		if err := e.check(); err != nil {
			return err
		}
		expected := list.OldSHA256
		if i == 2 {
			expected = list.NewSHA256
		}
		if e.SHA256 != expected {
			return fmt.Errorf("预验结果与独立保存的构建摘要不一致：%s", e.Path)
		}
	}
	return nil
}
