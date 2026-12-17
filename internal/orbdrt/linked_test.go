package orbdrt

import (
	"encoding/json"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
)

// ---- M53：关联仓库 ----

func readLinkedJSON(t *testing.T, rt *Runtime) []linkedRecord {
	t.Helper()
	b, err := os.ReadFile(rt.linkedReposPath())
	require.NoError(t, err)
	var recs []linkedRecord
	require.NoError(t, json.Unmarshal(b, &recs), string(b))
	return recs
}

func linkedEnv(rt *Runtime) map[string]string {
	out := map[string]string{}
	for k, v := range rt.setupEnvSnapshot() {
		if strings.HasPrefix(k, linkedEnvPrefix) {
			out[k] = v
		}
	}
	return out
}

func linkedByMount(rs []apigen.LinkCtlLinkedRepoResult) map[string]apigen.LinkCtlLinkedRepoResult {
	m := map[string]apigen.LinkCtlLinkedRepoResult{}
	for _, r := range rs {
		m[r.Mount] = r
	}
	return m
}

// setup.run 克隆关联仓库并写下三样产物；地址错误的一项失败不影响其它项；resume 脚本看得到成功项的 ORYN_LINKED_*；
// 文件根与本机 git 接口认得克隆成功的挂载。之后的 resume.run 不重新克隆已有检出，未跟踪文件保留。
func TestLinkedReposSetup(t *testing.T) {
	cp := newFakeCP(t)
	rt := startRuntime(t, cp, nil)
	assert.Contains(t, helloFeatures(t, cp), "linked-repos")
	bare, src, first := upstreamRepo(t)
	coreDir := filepath.Join(rt.home, "workspace", "linked", "oryn-core")
	extraDir := filepath.Join(rt.home, "workspace", "linked", "extra.v2")
	// 上次克隆中断留下的残留：克隆前清掉。
	writeFile(t, filepath.Join(extraDir, "leftover.txt"), "x\n")

	list := []apigen.LinkCtlLinkedRepo{
		{Mount: "oryn-core", URL: bare, ProjectID: "prj_core", Name: "Core", Repo: new("acme/oryn-core"), BaseBranch: new("main"), Note: new("内核")},
		{Mount: "broken", URL: filepath.Join(t.TempDir(), "missing.git"), ProjectID: "prj_b", Name: "Broken"},
		{Mount: "extra.v2", URL: "file://" + bare, Shallow: true, Branch: new("main"), ProjectID: "prj_x", Name: "Extra"},
		{Mount: "../evil", URL: bare, ProjectID: "prj_e", Name: "Evil"},
	}
	scripts := apigen.LinkCtlSetupScripts{Resume: new(
		"echo \"core=$ORYN_LINKED_ORYN_CORE extra=$ORYN_LINKED_EXTRA_V2 broken=${ORYN_LINKED_BROKEN-unset}\" > \"$HOME/resume-env\"\n")}
	from := cp.notifCount()
	res, _ := setupCall(t, cp, apigen.LinkCtlSetupRunParams{Scripts: scripts, LinkedRepos: list})
	waitResult(t, cp, from, apigen.SetupPhaseResume)
	assert.True(t, res.Ok)

	got := linkedByMount(res.LinkedRepos)
	require.Len(t, res.LinkedRepos, 4)
	assert.True(t, got["oryn-core"].Ok)
	assert.Equal(t, first, deref(got["oryn-core"].Head))
	assert.Nil(t, got["oryn-core"].Error)
	assert.False(t, got["broken"].Ok)
	assert.True(t, strings.HasPrefix(deref(got["broken"].Error), "git clone: "), deref(got["broken"].Error))
	assert.True(t, got["extra.v2"].Ok)
	assert.False(t, got["../evil"].Ok)
	assert.Equal(t, "invalid mount name", deref(got["../evil"].Error))

	assert.FileExists(t, filepath.Join(coreDir, "a.txt"))
	assert.NoFileExists(t, filepath.Join(extraDir, "leftover.txt"))
	assert.Equal(t, "true", gitOut(t, extraDir, "rev-parse", "--is-shallow-repository"))
	assert.NoDirExists(t, filepath.Join(rt.home, "workspace", "linked", "broken"))
	assert.NoDirExists(t, filepath.Join(rt.home, "workspace", "evil"))

	recs := readLinkedJSON(t, rt)
	require.Len(t, recs, 4)
	assert.Equal(t, linkedRecord{
		Mount: "oryn-core", Path: coreDir, ProjectID: "prj_core", Name: "Core", Repo: "acme/oryn-core", BaseBranch: "main", Note: "内核", Ok: true,
	}, recs[0])
	assert.False(t, recs[1].Ok)
	assert.Equal(t, filepath.Join(rt.home, "workspace", "linked", "broken"), recs[1].Path)
	assert.NotEmpty(t, recs[1].Error)
	assert.Equal(t, "../evil", recs[3].Mount)
	assert.Empty(t, recs[3].Path)

	overlay, err := os.ReadFile(rt.linkedOverlayPath())
	require.NoError(t, err)
	assert.Equal(t, "workspace:\n  additionalDirectories:\n    - \""+coreDir+"\"\n    - \""+extraDir+"\"\n", string(overlay))

	assert.Equal(t, map[string]string{"ORYN_LINKED_ORYN_CORE": coreDir, "ORYN_LINKED_EXTRA_V2": extraDir}, linkedEnv(rt))
	assert.Equal(t, "core="+coreDir+" extra="+extraDir+" broken=unset\n", readFile(t, filepath.Join(rt.home, "resume-env")))

	// 文件根只列克隆成功的，按挂载名排序。
	o := newOrbHTTP(t, cp, rt)
	var roots apigen.FsRoots
	o.json(http.MethodGet, "/fs/roots", nil, nil, http.StatusOK, &roots)
	assert.Equal(t, []apigen.FsLinkedRoot{{MountName: "extra.v2", Path: extraDir}, {MountName: "oryn-core", Path: coreDir}}, roots.Linked)

	// 本机 git 接口：mount 定位到关联仓库；目录不存在等同不在仓库内；与 root 同时给出、名字不合规回 400。
	st := statusOf(t, o, url.Values{"mount": {"oryn-core"}})
	require.True(t, st.Repo)
	assert.Equal(t, coreDir, deref(st.Root))
	st = statusOf(t, o, url.Values{"mount": {"broken"}})
	assert.False(t, st.Repo)
	// 关联仓库里的未推送提交经 mount 列出。
	writeFile(t, filepath.Join(coreDir, "b.txt"), "b\n")
	gitIn(t, rt.home, coreDir, "add", "b.txt")
	gitIn(t, rt.home, coreDir, "commit", "-q", "-m", "local")
	local := gitIn(t, rt.home, coreDir, "rev-parse", "HEAD")
	var commits apigen.GitCommitList
	o.json(http.MethodGet, "/git/commits", url.Values{"mount": {"oryn-core"}}, nil, http.StatusOK, &commits)
	require.NotEmpty(t, commits.Commits)
	assert.Equal(t, local, commits.Commits[0].Sha)
	resp, b := o.do(http.MethodGet, "/git/commits", url.Values{"mount": {"broken"}}, nil, nil)
	assert.Equal(t, "not_a_repo", o.errCode(resp, b, http.StatusConflict))
	resp, b = o.do(http.MethodGet, "/git/status", url.Values{"mount": {"oryn-core"}, "root": {coreDir}}, nil, nil)
	assert.Equal(t, "invalid_request", o.errCode(resp, b, http.StatusBadRequest))
	resp, b = o.do(http.MethodGet, "/git/status", url.Values{"mount": {"../repo"}}, nil, nil)
	assert.Equal(t, "invalid_request", o.errCode(resp, b, http.StatusBadRequest))
	resp, b = o.do(http.MethodPost, "/git/stage", nil, strings.NewReader(`{"paths":["a.txt"],"mount":"oryn-core","root":"`+coreDir+`"}`), nil)
	assert.Equal(t, "invalid_request", o.errCode(resp, b, http.StatusBadRequest))

	// 已有检出：不重新克隆、不 fetch（HEAD 仍是本地提交），未跟踪文件保留。
	writeFile(t, filepath.Join(coreDir, "untracked.txt"), "keep\n")
	pushCommit(t, bare, src, "2\n")
	from = cp.notifCount()
	var rres apigen.LinkCtlSetupRunResult
	require.NoError(t, cp.call(t, "resume.run", apigen.LinkCtlSetupRunParams{LinkedRepos: list[:1]}, &rres))
	waitResult(t, cp, from, apigen.SetupPhaseResume)
	require.Len(t, rres.LinkedRepos, 1)
	assert.True(t, rres.LinkedRepos[0].Ok)
	assert.Equal(t, local, deref(rres.LinkedRepos[0].Head))
	assert.Equal(t, "keep\n", readFile(t, filepath.Join(coreDir, "untracked.txt")))
	// 清单只剩一项：其它挂载的环境变量与覆盖层条目随之去掉（目录不删）。
	assert.Equal(t, map[string]string{"ORYN_LINKED_ORYN_CORE": coreDir}, linkedEnv(rt))
	assert.Len(t, readLinkedJSON(t, rt), 1)
	assert.DirExists(t, extraDir)
}

// deferResume 的 setup.run 不执行关联仓库步骤（挂载不进项目快照）；随后的 resume.run 才克隆。
func TestLinkedReposDeferResume(t *testing.T) {
	cp := newFakeCP(t)
	rt := startRuntime(t, cp, nil)
	bare, _, _ := upstreamRepo(t)
	list := []apigen.LinkCtlLinkedRepo{{Mount: "core", URL: bare, ProjectID: "prj_core", Name: "Core"}}
	res, _ := setupCall(t, cp, apigen.LinkCtlSetupRunParams{DeferResume: new(true), LinkedRepos: list})
	assert.True(t, res.Ok)
	assert.Nil(t, res.LinkedRepos)
	assert.NoDirExists(t, filepath.Join(rt.home, "workspace", "linked"))
	assert.NoFileExists(t, rt.linkedReposPath())
	assert.Empty(t, linkedEnv(rt))

	from := cp.notifCount()
	require.NoError(t, cp.call(t, "resume.run", apigen.LinkCtlSetupRunParams{LinkedRepos: list}, &res))
	waitResult(t, cp, from, apigen.SetupPhaseResume)
	require.Len(t, res.LinkedRepos, 1)
	assert.True(t, res.LinkedRepos[0].Ok)
	assert.DirExists(t, filepath.Join(rt.home, "workspace", "linked", "core", ".git"))
}

// 种子：池 orb 的 setup.run 在 setup 脚本之前克隆（进快照），不进 linked-repos.json 与工作区根；带着同一份种子的
// resume.run 保留它们。线程的清单到达时，挂载的种子 fetch 到基线最新提交（不重新克隆），没挂载的删除。
func TestLinkedSeeds(t *testing.T) {
	cp := newFakeCP(t)
	rt := startRuntime(t, cp, nil)
	bare, src, first := upstreamRepo(t)
	coreDir := filepath.Join(rt.home, "workspace", "linked", "core")
	docsDir := filepath.Join(rt.home, "workspace", "linked", "docs")
	seeds := []apigen.LinkCtlLinkedRepo{
		{Mount: "core", URL: bare, ProjectID: "prj_core", Name: "Core"},
		{Mount: "docs", URL: bare, ProjectID: "prj_docs", Name: "Docs"},
	}
	scripts := apigen.LinkCtlSetupScripts{Setup: new("ls \"$HOME/workspace/linked\" > \"$HOME/seen\"\n")}
	res, _ := setupCall(t, cp, apigen.LinkCtlSetupRunParams{DeferResume: new(true), Scripts: scripts, LinkedSeeds: seeds})
	assert.True(t, res.Ok)
	assert.Equal(t, "core\ndocs\n", readFile(t, filepath.Join(rt.home, "seen")))
	assert.Equal(t, first, gitOut(t, coreDir, "rev-parse", "HEAD"))
	assert.NoFileExists(t, rt.linkedReposPath())

	// 预热池的 resume：清单为空、种子照旧，不删
	from := cp.notifCount()
	var rres apigen.LinkCtlSetupRunResult
	require.NoError(t, cp.call(t, "resume.run", apigen.LinkCtlSetupRunParams{LinkedSeeds: seeds}, &rres))
	waitResult(t, cp, from, apigen.SetupPhaseResume)
	assert.DirExists(t, filepath.Join(coreDir, ".git"))
	assert.DirExists(t, filepath.Join(docsDir, ".git"))
	assert.Empty(t, readLinkedJSON(t, rt))

	// 线程认领：只挂 core。上游已前进一个提交，core 移过去，原地的文件说明没有重新克隆；docs 删除，种子记录清空
	next := pushCommit(t, bare, src, "2\n")
	writeFile(t, filepath.Join(coreDir, "kept.txt"), "x\n")
	from = cp.notifCount()
	require.NoError(t, cp.call(t, "resume.run", apigen.LinkCtlSetupRunParams{LinkedRepos: seeds[:1]}, &rres))
	waitResult(t, cp, from, apigen.SetupPhaseResume)
	require.Len(t, rres.LinkedRepos, 1)
	assert.True(t, rres.LinkedRepos[0].Ok)
	assert.Equal(t, next, deref(rres.LinkedRepos[0].Head))
	assert.FileExists(t, filepath.Join(coreDir, "kept.txt"))
	assert.NoDirExists(t, docsDir)
	assert.NoFileExists(t, rt.linkedSeedsPath())
	assert.Equal(t, map[string]string{"ORYN_LINKED_CORE": coreDir}, linkedEnv(rt))

	// 转为挂载之后就是 agent 的工作：再来的清单不再 fetch 它
	pushCommit(t, bare, src, "3\n")
	from = cp.notifCount()
	require.NoError(t, cp.call(t, "resume.run", apigen.LinkCtlSetupRunParams{LinkedRepos: seeds[:1]}, &rres))
	waitResult(t, cp, from, apigen.SetupPhaseResume)
	assert.Equal(t, next, deref(rres.LinkedRepos[0].Head))
}

// linked.apply 只做关联仓库步骤：不跑 resume 脚本、不改记住的 setup 参数；空清单把 json 写成 []、覆盖层写成 {}。
func TestLinkedApply(t *testing.T) {
	cp := newFakeCP(t)
	rt := startRuntime(t, cp, nil)
	bare, _, first := upstreamRepo(t)
	from := cp.notifCount()
	_, _ = setupCall(t, cp, apigen.LinkCtlSetupRunParams{Env: map[string]string{"KEEP": "1"}})
	waitResult(t, cp, from, apigen.SetupPhaseResume)
	wd := rt.currentWorkdir()

	scripts := apigen.LinkCtlSetupScripts{Resume: new("touch \"$HOME/resume-ran\"\n"), Setup: new("touch \"$HOME/setup-ran\"\n")}
	var res apigen.LinkCtlLinkedApplyResult
	require.NoError(t, cp.call(t, "linked.apply", apigen.LinkCtlSetupRunParams{
		Scripts: scripts, Workdir: "~/elsewhere", Env: map[string]string{"KEEP": "1"},
		LinkedRepos: []apigen.LinkCtlLinkedRepo{{Mount: "core", URL: bare, ProjectID: "prj_core", Name: "Core"}},
	}, &res))
	require.Len(t, res.LinkedRepos, 1)
	assert.True(t, res.LinkedRepos[0].Ok)
	assert.Equal(t, first, deref(res.LinkedRepos[0].Head))
	coreDir := filepath.Join(rt.home, "workspace", "linked", "core")
	assert.DirExists(t, filepath.Join(coreDir, ".git"))
	assert.NoFileExists(t, filepath.Join(rt.home, "resume-ran"))
	assert.NoFileExists(t, filepath.Join(rt.home, "setup-ran"))
	assert.Equal(t, wd, rt.currentWorkdir())
	assert.Equal(t, "1", rt.setupEnvSnapshot()["KEEP"])
	assert.Equal(t, map[string]string{"ORYN_LINKED_CORE": coreDir}, linkedEnv(rt))

	require.NoError(t, cp.call(t, "linked.apply", apigen.LinkCtlSetupRunParams{}, &res))
	assert.Empty(t, res.LinkedRepos)
	assert.Equal(t, "[]\n", readFile(t, rt.linkedReposPath()))
	assert.Equal(t, "{}\n", readFile(t, rt.linkedOverlayPath()))
	assert.Empty(t, linkedEnv(rt))
	assert.Equal(t, "1", rt.setupEnvSnapshot()["KEEP"])
}

// 工作线程的 omp 总带关联仓库覆盖层；还没有关联仓库步骤时先写成 {}（omp 对缺失的 --config 文件启动失败）。
func TestLinkedOverlayForWorkThreads(t *testing.T) {
	cp := newFakeCP(t)
	rt := startRuntime(t, cp, nil)
	dump := filepath.Join(rt.home, "dump")
	startAgent(t, cp, thread1, map[string]string{"FAKEOMP_DUMP_DIR": dump})
	cp.waitNotif(t, 0, "agent.status", statusIs(thread1, "ready"))
	assert.Contains(t, configArgs(setupDump(t, dump, thread1).Args), rt.linkedOverlayPath())
	assert.Equal(t, "{}\n", readFile(t, rt.linkedOverlayPath()))
}
