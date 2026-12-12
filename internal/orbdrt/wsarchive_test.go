package orbdrt

import (
	"archive/tar"
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/wsinspect"
)

// M39 S1：工作区导出 / 导入 / 比对的恢复验收（docs/plan-m39.md 步骤 S1）。两个 Runtime 各用一个临时 $HOME，源端用真实 git 构造。

var wsThreads = []string{"thr_a", "thr_b"}

// wsGitRaw 在 dir 里执行 git，返回原样的 stdout。
func wsGitRaw(t *testing.T, dir string, args ...string) []byte {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-c", "user.name=t", "-c", "user.email=t@example.com", "-c", "init.defaultBranch=main"}, args...)...)
	cmd.Dir = dir
	// 不取可选锁：测试里比较两端的 status / diff 时不能顺手刷新 .git/index（它在字节级清单里）。
	cmd.Env = append(os.Environ(), "GIT_CONFIG_NOSYSTEM=1", "GIT_OPTIONAL_LOCKS=0", "HOME="+dir)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	require.NoError(t, err, stderr.String())
	return out
}

func wsWrite(t *testing.T, p, data string, mode os.FileMode) {
	t.Helper()
	require.NoError(t, os.MkdirAll(filepath.Dir(p), 0o755))
	require.NoError(t, os.WriteFile(p, []byte(data), mode))
	require.NoError(t, os.Chmod(p, mode))
}

func wsLines(n int, edit map[int]string) string {
	var b strings.Builder
	for i := 1; i <= n; i++ {
		if s, ok := edit[i]; ok {
			b.WriteString(s + "\n")
			continue
		}
		fmt.Fprintf(&b, "line %d\n", i)
	}
	return b.String()
}

func wsBinary() string {
	b := make([]byte, 0, 512)
	for i := range 512 {
		b = append(b, byte(i*7))
	}
	return string(b)
}

// wsCommon 建两个线程会话目录（含子 agent 产物子目录与二进制文件）与 ~/orb-backup。
func wsCommon(t *testing.T, home string) {
	t.Helper()
	for _, id := range wsThreads {
		dir := filepath.Join(home, ".oryn", "threads", id)
		wsWrite(t, filepath.Join(dir, "2026-01-01T00-00-00_main.jsonl"), `{"type":"session","id":"`+id+`"}`+"\n", 0o644)
		wsWrite(t, filepath.Join(dir, "2026-01-01T00-00-00_main", "task-1.jsonl"), `{"type":"subagent"}`+"\n", 0o644)
		wsWrite(t, filepath.Join(dir, "2026-01-01T00-00-00_main", "out", "blob.bin"), wsBinary()+id, 0o600)
	}
	wsWrite(t, filepath.Join(home, wsBackupDir, "notes.txt"), "keep me\n", 0o644)
	wsWrite(t, filepath.Join(home, wsBackupDir, "build", "artifact.bin"), wsBinary(), 0o755)
}

func wsRepo(home string) string { return filepath.Join(home, "workspace", "repo") }

// partial_staged：a.txt 改三处，只暂存第一处；另有已暂存的新文件、未跟踪 u.txt、被忽略的 node_modules/x、已删除的已跟踪文件、
// 可执行位文件与符号链接。
func wsPartialStaged(t *testing.T, home string) {
	t.Helper()
	repo := wsRepo(home)
	require.NoError(t, os.MkdirAll(repo, 0o755))
	gitRun(t, repo, "init", "-q")
	wsWrite(t, filepath.Join(repo, ".gitignore"), "node_modules/\n", 0o644)
	wsWrite(t, filepath.Join(repo, "a.txt"), wsLines(30, nil), 0o644)
	wsWrite(t, filepath.Join(repo, "gone.txt"), "to be deleted\n", 0o644)
	wsWrite(t, filepath.Join(repo, "run.sh"), "#!/bin/sh\necho hi\n", 0o755)
	wsWrite(t, filepath.Join(repo, ".oryn", "setup"), "#!/bin/sh\nexit 0\n", 0o755)
	wsWrite(t, filepath.Join(repo, "dir", "deep.txt"), "deep\n", 0o644)
	require.NoError(t, os.Symlink("a.txt", filepath.Join(repo, "link")))
	gitRun(t, repo, "add", ".")
	gitRun(t, repo, "commit", "-q", "-m", "base")

	// 只含第一处改动的补丁 → git apply --cached（等价于 git add -p 只选第一块）
	wsWrite(t, filepath.Join(repo, "a.txt"), wsLines(30, map[int]string{2: "first change"}), 0o644)
	patch := wsGitRaw(t, repo, "diff")
	wsWrite(t, filepath.Join(repo, "a.txt"), wsLines(30, map[int]string{2: "first change", 25: "second change"}), 0o644)
	wsWrite(t, filepath.Join(home, "p1.patch"), string(patch), 0o644)
	gitRun(t, repo, "apply", "--cached", filepath.Join(home, "p1.patch"))
	wsWrite(t, filepath.Join(repo, "a.txt"), wsLines(30, map[int]string{2: "first change", 13: "third change", 25: "second change"}), 0o644)

	wsWrite(t, filepath.Join(repo, "new.txt"), "staged new file\n", 0o644)
	gitRun(t, repo, "add", "new.txt")
	wsWrite(t, filepath.Join(repo, "u.txt"), "untracked one\n", 0o644)
	wsWrite(t, filepath.Join(repo, "tools", "u.sh"), "#!/bin/sh\n", 0o755)
	wsWrite(t, filepath.Join(repo, "node_modules", "x"), "ignored\n", 0o644)
	require.NoError(t, os.Remove(filepath.Join(repo, "gone.txt")))
	require.NoError(t, os.Symlink("../u.txt", filepath.Join(repo, "dir", "ulink")))

	// 前提：确实是「部分暂存」
	assert.Contains(t, string(wsGitRaw(t, repo, "diff", "--cached")), "first change")
	assert.NotContains(t, string(wsGitRaw(t, repo, "diff", "--cached")), "second change")
	assert.Contains(t, string(wsGitRaw(t, repo, "diff")), "second change")
}

// branches_stash：三个本地分支、轻量与附注 tag、两次 stash（第二次带未跟踪文件）、HEAD 分离。
func wsBranchesStash(t *testing.T, home string) {
	t.Helper()
	repo := wsRepo(home)
	require.NoError(t, os.MkdirAll(repo, 0o755))
	gitRun(t, repo, "init", "-q")
	wsWrite(t, filepath.Join(repo, ".gitignore"), "node_modules/\n", 0o644)
	wsWrite(t, filepath.Join(repo, "f.txt"), "base\n", 0o644)
	gitRun(t, repo, "add", ".")
	gitRun(t, repo, "commit", "-q", "-m", "base")
	for _, b := range []string{"b1", "b2", "b3"} {
		gitRun(t, repo, "checkout", "-q", "-b", b, "main")
		wsWrite(t, filepath.Join(repo, b+".txt"), b+"\n", 0o644)
		gitRun(t, repo, "add", b+".txt")
		gitRun(t, repo, "commit", "-q", "-m", b)
	}
	gitRun(t, repo, "checkout", "-q", "main")
	gitRun(t, repo, "tag", "lt", "b1")
	gitRun(t, repo, "tag", "-a", "at", "-m", "annotated", "b2")
	wsWrite(t, filepath.Join(repo, "f.txt"), "stash one\n", 0o644)
	gitRun(t, repo, "stash", "push", "-q", "-m", "one")
	wsWrite(t, filepath.Join(repo, "f.txt"), "stash two\n", 0o644)
	wsWrite(t, filepath.Join(repo, "stashed-untracked.txt"), "u\n", 0o644)
	gitRun(t, repo, "stash", "push", "-q", "--include-untracked", "-m", "two")
	gitRun(t, repo, "checkout", "-q", "--detach", "b2")
	// 未跟踪的嵌套仓库：递归带上它的 .git 与文件（含未提交的改动）
	nested := filepath.Join(repo, "nested")
	require.NoError(t, os.MkdirAll(nested, 0o755))
	gitRun(t, nested, "init", "-q")
	wsWrite(t, filepath.Join(nested, "n.txt"), "n\n", 0o644)
	gitRun(t, nested, "add", ".")
	gitRun(t, nested, "commit", "-q", "-m", "nested")
	wsWrite(t, filepath.Join(nested, "n.txt"), "n dirty\n", 0o644)
	wsWrite(t, filepath.Join(repo, "u.txt"), "untracked\n", 0o644)
}

// shallow：上游 5 个提交，--depth 1 克隆后再提交一次并暂存一处改动。
func wsShallow(t *testing.T, home string) {
	t.Helper()
	up := filepath.Join(t.TempDir(), "up")
	require.NoError(t, os.MkdirAll(up, 0o755))
	gitRun(t, up, "init", "-q")
	wsWrite(t, filepath.Join(up, ".gitignore"), "node_modules/\n", 0o644)
	for i := 1; i <= 5; i++ {
		wsWrite(t, filepath.Join(up, "f.txt"), fmt.Sprintf("v%d\n", i), 0o644)
		gitRun(t, up, "add", ".")
		gitRun(t, up, "commit", "-q", "-m", fmt.Sprintf("c%d", i))
	}
	ws := filepath.Join(home, "workspace")
	require.NoError(t, os.MkdirAll(ws, 0o755))
	gitRun(t, ws, "clone", "-q", "--depth", "1", "file://"+up, "repo")
	repo := wsRepo(home)
	wsWrite(t, filepath.Join(repo, "local.txt"), "local\n", 0o644)
	gitRun(t, repo, "add", "local.txt")
	gitRun(t, repo, "commit", "-q", "-m", "local")
	wsWrite(t, filepath.Join(repo, "f.txt"), "staged\n", 0o644)
	gitRun(t, repo, "add", "f.txt")
	wsWrite(t, filepath.Join(repo, "u.txt"), "untracked\n", 0o644)
	assert.Equal(t, "true", gitOut(t, repo, "rev-parse", "--is-shallow-repository"))
}

// plain：~/workspace 没有 .git。
func wsPlain(t *testing.T, home string) {
	t.Helper()
	ws := filepath.Join(home, "workspace")
	wsWrite(t, filepath.Join(ws, "notes.md"), "# plain\n", 0o644)
	wsWrite(t, filepath.Join(ws, "sub", "data.bin"), wsBinary(), 0o600)
	wsWrite(t, filepath.Join(ws, "sub", "run.sh"), "#!/bin/sh\n", 0o755)
	require.NoError(t, os.Symlink("sub/data.bin", filepath.Join(ws, "link")))
}

// wsPrepTarget 在目标端放一个旧仓库（已跟踪 old.txt）与一个被忽略的依赖目录。
func wsPrepTarget(t *testing.T, home string) {
	t.Helper()
	repo := wsRepo(home)
	require.NoError(t, os.MkdirAll(repo, 0o755))
	gitRun(t, repo, "init", "-q")
	wsWrite(t, filepath.Join(repo, ".gitignore"), "node_modules/\n", 0o644)
	wsWrite(t, filepath.Join(repo, "old.txt"), "old\n", 0o644)
	gitRun(t, repo, "add", ".")
	gitRun(t, repo, "commit", "-q", "-m", "old")
	wsWrite(t, filepath.Join(repo, "node_modules", "dep", "index.js"), "module.exports = 1\n", 0o644)
	wsWrite(t, filepath.Join(home, ".oryn", "threads", "thr_a", "stale.jsonl"), "stale\n", 0o644)
	wsWrite(t, filepath.Join(home, wsBackupDir, "stale.txt"), "stale\n", 0o644)
}

type wsSide struct {
	rt *Runtime
	o  *orbHTTP
}

func wsStart(t *testing.T) wsSide {
	t.Helper()
	cp := newFakeCP(t)
	rt := startRuntime(t, cp, nil)
	return wsSide{rt: rt, o: newOrbHTTP(t, cp, rt)}
}

func wsThreadQ(extra url.Values) url.Values {
	q := url.Values{"thread": wsThreads}
	for k, v := range extra {
		q[k] = v
	}
	return q
}

func (s wsSide) inspect(t *testing.T) apigen.WorkspaceInspect {
	t.Helper()
	var ins apigen.WorkspaceInspect
	s.o.json(http.MethodGet, "/workspace/inspect", wsThreadQ(url.Values{"entries": {"1"}}), nil, http.StatusOK, &ins)
	return ins
}

// export 导出并返回 tar 字节、trailer 里的 manifest 与 tar 末尾的 manifest。
func (s wsSide) export(t *testing.T) ([]byte, apigen.WorkspaceArchiveManifest, apigen.WorkspaceArchiveManifest) {
	t.Helper()
	resp, body := s.o.do(http.MethodGet, "/workspace/export", wsThreadQ(nil), nil, nil)
	require.Equal(t, http.StatusOK, resp.StatusCode, string(body))
	assert.Equal(t, "application/x-tar", resp.Header.Get("Content-Type"))
	raw, err := base64.StdEncoding.DecodeString(resp.Trailer.Get(wsManifestTrailer))
	require.NoError(t, err)
	var short apigen.WorkspaceArchiveManifest
	require.NoError(t, json.Unmarshal(raw, &short), string(raw))

	tr := tar.NewReader(bytes.NewReader(body))
	var last string
	var full apigen.WorkspaceArchiveManifest
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		require.NoError(t, err)
		last = hdr.Name
		if hdr.Name == wsManifestName {
			b, err := io.ReadAll(tr)
			require.NoError(t, err)
			require.NoError(t, json.Unmarshal(b, &full))
		}
	}
	assert.Equal(t, wsManifestName, last, "manifest.json 是最后一个条目")
	return body, short, full
}

func (s wsSide) importTar(t *testing.T, body []byte) apigen.WorkspaceImportResult {
	t.Helper()
	resp, b := s.o.do(http.MethodPut, "/workspace/import", nil, bytes.NewReader(body), nil)
	require.Equal(t, http.StatusOK, resp.StatusCode, string(b))
	var res apigen.WorkspaceImportResult
	require.NoError(t, json.Unmarshal(b, &res))
	return res
}

type wsStat struct {
	size  int64
	mtime time.Time
	mode  fs.FileMode
}

func wsStatTree(t *testing.T, root string) map[string]wsStat {
	t.Helper()
	out := map[string]wsStat{}
	require.NoError(t, filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		require.NoError(t, err)
		fi, err := d.Info()
		require.NoError(t, err)
		out[p] = wsStat{size: fi.Size(), mtime: fi.ModTime(), mode: fi.Mode()}
		return nil
	}))
	return out
}

func TestWorkspaceArchiveRoundTrip(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	cases := []struct {
		name  string
		build func(t *testing.T, home string)
		mode  apigen.WorkspaceArchiveMode
	}{
		{"partial_staged", wsPartialStaged, apigen.WorkspaceArchiveGit},
		{"branches_stash", wsBranchesStash, apigen.WorkspaceArchiveGit},
		{"shallow", wsShallow, apigen.WorkspaceArchiveGit},
		{"plain", wsPlain, apigen.WorkspaceArchivePlain},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			src, dst := wsStart(t), wsStart(t)
			tc.build(t, src.rt.home)
			wsCommon(t, src.rt.home)
			wsPrepTarget(t, dst.rt.home)
			srcRepo, dstRepo := wsRepo(src.rt.home), wsRepo(dst.rt.home)

			var before map[string]wsStat
			if tc.mode == apigen.WorkspaceArchiveGit {
				before = wsStatTree(t, filepath.Join(srcRepo, ".git"))
			}
			body, short, full := src.export(t)
			srcIns := src.inspect(t)
			if tc.mode == apigen.WorkspaceArchiveGit {
				assert.Equal(t, before, wsStatTree(t, filepath.Join(srcRepo, ".git")), "导出与比对不改写源仓库的 .git")
			}

			assert.Equal(t, 1, full.Version)
			assert.Equal(t, tc.mode, full.Mode)
			assert.Equal(t, []apigen.ThreadID{"thr_a", "thr_b"}, full.Threads)
			assert.Equal(t, srcIns, full.Inspect, "导出流里同一遍算出的清单与随后的 inspect 一致")
			assert.Nil(t, short.Inspect.TreeEntries, "trailer 不带逐项清单")
			full.Inspect.TreeEntries = nil
			assert.Equal(t, full, short)
			assert.NotEmpty(t, srcIns.Threads["thr_a"])
			assert.NotEmpty(t, srcIns.Backup)

			res := dst.importTar(t, body)
			assert.Positive(t, res.Files)
			assert.Positive(t, res.Bytes)
			assert.Equal(t, tc.name == "partial_staged", res.SetupInputsChanged, "只有 partial_staged 带 .oryn/setup，目标端旧仓库没有")
			assert.Empty(t, tmpResidue(t, dst.rt), "暂存目录已清理")

			dstIns := dst.inspect(t)
			assert.True(t, wsinspect.Diff(srcIns, dstIns).OK(), "mismatch: %s", wsinspect.Diff(srcIns, dstIns))
			assert.Equal(t, srcIns, dstIns)

			// 会话目录与备份目录整体替换，二进制逐字节一致
			blob := filepath.Join(".oryn", "threads", "thr_b", "2026-01-01T00-00-00_main", "out", "blob.bin")
			assert.Equal(t, readFile(t, filepath.Join(src.rt.home, blob)), readFile(t, filepath.Join(dst.rt.home, blob)))
			assert.NoFileExists(t, filepath.Join(dst.rt.home, ".oryn", "threads", "thr_a", "stale.jsonl"))
			assert.NoFileExists(t, filepath.Join(dst.rt.home, wsBackupDir, "stale.txt"))
			assert.FileExists(t, filepath.Join(dst.rt.home, wsBackupDir, "build", "artifact.bin"))

			if tc.mode == apigen.WorkspaceArchivePlain {
				assert.NoDirExists(t, dstRepo, "plain 归档替换整个 ~/workspace")
				return
			}
			assert.FileExists(t, filepath.Join(dstRepo, "node_modules", "dep", "index.js"), "目标端被忽略的依赖目录保留")
			assert.NoFileExists(t, filepath.Join(dstRepo, "old.txt"), "目标端旧仓库的已跟踪文件被清掉")
			// `git diff` 不论可选锁都会顺手刷新 .git/index 的 stat 缓存：比较完把索引字节放回去，后面的比对仍以导入后的原样为准。
			index := filepath.Join(dstRepo, ".git", "index")
			saved := readFile(t, index)
			for _, args := range [][]string{{"diff", "--cached"}, {"diff"}, {"status", "--porcelain=v2", "--branch", "--untracked-files=all"}, {"log", "--all", "--format=%H %s"}} {
				assert.Equal(t, string(wsGitRaw(t, srcRepo, args...)), string(wsGitRaw(t, dstRepo, args...)), "git %v", args)
			}
			require.NoError(t, os.WriteFile(index, []byte(saved), 0o644))

			switch tc.name {
			case "partial_staged":
				assert.FileExists(t, filepath.Join(dstRepo, "u.txt"))
				assert.NoFileExists(t, filepath.Join(dstRepo, "node_modules", "x"), "被忽略的文件不导出")
				assert.NoFileExists(t, filepath.Join(dstRepo, "gone.txt"))
				fi, err := os.Stat(filepath.Join(dstRepo, "run.sh"))
				require.NoError(t, err)
				assert.Equal(t, fs.FileMode(0o755), fi.Mode().Perm())
				target, err := os.Readlink(filepath.Join(dstRepo, "link"))
				require.NoError(t, err)
				assert.Equal(t, "a.txt", target)
				wsByteNegatives(t, dst, srcIns)
			case "branches_stash":
				list := wsGitRaw(t, dstRepo, "stash", "list")
				assert.Len(t, strings.Split(strings.TrimSpace(string(list)), "\n"), 2)
				assert.Equal(t, string(wsGitRaw(t, srcRepo, "stash", "list")), string(list))
				assert.Equal(t, string(wsGitRaw(t, srcRepo, "stash", "show", "-p", "--include-untracked", "stash@{0}")),
					string(wsGitRaw(t, dstRepo, "stash", "show", "-p", "--include-untracked", "stash@{0}")))
				assert.Equal(t, "HEAD", gitOut(t, dstRepo, "rev-parse", "--abbrev-ref", "HEAD"), "HEAD 仍是分离的")
				assert.Equal(t, string(wsGitRaw(t, filepath.Join(srcRepo, "nested"), "log", "--format=%H")), string(wsGitRaw(t, filepath.Join(dstRepo, "nested"), "log", "--format=%H")))
				assert.Equal(t, "n dirty\n", readFile(t, filepath.Join(dstRepo, "nested", "n.txt")))
				assert.True(t, strings.HasPrefix(dstIns.Head, "sha:"))
				var names []string
				for _, r := range dstIns.Refs {
					names = append(names, r.Name)
				}
				assert.Subset(t, names, []string{"refs/heads/b1", "refs/heads/b2", "refs/heads/b3", "refs/heads/main", "refs/stash", "refs/tags/at", "refs/tags/lt"})
			case "shallow":
				assert.Equal(t, readFile(t, filepath.Join(srcRepo, ".git", "shallow")), readFile(t, filepath.Join(dstRepo, ".git", "shallow")))
				assert.Equal(t, "true", gitOut(t, dstRepo, "rev-parse", "--is-shallow-repository"))
				assert.NotEmpty(t, dstIns.Shallow)
			}
		})
	}
}

// wsByteNegatives：状态相同而字节不同的改动只有 tree 能发现，且报出首个差异路径；符号链接与可执行位同样让 tree 不相等。
func wsByteNegatives(t *testing.T, dst wsSide, srcIns apigen.WorkspaceInspect) {
	t.Helper()
	dstRepo := wsRepo(dst.rt.home)
	restore := func(rel, data string, mode os.FileMode) {
		wsWrite(t, filepath.Join(dstRepo, rel), data, mode)
		assert.True(t, wsinspect.Diff(srcIns, dst.inspect(t)).OK(), "restored %s", rel)
	}

	// 已是 M 的已跟踪文件换成另一份同样有改动的内容
	orig := readFile(t, filepath.Join(dstRepo, "a.txt"))
	wsWrite(t, filepath.Join(dstRepo, "a.txt"), wsLines(30, map[int]string{2: "first change", 13: "other third", 25: "second change"}), 0o644)
	ins := dst.inspect(t)
	assert.Equal(t, srcIns.Status, ins.Status, "status 看不出内容差异")
	assert.NotEqual(t, srcIns.Tree, ins.Tree)
	assert.Equal(t, wsinspect.Mismatch{Field: "tree", Path: "a.txt"}, wsinspect.Diff(srcIns, ins))
	assert.Equal(t, "tree:a.txt", wsinspect.Diff(srcIns, ins).String())
	restore("a.txt", orig, 0o644)

	// 未跟踪文件改成同长度的不同内容
	orig = readFile(t, filepath.Join(dstRepo, "u.txt"))
	wsWrite(t, filepath.Join(dstRepo, "u.txt"), strings.ToUpper(orig), 0o644)
	ins = dst.inspect(t)
	assert.Equal(t, srcIns.Status, ins.Status)
	assert.Equal(t, wsinspect.Mismatch{Field: "tree", Path: "u.txt"}, wsinspect.Diff(srcIns, ins))
	restore("u.txt", orig, 0o644)

	// 符号链接改指别处（未跟踪的 dir/ulink，status 不变）
	link := filepath.Join(dstRepo, "dir", "ulink")
	require.NoError(t, os.Remove(link))
	require.NoError(t, os.Symlink("../new.txt", link))
	ins = dst.inspect(t)
	assert.Equal(t, srcIns.Status, ins.Status)
	assert.NotEqual(t, srcIns.Tree, ins.Tree)
	assert.Equal(t, "dir/ulink", wsinspect.FirstEntryDiff(srcIns.TreeEntries, ins.TreeEntries))
	require.NoError(t, os.Remove(link))
	require.NoError(t, os.Symlink("../u.txt", link))

	// 去掉可执行位（未跟踪的 tools/u.sh，status 不变；已跟踪的 run.sh 同样让 tree 不相等）
	for _, rel := range []string{"tools/u.sh", "run.sh"} {
		p := filepath.Join(dstRepo, filepath.FromSlash(rel))
		require.NoError(t, os.Chmod(p, 0o644))
		ins = dst.inspect(t)
		assert.NotEqual(t, srcIns.Tree, ins.Tree, rel)
		assert.Equal(t, rel, wsinspect.FirstEntryDiff(srcIns.TreeEntries, ins.TreeEntries))
		if rel == "tools/u.sh" {
			assert.Equal(t, srcIns.Status, ins.Status)
		}
		require.NoError(t, os.Chmod(p, 0o755))
	}
	assert.True(t, wsinspect.Diff(srcIns, dst.inspect(t)).OK())
}

// wsTar 按顺序写出条目。
type wsTarEnt struct {
	name, link, body string
	typ              byte
}

func wsTarBytes(t *testing.T, ents ...wsTarEnt) []byte {
	t.Helper()
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	for _, e := range ents {
		hdr := &tar.Header{Name: e.name, Typeflag: e.typ, Mode: 0o644, Linkname: e.link, Size: int64(len(e.body))}
		if e.typ == tar.TypeDir {
			hdr.Mode = 0o755
		}
		if e.typ != tar.TypeReg {
			hdr.Size = 0
		}
		require.NoError(t, tw.WriteHeader(hdr))
		if e.typ == tar.TypeReg {
			_, err := tw.Write([]byte(e.body))
			require.NoError(t, err)
		}
	}
	require.NoError(t, tw.Close())
	return buf.Bytes()
}

// 负例：tar 穿越（../x、绝对路径、经过符号链接写入）与布局之外的条目 → 400，盘上不留东西；导出缺失的会话目录 → 400。
func TestWorkspaceArchiveRejects(t *testing.T) {
	s := wsStart(t)
	home := s.rt.home
	plainMan := `{"version":1,"root":"workspace","mode":"plain","threads":[],"inspect":{}}`
	cases := map[string][]wsTarEnt{
		"dotdot": {{name: "repo/", typ: tar.TypeDir}, {name: "repo/../../x", typ: tar.TypeReg, body: "x"}},
		"parent": {{name: "../x", typ: tar.TypeReg, body: "x"}},
		"abs":    {{name: "/tmp/oryn-ws-abs", typ: tar.TypeReg, body: "x"}},
		"symlink_traversal": {
			{name: "repo/", typ: tar.TypeDir},
			{name: "repo/evil", typ: tar.TypeSymlink, link: "../../../.."},
			{name: "repo/evil/pwned", typ: tar.TypeReg, body: "x"},
			{name: wsManifestName, typ: tar.TypeReg, body: plainMan},
		},
		"outside_layout": {{name: "etc/x", typ: tar.TypeReg, body: "x"}},
		"bad_thread":     {{name: "threads/a b/../x", typ: tar.TypeReg, body: "x"}},
		"hardlink":       {{name: "repo/", typ: tar.TypeDir}, {name: "repo/h", typ: tar.TypeLink, link: "/etc/passwd"}},
		"no_manifest":    {{name: "repo/", typ: tar.TypeDir}, {name: "repo/a", typ: tar.TypeReg, body: "a"}},
		"threads_mismatch": {
			{name: "threads/thr_x/", typ: tar.TypeDir},
			{name: wsManifestName, typ: tar.TypeReg, body: plainMan},
		},
		"git_without_dotgit": {
			{name: "repo/", typ: tar.TypeDir},
			{name: wsManifestName, typ: tar.TypeReg, body: `{"version":1,"root":"workspace/repo","mode":"git","threads":[],"inspect":{}}`},
		},
	}
	for name, ents := range cases {
		resp, b := s.o.do(http.MethodPut, "/workspace/import", nil, bytes.NewReader(wsTarBytes(t, ents...)), nil)
		assert.Equal(t, "invalid_request", s.o.errCode(resp, b, http.StatusBadRequest), name)
	}
	assert.NoFileExists(t, "/tmp/oryn-ws-abs")
	assert.NoFileExists(t, filepath.Join(filepath.Dir(home), "pwned"))
	assert.NoDirExists(t, filepath.Join(home, "workspace"), "被拒的导入不动工作区")
	assert.Empty(t, tmpResidue(t, s.rt))

	// 导出 / 比对缺失的会话目录
	resp, b := s.o.do(http.MethodGet, "/workspace/export", url.Values{"thread": {"thr_missing"}}, nil, nil)
	assert.Equal(t, "session_missing", s.o.errCode(resp, b, http.StatusBadRequest))
	resp, b = s.o.do(http.MethodGet, "/workspace/inspect", url.Values{"thread": {"thr_missing"}}, nil, nil)
	assert.Equal(t, "session_missing", s.o.errCode(resp, b, http.StatusBadRequest))
	resp, b = s.o.do(http.MethodGet, "/workspace/export", url.Values{"thread": {".."}}, nil, nil)
	assert.Equal(t, "invalid_request", s.o.errCode(resp, b, http.StatusBadRequest))
}

// 导出与导入同一时刻只有一个：另一个在途时回 409 busy。
func TestWorkspaceArchiveBusy(t *testing.T) {
	s := wsStart(t)
	s.rt.wsArchiveMu.Lock()
	resp, b := s.o.do(http.MethodPut, "/workspace/import", nil, bytes.NewReader(wsTarBytes(t)), nil)
	assert.Equal(t, "busy", s.o.errCode(resp, b, http.StatusConflict))
	resp, b = s.o.do(http.MethodGet, "/workspace/export", nil, nil, nil)
	assert.Equal(t, "busy", s.o.errCode(resp, b, http.StatusConflict))
	s.rt.wsArchiveMu.Unlock()
	var ins apigen.WorkspaceInspect
	s.o.json(http.MethodGet, "/workspace/inspect", nil, nil, http.StatusOK, &ins)
}

// runner 没有工作区归档。
func TestWorkspaceArchiveNotOnRunner(t *testing.T) {
	rt := &Runtime{runner: &runnerState{}}
	for _, rq := range []struct{ method, path string }{
		{http.MethodGet, "/workspace/export"}, {http.MethodPut, "/workspace/import"}, {http.MethodGet, "/workspace/inspect"},
	} {
		req, _ := http.NewRequest(rq.method, rq.path, nil)
		rec := serveLocal(rt, req)
		assert.Equal(t, http.StatusNotFound, rec.Code, rq.path)
		assert.Contains(t, rec.Body.String(), "not available on a runner")
	}
}

// 沙箱（验收用）放行导入与比对，不放行导出。
func TestWorkspaceArchiveSandboxRoutes(t *testing.T) {
	cp, rt := startSandbox(t)
	o := newOrbHTTP(t, cp, rt)
	var ins apigen.WorkspaceInspect
	o.json(http.MethodGet, "/workspace/inspect", nil, nil, http.StatusOK, &ins)
	assert.Equal(t, apigen.WorkspaceArchivePlain, ins.Mode)
	assert.Equal(t, wsEmptyDigest, ins.Tree)
	assert.Empty(t, ins.Backup)
	resp, b := o.do(http.MethodPut, "/workspace/import", nil, bytes.NewReader(wsTarBytes(t, wsTarEnt{name: "../x", typ: tar.TypeReg})), nil)
	assert.Equal(t, "invalid_request", o.errCode(resp, b, http.StatusBadRequest))
	resp, b = o.do(http.MethodGet, "/workspace/export", nil, nil, nil)
	assert.Equal(t, "not_found", o.errCode(resp, b, http.StatusNotFound))
}

// 导入中途失败（流截断）不动目标工作区：内容全部收进暂存目录之后才落盘。
func TestWorkspaceArchiveTruncatedImportKeepsTarget(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	src, dst := wsStart(t), wsStart(t)
	wsPartialStaged(t, src.rt.home)
	wsCommon(t, src.rt.home)
	wsPrepTarget(t, dst.rt.home)
	body, _, _ := src.export(t)
	var before, after apigen.WorkspaceInspect
	dst.o.json(http.MethodGet, "/workspace/inspect", url.Values{"thread": {"thr_a"}}, nil, http.StatusOK, &before)
	resp, b := dst.o.do(http.MethodPut, "/workspace/import", nil, bytes.NewReader(body[:len(body)/2]), nil)
	assert.Equal(t, "invalid_request", dst.o.errCode(resp, b, http.StatusBadRequest))
	dst.o.json(http.MethodGet, "/workspace/inspect", url.Values{"thread": {"thr_a"}}, nil, http.StatusOK, &after)
	assert.Equal(t, before, after)
	assert.Empty(t, tmpResidue(t, dst.rt))
}

// wsLinked 在 home 下建关联仓库 ~/workspace/linked/core：上游 2 个提交，克隆后本地再提交一次（未推送），已跟踪文件有未提交
// 改动，另有未跟踪文件与被忽略的 node_modules/；另记一个克隆失败的挂载 broken（目录里留着残留）。linked-repos.json 记下两者。
func wsLinked(t *testing.T, home string) string {
	t.Helper()
	up := filepath.Join(t.TempDir(), "core-up")
	require.NoError(t, os.MkdirAll(up, 0o755))
	gitRun(t, up, "init", "-q")
	wsWrite(t, filepath.Join(up, ".gitignore"), "node_modules/\n", 0o644)
	for i := 1; i <= 2; i++ {
		wsWrite(t, filepath.Join(up, "core.txt"), fmt.Sprintf("v%d\n", i), 0o644)
		gitRun(t, up, "add", ".")
		gitRun(t, up, "commit", "-q", "-m", fmt.Sprintf("c%d", i))
	}
	root := filepath.Join(home, "workspace", "linked")
	require.NoError(t, os.MkdirAll(root, 0o755))
	gitRun(t, root, "clone", "-q", "file://"+up, "core")
	core := filepath.Join(root, "core")
	wsWrite(t, filepath.Join(core, "local.txt"), "unpushed\n", 0o644)
	gitRun(t, core, "add", "local.txt")
	gitRun(t, core, "commit", "-q", "-m", "unpushed")
	wsWrite(t, filepath.Join(core, "core.txt"), "dirty\n", 0o644)
	wsWrite(t, filepath.Join(core, "new", "u.txt"), "untracked\n", 0o644)
	wsWrite(t, filepath.Join(core, "node_modules", "dep.js"), "ignored\n", 0o644)
	wsWrite(t, filepath.Join(root, "broken", "partial"), "leftover\n", 0o644)
	recs, err := json.Marshal([]linkedRecord{
		{Mount: "core", Path: core, ProjectID: "prj_core", Name: "core", Ok: true},
		{Mount: "broken", Path: filepath.Join(root, "broken"), ProjectID: "prj_broken", Name: "broken", Error: "git clone: failed"},
	})
	require.NoError(t, err)
	wsWrite(t, filepath.Join(home, ".oryn", "linked-repos.json"), string(recs), 0o644)
	return core
}

// wsTarNames 列出 tar 里的条目名。
func wsTarNames(t *testing.T, body []byte) []string {
	t.Helper()
	tr := tar.NewReader(bytes.NewReader(body))
	var out []string
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			return out
		}
		require.NoError(t, err)
		out = append(out, hdr.Name)
	}
}

// M53 S4：关联仓库走 linked/<挂载名>/ 段往返：未提交改动、未推送提交与未跟踪文件都在，被忽略的文件不在，比对一致；克隆失败的
// 挂载不导出。导入记下 linked-repos.json（验收沙箱上也能比对），之后对关联仓库的改动与删除报 linked.<名>…。
func TestWorkspaceArchiveLinkedRoundTrip(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	src, dst := wsStart(t), wsStart(t)
	wsPartialStaged(t, src.rt.home)
	wsCommon(t, src.rt.home)
	srcCore := wsLinked(t, src.rt.home)
	dstCore := filepath.Join(dst.rt.home, "workspace", "linked", "core")
	wsWrite(t, filepath.Join(dstCore, "stale.txt"), "stale\n", 0o644)

	body, short, full := src.export(t)
	srcIns := src.inspect(t)
	require.Contains(t, srcIns.Linked, "core")
	assert.NotContains(t, srcIns.Linked, "broken", "克隆失败的挂载不导出")
	l := srcIns.Linked["core"]
	assert.True(t, strings.HasPrefix(l.Head, "ref:refs/heads/"))
	assert.NotEmpty(t, l.Refs)
	assert.NotEmpty(t, l.IndexTree)
	assert.NotEmpty(t, l.Status)
	assert.NotEmpty(t, l.Tree)
	assert.NotEmpty(t, l.TreeEntries)
	assert.Equal(t, srcIns, full.Inspect)
	assert.Nil(t, short.Inspect.Linked["core"].TreeEntries, "trailer 不带逐项清单")
	names := wsTarNames(t, body)
	assert.Contains(t, names, "linked/core/.git/HEAD")
	assert.Contains(t, names, "linked/core/new/u.txt")
	assert.NotContains(t, names, "linked/core/node_modules/dep.js")
	for _, n := range names {
		assert.False(t, strings.HasPrefix(n, "linked/broken"), n)
	}

	dst.importTar(t, body)
	assert.Empty(t, tmpResidue(t, dst.rt))
	dstIns := dst.inspect(t)
	assert.True(t, wsinspect.Diff(srcIns, dstIns).OK(), "mismatch: %s", wsinspect.Diff(srcIns, dstIns))
	assert.Equal(t, srcIns.Linked, dstIns.Linked)

	assert.NoFileExists(t, filepath.Join(dstCore, "stale.txt"), "关联仓库目录整体替换")
	assert.Equal(t, "dirty\n", readFile(t, filepath.Join(dstCore, "core.txt")))
	assert.FileExists(t, filepath.Join(dstCore, "new", "u.txt"))
	assert.NoFileExists(t, filepath.Join(dstCore, "node_modules", "dep.js"), "被忽略的文件不导出")
	index := filepath.Join(dstCore, ".git", "index")
	saved := readFile(t, index)
	for _, args := range [][]string{{"log", "--all", "--format=%H %s"}, {"status", "--porcelain=v2", "--branch"}, {"diff"}} {
		assert.Equal(t, string(wsGitRaw(t, srcCore, args...)), string(wsGitRaw(t, dstCore, args...)), "git %v", args)
	}
	require.NoError(t, os.WriteFile(index, []byte(saved), 0o644))
	assert.Contains(t, string(wsGitRaw(t, dstCore, "log", "--format=%s", "@{u}..")), "unpushed", "未推送的提交仍在")

	mounts := dst.rt.readyLinkedMounts()
	require.Len(t, mounts, 1, "导入把关联仓库记为克隆成功")
	assert.Equal(t, apigen.FsLinkedRoot{MountName: "core", Path: dstCore}, mounts[0])
	assert.Equal(t, dstCore, dst.rt.setupEnvSnapshot()["ORYN_LINKED_CORE"])
	assert.Contains(t, readFile(t, dst.rt.linkedOverlayPath()), dstCore)

	// 字节不同 → linked.core.tree 带首个差异路径；挂载没了 → linked.core
	wsWrite(t, filepath.Join(dstCore, "new", "u.txt"), "changed\n", 0o644)
	assert.Equal(t, wsinspect.Mismatch{Field: "linked.core.tree", Path: "new/u.txt"}, wsinspect.Diff(srcIns, dst.inspect(t)))
	require.NoError(t, os.RemoveAll(dstCore))
	assert.Equal(t, wsinspect.Mismatch{Field: "linked.core"}, wsinspect.Diff(srcIns, dst.inspect(t)))
}

// M53 S4：plain 模式（~/workspace 不是仓库）遍历 ~/workspace 时不把挂载目录收进 repo/ 段，关联仓库只在 linked/ 段里一份；
// 导入清空 ~/workspace 后关联仓库照样恢复。
func TestWorkspaceArchiveLinkedPlain(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	src, dst := wsStart(t), wsStart(t)
	wsPlain(t, src.rt.home)
	wsCommon(t, src.rt.home)
	wsLinked(t, src.rt.home)

	body, _, full := src.export(t)
	assert.Equal(t, apigen.WorkspaceArchivePlain, full.Mode)
	names := wsTarNames(t, body)
	assert.Contains(t, names, "repo/notes.md")
	assert.Contains(t, names, "linked/core/core.txt")
	for _, n := range names {
		assert.False(t, strings.HasPrefix(n, "repo/linked/core") || strings.HasPrefix(n, "repo/linked/broken"), "挂载目录不进 repo/ 段：%s", n)
	}
	for _, e := range full.Inspect.TreeEntries {
		assert.False(t, strings.HasPrefix(e.Path, "linked/"), e.Path)
	}

	dst.importTar(t, body)
	srcIns, dstIns := src.inspect(t), dst.inspect(t)
	assert.True(t, wsinspect.Diff(srcIns, dstIns).OK(), "mismatch: %s", wsinspect.Diff(srcIns, dstIns))
	assert.Equal(t, srcIns, dstIns)
	assert.Equal(t, "dirty\n", readFile(t, filepath.Join(dst.rt.home, "workspace", "linked", "core", "core.txt")))
	assert.FileExists(t, filepath.Join(dst.rt.home, "workspace", "notes.md"))
}

// M53 S4：导入校验 linked/ 段：挂载名不合规、manifest 与归档里的关联仓库不一致、关联仓库没有 .git → 400。
func TestWorkspaceArchiveLinkedRejects(t *testing.T) {
	s := wsStart(t)
	man := func(linked ...string) string {
		m := apigen.WorkspaceArchiveManifest{Version: 1, Mode: apigen.WorkspaceArchivePlain, Root: apigen.WorkspaceRootWorkspace,
			Threads: []apigen.ThreadID{}, Inspect: apigen.WorkspaceInspect{Linked: map[string]apigen.WorkspaceLinkedInspect{}}}
		for _, l := range linked {
			m.Inspect.Linked[l] = apigen.WorkspaceLinkedInspect{}
		}
		b, err := json.Marshal(m)
		require.NoError(t, err)
		return string(b)
	}
	cases := map[string][]wsTarEnt{
		"bad_name":     {{name: "linked/Bad/", typ: tar.TypeDir}, {name: wsManifestName, typ: tar.TypeReg, body: man()}},
		"not_in_man":   {{name: "linked/core/.git/HEAD", typ: tar.TypeReg, body: "ref: refs/heads/main\n"}, {name: wsManifestName, typ: tar.TypeReg, body: man()}},
		"missing_dir":  {{name: wsManifestName, typ: tar.TypeReg, body: man("core")}},
		"missing_.git": {{name: "linked/core/a.txt", typ: tar.TypeReg, body: "a\n"}, {name: wsManifestName, typ: tar.TypeReg, body: man("core")}},
	}
	for name, ents := range cases {
		t.Run(name, func(t *testing.T) {
			resp, b := s.o.do(http.MethodPut, "/workspace/import", nil, bytes.NewReader(wsTarBytes(t, ents...)), nil)
			assert.Equal(t, http.StatusBadRequest, resp.StatusCode, string(b))
			assert.NoDirExists(t, filepath.Join(s.rt.home, "workspace", "linked", "core"))
		})
	}
}
