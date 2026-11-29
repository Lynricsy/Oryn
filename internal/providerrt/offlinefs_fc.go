package providerrt

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"os"
	"path"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/ext4ro"
)

// firecracker 驱动的停机 orb 只读预览：VM 的根是 overlay（lower = 只读基础盘 bases/<id>.ext4，
// upper = 可写盘 vms/<orb>/disk.ext4 的 /upper，见 internal/orbdrt/guestinit），停机后两块盘都不再被打开，
// 由 internal/ext4ro 在用户态解析（不挂载：镜像内容由 guest 写入，不可信，不交给宿主内核解析）。
// 合并按 overlayfs 规则：upper 的 whiteout（字符设备 0:0）删掉 lower 的同名条目；带 trusted.overlay.opaque=y 的
// upper 目录遮住 lower 的同名目录；trusted.overlay.redirect 指向 lower 中的另一目录（guest 内核默认不开，防御性支持）。

const (
	// fcUpperRoot 是可写盘里 overlay upper 目录的位置。
	fcUpperRoot = "/upper"
	// fcOvlMaxDepth 是合并时的最大目录深度（防御构造出的目录环）。
	fcOvlMaxDepth = 256
)

// fcFileRef 是索引条目在镜像中的位置：读取时重新打开镜像（索引不持有文件句柄，淘汰时无需关闭）。
// gen 是建索引时的磁盘代数：inode 号只在同一代里有意义（VM 运行过后 inode 与数据块可能已被复用）。
// journal 是建索引时这块镜像的日志回放结果（同一层的条目共用一份）：同一代磁盘内容不变，读取时直接沿用，
// 不为每次 stat / read 重新扫描整段日志。
type fcFileRef struct {
	img     string
	ino     uint32
	gen     uint64
	journal *ext4ro.Journal
}

// ---- 与生命周期操作的互斥 ----

// fcDiskGate 让停机预览对镜像的读取与改动磁盘的生命周期操作（spawn / delete）互斥：
// 生命周期操作开始时代数加一并置 busy，此后旧代数的每一次读取都失败；正在进行的单次读取由写锁等它结束。
// 因此预览只可能读到「操作开始之前」的磁盘，不会在 VM 启动后把复用了的 inode / 数据块当成旧文件读出来。
type fcDiskGate struct {
	mu   sync.RWMutex
	gen  uint64
	busy int
}

func (d *FirecrackerDriver) diskGate(orbID string) *fcDiskGate {
	v, _ := d.diskGates.LoadOrStore(orbID, &fcDiskGate{})
	return v.(*fcDiskGate)
}

// beginLifecycle 在 spawn / delete 改动磁盘之前调用：作废在途的预览读取与该 orb 的索引缓存，直到返回的 end 被调用前拒绝新的预览。
func (d *FirecrackerDriver) beginLifecycle(orbID string) (end func()) {
	g := d.diskGate(orbID)
	g.mu.Lock()
	g.gen++
	g.busy++
	g.mu.Unlock()
	d.offline.drop(orbID)
	return func() {
		g.mu.Lock()
		g.busy--
		g.mu.Unlock()
	}
}

// errOrbWoke 是预览进行中 orb 开始启动（或被删除）时，之后所有读取返回的错误。
var errOrbWoke = fsErrf(http.StatusConflict, "orb_not_stopped", "orb VM started (or was deleted) while previewing")

// fcDiskSession 是一次预览对镜像的读取资格（某一代磁盘）。nil = 不设闸（单测直接建索引时）。
type fcDiskSession struct {
	g   *fcDiskGate
	gen uint64
}

// readerAt 返回镜像读取器：每次 ReadAt 先看 ctx（请求结束或建索引被取消后不再读盘），
// 有闸门时再持读锁核对代数。
func (s *fcDiskSession) readerAt(ctx context.Context, f *os.File) io.ReaderAt {
	return gatedReaderAt{ctx: ctx, f: f, s: s}
}

// valid 报告这一代磁盘是否仍未被生命周期操作作废。
func (s *fcDiskSession) valid() error {
	if s == nil {
		return nil
	}
	s.g.mu.RLock()
	defer s.g.mu.RUnlock()
	if s.g.gen != s.gen {
		return errOrbWoke
	}
	return nil
}

type gatedReaderAt struct {
	ctx context.Context
	f   *os.File
	s   *fcDiskSession
}

func (r gatedReaderAt) ReadAt(p []byte, off int64) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	if r.s == nil {
		return r.f.ReadAt(p, off)
	}
	r.s.g.mu.RLock()
	defer r.s.g.mu.RUnlock()
	if r.s.g.gen != r.s.gen {
		return 0, errOrbWoke
	}
	return r.f.ReadAt(p, off)
}

// OfflineFS 实现 OfflineFS。
func (d *FirecrackerDriver) OfflineFS(ctx, life context.Context, req apigen.ProviderFsRequest) FsReply {
	orbID := req.OrbID
	sess, key, vm, err := d.offlineSession(orbID)
	if err != nil {
		return errReply(err)
	}
	lower, upper := d.paths.base(vm.Base), d.paths.vmDisk(orbID)
	ix, err := d.offline.get(ctx, life, orbID, key, func(bctx context.Context, scanned *atomic.Int64) (*fsIndex, error) {
		return buildOverlayIndex(bctx, lower, upper, scanned, sess)
	})
	if err != nil {
		return indexErrReply(err)
	}
	return serveOffline(ctx, ix, req, fcOffline{sess: sess})
}

// offlineSession 在闸门读锁内确认 VM 已停机、没有进行中的生命周期操作，取得当前磁盘代数与索引缓存键：
// 基础盘 id + 可写盘的大小与修改时间 + 代数。可写盘只在 VM 运行时被写，代数不变即内容不变。
func (d *FirecrackerDriver) offlineSession(orbID string) (*fcDiskSession, string, vmMeta, error) {
	g := d.diskGate(orbID)
	g.mu.RLock()
	defer g.mu.RUnlock()
	vm, exists, err := d.paths.loadVM(orbID)
	if err != nil {
		return nil, "", vm, err
	}
	if !exists {
		return nil, "", vm, fsErrf(http.StatusNotFound, "not_found", "no such orb VM %s", orbID)
	}
	if g.busy > 0 || d.host.Alive(orbID) {
		return nil, "", vm, fsErrf(http.StatusConflict, "orb_not_stopped", "orb VM %s is running or starting", orbID)
	}
	st, err := os.Stat(d.paths.vmDisk(orbID))
	if err != nil {
		return nil, "", vm, err
	}
	sess := &fcDiskSession{g: g, gen: g.gen}
	return sess, fmt.Sprintf("%s %d %d %d", vm.Base, st.Size(), st.ModTime().UnixNano(), g.gen), vm, nil
}

// fcOffline 是 firecracker 的 offlineBackend：按索引里的 fcFileRef 直接读镜像（经本次请求的闸门）。
type fcOffline struct {
	sess *fcDiskSession
}

func (o fcOffline) open(ctx context.Context, n *fsNode) (*os.File, *ext4ro.File, *ext4ro.Inode, error) {
	ref, ok := n.ref.(fcFileRef)
	if !ok {
		return nil, nil, nil, errors.New("firecracker: 索引条目缺少镜像位置")
	}
	if o.sess != nil && ref.gen != o.sess.gen {
		return nil, nil, nil, errOrbWoke
	}
	f, err := os.Open(ref.img)
	if err != nil {
		return nil, nil, nil, err
	}
	fail := func(err error) (*os.File, *ext4ro.File, *ext4ro.Inode, error) {
		_ = f.Close()
		return nil, nil, nil, err
	}
	st, err := f.Stat()
	if err != nil {
		return fail(err)
	}
	fs, err := ext4ro.OpenWith(o.sess.readerAt(ctx, f), st.Size(), ext4ro.Options{Ctx: ctx, Journal: ref.journal})
	if err != nil {
		return fail(err)
	}
	in, err := fs.Inode(ref.ino)
	if err != nil {
		return fail(err)
	}
	file, err := fs.Open(in)
	if err != nil {
		return fail(err)
	}
	return f, file, in, nil
}

func (o fcOffline) sniff(ctx context.Context, real string, n *fsNode) (string, bool, error) {
	f, file, _, err := o.open(ctx, n)
	if err != nil {
		return "", false, err
	}
	defer f.Close()
	buf := make([]byte, offlineSniffBytes)
	k, err := file.ReadAt(buf, 0)
	if err != nil && !errors.Is(err, io.EOF) {
		return "", false, err
	}
	m, text := sniffContent(real, buf[:k], k == offlineSniffBytes)
	return m, text, nil
}

func (o fcOffline) read(ctx context.Context, _ string, n *fsNode, rangeHdr string) FsReply {
	f, file, in, err := o.open(ctx, n)
	if err != nil {
		return errReply(err)
	}
	rep, start, length, ok := rangeReply(rangeHdr, file.Size(), in.Mtime)
	if !ok {
		_ = f.Close()
		return rep
	}
	rep.Body = &fcBody{SectionReader: io.NewSectionReader(file, start, length), f: f}
	return rep
}

// fcBody 是 read 的应答体：镜像里的一段；Close 关闭镜像文件。
type fcBody struct {
	*io.SectionReader
	f *os.File
}

func (b *fcBody) Close() error { return b.f.Close() }

// ---- overlay 合并 ----

// 合并预算（测试替换），一次建索引共用：任何一项用尽即停止合并，索引标为不完整（truncated），照常缓存与服务。
// offlineIndexMaxEntries 只约束放进索引的条目；被 whiteout / 同名条目遮住的原始目录项、删空了的目录块照样要读，
// 遮挡判断也要占内存，而镜像由 guest 写入、可以任意构造，所以读盘量与内存在读入时另行计数。
var (
	// offlineFCMaxDirBlocks 是两层合计读取的目录块数上限（4K 块时 512MiB）。
	offlineFCMaxDirBlocks = 1 << 17
	// offlineFCMaxRawEntries 是两层合计扫描的原始目录项上限（含被遮住与跳过的）。
	offlineFCMaxRawEntries = 2_000_000
	// offlineFCMaxBytes 是估算内存的累计上限：索引条目、遮挡集合、待展开目录与目录环集合（按名字长度加固定开销计）。
	offlineFCMaxBytes int64 = 256 << 20
)

// 估算内存时每个对象的固定开销（结构体、map 槽位、字符串头）。
const (
	fcNodeCost    = 160 // 索引条目：fsNode 与父目录 map 槽位
	fcNameCost    = 48  // 遮挡集合里的一个名字
	fcPendingCost = 64  // 待展开目录队列里的一项
	fcSeenCost    = 24  // 目录环防御集合里的一项
)

// errOvlStop：合并已停止（预算用尽或条目达到上限，b.stop），用来中止正在进行的目录扫描。
var errOvlStop = errors.New("overlay merge stopped")

// ovlLayer 是 overlay 的一层：镜像路径、解析器与它的日志回放结果（记进 fcFileRef，读取时复用）。
type ovlLayer struct {
	img     string
	fs      *ext4ro.FS
	journal *ext4ro.Journal
}

// ovlPending 是待展开的合并目录：两侧的 inode 号（0 = 该侧没有）与它在索引里的位置。
// 只存 inode 号，排队中的目录不占解析好的 inode。
type ovlPending struct {
	lower, upper uint32
	rel          string
	depth        int
}

// ovlBuild 是一次合并的状态。目录按层（广度优先）逐个展开：同一时刻只有一个目录的遮挡集合在内存里，
// 不在递归栈上为每层祖先保留整目录的 map；索引截断时也先保住浅层目录。
type ovlBuild struct {
	ctx     context.Context
	ix      *fsIndex
	lower   ovlLayer
	upper   ovlLayer
	scanned *atomic.Int64
	// gen 是这次合并读取的磁盘代数，记进每个文件条目的 fcFileRef。
	gen uint64
	// stop 为真时（条目达到上限或预算用尽）停止遍历；why 是用尽的预算项（只在预算用尽时非空，日志用）。
	stop bool
	why  string
	// seen 记录已展开的目录（层 + inode），防御构造出的目录环。
	seen  map[ovlDirKey]bool
	queue []ovlPending
	// 已消耗的预算。
	blocks, entries int
	bytes           int64
}

type ovlDirKey struct {
	upper bool
	ino   uint32
}

// buildOverlayIndex 打开 lower / upper 两块镜像，按 overlay 规则合并出 OrbHome 子树（不含 .oryn）的索引。
// 镜像经 sess 的闸门读取；合并途中磁盘被作废时整个索引作废（逐条目的容错会把它误当成损坏条目跳过）。
// ctx 结束后不再读盘（读取器与解析器都检查它）。
func buildOverlayIndex(ctx context.Context, lowerImg, upperImg string, scanned *atomic.Int64, sess *fcDiskSession) (ix *fsIndex, err error) {
	defer func() {
		if verr := sess.valid(); verr != nil {
			ix, err = nil, verr
		}
	}()
	open := func(p string) (*os.File, ovlLayer, error) {
		f, err := os.Open(p)
		if err != nil {
			return nil, ovlLayer{}, err
		}
		st, err := f.Stat()
		if err != nil {
			_ = f.Close()
			return nil, ovlLayer{}, err
		}
		fs, err := ext4ro.OpenWith(sess.readerAt(ctx, f), st.Size(), ext4ro.Options{Ctx: ctx})
		if err != nil {
			_ = f.Close()
			if cerr := ctx.Err(); cerr != nil {
				return nil, ovlLayer{}, cerr
			}
			return nil, ovlLayer{}, fmt.Errorf("解析 %s: %w", path.Base(p), err)
		}
		return f, ovlLayer{img: p, fs: fs, journal: fs.Journal()}, nil
	}
	var gen uint64
	if sess != nil {
		gen = sess.gen
	}
	lf, lower, err := open(lowerImg)
	if err != nil {
		return nil, err
	}
	defer lf.Close()
	uf, upper, err := open(upperImg)
	if err != nil {
		return nil, err
	}
	defer uf.Close()

	b := &ovlBuild{ctx: ctx, ix: &fsIndex{root: newDirNode()}, lower: lower, upper: upper, scanned: scanned, gen: gen, seen: map[ovlDirKey]bool{}}
	lowerHome, upperHome, err := b.locate(strings.Split(strings.TrimPrefix(OrbHome, "/"), "/"))
	switch {
	case ctx.Err() != nil:
		return nil, ctx.Err()
	case err != nil && b.stop:
		lowerHome, upperHome = nil, nil // 找 OrbHome 时预算就已用尽：空的不完整索引
	case err != nil:
		return nil, err
	}
	for _, in := range []*ext4ro.Inode{upperHome, lowerHome} {
		if in != nil {
			b.ix.root.mode, b.ix.root.mtime = int(in.Mode&0o777), in.Mtime
			b.queue = append(b.queue, ovlPending{lower: inoOf(lowerHome), upper: inoOf(upperHome), rel: "."})
			break
		}
	}
	for len(b.queue) > 0 && !b.stop {
		p := b.queue[0]
		b.queue[0] = ovlPending{}
		b.queue = b.queue[1:]
		if err := b.mergeDir(p); err != nil {
			return nil, err
		}
	}
	b.ix.truncated = b.stop
	if b.why != "" {
		slog.Warn("停机 orb 文件索引达到合并预算，索引不完整", "img", upperImg, "budget", b.why,
			"entries", b.ix.count, "dirBlocks", b.blocks, "rawEntries", b.entries, "bytes", b.bytes)
	}
	return b.ix, nil
}

// exhaust 记下用尽的预算项并停止合并。
func (b *ovlBuild) exhaust(what string) {
	if !b.stop {
		b.stop, b.why = true, what
	}
}

// charge 在分配前计入 n 字节估算内存；超出 offlineFCMaxBytes 时停止合并并返回 false。
func (b *ovlBuild) charge(n int) bool {
	b.bytes += int64(n)
	if b.bytes > offlineFCMaxBytes {
		b.exhaust("memory")
		return false
	}
	return true
}

// walk 扫描目录 dir：读每个目录块前检查取消并计目录块预算，每个原始条目计条目预算，fn 返回 false 提前结束。
// 合并已停止（预算用尽或条目达到上限）时返回 errOvlStop；取消时返回 ctx 的错误；其它错误是镜像损坏。
func (b *ovlBuild) walk(l ovlLayer, dir *ext4ro.Inode, fn func(ext4ro.DirEntry) bool) error {
	err := l.fs.WalkDir(dir, func() error {
		if err := b.ctx.Err(); err != nil {
			return err
		}
		if b.blocks++; b.blocks > offlineFCMaxDirBlocks {
			b.exhaust("dir blocks")
			return errOvlStop
		}
		return nil
	}, func(e ext4ro.DirEntry) bool {
		if b.entries++; b.entries > offlineFCMaxRawEntries {
			b.exhaust("dir entries")
			return false
		}
		return fn(e)
	})
	if err == nil && b.stop {
		err = errOvlStop
	}
	return err
}

// find 在目录 dir 中按名查找并返回 inode；不存在返回 nil。扫描计入合并预算。
func (b *ovlBuild) find(l ovlLayer, dir *ext4ro.Inode, name string) (*ext4ro.Inode, error) {
	var ino uint32
	err := b.walk(l, dir, func(e ext4ro.DirEntry) bool {
		if e.Name == name {
			ino = e.Ino
			return false
		}
		return true
	})
	if err != nil {
		return nil, err
	}
	if ino == 0 {
		return nil, nil
	}
	return l.fs.Inode(ino)
}

// lookup 从 l 的根按绝对路径逐级查找（不跟随符号链接，中间分量不是目录 → ErrNotDir），扫描计入合并预算。
func (b *ovlBuild) lookup(l ovlLayer, p string) (*ext4ro.Inode, error) {
	cur, err := l.fs.Inode(ext4ro.RootIno)
	if err != nil {
		return nil, err
	}
	for c := range strings.SplitSeq(path.Clean("/"+p), "/") {
		if c == "" {
			continue
		}
		if !cur.IsDir() {
			return nil, ext4ro.ErrNotDir
		}
		next, err := b.find(l, cur, c)
		if err != nil {
			return nil, err
		}
		if next == nil {
			return nil, ext4ro.ErrNotExist
		}
		cur = next
	}
	return cur, nil
}

// locate 沿 comps 走到合并视图里的目录，返回该目录在 lower / upper 中对应的 inode（不存在的一侧为 nil）。
// 两侧都为 nil 表示该路径在合并视图里不存在或不是目录。
func (b *ovlBuild) locate(comps []string) (lower, upper *ext4ro.Inode, err error) {
	if lower, err = b.lower.fs.Inode(ext4ro.RootIno); err != nil {
		return nil, nil, err
	}
	switch upper, err = b.lookup(b.upper, fcUpperRoot); {
	case errors.Is(err, ext4ro.ErrNotExist) || errors.Is(err, ext4ro.ErrNotDir):
		upper = nil // 可写盘还没有 upper（从未启动过）：只有 lower
	case err != nil:
		return nil, nil, err
	case !upper.IsDir():
		upper = nil
	}
	for _, c := range comps {
		lower, upper, err = b.child(lower, upper, c)
		if err != nil {
			return nil, nil, err
		}
		if lower == nil && upper == nil {
			return nil, nil, nil
		}
	}
	return lower, upper, nil
}

// child 返回合并目录 (lower, upper) 中名为 name 的子目录在两侧的 inode；不是目录或被删除时两侧都为 nil。
func (b *ovlBuild) child(lower, upper *ext4ro.Inode, name string) (*ext4ro.Inode, *ext4ro.Inode, error) {
	var lc *ext4ro.Inode
	if lower != nil {
		in, err := b.find(b.lower, lower, name)
		if err != nil {
			return nil, nil, err
		}
		if in != nil && in.IsDir() {
			lc = in
		}
	}
	if upper == nil {
		return lc, nil, nil
	}
	uc, err := b.find(b.upper, upper, name)
	if err != nil {
		return nil, nil, err
	}
	switch {
	case uc == nil:
		return lc, nil, nil
	case !uc.IsDir():
		return nil, nil, nil // whiteout 或被非目录替换
	}
	if ld, ok := b.lowerOverride(lower, uc); ok {
		return ld, uc, nil
	}
	return lc, uc, nil
}

// lowerOverride 按 upper 目录 uc 的 overlay 属性决定它对应的 lower 目录：opaque → (nil, true)；
// redirect → (指向的目录，找不到时 nil；true)；都没有 → (nil, false)，此时对应 lower 里的同名目录。
// 属性读不出（镜像损坏）时按没有处理。
func (b *ovlBuild) lowerOverride(lowerParent, uc *ext4ro.Inode) (*ext4ro.Inode, bool) {
	if v, ok, err := b.upper.fs.Xattr(uc, "trusted.overlay.opaque"); err == nil && ok && string(v) == "y" {
		return nil, true
	}
	v, ok, err := b.upper.fs.Xattr(uc, "trusted.overlay.redirect")
	if err != nil || !ok {
		return nil, false
	}
	// 绝对路径相对 lower 根；相对路径是 lower 父目录里的另一个名字
	target := string(v)
	var in *ext4ro.Inode
	if strings.HasPrefix(target, "/") {
		in, err = b.lookup(b.lower, target)
	} else if lowerParent != nil && target != "" && !strings.Contains(target, "/") {
		in, err = b.find(b.lower, lowerParent, target)
	}
	if err != nil || in == nil || !in.IsDir() {
		return nil, true
	}
	return in, true
}

// ovlName 判断目录项名能否作为索引里的路径分量。
func ovlName(n string) bool { return n != "" && n != "." && n != ".." && !strings.Contains(n, "/") }

// mergeDir 展开一个合并目录：把它的条目放到索引的 p.rel 下（p.rel 自身已放好），子目录排进 b.queue。
// 先扫 upper：出现过的名字（含 whiteout 与读不出的条目）记进遮挡集合，再扫 lower 时跳过它们；
// upper 里没有 opaque / redirect 的同名目录在扫 lower 时配对。单个条目或子目录读不出（镜像损坏）时跳过它，
// 不让整个索引失败；只有 ctx 结束才返回错误，预算用尽只置 b.stop。
func (b *ovlBuild) mergeDir(p ovlPending) error {
	if err := b.ctx.Err(); err != nil {
		return err
	}
	var lower, upper *ext4ro.Inode
	if p.upper != 0 {
		in, err := b.upper.fs.Inode(p.upper)
		if err != nil {
			return nil // upper 目录读不出时不能判断哪些 lower 条目已被删除：整个目录按空处理
		}
		upper = in
	}
	if p.lower != 0 {
		if in, err := b.lower.fs.Inode(p.lower); err == nil {
			lower = in
		}
	}
	for _, k := range []ovlDirKey{{false, p.lower}, {true, p.upper}} {
		if k.ino == 0 {
			continue
		}
		if b.seen[k] {
			return nil // 目录环：同一目录不重复展开
		}
		if !b.charge(fcSeenCost) {
			return nil
		}
		b.seen[k] = true
	}
	childRel := func(name string) string {
		if p.rel == "." {
			return name
		}
		return p.rel + "/" + name
	}
	var subdirs []ovlPending
	// hidden 是 upper 里出现过的名字；值 ≥ 0 时是 subdirs 里等着配对 lower 同名目录的下标。
	hidden := map[string]int{}
	if upper != nil {
		err := b.walk(b.upper, upper, func(e ext4ro.DirEntry) bool {
			if !ovlName(e.Name) {
				return true
			}
			if !b.charge(len(e.Name) + fcNameCost) {
				return false
			}
			hidden[e.Name] = -1
			crel := childRel(e.Name)
			if isOrynRel(crel) {
				return true
			}
			uc, err := b.upper.fs.Inode(e.Ino)
			if err != nil {
				return true // upper 条目损坏：同名的 lower 条目可能已被它删除或替换，一并跳过
			}
			switch {
			case uc.IsWhiteout():
			case uc.IsDir():
				if b.put(crel, b.upper, uc) {
					sub := ovlPending{upper: uc.Ino, rel: crel, depth: p.depth + 1}
					if ld, ok := b.lowerOverride(lower, uc); ok {
						sub.lower = inoOf(ld)
					} else {
						hidden[e.Name] = len(subdirs)
					}
					subdirs = append(subdirs, sub)
				}
			default:
				b.put(crel, b.upper, uc)
			}
			return !b.stop
		})
		switch {
		case b.ctx.Err() != nil:
			return b.ctx.Err()
		case b.stop:
			return nil
		case err != nil:
			// upper 目录读到一半出错：不能判断哪些 lower 条目已被删除，lower 一侧整体跳过（已放入的 upper 条目保留）
			lower = nil
		}
	}
	if lower != nil {
		// lower 读到一半出错时已放入的条目保留，其余按没有处理（错误本身不影响 upper 一侧）。
		_ = b.walk(b.lower, lower, func(e ext4ro.DirEntry) bool {
			if !ovlName(e.Name) {
				return true
			}
			if i, ok := hidden[e.Name]; ok {
				if i >= 0 {
					if lc, err := b.lower.fs.Inode(e.Ino); err == nil && lc.IsDir() {
						subdirs[i].lower = lc.Ino
					}
				}
				return true
			}
			crel := childRel(e.Name)
			if isOrynRel(crel) {
				return true
			}
			lc, err := b.lower.fs.Inode(e.Ino)
			if err != nil || lc.IsWhiteout() {
				return true
			}
			if b.put(crel, b.lower, lc) && lc.IsDir() {
				subdirs = append(subdirs, ovlPending{lower: lc.Ino, rel: crel, depth: p.depth + 1})
			}
			return !b.stop
		})
		if err := b.ctx.Err(); err != nil {
			return err
		}
	}
	if b.stop || p.depth+1 > fcOvlMaxDepth {
		return nil
	}
	for _, s := range subdirs {
		if !b.charge(len(s.rel) + fcPendingCost) {
			return nil
		}
		b.queue = append(b.queue, s)
	}
	return nil
}

func inoOf(in *ext4ro.Inode) uint32 {
	if in == nil {
		return 0
	}
	return in.Ino
}

// put 把 inode 转为索引条目放到 rel，返回是否放入（符号链接读不出时跳过；条目达到上限或预算用尽时置 stop）。
func (b *ovlBuild) put(rel string, l ovlLayer, in *ext4ro.Inode) bool {
	if !b.charge(len(path.Base(rel)) + fcNodeCost) {
		return false
	}
	n := &fsNode{mode: int(in.Mode & 0o777), mtime: in.Mtime}
	switch {
	case in.IsDir():
		n.typ, n.children = apigen.FsEntryTypeDir, map[string]*fsNode{}
	case in.IsRegular():
		n.typ, n.size, n.ref = apigen.FsEntryTypeFile, in.Size, fcFileRef{img: l.img, ino: in.Ino, gen: b.gen, journal: l.journal}
	case in.IsSymlink():
		target, err := l.fs.Readlink(in)
		if err != nil || !b.charge(len(target)) {
			return false
		}
		n.typ, n.target, n.size = apigen.FsEntryTypeSymlink, target, int64(len(target))
	default:
		n.typ = apigen.FsEntryTypeOther
	}
	if !b.ix.put(rel, n) {
		b.stop = true
		return false
	}
	if b.scanned != nil {
		b.scanned.Store(int64(b.ix.count))
	}
	return true
}
