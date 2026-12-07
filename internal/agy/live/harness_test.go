//go:build agylive

package live

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/Lynricsy/Oryn/internal/agy/acp"
	"github.com/Lynricsy/Oryn/internal/agy/conv"
	"github.com/Lynricsy/Oryn/internal/agy/host"
	"github.com/Lynricsy/Oryn/internal/agy/mcpbridge"
	"github.com/Lynricsy/Oryn/internal/config"
	"github.com/Lynricsy/Oryn/internal/egress"
)

// TestMain 让测试二进制兼任 `orynd agy-exec`：沙箱模式下 host 以 os.Executable() 起 agy-exec。
func TestMain(m *testing.M) {
	if len(os.Args) > 1 && os.Args[1] == host.ExecCommand {
		os.Exit(host.ExecMain(os.Args[2:], os.Stderr))
	}
	code := m.Run()
	if shared != nil {
		shared.close()
	}
	os.Exit(code)
}

// probeVersion 是 clientInfo.version。
const probeVersion = "probe-s0"

// liveEnv 是一次运行共用的环境：一个 Host（出口代理 + MCP 桥）与报告。
type liveEnv struct {
	dir       string
	fake      bool
	noSandbox bool
	codeFile  string
	rep       *report
	h         *host.Host
	bridge    *mcpbridge.Bridge
	dials     *dialLog
	mcpMux    *mcpMux
}

var (
	envOnce   sync.Once
	shared    *liveEnv
	sharedErr error
)

// live 返回共用环境；没设 ORYN_AGY_LIVE 时 Skip。
func live(t *testing.T) *liveEnv {
	t.Helper()
	if os.Getenv("ORYN_AGY_LIVE") != "1" {
		t.Skip("没设 ORYN_AGY_LIVE=1：真机探针不运行")
	}
	envOnce.Do(func() { shared, sharedErr = setupEnv() })
	if sharedErr != nil {
		t.Fatalf("准备探针环境：%v", sharedErr)
	}
	return shared
}

func setupEnv() (*liveEnv, error) {
	dir := os.Getenv("ORYN_AGY_DIR")
	if dir == "" || !filepath.IsAbs(dir) {
		return nil, errors.New("ORYN_AGY_DIR 必须是 antigravity 目录的绝对路径")
	}
	e := &liveEnv{dir: dir, fake: os.Getenv("ORYN_AGY_FAKE") == "1", noSandbox: os.Getenv("ORYN_AGY_NOSANDBOX") == "1",
		codeFile: os.Getenv("ORYN_AGY_CODE_FILE"), dials: &dialLog{counts: map[string]int{}}}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	rp := os.Getenv("ORYN_AGY_REPORT")
	if rp == "" {
		rp = filepath.Join(dir, "probe-report.md")
	}
	e.rep = &report{path: rp}
	agyPath := os.Getenv("ORYN_AGY_PATH")
	if e.fake {
		if agyPath == "" {
			return nil, errors.New("ORYN_AGY_FAKE=1 时 ORYN_AGY_PATH 必须指向现编译的 cmd/fakeagy")
		}
		wrapper, err := writeFakeWrapper(dir, agyPath)
		if err != nil {
			return nil, err
		}
		agyPath = wrapper
		if e.codeFile == "" {
			e.codeFile = filepath.Join(dir, "fake", "code")
		}
	}
	cfg := config.DefaultOrynd().Antigravity
	cfg.Dir, cfg.AgyPath = dir, agyPath
	h, err := newHost(cfg, e.fake || e.noSandbox, e.dials)
	if err != nil {
		return nil, err
	}
	e.h = h
	b, err := h.Binary()
	if err != nil {
		return nil, fmt.Errorf("agy：%w", err)
	}
	if b.Path == "" {
		ctx, cancel := context.WithTimeout(context.Background(), 20*time.Minute)
		defer cancel()
		fmt.Println("[live] <dir>/bin 下没有 agy，按 Google 的 manifest 安装……")
		v, err := h.Install(ctx, nil)
		if err != nil {
			return nil, fmt.Errorf("安装 agy：%w", err)
		}
		fmt.Println("[live] 已安装 agy", v)
		if b, err = h.Binary(); err != nil {
			return nil, err
		}
	}
	e.bridge = mcpbridge.New()
	e.mcpMux = &mcpMux{bridge: e.bridge}
	h.Proxy().SetMCP(e.mcpMux)
	sb := h.Check()
	sbJSON, _ := json.Marshal(sb)
	mode := "真 agy"
	if e.fake {
		mode = "替身（ORYN_AGY_FAKE=1）"
	}
	e.rep.write(fmt.Sprintf("\n## 运行 %s\n\n- 模式：%s；沙箱：%v；平台：%s/%s；uid %d\n- agy：%s（版本 %s，验证区间内 %v，托管 %v）\n- 本机隔离能力：`%s`\n",
		time.Now().Format(time.RFC3339), mode, !(e.fake || e.noSandbox), runtime.GOOS, runtime.GOARCH, os.Geteuid(),
		b.Path, b.Version, b.Verified, b.Managed, sbJSON))
	return e, nil
}

// newHost 建一个 Host；dials 记下出口代理放行后真正拨出的主机。
func newHost(cfg config.Antigravity, skipSandbox bool, dials *dialLog) (*host.Host, error) {
	log := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelWarn}))
	return host.New(cfg, host.Options{SkipSandbox: skipSandbox, Dial: dials.dial, Log: log})
}

func (e *liveEnv) close() {
	if e.bridge != nil {
		e.bridge.Close()
	}
	if e.h != nil {
		_ = e.h.Close()
	}
}

// geminiDir 是 agy 的 --gemini-dir。
func (e *liveEnv) geminiDir() string { return e.h.GeminiDir() }

// ---- 出口拨号记录 ----

// dialLog 记下出口代理放行的 CONNECT 目标（放行之后才会调 Dial）。
type dialLog struct {
	mu     sync.Mutex
	counts map[string]int
	errs   map[string]string
}

func (d *dialLog) dial(ctx context.Context, network, addr string) (net.Conn, error) {
	c, err := egress.DialPublic(ctx, network, addr)
	d.mu.Lock()
	d.counts[addr]++
	if err != nil {
		if d.errs == nil {
			d.errs = map[string]string{}
		}
		d.errs[addr] = err.Error()
	}
	d.mu.Unlock()
	return c, err
}

func (d *dialLog) snapshot() map[string]int {
	d.mu.Lock()
	defer d.mu.Unlock()
	out := make(map[string]int, len(d.counts))
	for k, v := range d.counts {
		out[k] = v
	}
	return out
}

// ---- /mcp/ 分派：MCP 桥之外另挂一个 P4 用的「迟发响应头」端点 ----

// mcpMux 把 slowPath 交给 slow（P4 验 60 s 响应头期限），其余交给 MCP 桥。
type mcpMux struct {
	bridge *mcpbridge.Bridge
	mu     sync.Mutex
	slow   http.Handler
}

// slowPath 是 P4 迟发响应头端点的路径。
const slowPath = "/mcp/probe-slow"

func (m *mcpMux) setSlow(h http.Handler) {
	m.mu.Lock()
	m.slow = h
	m.mu.Unlock()
}

func (m *mcpMux) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if r.URL.Path == slowPath {
		m.mu.Lock()
		h := m.slow
		m.mu.Unlock()
		if h == nil {
			http.NotFound(w, r)
			return
		}
		h.ServeHTTP(w, r)
		return
	}
	m.bridge.ServeHTTP(w, r)
}

// ---- 报告 ----

// report 是追加写的 Markdown 报告。
type report struct {
	mu   sync.Mutex
	path string
}

func (r *report) write(s string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	f, err := os.OpenFile(r.path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		fmt.Fprintln(os.Stderr, "[live] 写报告：", err)
		return
	}
	defer f.Close()
	_, _ = io.WriteString(f, redact(s))
}

// 脱敏：报告与日志里不得出现令牌、授权码、Cookie。
var redactions = []struct {
	re  *regexp.Regexp
	rep string
}{
	{regexp.MustCompile(`ya29\.[0-9A-Za-z._-]+`), "ya29.***"},
	{regexp.MustCompile(`1//[0-9A-Za-z_-]{10,}`), "1//***"},
	{regexp.MustCompile(`\b4/[0-9A-Za-z_-]{20,}`), "4/***"},
	{regexp.MustCompile(`(?i)("(?:access_token|refresh_token|id_token|token|code|authorization|cookie|client_secret|secret)"\s*:\s*")[^"]*"`), `${1}***"`},
	{regexp.MustCompile(`(?i)(bearer\s+)[A-Za-z0-9._~+/-]+=*`), "${1}***"},
	{regexp.MustCompile(`(?i)([?&](?:code|state|code_challenge|client_secret|token|access_token)=)[^&\s"']+`), "${1}***"},
	{regexp.MustCompile(`(?i)((?:set-)?cookie:\s*)[^\n]*`), "${1}***"},
}

var (
	secretMu sync.Mutex
	secrets  []string
)

// addSecret 登记一个要从报告里抹掉的原文（授权码、租户口令）。
func addSecret(s string) {
	if len(s) < 4 {
		return
	}
	secretMu.Lock()
	secrets = append(secrets, s)
	secretMu.Unlock()
}

func redact(s string) string {
	secretMu.Lock()
	for _, x := range secrets {
		s = strings.ReplaceAll(s, x, "***")
	}
	secretMu.Unlock()
	for _, r := range redactions {
		s = r.re.ReplaceAllString(s, r.rep)
	}
	return s
}

// ---- 探针记录 ----

// probe 收集一个探针的事实，结束时写进报告。
type probe struct {
	t      *testing.T
	env    *liveEnv
	id     string
	title  string
	start  time.Time
	mu     sync.Mutex
	lines  []string
	failed int
	soft   int
}

// newProbe 开一个探针；ctx 带它自己的期限。报告在测试结束（含失败、Fatal）时写出。
func newProbe(t *testing.T, id, title string, limit time.Duration) (*probe, context.Context) {
	t.Helper()
	e := live(t)
	p := &probe{t: t, env: e, id: id, title: title, start: time.Now()}
	t.Cleanup(p.flush)
	ctx, cancel := context.WithTimeout(context.Background(), limit)
	t.Cleanup(cancel)
	return p, ctx
}

func (p *probe) add(line string) {
	p.mu.Lock()
	p.lines = append(p.lines, line)
	p.mu.Unlock()
	p.t.Log(redact(line))
}

// Factf 记一条观察到的事实。
func (p *probe) Factf(format string, args ...any) { p.add("- " + fmt.Sprintf(format, args...)) }

// Recommend 记一条对默认值的建议。
func (p *probe) Recommend(format string, args ...any) {
	if p.env.fake {
		p.add("- 建议（替身模式，只核对流程，不作数）：" + fmt.Sprintf(format, args...))
		return
	}
	p.add("- **建议**：" + fmt.Sprintf(format, args...))
}

// Expect 记一条流程断言：不成立时探针失败（替身模式同样判定）。
func (p *probe) Expect(ok bool, format string, args ...any) bool {
	what := fmt.Sprintf(format, args...)
	if ok {
		p.add("- ✅ " + what)
		return true
	}
	p.add("- ❌ " + what)
	p.mu.Lock()
	p.failed++
	p.mu.Unlock()
	p.t.Errorf("%s 不成立：%s", p.id, redact(what))
	return false
}

// Observe 记一条关于 agy 或模型行为的断言：真 agy 下不成立时探针失败；替身模式只记录、不判定。
func (p *probe) Observe(ok bool, format string, args ...any) bool {
	what := fmt.Sprintf(format, args...)
	switch {
	case p.env.fake:
		mark := "成立"
		if !ok {
			mark = "不成立"
		}
		p.add(fmt.Sprintf("- ⚪ 替身不判定（%s）：%s", mark, what))
	case ok:
		p.add("- ✅ " + what)
	default:
		p.add("- ❌ " + what)
		p.mu.Lock()
		p.soft++
		p.mu.Unlock()
		p.t.Errorf("%s 不成立：%s", p.id, redact(what))
	}
	return ok
}

// Fatalf 记一条致命错误并结束探针。
func (p *probe) Fatalf(format string, args ...any) {
	p.t.Helper()
	what := fmt.Sprintf(format, args...)
	p.add("- ❌ 中止：" + what)
	p.mu.Lock()
	p.failed++
	p.mu.Unlock()
	p.t.Fatalf("%s 中止：%s", p.id, redact(what))
}

// Raw 记一段原始输出（脱敏，过长时保留头尾）。
func (p *probe) Raw(label, text string) {
	text = clipMiddle(strings.TrimRight(text, "\n"), 3<<10, 1<<10)
	fence := "```"
	for strings.Contains(text, fence) {
		fence += "`"
	}
	p.mu.Lock()
	p.lines = append(p.lines, fmt.Sprintf("- %s：\n\n%s\n%s\n%s\n", label, fence, text, fence))
	p.mu.Unlock()
	p.t.Logf("%s：%s", label, redact(clipMiddle(text, 600, 200)))
}

// RawJSON 记一个值的 JSON。
func (p *probe) RawJSON(label string, v any) {
	b, err := json.MarshalIndent(v, "", "  ")
	if err != nil {
		p.Factf("%s：无法序列化（%v）", label, err)
		return
	}
	p.Raw(label, string(b))
}

func (p *probe) flush() {
	p.mu.Lock()
	defer p.mu.Unlock()
	verdict := "通过"
	switch {
	case p.t.Skipped():
		verdict = "跳过"
	case p.failed > 0 || p.soft > 0 || p.t.Failed():
		verdict = "不通过"
	}
	var b strings.Builder
	fmt.Fprintf(&b, "\n### %s %s（%s，用时 %s）\n\n", p.id, p.title, verdict, time.Since(p.start).Round(time.Millisecond))
	for _, l := range p.lines {
		b.WriteString(l)
		b.WriteByte('\n')
	}
	p.env.rep.write(b.String())
}

// clipMiddle 保留头 head 字节与尾 tail 字节（不切断 UTF-8 码点）。
func clipMiddle(s string, head, tail int) string {
	if len(s) <= head+tail+64 {
		return s
	}
	h := head
	for h > 0 && s[h]&0xC0 == 0x80 {
		h--
	}
	t := len(s) - tail
	for t < len(s) && s[t]&0xC0 == 0x80 {
		t++
	}
	return fmt.Sprintf("%s\n…（中间省略 %d 字节）…\n%s", s[:h], t-h, s[t:])
}

// clip 截到 n 字节（不切断码点）。
func clip(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && s[n]&0xC0 == 0x80 {
		n--
	}
	return s[:n] + "…"
}

// ---- ACP 客户端 ----

// client 是一个探针自己的 agy 父进程与它上面的 ACP 连接。
type client struct {
	p   *probe
	h   *host.Host
	sup *host.Supervisor

	mu      sync.Mutex
	conn    *acp.Conn
	proc    *host.Proc
	init    acp.InitializeResponse
	notes   []acp.SessionNotification
	perms   []acp.RequestPermissionRequest
	changed chan struct{}
}

// startClient 起本探针的 agy 父进程并握手（如实的 clientInfo）。
func startClient(ctx context.Context, p *probe, h *host.Host) (*client, error) {
	c := &client{p: p, h: h, changed: make(chan struct{})}
	c.sup = h.Supervisor(func(ctx context.Context, proc *host.Proc) error {
		conn := acp.NewConn(proc.Stdout, proc.Stdin, c)
		init, err := conn.Initialize(ctx, acp.InitializeRequest{
			ClientCapabilities: acp.ClientCapabilities{},
			ClientInfo:         &acp.Implementation{Name: "oryn", Title: "Oryn", Version: probeVersion},
		})
		if err != nil {
			_ = conn.Close()
			return err
		}
		c.mu.Lock()
		c.conn, c.proc, c.init = conn, proc, init
		c.mu.Unlock()
		return nil
	})
	p.t.Cleanup(func() {
		c.sup.Close()
		if c.conn != nil {
			_ = c.conn.Close()
		}
	})
	if err := c.ensure(ctx); err != nil {
		return nil, err
	}
	return c, nil
}

// ensure 确保父进程活着（死了就由监督器按退避重启并重新握手）。
func (c *client) ensure(ctx context.Context) error {
	_, err := c.sup.Get(ctx)
	return err
}

func (c *client) current() (*acp.Conn, *host.Proc) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.conn, c.proc
}

// Update 实现 acp.Handler。
func (c *client) Update(n acp.SessionNotification) {
	c.mu.Lock()
	c.notes = append(c.notes, n)
	close(c.changed)
	c.changed = make(chan struct{})
	c.mu.Unlock()
}

// RequestPermission 实现 acp.Handler：只放行本探针公布的工具（名字或标题里带 probe_，或以 mcp_ 开头），其余一律拒绝。
func (c *client) RequestPermission(_ context.Context, req acp.RequestPermissionRequest) acp.RequestPermissionResponse {
	c.mu.Lock()
	c.perms = append(c.perms, req)
	c.mu.Unlock()
	if isProbeTool(req.ToolCall.Name) || isProbeTool(req.ToolCall.Title) {
		return acp.AllowOnce(req)
	}
	return acp.Reject(req)
}

func isProbeTool(s string) bool {
	return strings.Contains(s, "probe_") || strings.HasPrefix(s, "mcp_")
}

// mark 是当前已收到的通知条数（之后用 since 取新的）。
func (c *client) mark() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.notes)
}

// since 返回 mark 之后该会话的通知。
func (c *client) since(mark int, sid string) []acp.SessionNotification {
	c.mu.Lock()
	defer c.mu.Unlock()
	var out []acp.SessionNotification
	for _, n := range c.notes[min(mark, len(c.notes)):] {
		if n.SessionID == sid {
			out = append(out, n)
		}
	}
	return out
}

// waitUpdate 等 mark 之后该会话的第一条通知，至多 d；返回是否等到。
func (c *client) waitUpdate(ctx context.Context, mark int, sid string, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	for {
		c.mu.Lock()
		ch := c.changed
		c.mu.Unlock()
		if len(c.since(mark, sid)) > 0 {
			return true
		}
		select {
		case <-ch:
		case <-t.C:
			return false
		case <-ctx.Done():
			return false
		}
	}
}

func (c *client) permsSince(n int) []acp.RequestPermissionRequest {
	c.mu.Lock()
	defer c.mu.Unlock()
	return slices.Clone(c.perms[min(n, len(c.perms)):])
}

func (c *client) permCount() int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return len(c.perms)
}

// defaultMeta 是网关建会话用的 _meta：关掉全部原生工具（计划默认 4）。
func defaultMeta() acp.Meta {
	return acp.Meta{"antigravity": map[string]any{"disabledTools": []string{"*"}}}
}

// session 是一个 ACP 会话与它的 MCP 租户。
type session struct {
	c      *client
	id     string
	cwd    string
	key    string
	tenant *mcpbridge.Tenant
	box    *toolbox
	resp   acp.NewSessionResponse
}

var keySeq struct {
	sync.Mutex
	n int
}

func nextKey(id string) string {
	keySeq.Lock()
	defer keySeq.Unlock()
	keySeq.n++
	return fmt.Sprintf("probe-%s-%d-%d", strings.ToLower(id), os.Getpid(), keySeq.n)
}

// mcpServers 组出本会话的 MCP 服务器（服务器名 oryn，经出口代理的 /mcp/ 进 MCP 桥），外加 extra。
func (c *client) mcpServers(t *mcpbridge.Tenant, extra ...acp.McpServer) []acp.McpServer {
	url := "http://" + c.h.Proxy().Addr() + t.Path()
	addSecret(t.Secret)
	return append([]acp.McpServer{acp.HTTPServer(conv.MCPServerName, url, acp.HTTPHeader{Name: "Authorization", Value: t.Authorization()})}, extra...)
}

// newSession 建会话；meta 为 nil 时用 defaultMeta。
func (c *client) newSession(ctx context.Context, box *toolbox, meta acp.Meta, extra ...acp.McpServer) (*session, error) {
	if meta == nil {
		meta = defaultMeta()
	}
	if box == nil {
		box = newToolbox()
	}
	e := c.p.env
	key := nextKey(c.p.id)
	cwd, err := c.h.WorkDir(key)
	if err != nil {
		return nil, err
	}
	c.p.t.Cleanup(func() { _ = c.h.RemoveWorkDir(key) })
	conn, _ := c.current()
	tenant := e.bridge.Open(box)
	resp, err := conn.NewSession(ctx, acp.NewSessionRequest{Cwd: cwd, McpServers: c.mcpServers(tenant, extra...), Meta: meta})
	if err != nil {
		tenant.Close()
		return nil, err
	}
	tenant.Bind(resp.SessionID)
	s := &session{c: c, id: resp.SessionID, cwd: cwd, key: key, tenant: tenant, box: box, resp: resp}
	c.p.t.Cleanup(func() {
		s.tenant.Close()
		if conn, _ := c.current(); conn != nil {
			cctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			_ = conn.CloseSession(cctx, s.id)
			cancel()
		}
	})
	return s, nil
}

// resume 在当前父进程上 session/resume 这个会话（换一个新的 MCP 租户）。
func (s *session) resume(ctx context.Context) (acp.ResumeSessionResponse, error) {
	c := s.c
	conn, _ := c.current()
	s.tenant.Close()
	s.tenant = c.p.env.bridge.Open(s.box)
	resp, err := conn.ResumeSession(ctx, acp.ResumeSessionRequest{SessionID: s.id, Cwd: s.cwd, McpServers: c.mcpServers(s.tenant), Meta: defaultMeta()})
	if err == nil {
		s.tenant.Bind(s.id)
	}
	return resp, err
}

// turn 是一次 session/prompt 的结果。
type turn struct {
	resp    acp.PromptResponse
	err     error
	text    string
	thought string
	updates []acp.SessionNotification
	elapsed time.Duration
}

// prompt 发一轮并等回合结束；ctx 到期时发 session/cancel。
func (s *session) prompt(ctx context.Context, blocks ...acp.ContentBlock) turn {
	c := s.c
	conn, _ := c.current()
	mark := c.mark()
	start := time.Now()
	resp, err := conn.Prompt(ctx, acp.PromptRequest{SessionID: s.id, Prompt: blocks})
	if ctx.Err() != nil {
		_ = conn.Cancel(s.id)
	}
	return c.collect(mark, s.id, resp, err, time.Since(start))
}

func (c *client) collect(mark int, sid string, resp acp.PromptResponse, err error, d time.Duration) turn {
	tr := turn{resp: resp, err: err, elapsed: d, updates: c.since(mark, sid)}
	var text, thought strings.Builder
	for _, n := range tr.updates {
		if n.Update.Content == nil {
			continue
		}
		switch n.Update.Kind {
		case acp.UpdateAgentMessageChunk:
			text.WriteString(n.Update.Content.Text)
		case acp.UpdateAgentThoughtChunk:
			thought.WriteString(n.Update.Content.Text)
		}
	}
	tr.text, tr.thought = text.String(), thought.String()
	return tr
}

// promptText 发一段纯文本。
func (s *session) promptText(ctx context.Context, text string) turn {
	return s.prompt(ctx, acp.TextBlock(text))
}

// summary 是一个回合的一行摘要。
func (tr turn) summary() string {
	if tr.err != nil {
		return fmt.Sprintf("出错（%s）：%v", tr.elapsed.Round(time.Millisecond), tr.err)
	}
	u := "无"
	if tr.resp.Usage != nil {
		b, _ := json.Marshal(tr.resp.Usage)
		u = string(b)
	}
	return fmt.Sprintf("stopReason=%s，用时 %s，正文 %d 字节，思考 %d 字节，usage=%s", tr.resp.StopReason,
		tr.elapsed.Round(time.Millisecond), len(tr.text), len(tr.thought), u)
}

// failure 把回合的结果归到计划第 4 节的错误类别（ACP 错误或回合末的 ⚠ 通知）；正常时为 nil。
func (tr turn) failure() *conv.Classified {
	var rpc *acp.RPCError
	if errors.As(tr.err, &rpc) {
		c := conv.ClassifyACPError(rpc.Code, rpc.Message)
		return &c
	}
	if tr.err != nil {
		c := conv.ClassifyError(tr.err.Error())
		return &c
	}
	var f conv.NoticeFilter
	f.Push(tr.text)
	if _, c := f.End(); c != nil {
		return c
	}
	return nil
}

// toolCalls 返回回合里出现过的工具调用（tool_call 与 tool_call_update，按 toolCallId 去重，保留首次的标题与类别）。
func (tr turn) toolCalls() []acp.SessionUpdate {
	seen := map[string]bool{}
	var out []acp.SessionUpdate
	for _, n := range tr.updates {
		u := n.Update
		if u.Kind != acp.UpdateToolCall && u.Kind != acp.UpdateToolCallUpdate {
			continue
		}
		if seen[u.ToolCallID] {
			continue
		}
		seen[u.ToolCallID] = true
		out = append(out, u)
	}
	return out
}

// acpBlocks 把 conv 的中性块转成 ACP 内容块。
func acpBlocks(blocks []conv.Block) []acp.ContentBlock {
	out := make([]acp.ContentBlock, 0, len(blocks))
	for _, b := range blocks {
		if b.Type == conv.BlockImage {
			out = append(out, acp.ImageBlock(b.MimeType, b.Data))
			continue
		}
		out = append(out, acp.TextBlock(b.Text))
	}
	return out
}

// ---- MCP 工具箱 ----

// toolbox 是探针的 MCP CallHandler：按名字分派，记下每次调用。
type toolbox struct {
	mu    sync.Mutex
	tools []mcpbridge.Tool
	fns   map[string]toolFunc
	calls []callRec
	lists int
}

type toolFunc func(ctx context.Context, args map[string]any) (mcpbridge.Result, error)

// callRec 是一次 tools/call。
type callRec struct {
	Name     string
	Args     string
	Start    time.Time
	End      time.Time
	Canceled bool
}

func newToolbox() *toolbox { return &toolbox{fns: map[string]toolFunc{}} }

// add 公布一个工具；alwaysLoad 为真时带 _meta {"antigravity/alwaysLoad": true}。
func (b *toolbox) add(name, desc, schema string, alwaysLoad bool, fn toolFunc) *toolbox {
	t := mcpbridge.Tool{Name: name, Description: desc, InputSchema: json.RawMessage(schema)}
	if alwaysLoad {
		t.Meta = map[string]any{"antigravity/alwaysLoad": true}
	}
	b.tools = append(b.tools, t)
	b.fns[name] = fn
	return b
}

func (b *toolbox) Tools() []mcpbridge.Tool {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.lists++
	return slices.Clone(b.tools)
}

func (b *toolbox) Call(ctx context.Context, c mcpbridge.Call) (mcpbridge.Result, error) {
	b.mu.Lock()
	i := len(b.calls)
	b.calls = append(b.calls, callRec{Name: c.Name, Args: string(c.Arguments), Start: time.Now()})
	fn := b.fns[c.Name]
	b.mu.Unlock()
	var args map[string]any
	_ = json.Unmarshal(c.Arguments, &args)
	var res mcpbridge.Result
	var err error
	if fn == nil {
		res = textResult("unknown tool "+c.Name, true)
	} else {
		res, err = fn(ctx, args)
	}
	b.mu.Lock()
	b.calls[i].End = time.Now()
	b.calls[i].Canceled = ctx.Err() != nil
	b.mu.Unlock()
	return res, err
}

func (b *toolbox) snapshot() []callRec {
	b.mu.Lock()
	defer b.mu.Unlock()
	return slices.Clone(b.calls)
}

func (b *toolbox) listCount() int {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.lists
}

// waitCall 等第 n 次调用（从 1 数）到达，至多 d。
func (b *toolbox) waitCall(ctx context.Context, n int, d time.Duration) bool {
	deadline := time.Now().Add(d)
	for time.Now().Before(deadline) && ctx.Err() == nil {
		if len(b.snapshot()) >= n {
			return true
		}
		time.Sleep(50 * time.Millisecond)
	}
	return len(b.snapshot()) >= n
}

func textResult(s string, isErr bool) mcpbridge.Result {
	return mcpbridge.Result{Content: []mcpbridge.Content{{Type: "text", Text: s}}, IsError: isErr}
}

// sleepCtx 睡 d 或到 ctx 取消；返回是否睡满。
func sleepCtx(ctx context.Context, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-t.C:
		return true
	case <-ctx.Done():
		return false
	}
}

// ---- 杂项 ----

// fileFact 是一个文件的形式（不读内容）。
type fileFact struct {
	Path  string    `json:"path"`
	Size  int64     `json:"size"`
	Mode  string    `json:"mode"`
	MTime time.Time `json:"mtime"`
}

// credentialLike 匹配看起来存凭据的文件名。
var credentialLike = regexp.MustCompile(`(?i)token|oauth|cred|auth|account|keyring|secret|\.key$`)

// listFiles 列出 root 下文件名匹配 re 的文件（相对路径、大小、权限、修改时间）。
func listFiles(root string, re *regexp.Regexp) []fileFact {
	out := []fileFact{}
	_ = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return nil
		}
		rel, _ := filepath.Rel(root, p)
		if re != nil && !re.MatchString(rel) {
			return nil
		}
		if info, err := d.Info(); err == nil {
			out = append(out, fileFact{Path: rel, Size: info.Size(), Mode: info.Mode().String(), MTime: info.ModTime().Truncate(time.Second)})
		}
		return nil
	})
	return out
}

// randCode 是一段 8 个十六进制字符的标记（时间 + 序号，足够区分本次运行里的各处标记）。
func randCode() string {
	keySeq.Lock()
	keySeq.n++
	n := keySeq.n
	keySeq.Unlock()
	return fmt.Sprintf("%08x", uint32(time.Now().UnixNano())^uint32(n*2654435761))
}
