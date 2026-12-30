package orbdrt

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/gitdiff"
	"github.com/Lynricsy/Oryn/internal/gitindex"
	"github.com/Lynricsy/Oryn/internal/procgroup"
)

// sync 接口（M5 计划 4.3，docs/protocol.md「orbd 本机 API（sync 特性）」）：把工作区（含未跟踪、遵守 .gitignore）
// 写成一个以 HEAD 为父的悬空快照提交，再把本地没有的对象打成 git bundle 供 `oryn sync` 取回。
// 全程不碰真实 index、不跑钩子。
//
// `oryn sync` 镜像每隔几秒 prepare 一次，绝大多数轮次工作区没有变化，所以：
//   - 快照用 <git-dir> 下常驻的同步专用 index（不再每轮复制真实 index、用完删除）：它的 stat 缓存跨轮保留，
//     没变的文件只 stat 不读不 hash，write-tree 走 cache-tree，「无变化」一轮只剩目录遍历；
//   - 同一仓库并发的 prepare 合并成一批，共用一次快照（见 syncCoord）；
//   - 打包时 git 与 pack-objects 在独立进程组里，取消 / 超时 / 超限整组杀掉；bundle 边写边计字节，
//     半成品在失败时与启动时回收，全部 bundle 另有总字节预算。

const (
	// syncGitTimeout 是 sync 相关 git 调用的上限（首次 add -A 需要全量 hash，bundle 可能很大）。
	syncGitTimeout = 5 * time.Minute
	maxSyncHave    = 256
	maxSyncBundle  = 1 << 30
	// syncBundleBudget 是 tmp 下全部 sync bundle 的总字节上限（镜像在多台客户端 / 多个仓库并行时防写满盘）。
	syncBundleBudget = 2 << 30
	// syncBundleMinAge：为新 bundle 腾空间时不回收比它新的 bundle（客户端刚拿到 id、可能还没开始下载）。
	syncBundleMinAge = time.Minute
	// syncBundleTTL 之前的 sync-*.bundle 在下一次 prepare 时删除。
	syncBundleTTL = 10 * time.Minute
	// syncIndexName 是 <git-dir> 下同步专用 index 的文件名（跨轮保留）。
	syncIndexName = "oryn-sync-v2.index"
	// syncIndexLegacy 是旧版本的文件名：它的初值没有沿用真实 index 的 mtime，可能一直把某个改动当成没改，不再沿用。
	syncIndexLegacy = "oryn-sync.index"
	syncRefSnapshot = "refs/oryn/sync/snapshot"
	syncRefHead     = "refs/oryn/sync/head"
	// syncBundlePart 是打包中的临时文件后缀；syncBundleLock 是旧版本让 git 直接写最终路径时留下的锁文件后缀。
	syncBundlePart = ".part"
	syncBundleLock = ".lock"
)

var (
	fullShaRe  = regexp.MustCompile(`^[0-9a-f]{40}$`)
	bundleIDRe = regexp.MustCompile(`^[0-9a-f]{16}$`)
)

// syncCommitEnv 固定快照提交的身份与时间：同一棵树 + 同一父提交 → 同一个 sha（客户端据此判断「没变化」）。
var syncCommitEnv = map[string]string{
	"GIT_AUTHOR_NAME": "Oryn Sync", "GIT_AUTHOR_EMAIL": "sync@oryn.invalid", "GIT_AUTHOR_DATE": "@0 +0000",
	"GIT_COMMITTER_NAME": "Oryn Sync", "GIT_COMMITTER_EMAIL": "sync@oryn.invalid", "GIT_COMMITTER_DATE": "@0 +0000",
}

// gitLongCmd 构造 sync 用的 git 命令：独立进程组（取消时连同 pack-objects 等后代一起杀）、追加环境变量。
func (r *Runtime) gitLongCmd(ctx context.Context, dir string, env map[string]string, args ...string) *exec.Cmd {
	full := append([]string{"-C", dir, "-c", "core.quotepath=off", "-c", "color.ui=false",
		"-c", "core.hooksPath=/dev/null", "-c", "core.fsmonitor=false", "-c", "core.splitIndex=false"}, args...)
	cmd := r.bins.command(ctx, "git", full...)
	cmd.WaitDelay = gitWaitDelay
	e := r.baseEnv()
	e["GIT_OPTIONAL_LOCKS"] = "0"
	e["GIT_TERMINAL_PROMPT"] = "0"
	e["LC_ALL"] = "C"
	for k, v := range env {
		e[k] = v
	}
	cmd.Env = envList(e)
	return cmd
}

// gitLong 同 git，但超时 5 分钟、可追加环境变量与 stdin、stdout 上限 64MiB；非零退出码映射为 git_failed / git_busy。
func (r *Runtime) gitLong(ctx context.Context, dir string, env map[string]string, stdin []byte, args ...string) (gitResult, error) {
	ctx, cancel := context.WithTimeout(ctx, syncGitTimeout)
	defer cancel()
	cmd := r.gitLongCmd(ctx, dir, env, args...)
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
	out, rerr := io.ReadAll(io.LimitReader(pipe, maxGitOutput+1))
	res := gitResult{out: out}
	if len(out) > maxGitOutput {
		res.out, res.truncated = out[:maxGitOutput], true
		_ = group.Kill()
		_, _ = io.Copy(io.Discard, pipe)
	}
	werr := group.WaitKeepDescendants(cmd)
	res.stderr = stderr.String()
	if ctx.Err() != nil {
		return res, errf(http.StatusInternalServerError, "git_failed", "git %s timed out", args[0])
	}
	if rerr != nil {
		return res, rerr
	}
	if res.truncated {
		return res, errf(http.StatusInternalServerError, "git_failed", "git %s: output exceeds %d bytes", args[0], maxGitOutput)
	}
	return res, exitErr(args[0], res, werr)
}

// exitErr 把 Wait 的结果映射为接口错误（成功为 nil）；res 只用于错误信息（退出码与 stderr 尾部）。
func exitErr(op string, res gitResult, werr error) error {
	var ee *exec.ExitError
	switch {
	case werr == nil:
		return nil
	case errors.As(werr, &ee):
		res.code = ee.ExitCode()
		if res.code < 0 {
			return errf(http.StatusInternalServerError, "git_failed", "git %s: %v", op, werr)
		}
		return gitFailure(op, res)
	default:
		return werr
	}
}

func (r *Runtime) handleSyncPrepare(w http.ResponseWriter, req *http.Request) {
	var body apigen.OrbSyncPrepareRequest
	if err := readJSON(w, req, &body); err != nil {
		writeErr(w, err)
		return
	}
	st, err := r.syncPrepare(req.Context(), body)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, st)
}

// syncCoord 串行化 /sync/prepare 并按仓库合并：mu 保证任一时刻只有一批在改同步 index、refs/oryn/sync/* 与
// bundle 目录（bundle 由 refs 打出，下一批更新 refs 前本批的 bundle 必须已打完）；pending 是每个仓库还没开始的
// 那一批，新请求总是加入它——这一批开始时才取快照，所以合并不会让任何请求拿到它发出之前的工作区状态。
// 零值可用。
type syncCoord struct {
	mu      sync.Mutex
	qmu     sync.Mutex
	pending map[string]*syncBatch
}

// syncBatch 是同一仓库合并在一起的一批 prepare：一次快照，然后逐个按各自的 have 求共同提交与 bundle。
type syncBatch struct {
	top     string
	members []*syncMember
	// live 是仍在等待的成员数；降到 0 时取消快照（cancel），不替已经离开的请求做完。
	live   int
	ctx    context.Context
	cancel context.CancelFunc
}

type syncMember struct {
	ctx  context.Context
	body apigen.OrbSyncPrepareRequest
	done chan struct{}
	st   apigen.OrbSyncState
	err  error
}

// syncPrepare 实现 POST /sync/prepare：快照工作区、更新 refs/oryn/sync/*、求共同提交并按需打 bundle。
func (r *Runtime) syncPrepare(ctx context.Context, body apigen.OrbSyncPrepareRequest) (apigen.OrbSyncState, error) {
	var st apigen.OrbSyncState
	if len(body.Have) > maxSyncHave {
		return st, badRequest("have has %d entries (max %d)", len(body.Have), maxSyncHave)
	}
	for _, h := range body.Have {
		if !fullShaRe.MatchString(h) {
			return st, badRequest("invalid commit %q in have", h)
		}
	}
	var root, mount string
	if body.Root != nil {
		root = *body.Root
	}
	if body.Mount != nil {
		mount = *body.Mount // M53：关联仓库
	}
	// sync 只在 orb 形态可用（runner 上 /sync/* 回 404），范围即 $HOME。
	top, err := r.requireRepo(ctx, r.home, r.currentWorkdir(), root, mount)
	if err != nil {
		return st, err
	}
	m := &syncMember{ctx: ctx, body: body, done: make(chan struct{})}
	b := r.joinSyncBatch(top, m)
	defer r.leaveSyncBatch(b)
	select {
	case <-m.done:
		return m.st, m.err
	case <-ctx.Done():
		return st, ctx.Err()
	}
}

// joinSyncBatch 把 m 加入 top 尚未开始的一批（没有就新建并排队）。
func (r *Runtime) joinSyncBatch(top string, m *syncMember) *syncBatch {
	c := &r.syncs
	c.qmu.Lock()
	defer c.qmu.Unlock()
	if c.pending == nil {
		c.pending = map[string]*syncBatch{}
	}
	b := c.pending[top]
	if b == nil {
		ctx, cancel := context.WithCancel(context.Background())
		b = &syncBatch{top: top, ctx: ctx, cancel: cancel}
		c.pending[top] = b
		go r.runSyncBatch(b)
	}
	b.members = append(b.members, m)
	b.live++
	return b
}

func (r *Runtime) leaveSyncBatch(b *syncBatch) {
	c := &r.syncs
	c.qmu.Lock()
	defer c.qmu.Unlock()
	if b.live--; b.live == 0 {
		b.cancel()
		if c.pending[b.top] == b {
			delete(c.pending, b.top)
		}
	}
}

// runSyncBatch 等到轮到自己，关闭这一批（之后的请求进入下一批），快照一次，再逐个成员求共同提交与 bundle。
func (r *Runtime) runSyncBatch(b *syncBatch) {
	c := &r.syncs
	c.mu.Lock()
	defer c.mu.Unlock()
	defer b.cancel()
	c.qmu.Lock()
	if c.pending[b.top] == b {
		delete(c.pending, b.top)
	}
	members := b.members
	c.qmu.Unlock()

	r.sweepSyncBundles(false)
	snap, err := r.syncSnapshot(b.ctx, b.top)
	bundles := map[string]*apigen.OrbSyncBundle{}
	for _, m := range members {
		switch {
		case err != nil:
			m.err = err
		case m.ctx.Err() != nil:
			m.err = m.ctx.Err()
		default:
			m.st, m.err = r.syncFinish(m.ctx, b.top, snap, m.body, bundles)
		}
		close(m.done)
	}
}

// syncSnapshot 把工作区写成快照提交并更新 refs/oryn/sync/{snapshot,head}；返回不含 common / bundle 的状态。
func (r *Runtime) syncSnapshot(ctx context.Context, top string) (apigen.OrbSyncState, error) {
	var st apigen.OrbSyncState
	head, err := r.revParse(ctx, top, "HEAD^{commit}")
	if err != nil {
		return st, err
	}
	if head == "" {
		return st, errf(http.StatusConflict, "sync_no_commits", "repository %s has no commits", top)
	}
	st = apigen.OrbSyncState{Root: top, Head: head, Snapshot: head}
	res, err := r.git(ctx, top, nil, 4<<10, "symbolic-ref", "--quiet", "--short", "HEAD")
	if err != nil {
		return st, err
	}
	if b := strings.TrimSpace(string(res.out)); res.code == 0 && b != "" {
		st.Branch = &b
	}
	gitDirOut, _, err := r.gitOK(ctx, top, nil, 64<<10, "rev-parse", "--absolute-git-dir")
	if err != nil {
		return st, err
	}
	tree, err := r.syncTree(ctx, top, strings.TrimSpace(string(gitDirOut)))
	if err != nil {
		return st, err
	}
	headTree, err := r.revParse(ctx, top, "HEAD^{tree}")
	if err != nil {
		return st, err
	}
	if tree != headTree {
		res, err := r.gitLong(ctx, top, syncCommitEnv, nil, "commit-tree", "--no-gpg-sign", tree, "-p", head, "-m", "oryn sync snapshot")
		if err != nil {
			return st, err
		}
		st.Snapshot, st.Dirty = strings.TrimSpace(string(res.out)), true
	}
	refs := "update " + syncRefSnapshot + " " + st.Snapshot + "\nupdate " + syncRefHead + " " + head + "\n"
	if _, _, err := r.gitOK(ctx, top, []byte(refs), 4<<10, "update-ref", "--stdin"); err != nil {
		return st, err
	}
	return st, nil
}

// syncFinish 按一个请求的 have 补上 common 与 bundle；同一批里共同提交相同的请求共用一个 bundle。
func (r *Runtime) syncFinish(ctx context.Context, top string, snap apigen.OrbSyncState, body apigen.OrbSyncPrepareRequest, bundles map[string]*apigen.OrbSyncBundle) (apigen.OrbSyncState, error) {
	st := snap
	var err error
	if st.Common, err = r.syncCommon(ctx, top, body.Have); err != nil {
		return st, err
	}
	if slices.Contains(body.Have, st.Snapshot) {
		return st, nil
	}
	if len(st.Common) == 0 {
		if body.Force == nil || !*body.Force {
			return st, errf(http.StatusConflict, "sync_no_common", "none of the local commits exist in the orb repository")
		}
		out, _, err := r.gitOK(ctx, top, nil, 4<<10, "rev-parse", "--is-shallow-repository")
		if err != nil {
			return st, err
		}
		if strings.TrimSpace(string(out)) == "true" {
			return st, errf(http.StatusConflict, "sync_shallow", "the orb repository is a shallow clone; a full bundle cannot be built")
		}
	}
	key := strings.Join(st.Common, ",")
	if b, ok := bundles[key]; ok {
		st.Bundle = b
		return st, nil
	}
	bundle, err := r.syncBundle(ctx, top, st.Common)
	if err != nil {
		return st, err
	}
	bundles[key] = bundle
	st.Bundle = bundle
	return st, nil
}

// syncTree 用同步专用 index 把工作区写成树。index 跨轮保留：第一次（或上次失败后）以真实 index 的副本为初值
// （带 stat 缓存），没有真实 index 时 read-tree HEAD；之后每轮只在它上面 add -A，没变的文件不再读取与 hash。
//
// 树的内容与「每轮复制真实 index 再 add -A」一致：add -A 让所有未被忽略的路径与工作区一致，与初值无关；
// 唯一依赖初值的是「被忽略但已跟踪」的文件（真实 index 里有就进树），由 syncReconcileIgnored 每轮对齐。
func (r *Runtime) syncTree(ctx context.Context, top, gitDir string) (string, error) {
	idx := filepath.Join(gitDir, syncIndexName)
	env := map[string]string{"GIT_INDEX_FILE": idx}
	// 同步在 syncCoord.mu 下串行：此刻存在的锁只可能是上次被杀的 git 留下的，不删会让之后每轮都 git_busy。
	_ = os.Remove(idx + ".lock")
	if _, err := os.Lstat(idx); errors.Is(err, os.ErrNotExist) {
		if err := r.seedSyncIndex(ctx, top, gitDir, idx, env); err != nil {
			return "", err
		}
	} else if err != nil {
		return "", fsError(err)
	}
	tree, err := r.syncTreeFrom(ctx, top, env)
	if err != nil && ctx.Err() == nil {
		// git 失败（例如 index 损坏）：丢掉增量状态，下一轮从真实 index 重新开始
		_ = os.Remove(idx)
	}
	return tree, err
}

// seedSyncIndex 以真实 index 的副本（经临时文件原子替换）或 HEAD 的树初始化同步 index。副本沿用原 mtime，与真实 index
// 同一秒写入的文件由随后的 add -A 复查一次内容，git 随即重写同步 index，之后的轮次不再读取它们。
func (r *Runtime) seedSyncIndex(ctx context.Context, top, gitDir, idx string, env map[string]string) error {
	_ = os.Remove(filepath.Join(gitDir, syncIndexLegacy))
	tmp := idx + ".seed"
	_ = os.Remove(tmp) // 上次复制到一半被杀时的残留
	err := gitindex.Copy(filepath.Join(gitDir, "index"), tmp)
	if errors.Is(err, os.ErrNotExist) {
		_, err := r.gitLong(ctx, top, env, nil, "read-tree", "HEAD")
		return err
	}
	if err != nil {
		_ = os.Remove(tmp)
		return fsError(err)
	}
	if err := os.Rename(tmp, idx); err != nil {
		_ = os.Remove(tmp)
		return fsError(err)
	}
	return nil
}

func (r *Runtime) syncTreeFrom(ctx context.Context, top string, env map[string]string) (string, error) {
	if _, err := r.gitLong(ctx, top, env, nil, "add", "-A", "--", "."); err != nil {
		return "", err
	}
	if err := r.syncReconcileIgnored(ctx, top, env); err != nil {
		return "", err
	}
	res, err := r.gitLong(ctx, top, env, nil, "write-tree")
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(res.out)), nil
}

// syncReconcileIgnored 让同步 index 里「被忽略但已跟踪」的集合与真实 index 一致：真实 index 里没有的移除
// （例如上一轮 add -A 收进来、之后被 .gitignore 忽略的文件），真实 index 里有、工作区也在的补上。
// 只比较 ignore 规则，不读文件；常见情况下两边都是空集，什么也不改。
func (r *Runtime) syncReconcileIgnored(ctx context.Context, top string, env map[string]string) error {
	list := func(env map[string]string) (map[string]bool, error) {
		res, err := r.gitLong(ctx, top, env, nil, "ls-files", "-z", "--cached", "--ignored", "--exclude-standard")
		if err != nil {
			return nil, err
		}
		set := map[string]bool{}
		for _, p := range gitdiff.NULFields(res.out) {
			set[p] = true
		}
		return set, nil
	}
	want, err := list(nil)
	if err != nil {
		return err
	}
	have, err := list(env)
	if err != nil {
		return err
	}
	var drop, add bytes.Buffer
	for p := range have {
		if !want[p] {
			drop.WriteString(literal(p))
			drop.WriteByte(0)
		}
	}
	for p := range want {
		if have[p] {
			continue
		}
		if _, err := os.Lstat(filepath.Join(top, p)); err == nil {
			add.WriteString(literal(p))
			add.WriteByte(0)
		}
	}
	if drop.Len() > 0 {
		if _, err := r.gitLong(ctx, top, env, drop.Bytes(), "rm", "-q", "--cached", "--ignore-unmatch", "--pathspec-from-file=-", "--pathspec-file-nul"); err != nil {
			return err
		}
	}
	if add.Len() > 0 {
		if _, err := r.gitLong(ctx, top, env, add.Bytes(), "add", "-f", "--pathspec-from-file=-", "--pathspec-file-nul"); err != nil {
			return err
		}
	}
	return nil
}

// syncCommon 返回 have 中本仓库已有的提交（保持 have 的顺序、去重）；一次 cat-file --batch-check 判定。
func (r *Runtime) syncCommon(ctx context.Context, top string, have []string) ([]string, error) {
	common := []string{}
	if len(have) == 0 {
		return common, nil
	}
	out, _, err := r.gitOK(ctx, top, []byte(strings.Join(have, "\n")+"\n"), 1<<20, "cat-file", "--batch-check")
	if err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	for line := range strings.SplitSeq(string(out), "\n") {
		f := strings.Fields(line)
		if len(f) >= 2 && f[1] == "commit" && fullShaRe.MatchString(f[0]) && !seen[f[0]] {
			seen[f[0]] = true
			common = append(common, f[0])
		}
	}
	return common, nil
}

// syncBundle 打包 refs/oryn/sync/{snapshot,head}，排除 common 可达的对象；没有需要传的对象时返回 nil。
// git 把 bundle 写到 stdout，由这里写入独立的临时文件并边写边计数：超过单个上限或剩余预算即整组杀掉，
// 不等打完才发现太大；成功后才改名为可下载的最终路径，任何失败都删掉临时文件。
func (r *Runtime) syncBundle(ctx context.Context, top string, common []string) (*apigen.OrbSyncBundle, error) {
	if err := os.MkdirAll(r.tmpDir(), 0o700); err != nil {
		return nil, fsError(err)
	}
	limit := r.syncBundleRoom()
	if limit <= 0 {
		return nil, errf(http.StatusInsufficientStorage, "no_space", "recent sync bundles use the whole %d-byte budget; retry later", int64(syncBundleBudget))
	}
	var raw [8]byte
	_, _ = rand.Read(raw[:])
	id := hex.EncodeToString(raw[:])
	final := r.syncBundlePath(id)
	part := final + syncBundlePart
	f, err := os.OpenFile(part, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return nil, fsError(err)
	}
	size, err := r.gitBundleTo(ctx, top, f, limit, common)
	if cerr := f.Close(); err == nil && cerr != nil {
		err = fsError(cerr)
	}
	if err == nil {
		if rerr := os.Rename(part, final); rerr != nil {
			err = fsError(rerr)
		}
	}
	if err != nil {
		_ = os.Remove(part)
		var ae *apiError
		if errors.As(err, &ae) && strings.Contains(ae.msg, "empty bundle") {
			// 对端已有全部对象（快照可从某个共同提交到达）
			return nil, nil
		}
		if errors.Is(err, errBundleLimit) {
			if limit >= maxSyncBundle {
				return nil, errf(http.StatusRequestEntityTooLarge, "too_large", "bundle exceeds %d bytes", int64(maxSyncBundle))
			}
			return nil, errf(http.StatusInsufficientStorage, "no_space", "bundle exceeds the %d bytes left in the sync bundle budget; retry later", limit)
		}
		return nil, err
	}
	return &apigen.OrbSyncBundle{ID: id, Size: size}, nil
}

var errBundleLimit = errors.New("bundle size limit exceeded")

// gitBundleTo 执行 `git bundle create -` 并把 stdout 写入 f，至多 limit 字节；超出返回 errBundleLimit。
// 取消、超时、超限与写盘失败都会杀掉整个进程组（含 pack-objects），并至多等 gitWaitDelay。
func (r *Runtime) gitBundleTo(ctx context.Context, top string, f io.Writer, limit int64, common []string) (int64, error) {
	ctx, cancel := context.WithTimeout(ctx, syncGitTimeout)
	defer cancel()
	args := []string{"bundle", "create", "--quiet", "-", syncRefSnapshot, syncRefHead}
	if len(common) > 0 {
		args = append(append(args, "--not"), common...)
	}
	cmd := r.gitLongCmd(ctx, top, nil, args...)
	var stderr tailBuffer
	cmd.Stderr = &stderr
	pipe, err := cmd.StdoutPipe()
	if err != nil {
		return 0, err
	}
	group, err := procgroup.Start(cmd)
	if err != nil {
		return 0, err
	}
	n, cerr := io.Copy(f, io.LimitReader(pipe, limit+1))
	over := n > limit
	if over || cerr != nil {
		_ = group.Kill()
		_, _ = io.Copy(io.Discard, pipe)
	}
	werr := group.WaitKeepDescendants(cmd)
	res := gitResult{stderr: stderr.String()}
	switch {
	case ctx.Err() != nil:
		return 0, errf(http.StatusInternalServerError, "git_failed", "git bundle timed out")
	case over:
		return 0, errBundleLimit
	case cerr != nil:
		return 0, fsError(cerr)
	}
	if err := exitErr("bundle", res, werr); err != nil {
		return 0, err
	}
	return n, nil
}

func (r *Runtime) syncBundlePath(id string) string {
	return filepath.Join(r.tmpDir(), "sync-"+id+".bundle")
}

// sweepSyncBundles 删除打包半成品（.part 与旧版本留下的 .lock）与 10 分钟前的 sync-*.bundle；all 为真时
// （orbd 启动）全部删除。调用方持有 syncs.mu 或处于启动阶段：此时没有打包在进行，半成品都是遗留的。
func (r *Runtime) sweepSyncBundles(all bool) {
	for _, pat := range []string{"sync-*.bundle" + syncBundlePart, "sync-*.bundle" + syncBundleLock} {
		names, _ := filepath.Glob(filepath.Join(r.tmpDir(), pat))
		for _, n := range names {
			_ = os.Remove(n)
		}
	}
	names, _ := filepath.Glob(filepath.Join(r.tmpDir(), "sync-*.bundle"))
	for _, n := range names {
		if fi, err := os.Stat(n); err == nil && (all || time.Since(fi.ModTime()) > syncBundleTTL) {
			_ = os.Remove(n)
		}
	}
}

// syncBundleRoom 返回新 bundle 可写的字节数：min(单个上限, 总预算 − 现有 bundle)。不够一个单个上限时先按
// 从旧到新回收超过 syncBundleMinAge 的 bundle（客户端早该下载完了；没下载完的下一轮会重新 prepare）。
func (r *Runtime) syncBundleRoom() int64 {
	type entry struct {
		path string
		size int64
		mod  time.Time
	}
	names, _ := filepath.Glob(filepath.Join(r.tmpDir(), "sync-*.bundle"))
	var all []entry
	var used int64
	for _, n := range names {
		if fi, err := os.Stat(n); err == nil && fi.Mode().IsRegular() {
			all = append(all, entry{n, fi.Size(), fi.ModTime()})
			used += fi.Size()
		}
	}
	sort.Slice(all, func(i, j int) bool { return all[i].mod.Before(all[j].mod) })
	for _, e := range all {
		if used+maxSyncBundle <= syncBundleBudget || time.Since(e.mod) < syncBundleMinAge {
			break
		}
		if os.Remove(e.path) == nil {
			used -= e.size
		}
	}
	return min(int64(maxSyncBundle), int64(syncBundleBudget)-used)
}

// handleSyncBundle 实现 GET /sync/bundle?id=。
func (r *Runtime) handleSyncBundle(w http.ResponseWriter, req *http.Request) {
	id := req.URL.Query().Get("id")
	if !bundleIDRe.MatchString(id) {
		writeErr(w, badRequest("invalid bundle id %q", id))
		return
	}
	f, err := os.Open(r.syncBundlePath(id))
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			writeErr(w, errf(http.StatusNotFound, "sync_bundle_gone", "bundle %s no longer exists", id))
			return
		}
		writeErr(w, err)
		return
	}
	defer f.Close()
	fi, err := f.Stat()
	if err != nil {
		writeErr(w, err)
		return
	}
	w.Header().Set("Content-Type", "application/octet-stream")
	http.ServeContent(w, req, "", fi.ModTime(), f)
}
