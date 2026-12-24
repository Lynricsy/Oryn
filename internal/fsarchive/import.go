//go:build linux

package fsarchive

import (
	"archive/tar"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"hash"
	"io"
	"io/fs"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"golang.org/x/sys/unix"

	"github.com/Lynricsy/Oryn/internal/apigen"
)

// 导入就地写入目标 orb：目标是为这次恢复新建的，导入成功之前不跑服务、不接线程，失败由控制面整台删掉、归档保留。
// 写完之后把落盘的每一项读回来与归档逐项核对，全部一致才算成功。
//
// 验收（Request.Check）走同一条路，只是文件内容不落盘：来源打包时记下的摘要含每个文件的 sha256，流里重算一遍相同，就证明归档里的
// 内容完整；目录结构、文件名、链接、属主与权限能不能在目标镜像上还原，仍由真实落盘再读回来证明。

// tmpName 是写文件时的临时名（同目录、逐个使用）：写好再改名，正在运行的程序与库始终看到完整的旧文件或新文件。
const tmpName = ".oryn-import-tmp"

// placed 是已落到目标上的一项；path 为空表示没有放（目标上不归归档管的位置）。
type placed struct {
	record
	path string
}

type importer struct {
	req     Request
	root    bool
	exclude map[string]bool
	base    map[string]baseEntry // 目标镜像的基线
	items   []placed
	index   map[string]string // 条目名 → 落到的路径
	pending map[string][]int  // tarball 条目名 → 内容待从中解出的 items 下标
	members map[int]string
	res     ImportResult
	buf     []byte
	// unchecked 是上次复查可用空间之后写出的字节数
	unchecked int64
	// sums 只在验收时用：tarball 条目名 → 包内路径 → 内容的 sha256
	sums map[string]map[string]string
}

func importArchive(ctx context.Context, req Request, in io.Reader) (ImportResult, error) {
	res, err := importAll(ctx, req, in)
	return res, explainFull(req.Home, err)
}

func importAll(ctx context.Context, req Request, in io.Reader) (ImportResult, error) {
	m := &importer{
		req: req, root: os.Geteuid() == 0, exclude: map[string]bool{}, index: map[string]string{},
		pending: map[string][]int{}, members: map[int]string{}, buf: make([]byte, 1<<20), sums: map[string]map[string]string{},
	}
	for _, e := range req.Exclude {
		m.exclude[filepath.Clean(e)] = true
	}
	if req.System {
		base, err := readBaseline(req.Baseline)
		if err != nil {
			return m.res, err
		}
		m.base = base
	}
	man, err := m.extract(ctx, in)
	if err != nil {
		return m.res, err
	}
	if err := m.fromTarballs(ctx); err != nil {
		return m.res, err
	}
	if err := m.prune(ctx, man); err != nil {
		return m.res, err
	}
	if err := m.dirMeta(); err != nil {
		return m.res, err
	}
	if err := m.verify(ctx); err != nil {
		return m.res, err
	}
	if man.Home != nil && *man.Home != req.Home {
		if err := m.moveWorktrees(*man.Home); err != nil {
			return m.res, err
		}
	}
	m.res.Linked = man.Linked
	return m.res, nil
}

// extract 读完整个 tar 并写盘，核对摘要，返回 manifest。
func (m *importer) extract(ctx context.Context, in io.Reader) (*apigen.WorkspaceArchiveManifest, error) {
	tr := tar.NewReader(in)
	h := sha256.New()
	var man *apigen.WorkspaceArchiveManifest
	var entries int64
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("read archive: %w", err)
		}
		if man != nil {
			return nil, fmt.Errorf("entry %q after %s", hdr.Name, manifestName)
		}
		if hdr.Name == manifestName {
			man = &apigen.WorkspaceArchiveManifest{}
			if err := json.NewDecoder(tr).Decode(man); err != nil {
				return nil, fmt.Errorf("%s: %w", manifestName, err)
			}
			continue
		}
		rec, err := m.entry(hdr, tr)
		if err != nil {
			return nil, err
		}
		rec.digest(h)
		entries++
	}
	// 读到底：控制面在流的末尾核对整份归档的 sha256，不符时以错误代替结尾
	if _, err := io.Copy(io.Discard, in); err != nil {
		return nil, fmt.Errorf("read archive: %w", err)
	}
	switch {
	case man == nil:
		return nil, fmt.Errorf("the archive has no %s", manifestName)
	case man.Version != Version:
		return nil, fmt.Errorf("unsupported archive version %d", man.Version)
	case man.Entries != nil && *man.Entries != entries:
		return nil, fmt.Errorf("the archive has %d entries, its manifest lists %d", entries, *man.Entries)
	case man.Digest == nil || *man.Digest != hex.EncodeToString(h.Sum(nil)):
		return nil, errors.New("the archive does not match its digest")
	}
	return man, nil
}

// entry 落一个条目。
func (m *importer) entry(hdr *tar.Header, body io.Reader) (record, error) {
	name := strings.TrimSuffix(hdr.Name, "/")
	tree, rel := splitName(name)
	if (tree != homeDir && tree != systemDir) || rel != "" && !filepath.IsLocal(rel) || path.Clean(name) != name {
		return record{}, fmt.Errorf("entry %q is outside the archive layout", hdr.Name)
	}
	rec := record{
		name: name, kind: hdr.Typeflag, mode: hdr.Mode & 0o7777, uid: int64(hdr.Uid), gid: int64(hdr.Gid),
		size: hdr.Size, mtime: hdr.ModTime.UnixNano(),
	}
	dst, conflict, err := m.place(tree, rel, hdr)
	if err != nil {
		return rec, err
	}
	if conflict {
		if hdr.Typeflag == tar.TypeDir {
			rec.size = 0
			return rec, nil // 目标镜像自己有这个目录，或没有系统部分
		}
		dst = filepath.Join(m.req.Conflicts, rel)
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			return rec, err
		}
	}
	if hdr.Typeflag == tar.TypeReg {
		rec, err = m.file(rec, hdr, body, dst)
	} else {
		rec, err = m.special(rec, hdr, dst, tree == systemDir)
	}
	if err != nil || dst == "" {
		return rec, err
	}
	if conflict {
		if m.req.System && sameAs(m.systemPath(rel), rec) {
			return rec, os.Remove(dst) // 新镜像里已经是同样的内容
		}
		m.res.Conflicts++
	}
	m.index[name] = dst
	m.items = append(m.items, placed{rec, dst})
	return rec, nil
}

// special 落一个目录、链接或管道。
func (m *importer) special(rec record, hdr *tar.Header, dst string, system bool) (record, error) {
	rec.size = 0
	var err error
	switch hdr.Typeflag {
	case tar.TypeDir:
		if dst != "" {
			err = m.mkdir(dst, system)
		}
		return rec, err
	case tar.TypeSymlink, tar.TypeLink:
		rec.ref = hdr.Linkname
	case tar.TypeFifo:
	default:
		return rec, fmt.Errorf("entry %q: unsupported type %q", hdr.Name, hdr.Typeflag)
	}
	if dst == "" {
		return rec, nil
	}
	if err := os.RemoveAll(dst); err != nil {
		return rec, err
	}
	switch hdr.Typeflag {
	case tar.TypeSymlink:
		err = os.Symlink(hdr.Linkname, dst)
	case tar.TypeFifo:
		err = unix.Mkfifo(dst, 0o600)
	default:
		first := m.index[hdr.Linkname]
		if first == "" {
			return rec, fmt.Errorf("entry %q: hard link target %q was not restored", hdr.Name, hdr.Linkname)
		}
		return rec, os.Link(first, dst)
	}
	if err != nil {
		return rec, err
	}
	return rec, m.meta(dst, rec)
}

func (m *importer) systemPath(rel string) string { return filepath.Join(m.req.Root, rel) }

// place 定下条目的位置。$HOME 里的放回原处（不归归档管的除外）。系统文件只在目标镜像的这个位置与来源镜像相同（包括都没有）时
// 放回原处；镜像换过版本、自带的已经不同时 conflict 为真：硬放回去会把新镜像的文件换成旧的。
func (m *importer) place(tree, rel string, hdr *tar.Header) (dst string, conflict bool, err error) {
	if tree == homeDir {
		for r := rel; r != "" && r != "."; r = filepath.Dir(r) {
			if m.exclude[r] {
				return "", false, nil
			}
		}
		return filepath.Join(m.req.Home, rel), false, nil
	}
	if rel == "" {
		return "", false, nil // 根目录本身
	}
	if !m.req.System {
		return "", true, nil
	}
	var src *baseEntry
	if raw := hdr.PAXRecords[paxBase]; raw != "" {
		src = &baseEntry{}
		if err := json.Unmarshal([]byte(raw), src); err != nil {
			return "", false, fmt.Errorf("entry %q: %w", hdr.Name, err)
		}
	}
	dstBase, known := m.base[rel]
	if known != (src != nil) || known && *src != dstBase {
		return "", true, nil
	}
	return m.systemPath(rel), false, nil
}

// file 落一个普通文件；内容在归档里的 npm 包之中的先记下，由 fromTarballs 解出。
func (m *importer) file(rec record, hdr *tar.Header, body io.Reader, dst string) (record, error) {
	if from := hdr.PAXRecords[paxFrom]; from != "" {
		size, err := strconv.ParseInt(hdr.PAXRecords[paxSize], 10, 64)
		if err != nil {
			return rec, fmt.Errorf("entry %q: %w", rec.name, err)
		}
		rec.size, rec.ref = size, hdr.PAXRecords[paxSum]
		if dst != "" {
			i := len(m.items) // entry 接着把它记进 items
			m.pending[from] = append(m.pending[from], i)
			m.members[i] = hdr.PAXRecords[paxMember]
		}
		return rec, nil
	}
	h := sha256.New()
	if dst == "" {
		_, err := io.CopyBuffer(struct{ io.Writer }{h}, body, m.buf)
		rec.ref = hex.EncodeToString(h.Sum(nil))
		return rec, err
	}
	if err := m.write(dst, &rec, body, h); err != nil {
		return rec, err
	}
	if m.req.Check && strings.HasPrefix(rec.name, homeDir+"/"+npmCache+"/") {
		return rec, m.sumTarball(dst, rec)
	}
	return rec, nil
}

// keepsContent 报告验收时 r 的内容是否照样落盘：npm 的 tarball（随后要从中核对 node_modules，核对完即截空，见 sumTarball）与
// moveWorktrees 要改写的指针文件。
func (m *importer) keepsContent(r record) bool {
	return !m.req.Check || strings.HasPrefix(r.name, homeDir+"/"+npmCache+"/") || isWorktreePointer(r)
}

// sumTarball 算出刚落盘的 npm 包里每个文件的 sha256，再把它截成空洞文件。缓存里不是包的条目没有成员。
func (m *importer) sumTarball(dst string, r record) error {
	sums := map[string]string{}
	_ = eachMember(dst, func(name string, body []byte) error {
		sum := sha256.Sum256(body)
		sums[name] = hex.EncodeToString(sum[:])
		return nil
	})
	m.sums[r.name] = sums
	if err := errors.Join(os.Chmod(dst, 0o600), os.Truncate(dst, 0), os.Truncate(dst, r.size)); err != nil {
		return err
	}
	return m.meta(dst, r)
}

// write 写出内容（先写临时名、设好属性再改名），h 非空时算出 rec.ref。
func (m *importer) write(dst string, rec *record, body io.Reader, h hash.Hash) error {
	dir := filepath.Dir(dst)
	tmp := filepath.Join(dir, tmpName)
	f, err := os.OpenFile(tmp, os.O_CREATE|os.O_TRUNC|os.O_WRONLY|unix.O_NOFOLLOW, 0o600)
	if err != nil {
		return err
	}
	var w io.Writer = &holeWriter{m: m, f: f}
	if !m.keepsContent(*rec) {
		w = io.Discard
	}
	if h != nil {
		w = io.MultiWriter(w, h)
	}
	n, err := io.CopyBuffer(struct{ io.Writer }{w}, body, m.buf)
	if err == nil {
		err = f.Truncate(n)
	}
	if err == nil {
		err = m.grow(blockSize - n%blockSize) // 末尾不满的一块与 inode
	}
	if err = errors.Join(err, f.Close()); err != nil {
		_ = os.Remove(tmp)
		return fmt.Errorf("%s: %w", dst, err)
	}
	if h != nil {
		rec.ref = hex.EncodeToString(h.Sum(nil))
	}
	if n != rec.size {
		return fmt.Errorf("%s: %d bytes, want %d", dst, n, rec.size)
	}
	if err := m.meta(tmp, *rec); err != nil {
		return err
	}
	if fi, err := os.Lstat(dst); err == nil && fi.IsDir() {
		if err := os.RemoveAll(dst); err != nil {
			return err
		}
	}
	m.res.Files++
	m.res.Bytes += rec.size
	return os.Rename(tmp, dst)
}

// mkdir 建目录；已有的目录沿用。权限等全部写完再设（dirMeta），系统目录已存在时不改。
func (m *importer) mkdir(dst string, system bool) error {
	fi, err := os.Lstat(dst)
	if err == nil && fi.IsDir() {
		if !m.root && !system {
			return os.Chmod(dst, 0o700)
		}
		return nil
	}
	if err == nil {
		if err := os.Remove(dst); err != nil {
			return err
		}
	}
	return errors.Join(m.grow(blockSize), os.Mkdir(dst, 0o700))
}

// meta 设属主、权限与修改时间。
func (m *importer) meta(p string, r record) error {
	if m.root {
		if err := unix.Lchown(p, int(r.uid), int(r.gid)); err != nil {
			return &fs.PathError{Op: "chown", Path: p, Err: err}
		}
	}
	if r.kind != tar.TypeSymlink {
		if err := unix.Chmod(p, uint32(r.mode)); err != nil {
			return &fs.PathError{Op: "chmod", Path: p, Err: err}
		}
	}
	t := unix.NsecToTimespec(r.mtime)
	if err := unix.UtimesNanoAt(unix.AT_FDCWD, p, []unix.Timespec{t, t}, unix.AT_SYMLINK_NOFOLLOW); err != nil {
		return &fs.PathError{Op: "utimes", Path: p, Err: err}
	}
	return nil
}

// fromTarballs 从归档里的 npm 包解出 file 记下的内容。
func (m *importer) fromTarballs(ctx context.Context) error {
	for _, tarball := range slices.Sorted(maps.Keys(m.pending)) {
		if err := ctx.Err(); err != nil {
			return err
		}
		if m.req.Check {
			if err := m.checkMembers(tarball); err != nil {
				return err
			}
			continue
		}
		want := map[string][]int{}
		for _, i := range m.pending[tarball] {
			want[m.members[i]] = append(want[m.members[i]], i)
		}
		err := eachMember(m.index[tarball], func(name string, body []byte) error {
			for _, i := range want[name] {
				if err := m.write(m.items[i].path, &m.items[i].record, strings.NewReader(string(body)), nil); err != nil {
					return err
				}
			}
			delete(want, name)
			return nil
		})
		if err != nil {
			return fmt.Errorf("%s: %w", tarball, err)
		}
		if len(want) > 0 {
			return fmt.Errorf("%s: %d files are missing from the package", tarball, len(want))
		}
	}
	return nil
}

// checkMembers 核对记在 tarball 名下的文件确实在包里、内容相同，并放上空洞文件。
func (m *importer) checkMembers(tarball string) error {
	for _, i := range m.pending[tarball] {
		it := &m.items[i]
		if m.sums[tarball][m.members[i]] != it.ref {
			return fmt.Errorf("%s: %s is missing from the package or differs", tarball, m.members[i])
		}
		if err := m.write(it.path, &it.record, io.LimitReader(zeros{}, it.size), nil); err != nil {
			return err
		}
	}
	return nil
}

type zeros struct{}

func (zeros) Read(p []byte) (int, error) { return len(p), nil }

// prune 删掉目标 $HOME 里归档没有的东西（目标的 setup 刚克隆、装出来的，例如用户删掉的文件），让它与来源一致。不动：不归归档管的
// 路径、来源略去的缓存目录、目标镜像自带的文件，以及由 orbd 管的 ~/.oryn 与 ~/.omp。
func (m *importer) prune(ctx context.Context, man *apigen.WorkspaceArchiveManifest) error {
	keep := map[string]bool{".oryn": true, ".omp": true, goBuildCache: true}
	for r := range m.exclude {
		keep[r] = true
	}
	for _, r := range man.Skipped {
		keep[r] = true
	}
	above := map[string]bool{} // keep 里各路径的上级：不能整个删
	for r := range keep {
		for d := filepath.Dir(r); d != "."; d = filepath.Dir(d) {
			above[d] = true
		}
	}
	homeRel, err := filepath.Rel(m.req.Root, m.req.Home)
	if err != nil {
		return err
	}
	var walk func(rel string) error
	walk = func(rel string) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		des, err := os.ReadDir(filepath.Join(m.req.Home, rel))
		if err != nil {
			return err
		}
		for _, de := range des {
			r := filepath.Join(rel, de.Name())
			if keep[r] {
				continue
			}
			_, archived := m.index[homeDir+"/"+r]
			_, image := m.base[filepath.Join(homeRel, r)]
			switch {
			case archived || image || above[r]:
				if de.IsDir() {
					if err := walk(r); err != nil {
						return err
					}
				}
			default:
				if err := os.RemoveAll(filepath.Join(m.req.Home, r)); err != nil {
					return err
				}
			}
		}
		return nil
	}
	return walk("")
}

// dirMeta 由深到浅设目录的属主、权限与时间（条目按父先于子排列）。
func (m *importer) dirMeta() error {
	for _, it := range slices.Backward(m.items) {
		if it.kind == tar.TypeDir {
			if err := m.meta(it.path, it.record); err != nil {
				return err
			}
		}
	}
	return nil
}

// verify 把落盘的每一项读回来与归档核对。目录的修改时间不核对：orbd 还在 $HOME 下写自己的文件。
func (m *importer) verify(ctx context.Context) error {
	for _, it := range m.items {
		if err := ctx.Err(); err != nil {
			return err
		}
		st, target, err := lstat(it.path)
		if err != nil {
			return err
		}
		ok := true
		switch it.kind {
		case tar.TypeDir:
			ok = st.Mode&unix.S_IFMT == unix.S_IFDIR
		case tar.TypeSymlink:
			ok = target == it.ref && st.Mode&unix.S_IFMT == unix.S_IFLNK
		case tar.TypeFifo:
			ok = st.Mode&unix.S_IFMT == unix.S_IFIFO
		case tar.TypeLink:
			var first unix.Stat_t
			ok = unix.Lstat(m.index[it.ref], &first) == nil && first.Ino == st.Ino && first.Dev == st.Dev
		default:
			ok = st.Mode&unix.S_IFMT == unix.S_IFREG
			if m.req.Check {
				ok = ok && st.Size == it.size // 内容已在流里核对
			} else {
				ok = ok && sameContent(it.path, it.record)
			}
		}
		if it.kind != tar.TypeSymlink {
			ok = ok && int64(st.Mode&0o7777) == it.mode
		}
		if it.kind != tar.TypeDir {
			ok = ok && st.Mtim.Nano() == it.mtime
		}
		if m.root {
			ok = ok && int64(st.Uid) == it.uid && int64(st.Gid) == it.gid
		}
		if !ok {
			return fmt.Errorf("%s differs from the archive after the import", it.path)
		}
	}
	return nil
}

// sameAs 报告 p 与 r 的类型和内容（链接目标）相同。
func sameAs(p string, r record) bool {
	if r.kind == tar.TypeSymlink {
		target, err := os.Readlink(p)
		return err == nil && target == r.ref
	}
	return r.kind == tar.TypeReg && sameContent(p, r)
}

func sameContent(p string, r record) bool {
	f, err := os.OpenFile(p, os.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if err != nil {
		return false
	}
	defer f.Close()
	h := sha256.New()
	n, err := io.Copy(h, f)
	return err == nil && n == r.size && hex.EncodeToString(h.Sum(nil)) == r.ref
}

// isWorktreePointer 报告 r 是不是写着工作树或主仓库绝对路径的小文件。
func isWorktreePointer(r record) bool {
	pointer := path.Base(r.name) == ".git" ||
		path.Base(r.name) == "gitdir" && path.Base(path.Dir(path.Dir(r.name))) == "worktrees"
	return r.kind == tar.TypeReg && pointer && r.size <= 64<<10
}

// moveWorktrees 在 $HOME 换了位置时（process 驱动：每台 orb 的家目录各不相同）改写 git 工作树与主仓库互指的绝对路径：主仓库
// .git/worktrees/<名>/gitdir 与工作树根的 .git 文件（子模块的 .git 文件是相对路径，不受影响）。
func (m *importer) moveWorktrees(from string) error {
	for _, it := range m.items {
		if !isWorktreePointer(it.record) {
			continue
		}
		b, err := os.ReadFile(it.path)
		if err != nil {
			return err
		}
		s := string(b)
		prefix := ""
		if path.Base(it.name) == ".git" {
			prefix = "gitdir: "
		}
		rest, ok := strings.CutPrefix(s, prefix+from+"/")
		if !ok {
			continue
		}
		if err := os.WriteFile(it.path, []byte(prefix+m.req.Home+"/"+rest), 0o644); err != nil {
			return err
		}
	}
	return nil
}
