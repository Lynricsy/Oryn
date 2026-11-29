//go:build unix

package providerrt

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"syscall"

	"golang.org/x/sys/unix"
)

// allocatedFileBytes 返回文件在宿主机磁盘上实际占用的物理字节数（稀疏文件按已分配块统计，不虚报逻辑大小）。
func allocatedFileBytes(info os.FileInfo) int64 {
	if st, ok := info.Sys().(*syscall.Stat_t); ok && st.Blocks >= 0 {
		return st.Blocks * 512
	}
	return info.Size()
}

// treeWalkBatch 是每次从目录读取的条目数：一层目录同时在内存里的名字不超过这么多。
const treeWalkBatch = 256

// treeWalkMaxDepth 限制下探的目录层数（每层占一个 fd）。更深的子树不再进入，只计到这一层的目录本身，
// 并把结果标为 truncated：orb 内用户可以造出任意深的目录，不能让它耗尽 provider 的 fd。
const treeWalkMaxDepth = 512

// physicalTreeBytes 遍历 root（不跟随符号链接）累加每个条目的已分配字节数（st_blocks*512，含 root 自身）。
// root 不存在时返回 fs.ErrNotExist；遍历中途消失或被替换的条目忽略；ctx 取消时在当前条目之后立即返回。
// truncated 表示有子树因超过 treeWalkMaxDepth 未计入。
func physicalTreeBytes(ctx context.Context, root string) (n int64, truncated bool, err error) {
	w := treeWalker{ctx: ctx, batch: treeWalkBatch, maxDepth: treeWalkMaxDepth}
	if err := w.walk(root); err != nil {
		return 0, false, err
	}
	return w.total, w.truncated, nil
}

// treeWalker 以 openat/fstatat 逐层遍历：每层只保持一个目录 fd 和不超过 batch 个名字，
// 内存与 fd 数只随目录深度增长（且有 maxDepth 上限），与单个目录宽度和文件总数无关，也不受路径长度限制；
// 完整路径只在出错时拼出。多链接文件（nlink>1）每遇到一条链接计 blocks/nlink：链接都在树内时总和
// 等于其物理占用，无需按 inode 记账，内存恒定。
type treeWalker struct {
	ctx       context.Context
	batch     int
	maxDepth  int
	total     int64
	truncated bool
	// names 是已从目录读出的条目数（测试据此确认取消时没有整目录读入）。
	names int
	root  string
	// stack 是当前目录相对 root 的各级名字，只用于错误信息。
	stack []string
}

func (w *treeWalker) walk(root string) error {
	w.root = root
	fd, err := unix.Open(root, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_CLOEXEC, 0)
	if err != nil {
		return &os.PathError{Op: "open", Path: root, Err: err}
	}
	var st unix.Stat_t
	if err := unix.Fstat(fd, &st); err != nil {
		_ = unix.Close(fd)
		return &os.PathError{Op: "fstat", Path: root, Err: err}
	}
	w.total += st.Blocks * 512
	return w.dir(fd)
}

// path 拼出当前目录（再加 name）的完整路径，仅用于错误信息。
func (w *treeWalker) path(name string) string {
	return filepath.Join(append(append([]string{w.root}, w.stack...), name)...)
}

// dir 遍历 fd 指向的目录并负责关闭它。
func (w *treeWalker) dir(fd int) error {
	f := os.NewFile(uintptr(fd), "")
	defer f.Close()
	for {
		if err := w.ctx.Err(); err != nil {
			return err
		}
		names, rerr := f.Readdirnames(w.batch)
		w.names += len(names)
		for _, name := range names {
			if err := w.ctx.Err(); err != nil {
				return err
			}
			if err := w.entry(fd, name); err != nil {
				return err
			}
		}
		if rerr == io.EOF {
			return nil
		}
		if rerr != nil {
			return &os.PathError{Op: "readdir", Path: w.path(""), Err: rerr}
		}
	}
}

func (w *treeWalker) entry(dirfd int, name string) error {
	var st unix.Stat_t
	if err := unix.Fstatat(dirfd, name, &st, unix.AT_SYMLINK_NOFOLLOW); err != nil {
		if errors.Is(err, unix.ENOENT) {
			return nil
		}
		return &os.PathError{Op: "fstatat", Path: w.path(name), Err: err}
	}
	blocks := st.Blocks * 512
	if st.Mode&unix.S_IFMT != unix.S_IFDIR {
		if st.Nlink > 1 {
			blocks /= int64(st.Nlink)
		}
		w.total += blocks
		return nil
	}
	w.total += blocks
	if len(w.stack) >= w.maxDepth {
		w.truncated = true
		return nil
	}
	cfd, err := unix.Openat(dirfd, name, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if err != nil {
		// 统计与打开之间被删除或换成了别的类型
		if errors.Is(err, unix.ENOENT) || errors.Is(err, unix.ENOTDIR) || errors.Is(err, unix.ELOOP) {
			return nil
		}
		return &os.PathError{Op: "openat", Path: w.path(name), Err: err}
	}
	w.stack = append(w.stack, name)
	err = w.dir(cfd)
	w.stack = w.stack[:len(w.stack)-1]
	return err
}
