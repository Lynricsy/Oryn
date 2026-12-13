package relayroute

import (
	"bufio"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/Lynricsy/Oryn/internal/agentcfg"
	"github.com/Lynricsy/Oryn/internal/egress"
	"github.com/Lynricsy/Oryn/internal/memory"
)

// 记忆中转的 Core 网关：钉住的 Core（`omp auth-gateway stdio`）作常驻子进程，按 JSON 行收发 OpenAI chat / Responses /
// Anthropic messages 请求，经 pi-ai 发给真实上游。请求体里的思考档位（`reasoning_effort` 等）由 Core 按模型换成上游自己的
// 思考参数，与 orb 里的会话走同一套逻辑。子进程跑在临时 HOME 里，models.yml / config.yml 按控制面 omp-home 渲染，模型
// baseUrl 指向本机回环上的 egress 代理（密钥注入、AI 数据同意、响应脱敏沿用 egress 的规则，子进程拿不到密钥明文）。
// 渲染结果变了（换模型配置、轮换密钥）就换一个新进程；空闲一段时间后退出，下一个请求再起。

const (
	// gatewayIdle 是没有请求时子进程保留的时间。
	gatewayIdle = 10 * time.Minute
	// gatewayReadyTimeout 是等子进程报 ready 的时限（启动时 Core 会刷新模型注册表，可能经代理访问上游）。
	gatewayReadyTimeout = 90 * time.Second
	// gatewayExitGrace 是关闭 stdin 后等子进程答完在途请求并退出的时间，超时杀掉进程组。
	gatewayExitGrace = 5 * time.Minute
	// gatewayStderrMax 是留作错误说明的 stderr 末尾字节数。
	gatewayStderrMax = 4 << 10
	// keyRenderAddr 是计算配置键时渲染用的固定代理地址（真实监听端口每次不同，不能进键）。
	keyRenderAddr = "127.0.0.1:0"
)

// Gateway 是记忆中转用的 Core 网关，并发安全。零值不可用，用 Router.Gateway 构造。
type Gateway struct {
	r       *Router
	ompPath string
	// idle、readyTimeout 为 0 时取缺省值（测试可缩短）。
	idle, readyTimeout time.Duration

	mu     sync.Mutex
	proc   *gwProc
	closed bool
}

// Gateway 返回经 ompPath（钉住的 Core）转发的网关；ompPath 为空时返回 nil（记忆中转随之 503）。
func (r *Router) Gateway(ompPath string) *Gateway {
	if ompPath == "" {
		return nil
	}
	return &Gateway{r: r, ompPath: ompPath, idle: gatewayIdle, readyTimeout: gatewayReadyTimeout}
}

// Do 实现 memory.Config.Gateway：把一个对话请求交给 Core 网关并等它答完。path 是网关路由，body 里的 model 是
// `provider/id`。配置变了先换进程；子进程起不来或中途退出时返回错误。
func (g *Gateway) Do(ctx context.Context, path string, body []byte) (memory.GatewayReply, error) {
	key, files, err := g.config()
	if err != nil {
		return memory.GatewayReply{}, err
	}
	p, err := g.acquire(key, files)
	if err != nil {
		return memory.GatewayReply{}, err
	}
	defer g.release(p)
	return p.call(ctx, path, body)
}

// Close 结束子进程（orynd 退出时）；之后的 Do 一律失败。
func (g *Gateway) Close() {
	g.mu.Lock()
	p := g.proc
	g.proc, g.closed = nil, true
	g.mu.Unlock()
	if p != nil {
		p.kill()
	}
}

// config 读控制面的 models.yml 与 config.yml（不存在的跳过），以固定地址渲染并算出配置键：渲染后的两份文件与出站路由。
func (g *Gateway) config() (string, map[string][]byte, error) {
	files := map[string][]byte{}
	for _, p := range []string{agentcfg.ModelsFile, agentcfg.ConfigFile} {
		b, _, err := g.r.home.Get(p)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return "", nil, err
		}
		files[p] = b
	}
	rendered, err := g.r.render(files, keyRenderAddr)
	if err != nil {
		return "", nil, err
	}
	routes, err := json.Marshal(rendered.Routes)
	if err != nil {
		return "", nil, err
	}
	h := sha256.New()
	for _, part := range [][]byte{rendered.Files[agentcfg.ModelsFile], rendered.Files[agentcfg.ConfigFile], routes} {
		_ = binary.Write(h, binary.BigEndian, uint64(len(part)))
		h.Write(part)
	}
	return hex.EncodeToString(h.Sum(nil)), files, nil
}

// render 按控制面的规则渲染（与下发到 orb 的相同）；不做环境变量降级：没有 baseUrl 的 provider 不经代理，子进程里不可用。
func (r *Router) render(files map[string][]byte, addr string) (agentcfg.Rendered, error) {
	var builtins []agentcfg.BuiltinProvider
	if r.builtins != nil {
		builtins = r.builtins()
	}
	return agentcfg.RenderWith(files, r.vault, agentcfg.RenderOptions{EgressAddr: addr, NoEnvFallback: true, Builtins: builtins})
}

// acquire 返回配置键为 key 的活子进程（没有就起一个，旧的退役），并记一个在途请求。
func (g *Gateway) acquire(key string, files map[string][]byte) (*gwProc, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.closed {
		return nil, errors.New("Core 网关已关闭")
	}
	if p := g.proc; p != nil && (p.key != key || p.exited()) {
		g.proc = nil
		go p.retire()
	}
	if g.proc == nil {
		p, err := g.start(key, files)
		if err != nil {
			return nil, err
		}
		g.proc = p
	}
	p := g.proc
	p.inflight++
	p.idle.Stop()
	return p, nil
}

// release 结束一个在途请求；没有在途请求时开始计空闲。
func (g *Gateway) release(p *gwProc) {
	g.mu.Lock()
	defer g.mu.Unlock()
	p.inflight--
	if p.inflight == 0 {
		p.idle.Reset(g.idle)
	}
}

// expire 是空闲计时到点：仍是当前进程且没有在途请求时退役。
func (g *Gateway) expire(p *gwProc) {
	g.mu.Lock()
	if g.proc != p || p.inflight > 0 {
		g.mu.Unlock()
		return
	}
	g.proc = nil
	g.mu.Unlock()
	p.retire()
}

// gwReply 是子进程的一行应答。
type gwReply struct {
	ID       *int64          `json:"id"`
	Ready    bool            `json:"ready"`
	Status   int             `json:"status"`
	Body     json.RawMessage `json:"body"`
	Encoding string          `json:"encoding"`
}

// gwProc 是一个 Core 网关子进程及其回环 egress 代理。
type gwProc struct {
	key   string
	cmd   *exec.Cmd
	tmp   string
	srv   *http.Server
	idle  *time.Timer
	stdin io.WriteCloser
	// inflight 由 Gateway.mu 保护。
	inflight int

	wmu sync.Mutex // 串行写 stdin

	mu      sync.Mutex
	nextID  int64
	pending map[int64]chan gwReply
	// done 在读循环结束（子进程关闭输出）后关闭；err 是结束的原因。
	done   chan struct{}
	err    error
	stderr *tailBuffer
	once   sync.Once
}

// start 渲染配置到临时 HOME（0700），起回环 egress 代理与子进程，等它报 ready。
func (g *Gateway) start(key string, files map[string][]byte) (p *gwProc, err error) {
	tmp, err := os.MkdirTemp("", "oryn-memgw-")
	if err != nil {
		return nil, err
	}
	agentDir := filepath.Join(tmp, ".omp", "agent")
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		_ = os.RemoveAll(tmp)
		return nil, fmt.Errorf("监听 egress 代理: %w", err)
	}
	p = &gwProc{key: key, tmp: tmp, pending: map[int64]chan gwReply{}, done: make(chan struct{}), stderr: &tailBuffer{max: gatewayStderrMax}}
	defer func() {
		if err != nil {
			p.kill()
		}
	}()
	rendered, err := g.r.render(files, ln.Addr().String())
	if err != nil {
		_ = ln.Close()
		return p, err
	}
	p.srv = &http.Server{
		Handler:           egress.NewHandler(egressID, policy{vault: g.r.vault, routes: rendered.Routes, consent: g.r.consent, agy: g.r.agy}),
		ReadHeaderTimeout: 10 * time.Second,
	}
	go func() {
		if err := p.srv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			slog.Warn("记忆中转：Core 网关的 egress 代理退出", "err", err)
		}
	}()
	if err := os.MkdirAll(agentDir, 0o700); err != nil {
		return p, err
	}
	for name, b := range rendered.Files {
		if err := os.WriteFile(filepath.Join(agentDir, filepath.FromSlash(name)), b, 0o600); err != nil {
			return p, err
		}
	}
	cmd := exec.Command(g.ompPath, "auth-gateway", "stdio")
	cmd.Dir = tmp
	cmd.Env = []string{"HOME=" + tmp, "PI_CODING_AGENT_DIR=" + agentDir, "PATH=/usr/bin:/bin"}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Stderr = p.stderr
	p.cmd = cmd
	if p.stdin, err = cmd.StdinPipe(); err != nil {
		return p, err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return p, err
	}
	if err := cmd.Start(); err != nil {
		p.cmd = nil
		return p, fmt.Errorf("启动 Core 网关: %w", err)
	}
	ready := make(chan struct{})
	go p.read(stdout, ready)
	select {
	case <-ready:
	case <-p.done:
		return p, fmt.Errorf("Core 网关启动失败: %w%s", p.err, p.stderr.detail())
	case <-time.After(g.readyTimeout):
		return p, fmt.Errorf("Core 网关 %s 内没有就绪%s", g.readyTimeout, p.stderr.detail())
	}
	p.idle = time.AfterFunc(g.idle, func() { g.expire(p) })
	p.idle.Stop()
	return p, nil
}

// read 是读循环：第一行 ready 关闭 ready，其余按 id 交给等待者。输出结束时让所有等待者失败。
func (p *gwProc) read(stdout io.Reader, ready chan struct{}) {
	br := bufio.NewReaderSize(stdout, 64<<10)
	var err error
	for {
		var line []byte
		line, err = br.ReadBytes('\n')
		if len(bytes.TrimSpace(line)) > 0 {
			var r gwReply
			if jerr := json.Unmarshal(line, &r); jerr != nil {
				slog.Warn("记忆中转：Core 网关输出了无法解析的行", "err", jerr)
			} else if r.Ready && ready != nil {
				close(ready)
				ready = nil
			} else if r.ID != nil {
				p.mu.Lock()
				ch := p.pending[*r.ID]
				delete(p.pending, *r.ID)
				p.mu.Unlock()
				if ch != nil {
					ch <- r
				}
			}
		}
		if err != nil {
			break
		}
	}
	if errors.Is(err, io.EOF) {
		err = errors.New("子进程关闭了输出")
	}
	p.mu.Lock()
	p.err = err
	p.pending = nil
	p.mu.Unlock()
	close(p.done)
}

// exited 报告读循环是否已结束（子进程不再应答）。
func (p *gwProc) exited() bool {
	select {
	case <-p.done:
		return true
	default:
		return false
	}
}

// call 写一行请求并等应答；ctx 取消时放弃等待（子进程里的请求照常跑完，应答丢弃）。
func (p *gwProc) call(ctx context.Context, path string, body []byte) (memory.GatewayReply, error) {
	ch := make(chan gwReply, 1)
	p.mu.Lock()
	if p.pending == nil {
		p.mu.Unlock()
		return memory.GatewayReply{}, p.failure()
	}
	p.nextID++
	id := p.nextID
	p.pending[id] = ch
	p.mu.Unlock()
	line, err := json.Marshal(struct {
		ID   int64           `json:"id"`
		Path string          `json:"path"`
		Body json.RawMessage `json:"body"`
	}{id, path, body})
	if err != nil {
		p.forget(id)
		return memory.GatewayReply{}, err
	}
	p.wmu.Lock()
	_, err = p.stdin.Write(append(line, '\n'))
	p.wmu.Unlock()
	if err != nil {
		p.forget(id)
		return memory.GatewayReply{}, fmt.Errorf("写入 Core 网关: %w", err)
	}
	select {
	case r := <-ch:
		return decodeReply(r)
	case <-p.done:
		return memory.GatewayReply{}, p.failure()
	case <-ctx.Done():
		p.forget(id)
		return memory.GatewayReply{}, ctx.Err()
	}
}

func (p *gwProc) forget(id int64) {
	p.mu.Lock()
	delete(p.pending, id)
	p.mu.Unlock()
}

// failure 是子进程不再应答时给调用方的错误。
func (p *gwProc) failure() error {
	p.mu.Lock()
	err := p.err
	p.mu.Unlock()
	return fmt.Errorf("Core 网关已退出: %w%s", err, p.stderr.detail())
}

// decodeReply 把应答体还原成 HTTP 响应体：JSON 值原样（application/json），字符串是流式回复的 SSE 文本，
// base64 编码的是其它二进制。
func decodeReply(r gwReply) (memory.GatewayReply, error) {
	out := memory.GatewayReply{Status: r.Status, ContentType: "application/json", Body: r.Body}
	if len(r.Body) == 0 || r.Body[0] != '"' {
		return out, nil
	}
	var s string
	if err := json.Unmarshal(r.Body, &s); err != nil {
		return memory.GatewayReply{}, fmt.Errorf("解析 Core 网关应答: %w", err)
	}
	if r.Encoding == "base64" {
		b, err := base64.StdEncoding.DecodeString(s)
		if err != nil {
			return memory.GatewayReply{}, fmt.Errorf("解析 Core 网关应答: %w", err)
		}
		out.Body, out.ContentType = b, "application/octet-stream"
		return out, nil
	}
	out.Body, out.ContentType = []byte(s), "text/event-stream"
	return out, nil
}

// retire 关闭 stdin：子进程答完在途请求后自行退出；gatewayExitGrace 内没退出则杀掉。之后清理代理与临时目录。
func (p *gwProc) retire() {
	if p.stdin != nil {
		_ = p.stdin.Close()
	}
	select {
	case <-p.done:
	case <-time.After(gatewayExitGrace):
	}
	p.kill()
}

// kill 杀掉进程组、回收进程，关闭代理并删除临时目录（可重复调用）。
func (p *gwProc) kill() {
	p.once.Do(func() {
		if p.idle != nil {
			p.idle.Stop()
		}
		if p.stdin != nil {
			_ = p.stdin.Close()
		}
		if p.cmd != nil && p.cmd.Process != nil {
			_ = syscall.Kill(-p.cmd.Process.Pid, syscall.SIGKILL)
			_ = p.cmd.Wait()
		}
		if p.srv != nil {
			_ = p.srv.Close()
		}
		_ = os.RemoveAll(p.tmp)
	})
}

// tailBuffer 留存写入内容的末尾 max 字节（子进程的 stderr），并发安全。
type tailBuffer struct {
	mu  sync.Mutex
	max int
	b   []byte
}

func (t *tailBuffer) Write(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.b = append(t.b, p...)
	if over := len(t.b) - t.max; over > 0 {
		t.b = append(t.b[:0], t.b[over:]...)
	}
	return len(p), nil
}

// detail 是附在错误后的 stderr 末尾（为空时返回空串）。
func (t *tailBuffer) detail() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	s := strings.TrimSpace(string(t.b))
	if s == "" {
		return ""
	}
	return ": " + s
}
