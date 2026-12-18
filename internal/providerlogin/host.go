package providerlogin

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/Lynricsy/Oryn/internal/childproc"
)

var providers = []string{"stencil", "openai-codex", "anthropic"}

// 一对仅供控制面使用的 Core 服务。broker 持有凭据，gateway 通过它向上游发请求。
// 发布后只读。每次启动都重新生成回环令牌，不能把它们带进 orb 或日志。
type runtime struct {
	broker, gateway, brokerToken string
	gatewayTokens                map[string]string
}

type host struct {
	dir, ompPath string
	mu           sync.Mutex
	closed       bool
	active       *hostRun
}

type hostRun struct {
	cancel   context.CancelCauseFunc
	stopping <-chan struct{}
	done     chan struct{} // 两个进程都已回收，允许下一次启动
	ready    chan struct{} // 启动结束后发布 rt 和 err
	rt       *runtime
	err      error
}

func newHost(dir, ompPath string) *host {
	// 子进程切换 cwd，不从 PATH 查找其他版本的 omp。
	if dir != "" {
		dir, _ = filepath.Abs(dir)
	}
	if ompPath != "" {
		ompPath, _ = filepath.Abs(ompPath)
	}
	return &host{dir: dir, ompPath: ompPath}
}

func (h *host) exists() bool {
	if h.dir == "" {
		return false
	}
	info, err := os.Lstat(filepath.Join(h.dir, ".omp", "agent", "agent.db"))
	return err == nil && info.Mode().IsRegular()
}

// get 的等待可单独取消。进程由 host 持有，不跟着触发冷启动的 HTTP 请求退出。
func (h *host) get(ctx context.Context) (*runtime, error) {
	for {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		h.mu.Lock()
		if h.closed {
			h.mu.Unlock()
			return nil, errors.New("登录服务已关闭")
		}
		r := h.active
		if r == nil {
			lifetime, cancel := context.WithCancelCause(context.Background())
			r = &hostRun{cancel: cancel, stopping: lifetime.Done(), ready: make(chan struct{}), done: make(chan struct{})}
			h.active = r
			go h.serve(lifetime, r)
		}
		h.mu.Unlock()
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-r.ready:
		}
		if r.err != nil {
			return nil, r.err
		}
		select {
		case <-r.stopping:
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			case <-r.done:
			}
		default:
			return r.rt, nil
		}
	}
}

func (h *host) close() {
	h.mu.Lock()
	h.closed = true
	r := h.active
	h.mu.Unlock()
	if r != nil {
		r.cancel(nil)
		<-r.done
	}
}

func (h *host) command(rt *runtime, args ...string) *exec.Cmd {
	return h.commandContext(context.Background(), rt, args...)
}

func (h *host) commandContext(ctx context.Context, rt *runtime, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, h.ompPath, args...)
	cmd.Dir = h.dir
	cmd.Env = []string{
		"HOME=" + h.dir, "PI_CODING_AGENT_DIR=" + filepath.Join(h.dir, ".omp", "agent"),
		"PATH=/usr/bin:/bin", "OMP_AUTH_BROKER_SNAPSHOT_TTL_MS=0",
	}
	if rt != nil {
		cmd.Env = append(cmd.Env, "OMP_AUTH_BROKER_URL="+rt.broker, "OMP_AUTH_BROKER_TOKEN="+rt.brokerToken)
	}
	return cmd
}

func (h *host) serve(ctx context.Context, r *hostRun) {
	var children sync.WaitGroup
	r.rt, r.err = h.start(ctx, r.cancel, &children)
	close(r.ready)
	if r.err != nil {
		r.cancel(r.err)
	}
	children.Wait()
	h.mu.Lock()
	h.active = nil
	close(r.done)
	h.mu.Unlock()
}

func (h *host) start(ctx context.Context, stop context.CancelCauseFunc, children *sync.WaitGroup) (*runtime, error) {
	if h.dir == "" || h.ompPath == "" {
		return nil, errors.New("未配置登录服务目录或 Core 路径")
	}
	// 无系统钥匙环的服务器上，Core 的 0600 agent.db 可能是明文。HOME 必须独立、仅服务用户可读。
	root := filepath.Join(h.dir, ".omp")
	for _, dir := range []string{h.dir, root, filepath.Join(root, "agent")} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return nil, err
		}
		info, err := os.Lstat(dir)
		if err != nil {
			return nil, err
		}
		if !info.IsDir() {
			return nil, errors.New("登录服务目录不能是符号链接")
		}
		if err := os.Chmod(dir, 0o700); err != nil {
			return nil, err
		}
	}

	// 启动时 Core 会发现模型，可能访问上游。两者共用启动时限，任一异常退出都会停掉另一方。
	startup, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	launch := func(rt *runtime, name string, flags ...string) (string, error) {
		tokenFile := filepath.Join(root, name+".token")
		// 清掉上次异常关机留下的本机令牌，Core 会自动生成新令牌。
		if err := os.Remove(tokenFile); err != nil && !errors.Is(err, os.ErrNotExist) {
			return "", err
		}
		args := append([]string{name, "serve", "--bind=127.0.0.1:0"}, flags...)
		cmd := h.commandContext(ctx, rt, args...)
		// SIGTERM 让 broker 保存已轮换的 OAuth 凭据，超时再强制退出。
		cmd.Cancel = func() error { return cmd.Process.Signal(syscall.SIGTERM) }
		cmd.WaitDelay = 5 * time.Second
		ready := make(chan string, 1)
		cmd.Stdout = &listenWriter{service: name, ready: ready}
		wait, err := childproc.Start(cmd)
		if err != nil {
			return "", fmt.Errorf("启动 %s: %w", name, err)
		}
		children.Go(func() {
			<-wait
			stop(fmt.Errorf("%s 已退出", name))
			_ = os.Remove(tokenFile)
		})
		select {
		case <-startup.Done():
			return "", fmt.Errorf("启动 %s: %w", name, context.Cause(startup))
		case url := <-ready:
			return url, nil
		}
	}
	broker, err := launch(nil, "auth-broker")
	if err != nil {
		return nil, err
	}
	path := filepath.Join(root, "auth-broker.token")
	token, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	if err := os.Remove(path); err != nil {
		return nil, err
	}
	rt := &runtime{broker: broker, brokerToken: strings.TrimSpace(string(token)), gatewayTokens: make(map[string]string)}
	if rt.brokerToken == "" {
		return nil, errors.New("Core 未生成登录服务令牌")
	}
	// 客户端只按 provider 限制模型。accounts 会强制绑定 OAuth 账户，排除 Stencil API key。
	type client struct {
		Hash   string   `json:"tokenSha256"`
		Models []string `json:"models"`
	}
	clients := make(map[string]client, len(providers))
	for _, provider := range providers {
		key := rand.Text()
		rt.gatewayTokens[provider] = key
		clients[provider] = client{Hash: fmt.Sprintf("%x", sha256.Sum256([]byte(key))), Models: []string{provider + "/*"}}
	}
	data, err := json.Marshal(clients)
	if err != nil {
		return nil, err
	}
	// gateway 持续重读这个文件，不可在启动后删除。
	path = filepath.Join(root, "clients.json")
	if err := os.WriteFile(path, data, 0o600); err != nil {
		return nil, err
	}
	rt.gateway, err = launch(rt, "auth-gateway", "--clients="+path)
	if err != nil {
		return nil, err
	}
	if err := os.Remove(filepath.Join(root, "auth-gateway.token")); err != nil {
		return nil, err
	}
	return rt, nil
}

// 只识别就绪行，不转发或留存 Core 日志。两条命令都写 stdout，格式不同。
type listenWriter struct {
	service string
	ready   chan string
	line    []byte
}

func (w *listenWriter) Write(p []byte) (int, error) {
	n := len(p)
	for len(p) > 0 && w.ready != nil {
		part, rest, end := bytes.Cut(p, []byte{'\n'})
		if len(w.line) < 4096 {
			w.line = append(w.line, part[:min(len(part), 4096-len(w.line))]...)
		}
		if !end {
			break
		}
		if url := w.address(); url != "" {
			w.ready <- url
			w.ready = nil
			w.line = nil
			break
		}
		w.line = w.line[:0]
		p = rest
	}
	return n, nil
}

func (w *listenWriter) address() string {
	var url string
	if w.service == "auth-broker" {
		var event struct{ Message, URL string }
		if json.Unmarshal(w.line, &event) != nil || event.Message != "auth-broker listening" {
			return ""
		}
		url = event.URL
	} else {
		var ok bool
		url, ok = strings.CutPrefix(strings.TrimSpace(string(w.line)), "auth-gateway listening on ")
		if !ok {
			return ""
		}
	}
	port, ok := strings.CutPrefix(url, "http://127.0.0.1:")
	if n, err := strconv.ParseUint(port, 10, 16); !ok || err != nil || n == 0 {
		return ""
	}
	return url
}
