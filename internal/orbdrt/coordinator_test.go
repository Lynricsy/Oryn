package orbdrt

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/envtest"
	"github.com/Lynricsy/Oryn/internal/link"
	"github.com/Lynricsy/Oryn/internal/orbsock"
)

// startCoordinator 以协调宿主模式起一个运行时：link 走 net.Pipe（第一次 Connect 给出会话，之后 ErrNoRedial），
// 对端由 fakeCP.serve 服务。返回运行时、假控制面与 Run 结束的信号。
func startCoordinator(t *testing.T) (*Runtime, *fakeCP, <-chan struct{}, *atomic.Int32) {
	rt, cp, done, dials := startUnpreparedCoordinator(t)
	cp.waitNotif(t, 0, "hello", nil)
	require.NoError(t, cp.call(t, "setup.run", apigen.LinkCtlSetupRunParams{}, nil))
	return rt, cp, done, dials
}

func startUnpreparedCoordinator(t *testing.T) (*Runtime, *fakeCP, <-chan struct{}, *atomic.Int32) {
	t.Helper()
	cp := newFakeCP(t)
	a, b := net.Pipe()
	var dials atomic.Int32
	go func() {
		sess, err := link.NewConnSession(b, false)
		if err != nil {
			return
		}
		cp.serve(sess)
	}()
	rt, err := New(Config{
		Coordinator:   true,
		OrbID:         "orb-coord",
		Home:          t.TempDir(),
		AgentBin:      fakeompBin,
		EgressAddr:    "127.0.0.1:0",
		Version:       "test-coord",
		PollInterval:  200 * time.Millisecond,
		RestartDelays: []time.Duration{50 * time.Millisecond},
		InitTimeout:   20 * time.Second,
		Connect: func(context.Context) (*link.Session, error) {
			if dials.Add(1) > 1 {
				return nil, ErrNoRedial
			}
			return link.NewConnSession(a, true)
		},
	})
	require.NoError(t, err)
	assert.Nil(t, rt.desk)
	rt.agentVersion = "omp/19.9.0"
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = rt.Run(ctx)
	}()
	t.Cleanup(func() {
		rt.stopAllAgents(5 * time.Second)
		cancel()
		<-done
	})
	return rt, cp, done, &dials
}

func ctlCode(err error) string {
	var ce *link.CtlError
	if errors.As(err, &ce) {
		return ce.Code
	}
	return ""
}

// H3：hello 的特性恰为 ["coordinator", "omphome-apply", "library", "entries-flush", "conversation-output"]；不在白名单里的 ctl 方法回 method_not_found；不写 orb 扩展与技能。
func TestCoordinatorHelloAndRejectedMethods(t *testing.T) {
	rt, cp, _, _ := startCoordinator(t)
	_, raw := cp.waitNotif(t, 0, "hello", nil)
	var hello apigen.LinkCtlHelloParams
	require.NoError(t, json.Unmarshal(raw, &hello))
	assert.Equal(t, []string{"coordinator", "omphome-apply", "library", "entries-flush", "conversation-output"}, hello.Features)
	assert.Nil(t, hello.Configured, "协调宿主不上报 configured")
	assert.Equal(t, "test-coord", hello.OrbdVersion)

	for _, m := range []string{"fs.copyTree", "fs.move", string(apigen.MethodPortalConfigure), string(apigen.MethodProfileMode)} {
		err := cp.call(t, m, map[string]any{}, nil)
		assert.Equal(t, link.CodeMethodNotFound, ctlCode(err), "%s: %v", m, err)
	}
	_, err := os.Stat(rt.extensionPath())
	assert.ErrorIs(t, err, os.ErrNotExist)
	_, err = os.Stat(orbsock.Path(rt.home))
	assert.ErrorIs(t, err, os.ErrNotExist, "no local control socket on the coordinator host")
}

// 图片目录与单个图片都不能用指向受管配置的链接替代。
func TestCoordinatorBlobLinks(t *testing.T) {
	rt, cp, _, _ := startCoordinator(t)
	cp.waitNotif(t, 0, "hello", nil)
	dir := filepath.Join(rt.home, ".omp/state/omp/blobs")
	config := filepath.Join(rt.home, ".omp/agent/models.yml")
	require.NoError(t, os.WriteFile(config, []byte("settings"), 0600))
	name := strings.Repeat("a", 64)
	require.NoError(t, os.Symlink(config, filepath.Join(dir, name)))
	var res apigen.LinkCtlBlobFetchResult
	err := cp.call(t, "blob.fetch", apigen.LinkCtlBlobFetchParams{Sha256: name}, &res)
	require.True(t, err != nil || !res.Found, "不能把链接指向的配置当作图片发送")
	require.NoError(t, os.Remove(filepath.Join(dir, name)))
	require.NoError(t, os.Remove(dir))
	require.NoError(t, os.Symlink(filepath.Dir(config), dir))
	input := filepath.Join(rt.home, "sample.png")
	require.NoError(t, os.WriteFile(input, []byte("image"), 0600))
	tl := tailer{t: &thread{r: rt}}
	_, _, err = tl.snapshotFile(t.Context(), input, "")
	require.Error(t, err)
	require.NoFileExists(t, filepath.Join(filepath.Dir(config), shaHex([]byte("image"))))
}

func TestCoordinatorBlobFetch(t *testing.T) {
	rt, cp, _, _ := startCoordinator(t)
	cp.waitNotif(t, 0, "hello", nil)
	sha := strings.Repeat("ab", 32)
	require.NoError(t, os.WriteFile(filepath.Join(rt.home, ".omp", "state", "omp", "blobs", sha), []byte("PNGDATA"), 0o644))

	var res apigen.LinkCtlBlobFetchResult
	require.NoError(t, cp.call(t, "blob.fetch", apigen.LinkCtlBlobFetchParams{Sha256: strings.Repeat("cd", 32)}, &res))
	assert.False(t, res.Found)
	require.NoError(t, cp.call(t, "blob.fetch", apigen.LinkCtlBlobFetchParams{Sha256: sha}, &res))
	assert.True(t, res.Found)
	select {
	case st := <-cp.blobs:
		assert.Equal(t, sha, st.Header.SHA256)
		assert.EqualValues(t, 7, st.Header.Size)
		b, err := io.ReadAll(st)
		require.NoError(t, err)
		assert.Equal(t, "PNGDATA", string(b))
	case <-time.After(10 * time.Second):
		t.Fatal("no blob stream")
	}
	err := cp.call(t, "blob.fetch", apigen.LinkCtlBlobFetchParams{Sha256: "../etc/passwd"}, nil)
	assert.Equal(t, link.CodeInvalidParams, ctlCode(err))
}

// H3：setup.run 带仓库 / 脚本 / git / env 被拒；只带 ompHome 时文件落盘、不跑任何东西、不发 setup.result。
func TestCoordinatorSetup(t *testing.T) {
	rt, cp, _, _ := startCoordinator(t)
	cp.waitNotif(t, 0, "hello", nil)
	script := "touch /tmp/should-not-run"
	for name, p := range map[string]apigen.LinkCtlSetupRunParams{
		"script":   {Scripts: apigen.LinkCtlSetupScripts{Setup: &script}},
		"resume":   {Scripts: apigen.LinkCtlSetupScripts{Resume: &script}},
		"repo":     {Repo: &apigen.LinkCtlSetupRepo{URL: "https://example.com/r.git"}},
		"gitHosts": {GitHosts: []string{"github.com"}},
		"env":      {Env: map[string]string{"A": "b"}},
		"identity": {GitIdentity: &apigen.GitIdentity{Name: "n", Email: "e@x"}},
	} {
		err := cp.call(t, "setup.run", p, nil)
		assert.Equal(t, link.CodeInvalidParams, ctlCode(err), "%s: %v", name, err)
	}
	models := "providers: {}\n"
	skill := "---\nname: oryn\n---\n"
	var res apigen.LinkCtlSetupRunResult
	require.NoError(t, cp.call(t, "setup.run", apigen.LinkCtlSetupRunParams{
		OmpHome: []apigen.LinkCtlOmpHomeFile{
			{Path: "models.yml", Mode: 0o600, ContentB64: base64.StdEncoding.EncodeToString([]byte(models))},
			// 全局助手的内置技能经 omp-home 下发
			{Path: "skills/oryn/SKILL.md", Mode: 0o644, ContentB64: base64.StdEncoding.EncodeToString([]byte(skill))},
		},
	}, &res))
	assert.True(t, res.Ok)
	assert.False(t, res.SetupRan)
	b, err := os.ReadFile(filepath.Join(rt.home, ".omp", "agent", "models.yml"))
	require.NoError(t, err)
	assert.Equal(t, models, string(b))
	b, err = os.ReadFile(filepath.Join(rt.home, ".omp", "agent", "skills", "oryn", "SKILL.md"))
	require.NoError(t, err)
	assert.Equal(t, skill, string(b))
	// 第二次不再带它们：按清单删除。
	require.NoError(t, cp.call(t, "resume.run", apigen.LinkCtlSetupRunParams{}, &res))
	_, err = os.Stat(filepath.Join(rt.home, ".omp", "agent", "models.yml"))
	assert.ErrorIs(t, err, os.ErrNotExist)
	_, err = os.Stat(filepath.Join(rt.home, ".omp", "agent", "skills", "oryn", "SKILL.md"))
	assert.ErrorIs(t, err, os.ErrNotExist)

	cp.mu.Lock()
	defer cp.mu.Unlock()
	for _, n := range cp.notifs {
		assert.NotEqual(t, string(apigen.MethodSetupResult), n.method)
		assert.NotEqual(t, "setup.log", n.method)
	}
	_, err = os.Stat(filepath.Join(rt.home, ".cache", "oryn", "logs", "setup.log"))
	assert.ErrorIs(t, err, os.ErrNotExist)
}

// H3：agent.start 的协调档——参数恰为约定的列表，环境从零构造，覆盖层原文落盘；非法 profile / systemPrompt / env 被拒。
func TestCoordinatorAgentStart(t *testing.T) {
	rt, cp, _, _ := startCoordinator(t)
	cp.waitNotif(t, 0, "hello", nil)
	const thread = "T-01932f6e-8d1a-7c3b-9f2e-0123456789ab"
	coord := apigen.AgentProfileCoordinator
	oneLine := "You are the coordinator."
	home := rt.conversationHome(thread)
	dump := filepath.Join(home, "tmp", "dump.json")
	prompt := "#dump " + dump + "\nYou are the Oryn coordinator.\nKeep replies short."
	base := apigen.LinkCtlAgentStartParams{ThreadID: thread, SessionDir: "~/.oryn/threads/" + thread}

	bad := map[string]apigen.LinkCtlAgentStartParams{}
	p := base
	p.SystemPrompt = &prompt
	bad["no profile"] = p
	p = base
	p.Profile = &coord
	bad["no prompt"] = p
	p.SystemPrompt = &oneLine
	bad["one-line prompt"] = p
	p.SystemPrompt = &prompt
	p.Env = map[string]string{"SECRET": "x"}
	bad["env"] = p
	for name, p := range bad {
		err := cp.call(t, "agent.start", p, nil)
		assert.Equal(t, link.CodeInvalidParams, ctlCode(err), "%s: %v", name, err)
	}

	p = base
	p.Profile, p.SystemPrompt = &coord, &prompt
	p.InitFrames = []apigen.OmpFrame{
		{"type": "open_session", "sessionDir": "~/.oryn/threads/" + thread},
		{"type": "set_event_filter", "events": nil, "messageUpdates": "delta"},
		{"type": "set_host_tools", "tools": []any{map[string]any{"name": "create_thread", "description": "d", "parameters": map[string]any{}}}},
	}
	var res apigen.LinkCtlAgentStartResult
	require.NoError(t, cp.call(t, "agent.start", p, &res))
	require.Positive(t, res.Pid)
	cp.waitNotif(t, 0, "agent.status", statusIs(thread, "ready"))

	var rec struct {
		Args         []string          `json:"args"`
		Env          map[string]string `json:"env"`
		Cwd          string            `json:"cwd"`
		SystemPrompt string            `json:"systemPrompt"`
	}
	b, err := os.ReadFile(dump)
	require.NoError(t, err)
	require.NoError(t, json.Unmarshal(b, &rec))
	cwd := filepath.Join(rt.home, ".oryn", "coordinator", "cwd")
	overlay := filepath.Join(rt.home, ".oryn", "coordinator", "overlays", "overlay-space.yml")
	promptFile := filepath.Join(rt.home, ".oryn", "coordinator", "prompts", thread+".md")
	// Space 只给待办和文生图，不给文件读写、代码执行、PI_PROXY 或 MCP。
	assert.Equal(t, []string{
		"--mode", "rpc-ui", "--cwd", cwd, "--session-dir", filepath.Join(rt.home, ".oryn", "threads", thread),
		"--no-tools", "--tools", "todo,generate_image", "--no-skills", "--no-extensions", "--no-rules", "--no-context-files", "--no-lsp",
		"--config", overlay, "--system-prompt", promptFile,
	}, rec.Args)
	// L4：argv 只带路径，不含提示词正文；omp 按文件读到的正文与下发的一致。
	for _, a := range rec.Args {
		assert.NotContains(t, a, "You are the Oryn coordinator", "system prompt text leaked into argv")
	}
	assert.Equal(t, prompt, rec.SystemPrompt, "the agent read the system prompt from the file")
	pf, err := os.Stat(promptFile)
	require.NoError(t, err)
	assert.Equal(t, os.FileMode(0o600), pf.Mode().Perm())
	got, err := os.ReadFile(promptFile)
	require.NoError(t, err)
	assert.Equal(t, prompt, string(got))
	assert.NotContains(t, rec.Args, "-e")
	assert.Equal(t, cwd, rec.Cwd)
	envtest.EqualAll(t, map[string]string{
		"HOME": home, "PATH": "/usr/bin:/bin", "LANG": "C.UTF-8", "TMPDIR": filepath.Join(home, "tmp"),
		"PI_RPC_EMIT_TITLE": "1", "PI_NOTIFICATIONS": "off", "OTEL_SDK_DISABLED": "true", "PI_INTENT_TRACING": "1",
		"ORYN_NERD_GLYPHS": "1", "ORYN_THREAD_ID": thread,
		"PI_NATIVES_DIR": filepath.Join(rt.home, ".oryn/coordinator/natives"), "XDG_DATA_HOME": filepath.Join(rt.home, ".omp/state"),
	}, rec.Env)
	ov, err := os.ReadFile(overlay)
	require.NoError(t, err)
	assert.Equal(t, coordinatorOverlay(coordinatorSpaceMode)+coordinatorSpaceOverlay, string(ov))
	assert.Contains(t, string(ov), `autoUpdate: "off"`)
	assert.Contains(t, string(ov), "generate_image: { enabled: false }")
	assert.Contains(t, string(ov), "media: { enabled: true }")
	assert.NotContains(t, string(ov), "skills:", "Space 协调者不加载技能")

	// web（全局助手，M19 第一层）：多 web_search / generate_image、PI_PROXY 与 ORYN_MCP_BASE，覆盖层另写一份且生图打开
	const thread2 = "T-01932f6e-8d1a-7c3b-9f2e-0123456789ac"
	dump2 := filepath.Join(rt.conversationHome(thread2), "tmp", "dump2.json")
	prompt2 := "#dump " + dump2 + "\nYou are the Oryn assistant.\nKeep replies short."
	web, mcpTok := true, "mcp-secret-token"
	p2 := apigen.LinkCtlAgentStartParams{ThreadID: thread2, SessionDir: "~/.oryn/threads/" + thread2, Profile: &coord, SystemPrompt: &prompt2, Web: &web, McpToken: &mcpTok}
	p2.InitFrames = []apigen.OmpFrame{{"type": "open_session", "sessionDir": "~/.oryn/threads/" + thread2}}
	require.NoError(t, cp.call(t, "agent.start", p2, &res))
	cp.waitNotif(t, 0, "agent.status", statusIs(thread2, "ready"))
	b, err = os.ReadFile(dump2)
	require.NoError(t, err)
	require.NoError(t, json.Unmarshal(b, &rec))
	webOverlay := filepath.Join(rt.home, ".oryn", "coordinator", "overlays", "overlay-web.yml")
	assert.Equal(t, []string{
		"--mode", "rpc-ui", "--cwd", cwd, "--session-dir", filepath.Join(rt.home, ".oryn", "threads", thread2),
		"--no-tools", "--tools", "read,write,web_search,generate_image", "--skills", "oryn,oryn-docs,learn-from-demonstration,bot-*", "--no-extensions", "--no-rules", "--no-context-files", "--no-lsp",
		"--config", webOverlay, "--system-prompt", filepath.Join(rt.home, ".oryn", "coordinator", "prompts", thread2+".md"),
	}, rec.Args)
	egress := "http://" + rt.egressLn.Addr().String()
	assert.Equal(t, filepath.Dir(dump2), rec.Env["TMPDIR"])
	assert.NotEqual(t, home, rec.Env["HOME"])
	for _, view := range []string{home, rec.Env["HOME"]} {
		cache, err := filepath.EvalSymlinks(filepath.Join(view, ".omp"))
		require.NoError(t, err)
		assert.Equal(t, filepath.Join(rt.home, ".omp"), cache)
	}
	assert.Equal(t, egress, rec.Env["PI_PROXY"])
	assert.Equal(t, egress, rec.Env["ORYN_MCP_BASE"])
	envtest.Equal(t, rec.Env, "ORYN_MCP_TOKEN", mcpTok)
	assert.Equal(t, "1", rec.Env["ORYN_ALLOW_RESTRICTED_MCP"])
	for _, a := range rec.Args {
		assert.NotContains(t, a, mcpTok, "凭据不进 argv")
	}
	ov, err = os.ReadFile(webOverlay)
	require.NoError(t, err)
	assert.Equal(t, coordinatorOverlay(coordinatorWebMode), string(ov))
	assert.Contains(t, string(ov), "generate_image: { enabled: true }")
	assert.Contains(t, string(ov), "media: { enabled: true }")
	assert.Contains(t, string(ov), "skills: { enabled: true")
	ov, err = os.ReadFile(overlay)
	require.NoError(t, err)
	assert.Contains(t, string(ov), "generate_image: { enabled: false }", "Space 的覆盖层不被覆盖")
	entries, err := os.ReadDir(cwd)
	require.NoError(t, err)
	assert.Empty(t, entries, "the coordinator cwd stays empty")
}

func TestCoordinatorAgentSpecLegacySpace(t *testing.T) {
	for _, version := range []string{"omp/19.8.15", ""} {
		rt := &Runtime{home: t.TempDir(), agentVersion: version}
		const thread = "T-01932f6e-8d1a-7c3b-9f2e-0123456789ad"
		coord := apigen.AgentProfileCoordinator
		prompt := "You are a coordinator.\nReply briefly."
		args, _, _, _, err := rt.coordinatorAgentSpec(apigen.LinkCtlAgentStartParams{
			ThreadID: thread, Profile: &coord, SystemPrompt: &prompt,
		}, filepath.Join(rt.home, ".oryn", "threads", thread))
		require.NoError(t, err)
		assert.Contains(t, args, "todo")
		assert.NotContains(t, strings.Join(args, ","), "generate_image")
	}
}

// 核对各角色的 argv、覆盖层与出站环境；variant 与 web 互斥、未知变体被拒。
func TestCoordinatorAgentSpecVariants(t *testing.T) {
	rt, cp, _, _ := startCoordinator(t)
	cp.waitNotif(t, 0, "hello", nil)
	const thread = "T-01932f6e-8d1a-7c3b-9f2e-0123456789ad"
	coord := apigen.AgentProfileCoordinator
	prompt := "You are a researcher.\nReply with JSON."
	tok := "mcp-research-token"
	dir := filepath.Join(rt.home, ".oryn", "threads", thread)
	cbase := filepath.Join(rt.home, ".oryn", "coordinator")
	cwd := filepath.Join(cbase, "cwd")
	promptFile := filepath.Join(cbase, "prompts", thread+".md")
	egress := "http://" + rt.egressLn.Addr().String()
	params := func(variant apigen.LinkCtlAgentStartParamsVariant, web bool, token *string) apigen.LinkCtlAgentStartParams {
		p := apigen.LinkCtlAgentStartParams{ThreadID: thread, Profile: &coord, SystemPrompt: &prompt, McpToken: token}
		if variant != "" {
			p.Variant = &variant
		}
		if web {
			p.Web = &web
		}
		return p
	}
	argv := func(tools []string, skills []string, overlay string) []string {
		a := []string{"--mode", "rpc-ui", "--cwd", cwd, "--session-dir", dir, "--no-tools"}
		a = append(a, tools...)
		a = append(a, skills...)
		return append(a, "--no-extensions", "--no-rules", "--no-context-files", "--no-lsp",
			"--config", filepath.Join(cbase, "overlays", overlay), "--system-prompt", promptFile)
	}
	cases := []struct {
		name        string
		p           apigen.LinkCtlAgentStartParams
		variant     string
		args        []string
		overlay     string
		overlayBody string
		env         map[string]string // 出站相关的三个变量；缺省的键表示不应存在
	}{
		{
			name: "omitted (space)", p: params("", false, &tok),
			args: argv([]string{"--tools", "todo,generate_image"}, []string{"--no-skills"}, "overlay-space.yml"), overlay: "overlay-space.yml",
			overlayBody: coordinatorOverlay(coordinatorSpaceMode) + coordinatorSpaceOverlay, env: map[string]string{},
		},
		{
			name: "omitted (web)", p: params("", true, &tok),
			args: argv([]string{"--tools", "read,write,web_search,generate_image"}, []string{"--skills", "oryn,oryn-docs,learn-from-demonstration,bot-*"}, "overlay-web.yml"), overlay: "overlay-web.yml",
			overlayBody: coordinatorOverlay(coordinatorWebMode), env: map[string]string{"PI_PROXY": egress, "ORYN_MCP_BASE": egress, "ORYN_MCP_TOKEN": tok, "ORYN_ALLOW_RESTRICTED_MCP": "1"},
		},
		{
			name: "omitted (web, no token)", p: params("", true, nil),
			args: argv([]string{"--tools", "read,write,web_search,generate_image"}, []string{"--skills", "oryn,oryn-docs,learn-from-demonstration,bot-*"}, "overlay-web.yml"), overlay: "overlay-web.yml",
			overlayBody: coordinatorOverlay(coordinatorWebMode), env: map[string]string{"PI_PROXY": egress, "ORYN_MCP_BASE": egress, "ORYN_ALLOW_RESTRICTED_MCP": "1"},
		},
		{
			name: "space_web", p: params(apigen.AgentVariantSpaceWeb, false, &tok), variant: "space_web",
			args: argv([]string{"--tools", "todo,generate_image,web_search,read"}, []string{"--no-skills"}, "overlay-space-web.yml"), overlay: "overlay-space-web.yml",
			overlayBody: coordinatorOverlay(coordinatorSpaceMode) + coordinatorSpaceOverlay + spaceWebOverlay,
			env:         map[string]string{"PI_PROXY": "http://space:public@" + rt.egressLn.Addr().String()},
		},
		{
			name: "research_web", p: params(apigen.AgentVariantResearchWeb, false, &tok), variant: "research_web",
			args: argv([]string{"--tools", "web_search,read"}, []string{"--no-skills"}, "overlay-research-web.yml"), overlay: "overlay-research-web.yml",
			overlayBody: coordinatorOverlay(coordinatorMode{}) + "read: { remoteOnly: true }\nprompt: { fileMentions: false }\n",
			env:         map[string]string{"PI_PROXY": egress},
		},
		{
			name: "research_private", p: params(apigen.AgentVariantResearchPrivate, false, &tok), variant: "research_private",
			args: argv(nil, []string{"--no-skills"}, "overlay-research-private.yml"), overlay: "overlay-research-private.yml",
			overlayBody: strings.Replace(coordinatorOverlay(coordinatorMode{}), "mcp: { enableProjectConfig: false }",
				"mcp: { enableProjectConfig: false, shared: false, startupTimeoutMs: 0 }", 1) + "prompt: { fileMentions: false }\n",
			env: map[string]string{"ORYN_MCP_BASE": egress, "ORYN_MCP_TOKEN": tok, "ORYN_ALLOW_RESTRICTED_MCP": "1"},
		},
		{
			name: "research_private without token", p: params(apigen.AgentVariantResearchPrivate, false, nil), variant: "research_private",
			args: argv(nil, []string{"--no-skills"}, "overlay-research-private.yml"), overlay: "overlay-research-private.yml",
			overlayBody: strings.Replace(coordinatorOverlay(coordinatorMode{}), "mcp: { enableProjectConfig: false }",
				"mcp: { enableProjectConfig: false, shared: false, startupTimeoutMs: 0 }", 1) + "prompt: { fileMentions: false }\n",
			env: map[string]string{"ORYN_ALLOW_RESTRICTED_MCP": "1"},
		},
		{
			name: "main_restricted", p: params(apigen.AgentVariantMainRestricted, false, &tok), variant: "main_restricted",
			args: argv([]string{"--tools", "read"}, []string{"--no-skills"}, "overlay.yml"), overlay: "overlay.yml",
			overlayBody: coordinatorOverlay(coordinatorMode{}), env: map[string]string{},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			args, gotCwd, env, variant, err := rt.coordinatorAgentSpec(tc.p, dir)
			require.NoError(t, err)
			assert.Equal(t, tc.args, args)
			assert.Equal(t, cwd, gotCwd)
			assert.Equal(t, tc.variant, variant)
			for _, k := range []string{"PI_PROXY", "ORYN_MCP_BASE", "ORYN_MCP_TOKEN", "ORYN_ALLOW_RESTRICTED_MCP"} {
				want, ok := tc.env[k]
				got, has := env[k]
				assert.Equal(t, ok, has, "%s present", k)
				assert.Equal(t, want, got, k)
			}
			for _, a := range args {
				assert.NotContains(t, a, tok, "凭据不进 argv")
			}
			ov, err := os.ReadFile(filepath.Join(cbase, "overlays", tc.overlay))
			require.NoError(t, err)
			assert.Equal(t, tc.overlayBody, string(ov))
			if tc.variant != "" {
				assert.NotContains(t, string(ov), "skills:", "变体不加载技能")
				assert.Contains(t, string(ov), "generate_image: { enabled: false }")
				if tc.variant == "space_web" {
					assert.Contains(t, string(ov), "media: { enabled: true }")
					assert.Contains(t, string(ov), "read: { remoteOnly: true }")
					assert.Contains(t, string(ov), "fileMentions: false")
				} else {
					assert.Contains(t, string(ov), "media: { enabled: false }")
				}
			}
		})
	}
	ov, err := os.ReadFile(filepath.Join(cbase, "overlays", "overlay-research-web.yml"))
	require.NoError(t, err)
	assert.Contains(t, string(ov), "remoteOnly: true")
	assert.Contains(t, string(ov), "fileMentions: false")

	// M44：控制面下发的技能白名单照用（专职 Bot 只看得到自己的前缀）；Space 协调者与变体即使带了也不加载技能
	withSkills := func(p apigen.LinkCtlAgentStartParams) apigen.LinkCtlAgentStartParams {
		p.Skills = []string{"oryn", "oryn-docs", "babcdefgh-*"}
		return p
	}
	args, _, _, _, err := rt.coordinatorAgentSpec(withSkills(params("", true, &tok)), dir)
	require.NoError(t, err)
	assert.Equal(t, argv([]string{"--tools", "read,write,web_search,generate_image"}, []string{"--skills", "oryn,oryn-docs,babcdefgh-*"}, "overlay-web.yml"), args)
	args, _, _, _, err = rt.coordinatorAgentSpec(withSkills(params("", false, nil)), dir)
	require.NoError(t, err)
	assert.Contains(t, args, "--no-skills")
	args, _, _, _, err = rt.coordinatorAgentSpec(withSkills(params(apigen.AgentVariantMainRestricted, false, nil)), dir)
	require.NoError(t, err)
	assert.Contains(t, args, "--no-skills")
	bad := params("", true, nil)
	bad.Skills = []string{"oryn,bot-*"}
	_, _, _, _, err = rt.coordinatorAgentSpec(bad, dir)
	assert.Equal(t, link.CodeInvalidParams, ctlCode(err), "逗号会拆出额外的项")

	for name, p := range map[string]apigen.LinkCtlAgentStartParams{
		"variant and web": params(apigen.AgentVariantResearchWeb, true, nil),
		"unknown variant": params("research_everything", false, nil),
	} {
		_, _, _, _, err := rt.coordinatorAgentSpec(p, dir)
		assert.Equal(t, link.CodeInvalidParams, ctlCode(err), "%s: %v", name, err)
		err = cp.call(t, "agent.start", p, nil)
		assert.Equal(t, link.CodeInvalidParams, ctlCode(err), "%s via ctl: %v", name, err)
	}
}

// L3：给了 EgressListener 时 New 不再自己监听，egress 就用这个（协调宿主在施加沙箱之前建好它）。
func TestCoordinatorUsesProvidedEgressListener(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	t.Cleanup(func() { _ = ln.Close() })
	rt, err := New(Config{
		Coordinator:    true,
		OrbID:          "orb-coord",
		Home:           t.TempDir(),
		AgentBin:       fakeompBin,
		EgressAddr:     "127.0.0.1:1", // 若仍自行监听这个地址，拿到的会是另一个监听
		EgressListener: ln,
		Connect:        func(context.Context) (*link.Session, error) { return nil, ErrNoRedial },
	})
	require.NoError(t, err)
	assert.Same(t, ln, rt.egressLn)
	assert.Equal(t, ln.Addr().String(), rt.EgressAddr())
}

// H3：link 断开后 Connect 返回 ErrNoRedial，Run 随即返回（不重连）。
func TestCoordinatorRunReturnsWhenLinkCloses(t *testing.T) {
	_, cp, done, dials := startCoordinator(t)
	cp.waitNotif(t, 0, "hello", nil)
	cp.killLink()
	select {
	case <-done:
	case <-time.After(20 * time.Second):
		t.Fatal("Run did not return after the link closed")
	}
	assert.Equal(t, int32(2), dials.Load(), "one dial plus one refused redial")
}

// 普通 orb：hello 带 "threads"、不带 "coordinator"；协调档的 agent.start 被拒。
func TestOrdinaryOrbRejectsCoordinatorProfile(t *testing.T) {
	cp := newFakeCP(t)
	startRuntime(t, cp, nil)
	_, raw := cp.waitNotif(t, 0, "hello", nil)
	var hello apigen.LinkCtlHelloParams
	require.NoError(t, json.Unmarshal(raw, &hello))
	assert.Contains(t, hello.Features, "threads")
	assert.NotContains(t, hello.Features, "coordinator")

	coord := apigen.AgentProfileCoordinator
	prompt := "a\nb"
	err := cp.call(t, "agent.start", apigen.LinkCtlAgentStartParams{
		ThreadID: "T-01932f6e-8d1a-7c3b-9f2e-0123456789ab", Profile: &coord, SystemPrompt: &prompt,
	}, nil)
	assert.Equal(t, link.CodeInvalidParams, ctlCode(err), "%v", err)
}

// v1 4.1 / M26：orbd.sock 的十个转发方法按 ctl 原样往返，控制面错误码原样映射。
func TestSockThreadMethodsForward(t *testing.T) {
	cp := newFakeCP(t)
	type call struct {
		method string
		params map[string]any
	}
	calls := make(chan call, 16)
	cp.extra = func(method string, params json.RawMessage) (any, bool, error) {
		if !strings.HasPrefix(method, "thread.") && !strings.HasPrefix(method, "schedule.") && !strings.HasPrefix(method, "follow.") &&
			!strings.HasPrefix(method, "todo.") && !strings.HasPrefix(method, "repo.") {
			return nil, false, nil
		}
		var m map[string]any
		_ = json.Unmarshal(params, &m)
		calls <- call{method, m}
		if m["target"] == "T-forbidden" {
			return nil, true, &link.CtlError{Code: "forbidden", Message: "not a relative"}
		}
		return map[string]any{"echo": method}, true, nil
	}
	rt := startRuntime(t, cp, nil)
	cp.waitNotif(t, 0, "hello", nil)
	sock := orbsock.Path(rt.home)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	waitSock(t, sock)

	for _, tc := range []struct{ sock, ctl string }{
		{orbsock.MethodThreadNew, "thread.create"},
		{orbsock.MethodThreadSend, "thread.send"},
		{orbsock.MethodThreadGet, "thread.get"},
		{orbsock.MethodScheduleGet, "schedule.get"},
		{orbsock.MethodScheduleSet, "schedule.put"},
		{orbsock.MethodScheduleDelete, "schedule.delete"},
		{orbsock.MethodScheduleEnable, "schedule.enable"},
		{orbsock.MethodFollowAdd, "follow.add"},
		{orbsock.MethodTodoList, "todo.list"},
		{orbsock.MethodTodoAdd, "todo.add"},
		{orbsock.MethodTodoEdit, "todo.edit"},
		{orbsock.MethodTodoRemove, "todo.remove"},
		{orbsock.MethodTodoDone, "todo.done"},
		{orbsock.MethodRepoList, "repo.list"},
		{orbsock.MethodRepoAdd, "repo.add"},
	} {
		raw, err := orbsock.Call(ctx, sock, tc.sock, map[string]any{"threadId": "T-a", "target": "T-b", "prompt": "p", "message": "m"}, nil)
		require.NoError(t, err, tc.sock)
		assert.JSONEq(t, `{"echo":"`+tc.ctl+`"}`, string(raw))
		c := <-calls
		assert.Equal(t, tc.ctl, c.method)
		assert.Equal(t, "T-a", c.params["threadId"])
	}
	_, err := orbsock.Call(ctx, sock, orbsock.MethodThreadSend, map[string]any{"threadId": "T-a", "target": "T-forbidden", "message": "m"}, nil)
	var se *orbsock.Error
	require.ErrorAs(t, err, &se)
	assert.Equal(t, "forbidden", se.Code)
	<-calls

	// follow.add 的参数按 LinkCtlFollowAddParams 原样转给控制面。
	kind := apigen.ResearchTopicInterest
	_, err = orbsock.Call(ctx, sock, orbsock.MethodFollowAdd, apigen.LinkCtlFollowAddParams{
		ThreadID: "T-a", Title: "上游修复", Question: "foo#123 是否已发布", Quote: "跟进这个上游修复", Kind: &kind,
	}, nil)
	require.NoError(t, err)
	c := <-calls
	assert.Equal(t, "follow.add", c.method)
	assert.Equal(t, map[string]any{"threadId": "T-a", "title": "上游修复", "question": "foo#123 是否已发布",
		"quote": "跟进这个上游修复", "kind": "interest"}, c.params)

	// M53：thread.new 的 linked 为 `[]`（不挂关联仓库）时须原样转给控制面，不能被 omitempty 吃成省略（缺省挂载）。
	for _, tc := range []struct {
		linked *[]string
		want   any
	}{{&[]string{}, []any{}}, {&[]string{"core"}, []any{"core"}}, {nil, nil}} {
		_, err = orbsock.Call(ctx, sock, orbsock.MethodThreadNew, apigen.LinkCtlThreadCreateParams{
			ThreadID: "T-a", Prompt: "p", Linked: tc.linked}, nil)
		require.NoError(t, err)
		c = <-calls
		got, ok := c.params["linked"]
		assert.Equal(t, tc.want != nil, ok)
		assert.Equal(t, tc.want, got)
	}
}

// v1 4.1：thread.wait 在第三次轮询 settled 后返回；到时回 timeout；调用方断开即停止轮询。
func TestSockThreadWait(t *testing.T) {
	cp := newFakeCP(t)
	var polls atomic.Int32
	settleAt := atomic.Int32{}
	settleAt.Store(3)
	polled := make(chan int32, 64)
	cp.extra = func(method string, _ json.RawMessage) (any, bool, error) {
		if method != "thread.get" {
			return nil, false, nil
		}
		n := polls.Add(1)
		select {
		case polled <- n:
		default:
		}
		settled := n >= settleAt.Load()
		state := apigen.ThreadState("working")
		if settled {
			state = "idle"
		}
		return apigen.LinkCtlThreadInfo{ID: "T-b", State: state, Settled: settled, Title: "t", URL: "u", LastAssistantText: new("done")}, true, nil
	}
	rt := startRuntime(t, cp, func(c *Config) { c.ThreadPollInterval = 10 * time.Millisecond })
	cp.waitNotif(t, 0, "hello", nil)
	sock := orbsock.Path(rt.home)
	waitSock(t, sock)
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	raw, err := orbsock.Call(ctx, sock, orbsock.MethodThreadWait, orbsock.ThreadWaitParams{ThreadID: "T-a", Target: "T-b"}, nil)
	require.NoError(t, err)
	var info apigen.LinkCtlThreadInfo
	require.NoError(t, json.Unmarshal(raw, &info))
	assert.True(t, info.Settled)
	assert.Equal(t, "done", *info.LastAssistantText)
	assert.Equal(t, int32(3), polls.Load())
	drain(polled)

	// 超时：永不静止，1 秒上限。
	settleAt.Store(1 << 30)
	_, err = orbsock.Call(ctx, sock, orbsock.MethodThreadWait, orbsock.ThreadWaitParams{ThreadID: "T-a", Target: "T-b", TimeoutSeconds: 1}, nil)
	var se *orbsock.Error
	require.ErrorAs(t, err, &se)
	assert.Equal(t, orbsock.CodeTimeout, se.Code)
	drain(polled)

	// 调用方断开：取消后不再有新的轮询（等到观察到一次轮询再断开，然后确认轮询停止）。
	cctx, ccancel := context.WithCancel(ctx)
	errc := make(chan error, 1)
	go func() {
		_, err := orbsock.Call(cctx, sock, orbsock.MethodThreadWait, orbsock.ThreadWaitParams{ThreadID: "T-a", Target: "T-b"}, nil)
		errc <- err
	}()
	<-polled
	ccancel()
	require.Error(t, <-errc)
	// 服务端在下一次计时器到点前发现 ctx 取消；给它几个轮询周期的余量后计数不再增长。
	stable := polls.Load()
	require.Eventually(t, func() bool {
		cur := polls.Load()
		if cur != stable {
			stable = cur
			return false
		}
		return true
	}, 5*time.Second, 100*time.Millisecond)
}

func drain(ch chan int32) {
	for {
		select {
		case <-ch:
		default:
			return
		}
	}
}

// waitSock 等到控制口有应答：socket 文件在 bind 时就有了，listen 之前去连会被拒绝。Windows 上它是命名管道，所以经 orbsock 去连；
// 问的是不存在的方法，得到服务端的错误就算就绪。
func waitSock(t *testing.T, path string) {
	t.Helper()
	require.Eventually(t, func() bool {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_, err := orbsock.Call(ctx, path, "test.ready", nil, nil)
		var se *orbsock.Error
		return errors.As(err, &se)
	}, 10*time.Second, 10*time.Millisecond, "orbd.sock not answering")
}
