package orbdrt

import (
	"bytes"
	"context"
	"errors"
	"io"
	"maps"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/gitdiff"
	"github.com/Lynricsy/Oryn/internal/procgroup"
)

// 改动接口（M3 计划 4.1）：orbd 直接跑 git。omp 自带的 get_git_changes 只有 HEAD↔工作区，无暂存与 commit 列表。

const (
	gitTimeout = 20 * time.Second
	// gitWaitDelay：git 组长退出 / 被杀后 Wait 等待后代关闭输出的上限。
	gitWaitDelay = 2 * time.Second
	// emptyTree 是空树对象（HEAD 未出生、根提交的父提交）。
	emptyTree = "4b825dc642cb6eb9a060e54bf8d69288fbee4904"
	// maxGitFiles 是 status 文件数上限；maxPatchBytes 是单文件 patch 上限；maxGitCommits 是 commits 上限。
	maxGitFiles   = 2000
	maxPatchBytes = 1 << 20
	maxGitCommits = 200
	// untrackedCountBytes：不超过它的未跟踪文本文件给出行数；untrackedDiffBytes：超过它的未跟踪文件 diff 为 large。
	untrackedCountBytes = 1 << 20
	untrackedDiffBytes  = 4 << 20
	// untrackedReadBudget 是一次 status 为数未跟踪文件行数 / 判断二进制而读取的总字节上限：单文件 1MiB × 2000 个
	// 意味着一次请求最多读 ~2GiB；预算用完后其余文件不给行数（同「过大」）。
	untrackedReadBudget = 32 << 20
	// maxGitOutput 是列举类 git 输出的读取上限（防止巨型仓库耗尽内存）。
	maxGitOutput = 64 << 20
	maxGitPaths  = 10000
	// maxStatusRuns 是同时在算的 status 数（不同仓库 / 参数）；同参数的并发请求合并成一次，不占额外名额。
	maxStatusRuns = 4
	// lightStatusTTL：轻量 status（后台改动提示）结果的复用时长。多个标签页 / 线程的提示检查会在同一次
	// 工作区活动后先后到达，复用避免重复跑 git；提示晚 2s 无妨。完整 status 只合并在途请求、不复用结果。
	lightStatusTTL = 2 * time.Second
)

var (
	commitRe = regexp.MustCompile(`^[0-9a-f]{7,40}$`)
	baseRe   = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._/-]{0,200}$`)
)

// gitResult 是一次 git 调用的结果；code 为退出码（被截断而杀掉时无意义）。
type gitResult struct {
	out       []byte
	truncated bool
	code      int
	stderr    string
}

// git 在 dir 中执行 git（20s 超时），stdout 至多读 limit 字节，超出即杀掉整个进程组并置 truncated。
// 只有无法启动、超时或被信号杀死（且非截断）时返回错误；非零退出码由调用方按 code 判断。
func (r *Runtime) git(ctx context.Context, dir string, stdin []byte, limit int, args ...string) (gitResult, error) {
	return r.gitWithEnv(ctx, dir, nil, stdin, limit, args...)
}

// gitWithEnv 同 git，extra 里的环境变量（如临时索引）只对本次命令生效，不影响并发的普通 Git 请求。
func (r *Runtime) gitWithEnv(ctx context.Context, dir string, extra map[string]string, stdin []byte, limit int, args ...string) (gitResult, error) {
	ctx, cancel := context.WithTimeout(ctx, gitTimeout)
	defer cancel()
	full := append([]string{
		"-C", dir,
		"-c", "core.quotepath=off", "-c", "color.ui=false",
		"-c", "diff.noprefix=false", "-c", "diff.mnemonicPrefix=false",
	}, args...)
	cmd := r.bins.command(ctx, "git", full...)
	cmd.WaitDelay = gitWaitDelay
	env := r.baseEnv()
	env["GIT_OPTIONAL_LOCKS"] = "0"
	maps.Copy(env, extra)
	env["GIT_TERMINAL_PROMPT"] = "0"
	env["LC_ALL"] = "C"
	cmd.Env = envList(env)
	if stdin != nil {
		cmd.Stdin = bytes.NewReader(stdin)
	}
	var stderr tailBuffer
	cmd.Stderr = &stderr
	pipe, err := cmd.StdoutPipe()
	if err != nil {
		return gitResult{}, err
	}
	group, err := procgroup.Start(cmd)
	if err != nil {
		return gitResult{}, err
	}
	out, rerr := io.ReadAll(io.LimitReader(pipe, int64(limit)+1))
	res := gitResult{out: out}
	if len(out) > limit {
		res.out, res.truncated = out[:limit], true
		_ = group.Kill()
		_, _ = io.Copy(io.Discard, pipe)
	}
	werr := group.WaitKeepDescendants(cmd)
	res.stderr = stderr.String()
	if ctx.Err() != nil && !res.truncated {
		return res, errf(http.StatusInternalServerError, "git_failed", "git %s timed out", args[0])
	}
	if rerr != nil && !res.truncated {
		return res, rerr
	}
	var ee *exec.ExitError
	switch {
	case werr == nil:
	case errors.As(werr, &ee):
		res.code = ee.ExitCode()
		if res.code < 0 && !res.truncated {
			return res, errf(http.StatusInternalServerError, "git_failed", "git %s: %v", args[0], werr)
		}
	case !res.truncated:
		return res, werr
	}
	return res, nil
}

// gitOK 执行 git 并要求退出码 0；失败映射为 git_busy（index.lock）或 git_failed（附 stderr 尾部）。
func (r *Runtime) gitOK(ctx context.Context, dir string, stdin []byte, limit int, args ...string) ([]byte, bool, error) {
	res, err := r.git(ctx, dir, stdin, limit, args...)
	if err != nil {
		return nil, false, err
	}
	if res.code != 0 && !res.truncated {
		return nil, false, gitFailure(args[0], res)
	}
	return res.out, res.truncated, nil
}

func gitFailure(op string, res gitResult) *apiError {
	msg := strings.TrimSpace(res.stderr)
	if strings.Contains(msg, "index.lock") {
		return errf(http.StatusConflict, "git_busy", "%s", msg)
	}
	return errf(http.StatusInternalServerError, "git_failed", "git %s exited %d: %s", op, res.code, msg)
}

// tailBuffer 只保留最后 4KiB（stderr 尾部）。
type tailBuffer struct{ b []byte }

func (t *tailBuffer) Write(p []byte) (int, error) {
	t.b = append(t.b, p...)
	if len(t.b) > 4<<10 {
		t.b = append(t.b[:0:0], t.b[len(t.b)-4<<10:]...)
	}
	return len(p), nil
}

func (t *tailBuffer) String() string { return string(t.b) }

// revParse 解析一个修订为完整 sha；不存在时返回空串。
func (r *Runtime) revParse(ctx context.Context, top, rev string) (string, error) {
	res, err := r.git(ctx, top, nil, 4<<10, "rev-parse", "--verify", "--quiet", "--end-of-options", rev)
	if err != nil {
		return "", err
	}
	if res.code != 0 {
		return "", nil
	}
	return strings.TrimSpace(string(res.out)), nil
}

// ---- 参数校验 ----

// validRelPath：仓库内相对路径；拒绝空串、NUL、绝对路径与 `..` 段。
func validRelPath(p string) bool {
	if p == "" || strings.ContainsRune(p, 0) || filepath.IsAbs(p) {
		return false
	}
	if slices.Contains(strings.Split(p, "/"), "..") {
		return false
	}
	return filepath.Clean(p) != "."
}

func literal(p string) string { return ":(literal)" + p }

func validBase(b string) bool { return baseRe.MatchString(b) && !strings.Contains(b, "..") }

// gitQuery 是 status / diff 共用的查询参数。mount（M53）指 $HOME/workspace/linked/<mount>，与 root 互斥。
type gitQuery struct {
	root, mount, scope, commit, base string
}

func parseGitQuery(q url.Values) (gitQuery, error) {
	g := gitQuery{root: q.Get("root"), mount: q.Get("mount"), scope: q.Get("scope"), commit: q.Get("commit"), base: q.Get("base")}
	if g.scope == "" {
		g.scope = string(apigen.All)
	}
	switch apigen.GitScope(g.scope) {
	case apigen.All, apigen.Uncommitted, apigen.Commit:
	default:
		return g, badRequest("invalid scope %q", g.scope)
	}
	if g.commit != "" && !commitRe.MatchString(g.commit) {
		return g, badRequest("invalid commit %q", g.commit)
	}
	if g.scope == string(apigen.Commit) && g.commit == "" {
		return g, badRequest("scope=commit requires commit")
	}
	if g.base != "" && !validBase(g.base) {
		return g, badRequest("invalid base %q", g.base)
	}
	return g, nil
}

// ---- 仓库定位 ----

// repoLoc 是一次请求定位到的仓库；top 为空表示 root 不在仓库内。
type repoLoc struct {
	rootAbs, rootReal string
	top               string
}

// locateRepo 解析 root（缺省工作目录 workdir）并找到仓库顶层；root 须在 scopeRoot（见 scope）之下，
// 顶层不在 scopeRoot 之下时视为不在仓库内。mount（M53）非空时根是关联仓库目录 $HOME/workspace/linked/<mount>，
// 与 root 同时给出回 400；目录不存在时与「不在仓库内」相同。
func (r *Runtime) locateRepo(ctx context.Context, scopeRoot, workdir, root, mount string) (repoLoc, error) {
	explicit := root != ""
	if mount != "" {
		if explicit {
			return repoLoc{}, badRequest("root and mount are mutually exclusive")
		}
		if root = r.linkedMountDir(mount); root == "" {
			return repoLoc{}, badRequest("invalid mount %q", mount)
		}
	}
	if root == "" {
		root = workdir
	}
	abs, real, err := r.userPath(scopeRoot, root, true)
	if err != nil {
		return repoLoc{}, err
	}
	loc := repoLoc{rootAbs: abs, rootReal: real}
	st, err := os.Stat(real)
	switch {
	case err != nil && !explicit:
		return loc, nil
	case err != nil:
		return repoLoc{}, fsError(err)
	case !st.IsDir():
		return repoLoc{}, errf(http.StatusConflict, "not_a_directory", "%s is not a directory", abs)
	}
	res, err := r.git(ctx, real, nil, 64<<10, "rev-parse", "--show-toplevel")
	if err != nil {
		return repoLoc{}, err
	}
	if res.code != 0 {
		return loc, nil
	}
	top := strings.TrimSpace(string(res.out))
	if realTop, err := filepath.EvalSymlinks(top); err != nil {
		return loc, nil
	} else if _, ok := relTo(scopeRoot, realTop); !ok {
		return loc, nil
	}
	loc.top = top
	return loc, nil
}

func (r *Runtime) requireRepo(ctx context.Context, scopeRoot, workdir, root, mount string) (string, error) {
	loc, err := r.locateRepo(ctx, scopeRoot, workdir, root, mount)
	if err != nil {
		return "", err
	}
	if loc.top == "" {
		return "", errf(http.StatusConflict, "not_a_repo", "%s is not inside a git repository", loc.rootAbs)
	}
	return loc.top, nil
}

// candidates 返回 root 下一层含 `.git` 的子目录（绝对路径，≤20）。
func candidates(loc repoLoc) []string {
	des, err := os.ReadDir(loc.rootReal)
	if err != nil {
		return nil
	}
	var out []string
	for _, de := range des {
		if !de.IsDir() {
			continue
		}
		if _, err := os.Lstat(filepath.Join(loc.rootReal, de.Name(), ".git")); err == nil {
			out = append(out, filepath.Join(loc.rootAbs, de.Name()))
			if len(out) == 20 {
				break
			}
		}
	}
	return out
}

// ---- 基线与范围 ----

// resolveBase 按 base 参数 → origin/HEAD → main / master 的顺序确定基线名，再取
// refs/remotes/origin/<name>、refs/heads/<name> 中先能解析者；HEAD 未出生或都解析不到时返回 nil。
func (r *Runtime) resolveBase(ctx context.Context, top, name, head string) (*apigen.GitBase, error) {
	if head == "" {
		return nil, nil
	}
	refs := func(n string) []string { return []string{"refs/remotes/origin/" + n, "refs/heads/" + n} }
	var pickedRef, pickedSHA string
	if name == "" {
		res, err := r.git(ctx, top, nil, 4<<10, "symbolic-ref", "--quiet", "--short", "refs/remotes/origin/HEAD")
		if err != nil {
			return nil, err
		}
		if res.code == 0 {
			name = strings.TrimPrefix(strings.TrimSpace(string(res.out)), "origin/")
		}
	}
	if name == "" {
		// 单次 for-each-ref 批量探测 main / master 候选引用，消除最多 4 次串行 rev-parse 进程派生。
		res, err := r.git(ctx, top, nil, 8<<10, "for-each-ref", "--format=%(refname) %(objecttype) %(objectname)",
			"refs/remotes/origin/main", "refs/heads/main", "refs/remotes/origin/master", "refs/heads/master")
		if err != nil {
			return nil, err
		}
		found := map[string]string{}
		if res.code == 0 {
			for line := range strings.SplitSeq(strings.TrimSpace(string(res.out)), "\n") {
				parts := strings.Fields(line)
				if len(parts) == 3 && parts[1] == "commit" {
					found[parts[0]] = parts[2]
				}
			}
		}
	pick:
		for _, n := range []string{"main", "master"} {
			for _, ref := range refs(n) {
				if sha := found[ref]; sha != "" {
					name, pickedRef, pickedSHA = n, ref, sha
					break pick
				}
			}
		}
	}
	if name == "" {
		return nil, nil
	}
	if pickedRef != "" && pickedSHA != "" {
		return r.buildGitBase(ctx, top, name, pickedRef, pickedSHA)
	}
	for _, ref := range refs(name) {
		sha, err := r.revParse(ctx, top, ref+"^{commit}")
		if err != nil {
			return nil, err
		}
		if sha == "" {
			continue
		}
		return r.buildGitBase(ctx, top, name, ref, sha)
	}
	return nil, nil
}

func (r *Runtime) buildGitBase(ctx context.Context, top, name, ref, sha string) (*apigen.GitBase, error) {
	b := &apigen.GitBase{Name: name, Ref: ref, MergeBase: sha}
	res, err := r.git(ctx, top, nil, 4<<10, "merge-base", "HEAD", ref)
	if err != nil {
		return nil, err
	}
	if mb := strings.TrimSpace(string(res.out)); res.code == 0 && mb != "" {
		b.MergeBase = mb
	} else {
		// 浅克隆 / 无共同祖先：用基线引用本身。
		b.Approximate = true
	}
	return b, nil
}

// gitRange 是一次比较的两端；worktree 表示 to 为工作区（此时 to 为空）。
type gitRange struct {
	from, to string
	worktree bool
}

func (g gitRange) args() []string {
	if g.worktree {
		return []string{g.from}
	}
	return []string{g.from, g.to}
}

// repoState 汇集一次请求解析出的 HEAD、分支、基线与比较范围。
type repoState struct {
	head, branch string
	base         *apigen.GitBase
	rng          gitRange
}

func (r *Runtime) repoState(ctx context.Context, top string, q gitQuery) (repoState, error) {
	var s repoState
	var err error
	if s.head, err = r.revParse(ctx, top, "HEAD^{commit}"); err != nil {
		return s, err
	}
	res, err := r.git(ctx, top, nil, 4<<10, "symbolic-ref", "--quiet", "--short", "HEAD")
	if err != nil {
		return s, err
	}
	if res.code == 0 {
		s.branch = strings.TrimSpace(string(res.out))
	}
	if s.base, err = r.resolveBase(ctx, top, q.base, s.head); err != nil {
		return s, err
	}
	switch apigen.GitScope(q.scope) {
	case apigen.Commit:
		sha, err := r.revParse(ctx, top, q.commit+"^{commit}")
		if err != nil {
			return s, err
		}
		if sha == "" {
			return s, errf(http.StatusNotFound, "not_found", "commit %s not found", q.commit)
		}
		parent, err := r.revParse(ctx, top, sha+"^1")
		if err != nil {
			return s, err
		}
		if parent == "" {
			parent = emptyTree
		}
		s.rng = gitRange{from: parent, to: sha}
	case apigen.All:
		if s.base != nil {
			s.rng = gitRange{from: s.base.MergeBase, worktree: true}
			break
		}
		fallthrough
	default: // uncommitted
		from := s.head
		if from == "" {
			from = emptyTree
		}
		s.rng = gitRange{from: from, worktree: true}
	}
	return s, nil
}

// ---- status ----

func (r *Runtime) handleGitStatus(w http.ResponseWriter, req *http.Request) {
	q, err := parseGitQuery(req.URL.Query())
	if err != nil {
		writeErr(w, err)
		return
	}
	light, err := parseBoolQuery(req, "light")
	if err != nil {
		writeErr(w, err)
		return
	}
	scopeRoot, wd, err := r.scope(req)
	if err != nil {
		writeErr(w, err)
		return
	}
	key := strings.Join([]string{scopeRoot, wd, q.root, q.mount, q.scope, q.commit, q.base, strconv.FormatBool(light)}, "\x00")
	res, err := r.gitStatus.do(req.Context(), key, light, func(ctx context.Context) (apigen.GitStatus, error) {
		return r.gitStatusOf(ctx, scopeRoot, wd, q, light)
	})
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

// parseBoolQuery 解析可选的布尔查询参数（`1` / `true` / `0` / `false`，缺省为假）。
func parseBoolQuery(req *http.Request, name string) (bool, error) {
	v := req.URL.Query().Get(name)
	if v == "" {
		return false, nil
	}
	b, err := strconv.ParseBool(v)
	if err != nil {
		return false, badRequest("invalid %s %q", name, v)
	}
	return b, nil
}

// gitStatusOf 计算一次 status。light 为真时是后台改动提示用的轻量版：不做重命名检测（免去对增删文件两两比对
// 内容），不读未跟踪文件（不给行数，binary 恒为假）；已跟踪文件的增删行数照给，提示仍能发现已改文件的再次修改。
func (r *Runtime) gitStatusOf(ctx context.Context, scopeRoot, wd string, q gitQuery, light bool) (apigen.GitStatus, error) {
	loc, err := r.locateRepo(ctx, scopeRoot, wd, q.root, q.mount)
	if err != nil {
		return apigen.GitStatus{}, err
	}
	if loc.top == "" {
		return apigen.GitStatus{
			Repo: false, Scope: apigen.GitScope(q.scope), Files: []apigen.GitFileChange{}, Candidates: candidates(loc),
		}, nil
	}
	st, err := r.repoState(ctx, loc.top, q)
	if err != nil {
		return apigen.GitStatus{}, err
	}
	files, truncated, err := r.changedFiles(ctx, loc.top, st.rng, light, maxGitFiles)
	if err != nil {
		return apigen.GitStatus{}, err
	}
	root := wirePath(loc.top)
	res := apigen.GitStatus{
		Repo: true, Root: &root, Base: st.base, Scope: apigen.GitScope(q.scope), Files: files, Truncated: truncated,
	}
	if st.branch != "" {
		res.Branch = &st.branch
	}
	if st.head != "" {
		res.Head = &st.head
	}
	return res, nil
}

// gitStatusFlights 合并同参数的并发 /git/status（Web 的多个标签页、线程与面板会在同一次工作区活动后一齐来查），
// 并以 maxStatusRuns 限制同时在算的份数。计算脱离单个请求运行，全部等待者都离开后才取消；暂存 / 取消暂存后
// invalidate 换代，之后的请求不会拿到操作之前开始的结果。零值可用。
type gitStatusFlights struct {
	mu      sync.Mutex
	gen     uint64
	flights map[string]*statusFlight
	sem     chan struct{}
}

type statusFlight struct {
	done    chan struct{}
	res     apigen.GitStatus
	err     error
	light   bool
	at      time.Time // 完成时间；在途时为零
	waiters int
	cancel  context.CancelFunc
}

// invalidate 让之后的请求不再加入或复用此前开始的计算。
func (f *gitStatusFlights) invalidate() {
	f.mu.Lock()
	f.gen++
	f.mu.Unlock()
}

// do 返回 key 对应的 status：有在途（或轻量且未过期）的同参数计算就等它，否则新起一份。
func (f *gitStatusFlights) do(ctx context.Context, key string, light bool, run func(context.Context) (apigen.GitStatus, error)) (apigen.GitStatus, error) {
	f.mu.Lock()
	if f.flights == nil {
		f.flights = map[string]*statusFlight{}
		f.sem = make(chan struct{}, maxStatusRuns)
	}
	now := time.Now()
	for k, fl := range f.flights {
		if !fl.at.IsZero() && now.Sub(fl.at) >= lightStatusTTL {
			delete(f.flights, k)
		}
	}
	k := strconv.FormatUint(f.gen, 10) + "\x00" + key
	fl := f.flights[k]
	if fl == nil {
		fctx, cancel := context.WithCancel(context.Background())
		fl = &statusFlight{done: make(chan struct{}), light: light, cancel: cancel}
		f.flights[k] = fl
		go f.run(fctx, k, fl, run)
	}
	fl.waiters++
	f.mu.Unlock()
	select {
	case <-fl.done:
		return fl.res, fl.err
	case <-ctx.Done():
		f.mu.Lock()
		if fl.waiters--; fl.waiters == 0 && fl.at.IsZero() {
			// 没人等了：取消在途的 git（整组杀掉），并且不让后来者加入一份已取消的计算
			fl.cancel()
			if f.flights[k] == fl {
				delete(f.flights, k)
			}
		}
		f.mu.Unlock()
		return apigen.GitStatus{}, ctx.Err()
	}
}

func (f *gitStatusFlights) run(ctx context.Context, k string, fl *statusFlight, run func(context.Context) (apigen.GitStatus, error)) {
	defer fl.cancel()
	select {
	case f.sem <- struct{}{}:
		fl.res, fl.err = run(ctx)
		<-f.sem
	case <-ctx.Done():
		fl.err = ctx.Err()
	}
	f.mu.Lock()
	fl.at = time.Now()
	if (fl.err != nil || !fl.light) && f.flights[k] == fl {
		delete(f.flights, k)
	}
	f.mu.Unlock()
	close(fl.done)
}

// changedFiles 计算范围内的文件改动；to 为工作区时并入未跟踪文件与暂存状态。light 见 gitStatusOf。
func (r *Runtime) changedFiles(ctx context.Context, top string, rng gitRange, light bool, limit int) ([]apigen.GitFileChange, bool, error) {
	renames := "-M"
	if light {
		renames = "--no-renames"
	}
	// 单次 --raw --numstat -z 替代原先的 --name-status + --numstat 两次完整 diff，省去重复的 -M 重命名检测。
	diffArgs := []string{"diff", "--no-ext-diff", renames, "--raw", "--numstat", "-z"}
	if !rng.worktree {
		diffArgs = append(diffArgs, "--no-abbrev")
	}
	diffArgs = append(diffArgs, rng.args()...)
	combined, truncated, err := r.gitOK(ctx, top, nil, maxGitOutput, append(diffArgs, "--")...)
	if err != nil {
		return nil, false, err
	}
	byPath, order := gitdiff.ParseRawNumstat(combined, len(rng.to))
	add := func(c *apigen.GitFileChange) {
		if _, ok := byPath[c.Path]; !ok {
			order = append(order, c.Path)
		}
		byPath[c.Path] = c
	}
	if rng.worktree {
		if err := r.mergeIndexState(ctx, top, light, byPath, add); err != nil {
			return nil, false, err
		}
		ut, err := r.untracked(ctx, top, limit+1-len(order), !light)
		if err != nil {
			return nil, false, err
		}
		truncated = truncated || ut.truncated
		for _, c := range ut.files {
			if _, ok := byPath[c.Path]; !ok {
				add(c)
			}
		}
	}
	slices.Sort(order)
	files := make([]apigen.GitFileChange, 0, min(len(order), limit))
	for _, p := range order {
		if len(files) == limit {
			truncated = true
			break
		}
		files = append(files, *byPath[p])
	}
	if rng.worktree && !light && len(files) > 0 {
		r.worktreeVersions(ctx, top, rng, files)
	}
	return files, truncated, nil
}

// mergeIndexState 以 `git status --porcelain=v2` 补上暂存状态：X≠. 且 Y=. → full；二者都≠. → partial；
// `u` 记录 → conflicted（不在列表中的冲突文件也加入）。净差异里没有、但索引或工作区相对 HEAD 有改动的文件
// （如暂存了修改、又把工作区改回 HEAD 的内容）同样加入，行数省略：它们仍有可撤销的暂存内容。
// light 时与 diff 一样不做重命名检测；否则沿用 git 的默认。
func (r *Runtime) mergeIndexState(ctx context.Context, top string, light bool, byPath map[string]*apigen.GitFileChange, add func(*apigen.GitFileChange)) error {
	args := []string{"status", "--porcelain=v2", "-z", "--untracked-files=no"}
	if light {
		args = append(args, "--no-renames")
	}
	out, _, err := r.gitOK(ctx, top, nil, maxGitOutput, args...)
	if err != nil {
		return err
	}
	toks := gitdiff.NULFields(out)
	for i := 0; i < len(toks); i++ {
		tok := toks[i]
		if len(tok) < 2 {
			continue
		}
		var path, xy, orig string
		conflicted := false
		switch tok[0] {
		case '1':
			f := strings.SplitN(tok, " ", 9)
			if len(f) != 9 {
				continue
			}
			xy, path = f[1], f[8]
		case '2':
			f := strings.SplitN(tok, " ", 10)
			i++ // 下一个字段是原路径
			if len(f) != 10 {
				continue
			}
			xy, path = f[1], f[9]
			if i < len(toks) {
				orig = toks[i]
			}
		case 'u':
			f := strings.SplitN(tok, " ", 11)
			if len(f) != 11 {
				continue
			}
			xy, path, conflicted = f[1], f[10], true
		default:
			continue
		}
		c := byPath[path]
		if conflicted {
			if c == nil {
				c = &apigen.GitFileChange{Path: path, Staged: apigen.GitFileChangeStagedNone}
				add(c)
			}
			c.Status = apigen.GitFileChangeStatusConflicted
			continue
		}
		if len(xy) != 2 {
			continue
		}
		x, y := xy[0], xy[1]
		if c == nil {
			code := x
			if code == '.' {
				code = y
			}
			c = &apigen.GitFileChange{Path: path, Staged: apigen.GitFileChangeStagedNone, Status: gitdiff.Status(code)}
			if orig != "" && orig != path {
				c.OldPath = &orig
			}
			add(c)
		}
		switch {
		case x != '.' && y == '.':
			c.Staged = apigen.GitFileChangeStagedFull
		case x != '.' && y != '.':
			c.Staged = apigen.GitFileChangeStagedPartial
		}
	}
	return nil
}

type untrackedList struct {
	files     []*apigen.GitFileChange
	truncated bool
}

// untracked 列出至多 max 个未跟踪文件（遵守 .gitignore）。count 为真时 ≤1MiB 的文本文件给出行数、较大的
// 文件嗅探是否二进制，读取总量受 untrackedReadBudget 限制（用完后其余文件只列路径），每个文件前检查 ctx；
// count 为假时完全不读文件内容。
func (r *Runtime) untracked(ctx context.Context, top string, max int, count bool) (untrackedList, error) {
	var res untrackedList
	out, truncated, err := r.gitOK(ctx, top, nil, maxGitOutput, "ls-files", "--others", "--exclude-standard", "-z")
	if err != nil {
		return res, err
	}
	res.truncated = truncated
	budget := int64(untrackedReadBudget)
	for _, p := range gitdiff.NULFields(out) {
		if len(res.files) >= max {
			res.truncated = true
			break
		}
		c := &apigen.GitFileChange{Path: p, Status: apigen.GitFileChangeStatusUntracked, Staged: apigen.GitFileChangeStagedNone}
		res.files = append(res.files, c)
		if !count || budget <= 0 {
			continue
		}
		if err := ctx.Err(); err != nil {
			return res, err
		}
		abs := filepath.Join(top, p)
		fi, err := os.Lstat(abs)
		if err != nil || !fi.Mode().IsRegular() {
			continue
		}
		if fi.Size() > untrackedCountBytes || fi.Size() > budget {
			if budget < textSniffBytes {
				budget = 0
				continue
			}
			budget -= textSniffBytes
			if bin, err := hasNUL(abs); err == nil {
				c.Binary = bin
			}
			continue
		}
		budget -= fi.Size()
		b, err := readAtMost(abs, fi.Size())
		if err != nil {
			continue
		}
		if bytes.IndexByte(b, 0) >= 0 {
			c.Binary = true
			continue
		}
		n := bytes.Count(b, []byte{'\n'})
		if len(b) > 0 && b[len(b)-1] != '\n' {
			n++
		}
		c.Additions, c.Deletions = &n, new(0)
	}
	return res, nil
}

// readAtMost 读取文件的前 limit 字节；文件在 Lstat 之后变大时也不会多读。
func readAtMost(path string, limit int64) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return io.ReadAll(io.LimitReader(f, limit))
}

// hasNUL 报告文件前 8KiB 是否含 NUL（git 判断二进制的同一启发式）。
func hasNUL(path string) (bool, error) {
	f, err := os.Open(path)
	if err != nil {
		return false, err
	}
	defer f.Close()
	buf := make([]byte, textSniffBytes)
	n, err := io.ReadFull(f, buf)
	if err != nil && !errors.Is(err, io.ErrUnexpectedEOF) && !errors.Is(err, io.EOF) {
		return false, err
	}
	return bytes.IndexByte(buf[:n], 0) >= 0, nil
}

// ---- diff ----

// DiffNoFollowHeader 是 git/diff 的每个应答（含错误）都带的响应头（值为 1）：表示这个 orbd 不会跟随未跟踪的符号链接去读
// 链接目标。更早的 orbd 会，所以控制面给只能看工作目录的调用方（Space 协调者）取 diff 时，没有这个头的应答一律不用。
const DiffNoFollowHeader = "X-Oryn-Diff-Nofollow"

type gitDiffOptions struct {
	path, oldPath, unified string
}

// 快照还可省略 path 列举文件，其他路径规则和上下文限制与普通 diff 相同。
func parseDiffOptions(q url.Values, allowList bool) (gitDiffOptions, error) {
	d := gitDiffOptions{path: q.Get("path"), oldPath: q.Get("oldPath"), unified: "-U3"}
	if (!allowList || q.Has("path") || q.Has("oldPath")) && !validRelPath(d.path) {
		return d, badPath("invalid path %q", d.path)
	}
	if d.oldPath != "" && !validRelPath(d.oldPath) {
		return d, badPath("invalid oldPath %q", d.oldPath)
	}
	if q.Has("context") {
		n, err := strconv.Atoi(q.Get("context"))
		if err != nil || len(q["context"]) != 1 || n < 0 || n > 200 {
			return d, badRequest("context must be an integer between 0 and 200")
		}
		d.unified = "-U" + strconv.Itoa(n)
	}
	return d, nil
}

func (r *Runtime) handleGitDiff(w http.ResponseWriter, req *http.Request) {
	w.Header().Set(DiffNoFollowHeader, "1")
	query := req.URL.Query()
	q, err := parseGitQuery(query)
	if err != nil {
		writeErr(w, err)
		return
	}
	opts, err := parseDiffOptions(query, false)
	if err != nil {
		writeErr(w, err)
		return
	}
	ctx := req.Context()
	scopeRoot, wd, err := r.scope(req)
	if err != nil {
		writeErr(w, err)
		return
	}
	top, err := r.requireRepo(ctx, scopeRoot, wd, q.root, q.mount)
	if err != nil {
		writeErr(w, err)
		return
	}
	st, err := r.repoState(ctx, top, q)
	if err != nil {
		writeErr(w, err)
		return
	}
	res, err := r.fileDiff(ctx, top, st, opts)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

// fileDiff 共用工作区、提交与快照的单文件比较；只有工作区范围才读取真实索引和文件。
func (r *Runtime) fileDiff(ctx context.Context, top string, st repoState, opts gitDiffOptions) (apigen.GitFileDiff, error) {
	path, oldPath := opts.path, opts.oldPath
	res := apigen.GitFileDiff{Path: path, Kind: apigen.Text}
	if oldPath != "" {
		res.OldPath = &oldPath
	}
	var out []byte
	var truncated bool
	var err error
	untracked := false
	var before os.FileInfo
	if st.rng.worktree {
		// 只为 git 可见的文件提供版本，不读取被忽略的路径或 .git 内部文件。
		ls, _, err := r.gitOK(ctx, top, nil, 64<<10, "ls-files", "-t", "--cached", "--others", "--exclude-standard", "-z", "--", literal(path))
		if err != nil {
			return res, err
		}
		for _, record := range gitdiff.NULFields(ls) {
			if len(record) > 2 && record[2:] == path {
				untracked = record[0] == '?'
				before, err = os.Lstat(filepath.Join(top, path))
				if err != nil && untracked {
					return res, err
				}
				break
			}
		}
	}
	if untracked && before.Size() > untrackedDiffBytes {
		res.Kind = apigen.Large
	} else if untracked && before.Mode()&os.ModeSymlink != 0 {
		if out, truncated, err = r.untrackedLinkPatch(ctx, top, path, opts.unified); err != nil {
			return res, err
		}
	} else if untracked {
		gr, err := r.git(ctx, top, nil, maxPatchBytes, "diff", "--no-index", "--no-ext-diff", opts.unified, "--", "/dev/null", path)
		if err != nil {
			return res, err
		}
		if gr.code > 1 && !gr.truncated {
			return res, gitFailure("diff", gr)
		}
		out, truncated = gr.out, gr.truncated
	} else {
		args := append([]string{"diff", "--no-ext-diff", "-M", opts.unified}, st.rng.args()...)
		paths := []string{"--", literal(path)}
		if oldPath != "" && oldPath != path {
			paths = append(paths, literal(oldPath))
		}
		out, truncated, err = r.gitOK(ctx, top, nil, maxPatchBytes, append(args, paths...)...)
		if err != nil {
			return res, err
		}
		if st.rng.worktree && len(out) == 0 {
			// 净差异为空但索引与工作区各有改动（暂存后又把工作区改回）：依次给出暂存（HEAD→索引）与
			// 未暂存（索引→工作区）两段 patch，二者互相抵消；都为空时仍是空 patch。
			if out, truncated, err = r.indexPatches(ctx, top, st.head, opts.unified, paths); err != nil {
				return res, err
			}
		}
	}
	res.ContentVersion = r.diffVersion(ctx, top, st.rng, path, before)
	if truncated {
		out = gitdiff.CutTruncated(out)
		res.Truncated = true
	}
	if gitdiff.IsBinaryPatch(out) {
		res.Kind, res.Truncated = apigen.Binary, false
		out = nil
	}
	res.Patch = string(out)
	return res, nil
}

// untrackedLinkPatch 返回未跟踪的符号链接 path 的 patch：只有链接本身（新增、内容是目标路径）。不能交给
// `git diff --no-index`：链接指向目录时它改去比较「目录/null」，会读出仓库外的内容，也能看出那个目录在不在。这里在临时索引
// 里登记 path 再比较，git 按链接处理，不看目标；真实索引与对象库都不写。
func (r *Runtime) untrackedLinkPatch(ctx context.Context, top, path, unified string) ([]byte, bool, error) {
	if err := os.MkdirAll(r.tmpDir(), 0o700); err != nil {
		return nil, false, err
	}
	tmp, err := os.MkdirTemp(r.tmpDir(), "link-")
	if err != nil {
		return nil, false, err
	}
	defer os.RemoveAll(tmp)
	objects := filepath.Join(tmp, "objects")
	if err := os.Mkdir(objects, 0o700); err != nil { // 不存在时 git 不认这个仓库
		return nil, false, err
	}
	env := map[string]string{"GIT_INDEX_FILE": filepath.Join(tmp, "index"), "GIT_OBJECT_DIRECTORY": objects}
	run := func(args ...string) ([]byte, bool, error) {
		// 不触发仓库钩子；不受稀疏检出与 core.symlinks=false 影响
		args = append([]string{"-c", "core.hooksPath=/dev/null", "-c", "core.fsmonitor=false", "-c", "core.splitIndex=false",
			"-c", "core.sparseCheckout=false", "-c", "core.symlinks=true"}, args...)
		res, err := r.gitWithEnv(ctx, top, env, nil, maxPatchBytes, args...)
		if err != nil {
			return nil, false, err
		}
		if res.code != 0 && !res.truncated {
			return nil, false, gitFailure("diff", res)
		}
		return res.out, res.truncated, nil
	}
	if _, _, err := run("add", "--intent-to-add", "--", literal(path)); err != nil {
		return nil, false, err
	}
	return run("diff", "--no-ext-diff", unified, "--", literal(path))
}

// indexPatches 返回 path 的暂存 patch（HEAD→索引，HEAD 未出生时相对空树）与未暂存 patch（索引→工作区）
// 的拼接，总长受 maxPatchBytes 限制。
func (r *Runtime) indexPatches(ctx context.Context, top, head, unified string, paths []string) ([]byte, bool, error) {
	if head == "" {
		head = emptyTree
	}
	staged, truncated, err := r.gitOK(ctx, top, nil, maxPatchBytes, append([]string{"diff", "--no-ext-diff", "-M", unified, "--cached", head}, paths...)...)
	if err != nil || truncated {
		return staged, truncated, err
	}
	unstaged, truncated, err := r.gitOK(ctx, top, nil, maxPatchBytes-len(staged), append([]string{"diff", "--no-ext-diff", "-M", unified}, paths...)...)
	if err != nil {
		return nil, false, err
	}
	return append(staged, unstaged...), truncated, nil
}

// ---- commits ----

func (r *Runtime) handleGitCommits(w http.ResponseWriter, req *http.Request) {
	q := req.URL.Query()
	limit := 100
	if v := q.Get("limit"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n <= 0 {
			writeErr(w, badRequest("invalid limit %q", v))
			return
		}
		limit = min(n, maxGitCommits)
	}
	base := q.Get("base")
	if base != "" && !validBase(base) {
		writeErr(w, badRequest("invalid base %q", base))
		return
	}
	ctx := req.Context()
	scopeRoot, wd, err := r.scope(req)
	if err != nil {
		writeErr(w, err)
		return
	}
	top, err := r.requireRepo(ctx, scopeRoot, wd, q.Get("root"), q.Get("mount"))
	if err != nil {
		writeErr(w, err)
		return
	}
	res := apigen.GitCommitList{Commits: []apigen.GitCommit{}}
	head, err := r.revParse(ctx, top, "HEAD^{commit}")
	if err != nil {
		writeErr(w, err)
		return
	}
	if head == "" {
		writeJSON(w, http.StatusOK, res)
		return
	}
	b, err := r.resolveBase(ctx, top, base, head)
	if err != nil {
		writeErr(w, err)
		return
	}
	rev := "HEAD"
	if b != nil {
		rev = b.MergeBase + "..HEAD"
	}
	out, _, err := r.gitOK(ctx, top, nil, maxGitOutput,
		"log", "--format=%H%x1f%h%x1f%an%x1f%ae%x1f%at%x1f%s%x1e", "-n", strconv.Itoa(limit+1), rev, "--")
	if err != nil {
		writeErr(w, err)
		return
	}
	for rec := range strings.SplitSeq(string(out), "\x1e") {
		f := strings.Split(strings.TrimLeft(rec, "\n"), "\x1f")
		if len(f) != 6 {
			continue
		}
		if len(res.Commits) == limit {
			res.Truncated = true
			break
		}
		at, _ := strconv.ParseInt(f[4], 10, 64)
		res.Commits = append(res.Commits, apigen.GitCommit{
			Sha: f[0], ShortSha: f[1], AuthorName: f[2], AuthorEmail: f[3], TS: at * 1000, Subject: f[5],
		})
	}
	writeJSON(w, http.StatusOK, res)
}

// ---- stage / unstage ----

func (r *Runtime) readGitPaths(w http.ResponseWriter, req *http.Request) (string, []byte, error) {
	var body apigen.GitPathsRequest
	if err := readJSON(w, req, &body); err != nil {
		return "", nil, err
	}
	if len(body.Paths) == 0 {
		return "", nil, badRequest("paths must not be empty")
	}
	if len(body.Paths) > maxGitPaths {
		return "", nil, badRequest("too many paths (max %d)", maxGitPaths)
	}
	var spec bytes.Buffer
	for _, p := range body.Paths {
		if !validRelPath(p) {
			return "", nil, badPath("invalid path %q", p)
		}
		spec.WriteString(literal(p))
		spec.WriteByte(0)
	}
	var root, mount string
	if body.Root != nil {
		root = *body.Root
	}
	if body.Mount != nil {
		mount = *body.Mount
	}
	scopeRoot, wd, err := r.scope(req)
	if err != nil {
		return "", nil, err
	}
	top, err := r.requireRepo(req.Context(), scopeRoot, wd, root, mount)
	if err != nil {
		return "", nil, err
	}
	return top, spec.Bytes(), nil
}

func (r *Runtime) handleGitStage(w http.ResponseWriter, req *http.Request) {
	top, spec, err := r.readGitPaths(w, req)
	if err != nil {
		writeErr(w, err)
		return
	}
	_, _, err = r.gitOK(req.Context(), top, spec, 64<<10, "add", "-A", "--pathspec-from-file=-", "--pathspec-file-nul")
	// 暂存区可能已变（失败也可能做了一部分）：之后的 status 不能沿用操作前开始的计算
	r.gitStatus.invalidate()
	if err != nil {
		writeErr(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}

func (r *Runtime) handleGitUnstage(w http.ResponseWriter, req *http.Request) {
	top, spec, err := r.readGitPaths(w, req)
	if err != nil {
		writeErr(w, err)
		return
	}
	ctx := req.Context()
	head, err := r.revParse(ctx, top, "HEAD^{commit}")
	if err != nil {
		writeErr(w, err)
		return
	}
	args := []string{"reset", "-q", "HEAD", "--pathspec-from-file=-", "--pathspec-file-nul"}
	if head == "" {
		args = []string{"rm", "-r", "-q", "--cached", "--ignore-unmatch", "--pathspec-from-file=-", "--pathspec-file-nul"}
	}
	_, _, err = r.gitOK(ctx, top, spec, 64<<10, args...)
	r.gitStatus.invalidate()
	if err != nil {
		writeErr(w, err)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
