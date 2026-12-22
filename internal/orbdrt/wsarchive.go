package orbdrt

import (
	"archive/tar"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"net/http"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"slices"
	"strings"
	"syscall"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/links/mountname"
)

// 工作区导出 / 导入 / 比对（M39，docs/plan-m39.md 第 4 节）。三条本机路由：
//   - GET /workspace/export?thread=<id>… → tar 流（布局见下），HTTP trailer X-Oryn-Archive-Manifest 是 base64 的 manifest
//     （不含逐项清单）；tar 最后一个条目 manifest.json 是完整的一份。
//   - PUT /workspace/import ← tar 流 → WorkspaceImportResult。
//   - GET /workspace/inspect?thread=<id>…[&entries=1] → WorkspaceInspect（恢复一致性的比对项）。
//
// tar 布局：
//
//	repo/.git/**          工作区根的整个 .git（原样）
//	repo/<路径>            ls-files --cached --others --exclude-standard 列出且存在的文件（嵌套仓库与检出的子模块递归，含其 .git）
//	threads/<id>/**       ~/.oryn/threads/<id> 整个目录
//	linked/<挂载名>/**     M53：~/workspace/linked/<挂载名> 的关联仓库，内容规则同 repo/（整个 .git 加 ls-files 列出的文件）
//	backup/**             ~/orb-backup/（存在时）
//	manifest.json         WorkspaceArchiveManifest
//
// 工作区根：~/workspace/repo/.git 存在用它，否则 ~/workspace/.git 存在用 ~/workspace，都没有是 plain 模式（~/workspace 全部
// 普通文件与符号链接）。git 一律不读全局 / 系统配置、不取可选锁；inspect 在索引副本与临时对象目录上 write-tree，源仓库不被改写。
// 关联仓库段只收 ~/.oryn/linked-repos.json 里克隆成功且检出仍在的挂载；工作区根是 ~/workspace 时，记录里的每个挂载目录
// （linked/<挂载名>）都不算进 repo/ 段，关联仓库只走 linked/ 段。
// runner 没有这三条路由；沙箱只有 import 与 inspect（删盘前验收在沙箱里恢复与比对）。

const (
	// wsManifestTrailer 是 GET /workspace/export 的 HTTP trailer：base64 的 manifest JSON（不含 treeEntries）。
	wsManifestTrailer = "X-Oryn-Archive-Manifest"
	wsManifestName    = "manifest.json"
	wsManifestVersion = 1
	// wsMaxManifestBytes 是导入时 manifest.json 的上限（逐项清单在 50 万条目时约百 MB）。
	wsMaxManifestBytes = 256 << 20
	wsTarRepo          = "repo"
	wsTarThreads       = "threads"
	wsTarBackup        = "backup"
	wsTarLinked        = "linked"
	// wsBackupDir 是约定的备份目录（相对 $HOME）：agent 想跨回收保留的未跟踪产物放这里。
	wsBackupDir = "orb-backup"
)

// wsEmptyDigest 是空清单的摘要（plain 模式下 ~/workspace 不存在时的 tree）。
var wsEmptyDigest = hex.EncodeToString(sha256.New().Sum(nil))

func (r *Runtime) wsArchiveRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /workspace/export", r.handleWorkspaceExport)
	mux.HandleFunc("PUT /workspace/import", r.handleWorkspaceImport)
	mux.HandleFunc("GET /workspace/inspect", r.handleWorkspaceInspect)
}

// wsSandboxRoute 报告沙箱（精简模式）是否放行该路径：验收沙箱只需要导入与比对。
func wsSandboxRoute(p string) bool { return p == "/workspace/import" || p == "/workspace/inspect" }

// ---- 快照：布局、git 比对项与条目清单 ----

type wsSecKind int

const (
	wsSecRepo wsSecKind = iota
	wsSecThread
	wsSecBackup
	wsSecLinked
)

// wsSection 是归档的一段：工作区根、一个线程的会话目录、一个关联仓库或备份目录。root 为空表示源目录不存在。
type wsSection struct {
	kind     wsSecKind
	id       string // wsSecThread 的线程 id；wsSecLinked 的挂载名
	tarDir   string
	root     string      // 展开符号链接后的源目录
	rootInfo fs.FileInfo // root 的信息（tar 里的目录条目用它的权限）
	entries  []fsTarEntry
}

// wsSnapshot 是一次导出 / 比对的输入：inspect 里已填好布局与 git 比对项，清单摘要在 emit 时计算。
type wsSnapshot struct {
	inspect  apigen.WorkspaceInspect
	threads  []string
	sections []wsSection
}

func (r *Runtime) wsLayout() (apigen.WorkspaceArchiveMode, apigen.WorkspaceArchiveRoot) {
	if _, err := os.Lstat(filepath.Join(r.home, "workspace", "repo", ".git")); err == nil {
		return apigen.WorkspaceArchiveGit, apigen.WorkspaceRootRepo
	}
	if _, err := os.Lstat(filepath.Join(r.home, "workspace", ".git")); err == nil {
		return apigen.WorkspaceArchiveGit, apigen.WorkspaceRootWorkspace
	}
	return apigen.WorkspaceArchivePlain, apigen.WorkspaceRootWorkspace
}

func (r *Runtime) wsRootPath(root apigen.WorkspaceArchiveRoot) string {
	return filepath.Join(r.home, filepath.FromSlash(string(root)))
}

// wsThreadsQuery 解析查询参数里的 thread（可重复），去重排序。
func wsThreadsQuery(req *http.Request) ([]string, error) {
	var out []string
	for _, id := range req.URL.Query()["thread"] {
		if !validThreadID(id) {
			return nil, badRequest("invalid thread %q", id)
		}
		out = append(out, id)
	}
	slices.Sort(out)
	return slices.Compact(out), nil
}

// wsExistingDir 展开 p 的符号链接：不存在返回空串；存在则须是 $HOME（home 已展开）之下的目录。
func wsExistingDir(home, p string) (string, fs.FileInfo, error) {
	real, err := filepath.EvalSymlinks(p)
	if errors.Is(err, fs.ErrNotExist) {
		return "", nil, nil
	}
	if err != nil {
		return "", nil, fsError(err)
	}
	fi, err := os.Stat(real)
	if err != nil {
		return "", nil, fsError(err)
	}
	if !fi.IsDir() {
		return "", nil, errf(http.StatusConflict, "not_a_directory", "%s is not a directory", p)
	}
	if _, ok := relTo(home, real); !ok {
		return "", nil, errf(http.StatusForbidden, "outside_home", "%s resolves outside $HOME", p)
	}
	return real, fi, nil
}

// wsSnapshot 收集布局、git 比对项与各段条目。线程的会话目录不存在 → 400 session_missing（先于任何 git 命令）。
func (r *Runtime) wsSnapshot(ctx context.Context, threads []string) (*wsSnapshot, error) {
	home, err := filepath.EvalSymlinks(r.home)
	if err != nil {
		return nil, fsError(err)
	}
	mode, root := r.wsLayout()
	s := &wsSnapshot{
		threads: threads,
		inspect: apigen.WorkspaceInspect{Mode: mode, Root: root, Refs: []apigen.WorkspaceRef{}, Threads: map[string]string{}},
	}
	var thr []wsSection
	for _, id := range threads {
		real, fi, err := wsExistingDir(home, filepath.Join(r.threadsDir(), id))
		if err != nil {
			return nil, err
		}
		if real == "" {
			return nil, errf(http.StatusBadRequest, "session_missing", "thread %s has no session directory", id)
		}
		m := map[string]fsTarEntry{}
		if err := wsWalk(ctx, real, "", m, nil); err != nil {
			return nil, err
		}
		thr = append(thr, wsSection{kind: wsSecThread, id: id, tarDir: wsTarThreads + "/" + id, root: real, rootInfo: fi, entries: wsSorted(m)})
	}
	skip := r.wsRootSkip(root)
	repo := wsSection{kind: wsSecRepo, tarDir: wsTarRepo}
	if repo.root, repo.rootInfo, err = wsExistingDir(home, r.wsRootPath(root)); err != nil {
		return nil, err
	}
	m := map[string]fsTarEntry{}
	switch {
	case mode == apigen.WorkspaceArchiveGit:
		if repo.root == "" {
			return nil, errf(http.StatusConflict, "not_a_directory", "%s is not a directory", root)
		}
		if err := r.wsGitState(ctx, repo.root, &s.inspect); err != nil {
			return nil, err
		}
		if err := r.wsCollectGit(ctx, repo.root, "", m, skip); err != nil {
			return nil, err
		}
	case repo.root != "":
		if err := wsWalk(ctx, repo.root, "", m, skip); err != nil {
			return nil, err
		}
	}
	repo.entries = wsSorted(m)
	s.sections = append(append(s.sections, repo), thr...)

	for _, lr := range r.wsLinkedMounts() {
		sec := wsSection{kind: wsSecLinked, id: lr.MountName, tarDir: wsTarLinked + "/" + lr.MountName}
		if sec.root, sec.rootInfo, err = wsExistingDir(home, lr.Path); err != nil {
			return nil, err
		}
		if sec.root == "" {
			continue // 读记录之后目录没了：不再是检出
		}
		gi := apigen.WorkspaceInspect{Refs: []apigen.WorkspaceRef{}}
		if err := r.wsGitState(ctx, sec.root, &gi); err != nil {
			return nil, err
		}
		lm := map[string]fsTarEntry{}
		if err := r.wsCollectGit(ctx, sec.root, "", lm, nil); err != nil {
			return nil, err
		}
		sec.entries = wsSorted(lm)
		if s.inspect.Linked == nil {
			s.inspect.Linked = map[string]apigen.WorkspaceLinkedInspect{}
		}
		s.inspect.Linked[sec.id] = apigen.WorkspaceLinkedInspect{
			Head: gi.Head, Refs: gi.Refs, IndexTree: gi.IndexTree, Status: gi.Status, Shallow: gi.Shallow,
		}
		s.sections = append(s.sections, sec)
	}

	bk := wsSection{kind: wsSecBackup, tarDir: wsTarBackup}
	if bk.root, bk.rootInfo, err = wsExistingDir(home, filepath.Join(r.home, wsBackupDir)); err != nil {
		return nil, err
	}
	if bk.root != "" {
		m := map[string]fsTarEntry{}
		if err := wsWalk(ctx, bk.root, "", m, nil); err != nil {
			return nil, err
		}
		bk.entries = wsSorted(m)
	}
	s.sections = append(s.sections, bk)
	return s, nil
}

// wsLinkedMounts 是归档的关联仓库：linked-repos.json 里克隆成功、挂载名合规且检出仍在的挂载，按挂载名排序、去重。
func (r *Runtime) wsLinkedMounts() []apigen.FsLinkedRoot {
	return slices.CompactFunc(r.readyLinkedMounts(), func(a, b apigen.FsLinkedRoot) bool { return a.MountName == b.MountName })
}

// wsRootSkip 是工作区根里不收的目录（相对工作区根）：根是 ~/workspace 时，linked-repos.json 里每个挂载的目录（含克隆失败
// 留下的残留）——关联仓库只走 linked/ 段，不在 repo/ 段里重复一份。根是 ~/workspace/repo 时为空。
func (r *Runtime) wsRootSkip(root apigen.WorkspaceArchiveRoot) map[string]bool {
	if root != apigen.WorkspaceRootWorkspace {
		return nil
	}
	var skip map[string]bool
	for _, rec := range r.readLinkedRecords() {
		if !mountname.Valid(rec.Mount) {
			continue
		}
		if skip == nil {
			skip = map[string]bool{}
		}
		skip[wsTarLinked+"/"+rec.Mount] = true
	}
	return skip
}

// wsSkipped 报告相对路径 rel 是否是 skip 里的某个目录或在它之下。
func wsSkipped(skip map[string]bool, rel string) bool {
	if len(skip) == 0 {
		return false
	}
	for p := rel; p != "." && p != "/"; p = path.Dir(p) {
		if skip[p] {
			return true
		}
	}
	return false
}

// entryCount 是归档的 tar 条目数（各段的根目录、条目与 manifest）。
func (s *wsSnapshot) entryCount() int {
	n := 1
	for _, sec := range s.sections {
		if sec.root != "" {
			n += 1 + len(sec.entries)
		}
	}
	return n
}

// wsWalk 把 root 下的目录、普通文件与符号链接（不跟随）收进 out，键是 prefix 下的相对路径；prefix 非空时 root 自己记为 prefix。
// 其余类型（套接字、管道、设备）跳过；读不了的条目报错，不静默漏掉（漏掉的文件既不在归档里也不在清单里，比对发现不了）。
// skip 里的目录（键同 out）整棵不收。
func wsWalk(ctx context.Context, root, prefix string, out map[string]fsTarEntry, skip map[string]bool) error {
	err := filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		rel, err := filepath.Rel(root, p)
		if err != nil {
			return err
		}
		rel = filepath.ToSlash(rel)
		switch {
		case rel == "." && prefix == "":
			return nil
		case rel == ".":
			rel = prefix
		case prefix != "":
			rel = prefix + "/" + rel
		}
		if wsSkipped(skip, rel) {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		t := d.Type()
		if !t.IsDir() && !t.IsRegular() && t&fs.ModeSymlink == 0 {
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		out[rel] = fsTarEntry{rel: rel, info: info}
		return nil
	})
	if err != nil {
		return fsError(err)
	}
	return nil
}

// wsSorted 按路径字节序排列（父目录必然先于其中的条目）。
func wsSorted(m map[string]fsTarEntry) []fsTarEntry {
	out := make([]fsTarEntry, 0, len(m))
	for _, k := range slices.Sorted(maps.Keys(m)) {
		out = append(out, m[k])
	}
	return out
}

// wsCollectGit 收集 git 工作区 dir（相对段根为 prefix，空或以 `/` 结尾）的条目：整个 .git（目录或 gitdir 文件）、ls-files 列出且
// 存在的普通文件与符号链接及其父目录；列出的是含 .git 的目录（检出的子模块、未跟踪的嵌套仓库）时递归。skip 只对最外层
// （prefix 为空）生效：落在其中的路径不收。
func (r *Runtime) wsCollectGit(ctx context.Context, dir, prefix string, out map[string]fsTarEntry, skip map[string]bool) error {
	gitRel := prefix + ".git"
	gfi, err := os.Lstat(filepath.Join(dir, ".git"))
	if err != nil {
		return fsError(err)
	}
	if gfi.IsDir() {
		if err := wsWalk(ctx, filepath.Join(dir, ".git"), gitRel, out, nil); err != nil {
			return err
		}
	} else {
		out[gitRel] = fsTarEntry{rel: gitRel, info: gfi}
	}
	listing, err := r.wsGitOut(ctx, dir, nil, "ls-files", "-z", "--cached", "--others", "--exclude-standard")
	if err != nil {
		return err
	}
	for name := range strings.SplitSeq(string(listing), "\x00") {
		name = strings.TrimSuffix(name, "/")
		if name == "" || wsSkipped(skip, name) {
			continue
		}
		full := filepath.Join(dir, filepath.FromSlash(name))
		fi, err := os.Lstat(full)
		if errors.Is(err, fs.ErrNotExist) || errors.Is(err, syscall.ENOTDIR) {
			continue // 已删除的已跟踪文件：索引里仍有，status 自然复现
		}
		if err != nil {
			return fsError(err)
		}
		switch m := fi.Mode(); {
		case m.IsRegular() || m&fs.ModeSymlink != 0:
		case m.IsDir():
			if _, err := os.Lstat(filepath.Join(full, ".git")); err != nil {
				continue // 未检出的子模块
			}
		default:
			continue
		}
		for p := path.Dir(name); p != "."; p = path.Dir(p) {
			if _, ok := out[prefix+p]; ok {
				break // 父目录链总是整条加入
			}
			di, err := os.Lstat(filepath.Join(dir, filepath.FromSlash(p)))
			if err != nil {
				return fsError(err)
			}
			out[prefix+p] = fsTarEntry{rel: prefix + p, info: di}
		}
		rel := prefix + name
		out[rel] = fsTarEntry{rel: rel, info: fi}
		if fi.IsDir() {
			if err := r.wsCollectGit(ctx, full, rel+"/", out, nil); err != nil {
				return err
			}
		}
	}
	return nil
}

// ---- git ----

// wsGitRun 在 dir 里运行 git（5 分钟超时），stdout 写给 w。不读全局 / 系统配置（core.excludesFile、core.attributesFile 也置空），
// 不取可选锁：源端与恢复端的家目录配置不同，比对只取决于仓库自己。只有无法启动、超时或被信号杀死时返回错误；退出码在结果里。
func (r *Runtime) wsGitRun(ctx context.Context, dir string, env map[string]string, w io.Writer, args ...string) (gitResult, error) {
	ctx, cancel := context.WithTimeout(ctx, syncGitTimeout)
	defer cancel()
	full := append([]string{
		"-C", dir, "-c", "core.quotepath=off",
		"-c", "core.excludesFile=" + os.DevNull, "-c", "core.attributesFile=" + os.DevNull,
	}, args...)
	cmd := r.bins.groupCommand(ctx, gitWaitDelay, "git", full...)
	e := r.baseEnv()
	for _, k := range []string{"GIT_DIR", "GIT_WORK_TREE", "GIT_COMMON_DIR", "GIT_INDEX_FILE", "GIT_OBJECT_DIRECTORY", "GIT_ALTERNATE_OBJECT_DIRECTORIES", "GIT_NAMESPACE"} {
		delete(e, k)
	}
	e["GIT_OPTIONAL_LOCKS"] = "0"
	e["GIT_TERMINAL_PROMPT"] = "0"
	e["GIT_CONFIG_GLOBAL"] = os.DevNull
	e["GIT_CONFIG_NOSYSTEM"] = "1"
	e["LC_ALL"] = "C"
	maps.Copy(e, env)
	cmd.Env = envList(e)
	cmd.Stdout = w
	var stderr tailBuffer
	cmd.Stderr = &stderr
	werr := cmd.Run()
	res := gitResult{stderr: stderr.String()}
	if ctx.Err() != nil {
		return res, errf(http.StatusInternalServerError, "git_failed", "git %s timed out or was cancelled", args[0])
	}
	var ee *exec.ExitError
	switch {
	case werr == nil:
	case errors.As(werr, &ee) && ee.ExitCode() >= 0:
		res.code = ee.ExitCode()
	default:
		return res, errf(http.StatusInternalServerError, "git_failed", "git %s: %v", args[0], werr)
	}
	return res, nil
}

// wsGitOut 运行 git 并要求退出码 0，返回 stdout。
func (r *Runtime) wsGitOut(ctx context.Context, dir string, env map[string]string, args ...string) ([]byte, error) {
	var b bytes.Buffer
	res, err := r.wsGitRun(ctx, dir, env, &b, args...)
	if err != nil {
		return nil, err
	}
	if res.code != 0 {
		return nil, gitFailure(args[0], res)
	}
	return b.Bytes(), nil
}

// wsGitState 填 head、refs、indexTree、status、shallow。全程只读：write-tree 在索引副本上运行，新树对象写进临时对象目录
// （源对象库作为 alternate 只读）。
func (r *Runtime) wsGitState(ctx context.Context, dir string, ins *apigen.WorkspaceInspect) error {
	out, err := r.wsGitOut(ctx, dir, nil, "rev-parse", "--path-format=absolute", "--git-path", "index", "--git-path", "objects", "--git-path", "shallow")
	if err != nil {
		return err
	}
	paths := strings.Split(strings.TrimRight(string(out), "\n"), "\n")
	if len(paths) != 3 {
		return errf(http.StatusInternalServerError, "git_failed", "unexpected rev-parse output %q", out)
	}
	indexPath, objectsPath, shallowPath := paths[0], paths[1], paths[2]

	var head bytes.Buffer
	res, err := r.wsGitRun(ctx, dir, nil, &head, "symbolic-ref", "-q", "HEAD")
	switch {
	case err != nil:
		return err
	case res.code == 0:
		ins.Head = "ref:" + strings.TrimSpace(head.String())
	case res.code == 1:
		sha, err := r.wsGitOut(ctx, dir, nil, "rev-parse", "--verify", "HEAD")
		if err != nil {
			return err
		}
		ins.Head = "sha:" + strings.TrimSpace(string(sha))
	default:
		return gitFailure("symbolic-ref", res)
	}

	refs, err := r.wsGitOut(ctx, dir, nil, "for-each-ref", "--format=%(refname)%00%(objectname)")
	if err != nil {
		return err
	}
	for line := range strings.SplitSeq(string(refs), "\n") {
		if line == "" {
			continue
		}
		name, oid, _ := strings.Cut(line, "\x00")
		ins.Refs = append(ins.Refs, apigen.WorkspaceRef{Name: name, Oid: oid})
	}

	if err := os.MkdirAll(r.tmpDir(), 0o700); err != nil {
		return fsError(err)
	}
	tmp, err := os.MkdirTemp(r.tmpDir(), "wsinspect-")
	if err != nil {
		return fsError(err)
	}
	defer os.RemoveAll(tmp)
	idx := filepath.Join(tmp, "index")
	if err := copyRegular(indexPath, idx); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return fsError(err)
	}
	objs := filepath.Join(tmp, "objects")
	if err := os.Mkdir(objs, 0o700); err != nil {
		return fsError(err)
	}
	tree, err := r.wsGitOut(ctx, dir, map[string]string{
		"GIT_INDEX_FILE": idx, "GIT_OBJECT_DIRECTORY": objs, "GIT_ALTERNATE_OBJECT_DIRECTORIES": objectsPath,
	}, "write-tree", "--missing-ok")
	if err != nil {
		return err
	}
	ins.IndexTree = strings.TrimSpace(string(tree))

	h := sha256.New()
	res, err = r.wsGitRun(ctx, dir, nil, h, "status", "--porcelain=v2", "-z", "--branch", "--untracked-files=all")
	if err != nil {
		return err
	}
	if res.code != 0 {
		return gitFailure("status", res)
	}
	ins.Status = hex.EncodeToString(h.Sum(nil))

	switch b, err := os.ReadFile(shallowPath); {
	case errors.Is(err, fs.ErrNotExist):
		ins.Shallow = ""
	case err != nil:
		return fsError(err)
	default:
		sum := sha256.Sum256(b)
		ins.Shallow = hex.EncodeToString(sum[:])
	}
	return nil
}

// copyRegular 把普通文件 src 复制为 dst（0600），沿用 src 的 mtime。复制 git 索引时必须如此：git 只对 mtime 不早于
// 索引文件的条目（racy-git）复查内容，副本若带着复制时的 mtime，与原索引同一秒写入的等长改动会被当成没改而漏掉。
func copyRegular(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	// 从已打开的文件取：git 以改名替换索引，按路径再查可能拿到另一份的 mtime。
	fi, err := in.Stat()
	if err != nil {
		return err
	}
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	_, err = io.Copy(out, in)
	if cerr := out.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	return os.Chtimes(dst, fi.ModTime(), fi.ModTime())
}

// ---- 清单与打包 ----

// wsDigestEntry 把一项喂入清单摘要（格式见 openapi WorkspaceInspect）。
func wsDigestEntry(w io.Writer, e apigen.WorkspaceTreeEntry) {
	val := ""
	switch {
	case e.Sha256 != nil:
		val = *e.Sha256
	case e.Target != nil:
		val = *e.Target
	}
	fmt.Fprintf(w, "%s\x00%s\x00%o\x00%d\x00%s\x00", e.Path, e.Type, e.Mode, e.Size, val)
}

// emit 计算各段的清单摘要；tw 非空时同一遍把内容写进 tar（清单描述的就是写出的字节）。keep 时保留工作区根与各关联仓库的
// 逐项清单。
func (s *wsSnapshot) emit(ctx context.Context, tw *tar.Writer, keep bool) (apigen.WorkspaceInspect, error) {
	ins := s.inspect
	ins.Refs = slices.Clone(s.inspect.Refs)
	ins.Threads = make(map[string]string, len(s.threads))
	if s.inspect.Linked != nil {
		ins.Linked = make(map[string]apigen.WorkspaceLinkedInspect, len(s.inspect.Linked))
		for m, l := range s.inspect.Linked {
			l.Refs = slices.Clone(l.Refs)
			ins.Linked[m] = l
		}
	}
	for _, sec := range s.sections {
		if sec.root == "" {
			if sec.kind == wsSecRepo {
				ins.Tree = wsEmptyDigest
				if keep {
					ins.TreeEntries = []apigen.WorkspaceTreeEntry{}
				}
			}
			continue // 备份目录不存在：backup 为空串
		}
		digest, entries, err := emitSection(ctx, tw, sec, keep && (sec.kind == wsSecRepo || sec.kind == wsSecLinked))
		if err != nil {
			return ins, err
		}
		switch sec.kind {
		case wsSecRepo:
			ins.Tree = digest
			if keep {
				ins.TreeEntries = entries
			}
		case wsSecThread:
			ins.Threads[sec.id] = digest
		case wsSecBackup:
			ins.Backup = digest
		case wsSecLinked:
			l := ins.Linked[sec.id]
			l.Tree = digest
			if keep {
				l.TreeEntries = entries
			}
			ins.Linked[sec.id] = l
		}
	}
	return ins, nil
}

func emitSection(ctx context.Context, tw *tar.Writer, sec wsSection, keep bool) (string, []apigen.WorkspaceTreeEntry, error) {
	if tw != nil {
		hdr := &tar.Header{Typeflag: tar.TypeDir, Name: sec.tarDir + "/", Mode: int64(sec.rootInfo.Mode().Perm()), ModTime: sec.rootInfo.ModTime()}
		if err := tw.WriteHeader(hdr); err != nil {
			return "", nil, err
		}
	}
	h := sha256.New()
	var kept []apigen.WorkspaceTreeEntry
	if keep {
		kept = make([]apigen.WorkspaceTreeEntry, 0, len(sec.entries))
	}
	for _, e := range sec.entries {
		if err := ctx.Err(); err != nil {
			return "", nil, err
		}
		te, err := emitEntry(tw, sec, e)
		if err != nil {
			return "", nil, err
		}
		if te == nil {
			continue // 目录不进清单
		}
		wsDigestEntry(h, *te)
		if keep {
			kept = append(kept, *te)
		}
	}
	return hex.EncodeToString(h.Sum(nil)), kept, nil
}

// emitEntry 计算一项的清单（目录返回 nil），tw 非空时同时写出；普通文件按收集时的大小读取，文件在此之前变短则报错。
func emitEntry(tw *tar.Writer, sec wsSection, e fsTarEntry) (*apigen.WorkspaceTreeEntry, error) {
	m := e.info.Mode()
	full := filepath.Join(sec.root, filepath.FromSlash(e.rel))
	hdr := &tar.Header{Name: sec.tarDir + "/" + e.rel, Mode: int64(m.Perm()), ModTime: e.info.ModTime()}
	switch {
	case m.IsDir():
		if tw == nil {
			return nil, nil
		}
		hdr.Typeflag, hdr.Name = tar.TypeDir, hdr.Name+"/"
		return nil, tw.WriteHeader(hdr)
	case m&fs.ModeSymlink != 0:
		target, err := os.Readlink(full)
		if err != nil {
			return nil, err
		}
		if tw != nil {
			hdr.Typeflag, hdr.Linkname = tar.TypeSymlink, target
			if err := tw.WriteHeader(hdr); err != nil {
				return nil, err
			}
		}
		return &apigen.WorkspaceTreeEntry{Path: e.rel, Type: apigen.WorkspaceTreeSymlink, Size: int64(len(target)), Target: &target}, nil
	default:
		f, err := os.Open(full)
		if err != nil {
			return nil, err
		}
		defer f.Close()
		size := e.info.Size()
		h := sha256.New()
		var dst io.Writer = h
		if tw != nil {
			hdr.Typeflag, hdr.Size = tar.TypeReg, size
			if err := tw.WriteHeader(hdr); err != nil {
				return nil, err
			}
			dst = io.MultiWriter(tw, h)
		}
		if _, err := io.CopyN(dst, f, size); err != nil {
			return nil, fmt.Errorf("%s: %w", full, err)
		}
		sum := hex.EncodeToString(h.Sum(nil))
		return &apigen.WorkspaceTreeEntry{Path: e.rel, Type: apigen.WorkspaceTreeFile, Mode: int(m.Perm()), Size: size, Sha256: &sum}, nil
	}
}

// ---- 路由 ----

func (r *Runtime) handleWorkspaceExport(w http.ResponseWriter, req *http.Request) {
	threads, err := wsThreadsQuery(req)
	if err != nil {
		writeErr(w, err)
		return
	}
	if !r.wsArchiveMu.TryLock() {
		writeErr(w, errf(http.StatusConflict, "busy", "another workspace export or import is in progress"))
		return
	}
	defer r.wsArchiveMu.Unlock()
	ctx := req.Context()
	snap, err := r.wsSnapshot(ctx, threads)
	if err != nil {
		writeErr(w, err)
		return
	}
	if n := snap.entryCount(); n > maxTarEntries {
		writeErr(w, errf(http.StatusRequestEntityTooLarge, "transfer_too_large", "workspace has %d entries, more than %d", n, maxTarEntries))
		return
	}
	w.Header().Set("Content-Type", "application/x-tar")
	w.Header().Set("Trailer", wsManifestTrailer)
	w.WriteHeader(http.StatusOK)
	tw := tar.NewWriter(w)
	ins, err := snap.emit(ctx, tw, true)
	if err != nil {
		// 响应头已发出：中止连接，让对端看到不完整的流而不是一个「成功」的残缺归档。
		r.log.Warn("workspace/export: stream aborted", "err", err)
		panic(http.ErrAbortHandler)
	}
	man := apigen.WorkspaceArchiveManifest{
		Version: wsManifestVersion, Root: ins.Root, Mode: ins.Mode, Threads: make([]apigen.ThreadID, 0, len(threads)), Inspect: ins,
	}
	for _, id := range threads {
		man.Threads = append(man.Threads, apigen.ThreadID(id))
	}
	body, err := json.Marshal(man)
	if err == nil {
		err = tw.WriteHeader(&tar.Header{Typeflag: tar.TypeReg, Name: wsManifestName, Mode: 0o644, Size: int64(len(body))})
	}
	if err == nil {
		_, err = tw.Write(body)
	}
	if err == nil {
		err = tw.Close()
	}
	if err != nil {
		r.log.Warn("workspace/export: stream aborted", "err", err)
		panic(http.ErrAbortHandler)
	}
	man.Inspect.TreeEntries = nil
	for m, l := range man.Inspect.Linked {
		l.TreeEntries = nil
		man.Inspect.Linked[m] = l
	}
	short, _ := json.Marshal(man)
	w.Header().Set(wsManifestTrailer, base64.StdEncoding.EncodeToString(short))
}

func (r *Runtime) handleWorkspaceInspect(w http.ResponseWriter, req *http.Request) {
	threads, err := wsThreadsQuery(req)
	if err != nil {
		writeErr(w, err)
		return
	}
	entries, err := boolQuery(req, "entries", false)
	if err != nil {
		writeErr(w, err)
		return
	}
	snap, err := r.wsSnapshot(req.Context(), threads)
	if err != nil {
		writeErr(w, err)
		return
	}
	ins, err := snap.emit(req.Context(), nil, entries)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, ins)
}

func (r *Runtime) handleWorkspaceImport(w http.ResponseWriter, req *http.Request) {
	if !r.wsArchiveMu.TryLock() {
		writeErr(w, errf(http.StatusConflict, "busy", "another workspace export or import is in progress"))
		return
	}
	defer r.wsArchiveMu.Unlock()
	if err := os.MkdirAll(r.tmpDir(), 0o700); err != nil {
		writeErr(w, err)
		return
	}
	stage, err := os.MkdirTemp(r.tmpDir(), "wsimport-")
	if err != nil {
		writeErr(w, err)
		return
	}
	defer os.RemoveAll(stage)
	st, err := wsExtract(req.Body, stage)
	if err == nil {
		_, err = io.Copy(io.Discard, req.Body) // tar 结尾之后的填充
	}
	if err != nil {
		writeErr(w, tarPutError(err))
		return
	}
	changed, err := r.wsApply(req.Context(), stage, st)
	if err != nil {
		writeErr(w, err)
		return
	}
	writeJSON(w, http.StatusOK, apigen.WorkspaceImportResult{Files: st.files, Bytes: st.bytes, SetupInputsChanged: changed})
}

// ---- 导入 ----

// wsStaged 是解进暂存目录的归档：暂存目录下是 repo/、threads/<id>/、linked/<挂载名>/、backup/（各自存在时）。
type wsStaged struct {
	man      *apigen.WorkspaceArchiveManifest
	repo     bool
	backup   bool
	threads  map[string]bool
	linked   map[string]bool
	dirModes map[string]os.FileMode // 条目名 → 权限；目录权限在落到最终位置后再设（暂存里的只读目录会挡住移出）
	files    int
	bytes    int64
}

// classify 校验条目名落在布局之内（见文件头），并记下它属于哪一段。
func (st *wsStaged) classify(name string, typ byte) error {
	top, rest, _ := strings.Cut(name, "/")
	isDir := typ == tar.TypeDir
	switch top {
	case wsManifestName:
		if rest != "" || typ != tar.TypeReg {
			return badRequest("entry %q: %s must be a regular file", name, wsManifestName)
		}
	case wsTarRepo, wsTarBackup:
		if rest == "" && !isDir {
			return badRequest("entry %q must be a directory", name)
		}
		if top == wsTarRepo {
			st.repo = true
		} else {
			st.backup = true
		}
	case wsTarThreads:
		if rest == "" {
			if !isDir {
				return badRequest("entry %q must be a directory", name)
			}
			return nil
		}
		id, sub, _ := strings.Cut(rest, "/")
		if !validThreadID(id) {
			return badRequest("entry %q: invalid thread id", name)
		}
		if sub == "" && !isDir {
			return badRequest("entry %q must be a directory", name)
		}
		st.threads[id] = true
	case wsTarLinked:
		if rest == "" {
			if !isDir {
				return badRequest("entry %q must be a directory", name)
			}
			return nil
		}
		mount, sub, _ := strings.Cut(rest, "/")
		if !mountname.Valid(mount) {
			return badRequest("entry %q: invalid mount name", name)
		}
		if sub == "" && !isDir {
			return badRequest("entry %q must be a directory", name)
		}
		st.linked[mount] = true
	default:
		return badRequest("entry %q is outside the archive layout", name)
	}
	return nil
}

// wsExtract 把归档解进暂存目录 stage（经 os.Root，不会写到 stage 之外）。条目名须规范、相对、不含 `..`，不得重复，
// 不得经过包里先放进来的符号链接或文件；只认目录、普通文件与符号链接。符号链接的目标原样保留（归档要与源端逐字节一致），
// 它不会被跟随着写入：后续条目经过它即 400，移到最终位置时也只是改名。
func wsExtract(body io.Reader, stage string) (*wsStaged, error) {
	root, err := os.OpenRoot(stage)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	st := &wsStaged{threads: map[string]bool{}, linked: map[string]bool{}, dirModes: map[string]os.FileMode{}}
	seen := map[string]byte{}
	tr := tar.NewReader(body)
	entries := 0
	for {
		hdr, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, err
		}
		if hdr.Typeflag == tar.TypeXGlobalHeader {
			continue
		}
		if entries++; entries > maxTarEntries {
			return nil, errf(http.StatusRequestEntityTooLarge, "transfer_too_large", "archive has more than %d entries", maxTarEntries)
		}
		name, ok := archiveName(hdr.Name)
		if !ok || name == "" {
			return nil, badRequest("entry %q: invalid path", hdr.Name)
		}
		if _, dup := seen[name]; dup {
			return nil, badRequest("entry %q: duplicate", hdr.Name)
		}
		for p := path.Dir(name); p != "."; p = path.Dir(p) {
			if t, ok := seen[p]; ok && t != tar.TypeDir {
				return nil, badRequest("entry %q goes through non-directory entry %q", hdr.Name, p)
			}
		}
		if err := st.classify(name, hdr.Typeflag); err != nil {
			return nil, err
		}
		seen[name] = hdr.Typeflag
		mode := os.FileMode(hdr.Mode & 0o777)
		switch {
		case name == wsManifestName:
			b, err := io.ReadAll(io.LimitReader(tr, wsMaxManifestBytes+1))
			if err != nil {
				return nil, err
			}
			if len(b) > wsMaxManifestBytes {
				return nil, errf(http.StatusRequestEntityTooLarge, "transfer_too_large", "%s exceeds %d bytes", wsManifestName, wsMaxManifestBytes)
			}
			var man apigen.WorkspaceArchiveManifest
			if err := json.Unmarshal(b, &man); err != nil {
				return nil, badRequest("%s: %v", wsManifestName, err)
			}
			st.man = &man
		case hdr.Typeflag == tar.TypeDir:
			if err := root.MkdirAll(name, 0o755); err != nil {
				return nil, err
			}
			st.dirModes[name] = mode
		case hdr.Typeflag == tar.TypeReg:
			if d := path.Dir(name); d != "." {
				if err := root.MkdirAll(d, 0o755); err != nil {
					return nil, err
				}
			}
			f, err := root.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode)
			if err != nil {
				return nil, err
			}
			n, err := io.Copy(f, tr)
			if cerr := f.Close(); err == nil {
				err = cerr
			}
			if err == nil {
				err = root.Chmod(name, mode)
			}
			if err != nil {
				return nil, err
			}
			st.files++
			st.bytes += n
		case hdr.Typeflag == tar.TypeSymlink:
			if hdr.Linkname == "" || strings.ContainsRune(hdr.Linkname, 0) {
				return nil, badRequest("entry %q: invalid symlink target", hdr.Name)
			}
			if d := path.Dir(name); d != "." {
				if err := root.MkdirAll(d, 0o755); err != nil {
					return nil, err
				}
			}
			if err := root.Symlink(hdr.Linkname, name); err != nil {
				return nil, err
			}
		default:
			return nil, badRequest("entry %q: type %q not allowed", hdr.Name, hdr.Typeflag)
		}
	}
	if err := st.validate(stage); err != nil {
		return nil, err
	}
	return st, nil
}

// validate 校验 manifest 与解出的内容相符。
func (st *wsStaged) validate(stage string) error {
	man := st.man
	switch {
	case man == nil:
		return badRequest("the archive has no %s", wsManifestName)
	case man.Version != wsManifestVersion:
		return badRequest("unsupported archive version %d", man.Version)
	case !man.Mode.Valid() || !man.Root.Valid():
		return badRequest("invalid manifest mode %q / root %q", man.Mode, man.Root)
	case man.Mode == apigen.WorkspaceArchivePlain && man.Root != apigen.WorkspaceRootWorkspace:
		return badRequest("a plain archive must have root %q", apigen.WorkspaceRootWorkspace)
	}
	if man.Mode == apigen.WorkspaceArchiveGit {
		if _, err := os.Lstat(filepath.Join(stage, wsTarRepo, ".git")); err != nil {
			return badRequest("a git archive must contain %s/.git", wsTarRepo)
		}
	}
	want := map[string]bool{}
	for _, id := range man.Threads {
		if !validThreadID(string(id)) {
			return badRequest("manifest: invalid thread id %q", id)
		}
		want[string(id)] = true
	}
	if !maps.Equal(want, st.threads) {
		return badRequest("manifest threads %v do not match the archive's %v", slices.Sorted(maps.Keys(want)), slices.Sorted(maps.Keys(st.threads)))
	}
	for m := range man.Inspect.Linked {
		if !st.linked[m] {
			return badRequest("manifest linked repository %q is not in the archive", m)
		}
	}
	for m := range st.linked {
		if _, ok := man.Inspect.Linked[m]; !ok {
			return badRequest("linked repository %q is not in the manifest", m)
		}
		if _, err := os.Lstat(filepath.Join(stage, wsTarLinked, m, ".git")); err != nil {
			return badRequest("linked repository %q must contain .git", m)
		}
	}
	return nil
}

// wsApply 把暂存的归档落到本机：先清掉工作区根里会被归档覆盖的内容（git：ls-files 列出的文件与 .git，被忽略的文件保留；
// plain：~/workspace 下全部），再把 repo/ 合并进去；会话目录、归档里的关联仓库目录与 ~/orb-backup 整体替换；最后设目录权限。
// 返回工作区根的 setup 输入（setupinputs.Files）在导入前后是否不同。
func (r *Runtime) wsApply(ctx context.Context, stage string, st *wsStaged) (bool, error) {
	home, err := filepath.EvalSymlinks(r.home)
	if err != nil {
		return false, fsError(err)
	}
	rootAbs := r.wsRootPath(st.man.Root)
	if err := os.MkdirAll(rootAbs, 0o755); err != nil {
		return false, fsError(err)
	}
	base, err := filepath.EvalSymlinks(rootAbs)
	if err != nil {
		return false, fsError(err)
	}
	if rel, ok := relTo(home, base); !ok || rel == "." || rel == ".oryn" || strings.HasPrefix(rel, ".oryn/") {
		return false, errf(http.StatusForbidden, "protected_path", "%s resolves to %s", st.man.Root, base)
	}
	before := setupInputsDigest(base)

	if st.man.Mode == apigen.WorkspaceArchivePlain {
		if err := clearDir(base); err != nil {
			return false, fsError(err)
		}
	} else if _, err := os.Lstat(filepath.Join(base, ".git")); err == nil {
		if err := r.wsClearGit(ctx, base, r.wsRootSkip(st.man.Root)); err != nil {
			return false, err
		}
	}
	if st.repo {
		if err := mergeInto(ctx, filepath.Join(stage, wsTarRepo), base); err != nil {
			return false, fsError(err)
		}
	}
	for id := range st.threads {
		dst := filepath.Join(r.threadsDir(), id)
		if err := os.RemoveAll(dst); err != nil {
			return false, fsError(err)
		}
		if err := movePathCtx(ctx, filepath.Join(stage, wsTarThreads, id), dst); err != nil {
			return false, fsError(err)
		}
	}
	backup := filepath.Join(r.home, wsBackupDir)
	if err := os.RemoveAll(backup); err != nil {
		return false, fsError(err)
	}
	if st.backup {
		if err := movePathCtx(ctx, filepath.Join(stage, wsTarBackup), backup); err != nil {
			return false, fsError(err)
		}
	}
	var linkedBase string
	if len(st.linked) > 0 {
		if linkedBase, err = r.wsApplyLinked(ctx, home, stage, st); err != nil {
			return false, err
		}
	}

	// 由深到浅设目录权限（字典序倒序时子目录先于父目录）
	for _, name := range slices.Backward(slices.Sorted(maps.Keys(st.dirModes))) {
		var dst string
		top, rest, _ := strings.Cut(name, "/")
		switch top {
		case wsTarRepo:
			dst = filepath.Join(base, filepath.FromSlash(rest))
		case wsTarThreads:
			if rest == "" {
				continue
			}
			dst = filepath.Join(r.threadsDir(), filepath.FromSlash(rest))
		case wsTarBackup:
			dst = filepath.Join(backup, filepath.FromSlash(rest))
		case wsTarLinked:
			if rest == "" {
				continue
			}
			dst = filepath.Join(linkedBase, filepath.FromSlash(rest))
		default:
			continue
		}
		if err := os.Chmod(dst, st.dirModes[name]); err != nil {
			return false, fsError(err)
		}
	}
	return setupInputsDigest(base) != before, nil
}

// wsApplyLinked 把归档里的关联仓库整目录替换到 ~/workspace/linked/<挂载名>（暂存目录里的内容改名过去），并把它们记进
// linked-repos.json 为克隆成功：验收沙箱与还没跑过关联仓库步骤的新 orb 上，比对、文件根与提示词都据此认出它们；其余字段
// 保留已有记录（之后的 resume.run / linked.apply 按控制面清单重写，已有检出不再克隆）。在 setup 互斥下进行，不与克隆交错。
// 返回 ~/workspace/linked 展开符号链接后的路径。
func (r *Runtime) wsApplyLinked(ctx context.Context, home, stage string, st *wsStaged) (string, error) {
	if err := r.acquireSetup(ctx); err != nil {
		return "", err
	}
	defer r.releaseSetup()
	if err := os.MkdirAll(r.linkedRoot(), 0o755); err != nil {
		return "", fsError(err)
	}
	base, err := filepath.EvalSymlinks(r.linkedRoot())
	if err != nil {
		return "", fsError(err)
	}
	if rel, ok := relTo(home, base); !ok || rel == "." || rel == ".oryn" || strings.HasPrefix(rel, ".oryn/") {
		return "", errf(http.StatusForbidden, "protected_path", "%s resolves to %s", r.linkedRoot(), base)
	}
	mounts := slices.Sorted(maps.Keys(st.linked))
	for _, m := range mounts {
		dst := filepath.Join(base, m)
		if err := os.RemoveAll(dst); err != nil {
			return "", fsError(err)
		}
		if err := movePathCtx(ctx, filepath.Join(stage, wsTarLinked, m), dst); err != nil {
			return "", fsError(err)
		}
	}
	// 导入的检出取代了同名的种子：之后不能再按种子移动或删除
	if err := r.forgetLinkedSeeds(mounts); err != nil {
		return "", fsError(err)
	}
	recs := r.readLinkedRecords()
	for _, m := range mounts {
		i := slices.IndexFunc(recs, func(rec linkedRecord) bool { return rec.Mount == m })
		if i < 0 {
			recs = append(recs, linkedRecord{Mount: m})
			i = len(recs) - 1
		}
		recs[i].Path, recs[i].Ok, recs[i].Error = r.linkedMountDir(m), true, ""
	}
	if err := r.writeLinkedArtifacts(recs); err != nil {
		return "", fsError(err)
	}
	r.envMu.Lock()
	if r.setupEnv == nil {
		r.setupEnv = map[string]string{}
	}
	for _, m := range mounts {
		r.setupEnv[mountname.EnvKey(m)] = r.linkedMountDir(m)
	}
	r.envMu.Unlock()
	return base, nil
}

// wsClearGit 删除 git 工作区 base 里会被归档覆盖的内容：ls-files 列出的文件、整个 .git（嵌套仓库与子模块同样），以及因此变空的
// 目录；被忽略的文件（项目快照装好的依赖）原样保留。skip 里的目录（本机的关联仓库挂载）不动。
func (r *Runtime) wsClearGit(ctx context.Context, base string, skip map[string]bool) error {
	m := map[string]fsTarEntry{}
	if err := r.wsCollectGit(ctx, base, "", m, skip); err != nil {
		return err
	}
	for _, name := range slices.Backward(slices.Sorted(maps.Keys(m))) {
		full := filepath.Join(base, filepath.FromSlash(name))
		var err error
		switch {
		case !m[name].info.IsDir():
			err = os.Remove(full)
		case path.Base(name) == ".git":
			err = os.RemoveAll(full)
		default:
			_ = os.Remove(full) // 还有被忽略的文件就留着
		}
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return fsError(err)
		}
	}
	return nil
}

// clearDir 删除目录 dir 下的全部条目（dir 本身保留）。
func clearDir(dir string) error {
	des, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	for _, de := range des {
		if err := os.RemoveAll(filepath.Join(dir, de.Name())); err != nil {
			return err
		}
	}
	return nil
}

// mergeInto 把暂存目录 src 的内容移进已存在的目录 dst：dst 里没有的目录整棵改名过去；已有的目录递归合并；文件与符号链接
// 改名替换同名条目（挡路的目录先删掉）；dst 里挡在目录位置上的文件或符号链接先删掉，所以写入从不跟随 dst 里的符号链接。
func mergeInto(ctx context.Context, src, dst string) error {
	return filepath.WalkDir(src, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if p == src {
			return nil
		}
		rel, err := filepath.Rel(src, p)
		if err != nil {
			return err
		}
		target := filepath.Join(dst, rel)
		fi, lerr := os.Lstat(target)
		if lerr != nil && !errors.Is(lerr, fs.ErrNotExist) {
			return lerr
		}
		exists := lerr == nil
		if d.IsDir() {
			if exists && fi.IsDir() {
				return nil
			}
			if exists {
				if err := os.Remove(target); err != nil {
					return err
				}
			}
			if err := movePathCtx(ctx, p, target); err != nil {
				return err
			}
			return filepath.SkipDir
		}
		if exists && fi.IsDir() {
			if err := os.RemoveAll(target); err != nil {
				return err
			}
		}
		return movePathCtx(ctx, p, target)
	})
}
