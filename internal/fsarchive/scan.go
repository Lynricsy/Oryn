//go:build linux

package fsarchive

import (
	"bufio"
	"context"
	"encoding/gob"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"golang.org/x/sys/unix"
)

// 归档里的两棵树（tar 条目名的第一段）。
const (
	homeDir   = "home"
	systemDir = "system"
)

// systemSkip 是 $HOME 以外从不收的路径：运行时状态、每次启动由容器运行时或客户机 init 重写的文件，以及包管理器的下载缓存。
// Docker 的数据目录单独判断（dockerData）。
var systemSkip = map[string]bool{
	"proc": true, "sys": true, "dev": true, "run": true, ".dockerenv": true,
	"etc/hostname": true, "etc/hosts": true, "etc/resolv.conf": true, "etc/mtab": true, "etc/oryn": true,
	"var/cache/pacman/pkg": true, "var/lib/pacman/sync": true,
	"var/lib/docker": true, "var/lib/containerd": true,
}

// orbdTemp 是 orbd 原子写到一半的临时文件（orbdrt 的 writeFileAtomic：.orbd-<随机数>，写完即改名）的相对 $HOME 路径。orbd 自己
// 在保存期间不暂停，扫到的这种文件打包时多半已改名，会被当成内容有变化。只认它自己的 ~/.oryn 里的，别处同名的照收。
var orbdTemp = regexp.MustCompile(`^\.oryn/(.+/)?\.orbd-[0-9]+$`)

// goBuildCache 是 Go 的编译缓存：没有 CACHEDIR.TAG，但位置固定、内容只由 go 命令生成。
const goBuildCache = ".cache/go-build"

// cacheTag 是缓存目录标记（https://bford.info/cachedir/）规定的开头：带它的目录由工具声明为可以随时丢弃、重新生成。
const cacheTag = "Signature: 8a477f597d28d172789f06886806bc55"

// stamp 是一个条目在扫描时的状态；有一项不同就算有变化。
type stamp struct {
	Mode, UID, GID uint32
	Size           int64
	Mtime, Ctime   int64 // 纳秒
	Ino            uint64
}

func stampOf(st *unix.Stat_t) stamp {
	s := stamp{Mode: st.Mode, UID: st.Uid, GID: st.Gid, Ino: st.Ino}
	if s.kind() != unix.S_IFDIR { // 目录的时间随内容变；内容的增减由条目本身的增减体现
		s.Size, s.Mtime, s.Ctime = st.Size, st.Mtim.Nano(), st.Ctim.Nano()
	}
	return s
}

func (s stamp) kind() uint32 { return s.Mode & unix.S_IFMT }

// entry 是要进归档的一个条目。
type entry struct {
	name   string // tar 条目名：home、home/<相对路径>、system/<相对根的路径>
	path   string // 本机绝对路径
	st     stamp
	mtime  int64
	target string // 符号链接目标
	link   string // 硬链接指向的、先出现的条目名
	base   *baseEntry
}

// scan 是一次扫描。
type scan struct {
	req      Request
	report   Report
	entries  []entry
	skipped  []string // 按规则略去的缓存目录（相对 $HOME）
	baseline map[string]baseEntry
	exclude  map[string]bool
	links    map[[2]uint64]string // (dev, ino) → 先出现的条目名
	// legacy 在镜像没有基线时非零：状态变更时间晚于它的系统文件都收（见 imageTime）
	legacy int64
	root   bool
	// allocated 是恢复全部内容大约要占的字节数（打包时累计）
	allocated int64
}

func newScan(req Request) *scan {
	s := &scan{req: req, report: Report{Version: Version, Issues: append([]Issue{}, req.Known...), IssueCount: len(req.Known)}, exclude: map[string]bool{}, links: map[[2]uint64]string{}, root: os.Geteuid() == 0}
	for _, e := range req.Exclude {
		s.exclude[filepath.Clean(e)] = true
	}
	return s
}

// run 扫一遍来源。读不了等问题记进 report，不中断（一次列全）；只有 ctx 结束与根目录本身读不了才返回错误。
func (s *scan) run(ctx context.Context) error {
	st, target, err := lstat(s.req.Home)
	if err != nil {
		return err
	}
	if st.Mode&unix.S_IFMT != unix.S_IFDIR {
		return &fs.PathError{Op: "scan", Path: s.req.Home, Err: unix.ENOTDIR}
	}
	s.add(entry{name: homeDir, path: s.req.Home, target: target}, st)
	if err := s.walkHome(ctx, ""); err != nil {
		return err
	}
	if !s.req.System {
		return nil
	}
	if s.baseline, err = readBaseline(s.req.Baseline); err != nil {
		if s.legacy = imageTime(s.req.Root); !errors.Is(err, fs.ErrNotExist) || s.legacy == 0 {
			s.report.add(s.req.Baseline, ReasonNoBaseline)
			return nil
		}
	}
	s.dockerData()
	mounts, err := mountPoints(s.req.Root)
	if err != nil {
		return err
	}
	if rel, err := filepath.Rel(s.req.Root, s.req.Home); err == nil {
		mounts[rel] = true // 已经在 home 里收过
	}
	if rel, err := filepath.Rel(s.req.Root, s.req.Baseline); err == nil {
		mounts[rel] = true
	}
	if s.legacy != 0 { // 推断的时刻会把镜像最后几层里 Oryn 自己的文件算成后来改过的
		for _, own := range []string{"usr/local/bin/orbd", "usr/local/bin/omp", "usr/local/bin/oryn", "usr/local/lib/oryn"} {
			mounts[own] = true
		}
	}
	s.add(entry{name: systemDir, path: s.req.Root}, mustDir(s.req.Root))
	return s.walkSystem(ctx, "", mounts, nil)
}

// imageTime 推出没有基线的旧镜像落盘的时刻：状态变更时间（ctime）改不了，镜像里的文件都不晚于这一刻，之后建的、改过的都
// 晚于它。Firecracker 根盘取构建器在解包完镜像之后写的 image-env.json；Docker 取镜像最后几层放进去的 Oryn 程序里最早的
// 一个（同层或更晚的层里个别镜像文件会多收，不会漏）。推不出为 0。
func imageTime(root string) int64 {
	if st, _, err := lstat(filepath.Join(root, "etc/oryn/image-env.json")); err == nil {
		return st.Ctim.Nano()
	}
	var t int64
	for _, bin := range []string{"orbd", "omp", "oryn"} {
		st, _, err := lstat(filepath.Join(root, "usr/local/bin", bin))
		if err != nil {
			return 0
		}
		if c := st.Ctim.Nano(); t == 0 || c < t {
			t = c
		}
	}
	return t
}

func mustDir(p string) *unix.Stat_t {
	st, _, err := lstat(p)
	if err != nil {
		return &unix.Stat_t{Mode: unix.S_IFDIR | 0o755}
	}
	return st
}

func (s *scan) add(e entry, st *unix.Stat_t) {
	e.st, e.mtime = stampOf(st), st.Mtim.Nano()
	if e.st.kind() == unix.S_IFREG {
		if st.Nlink > 1 {
			key := [2]uint64{st.Dev, st.Ino}
			if first, ok := s.links[key]; ok {
				e.link = first
			} else {
				s.links[key] = e.name
			}
		}
		if e.link == "" {
			s.report.Bytes += st.Size
		}
	}
	s.entries = append(s.entries, e)
}

// walkHome 收 $HOME 下 rel 目录的全部条目。
func (s *scan) walkHome(ctx context.Context, rel string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	dir := filepath.Join(s.req.Home, rel)
	des, err := os.ReadDir(dir)
	if err != nil {
		s.unreadable(dir, err)
		return nil
	}
	for _, de := range des {
		r := filepath.Join(rel, de.Name())
		if s.exclude[r] || de.Type().IsRegular() && orbdTemp.MatchString(r) {
			continue
		}
		p := filepath.Join(dir, de.Name())
		if de.IsDir() && (r == goBuildCache || isCacheDir(p)) {
			s.skipped = append(s.skipped, r)
			continue
		}
		ok := s.visit(entry{name: homeDir + "/" + r, path: p})
		if ok && de.IsDir() {
			if err := s.walkHome(ctx, r); err != nil {
				return err
			}
		}
	}
	return nil
}

// walkSystem 收根目录下 rel 目录里与基线不同的条目；parents 是还没收进去的上级目录（有内容要收时才补上）。
func (s *scan) walkSystem(ctx context.Context, rel string, mounts map[string]bool, parents []entry) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	dir := filepath.Join(s.req.Root, rel)
	des, err := os.ReadDir(dir)
	if err != nil {
		s.unreadable(dir, err)
		return nil
	}
	flush := func() {
		for _, p := range parents {
			s.visit(p)
		}
		parents = nil
	}
	for _, de := range des {
		r := filepath.Join(rel, de.Name())
		if systemSkip[r] || mounts[r] {
			continue
		}
		p := filepath.Join(dir, de.Name())
		st, target, err := lstat(p)
		if err != nil {
			s.unreadable(p, err)
			continue
		}
		e := entry{name: systemDir + "/" + r, path: p}
		b, known := s.baseline[r]
		if known {
			e.base = &b
		}
		same := known && b == baseOf(st, target) || s.legacy != 0 && st.Ctim.Nano() <= s.legacy
		if !same {
			flush()
			if !s.visit(e) {
				continue
			}
		}
		if de.IsDir() {
			next := parents
			if same {
				next = append(next[:len(next):len(next)], e)
			}
			before := len(s.entries)
			if err := s.walkSystem(ctx, r, mounts, next); err != nil {
				return err
			}
			if len(s.entries) > before {
				parents = nil // 子目录有内容，上级已经补上
			}
		}
	}
	return nil
}

// visit 按类型收一个条目，返回收没收。
func (s *scan) visit(e entry) bool {
	st, target, err := lstat(e.path)
	if err != nil {
		s.unreadable(e.path, err)
		return false
	}
	switch st.Mode & unix.S_IFMT {
	case unix.S_IFSOCK:
		return false // 套接字没有内容，离开监听它的进程也没有意义
	case unix.S_IFBLK, unix.S_IFCHR:
		s.report.add(e.path, ReasonUnsupported)
		return false
	case unix.S_IFREG:
		// root 能读一切；以普通用户运行时先问一遍，好一次列全读不了的文件
		if !s.root {
			if err := unix.Access(e.path, unix.R_OK); err != nil {
				s.report.add(e.path, ReasonUnreadable)
				return false
			}
		}
	}
	e.target = target
	s.add(e, st)
	return true
}

// unreadable 记下读不了的路径；扫描途中消失的算有变化。
func (s *scan) unreadable(p string, err error) {
	if errors.Is(err, fs.ErrNotExist) {
		s.report.add(p, ReasonChanged)
		return
	}
	s.report.add(p, ReasonUnreadable)
}

// dockerData 检查嵌套 Docker 里有没有镜像、容器或卷：它们以 overlay 层存放，不能当普通文件搬走。
func (s *scan) dockerData() {
	subdirs := func(d string) bool {
		des, _ := os.ReadDir(filepath.Join(s.req.Root, d))
		for _, de := range des {
			if de.IsDir() {
				return true
			}
		}
		return false
	}
	files := func(pattern string) bool {
		m, _ := filepath.Glob(filepath.Join(s.req.Root, pattern))
		return len(m) > 0
	}
	docker := subdirs("var/lib/docker/containers") || subdirs("var/lib/docker/volumes") ||
		files("var/lib/docker/image/*/imagedb/content/sha256/*") ||
		files("var/lib/docker/containerd/daemon/io.containerd.content.v1.content/blobs/sha256/*")
	containerd := files("var/lib/containerd/io.containerd.content.v1.content/blobs/sha256/*")
	for d, has := range map[string]bool{"var/lib/docker": docker, "var/lib/containerd": containerd} {
		if !has {
			continue
		}
		p := filepath.Join(s.req.Root, d)
		s.report.add(p, ReasonDockerData)
		_ = filepath.WalkDir(p, func(_ string, de fs.DirEntry, err error) error {
			if err == nil && de.Type().IsRegular() {
				if fi, err := de.Info(); err == nil {
					s.report.Bytes += fi.Size()
				}
			}
			return nil
		})
	}
}

// isCacheDir 报告目录 p 是否带有效的 CACHEDIR.TAG。
func isCacheDir(p string) bool {
	f, err := os.OpenFile(filepath.Join(p, "CACHEDIR.TAG"), os.O_RDONLY|unix.O_NOFOLLOW|unix.O_NONBLOCK, 0)
	if err != nil {
		return false
	}
	defer f.Close()
	b := make([]byte, len(cacheTag))
	_, err = io.ReadFull(f, b)
	return err == nil && string(b) == cacheTag
}

// mountPoints 返回 root 之下的挂载点（相对 root）：挂上来的内容不在 orb 的盘上，不随它保存或删除。
func mountPoints(root string) (map[string]bool, error) {
	f, err := os.Open("/proc/self/mountinfo")
	if err != nil {
		return nil, err
	}
	defer f.Close()
	out := map[string]bool{}
	unescape := strings.NewReplacer(`\040`, " ", `\011`, "\t", `\012`, "\n", `\134`, `\`)
	sc := bufio.NewScanner(f)
	sc.Buffer(nil, 1<<20)
	for sc.Scan() {
		fields := strings.Fields(sc.Text())
		if len(fields) < 5 {
			continue
		}
		rel, err := filepath.Rel(root, unescape.Replace(fields[4]))
		if err == nil && rel != "." && rel != ".." && !strings.HasPrefix(rel, "../") {
			out[rel] = true
		}
	}
	return out, sc.Err()
}

// ---- 有没有变化 ----

// seen 是扫描结果里用来判断变化的部分。
type seen struct {
	Name, Path, Target string
	St                 stamp
}

func (s *scan) save() error {
	list := make([]seen, len(s.entries))
	for i, e := range s.entries {
		list[i] = seen{Name: e.name, Path: e.path, Target: e.target, St: e.st}
	}
	f, err := os.OpenFile(s.req.State, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	w := bufio.NewWriter(f)
	return errors.Join(gob.NewEncoder(w).Encode(list), w.Flush(), f.Close())
}

// check 重新扫描来源并与 export 时记下的比较，返回变化的路径。
func check(ctx context.Context, req Request) (Report, error) {
	f, err := os.Open(req.State)
	if err != nil {
		return Report{}, err
	}
	defer f.Close()
	var old []seen
	if err := gob.NewDecoder(bufio.NewReader(f)).Decode(&old); err != nil {
		return Report{}, err
	}
	now := newScan(req)
	if err := now.run(ctx); err != nil {
		return Report{}, err
	}
	rep := now.report
	was := make(map[string]seen, len(old))
	for _, e := range old {
		was[e.Name] = e
	}
	for _, e := range now.entries {
		o, ok := was[e.name]
		if !ok || o.St != e.st || o.Target != e.target {
			rep.add(e.path, ReasonChanged)
		}
		delete(was, e.name)
	}
	for _, e := range old {
		if _, gone := was[e.Name]; gone {
			rep.add(e.Path, ReasonChanged)
		}
	}
	return rep, nil
}
