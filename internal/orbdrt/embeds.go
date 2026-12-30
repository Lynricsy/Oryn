package orbdrt

// M51 快照（docs/plan-m51.md 契约 2）：tailer 复制助手消息与录屏结果时，把正文里 `![…](本地媒体路径)` 指向的文件、录好的录像按内容哈希存进
// omp 数据目录的 blobs/<sha256>（blobFetch 从这里发），并在 entries.append 里以 embeds 上报。控制面以第一次上报为准，
// 之后文件被改写、删除或 orb 被释放，转录里的图片、视频、音频仍按当时的样子显示，分享页也能取到。
// 快照是尽力而为：解析不了、不是普通文件、超限、越界、读写失败的目标只记 debug 日志并跳过，绝不阻塞行的复制。

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"syscall"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/embedref"
)

// embedCacheMax 是 tailer 内 (路径, 大小, 修改时间) → sha 缓存的条目上限；满了整体清空（只是少一次复制的优化）。
const embedCacheMax = 1024

// embedKey 标识一个文件版本：同一路径的内容被改写后大小或修改时间（纳秒）通常会变，inode 变化覆盖整体替换。
type embedKey struct {
	path  string
	size  int64
	mtime int64
	ino   uint64
}

// lineTargets 是本批第 line 行（助手消息或录屏结果）里要做快照的目标（未按媒体过滤）。
type lineTargets struct {
	line    int
	targets []string
}

var (
	errEmbedNotLocal  = errors.New("not a local path")
	errEmbedOutside   = errors.New("outside the thread working directory")
	errEmbedNotFile   = errors.New("not a regular file")
	errEmbedTooLarge  = errors.New("exceeds the snapshot size limit")
	errEmbedNoWorkdir = errors.New("thread working directory unknown or not served")
)

// collectEmbeds 是 readBatch 的逐行回调：只做纯解析（不碰文件系统），把要做快照的目标记到 cands。
func collectEmbeds(cands *[]lineTargets) func(int, []byte) {
	return func(i int, raw []byte) {
		if ts := append(embedref.SnapshotTargets(raw), embedref.AskTargets(raw)...); len(ts) > 0 {
			*cands = append(*cands, lineTargets{line: i, targets: ts})
		}
	}
}

// snapshots 为一批里的候选目标做快照，返回要随 entries.append 上报的 embeds。每行至多尝试 embedref.MaxPerLine 个
// 媒体目标（不论成败），使一行的 I/O 有界。相对路径以线程 agent 的工作目录为基准；runner 上只认工作目录之内的文件
// （与 fs/file 的 runner 规则一致：工作目录须仍在声明的目录或已登记的 worktree 之内，目标展开符号链接后须在它之下）。
// ctx 结束时停止并返回已完成的部分（随后的 entries.append 同样会因 ctx 失败）。
func (tl *tailer) snapshots(ctx context.Context, cands []lineTargets) []apigen.LinkCtlEntryEmbed {
	if len(cands) == 0 {
		return nil
	}
	r := tl.t.r
	cwd := tl.t.cwd()
	root := ""
	if r.runner != nil {
		real, ok := r.allowed(cwd) // cwd 为空（本进程还没启动过 agent）时同样不认
		if !ok {
			r.log.Debug("embed snapshots skipped", "thread", tl.t.id, "err", errEmbedNoWorkdir)
			return nil
		}
		root = real
	}
	var out []apigen.LinkCtlEntryEmbed
	for _, c := range cands {
		tried := 0
		for _, target := range c.targets {
			if tried >= embedref.MaxPerLine {
				break
			}
			mime, _, ok := embedref.MediaOf(target)
			if !ok || len(target) > embedref.MaxTargetBytes {
				continue
			}
			tried++
			if ctx.Err() != nil {
				return out
			}
			sha, name, size, err := tl.snapshot(ctx, target, mime, cwd, root)
			if err != nil {
				r.log.Debug("embed snapshot skipped", "thread", tl.t.id, "target", target, "err", err)
				continue
			}
			out = append(out, apigen.LinkCtlEntryEmbed{Line: c.line, Target: target, Sha256: sha, Size: size, Mime: mime, Name: &name})
		}
	}
	return out
}

// snapshot 把目标指的文件存成 blob，返回 sha256、实际读到的文件名与字节数；目标有几种可能的路径时取第一个能存的，都不行时返回第一个的错误。
// 只取扩展名与 mime 相符的路径：`图#1.png` 不存在时不能把旁边叫「图」的文件当图片存下。
func (tl *tailer) snapshot(ctx context.Context, target, mime, cwd, root string) (sha, name string, size int64, err error) {
	paths := embedref.Resolve(target, tl.t.r.home, cwd)
	if len(paths) == 0 {
		return "", "", 0, errEmbedNotLocal
	}
	for i, abs := range paths {
		if m, _, _ := embedref.MediaOfName(abs); m != mime {
			continue
		}
		s, n, e := tl.snapshotFile(ctx, abs, root)
		if e == nil {
			return s, filepath.Base(abs), n, nil
		}
		if i == 0 {
			err = e
		}
	}
	return "", "", 0, err
}

// snapshotFile 校验后把 abs 存成 blob。root 非空时（runner）目标须在它之下（不含 .git，
// 同 confined），且经 openConfined 打开：检查之后、打开之前把路径上的目录项换成指向范围外的符号链接时打不开。
func (tl *tailer) snapshotFile(ctx context.Context, abs, root string) (string, int64, error) {
	r := tl.t.r
	real, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return "", 0, err
	}
	if root != "" && !confined(real, root) {
		return "", 0, errEmbedOutside
	}
	// 先按路径检查类型与大小：FIFO、设备文件在打开时就可能阻塞。非阻塞打开后再按句柄复查，
	// 覆盖检查与打开之间被换成 FIFO 的情况（对普通文件无影响）。
	if err := checkEmbedFile(os.Stat(real)); err != nil {
		return "", 0, err
	}
	var f *os.File
	if root != "" {
		c, err := openConfined(root, abs, real)
		if err != nil {
			return "", 0, err
		}
		defer c.Close()
		f = c.f
	} else {
		if f, err = os.OpenFile(real, os.O_RDONLY|syscall.O_NONBLOCK, 0); err != nil {
			return "", 0, err
		}
		defer f.Close()
	}
	fi, err := f.Stat()
	if err := checkEmbedFile(fi, err); err != nil {
		return "", 0, err
	}
	key := embedKey{path: real, size: fi.Size(), mtime: fi.ModTime().UnixNano(), ino: fileID(real, fi)}
	dir, err := r.openBlobDir()
	if err != nil {
		return "", 0, err
	}
	defer dir.Close()
	if sha, ok := tl.embedSHA[key]; ok {
		if info, err := dir.Lstat(sha); err == nil && info.Mode().IsRegular() {
			return sha, fi.Size(), nil
		}
	}
	sha, n, err := storeEmbedBlob(ctx, dir, f)
	if err != nil {
		return "", 0, err
	}
	if tl.embedSHA == nil || len(tl.embedSHA) >= embedCacheMax {
		tl.embedSHA = make(map[embedKey]string)
	}
	tl.embedSHA[key] = sha
	return sha, n, nil
}

func checkEmbedFile(fi os.FileInfo, err error) error {
	switch {
	case err != nil:
		return err
	case !fi.Mode().IsRegular():
		return errEmbedNotFile
	case fi.Size() > embedref.MaxBytes:
		return errEmbedTooLarge
	}
	return nil
}

// storeEmbedBlob 把 src 边算 sha256 边写进 dir 下的临时文件，完成后改名为 dir/<sha256>；同名 blob 已存在时丢弃临时文件。
// 读入超过 embedref.MaxBytes（文件在检查之后被追加）时失败。每 copyChunk 字节检查一次 ctx。
func storeEmbedBlob(ctx context.Context, dir *os.Root, src io.Reader) (string, int64, error) {
	name := ".embed-" + rand.Text()
	tmp, err := dir.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return "", 0, err
	}
	defer dir.Remove(name)
	h := sha256.New()
	w := io.MultiWriter(tmp, h)
	lr := io.LimitReader(src, embedref.MaxBytes+1)
	var n int64
	for {
		if err := ctx.Err(); err != nil {
			tmp.Close()
			return "", 0, err
		}
		m, err := io.CopyN(w, lr, copyChunk)
		n += m
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			tmp.Close()
			return "", 0, err
		}
	}
	if n > embedref.MaxBytes {
		tmp.Close()
		return "", 0, errEmbedTooLarge
	}
	if err := tmp.Close(); err != nil {
		return "", 0, err
	}
	sha := hex.EncodeToString(h.Sum(nil))
	if fi, err := dir.Lstat(sha); err == nil {
		if fi.Mode().IsRegular() && fi.Size() == n {
			return sha, n, nil
		}
		return "", 0, fmt.Errorf("blob %s exists but is not the expected regular file", sha)
	}
	if err := dir.Rename(name, sha); err != nil {
		return "", 0, err
	}
	return sha, n, nil
}
