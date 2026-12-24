//go:build linux

package fsarchive

import (
	"bytes"
	"errors"
	"fmt"
	"os"

	"golang.org/x/sys/unix"
)

// roomEvery 是导入时每写这么多字节复查一次可用空间。
const roomEvery = 1 << 20

// CheckRoom 确认 dir 所在的文件系统放得下 need，且之后的可用空间（非特权用户）仍不低于 reserve；放不下时返回带 Full 的 *Failure。
// 看的是实际的文件系统：容器里就是宿主机存放容器的那块盘，与谁共用、别的程序占了多少都已算在内。
func CheckRoom(dir string, need Need, reserve int64) error {
	var st unix.Statfs_t
	if err := unix.Statfs(dir, &st); err != nil {
		return fmt.Errorf("statfs %s: %w", dir, err)
	}
	if st.Files > 0 && int64(st.Ffree) < need.Entries { // Files 为 0：不限 inode 数（btrfs）
		return &Failure{
			Message: fmt.Sprintf("not enough free inodes on the disk of this environment: %d files and directories to create, %d inodes free", need.Entries, st.Ffree),
			Full:    FullInodes,
		}
	}
	if free := int64(st.Bavail) * st.Bsize; free-need.Bytes < reserve {
		return &Failure{
			Message: fmt.Sprintf("not enough free space on the disk of this environment: %d bytes to write, %d free, %d kept free", need.Bytes, free, reserve),
			Full:    FullSpace,
		}
	}
	return nil
}

// explainFull 给写盘报出的「没有空间」补上是哪一种：空间与 inode 用尽是同一个错误号。
func explainFull(dir string, err error) error {
	if !errors.Is(err, unix.ENOSPC) && !errors.Is(err, unix.EDQUOT) {
		return err
	}
	var st unix.Statfs_t
	if unix.Statfs(dir, &st) == nil && st.Files > 0 && st.Ffree < 16 {
		return &Failure{Message: fmt.Sprintf("the disk of this environment ran out of inodes: %v", err), Full: FullInodes}
	}
	return &Failure{Message: fmt.Sprintf("the disk of this environment ran out of space: %v", err), Full: FullSpace}
}

// grow 登记将要写出的 n 字节，每满 roomEvery 复查一次。
func (m *importer) grow(n int64) error {
	if m.unchecked += n; m.unchecked < roomEvery {
		return nil
	}
	m.unchecked = 0
	return CheckRoom(m.req.Home, Need{}, m.req.Reserve)
}

const blockSize = 4096

var zeroBlock [blockSize]byte

// holeWriter 顺序写一个新文件，整块为零的地方留成空洞：来源里的稀疏文件恢复后仍然稀疏，不会比原来占得更多。写完要 Truncate 到
// 全长（末尾可能是空洞）。
type holeWriter struct {
	m   *importer
	f   *os.File
	off int64
}

func (w *holeWriter) Write(p []byte) (int, error) {
	done := 0
	for done < len(p) {
		// [done, end) 是连续的同类块：全零或非零
		end, zero := done, false
		for end < len(p) {
			n := min(len(p)-end, int(blockSize-(w.off+int64(end-done))%blockSize))
			z := bytes.Equal(p[end:end+n], zeroBlock[:n])
			if end > done && z != zero {
				break
			}
			zero, end = z, end+n
		}
		if !zero {
			if err := w.m.grow(int64(end - done)); err != nil {
				return done, err
			}
			if _, err := w.f.WriteAt(p[done:end], w.off); err != nil {
				return done, err
			}
		}
		w.off += int64(end - done)
		done = end
	}
	return done, nil
}
