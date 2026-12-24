package server

import (
	"context"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/core/coretest"
	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/config"
)

// copiesRig 是「在 orb 里改全局配置」的端到端现场：真实控制面、真实 orbd、process 驱动。
type copiesRig struct {
	*m16Env
	t *testing.T
	// prompt 是模型端最近一次收到的请求正文（只有真实 omp 时有）。
	mu     sync.Mutex
	prompt string
}

const (
	copiesKnown       = "sk-registered-0123456789abcdefghij" // 登记在密钥库里
	copiesHandwritten = "hunter two, by hand"                // 用户手写，Oryn 不认识
)

func newCopiesRig(t *testing.T, omp string) *copiesRig {
	r := &copiesRig{t: t}
	r.m16Env = &m16Env{stack: newStack(t, m9Idle)}
	_, err := r.srv.Vault.Put(t.Context(), "COPIES_TOKEN", "env", copiesKnown, nil)
	require.NoError(t, err)
	if omp == "" {
		return r
	}
	up := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		b, _ := io.ReadAll(req.Body)
		if req.Method == http.MethodPost {
			r.mu.Lock()
			r.prompt = string(b)
			r.mu.Unlock()
		}
		w.Header().Set("Content-Type", "text/event-stream")
		fmt.Fprint(w, `data: {"id":"x","object":"chat.completion.chunk","created":1,"model":"m","choices":[{"index":0,"delta":{"role":"assistant","content":"ok"},"finish_reason":null}]}`+"\n\n"+
			`data: {"id":"x","object":"chat.completion.chunk","created":1,"model":"m","choices":[{"index":0,"delta":{},"finish_reason":"stop"}],"usage":{"prompt_tokens":1,"completion_tokens":1,"total_tokens":2}}`+"\n\ndata: [DONE]\n\n")
	}))
	t.Cleanup(func() { up.CloseClientConnections(); up.Close() })
	// 不带密钥的本机地址原样下发、直连，不必像别的用例那样改写 models.yml（那会被当成在 orb 里改过）
	t.Setenv("ORYN_AGENT_BIN", omp)
	r.raw(t, "PUT", "/api/v1/agent-config/files/models.yml", "providers:\n  fake:\n    baseUrl: "+up.URL+"/v1\n    auth: none\n    api: openai-completions\n    models: [{id: m, contextWindow: 200000, maxTokens: 1000}]\n", 200)
	r.raw(t, "PUT", "/api/v1/agent-config/files/config.yml", "modelRoles:\n  default: fake/m\n", 200)
	return r
}

func (r *copiesRig) central(content string) {
	r.t.Helper()
	r.raw(r.t, "PUT", "/api/v1/agent-config/files/AGENTS.md", content, 200)
}

func (r *copiesRig) thread(id string) threadView {
	r.t.Helper()
	var out threadView
	r.rest("GET", "/api/v1/threads/"+id, nil, &out, 200)
	return out
}

func (r *copiesRig) create() string {
	r.t.Helper()
	var out struct {
		Thread threadView `json:"thread"`
	}
	r.rest("POST", "/api/v1/threads", map[string]any{"prompt": "hi", "executor": map[string]any{"kind": "new_orb", "provider": "local", "type": "small"}}, &out, 201)
	r.waitThread(out.Thread.ID, 90*time.Second, func(v threadView) bool { return v.State == "idle" && v.OrbID != "" })
	return out.Thread.ID
}

func (r *copiesRig) agentDir(id string) string {
	return filepath.Join(r.drv.Root, "orbs", r.thread(id).OrbID, "home", ".omp", "agent")
}

func (r *copiesRig) edit(id, rel, content string) {
	r.t.Helper()
	p := filepath.Join(r.agentDir(id), rel)
	require.NoError(r.t, os.MkdirAll(filepath.Dir(p), 0o755))
	require.NoError(r.t, os.WriteFile(p, []byte(content), 0o644))
}

func (r *copiesRig) orbState(id string) string {
	var o struct {
		State string `json:"state"`
	}
	r.rest("GET", "/api/v1/orbs/"+r.thread(id).OrbID, nil, &o, 200)
	return o.State
}

func (r *copiesRig) pause(id, mode, state string) {
	r.t.Helper()
	r.rest("POST", "/api/v1/orbs/"+r.thread(id).OrbID+"/pause", map[string]any{"mode": mode}, nil, 202)
	require.Eventually(r.t, func() bool { return r.orbState(id) == state }, 60*time.Second, 50*time.Millisecond, state)
}

// say 发一条消息并等它跑完（orb 不在运行时先唤醒）。
func (r *copiesRig) say(id string) {
	r.t.Helper()
	before := r.entries(id)
	r.rest("POST", "/api/v1/threads/"+id+"/messages", map[string]any{"key": fmt.Sprintf("say-%d", time.Now().UnixNano()), "message": "再来"}, nil, 202)
	require.Eventually(r.t, func() bool {
		v := r.thread(id)
		return v.State == "idle" && v.OrbID != "" && r.entries(id) >= before+2
	}, 120*time.Second, 100*time.Millisecond)
}

func (r *copiesRig) entries(id string) int {
	var page struct {
		Entries []any `json:"entries"`
	}
	r.rest("GET", "/api/v1/threads/"+id+"/entries?limit=200", nil, &page, 200)
	return len(page.Entries)
}

// copies 返回线程看得到的留底：「路径 结果」，按时间从新到旧。
func (r *copiesRig) copies(id string) (list apigen.ConfigCopyList, names []string) {
	r.t.Helper()
	r.rest("GET", "/api/v1/threads/"+id+"/config-copies", nil, &list, 200)
	require.Empty(r.t, list.Unsaved)
	for _, c := range list.Copies {
		names = append(names, c.Path+" "+string(c.Outcome))
	}
	return list, names
}

func (r *copiesRig) original(id, copyID string) string {
	r.t.Helper()
	req, _ := http.NewRequestWithContext(r.t.Context(), "GET", r.http.URL+"/api/v1/threads/"+id+"/config-copies/"+copyID+"/download?original=true", nil)
	req.Header.Set("Authorization", "Bearer "+r.token)
	resp, err := http.DefaultClient.Do(req)
	require.NoError(r.t, err)
	defer resp.Body.Close()
	b, _ := io.ReadAll(resp.Body)
	require.Equal(r.t, 200, resp.StatusCode, string(b))
	return string(b)
}

// 改过的 AGENTS.md 与新建的技能经过停机、冻结、控制面重启，假 agent 另有更换环境与闲置回收：每次改动都留得住、只提示一次，
// orb 里用的始终是 Oryn 里的版本，技能一直在；库、归档、日志、导出里没有手写的与登记过的密钥。
func configCopiesFlow(t *testing.T, omp string) {
	r := newCopiesRig(t, omp)
	r.central("CENTRAL-ONE\n")
	id, other := r.create(), r.create()
	uses := func(want string) {
		t.Helper()
		b, err := os.ReadFile(filepath.Join(r.agentDir(id), "AGENTS.md"))
		require.NoError(t, err)
		require.Equal(t, want+"\n", string(b))
		if omp == "" {
			return
		}
		r.mu.Lock()
		defer r.mu.Unlock()
		assert.Contains(t, r.prompt, want, "真实 omp 用的是 Oryn 里的版本")
		assert.NotContains(t, r.prompt, "LOCAL")
		assert.Contains(t, r.prompt, "copies-e2e-skill", "新建的技能仍然生效")
	}
	const skill = "---\nname: mine\ndescription: copies-e2e-skill\n---\ntoken " + copiesKnown + "\n"
	local := func(n string) string { return "LOCAL-" + n + "\npassword: " + copiesHandwritten + "\n" }

	// 停机唤醒，期间 Oryn 里也改了同一个文件；另一台 orb 改了同名文件
	r.edit(id, "AGENTS.md", local("STOP"))
	r.edit(id, "skills/mine/SKILL.md", skill)
	r.edit(other, "AGENTS.md", local("OTHER"))
	r.pause(id, "stop", "stopped")
	r.pause(other, "stop", "stopped")
	r.central("CENTRAL-TWO\n")
	r.say(id)
	uses("CENTRAL-TWO")
	list, names := r.copies(id)
	assert.ElementsMatch(t, []string{"AGENTS.md replaced", "skills/mine/SKILL.md kept"}, names)
	for _, c := range list.Copies {
		assert.False(t, c.Seen)
		assert.Equal(t, map[string]string{"AGENTS.md": local("STOP"), "skills/mine/SKILL.md": skill}[c.Path], r.original(id, c.ID))
	}
	r.say(other)
	list, _ = r.copies(other)
	require.Len(t, list.Copies, 1, "各看各的")
	assert.Equal(t, local("OTHER"), r.original(other, list.Copies[0].ID))
	r.rest("POST", "/api/v1/threads/"+id+"/config-copies/seen", nil, nil, 204)

	// 没有新的改动：再唤醒一次不再提示
	r.pause(id, "stop", "stopped")
	r.say(id)
	list, _ = r.copies(id)
	assert.Len(t, list.Copies, 2)
	assert.False(t, slices.ContainsFunc(list.Copies, func(c apigen.ConfigCopy) bool { return !c.Seen }))

	latest := func(outcome, want string) {
		t.Helper()
		list, names := r.copies(id)
		require.Equal(t, "AGENTS.md "+outcome, names[0], names)
		assert.False(t, list.Copies[0].Seen)
		assert.Equal(t, local(want), r.original(id, list.Copies[0].ID))
	}

	// 冻结唤醒
	r.edit(id, "AGENTS.md", local("FREEZE"))
	r.pause(id, "freeze", "frozen")
	r.say(id)
	uses("CENTRAL-TWO")
	latest("replaced", "FREEZE")

	// 唤醒途中控制面重启
	r.edit(id, "AGENTS.md", local("RESTART"))
	r.pause(id, "stop", "stopped")
	r.rest("POST", "/api/v1/orbs/"+r.thread(id).OrbID+"/resume", nil, nil, 202)
	r.restart()
	require.Eventually(t, func() bool { return r.orbState(id) == "ready" }, 120*time.Second, 100*time.Millisecond)
	r.say(id)
	uses("CENTRAL-TWO")
	latest("replaced", "RESTART")
	list, _ = r.copies(id)
	assert.Len(t, list.Copies, 4, "重启不会多存一份")

	if omp == "" {
		// 更换环境：新 orb 从快照来，改过的文件也在里面。process 驱动下每台 orb 的 HOME 路径不同，真实 omp 拒绝打开记着别的目录的会话，这里与下面的回收只用假 agent 测
		r.edit(id, "AGENTS.md", local("SWAP"))
		from := r.thread(id).OrbID
		r.rest("POST", "/api/v1/orbs/"+from+"/swap", map[string]any{"type": "large"}, nil, 202)
		require.Eventually(t, func() bool { v := r.thread(id); return v.OrbID != from && v.OrbID != "" && r.orbState(id) == "ready" }, 120*time.Second, 100*time.Millisecond)
		r.say(id)
		uses("CENTRAL-TWO")
		latest("archived", "SWAP")
	}

	if omp == "" {
		// 闲置回收再恢复：改过的下发文件不进归档，靠留底。对账一分钟一轮，这里另起一个循环，立刻跑一轮
		r.edit(id, "AGENTS.md", local("RECLAIM"))
		from := r.thread(id).OrbID
		r.pause(id, "stop", "stopped")
		r.srv.WorkspaceArchives.SetWorkspace(config.Workspace{ReclaimAfter: config.Duration(time.Second)})
		ctx, cancel := context.WithCancel(t.Context())
		time.AfterFunc(1100*time.Millisecond, func() { r.srv.WorkspaceArchives.Run(ctx) })
		require.Eventually(t, func() bool { return r.thread(id).OrbID == "" }, time.Minute, 100*time.Millisecond, "回收")
		cancel()
		r.srv.WorkspaceArchives.SetWorkspace(config.Workspace{})
		r.say(id)
		require.NotEqual(t, from, r.thread(id).OrbID)
		uses("CENTRAL-TWO")
		latest("archived", "RECLAIM")
		// 技能随归档恢复，内容没变：下次唤醒不再提示
		n := len(must(r.copies(id)).Copies)
		r.pause(id, "stop", "stopped")
		r.say(id)
		assert.Len(t, must(r.copies(id)).Copies, n)
	}

	// 在 Oryn 里删掉：没改过的直接删，不当成 orb 里新建的
	r.rest("DELETE", "/api/v1/agent-config/files/AGENTS.md", nil, nil, 204)
	require.Eventually(t, func() bool {
		_, err := os.Stat(filepath.Join(r.agentDir(id), "AGENTS.md"))
		return os.IsNotExist(err)
	}, 30*time.Second, 50*time.Millisecond)
	n := len(must(r.copies(id)).Copies)
	r.pause(id, "stop", "stopped")
	r.say(id)
	assert.Len(t, must(r.copies(id)).Copies, n)

	r.noPlaintext(id)
	// 登记过的密钥换掉之后，差异、下载与分享里仍不露出旧值
	_, err := r.srv.Vault.Put(t.Context(), "COPIES_TOKEN", "env", "sk-replacement-9876543210zyxwvut", nil)
	require.NoError(t, err)
	r.noPlaintext(id)
}

func must(l apigen.ConfigCopyList, _ []string) apigen.ConfigCopyList { return l }

// noPlaintext 在控制面数据目录（库、归档、日志）、orbd 的日志与对话导出里找手写的与登记过的密钥。
func (r *copiesRig) noPlaintext(id string) {
	r.t.Helper()
	_, err := r.srv.Store.DB.ExecContext(context.Background(), `PRAGMA wal_checkpoint(TRUNCATE)`)
	require.NoError(r.t, err)
	check := func(where string, b []byte) {
		for _, s := range []string{copiesKnown, copiesHandwritten} {
			if strings.Contains(string(b), s) {
				r.t.Errorf("%s 里有明文", where)
			}
		}
	}
	files := 0
	scan := func(p string, d fs.DirEntry, err error) error {
		if err != nil || !d.Type().IsRegular() {
			return nil //nolint:nilerr // 运行中的目录：消失的文件跳过
		}
		if b, err := os.ReadFile(p); err == nil {
			files++
			check(p, b)
		}
		return nil
	}
	require.NoError(r.t, filepath.WalkDir(r.cfg.DataDir, scan))
	logs, _ := filepath.Glob(filepath.Join(r.drv.Root, "orbs", "*", "orbd.log"))
	more, _ := filepath.Glob(filepath.Join(r.drv.Root, "orbs", "*", "home", ".cache", "oryn", "*.log"))
	for _, p := range append(logs, more...) {
		b, err := os.ReadFile(p)
		require.NoError(r.t, err)
		check(p, b)
	}
	require.NotZero(r.t, files)
	require.NotEmpty(r.t, logs)
	get := func(p string) []byte {
		req, _ := http.NewRequestWithContext(r.t.Context(), "GET", r.http.URL+p, nil)
		req.Header.Set("Authorization", "Bearer "+r.token)
		resp, err := http.DefaultClient.Do(req)
		require.NoError(r.t, err)
		defer resp.Body.Close()
		b, _ := io.ReadAll(resp.Body)
		require.Equal(r.t, 200, resp.StatusCode, string(b))
		return b
	}
	check("对话导出", get("/api/v1/threads/"+id+"/export?format=json"))

	// 主人在页面上看到的提示、内容与差异，以及分享页
	check("留底列表", get("/api/v1/threads/"+id+"/config-copies"))
	list, _ := r.copies(id)
	require.NotEmpty(r.t, list.Copies)
	for _, c := range list.Copies {
		check("差异 "+c.Path, get("/api/v1/threads/"+id+"/config-copies/"+c.ID))
		check("下载 "+c.Path, get("/api/v1/threads/"+id+"/config-copies/"+c.ID+"/download"))
	}
	var share shareView
	r.rest("POST", "/api/v1/threads/"+id+"/shares", map[string]any{"mode": "snapshot", "acknowledgeFindings": true}, &share, 201)
	for _, p := range []string{"", "/entries?limit=200"} {
		code, _, body := r.anonGet("/api/v1/public/shares/" + share.Slug + p)
		require.Equal(r.t, 200, code, body)
		check("分享页", []byte(body))
	}
}

func TestE2EConfigCopies(t *testing.T) { configCopiesFlow(t, "") }

// 环境暂时查不到、从损坏的机器里救回来、确认丢失：查不到与丢失时不留底、不提示改过或删过配置；救回来的机器带着原来的
// 改动，只留一次底，原机器清掉之后内容仍取得回来。
func TestE2EConfigCopiesMissingOrb(t *testing.T) {
	r := newCopiesRig(t, "")
	r.central("CENTRAL-ONE\n")
	id := r.create()
	orb := r.thread(id).OrbID
	home := r.drv.HomeDir(orb)
	missing := func() string {
		var o struct {
			Missing *struct {
				Kind string `json:"kind"`
			} `json:"missing"`
		}
		r.rest("GET", "/api/v1/orbs/"+orb, nil, &o, 200)
		if o.Missing == nil {
			return ""
		}
		return o.Missing.Kind
	}
	quiet := func(n int) {
		t.Helper()
		list, names := r.copies(id)
		assert.Len(t, list.Copies, n, names)
		assert.Empty(t, list.Unsaved)
	}
	send := func(key string) {
		r.rest("POST", "/api/v1/threads/"+id+"/messages", map[string]any{"key": key, "message": "再来"}, nil, 202)
	}
	idle := func(n int) {
		t.Helper()
		require.Eventually(t, func() bool { return r.thread(id).State == "idle" && r.entries(id) >= n }, 90*time.Second, 50*time.Millisecond)
	}

	r.edit(id, "AGENTS.md", "LOCAL-ONE\n")
	r.edit(id, "skills/mine/SKILL.md", "mine\n")
	r.pause(id, "stop", "stopped")

	// 暂时查不到：机器与 provider 的记录都看不到（数据目录没挂上）
	known := filepath.Join(r.drv.Root, "known")
	require.NoError(t, os.Rename(home, home+"-away"))
	require.NoError(t, os.Rename(known, known+"-away"))
	n := r.entries(id)
	send("missing-1")
	require.Eventually(t, func() bool { return missing() == "unavailable" }, 60*time.Second, 50*time.Millisecond)
	quiet(0)

	// 恢复时是一台把原机器的文件全部复制过来的新机器，原机器还在旁边
	require.NoError(t, exec.Command("cp", "-a", home+"-away", home).Run())
	_ = os.RemoveAll(known)
	require.NoError(t, os.Rename(known+"-away", known))
	idle(n + 2)
	assert.Empty(t, missing())
	b, err := os.ReadFile(filepath.Join(home, ".omp", "agent", "AGENTS.md"))
	require.NoError(t, err)
	assert.Equal(t, "CENTRAL-ONE\n", string(b))
	quiet(2)

	// 原机器过了保留期清掉：留底在控制面，照样取得回来；再唤醒也不重复提示
	require.NoError(t, os.RemoveAll(home+"-away"))
	r.pause(id, "stop", "stopped")
	r.say(id)
	quiet(2)
	list, _ := r.copies(id)
	for _, c := range list.Copies {
		assert.Equal(t, map[string]string{"AGENTS.md": "LOCAL-ONE\n", "skills/mine/SKILL.md": "mine\n"}[c.Path], r.original(id, c.ID))
	}

	// 确认丢失：改过的内容跟着没了，但不能说成用户删了配置
	r.edit(id, "AGENTS.md", "LOCAL-TWO\n")
	r.pause(id, "stop", "stopped")
	require.NoError(t, os.RemoveAll(home))
	send("missing-2")
	require.Eventually(t, func() bool { return missing() == "lost" }, 60*time.Second, 50*time.Millisecond)
	quiet(2)
}

func TestE2EConfigCopiesRealOmp(t *testing.T) {
	configCopiesFlow(t, coretest.SharedNatives(t, coretest.PinnedOmp(t, "../..")))
}
