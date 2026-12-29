package orbdrt

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/link"
	"github.com/Lynricsy/Oryn/internal/orbsock"
)

// M13 全局助手文件库（计划 4.3 / 4.6）。
//
// 协调宿主：library.sync 按清单整理 ~/library/{shared,threads}（删掉清单外与内容不符的一切），回报缺失的文件，
// 控制面再经 library 流逐个推送；library.fetch 只服务 ~/library/out/ 下的普通文件（助手唯一可写的目录）。
// 普通 orbd：orb 内 `oryn library put` 经 orbd.sock 转成 ctl library.put，控制面随即对同一 orb 发 library.fetch
// 取回该路径——orbd 只服务正在经 library.put 存入的路径，控制面借不到 orb 内的其它文件。

const (
	// libraryMaxBytes 同控制面文件库的单文件上限（library.MaxBytes）。
	libraryMaxBytes = 100 << 20
	// libraryPutTimeout 是 library.put 转发的上限：控制面要在这次请求里经 library.fetch 取回全部字节。
	libraryPutTimeout = 10 * time.Minute
	// libraryPushTimeout 是单条同步流（读完字节、落盘、回应答）的上限。
	libraryPushTimeout = 10 * time.Minute
	// libraryReplyMax 是同步流应答行的上限。
	libraryReplyMax = 4 << 10
	// librarySyncMaxDuration 是一次 library.sync 核对的上限（与调用方的期限取先到者）。
	librarySyncMaxDuration = 10 * time.Minute
	// libraryTmpPrefix 是推送落盘前的暂存文件名前缀。
	libraryTmpPrefix = ".orbd-lib-"
)

// libraryHashBudget 是一次 library.sync 为缓存未命中的文件现算摘要最多读取的字节数（测试可调小）。
// orbd 重启后 stamps 为空，没有它时第一次同步要把整个库读一遍才回应答。
var libraryHashBudget int64 = 1 << 30

var libFileIDRe = regexp.MustCompile(`^afl_[0-9A-Z]{26}$`)

// libraryState 是文件库在本 orbd 上的状态（零值可用）。
type libraryState struct {
	mu sync.Mutex
	// syncMu 让全树核对（librarySync）同一时刻只有一个；syncCancel / syncGen（mu 保护）是在途核对的取消函数与编号，
	// 新清单到来时取消它。
	syncMu     sync.Mutex
	syncCancel context.CancelFunc
	syncGen    uint64
	// wanted 是最近一次 library.sync 的清单（相对 ~/library 的路径 → 条目）：只有其中的路径能经 library 流写入。
	wanted map[string]apigen.LinkCtlLibrarySyncFile
	// stamps 记下本进程写入或校验过的文件（相对路径 → 大小、修改时间与摘要），同步时未变的文件不再重算摘要。
	stamps map[string]libStamp
	// staged 是普通 orbd 上正在经 library.put（或 artifact.call 的 source）登记为可取回的绝对路径 → 每条登记的大小上限。
	staged map[string][]int64
}

type libStamp struct {
	size  int64
	mtime time.Time
	sha   string
}

func (r *Runtime) libraryRoot() string { return filepath.Join(r.home, "library") }

// libraryRel 校验同步清单里的沙箱路径，返回相对 ~/library 的路径：shared/<fileId>/<name> 或
// threads/<threadId>/<fileId>/<name>（name 为单个路径段）。
func libraryRel(p string) (string, bool) {
	rest, ok := strings.CutPrefix(p, "~/library/")
	if !ok {
		return "", false
	}
	parts := strings.Split(rest, "/")
	switch {
	case len(parts) == 3 && parts[0] == "shared" && libFileIDRe.MatchString(parts[1]) && libName(parts[2]):
	case len(parts) == 4 && parts[0] == "threads" && validThreadID(parts[1]) && libFileIDRe.MatchString(parts[2]) && libName(parts[3]):
	default:
		return "", false
	}
	return rest, true
}

func libName(n string) bool {
	return n != "" && n != "." && n != ".." && len(n) <= 255 && !strings.ContainsAny(n, "/\x00")
}

// librarySync 是协调宿主的 library.sync：记下清单，删掉 shared/ 与 threads/ 下清单外或内容不符的一切，回报缺失的路径。
//
// 同一时刻至多一次全树核对：新清单到来时取消在途的旧核对（旧清单已过时）并等它退出再开始，控制面超时重发也不会在
// 这里堆出多份全树扫描。ctx 是这次请求的 ctx（控制面放弃时随 ctl.cancel 取消），另有 librarySyncMaxDuration 上限；
// 遍历分批读目录、逐批检查取消；已算出的摘要记在 stamps 里，被取消的核对做过的工作下次不再重做。
func (r *Runtime) librarySync(ctx context.Context, p apigen.LinkCtlLibrarySyncParams) (apigen.LinkCtlLibrarySyncResult, error) {
	wanted := make(map[string]apigen.LinkCtlLibrarySyncFile, len(p.Files))
	for _, f := range p.Files {
		rel, ok := libraryRel(f.Path)
		if !ok || !sha256Re.MatchString(f.Sha256) || f.Size < 0 || f.Size > libraryMaxBytes {
			return apigen.LinkCtlLibrarySyncResult{}, ctlErr(link.CodeInvalidParams, "invalid library entry %q", f.Path)
		}
		wanted[rel] = f
	}
	root := r.libraryRoot()
	if err := os.MkdirAll(filepath.Join(root, "out"), 0o700); err != nil {
		return apigen.LinkCtlLibrarySyncResult{}, ctlErr("failed", "%v", err)
	}
	sctx, cancel := context.WithTimeout(ctx, librarySyncMaxDuration)
	defer cancel()
	r.lib.mu.Lock()
	if r.lib.syncCancel != nil {
		r.lib.syncCancel()
	}
	r.lib.syncGen++
	gen := r.lib.syncGen
	r.lib.syncCancel = cancel
	r.lib.wanted = wanted
	if r.lib.stamps == nil {
		r.lib.stamps = map[string]libStamp{}
	}
	r.lib.mu.Unlock()
	defer func() {
		r.lib.mu.Lock()
		if r.lib.syncGen == gen {
			r.lib.syncCancel = nil
		}
		r.lib.mu.Unlock()
	}()
	r.lib.syncMu.Lock()
	defer r.lib.syncMu.Unlock()

	scan := libScan{wanted: wanted, present: map[string]bool{}, budget: libraryHashBudget}
	for _, top := range []string{"shared", "threads"} {
		if err := r.pruneLibrary(sctx, root, top, &scan); err != nil {
			if sctx.Err() != nil {
				return apigen.LinkCtlLibrarySyncResult{}, ctlErr("canceled", "library sync interrupted: %v", context.Cause(sctx))
			}
			return apigen.LinkCtlLibrarySyncResult{}, ctlErr("failed", "%v", err)
		}
	}
	if scan.deferred > 0 {
		r.log.Info("library sync deferred digest checks", "files", scan.deferred, "budget", libraryHashBudget)
	}
	missing := []string{}
	for rel, f := range wanted {
		if !scan.present[rel] {
			missing = append(missing, f.Path)
		}
	}
	slices.Sort(missing)
	return apigen.LinkCtlLibrarySyncResult{Missing: missing}, nil
}

// libScan 是一次 library.sync 核对的状态。
type libScan struct {
	wanted  map[string]apigen.LinkCtlLibrarySyncFile
	present map[string]bool
	// budget 是本次核对还能为缓存未命中的文件读取计算摘要的字节数；deferred 是因预算用尽而推迟校验的文件数。
	budget   int64
	deferred int
}

// hasSession 报告这台机器上有没有线程 threadID 的会话目录。
func (r *Runtime) hasSession(threadID string) bool {
	_, err := os.Lstat(filepath.Join(r.home, ".oryn", "threads", threadID))
	return err == nil
}

// pruneLibrary 分批遍历 root/top：清单里且内容一致的文件记入 present，其余文件、符号链接与特殊文件删除，最后删掉空目录。
func (r *Runtime) pruneLibrary(ctx context.Context, root, top string, scan *libScan) error {
	base := filepath.Join(root, top)
	var dirs []string
	err := walkBatched(ctx, base, func(path string, d fs.DirEntry) error {
		if d.IsDir() {
			// 对话的目录留着：在跑的 omp 按目录本身放行（confineCoordinator），删掉重建它就读不到新文件了
			if path != base && !(top == "threads" && filepath.Dir(path) == base && r.hasSession(d.Name())) {
				dirs = append(dirs, path)
			}
			return nil
		}
		if strings.HasPrefix(d.Name(), libraryTmpPrefix) {
			// 推送中的暂存文件（serveLibraryPush）：新鲜的留给推送自己收尾，超过推送时限的才是遗留。
			if fi, err := d.Info(); err == nil && time.Since(fi.ModTime()) < libraryPushTimeout {
				return nil
			}
		}
		rel, _ := filepath.Rel(root, path)
		rel = filepath.ToSlash(rel)
		if f, ok := scan.wanted[rel]; ok && d.Type().IsRegular() {
			match, err := r.libraryMatches(ctx, path, rel, f, scan)
			if err != nil {
				return err
			}
			if match {
				scan.present[rel] = true
				return nil
			}
		}
		r.lib.mu.Lock()
		delete(r.lib.stamps, rel)
		r.lib.mu.Unlock()
		if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
		return nil
	}, func(path string, err error) error {
		if path == base && errors.Is(err, fs.ErrNotExist) {
			return nil
		}
		return err
	})
	if errors.Is(err, fs.ErrNotExist) {
		if _, serr := os.Lstat(base); errors.Is(serr, fs.ErrNotExist) {
			err = nil
		}
	}
	if err != nil {
		return err
	}
	// 由深到浅删空目录（非空的删不掉，忽略）。
	slices.SortFunc(dirs, func(a, b string) int { return len(b) - len(a) })
	for _, d := range dirs {
		_ = os.Remove(d)
	}
	return nil
}

// libraryMatches 报告 path 的内容是否与清单条目一致；大小与修改时间都没变时沿用记下的摘要。
// 缓存未命中时在 scan.budget 之内现算摘要（逐块检查取消）；预算用尽时大小一致即视为一致、推迟校验（计入 deferred）：
// 清单路径带文件 id，同一路径的内容不会变，落盘又是原子的，大小一致的文件只可能是被篡改——留给后续同步再查，
// 不能让一次同步为此读完整个库。ctx 结束时返回其错误。
func (r *Runtime) libraryMatches(ctx context.Context, path, rel string, f apigen.LinkCtlLibrarySyncFile, scan *libScan) (bool, error) {
	fi, err := os.Lstat(path)
	if err != nil || !fi.Mode().IsRegular() || fi.Size() != f.Size {
		return false, nil
	}
	r.lib.mu.Lock()
	st, ok := r.lib.stamps[rel]
	r.lib.mu.Unlock()
	if ok && st.size == fi.Size() && st.mtime.Equal(fi.ModTime()) {
		return st.sha == f.Sha256, nil
	}
	if fi.Size() > scan.budget {
		scan.deferred++
		return true, nil
	}
	scan.budget -= fi.Size()
	sum, err := fileSHA256Ctx(ctx, path)
	if err != nil {
		if ctx.Err() != nil {
			return false, ctx.Err()
		}
		return false, nil
	}
	r.lib.mu.Lock()
	r.lib.stamps[rel] = libStamp{size: fi.Size(), mtime: fi.ModTime(), sha: sum}
	r.lib.mu.Unlock()
	return sum == f.Sha256, nil
}

// fileSHA256 计算 path 的摘要。
func fileSHA256(path string) (string, error) { return fileSHA256Ctx(context.Background(), path) }

// fileSHA256Ctx 计算 path 的摘要，每读 copyChunk 字节检查一次 ctx。
func fileSHA256Ctx(ctx context.Context, path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	for {
		if err := ctx.Err(); err != nil {
			return "", err
		}
		if _, err := io.CopyN(h, f, copyChunk); err != nil {
			if errors.Is(err, io.EOF) {
				break
			}
			return "", err
		}
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// serveLibraryPush 接收控制面推送的一个文件（同步方向的 library 流）：路径须在最近一次清单里、字节数与摘要须一致；
// 原子落盘（0444）后回一行 LinkLibraryReply。
func (r *Runtime) serveLibraryPush(st *link.Stream) {
	defer st.Close()
	_ = st.SetDeadline(time.Now().Add(libraryPushTimeout))
	code, msg := r.receiveLibraryPush(st)
	rep := apigen.LinkLibraryReply{Ok: code == ""}
	if code != "" {
		rep.Code, rep.Message = &code, &msg
		// 错误随应答交给控制面统一告警，重试时不重复刷宿主日志。
		r.log.Debug("library push rejected", "path", st.Header.Path, "code", code, "err", msg)
	}
	b, _ := json.Marshal(rep)
	_, _ = st.Write(append(b, '\n'))
}

// receiveLibraryPush 读完并落盘，返回应答的错误码与说明（成功时都为空）。返回时暂存文件已经清掉：控制面收到应答就可能再发
// library.sync，那时还留着的暂存文件会让它删不掉空目录。
func (r *Runtime) receiveLibraryPush(st *link.Stream) (code, msg string) {
	h := st.Header
	rel, ok := libraryRel(h.Path)
	r.lib.mu.Lock()
	f, want := r.lib.wanted[rel]
	r.lib.mu.Unlock()
	if !ok || !want || f.Size != h.Size || f.Sha256 != h.SHA256 {
		return "invalid_path", "path is not in the current library manifest"
	}
	root := r.libraryRoot()
	dst := filepath.Join(root, filepath.FromSlash(rel))
	if err := r.libraryMkdir(root, filepath.Dir(dst)); err != nil {
		return "failed", err.Error()
	}
	tmp, err := os.CreateTemp(filepath.Dir(dst), libraryTmpPrefix+"*")
	if err != nil {
		return "failed", err.Error()
	}
	keep := false
	defer func() {
		if !keep {
			_ = tmp.Close()
			_ = os.Remove(tmp.Name())
		}
	}()
	sum := sha256.New()
	n, err := io.Copy(io.MultiWriter(tmp, sum), io.LimitReader(st, f.Size))
	if err != nil {
		return "failed", err.Error()
	}
	if n != f.Size || hex.EncodeToString(sum.Sum(nil)) != f.Sha256 {
		return "mismatch", "size or sha256 does not match the manifest"
	}
	if err := tmp.Chmod(0o444); err != nil {
		return "failed", err.Error()
	}
	if err := tmp.Close(); err != nil {
		return "failed", err.Error()
	}
	r.lib.mu.Lock()
	cur, still := r.lib.wanted[rel]
	if !still || cur != f {
		r.lib.mu.Unlock()
		return "invalid_path", "the library manifest changed during the transfer"
	}
	err = os.Rename(tmp.Name(), dst)
	if err == nil {
		keep = true
		if fi, serr := os.Lstat(dst); serr == nil {
			r.lib.stamps[rel] = libStamp{size: fi.Size(), mtime: fi.ModTime(), sha: f.Sha256}
		}
	}
	r.lib.mu.Unlock()
	if err != nil {
		return "failed", err.Error()
	}
	return "", ""
}

// libraryMkdir 建出 dir（root 之下），并确认解析符号链接后它仍在 root 之下。
func (r *Runtime) libraryMkdir(root, dir string) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	realRoot, err := filepath.EvalSymlinks(root)
	if err != nil {
		return err
	}
	real, err := filepath.EvalSymlinks(dir)
	if err != nil {
		return err
	}
	if !strings.HasPrefix(real+string(filepath.Separator), realRoot+string(filepath.Separator)) {
		return errors.New("library directory escapes ~/library")
	}
	return nil
}

// libraryFetchPath 解析协调宿主上 library.fetch 的路径：`~/…`、绝对路径或相对 ~/library/out/ 的路径；
// 含 `..` 段、解析符号链接后既不在 ~/library/out/ 也不在 ~/tmp/（协调档 omp 的 TMPDIR，M19：generate_image
// 的结果在这里）之下、或不是普通文件一律拒绝。返回解析后的真实路径。
func (r *Runtime) libraryFetchPath(p string) (string, error) {
	if strings.TrimSpace(p) == "" {
		return "", ctlErr(link.CodeInvalidParams, "path is required")
	}
	if slices.Contains(strings.Split(filepath.ToSlash(p), "/"), "..") {
		return "", ctlErr(link.CodeInvalidParams, "path must not contain ..")
	}
	out := filepath.Join(r.libraryRoot(), "out")
	tmp := filepath.Join(r.home, "tmp")
	for _, d := range []string{out, tmp} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			return "", ctlErr("failed", "%v", err)
		}
	}
	var abs string
	switch {
	case p == "~" || strings.HasPrefix(p, "~/"), filepath.IsAbs(p):
		abs = r.resolvePath(p)
	default:
		abs = filepath.Join(out, p)
	}
	real, err := filepath.EvalSymlinks(abs)
	if err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return "", ctlErr("not_found", "%s does not exist", p)
		}
		return "", ctlErr(link.CodeInvalidParams, "%v", err)
	}
	for _, root := range []string{out, tmp} {
		realRoot, err := filepath.EvalSymlinks(root)
		if err != nil {
			return "", ctlErr("failed", "%v", err)
		}
		if strings.HasPrefix(real, realRoot+string(filepath.Separator)) {
			return real, nil
		}
	}
	return "", ctlErr(link.CodeInvalidParams, "only files under ~/library/out/ or ~/tmp/ can be saved")
}

// libraryFetch 是 library.fetch：校验路径后在同一 link 上另开 library 流发送原始字节（流头带请求的 id）。
func (r *Runtime) libraryFetch(ctx context.Context, c *conn, p apigen.LinkCtlLibraryFetchParams) (apigen.LinkCtlLibraryFetchResult, error) {
	if p.ID == "" || len(p.ID) > 128 || strings.ContainsAny(p.ID, "\n\x00") {
		return apigen.LinkCtlLibraryFetchResult{}, ctlErr(link.CodeInvalidParams, "invalid id")
	}
	var path string
	max := int64(libraryMaxBytes)
	if r.cfg.Coordinator {
		var err error
		if path, err = r.libraryFetchPath(p.Path); err != nil {
			return apigen.LinkCtlLibraryFetchResult{}, err
		}
	} else {
		r.lib.mu.Lock()
		limits := r.lib.staged[p.Path]
		r.lib.mu.Unlock()
		if len(limits) == 0 {
			return apigen.LinkCtlLibraryFetchResult{}, ctlErr("not_found", "%s is not being saved to the library", p.Path)
		}
		path, max = p.Path, slices.Max(limits)
	}
	f, err := os.Open(path)
	if err != nil {
		return apigen.LinkCtlLibraryFetchResult{}, ctlErr("not_found", "%v", err)
	}
	fi, err := f.Stat()
	if err != nil || !fi.Mode().IsRegular() {
		f.Close()
		return apigen.LinkCtlLibraryFetchResult{}, ctlErr("not_found", "%s is not a regular file", p.Path)
	}
	if fi.Size() > max {
		f.Close()
		return apigen.LinkCtlLibraryFetchResult{}, ctlErr(link.CodeInvalidParams, "%s exceeds %d bytes", p.Path, max)
	}
	octx, cancel := context.WithTimeout(ctx, 10*time.Second)
	st, err := c.sess.Open(octx, link.StreamHeader{T: link.StreamLibrary, ID: p.ID, Size: fi.Size()})
	cancel()
	if err != nil {
		f.Close()
		return apigen.LinkCtlLibraryFetchResult{}, ctlErr("failed", "open library stream: %v", err)
	}
	go func() {
		defer f.Close()
		defer st.Close()
		if _, err := io.CopyN(st, f, fi.Size()); err != nil {
			r.log.Warn("library stream failed", "path", p.Path, "err", err)
		}
	}()
	return apigen.LinkCtlLibraryFetchResult{Size: fi.Size()}, nil
}

// libraryPut 处理 library.put：orb 的 orbd.sock（`oryn library put`），以及 runner 的 runner.sock（M21，扩展的
// oryn_library_put 工具）。校验文件后只把这一条路径登记为可取回，再转成 ctl library.put；控制面在这次请求里经
// library.fetch 取回字节，结束后撤销登记。runner 上另要求文件位于调用方线程的工作目录之内（见 runnerLibraryPath）。
func (r *Runtime) libraryPut(ctx context.Context, params json.RawMessage) (any, error) {
	var p apigen.LinkCtlLibraryPutParams
	if err := decodeSock(params, &p); err != nil {
		return nil, err
	}
	if !filepath.IsAbs(p.Path) {
		return nil, orbsock.Errorf(orbsock.CodeInvalidParams, "path must be absolute")
	}
	p.Path = filepath.Clean(p.Path)
	if r.runner != nil {
		real, err := r.runnerLibraryPath(p)
		if err != nil {
			return nil, err
		}
		p.Path = real
	}
	fi, err := os.Stat(p.Path)
	if err != nil {
		return nil, orbsock.Errorf(orbsock.CodeInvalidParams, "%v", err)
	}
	if !fi.Mode().IsRegular() {
		return nil, orbsock.Errorf(orbsock.CodeInvalidParams, "%s is not a regular file", p.Path)
	}
	if fi.Size() > libraryMaxBytes {
		return nil, orbsock.Errorf(orbsock.CodeInvalidParams, "%s exceeds %d bytes", p.Path, libraryMaxBytes)
	}
	defer r.stageLibraryPaths([]string{p.Path}, libraryMaxBytes)()
	return r.ctlForwardFor(ctx, apigen.MethodLibraryPut, p, libraryPutTimeout)
}

// runnerLibraryPath 校验 runner 上 library.put 的路径（已是 Clean 过的绝对路径）：本身是普通文件（不是符号链接或目录），
// 且解析符号链接后严格位于调用方线程最近一次启动 agent 的工作目录之内。返回解析后的真实路径（登记与取回都用它）。
func (r *Runtime) runnerLibraryPath(p apigen.LinkCtlLibraryPutParams) (string, error) {
	if !validThreadID(p.ThreadID) {
		return "", orbsock.Errorf(orbsock.CodeInvalidParams, "invalid threadId %q", p.ThreadID)
	}
	t := r.lookupThread(p.ThreadID)
	cwd := ""
	if t != nil {
		cwd = t.cwd()
	}
	if cwd == "" {
		return "", orbsock.Errorf(orbsock.CodeInvalidParams, "thread %s has no agent on this runner", p.ThreadID)
	}
	fi, err := os.Lstat(p.Path)
	if err != nil {
		return "", orbsock.Errorf(orbsock.CodeInvalidParams, "%v", err)
	}
	if !fi.Mode().IsRegular() {
		return "", orbsock.Errorf(orbsock.CodeInvalidParams, "%s is not a regular file (directories must be archived first; give the real path instead of a symlink)", p.Path)
	}
	real, err := filepath.EvalSymlinks(p.Path)
	if err != nil {
		return "", orbsock.Errorf(orbsock.CodeInvalidParams, "%v", err)
	}
	root, err := filepath.EvalSymlinks(cwd)
	if err != nil {
		return "", orbsock.Errorf(orbsock.CodeInvalidParams, "%v", err)
	}
	if real == root || !underDir(real, root) {
		return "", orbsock.Errorf(orbsock.CodeInvalidParams, "only files inside the thread's working directory %s can be saved", cwd)
	}
	return real, nil
}
