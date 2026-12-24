package orbdrt

import (
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/link"
)

// keeper 是假控制面的留底：记下收到的每一份，按 fail 决定应答。
type keeper struct {
	mu   sync.Mutex
	got  []apigen.LinkCtlConfigKeepFile
	reqs []apigen.LinkCtlConfigKeepParams
	fail bool
	// before 在应答之前调用（模拟留底期间发生的事）。
	before func()
}

func (k *keeper) install(cp *fakeCP) {
	cp.extra = func(method string, params json.RawMessage) (any, bool, error) {
		if method != string(apigen.MethodConfigKeep) {
			return nil, false, nil
		}
		var p apigen.LinkCtlConfigKeepParams
		if err := json.Unmarshal(params, &p); err != nil {
			return nil, true, err
		}
		k.mu.Lock()
		fail, before := k.fail, k.before
		k.before = nil
		k.reqs = append(k.reqs, p)
		k.mu.Unlock()
		if before != nil {
			before()
		}
		res := apigen.LinkCtlConfigKeepResult{Files: make([]apigen.LinkCtlConfigKeepOutcome, len(p.Files))}
		for i, f := range p.Files {
			if fail || f.ContentB64 == nil {
				res.Files[i].Error = new("disk_full")
				continue
			}
			b, _ := base64.StdEncoding.DecodeString(*f.ContentB64)
			res.Files[i].Sha256 = new(sumHex(b))
			k.mu.Lock()
			k.got = append(k.got, f)
			k.mu.Unlock()
		}
		return res, true, nil
	}
}

// take 取走并清空已留好的底：路径 → [原文, 换成的版本]；没有新版本时第二项为 "-"。
func (k *keeper) take() map[string][2]string {
	k.mu.Lock()
	defer k.mu.Unlock()
	out := map[string][2]string{}
	for _, f := range k.got {
		b, _ := base64.StdEncoding.DecodeString(*f.ContentB64)
		used := "-"
		if f.UsedB64 != nil {
			u, _ := base64.StdEncoding.DecodeString(*f.UsedB64)
			used = string(u)
		}
		out[f.Path] = [2]string{string(b), used}
	}
	k.got = nil
	return out
}

type keepEnv struct {
	*keeper
	cp         *fakeCP
	rt         *Runtime
	base, held string
}

func newKeepEnv(t *testing.T) *keepEnv {
	t.Helper()
	cp := newFakeCP(t)
	k := &keeper{}
	k.install(cp)
	rt := startRuntime(t, cp, func(c *Config) { c.HomeOnly = true })
	return &keepEnv{keeper: k, cp: cp, rt: rt, base: filepath.Join(rt.home, ".omp", "agent"), held: filepath.Join(rt.home, ".oryn", configHeldDir)}
}

func (e *keepEnv) deliver(t *testing.T, method string, files ...apigen.LinkCtlOmpHomeFile) {
	t.Helper()
	p := apigen.LinkCtlSetupRunParams{GitHosts: []string{}, Env: map[string]string{}, OmpHome: files}
	require.NoError(t, e.cp.call(t, method, p, nil))
}

func (e *keepEnv) write(t *testing.T, rel, content string) {
	t.Helper()
	p := filepath.Join(e.base, rel)
	require.NoError(t, os.MkdirAll(filepath.Dir(p), 0o755))
	require.NoError(t, os.WriteFile(p, []byte(content), 0o644))
}

func (e *keepEnv) read(t *testing.T, rel string) string {
	t.Helper()
	return readFile(t, filepath.Join(e.base, rel))
}

// 改过的先留底再换成控制面的版本；新建的留在原处；控制面自己的更新与删除不算改过；同样的内容不重复上报。
func TestConfigKeepOnResume(t *testing.T) {
	e := newKeepEnv(t)
	e.deliver(t, "setup.run", ompFile("config.yml", "a: 1"), ompFile("AGENTS.md", "v1"), ompFile("skills/old/SKILL.md", "old"), ompFile("rules/r.md", "r1"))
	assert.Empty(t, e.reqs, "第一次下发没有改过的")

	e.write(t, "config.yml", "a: 2")
	e.write(t, "rules/r.md", "r1 mine")
	e.write(t, "skills/new/SKILL.md", "mine")
	e.write(t, "agent.db", "runtime")
	e.write(t, "blobs/x", "runtime")
	// 同时：控制面改了 config.yml 与没人动过的 AGENTS.md，删了 skills/old 与被改过的 rules/r.md
	e.deliver(t, "resume.run", ompFile("config.yml", "a: 3"), ompFile("AGENTS.md", "v2"))
	assert.Equal(t, map[string][2]string{
		"config.yml":          {"a: 2", "a: 3"},
		"rules/r.md":          {"r1 mine", "-"},
		"skills/new/SKILL.md": {"mine", "-"},
	}, e.take())
	assert.Equal(t, "a: 3", e.read(t, "config.yml"))
	assert.Equal(t, "v2", e.read(t, "AGENTS.md"))
	assert.Equal(t, "mine", e.read(t, "skills/new/SKILL.md"), "控制面没有的不删")
	assert.NoFileExists(t, filepath.Join(e.base, "skills/old/SKILL.md"))
	assert.NoFileExists(t, filepath.Join(e.base, "rules/r.md"))
	assert.NoDirExists(t, e.held)

	n := len(e.reqs)
	e.deliver(t, "resume.run", ompFile("config.yml", "a: 4"), ompFile("AGENTS.md", "v2"))
	assert.Len(t, e.reqs, n, "只有控制面的更新：不打扰")
	assert.Equal(t, "a: 4", e.read(t, "config.yml"))
}

// 留不下来：原文留在原处；模型服务与 MCP 的配置照样换掉，原文挪开；环境照常启动，之后能留了再补上。
func TestConfigKeepFailure(t *testing.T) {
	e := newKeepEnv(t)
	e.deliver(t, "setup.run", ompFile("config.yml", "a: 1"), ompFile("models.yml", "old"), ompFile("rules/r.md", "r1"))
	e.write(t, "config.yml", "a: 2")
	e.write(t, "models.yml", "old mine")
	e.write(t, "rules/r.md", "r1 mine")
	e.fail = true
	for range 2 { // 反复失败不会多出副本，也不会弄丢
		e.deliver(t, "resume.run", ompFile("config.yml", "a: 3"), ompFile("models.yml", "new"))
		assert.Equal(t, "a: 2", e.read(t, "config.yml"))
		assert.Equal(t, "r1 mine", e.read(t, "rules/r.md"), "控制面已删除，但没留好底")
		assert.Equal(t, "new", e.read(t, "models.yml"), "撤掉的模型服务不能复活")
		held, _ := filepath.Glob(filepath.Join(e.held, "*", "models.yml"))
		require.Len(t, held, 1)
		assert.Equal(t, "old mine", readFile(t, held[0]))
	}
	assert.Empty(t, e.take())

	e.fail = false
	e.deliver(t, "resume.run", ompFile("config.yml", "a: 3"), ompFile("models.yml", "new"))
	assert.Equal(t, map[string][2]string{
		"config.yml": {"a: 2", "a: 3"}, "models.yml": {"old mine", "new"}, "rules/r.md": {"r1 mine", "-"},
	}, e.take())
	assert.Equal(t, "a: 3", e.read(t, "config.yml"))
	assert.NoFileExists(t, filepath.Join(e.base, "rules/r.md"))
	assert.NoDirExists(t, e.held)
	assert.False(t, e.rt.configUnsaved)
}

// 控制面迟迟不答：到时限就按没留好处理，不拦着环境启动。
func TestConfigKeepTimeout(t *testing.T) {
	defer func(d time.Duration) { configKeepTimeout = d }(configKeepTimeout)
	configKeepTimeout = 50 * time.Millisecond
	e := newKeepEnv(t)
	e.deliver(t, "setup.run", ompFile("config.yml", "a: 1"))
	e.write(t, "config.yml", "a: 2")
	release := make(chan struct{})
	e.before = func() { <-release }
	e.deliver(t, "resume.run", ompFile("config.yml", "a: 3"))
	close(release)
	assert.Equal(t, "a: 2", e.read(t, "config.yml"))
}

// 留底应答之后、换掉之前 agent 又写了一次：那次写入同样留得住。
func TestConfigKeepLateWrite(t *testing.T) {
	e := newKeepEnv(t)
	e.deliver(t, "setup.run", ompFile("config.yml", "a: 1"), ompFile("AGENTS.md", "v1"))
	e.write(t, "config.yml", "a: 2")
	e.before = func() {
		e.write(t, "config.yml", "a: 2 late")
		e.write(t, "AGENTS.md", "v1 late")
	}
	e.deliver(t, "resume.run", ompFile("config.yml", "a: 3"), ompFile("AGENTS.md", "v2"))
	assert.Equal(t, map[string][2]string{"config.yml": {"a: 2 late", "a: 3"}, "AGENTS.md": {"v1 late", "v2"}}, e.take())
	assert.Equal(t, "a: 3", e.read(t, "config.yml"))
	assert.NoDirExists(t, e.held)
}

// 写到一半被杀：已经换成控制面版本的文件不当成改过；换下来还没确认的原文补上留底。
func TestConfigKeepAfterCrash(t *testing.T) {
	e := newKeepEnv(t)
	e.deliver(t, "setup.run", ompFile("config.yml", "a: 1"), ompFile("AGENTS.md", "v1"), ompFile("rules/r.md", "r1"))
	st := e.rt.loadOmpState()
	st.Files["config.yml"] = ompFileState{Sum: sumHex([]byte("a: 1")), Next: sumHex([]byte("a: 2"))}
	st.Files["AGENTS.md"] = ompFileState{Sum: sumHex([]byte("v1")), Next: sumHex([]byte("v2"))}
	require.NoError(t, e.rt.saveOmpState(st))
	e.write(t, "config.yml", "a: 2") // 已换；AGENTS.md 还没换
	for name, content := range map[string]string{
		"done-" + sumHex([]byte("a: 1")) + "-1/config.yml": "a: 1", // 本来就是控制面的，不必留
		"keep-2/models.yml": "mine",
	} {
		p := filepath.Join(e.held, name)
		require.NoError(t, os.MkdirAll(filepath.Dir(p), 0o700))
		require.NoError(t, os.WriteFile(p, []byte(content), 0o600))
	}
	e.deliver(t, "resume.run", ompFile("config.yml", "a: 5"), ompFile("AGENTS.md", "v5"), ompFile("rules/r.md", "r1"))
	assert.Equal(t, map[string][2]string{"models.yml": {"mine", "-"}}, e.take())
	assert.Equal(t, "a: 5", e.read(t, "config.yml"))
	assert.Equal(t, "v5", e.read(t, "AGENTS.md"))
	assert.NoDirExists(t, e.held)
}

// 旧版 orbd 只留下清单、没有哈希：按修改时间认，改得比清单晚的才算。
func TestConfigKeepLegacyManifest(t *testing.T) {
	e := newKeepEnv(t)
	e.deliver(t, "setup.run", ompFile("config.yml", "a: 1"), ompFile("AGENTS.md", "v1"))
	require.NoError(t, os.Remove(e.rt.ompStatePath()))
	old := time.Now().Add(-time.Hour)
	require.NoError(t, os.Chtimes(e.rt.ompManifestPath(), old, old))
	require.NoError(t, os.Chtimes(filepath.Join(e.base, "AGENTS.md"), old, old))
	e.write(t, "config.yml", "a: 2")
	e.deliver(t, "resume.run", ompFile("config.yml", "a: 3"), ompFile("AGENTS.md", "v2"))
	assert.Equal(t, map[string][2]string{"config.yml": {"a: 2", "a: 3"}}, e.take())
}

// 保存工作区：改过的下发文件不进归档，先留底；留不下来就不给归档，来源环境因此不会被删。
func TestConfigKeepBeforeArchive(t *testing.T) {
	e := newKeepEnv(t)
	e.deliver(t, "setup.run", ompFile("config.yml", "a: 1"))
	e.write(t, "config.yml", "a: 2")
	export := func() *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		e.rt.handleWorkspaceExport(w, httptest.NewRequestWithContext(t.Context(), http.MethodGet, "/workspace/export", nil))
		return w
	}
	e.fail = true
	w := export()
	require.Equal(t, http.StatusConflict, w.Code, w.Body.String())
	var rep apigen.WorkspaceArchiveReport
	require.NoError(t, json.Unmarshal(w.Body.Bytes(), &rep))
	require.Len(t, rep.Issues, 1)
	assert.Equal(t, "config_unsaved", rep.Issues[0].Reason)

	e.fail = false
	require.Equal(t, http.StatusOK, export().Code)
	assert.Equal(t, map[string][2]string{"config.yml": {"a: 2", "-"}}, e.take())
	assert.True(t, *e.reqs[len(e.reqs)-1].Archiving)
	assert.Equal(t, "a: 2", e.read(t, "config.yml"), "来源环境原样不动")
}

// 控制面不认识 config.keep：当成没留好，不覆盖。
func TestConfigKeepUnsupported(t *testing.T) {
	e := newKeepEnv(t)
	e.deliver(t, "setup.run", ompFile("config.yml", "a: 1"))
	e.write(t, "config.yml", "a: 2")
	e.cp.extra = func(string, json.RawMessage) (any, bool, error) { return nil, true, link.ErrMethodNotFound }
	e.deliver(t, "resume.run", ompFile("config.yml", "a: 3"))
	assert.Equal(t, "a: 2", e.read(t, "config.yml"))
}
