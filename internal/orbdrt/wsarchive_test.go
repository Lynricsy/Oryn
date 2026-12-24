package orbdrt

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"encoding/json"
	"fmt"
	"io"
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
	"github.com/Lynricsy/Oryn/internal/fsarchive"
)

// 工作区归档的本机路由。整份保存、恢复与逐项比对在 internal/wsarchive（真实 orbd）与 internal/fsarchive 的用例里。

func wsWrite(t *testing.T, p, data string, mode os.FileMode) {
	t.Helper()
	require.NoError(t, os.MkdirAll(filepath.Dir(p), 0o755))
	require.NoError(t, os.WriteFile(p, []byte(data), mode))
	require.NoError(t, os.Chmod(p, mode))
}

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

type wsSide struct {
	rt *Runtime
	o  *orbHTTP
}

func wsStart(t *testing.T) wsSide {
	t.Helper()
	cp := newFakeCP(t)
	rt := startRuntime(t, cp, func(c *Config) { c.HomeOnly = true })
	return wsSide{rt: rt, o: newOrbHTTP(t, cp, rt)}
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

// wsV1 是 0.3.3 的 orbd 真实导出的归档：部分暂存的仓库、两个会话、备份目录与关联仓库 core（有未推送的提交与未提交的改动）。
func wsV1(t *testing.T) []byte {
	t.Helper()
	f, err := os.Open("testdata/workspace-v1.tar.gz")
	require.NoError(t, err)
	defer f.Close()
	zr, err := gzip.NewReader(f)
	require.NoError(t, err)
	b, err := io.ReadAll(zr)
	require.NoError(t, err)
	return b
}

// 会话引用了、盘上却没有的图片按线程列出（含子 agent 的会话），目录建好等控制面写入；正文里提到引用文字的不算。
func TestWorkspaceMissingBlobs(t *testing.T) {
	s := wsStart(t)
	sha := func(c string) string { return strings.Repeat(c, 64) }
	img := func(c string) string { return `{"type":"image","data":"blob:sha256:` + sha(c) + `"}` }
	dir := filepath.Join(s.rt.home, ".oryn", "threads")
	blobs := filepath.Join(s.rt.ompAgentDir(), "blobs")
	wsWrite(t, filepath.Join(dir, "thr_a", "main.jsonl"), strings.Repeat("x", 1<<16-1)+img("a")+"\n"+strings.Repeat("y", 200000)+img("b")+img("a")+"\n", 0o644)
	wsWrite(t, filepath.Join(dir, "thr_a", "main", "task-1.jsonl"), img("c"), 0o644)
	wsWrite(t, filepath.Join(dir, "thr_b", "main.jsonl"), `{"text":"see \"blob:sha256:`+sha("d")+`\" and blob:sha256:`+sha("e")+`"}`, 0o644)
	got, err := s.rt.wsMissingBlobs()
	require.NoError(t, err)
	assert.Equal(t, map[string][]string{"thr_a": {sha("a"), sha("b"), sha("c")}}, got)
	for _, c := range []string{"a", "b", "c"} {
		require.NoError(t, os.WriteFile(filepath.Join(blobs, sha(c)), nil, 0o644))
	}
	got, err = s.rt.wsMissingBlobs()
	require.NoError(t, err)
	assert.Empty(t, got)
}

// 升级之前保存的旧格式备份仍能恢复。
func TestWorkspaceImportV1(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git not installed")
	}
	s := wsStart(t)
	home := s.rt.home
	repo := filepath.Join(home, "workspace", "repo")
	wsWrite(t, filepath.Join(repo, "node_modules", "dep.js"), "from setup\n", 0o644)
	// 0.3.3 的归档不带会话图片：给其中一个会话加一条图片引用
	img := strings.Repeat("a", 64)
	var v1 bytes.Buffer
	tw := tar.NewWriter(&v1)
	for tr := tar.NewReader(bytes.NewReader(wsV1(t))); ; {
		h, err := tr.Next()
		if err == io.EOF {
			break
		}
		require.NoError(t, err)
		body, err := io.ReadAll(tr)
		require.NoError(t, err)
		if h.Name == "threads/thr_a/2026-01-01T00-00-00_main.jsonl" {
			body = append(body, `{"type":"image","data":"blob:sha256:`+img+`"}`+"\n"...)
			h.Size = int64(len(body))
		}
		require.NoError(t, tw.WriteHeader(h))
		_, err = tw.Write(body)
		require.NoError(t, err)
	}
	require.NoError(t, tw.Close())
	var res apigen.WorkspaceImportResult
	resp, b := s.o.do(http.MethodPut, "/workspace/import", nil, &v1, nil)
	require.Equal(t, http.StatusOK, resp.StatusCode, string(b))
	require.NoError(t, json.Unmarshal(b, &res))
	assert.True(t, res.SetupInputsChanged)

	status := gitOut(t, repo, "status", "--porcelain")
	for _, want := range []string{"MM a.txt", "A  new.txt", "D gone.txt", "?? u.txt"} {
		assert.Contains(t, status, want)
	}
	assert.FileExists(t, filepath.Join(repo, "node_modules", "dep.js"))
	assert.FileExists(t, filepath.Join(home, ".oryn", "threads", "thr_a", "2026-01-01T00-00-00_main.jsonl"))
	assert.Equal(t, "keep me\n", readFile(t, filepath.Join(home, "orb-backup", "notes.txt")))
	core := filepath.Join(home, "workspace", "linked", "core")
	assert.Equal(t, "unpushed", gitOut(t, core, "log", "-1", "--format=%s"))
	assert.Equal(t, "dirty\n", readFile(t, filepath.Join(core, "core.txt")))
	assert.Contains(t, readFile(t, filepath.Join(home, ".oryn", "linked-repos.json")), `"core"`)
	assert.Equal(t, map[string][]string{"thr_a": {img}}, res.MissingBlobs)

	// 截断的归档不动目标
	resp, b = s.o.do(http.MethodPut, "/workspace/import", nil, bytes.NewReader(wsV1(t)[:20000]), nil)
	assert.Equal(t, "invalid_request", s.o.errCode(resp, b, http.StatusBadRequest))
	assert.Equal(t, status, gitOut(t, repo, "status", "--porcelain"))
	assert.Empty(t, tmpResidue(t, s.rt))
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

	// 导出缺失的会话目录
	resp, b := s.o.do(http.MethodGet, "/workspace/export", url.Values{"thread": {"thr_missing"}}, nil, nil)
	assert.Equal(t, "session_missing", s.o.errCode(resp, b, http.StatusBadRequest))
	resp, b = s.o.do(http.MethodGet, "/workspace/export", url.Values{"thread": {".."}}, nil, nil)
	assert.Equal(t, "invalid_request", s.o.errCode(resp, b, http.StatusBadRequest))
	resp, b = s.o.do(http.MethodPut, "/workspace/import", url.Values{"version": {"3"}}, bytes.NewReader(nil), nil)
	assert.Equal(t, "invalid_request", s.o.errCode(resp, b, http.StatusBadRequest))
}

// M53 S4：导入校验 linked/ 段：挂载名不合规、manifest 与归档里的关联仓库不一致、关联仓库没有 .git → 400。
func TestWorkspaceArchiveLinkedRejects(t *testing.T) {
	s := wsStart(t)
	man := func(linked ...string) string {
		mounts := map[string]any{}
		for _, l := range linked {
			mounts[l] = map[string]any{}
		}
		b, err := json.Marshal(map[string]any{"version": 1, "mode": "plain", "root": "workspace", "threads": []string{},
			"inspect": map[string]any{"linked": mounts}})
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

// 导出与导入同一时刻只有一个：另一个在途时回 409 busy。
func TestWorkspaceArchiveBusy(t *testing.T) {
	s := wsStart(t)
	defer func(d time.Duration) { wsBusyWait = d }(wsBusyWait)
	wsBusyWait = 50 * time.Millisecond
	s.rt.wsArchiveMu.Lock()
	resp, b := s.o.do(http.MethodPut, "/workspace/import", nil, bytes.NewReader(wsTarBytes(t)), nil)
	assert.Equal(t, "busy", s.o.errCode(resp, b, http.StatusConflict))
	resp, b = s.o.do(http.MethodGet, "/workspace/export", nil, nil, nil)
	assert.Equal(t, "busy", s.o.errCode(resp, b, http.StatusConflict))

	// 上一次正在收尾：等它放开，不报冲突
	wsBusyWait = time.Minute
	time.AfterFunc(100*time.Millisecond, s.rt.wsArchiveMu.Unlock)
	resp, _ = s.o.do(http.MethodPost, "/workspace/export/check", nil, nil, nil)
	assert.NotEqual(t, http.StatusConflict, resp.StatusCode)
}

// runner 没有工作区归档。
func TestWorkspaceArchiveNotOnRunner(t *testing.T) {
	rt := &Runtime{runner: &runnerState{}}
	for _, rq := range []struct{ method, path string }{
		{http.MethodGet, "/workspace/export"}, {http.MethodPut, "/workspace/import"}, {http.MethodPost, "/workspace/export/check"},
	} {
		req, _ := http.NewRequest(rq.method, rq.path, nil)
		rec := serveLocal(rt, req)
		assert.Equal(t, http.StatusNotFound, rec.Code, rq.path)
		assert.Contains(t, rec.Body.String(), "not available on a runner")
	}
}

// 沙箱（验收用）只放行导入。
func TestWorkspaceArchiveSandboxRoutes(t *testing.T) {
	cp, rt := startSandbox(t)
	o := newOrbHTTP(t, cp, rt)
	resp, b := o.do(http.MethodPut, "/workspace/import", nil, bytes.NewReader(wsTarBytes(t, wsTarEnt{name: "../x", typ: tar.TypeReg})), nil)
	assert.Equal(t, "invalid_request", o.errCode(resp, b, http.StatusBadRequest))
	resp, b = o.do(http.MethodGet, "/workspace/export", nil, nil, nil)
	assert.Equal(t, "not_found", o.errCode(resp, b, http.StatusNotFound))
}

// 归 orbd 管的东西不进归档；同在 ~/.oryn 里的会话、受管服务登记与没有绑定 Profile 的浏览器数据要进。绑定了 Profile 时浏览器数据由
// 控制面保管，有没存回去的改动就不给出归档。
func TestWorkspaceExportManaged(t *testing.T) {
	s := wsStart(t)
	home := s.rt.home
	desk := filepath.Join(home, ".oryn", "desktop")
	in := []string{".oryn/threads/thr_a/s.jsonl", ".oryn/services/state.json", ".oryn/desktop/profile/Default/Cookies", ".oryn/desktop/resume",
		".oryn/something-new", ".omp/agent/blobs/ab", ".omp/agent/mine.yml", ".agents/skills/mine/SKILL.md", ".profile"}
	out := []string{".oryn/orb-token", ".oryn/tmp/x", ".oryn/core/ext.ts", ".omp/natives/a", ".omp/agent/config.yml",
		".agents/skills/oryn-setup/SKILL.md", ".cache/oryn/logs/setup.log"}
	for _, p := range append(append([]string{}, in...), out...) {
		wsWrite(t, filepath.Join(home, p), "x", 0o600)
	}
	wsWrite(t, filepath.Join(home, ".oryn", "omp-home.manifest.json"), `["config.yml"]`, 0o600)
	export := func() (int, []byte) {
		resp, b := s.o.do(http.MethodGet, "/workspace/export", url.Values{"thread": {"thr_a"}}, nil, nil)
		return resp.StatusCode, b
	}
	names := func(b []byte) []string {
		var got []string
		tr := tar.NewReader(bytes.NewReader(b))
		for {
			h, err := tr.Next()
			if err == io.EOF {
				return got
			}
			require.NoError(t, err)
			got = append(got, h.Name)
		}
	}
	code, b := export()
	require.Equal(t, http.StatusOK, code, string(b))
	got := names(b)
	for _, p := range in {
		assert.Contains(t, got, "home/"+p)
	}
	for _, p := range out {
		assert.NotContains(t, got, "home/"+p)
	}

	marker := func(dirty bool, mode string) {
		wsWrite(t, filepath.Join(desk, "profile.json"), fmt.Sprintf(`{"orbId":"orb-test","profileId":"brp_x","mode":%q,"dirty":%v}`, mode, dirty), 0o600)
	}
	marker(false, "exclusive")
	code, b = export()
	require.Equal(t, http.StatusOK, code)
	assert.NotContains(t, names(b), "home/.oryn/desktop/profile/Default/Cookies")
	marker(true, "readonly")
	code, _ = export()
	assert.Equal(t, http.StatusOK, code, "只读副本的改动本来就不保存")
	marker(true, "exclusive")
	code, b = export()
	require.Equal(t, http.StatusConflict, code)
	var rep apigen.WorkspaceArchiveReport
	require.NoError(t, json.Unmarshal(b, &rep))
	assert.Equal(t, fsarchive.Version, rep.Version)
	assert.Equal(t, []apigen.WorkspaceArchiveIssue{{Path: filepath.Join(desk, "profile"), Reason: fsarchive.ReasonProfileUnsaved}}, rep.Issues)
}
