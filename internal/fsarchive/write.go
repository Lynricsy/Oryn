//go:build linux

package fsarchive

import (
	"archive/tar"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"hash"
	"io"
	"os"
	"strconv"
	"strings"
	"time"

	"golang.org/x/sys/unix"

	"github.com/Lynricsy/Oryn/internal/apigen"
)

// manifestName 是 tar 的最后一个条目：apigen.WorkspaceArchiveManifest（version 2）。
const manifestName = "manifest.json"

// 条目的附加信息（PAX 记录）。
const (
	paxBase   = "ORYN.base"   // 系统文件在来源镜像里的基线
	paxFrom   = "ORYN.from"   // 内容在归档里另一个文件（npm 缓存的包）之中：那个文件的条目名
	paxMember = "ORYN.member" // 以及它在包里的路径
	paxSize   = "ORYN.size"
	paxSum    = "ORYN.sha256"
)

// record 是清单里的一项；来源打包时与目标落盘后各算一遍，摘要相同才算完整。
type record struct {
	name           string
	kind           byte // tar 的 Typeflag
	mode, uid, gid int64
	size, mtime    int64
	ref            string // 符号链接 / 硬链接的目标；普通文件为内容 sha256
}

func (r record) digest(h hash.Hash) {
	fmt.Fprintf(h, "%s\x00%c\x00%o\x00%d\x00%d\x00%d\x00%d\x00%s\x00", r.name, r.kind, r.mode, r.uid, r.gid, r.size, r.mtime, r.ref)
}

// write 把扫描到的条目写成 tar。任何一个文件读不了、或与扫描时不同都中止：半份归档不会带上 manifest。
func (s *scan) write(ctx context.Context, w io.Writer) error {
	tw := tar.NewWriter(w)
	man := apigen.WorkspaceArchiveManifest{
		Version: Version, Home: &s.req.Home, Threads: []apigen.ThreadID{}, Linked: s.req.Linked, Skipped: s.skipped,
		Issues: []apigen.WorkspaceArchiveIssue{}, // 有任何问题就到不了这里
	}
	for _, id := range s.req.Threads {
		man.Threads = append(man.Threads, apigen.ThreadID(id))
	}
	var files, size int64
	h := sha256.New()
	npm := newNpmTrees(s)
	buf := make([]byte, 1<<20)
	for _, e := range s.entries {
		if err := ctx.Err(); err != nil {
			return err
		}
		npm.enter(e)
		rec, err := s.writeEntry(tw, e, npm, buf)
		if err != nil {
			return err
		}
		rec.digest(h)
		if rec.kind == tar.TypeReg {
			files++
			size += rec.size
		}
	}
	sum := hex.EncodeToString(h.Sum(nil))
	man.Digest, man.Files, man.Bytes = &sum, &files, &size
	man.Entries, man.Allocated = new(int64(len(s.entries))), &s.allocated
	b, err := json.Marshal(man)
	if err != nil {
		return err
	}
	if err := tw.WriteHeader(&tar.Header{Typeflag: tar.TypeReg, Name: manifestName, Mode: 0o644, Size: int64(len(b))}); err != nil {
		return err
	}
	if _, err := tw.Write(b); err != nil {
		return err
	}
	return tw.Close()
}

func (s *scan) writeEntry(tw *tar.Writer, e entry, npm *npmTrees, buf []byte) (record, error) {
	rec := record{name: e.name, mode: int64(e.st.Mode & 0o7777), uid: int64(e.st.UID), gid: int64(e.st.GID), mtime: e.mtime}
	hdr := &tar.Header{
		Name: e.name, Mode: rec.mode, Uid: int(e.st.UID), Gid: int(e.st.GID),
		ModTime: time.Unix(0, e.mtime), Format: tar.FormatPAX,
	}
	if e.base != nil {
		b, err := json.Marshal(e.base)
		if err != nil {
			return rec, err
		}
		hdr.PAXRecords = map[string]string{paxBase: string(b)}
	}
	switch kind := e.st.kind(); {
	case kind == unix.S_IFDIR:
		rec.kind = tar.TypeDir
		hdr.Name += "/"
	case kind == unix.S_IFIFO:
		rec.kind = tar.TypeFifo
	case kind == unix.S_IFLNK:
		rec.kind, rec.ref = tar.TypeSymlink, e.target
		hdr.Linkname = e.target
	case e.link != "":
		rec.kind, rec.ref = tar.TypeLink, e.link
		hdr.Linkname = e.link
	default:
		return s.writeFile(tw, hdr, rec, e, npm, buf)
	}
	hdr.Typeflag = rec.kind
	return rec, tw.WriteHeader(hdr)
}

// writeFile 写一个普通文件：打开后与读完各核对一次状态，和扫描时不同就中止。
func (s *scan) writeFile(tw *tar.Writer, hdr *tar.Header, rec record, e entry, npm *npmTrees, buf []byte) (record, error) {
	changed := &IssueError{Issue{Path: e.path, Reason: ReasonChanged}}
	unreadable := func(err error) error {
		if errors.Is(err, os.ErrNotExist) {
			return changed
		}
		return &IssueError{Issue{Path: e.path, Reason: ReasonUnreadable}}
	}
	f, err := os.OpenFile(e.path, os.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if err != nil {
		return rec, unreadable(err)
	}
	defer f.Close()
	same := func() bool {
		var st unix.Stat_t
		return unix.Fstat(int(f.Fd()), &st) == nil && stampOf(&st) == e.st
	}
	if !same() {
		return rec, changed
	}
	s.allocated += allocated(f, e.st.Size)
	rec.kind, rec.size = tar.TypeReg, e.st.Size
	hdr.Typeflag = tar.TypeReg

	if tarball, member := npm.find(e.path); tarball != "" && rec.size <= maxNpmFile {
		body := make([]byte, rec.size)
		if _, err := io.ReadFull(f, body); err != nil {
			return rec, unreadable(err)
		}
		if !same() {
			return rec, changed
		}
		sum := sha256.Sum256(body)
		rec.ref = hex.EncodeToString(sum[:])
		if npm.has(tarball, member, sum) {
			if hdr.PAXRecords == nil {
				hdr.PAXRecords = map[string]string{}
			}
			hdr.PAXRecords[paxFrom] = tarball
			hdr.PAXRecords[paxMember] = member
			hdr.PAXRecords[paxSize] = strconv.FormatInt(rec.size, 10)
			hdr.PAXRecords[paxSum] = rec.ref
			return rec, tw.WriteHeader(hdr)
		}
		hdr.Size = rec.size
		if err := tw.WriteHeader(hdr); err != nil {
			return rec, err
		}
		_, err := io.Copy(tw, bytes.NewReader(body))
		return rec, err
	}

	hdr.Size = rec.size
	if err := tw.WriteHeader(hdr); err != nil {
		return rec, err
	}
	h := sha256.New()
	src := &readErr{r: io.LimitReader(f, rec.size)}
	n, err := io.CopyBuffer(struct{ io.Writer }{io.MultiWriter(tw, h)}, src, buf)
	switch {
	case src.err != nil:
		return rec, unreadable(src.err)
	case err != nil:
		return rec, err
	case n != rec.size || !same():
		return rec, changed
	}
	rec.ref = hex.EncodeToString(h.Sum(nil))
	return rec, nil
}

// allocated 是恢复 f 要占的字节数：按块取整的大小，稀疏文件则是它实际占用的。
func allocated(f *os.File, size int64) int64 {
	full := (size + blockSize - 1) / blockSize * blockSize
	var st unix.Stat_t
	if unix.Fstat(int(f.Fd()), &st) == nil && st.Blocks*512 < size && size > 64<<10 { // 小文件可能存在 inode 里，不算稀疏
		return st.Blocks * 512
	}
	return full
}

// readErr 记下读端的错误，与写端的错误分开。
type readErr struct {
	r   io.Reader
	err error
}

func (r *readErr) Read(p []byte) (int, error) {
	n, err := r.r.Read(p)
	if err != nil && err != io.EOF {
		r.err = err
	}
	return n, err
}

// splitName 拆出条目所在的树与树内相对路径（树的根为空串）。
func splitName(name string) (tree, rel string) {
	tree, rel, _ = strings.Cut(name, "/")
	return tree, rel
}
