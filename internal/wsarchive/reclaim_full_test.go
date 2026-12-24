package wsarchive

import (
	"archive/tar"
	"bytes"
	"context"
	"database/sql"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/fsarchive"
	"github.com/Lynricsy/Oryn/internal/orbs"
)

// 闲置回收不丢用户的文件：保存整个 $HOME、恢复后逐项一致，不完整就不删。来源与验收沙箱都是真实的 orbd。

func gitText(t *testing.T, dir string, args ...string) string {
	t.Helper()
	cmd := exec.Command("git", append([]string{"-c", "user.name=t", "-c", "user.email=t@example.com", "-c", "protocol.file.allow=always"}, args...)...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GIT_CONFIG_NOSYSTEM=1", "GIT_OPTIONAL_LOCKS=0", "HOME="+t.TempDir())
	out, err := cmd.CombinedOutput()
	require.NoError(t, err, "git %v: %s", args, out)
	return strings.TrimSpace(string(out))
}

// dirty 在工作树里留下已暂存、未暂存、未跟踪与被忽略的内容。
func dirty(t *testing.T, wt string) {
	t.Helper()
	writeFile(t, filepath.Join(wt, "staged.txt"), "staged\n", 0o644)
	gitText(t, wt, "add", "staged.txt")
	writeFile(t, filepath.Join(wt, "run.sh"), "#!/bin/sh\necho changed\n", 0o755)
	writeFile(t, filepath.Join(wt, "untracked.txt"), "untracked\n", 0o600)
	writeFile(t, filepath.Join(wt, "node_modules", "patched.js"), "ignored\n", 0o644)
}

// buildUserContent 放进旧版不保存的各类内容。
func buildUserContent(t *testing.T, home string) {
	t.Helper()
	ws := filepath.Join(home, "workspace")
	repo := filepath.Join(ws, "repo")
	writeFile(t, filepath.Join(repo, ".env"), "SECRET=x\n", 0o600)
	writeFile(t, filepath.Join(ws, "旁边的\n笔记.md"), "note\n", 0o644)
	writeFile(t, filepath.Join(home, ".config", "tool", "settings.json"), "{}\n", 0o644)
	writeFile(t, filepath.Join(home, ".oryn", "desktop", "profile", "Default", "Cookies"), "cookie jar", 0o600)
	require.NoError(t, os.MkdirAll(filepath.Join(ws, "empty"), 0o755))
	require.NoError(t, os.Symlink("/does/not/exist", filepath.Join(ws, "broken")))

	gitText(t, repo, "worktree", "add", "-q", "-b", "wt-plain", filepath.Join(ws, "wt-plain"))
	gitText(t, repo, "worktree", "add", "-q", "-b", "wt-locked", filepath.Join(ws, "wt-locked"))
	gitText(t, repo, "worktree", "lock", "--reason", "keep it", filepath.Join(ws, "wt-locked"))
	gitText(t, repo, "worktree", "add", "-q", "--detach", filepath.Join(home, "wt-detached"))
	for _, wt := range []string{ws + "/wt-plain", ws + "/wt-locked", home + "/wt-detached"} {
		dirty(t, wt)
	}

	// 第二个仓库：未推送的提交、本地分支、stash、暂存区、带未提交改动的子模块
	sub, up, second := filepath.Join(t.TempDir(), "sub"), filepath.Join(t.TempDir(), "up"), filepath.Join(ws, "second")
	for _, d := range []string{sub, up} {
		require.NoError(t, os.MkdirAll(d, 0o755))
		gitText(t, d, "init", "-q", "-b", "main")
		writeFile(t, filepath.Join(d, "f.txt"), "v1\n", 0o644)
		gitText(t, d, "add", ".")
		gitText(t, d, "commit", "-q", "-m", "base")
	}
	gitText(t, ws, "clone", "-q", up, "second")
	gitText(t, second, "submodule", "add", "-q", sub, "lib")
	gitText(t, second, "commit", "-q", "-m", "unpushed")
	gitText(t, second, "branch", "local-only")
	writeFile(t, filepath.Join(second, "f.txt"), "stashed\n", 0o644)
	gitText(t, second, "stash")
	writeFile(t, filepath.Join(second, "lib", "f.txt"), "submodule edit\n", 0o644)
	writeFile(t, filepath.Join(second, "new.txt"), "staged\n", 0o644)
	gitText(t, second, "add", "new.txt")
}

// crashedDB 在 dir 下留下一个写进程异常退出后的 SQLite 数据库：最后一条已提交，但还只在 -wal 里。
func crashedDB(t *testing.T, dir string) {
	t.Helper()
	live := filepath.Join(t.TempDir(), "app.db")
	db, err := sql.Open("sqlite", "file:"+live+"?_pragma=journal_mode(WAL)&_pragma=wal_autocheckpoint(0)")
	require.NoError(t, err)
	db.SetMaxOpenConns(1)
	_, err = db.Exec(`CREATE TABLE notes (body TEXT); INSERT INTO notes VALUES ('first')`)
	require.NoError(t, err)
	_, err = db.Exec(`PRAGMA wal_checkpoint(TRUNCATE)`)
	require.NoError(t, err)
	_, err = db.Exec(`INSERT INTO notes VALUES ('committed last')`)
	require.NoError(t, err)
	for _, ext := range []string{"", "-wal", "-shm"} { // 连接还开着：拿到的就是进程被杀那一刻的文件
		b, err := os.ReadFile(live + ext)
		require.NoError(t, err)
		writeFile(t, filepath.Join(dir, "app.db"+ext), string(b), 0o644)
	}
	require.NoError(t, db.Close())
}

func TestReclaimKeepsEverything(t *testing.T) {
	e := newReclaimEnv(t)
	src, dst := e.homes[srcOrb], e.homes[dstOrb]
	buildUserContent(t, src)
	crashedDB(t, filepath.Join(src, "workspace", "data"))
	extra := filepath.Join(src, "workspace", "样本 одно")
	writeFile(t, filepath.Join(extra, "空.txt"), "", 0o640)
	writeFile(t, filepath.Join(extra, strings.Repeat("很长的目录名/", 60)+strings.Repeat("n", 250)), "deep", 0o600)
	writeFile(t, filepath.Join(extra, "one"), "linked", 0o604)
	require.NoError(t, os.Link(filepath.Join(extra, "one"), filepath.Join(extra, "two")))
	writeFile(t, filepath.Join(extra, "sparse.img"), "head", 0o600)
	require.NoError(t, os.Truncate(filepath.Join(extra, "sparse.img"), 32<<20))
	want := e.listing(srcOrb)
	repo := filepath.Join("workspace", "repo")
	trees := []string{repo, "workspace/wt-plain", "workspace/wt-locked", "wt-detached", "workspace/second", "workspace/second/lib"}
	state := func(home string) map[string]string {
		out := map[string]string{"worktrees": gitText(t, filepath.Join(home, repo), "worktree", "list", "--porcelain")}
		for _, d := range trees {
			wt := filepath.Join(home, d)
			out[d] = strings.Join([]string{
				gitText(t, wt, "status", "--porcelain=v2", "--branch", "--ignored", "-uall"), gitText(t, wt, "diff"), gitText(t, wt, "diff", "--cached"),
			}, "\n---\n")
		}
		for k, v := range out {
			out[k] = strings.ReplaceAll(v, home, "$HOME")
		}
		return out
	}
	wantState := state(src)
	want = e.listing(srcOrb) // git status 会刷新索引

	require.Equal(t, srcOrb, e.svc.reclaimNext(e.ctx))
	require.Equal(t, StateReady, e.only(srcOrb).State, failMsg(e.only(srcOrb)))
	require.Equal(t, orbs.StateDeleting, e.orbState(srcOrb))

	e.restore()
	assert.Equal(t, want, e.listing(dstOrb), "每个文件的路径、类型、权限、时间、内容与链接目标都一致")
	assert.Equal(t, wantState, state(dst))
	assert.NotContains(t, wantState["worktrees"], "prunable")
	assert.Contains(t, wantState["worktrees"], "locked keep it")
	gitText(t, filepath.Join(dst, repo), "worktree", "prune")
	assert.Equal(t, 4, strings.Count(gitText(t, filepath.Join(dst, repo), "worktree", "list", "--porcelain"), "worktree "))
	for _, d := range trees {
		gitText(t, filepath.Join(dst, d), "commit", "-q", "--allow-empty", "-m", "after restore")
		gitText(t, filepath.Join(dst, d), "fsck", "--no-dangling")
	}
	second := filepath.Join(dst, "workspace", "second")
	assert.Contains(t, gitText(t, second, "stash", "list"), "stash@{0}")
	assert.Contains(t, gitText(t, second, "branch"), "local-only")
	assert.Contains(t, gitText(t, second, "log", "--format=%s", "origin/main..HEAD"), "unpushed")

	db, err := sql.Open("sqlite", filepath.Join(dst, "workspace", "data", "app.db"))
	require.NoError(t, err)
	defer db.Close()
	var body, check string
	require.NoError(t, db.QueryRow(`SELECT body FROM notes ORDER BY rowid DESC LIMIT 1`).Scan(&body))
	assert.Equal(t, "committed last", body)
	require.NoError(t, db.QueryRow(`PRAGMA integrity_check`).Scan(&check))
	assert.Equal(t, "ok", check)
}

// 有读不了的文件：不删，说明是哪个文件、为什么、要保存多少；修好之后照常回收。
func TestReclaimUnreadableKept(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root 能读一切")
	}
	e := newReclaimEnv(t)
	secret := filepath.Join(e.homes[srcOrb], "workspace", "data", "locked.bin")
	writeFile(t, secret, "only copy", 0o000)
	require.NoError(t, os.Chmod(secret, 0))
	before := e.listingExcept(srcOrb, secret)

	require.Equal(t, srcOrb, e.svc.reclaimNext(e.ctx))
	e.kept(srcOrb)
	assert.Equal(t, orbs.StateStopped, e.orbState(srcOrb))
	b := e.blocked()
	assert.Equal(t, CodeIncomplete, b.ErrorCode)
	assert.Equal(t, []apigen.WorkspaceArchiveIssue{{Path: secret, Reason: fsarchive.ReasonUnreadable}}, b.Issues)
	assert.Greater(t, *b.Bytes, int64(1<<20))
	u, err := e.svc.Usage(e.ctx)
	require.NoError(t, err)
	require.Len(t, u.LastFailures, 1)
	assert.Equal(t, testThreads[0], u.LastFailures[0].ThreadID)
	assert.Equal(t, 1, u.LastFailures[0].Report.IssueCount)
	assert.Equal(t, before, e.listingExcept(srcOrb, secret), "原 orb 里的内容没有动过")

	require.NoError(t, os.Chmod(secret, 0o600))
	assert.Equal(t, "", e.svc.reclaimNext(e.ctx), "24 小时内不再试")
	e.now.Add((25 * time.Hour).Milliseconds())
	require.Equal(t, srcOrb, e.svc.reclaimNext(e.ctx))
	assert.Equal(t, orbs.StateDeleting, e.orbState(srcOrb))
	e.restore()
	assert.FileExists(t, filepath.Join(e.homes[dstOrb], "workspace", "data", "locked.bin"))
}

func (e *env) listingExcept(orbID, p string) map[string]string {
	rel, _ := filepath.Rel(e.homes[orbID], p)
	require.NoError(e.t, os.Chmod(p, 0o600))
	out := e.listing(orbID)
	require.NoError(e.t, os.Chmod(p, 0))
	delete(out, rel)
	return out
}

// 打包到一半文件变了：不删，说得出是哪个文件，路径再长也一样。原因曾放在应答的尾部头里，超过 4 KB 时 Go 的客户端只报
// 「suspiciously long trailer」。
func TestReclaimChangedDuringExportKept(t *testing.T) {
	e := newReclaimEnv(t)
	data := filepath.Join(e.homes[srcOrb], "workspace", "data")
	writeFile(t, filepath.Join(data, "a.bin"), strings.Repeat("x", 16<<20), 0o644) // 排在前面，让流停在它里面
	victim := filepath.Join(data, strings.Repeat(strings.Repeat("d", 200)+"/", 16), "app.db")
	writeFile(t, victim, "before", 0o644)
	e.o.wrapExport = func(r io.ReadCloser) io.ReadCloser {
		return &onFirstRead{ReadCloser: r, fn: func() { writeFile(t, victim, "changed while saving", 0o644) }}
	}
	require.Equal(t, srcOrb, e.svc.reclaimNext(e.ctx))
	e.kept(srcOrb)
	b := e.blocked()
	assert.Equal(t, CodeIncomplete, b.ErrorCode)
	assert.Equal(t, []apigen.WorkspaceArchiveIssue{{Path: victim, Reason: fsarchive.ReasonChanged}}, b.Issues)
}

// onFirstRead 在第一次读之后调用一次 fn。
type onFirstRead struct {
	io.ReadCloser
	fn func()
}

func (r *onFirstRead) Read(p []byte) (int, error) {
	n, err := r.ReadCloser.Read(p)
	if r.fn != nil {
		r.fn()
		r.fn = nil
	}
	return n, err
}

// 导出之后、删除之前来源又变了（环境里还有程序在写）：不删，变化还在原 orb 里。
func TestReclaimChangedAfterExportKept(t *testing.T) {
	e := newReclaimEnv(t)
	late := filepath.Join(e.homes[srcOrb], "workspace", "repo", "late.txt")
	e.o.afterImport = func(string) { writeFile(t, late, "written after the export", 0o644) }
	require.Equal(t, srcOrb, e.svc.reclaimNext(e.ctx))
	e.kept(srcOrb)
	assert.FileExists(t, late)
	b := e.blocked()
	assert.Equal(t, CodeIncomplete, b.ErrorCode)
	assert.Contains(t, b.Issues, apigen.WorkspaceArchiveIssue{Path: late, Reason: fsarchive.ReasonChanged})

	// 主人之后又用过这台 orb：原因可能已经不在了，不再显示
	e.exec(`UPDATE threads SET last_message_at = ? WHERE orb_id = ?`, e.now.Load()+1, srcOrb)
	v := apigen.Orb{ID: srcOrb}
	e.svc.ApplyReclaim(e.ctx, &v)
	assert.Nil(t, v.ReclaimBlocked)
}

// 旧 orbd 又送不进新的：不回收、说明原因；之后能保存了就照常回收。
func TestReclaimOrbdOutdatedKept(t *testing.T) {
	e := newReclaimEnv(t)
	e.life.setOutdated(true)
	require.Equal(t, srcOrb, e.svc.reclaimNext(e.ctx))
	e.kept(srcOrb)
	assert.Zero(t, e.o.exports.Load(), "不用旧格式导出")
	assert.Equal(t, CodeOrbdOutdated, e.blocked().ErrorCode)
	e.life.setOutdated(false)
	e.now.Add((25 * time.Hour).Milliseconds())
	require.Equal(t, srcOrb, e.svc.reclaimNext(e.ctx))
	assert.Equal(t, orbs.StateDeleting, e.orbState(srcOrb))
}

// manifestOrbs 的导出是只有一份 manifest 的归档。
type manifestOrbs struct {
	*fakeOrbs
	manifest string
}

func (m *manifestOrbs) WorkspaceExport(context.Context, string, []string) (*http.Response, error) {
	var buf bytes.Buffer
	tw := tar.NewWriter(&buf)
	_ = tw.WriteHeader(&tar.Header{Typeflag: tar.TypeReg, Name: "manifest.json", Mode: 0o644, Size: int64(len(m.manifest))})
	_, _ = io.WriteString(tw, m.manifest)
	_ = tw.Close()
	return &http.Response{StatusCode: http.StatusOK, Header: http.Header{}, Trailer: http.Header{}, Body: io.NopCloser(&buf)}, nil
}

// 「没有报出遗漏」不等于「没有遗漏」：只认当前版本、且问题清单明确给出并为空的 manifest。两种用途（回收、更换环境）一样。
func TestExportRequiresCompleteManifest(t *testing.T) {
	threads := `"threads":["` + testThreads[0] + `","` + testThreads[1] + `"]`
	for name, c := range map[string]struct {
		manifest string
		ok       bool
	}{
		"list missing":    {`{"version":2,` + threads + `}`, false},
		"list null":       {`{"version":2,"issues":null,` + threads + `}`, false},
		"list not empty":  {`{"version":2,"issues":[{"path":"/x","reason":"unreadable"}],` + threads + `}`, false},
		"old version":     {`{"version":1,"issues":[],` + threads + `}`, false},
		"unknown version": {`{"version":99,"issues":[],` + threads + `}`, false},
		"no version":      {`{"issues":[],` + threads + `}`, false},
		"list empty":      {`{"version":2,"issues":[],` + threads + `}`, true},
	} {
		for _, purpose := range []string{PurposeReclaim, PurposeTransfer} {
			t.Run(name+"/"+purpose, func(t *testing.T) {
				e := newEnv(t)
				e.svc.o = &manifestOrbs{fakeOrbs: e.o, manifest: c.manifest}
				if c.ok {
					// 建立 check 要比对的基准
					resp, err := e.o.WorkspaceExport(t.Context(), srcOrb, testThreads)
					require.NoError(t, err)
					_, _ = io.Copy(io.Discard, resp.Body)
					_ = resp.Body.Close()
				}
				a, err := e.svc.Export(t.Context(), srcOrb, testThreads, purpose)
				if c.ok {
					require.NoError(t, err)
					return
				}
				require.Error(t, err)
				got, err := e.svc.Get(t.Context(), a.ID)
				require.NoError(t, err)
				assert.Equal(t, StateFailed, got.State)
				assert.Equal(t, CodeIncomplete, failCode(got))
				assert.Empty(t, e.dirFiles())
			})
		}
	}
}

// 控制面升级时正好有一台在回收：升级前以旧格式保存、还没删盘的归档作废，orb 保留；之后以新方式重新保存。
func TestReclaimAcrossUpgrade(t *testing.T) {
	e := newReclaimEnv(t)
	writeFile(t, filepath.Join(e.homes[srcOrb], "workspace", "second", "only-copy.txt"), "x", 0o644)
	a, err := e.svc.Begin(e.ctx, srcOrb, PurposeReclaim)
	require.NoError(t, err)
	e.exec(`UPDATE workspace_archives SET state = 'verifying', size_bytes = 1, content_sha256 = 'x',
		manifest = '{"version":1,"root":"workspace/repo","mode":"git","threads":["`+testThreads[0]+`","`+testThreads[1]+`"],"inspect":{}}' WHERE id = ?`, a.ID)
	require.NoError(t, os.WriteFile(e.svc.Path(a.ID), []byte("old"), 0o600))
	e.exec(`UPDATE orbs SET state = 'connecting' WHERE id = ?`, srcOrb)

	// 就算走到删盘提交，旧格式的归档也不算数
	ok, err := e.svc.commitCheck(e.ctx, a.ID, srcOrb, a.StartedAt)(e.st.Q)
	assert.Error(t, err)
	assert.False(t, ok)

	e.svc = e.newService()
	require.NoError(t, e.svc.Recover(e.ctx))
	e.svc.EnableReclaim(e.life, e.probes)
	e.svc.interrupted(e.ctx)
	e.kept(srcOrb)
	assert.Equal(t, orbs.StateStopped, e.orbState(srcOrb))

	e.svc.SetWorkspace(*e.reclaimConfig())
	require.Equal(t, srcOrb, e.svc.reclaimNext(e.ctx))
	assert.Equal(t, orbs.StateDeleting, e.orbState(srcOrb))
	e.restore()
	assert.FileExists(t, filepath.Join(e.homes[dstOrb], "workspace", "second", "only-copy.txt"))
}
