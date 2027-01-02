package providerlogin

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"net/url"
	"os"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/Lynricsy/Oryn/internal/childproc"
	"github.com/Lynricsy/Oryn/internal/omprpc"
)

var (
	errInvalid = errors.New("无效的凭据操作或授权回调")
	errMissing = errors.New("找不到该登录会话")
	errBusy    = errors.New("已有凭据操作正在进行")
	errRPC     = errors.New("Core 未能完成凭据操作")
)

// Login 是设置页可见的登录快照。授权链接和设备码只在等待授权时提供。
type Login struct {
	ID         string `json:"id"`
	Provider   string `json:"provider"`
	URL        string `json:"url,omitempty"`
	DeviceCode string `json:"deviceCode,omitempty"`
	ExpiresAt  int64  `json:"expiresAt"`
	State      string `json:"state"`
}

// 同一份凭据库一次只允许一个写操作。只保留最近一次登录的快照供轮询。
type logins struct {
	command     func(context.Context) (*exec.Cmd, error)
	changed     func()
	credentials func(provider string, key, login bool)

	mu     sync.Mutex
	closed bool
	active *loginOp
	last   Login
}

type loginOp struct {
	cancel context.CancelFunc
	done   chan struct{}
	err    error // done 关闭后读取
	result Login

	// 浏览器登录的 input 与 open_url 配对后才通知 begin，此时即可提交。
	ready   chan Login
	writer  *omprpc.Writer
	inputID string
}

func newLogins(h *host, changed func()) *logins {
	return &logins{changed: changed, command: func(ctx context.Context) (*exec.Cmd, error) {
		rt, err := h.get(ctx)
		if err != nil {
			return nil, err
		}
		return h.command(rt, "--mode", "rpc", "--no-session", "--no-tools", "--no-skills", "--no-extensions",
			"--no-rules", "--no-context-files", "--no-lsp"), nil
	}}
}

func (l *logins) begin(ctx context.Context, provider string) (Login, error) {
	if err := ctx.Err(); err != nil {
		return Login{}, err
	}
	ttl := 5 * time.Minute // Core 的浏览器回调监听期限
	switch provider {
	case "stencil", "openai-codex", "anthropic", "anthropic-long-lived":
	case "openai-codex-device":
		ttl = 15 * time.Minute
	default:
		return Login{}, errInvalid
	}
	// HTTP 请求只负责等到授权链接。之后由 cancel、close 或登录期限结束子进程。
	op, err := l.start(context.Background(), ttl, loginCommand{Type: "login", Provider: provider})
	if err != nil {
		return Login{}, err
	}
	ctx, cancel := context.WithTimeout(ctx, 45*time.Second)
	defer cancel()
	select {
	case flow := <-op.ready:
		return flow, nil
	case <-op.done:
		return op.result, op.err
	case <-ctx.Done():
		op.cancel()
		return Login{}, ctx.Err()
	}
}

func (l *logins) poll(id string) (Login, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if id == "" || l.last.ID != id {
		return Login{}, errMissing
	}
	return l.last, nil
}

func (l *logins) submit(ctx context.Context, id, code string) (Login, error) {
	if err := ctx.Err(); err != nil {
		return Login{}, err
	}
	code = strings.TrimSpace(code)
	l.mu.Lock()
	op := l.active
	if id == "" || l.last.ID != id || l.last.State != "pending" {
		l.mu.Unlock()
		return Login{}, errMissing
	}
	if op.writer == nil || !validCallback(l.last.Provider, l.last.URL, code) {
		l.mu.Unlock()
		return Login{}, errInvalid
	}
	w := op.writer
	op.writer = nil // 同一个 input 只能回答一次
	l.mu.Unlock()

	ctx, cancel := context.WithTimeout(ctx, time.Minute)
	defer cancel()
	stop := context.AfterFunc(ctx, op.cancel)
	defer stop()
	if w.WriteFrame(map[string]string{"type": "extension_ui_response", "id": op.inputID, "value": code}) != nil {
		op.cancel()
	}
	select {
	case <-op.done:
		if op.result.ID == "" {
			return Login{}, errMissing
		}
		return op.result, nil
	case <-ctx.Done():
		op.cancel()
		return Login{}, ctx.Err()
	}
}

func (l *logins) cancel(id string) error {
	l.mu.Lock()
	if id == "" || l.last.ID != id {
		l.mu.Unlock()
		return errMissing
	}
	var op *loginOp
	if l.last.State == "pending" {
		op = l.active
		op.cancel()
	}
	l.last = Login{}
	l.mu.Unlock()
	if op != nil {
		<-op.done
	}
	return nil
}

func (l *logins) close() {
	l.mu.Lock()
	l.closed = true
	op := l.active
	l.mu.Unlock()
	if op != nil {
		op.cancel()
		<-op.done
	}
}

func (l *logins) logout(ctx context.Context, provider string, id int) error {
	if id <= 0 || (provider != "stencil" && provider != "openai-codex" && provider != "anthropic") {
		return errInvalid
	}
	return l.change(ctx, loginCommand{Type: "logout", Provider: provider, CredentialID: id, Action: "sign-out-local"})
}

func (l *logins) setKey(ctx context.Context, key string) error {
	key = strings.TrimSpace(key)
	if key == "" || len(key) > 8192 || strings.ContainsAny(key, "\r\n\t \x00") {
		return errInvalid
	}
	return l.change(ctx, loginCommand{Type: "set_api_key", Provider: "stencil", APIKey: key})
}

type loginCommand struct {
	ID           string `json:"id"`
	Type         string `json:"type"`
	Provider     string `json:"providerId"`
	Action       string `json:"action,omitempty"`
	CredentialID int    `json:"credentialId,omitempty"`
	APIKey       string `json:"apiKey,omitempty"`
}

func (l *logins) change(ctx context.Context, cmd loginCommand) error {
	op, err := l.start(ctx, time.Minute, cmd)
	if err != nil {
		return err
	}
	<-op.done
	return op.err
}

func (l *logins) start(ctx context.Context, ttl time.Duration, cmd loginCommand) (*loginOp, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.closed {
		return nil, context.Canceled
	}
	if l.active != nil {
		return nil, errBusy
	}
	ctx, cancel := context.WithTimeout(ctx, ttl)
	op := &loginOp{cancel: cancel, done: make(chan struct{})}
	cmd.ID = rand.Text()
	if cmd.Type == "login" {
		op.ready = make(chan Login, 1)
		expires, _ := ctx.Deadline()
		l.last = Login{ID: cmd.ID, Provider: cmd.Provider, ExpiresAt: expires.UnixMilli(), State: "pending"}
	}
	l.active = op
	go func() {
		err := l.run(ctx, op, cmd)
		if err == nil {
			if l.changed != nil {
				l.changed()
			}
			if l.credentials != nil && (cmd.Type == "login" || cmd.Type == "set_api_key") {
				l.credentials(AccountProvider(cmd.Provider), cmd.Type == "set_api_key", cmd.Type == "login")
			}
		} else if ctx.Err() != nil {
			err = ctx.Err()
		}
		cancel()
		l.mu.Lock()
		defer l.mu.Unlock()
		if l.last.ID == cmd.ID {
			l.last.URL, l.last.DeviceCode = "", ""
			l.last.State = "failed"
			if err == nil {
				l.last.State = "complete"
			}
			op.result = l.last
		}
		op.err = err
		l.active = nil
		close(op.done)
	}()
	return op, nil
}

// 每个子进程只处理一个请求。stderr、错误帧和解析失败的内容均可能带秘密，一律不透传。
func (l *logins) run(ctx context.Context, op *loginOp, req loginCommand) error {
	cmd, err := l.command(ctx)
	if err != nil || ctx.Err() != nil {
		return errRPC
	}
	// childproc 并发 Wait，自己持有读端以便进程退出后仍能读完末帧。
	out, childOut, err := os.Pipe()
	if err != nil {
		return errRPC
	}
	defer out.Close()
	cmd.Stdout = childOut
	in, err := cmd.StdinPipe()
	if err != nil {
		childOut.Close()
		return errRPC
	}
	waited, err := childproc.Start(cmd)
	childOut.Close()
	if err != nil {
		return errRPC
	}
	stop := context.AfterFunc(ctx, func() {
		_ = cmd.Process.Kill()
		_ = out.Close()
	})
	defer func() {
		stop()
		_ = in.Close()
		_ = cmd.Process.Kill()
		<-waited
	}()

	dec, w := omprpc.NewDecoder(out), omprpc.NewWriter(in, 0)
	var sent, announced bool
	var openID, link string
	for {
		frame, err := dec.Next()
		if err != nil {
			if omprpc.IsRecoverable(err) {
				continue
			}
			return errRPC
		}
		var ev struct {
			Type, ID, Method, URL, Instructions, AuthCodeFor string
			Success                                          bool
		}
		if json.Unmarshal(frame, &ev) != nil {
			continue
		}
		if !sent {
			if ev.Type == omprpc.TypeReady {
				if w.WriteFrame(req) != nil {
					return errRPC
				}
				sent = true
			}
			continue
		}
		if ev.Type == omprpc.TypeResponse && ev.ID == req.ID {
			if ev.Success {
				return nil
			}
			return errRPC
		}
		if op.ready == nil || ev.Type != "extension_ui_request" || (ev.Method != "open_url" && ev.Method != "input") {
			continue
		}
		if announced || ev.ID == "" {
			return errRPC
		}
		var deviceCode string
		if ev.Method == "open_url" {
			if req.Provider != "openai-codex-device" {
				if !validAuthorization(req.Provider, ev.URL) {
					return errRPC
				}
				openID, link = ev.ID, ev.URL
				continue
			}
			var ok bool
			deviceCode, ok = strings.CutPrefix(ev.Instructions, "Enter code: ")
			if !ok || ev.URL != "https://auth.openai.com/codex/device" || !deviceCodePattern.MatchString(deviceCode) {
				return errRPC
			}
			link = ev.URL
		} else if openID == "" || ev.AuthCodeFor != openID {
			return errRPC
		}
		l.mu.Lock()
		if deviceCode == "" {
			op.writer, op.inputID = w, ev.ID
		}
		l.last.URL, l.last.DeviceCode = link, deviceCode
		op.ready <- l.last
		l.mu.Unlock()
		announced = true
	}
}

var deviceCodePattern = regexp.MustCompile(`^[A-Z0-9]{4}-[A-Z0-9]{4}$`)

// 只信任 Core 内置的服务商端点。redirect_uri 必须指向该流程的回环监听器。
func validAuthorization(provider, link string) bool {
	base, query, ok := strings.Cut(link, "?")
	if !ok || strings.Contains(link, "#") {
		return false
	}
	params, err := url.ParseQuery(query)
	if err != nil || params.Get("state") == "" || params.Get("redirect_uri") == "" {
		return false
	}
	// 只公开内置登录流程声明的授权参数，避免把令牌或兑换码带回页面。
	for key, values := range params {
		if len(values) != 1 {
			return false
		}
		switch key {
		case "state", "redirect_uri", "client_id", "response_type", "scope", "code_challenge", "code_challenge_method",
			"id_token_add_organizations", "codex_cli_simplified_flow", "originator":
		case "code":
			if values[0] != "true" || (provider != "anthropic" && provider != "anthropic-long-lived") {
				return false
			}
		default:
			return false
		}
	}
	raw := params.Get("redirect_uri")
	u, err := url.Parse(raw)
	if err != nil {
		return false
	}
	port, err := strconv.ParseUint(u.Port(), 10, 16)
	if err != nil || port == 0 {
		return false
	}
	switch provider {
	case "stencil":
		return base == "https://auth.stencil.so/oauth/authorize" && raw == "http://127.0.0.1:"+u.Port()+"/callback"
	case "openai-codex":
		return base == "https://auth.openai.com/oauth/authorize" && (port == 1455 || port == 1457) && raw == "http://localhost:"+u.Port()+"/auth/callback"
	case "anthropic", "anthropic-long-lived":
		return base == "https://claude.ai/oauth/authorize" && raw == "http://localhost:"+u.Port()+"/callback"
	}
	return false
}

// 粘贴的地址只解析，不发起请求。输入必须绑定当前授权链接的 state，不能让内嵌的 # 覆盖它。
func validCallback(provider, link, input string) bool {
	if input == "" || len(input) > 8192 || strings.ContainsAny(input, "\r\n\t \x00") {
		return false
	}
	_, query, _ := strings.Cut(link, "?")
	auth, _ := url.ParseQuery(query) // 已通过 validAuthorization
	base, raw, hasQuery := strings.Cut(input, "?")
	if !hasQuery && (provider == "anthropic" || provider == "anthropic-long-lived") {
		code, state, ok := strings.Cut(input, "#")
		return ok && code != "" && !strings.ContainsAny(code, ":/&=") && state == auth.Get("state")
	}
	if base != auth.Get("redirect_uri") || strings.Contains(input, "#") {
		return false
	}
	q, err := url.ParseQuery(raw)
	return err == nil && !q.Has("error") && len(q["code"]) == 1 && q.Get("code") != "" && !strings.Contains(q.Get("code"), "#") &&
		len(q["state"]) == 1 && q.Get("state") == auth.Get("state")
}
