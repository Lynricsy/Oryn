package orbdrt

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"maps"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/fsarchive"
)

// 工作区的完整保存与恢复（docs/protocol.md「工作区归档」）。本机路由：
//   - GET /workspace/export?thread=<id>…：先暂停 orbd 以外的进程、检查有没有不能完整保存的内容。有就回 409
//     workspace_incomplete（WorkspaceArchiveReport），否则回 tar 流。流中途出错时断开连接，不会被当成完整的归档。
//   - GET /workspace/export/failure → fsarchive.Failure：上一次 export 中途失败的原因。它不放在应答的尾部头里：Go 的客户端要求
//     整个尾部放得进 4 KB 的读缓冲，而原因里有路径。
//   - POST /workspace/export/check → WorkspaceArchiveReport：上次 export 开始之后有没有变化，删除来源之前查。
//   - PUT /workspace/import[?version=2] ← tar 流 → WorkspaceImportResult。写完读回来逐项核对，不一致即失败；缺省版本 1。
//
// 收什么、怎么放回去在 internal/fsarchive；这里决定 ~/.oryn 与 ~/.omp 里哪些归 orbd 管、不随归档走。
// runner 没有这些路由；沙箱只有 import（删盘前验收在沙箱里完整恢复一遍）。

// wsBytesHeader 是要保存的内容的字节数：放不下时控制面不必先收完。
const wsBytesHeader = "X-Oryn-Archive-Bytes"

func (r *Runtime) wsArchiveRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /workspace/export", r.handleWorkspaceExport)
	mux.HandleFunc("GET /workspace/export/failure", r.handleWorkspaceExportFailure)
	mux.HandleFunc("POST /workspace/export/check", r.handleWorkspaceCheck)
	mux.HandleFunc("PUT /workspace/import", r.handleWorkspaceImport)
	mux.HandleFunc("PUT /workspace/sessions", r.handleSessionRestore)
}

// wsManaged 是 $HOME 下由 orbd、控制面下发或只对这台 orb 有意义的内容，归档不收、导入时不动。其余一律收。
func (r *Runtime) wsManaged() []string {
	out := []string{
		".cache/oryn", // 日志与临时程序
		".themes/Oryn",
		".omp/natives", ".omp/run",
		".oryn/tmp", ".oryn/core", ".oryn/orbd", ".oryn/orb-token", ".oryn/omp-home.manifest.json", ".oryn/omp-home.state.json",
		".oryn/project-config", ".oryn/gh", ".oryn/ssh", ".oryn/coordinator", ".oryn/memory-overlay.yml",
		".oryn/linked-repos.json", ".oryn/linked-overlay.yml", ".oryn/linked-seeds.json",
		".oryn/services-status.json", ".oryn/setup-status.json",
	}
	// 按清单下发的 omp 配置：每次唤醒都由控制面重写
	var files []string
	if b, err := os.ReadFile(filepath.Join(r.home, ".oryn", "omp-home.manifest.json")); err == nil {
		_ = json.Unmarshal(b, &files)
	}
	if agent, err := filepath.Rel(r.home, r.ompAgentDir()); err == nil {
		for _, f := range files {
			out = append(out, filepath.Join(agent, f))
		}
	}
	for _, skill := range []string{"oryn-setup", "oryn-library", "oryn-boxes", "oryn-design", "oryn-office"} {
		out = append(out, filepath.Join(".agents", "skills", skill)) // orbd 每次启动重写
	}
	for _, d := range r.wsScreens() {
		for _, name := range []string{"run", "profile.json", "profile.new", "openbox-rc.xml"} {
			out = append(out, filepath.Join(d, name))
		}
		if m := r.wsMarker(d); m.ProfileID != "" {
			out = append(out, filepath.Join(d, "profile")) // 控制面有这个 Profile 的归档，恢复时重新装载
		}
	}
	return out
}

// wsScreens 是各块屏的状态目录（相对 $HOME）。
func (r *Runtime) wsScreens() []string {
	out := []string{filepath.Join(".oryn", "desktop")}
	screens := filepath.Join(".oryn", "desktop", "screens")
	des, _ := os.ReadDir(filepath.Join(r.home, screens))
	for _, de := range des {
		if de.IsDir() {
			out = append(out, filepath.Join(screens, de.Name()))
		}
	}
	return out
}

func (r *Runtime) wsMarker(screen string) profileMarker {
	var m profileMarker
	if b, err := os.ReadFile(filepath.Join(r.home, screen, "profile.json")); err == nil {
		_ = json.Unmarshal(b, &m)
	}
	return m
}

// wsRequest 是交给 fsarchive 的请求中各操作共用的部分。
func (r *Runtime) wsRequest(op string) fsarchive.Request {
	return fsarchive.Request{
		Op: op, Home: r.home, Exclude: r.wsManaged(), System: !r.cfg.HomeOnly,
		State:     filepath.Join(r.home, ".cache", "oryn", "archive.state"),
		Conflicts: filepath.Join(r.home, ".oryn", "restored-system"),
		OrbdPID:   os.Getpid(), Freeze: !r.cfg.HomeOnly,
	}
}

// wsRun 执行一个 fsarchive 请求：orb 里以 root 起助手进程（读得了属主不是 user 的文件，也能还原属主），HomeOnly（process
// 驱动，宿主机上没有自己的根文件系统）在进程内执行。
func (r *Runtime) wsRun(ctx context.Context, req fsarchive.Request, in io.Reader, out io.Writer) error {
	line, err := json.Marshal(req)
	if err != nil {
		return err
	}
	stdin := io.Reader(bytes.NewReader(append(line, '\n')))
	if in != nil {
		stdin = io.MultiReader(stdin, in)
	}
	if r.cfg.HomeOnly {
		return fsarchive.Serve(ctx, stdin, out)
	}
	self, err := os.Executable()
	if err != nil {
		return err
	}
	cmd := r.bins.command(ctx, "sudo", "-n", self, fsarchive.Helper)
	var stderr bytes.Buffer // 只有助手的一行失败原因，其中的路径可以很长，不能截短
	cmd.Stdin, cmd.Stdout, cmd.Stderr = stdin, out, &stderr
	// 助手以 root 运行，本进程不能给它发信号：取消时关掉管道，它读写出错自己退出
	cmd.WaitDelay = 5 * time.Second
	err = cmd.Run()
	if err == nil || ctx.Err() != nil {
		return errors.Join(err, ctx.Err())
	}
	lines := strings.Split(strings.TrimSpace(stderr.String()), "\n")
	f := &fsarchive.Failure{}
	if json.Unmarshal([]byte(lines[len(lines)-1]), f) == nil && f.Message != "" {
		return f
	}
	var ee *exec.ExitError
	if errors.As(err, &ee) && stderr.Len() > 0 {
		return &fsarchive.Failure{Message: err.Error() + ": " + strings.TrimSpace(stderr.String())}
	}
	return err
}

// wsBusyWait 是等上一次导出 / 导入收尾的上限；变量仅为测试可调小。
var wsBusyWait = 15 * time.Second

// wsLock 取得归档的单飞锁。上一次的对端中途放弃（空间不够、取消、控制面重启）后，orbd 这边停下来要一点时间，期间来的下一次等它，
// 不当成冲突；等满仍没放开才是真有另一次在跑。
func (r *Runtime) wsLock(w http.ResponseWriter, req *http.Request) bool {
	for deadline := time.Now().Add(wsBusyWait); ; {
		if r.wsArchiveMu.TryLock() {
			return true
		}
		if time.Now().After(deadline) || req.Context().Err() != nil {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	writeErr(w, errf(http.StatusConflict, "busy", "another workspace export or import is in progress"))
	return false
}

func wsReport(rep fsarchive.Report) apigen.WorkspaceArchiveReport {
	out := apigen.WorkspaceArchiveReport{Version: rep.Version, Issues: []apigen.WorkspaceArchiveIssue{}, IssueCount: rep.IssueCount, Bytes: rep.Bytes}
	for _, is := range rep.Issues {
		out.Issues = append(out.Issues, apigen.WorkspaceArchiveIssue{Path: is.Path, Reason: is.Reason})
	}
	return out
}

func (r *Runtime) handleWorkspaceExport(w http.ResponseWriter, httpReq *http.Request) {
	req := r.wsRequest("export")
	for _, id := range httpReq.URL.Query()["thread"] {
		if !validThreadID(id) {
			writeErr(w, badRequest("invalid thread %q", id))
			return
		}
		// 会话目录不在就是出了别的问题（例如盘坏了）：不能当成「没有会话」保存下来
		if st, err := os.Stat(filepath.Join(r.threadsDir(), id)); err != nil || !st.IsDir() {
			writeErr(w, errf(http.StatusBadRequest, "session_missing", "thread %s has no session directory", id))
			return
		}
		req.Threads = append(req.Threads, id)
	}
	slices.Sort(req.Threads)
	req.Threads = slices.Compact(req.Threads)
	for _, l := range r.wsLinkedMounts() {
		req.Linked = append(req.Linked, l.MountName)
	}
	for _, d := range r.wsScreens() {
		// 停机时控制面会存下 Profile 的改动；没存成的那份只在这台 orb 上
		if m := r.wsMarker(d); m.ProfileID != "" && m.Dirty && m.access() == apigen.BrowserProfileAccessExclusive {
			req.Known = append(req.Known, fsarchive.Issue{Path: filepath.Join(r.home, d, "profile"), Reason: fsarchive.ReasonProfileUnsaved})
		}
	}
	if !r.wsLock(w, httpReq) {
		return
	}
	defer r.wsArchiveMu.Unlock()
	// 扫描之前、由 orbd 自己建：扫描之后才建会改动上级目录，被比对当成有变化；由 root 助手建则属主不对
	if err := os.MkdirAll(filepath.Dir(req.State), 0o755); err != nil {
		writeErr(w, err)
		return
	}
	r.wsFailure.Store(nil)
	r.wsFrozen.Store(req.Freeze)

	ctx, cancel := context.WithCancel(httpReq.Context())
	defer cancel()
	pr, pw := io.Pipe()
	done := make(chan error, 1)
	go func() {
		err := r.wsRun(ctx, req, nil, pw)
		_ = pw.CloseWithError(err)
		done <- err
	}()
	defer func() { _ = pr.Close() }()
	br := bufio.NewReaderSize(pr, 1<<20)
	line, err := br.ReadBytes('\n')
	var rep fsarchive.Report
	if err == nil {
		err = json.Unmarshal(line, &rep)
	}
	if err != nil {
		r.log.Warn("workspace/export failed", "err", err)
		writeErr(w, errf(http.StatusInternalServerError, "failed", "%v", err))
		return
	}
	if rep.IssueCount == 0 {
		for _, p := range r.keepBeforeArchive(httpReq.Context()) {
			rep.Issues = append(rep.Issues, fsarchive.Issue{Path: filepath.Join(r.ompAgentDir(), filepath.FromSlash(p)), Reason: fsarchive.ReasonConfigUnsaved})
			rep.IssueCount++
		}
	}
	if rep.IssueCount > 0 {
		out := wsReport(rep)
		out.Code, out.Message = new("workspace_incomplete"), new("some content cannot be saved")
		writeJSON(w, http.StatusConflict, out)
		return
	}
	w.Header().Set("Content-Type", "application/x-tar")
	w.Header().Set(wsBytesHeader, strconv.FormatInt(rep.Bytes, 10))
	w.WriteHeader(http.StatusOK)
	_, err = io.Copy(w, br)
	if err == nil {
		err = <-done
	}
	if err != nil {
		r.log.Warn("workspace/export: aborted", "err", err)
		r.wsFailure.Store(fsarchive.AsFailure(err))
		panic(http.ErrAbortHandler) // 应答头已发出：断开连接，不让半份归档看起来正常结束
	}
}

// handleWorkspaceExportFailure 回答上一次 export 中途失败的原因。
func (r *Runtime) handleWorkspaceExportFailure(w http.ResponseWriter, _ *http.Request) {
	f := r.wsFailure.Load()
	if f == nil {
		writeErr(w, errf(http.StatusNotFound, "not_found", "the last export did not fail"))
		return
	}
	writeJSON(w, http.StatusOK, f)
}

func (r *Runtime) handleWorkspaceCheck(w http.ResponseWriter, httpReq *http.Request) {
	if !r.wsLock(w, httpReq) {
		return
	}
	defer r.wsArchiveMu.Unlock()
	var out bytes.Buffer
	var rep fsarchive.Report
	err := r.wsRun(httpReq.Context(), r.wsRequest("check"), nil, &out)
	if err == nil {
		err = json.Unmarshal(out.Bytes(), &rep)
	}
	if err != nil {
		writeErr(w, errf(http.StatusInternalServerError, "failed", "%v", err))
		return
	}
	writeJSON(w, http.StatusOK, wsReport(rep))
}

func (r *Runtime) handleWorkspaceImport(w http.ResponseWriter, httpReq *http.Request) {
	if !r.wsLock(w, httpReq) {
		return
	}
	defer r.wsArchiveMu.Unlock()
	var res apigen.WorkspaceImportResult
	q := httpReq.URL.Query()
	var need fsarchive.Need
	need.Bytes, _ = strconv.ParseInt(q.Get("bytes"), 10, 64)
	need.Entries, _ = strconv.ParseInt(q.Get("entries"), 10, 64)
	reserve, _ := strconv.ParseInt(q.Get("reserve"), 10, 64)
	err := fsarchive.CheckRoom(r.home, need, reserve)
	if err == nil {
		switch v := q.Get("version"); v {
		case "", "1":
			res, err = r.wsImportV1(httpReq.Context(), httpReq.Body)
		case "2":
			res, err = r.wsImport(httpReq.Context(), httpReq.Body, q.Get("check") == "1", reserve)
		default:
			err = badRequest("unsupported archive version %q", v)
		}
	}
	if err == nil && !r.cfg.Sandbox {
		res.MissingBlobs, err = r.wsMissingBlobs()
	}
	if err != nil {
		var f *fsarchive.Failure
		switch {
		case errors.As(err, &f) && f.Full == fsarchive.FullInodes:
			err = errf(http.StatusInsufficientStorage, "inodes_full", "%v", err)
		case f != nil && f.Full != "", errors.Is(err, syscall.ENOSPC):
			err = errf(http.StatusInsufficientStorage, "disk_full", "%v", err)
		case f != nil:
			err = errf(http.StatusInternalServerError, "failed", "%s", f.Message)
		}
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

// wsImport 放回一份完整归档（check 为真时只验收，见 fsarchive.Request.Check），再把 orbd 自己的状态接上：受管服务的登记、关联仓库的记录与浏览器数据的归属。
func (r *Runtime) wsImport(ctx context.Context, body io.Reader, check bool, reserve int64) (apigen.WorkspaceImportResult, error) {
	var res apigen.WorkspaceImportResult
	if !r.cfg.Sandbox { // 沙箱没有 setup 与关联仓库
		if err := r.acquireSetup(ctx); err != nil {
			return res, err
		}
		defer r.releaseSetup()
	}
	inputs := func() [32]byte {
		root := filepath.Join(r.home, "workspace", "repo")
		if !hasCheckout(root) {
			root = filepath.Dir(root)
		}
		return setupInputsDigest(root)
	}
	before := inputs()
	var out bytes.Buffer
	req := r.wsRequest("import")
	req.Check, req.Reserve = check, reserve
	if err := r.wsRun(ctx, req, body, &out); err != nil {
		return res, err
	}
	var got fsarchive.ImportResult
	if err := json.Unmarshal(out.Bytes(), &got); err != nil {
		return res, err
	}
	if got.Conflicts > 0 {
		res.Conflicts = &got.Conflicts
	}
	res.Files, res.Bytes, res.SetupInputsChanged = int(got.Files), got.Bytes, before != inputs()
	if r.cfg.Sandbox {
		return res, nil
	}
	if len(got.Linked) > 0 {
		if err := r.wsRecordLinked(got.Linked); err != nil {
			return res, err
		}
	}
	r.svc.mu.Lock()
	r.svc.loadState()
	r.svc.mu.Unlock()
	return res, r.wsAdoptProfiles()
}

// wsMissingBlobs 找出各线程的会话文件引用了、blobs 目录里却没有的附件：旧格式的归档不带 blobs，Core 遇到缺的只跳过，
// 模型从此看不到那张图。有缺的时建好目录，等控制面把自己的副本写进来。
func (r *Runtime) wsMissingBlobs() (map[string][]string, error) {
	dir := filepath.Join(r.ompAgentDir(), "blobs")
	out := map[string][]string{}
	des, err := os.ReadDir(r.threadsDir())
	if err != nil && !errors.Is(err, fs.ErrNotExist) {
		return nil, err
	}
	for _, de := range des {
		refs := map[string]bool{}
		err := filepath.WalkDir(filepath.Join(r.threadsDir(), de.Name()), func(p string, d fs.DirEntry, err error) error {
			if err != nil || !d.Type().IsRegular() || filepath.Ext(p) != ".jsonl" {
				return err
			}
			f, err := os.Open(p)
			if err != nil {
				return err
			}
			defer f.Close()
			return blobRefs(f, refs)
		})
		if err != nil {
			return nil, err
		}
		for _, sha := range slices.Sorted(maps.Keys(refs)) {
			if _, err := os.Stat(filepath.Join(dir, sha)); errors.Is(err, fs.ErrNotExist) {
				out[de.Name()] = append(out[de.Name()], sha)
			} else if err != nil {
				return nil, err
			}
		}
	}
	if len(out) == 0 {
		return nil, nil
	}
	return out, os.MkdirAll(dir, 0o755)
}

// blobRefs 收集会话文件里的附件引用：整个 JSON 字符串恰为 blob:sha256:<hex>。正文里提到同样文字的（引号被转义，或前后
// 还有别的字）不算。
func blobRefs(f io.Reader, out map[string]bool) error {
	const prefix = "blob:sha256:"
	br := bufio.NewReaderSize(f, 1<<16)
	var prev byte
	for {
		s, err := br.ReadSlice('"')
		if n := len(s); n > 1 {
			prev = s[n-2]
		}
		escaped := prev == '\\'
		if len(s) > 0 {
			prev = s[len(s)-1]
		}
		switch {
		case errors.Is(err, bufio.ErrBufferFull):
			continue
		case errors.Is(err, io.EOF):
			return nil
		case err != nil:
			return err
		}
		ref, _ := br.Peek(len(prefix) + 65)
		if escaped || len(ref) < len(prefix)+65 || !bytes.HasPrefix(ref, []byte(prefix)) || ref[len(ref)-1] != '"' {
			continue
		}
		if sha := string(ref[len(prefix) : len(ref)-1]); sha256Re.MatchString(sha) {
			out[sha] = true
		}
	}
}

// wsAdoptProfiles 把导入的浏览器数据记为这台 orb 的（无 Profile）：标记里是别的 orb 的数据会被当成残留删掉。
func (r *Runtime) wsAdoptProfiles() error {
	for _, d := range r.wsScreens() {
		if _, err := os.Stat(filepath.Join(r.home, d, "profile")); errors.Is(err, fs.ErrNotExist) {
			continue
		}
		m := profileMarker{OrbID: r.cfg.OrbID}
		if r.desk != nil && filepath.Base(d) == "desktop" {
			if err := r.desk.commitMarker(m, new(false)); err != nil {
				return err
			}
			continue
		}
		b, err := json.Marshal(m)
		if err != nil {
			return err
		}
		if err := writeFileAtomic(filepath.Join(r.home, d, "profile.json"), append(b, '\n'), 0o600); err != nil {
			return err
		}
	}
	return nil
}

// wsThaw 恢复保存时暂停的进程：保存取消或失败、orb 接着正常使用时（第一个 setup.run / resume.run）调用。
func (r *Runtime) wsThaw(ctx context.Context) {
	if !r.wsFrozen.CompareAndSwap(true, false) {
		return
	}
	if err := r.wsRun(ctx, r.wsRequest("thaw"), nil, io.Discard); err != nil {
		r.log.Warn("resume paused processes", "err", err)
	}
}
