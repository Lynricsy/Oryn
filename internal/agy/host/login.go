package host

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"net/http"
	"os"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/Lynricsy/Oryn/internal/agy/agyapi"
	"github.com/Lynricsy/Oryn/internal/childproc"
)

// 登录（计划默认 22）：同一沙箱里起 `agy acp --login --gemini-dir …`，从它的输出里取 Google 授权地址交给设置页，
// 主人在自己的浏览器里授权后把授权码贴回，写进 agy 的 stdin（加换行），等 agy 换到令牌并退出。凭据只落在
// <dir>/gemini 里，Oryn 不读。授权码不进日志、不进任何错误文案。同一时刻只允许一次登录。

const (
	// loginStartTimeout 是 agy 打印授权地址的期限。
	loginStartTimeout = 30 * time.Second
	// loginTTL 是授权地址等授权码的期限，到期结束 agy。
	loginTTL = 10 * time.Minute
	// loginFinishTimeout 是提交授权码后 agy 换令牌并退出的期限。
	loginFinishTimeout = 60 * time.Second
	// loginOutputMax 是留存的 agy 输出上限。
	loginOutputMax = 64 << 10
)

// signInLink 匹配 agy 打印的 Google 授权地址。
var signInLink = regexp.MustCompile(`https://accounts\.google\.com/\S+`)

// noLoginSupport 匹配太旧、不认 `acp --login` 的 agy 的报错。
var noLoginSupport = regexp.MustCompile(`Prompts are read only from|unexpected argument "acp|Usage:`)

// Login 是一次进行中的登录。
type Login struct {
	ID        string
	URL       string
	ExpiresAt time.Time

	h      *Host
	stdin  *os.File
	out    *loginOutput
	cancel context.CancelFunc
	done   chan struct{}
	err    error

	mu        sync.Mutex
	submitted bool
}

// loginOutput 收集 agy 的 stdout 与 stderr，第一次出现授权地址时发到 found。
type loginOutput struct {
	mu    sync.Mutex
	buf   []byte
	url   string
	found chan string
}

func (o *loginOutput) Write(p []byte) (int, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	if len(o.buf)+len(p) <= loginOutputMax {
		o.buf = append(o.buf, p...)
	}
	// 只在完整的行里找：地址可能被拆在两次写入里，半截地址不能交给主人
	if o.url == "" {
		if nl := bytes.LastIndexByte(o.buf, '\n'); nl >= 0 {
			if m := signInLink.Find(o.buf[:nl]); m != nil {
				// 地址后面可能紧跟引号或标点（agy 把它放进提示句里），去掉这些不属于地址的收尾字符
				o.url = strings.TrimRight(string(m), `"'<>.,;)`)
				o.found <- o.url
			}
		}
	}
	return len(p), nil
}

func (o *loginOutput) len() int {
	o.mu.Lock()
	defer o.mu.Unlock()
	return len(o.buf)
}

func (o *loginOutput) since(n int) string {
	o.mu.Lock()
	defer o.mu.Unlock()
	return string(o.buf[min(n, len(o.buf)):])
}

// lastLine 返回 s 里最后一个非空行。
func lastLine(s string) string {
	lines := strings.Split(strings.TrimSpace(s), "\n")
	return strings.TrimSpace(lines[len(lines)-1])
}

// ActiveLogin 返回进行中的登录，没有时为 nil。
func (h *Host) ActiveLogin() *Login {
	h.loginMu.Lock()
	defer h.loginMu.Unlock()
	return h.login
}

// BeginLogin 起 `agy acp --login` 并等它打印授权地址（ctx 只管这段等待；登录本身在 ExpiresAt 前一直有效）。
// 已有进行中的登录 → agyapi.ErrLoginBusy；本机不能隔离地运行 agy → agyapi.ErrUnavailable 一类的错误。
func (h *Host) BeginLogin(ctx context.Context) (*Login, error) {
	l := &Login{h: h, out: &loginOutput{found: make(chan string, 1)}, done: make(chan struct{})}
	h.loginMu.Lock()
	if h.login != nil {
		h.loginMu.Unlock()
		return nil, agyapi.ErrLoginBusy
	}
	// 登录先对外可见，再启动命令。取消与调用方等待授权地址的 ctx 相互独立。
	processCtx, cancel := context.WithCancel(context.Background())
	l.cancel = cancel
	h.login = l
	h.loginMu.Unlock()
	if err := l.start(ctx, processCtx); err != nil {
		cancel()
		h.releaseLogin(l)
		return nil, err
	}
	return l, nil
}

func (h *Host) releaseLogin(l *Login) {
	h.loginMu.Lock()
	if h.login == l {
		h.login = nil
	}
	h.loginMu.Unlock()
}

func (l *Login) start(ctx, processCtx context.Context) error {
	h := l.h
	b, err := h.Binary()
	if err != nil {
		return err
	}
	if b.Path == "" {
		return agyapi.Errorf(http.StatusConflict, "antigravity_unavailable", "还没有安装 agy")
	}
	id := make([]byte, 16)
	_, _ = rand.Read(id)
	l.ID = hex.EncodeToString(id)
	cmd, err := h.command(processCtx, b.Path, "acp", "--login", "--gemini-dir", h.GeminiDir())
	if err != nil {
		return err
	}
	inR, inW, err := os.Pipe()
	if err != nil {
		return fmt.Errorf("antigravity: %w", err)
	}
	cmd.Stdin, cmd.Stdout, cmd.Stderr = inR, l.out, l.out
	group, waited, err := childproc.StartGroup(cmd, nil)
	_ = inR.Close()
	if err != nil {
		_ = inW.Close()
		return fmt.Errorf("antigravity: 启动 agy 登录：%w", err)
	}
	l.stdin = inW
	go func() {
		l.err = <-waited
		if l.err == nil {
			l.err = group.DrainError()
		}
		l.cancel()
		_ = inW.Close()
		close(l.done)
		h.releaseLogin(l)
	}()
	t := time.NewTimer(loginStartTimeout)
	defer t.Stop()
	select {
	case l.URL = <-l.out.found:
	case <-l.done:
		said := lastLine(l.out.since(0))
		if noLoginSupport.MatchString(l.out.since(0)) {
			return agyapi.Errorf(http.StatusConflict, "antigravity_unavailable", "这个 agy 太旧，不支持 `agy acp --login`；请更新 agy")
		}
		return agyapi.Errorf(http.StatusBadGateway, "login_failed", "agy 没打印授权地址就退出了：%s", said)
	case <-t.C:
		l.cancel()
		return agyapi.Errorf(http.StatusGatewayTimeout, "login_failed", "agy 在 %s 内没打印授权地址", loginStartTimeout)
	case <-ctx.Done():
		l.cancel()
		return ctx.Err()
	}
	l.ExpiresAt = h.now().Add(loginTTL)
	expiry := time.AfterFunc(loginTTL, l.cancel)
	context.AfterFunc(processCtx, func() { expiry.Stop() })
	return nil
}

// Done 在 agy 登录进程退出后关闭。
func (l *Login) Done() <-chan struct{} { return l.done }

// signedInAs 匹配 agy 登录成功时打印的「Signed in as <邮箱>」。
var signedInAs = regexp.MustCompile(`Signed in as (\S+@\S+)`)

// Email 返回 agy 登录成功时报告的账号邮箱；没报告时为空串。
func (l *Login) Email() string {
	if m := signedInAs.FindStringSubmatch(l.out.since(0)); m != nil {
		return strings.TrimRight(m[1], ".,;")
	}
	return ""
}

// Submit 把授权码写给 agy 并等它换到令牌、退出。成功返回 nil；授权码被拒、超时与 agy 的其它失败返回 *agyapi.Error。
// 登录已结束（取消、到期、已失败）→ agyapi.ErrLoginNotFound。错误文案里不含授权码。
func (l *Login) Submit(ctx context.Context, code string) error {
	code = strings.TrimSpace(code)
	if code == "" || strings.ContainsAny(code, "\r\n") {
		return agyapi.Errorf(http.StatusBadRequest, "invalid_code", "授权码不能为空，也不能含换行")
	}
	l.mu.Lock()
	if l.submitted {
		l.mu.Unlock()
		return agyapi.ErrLoginBusy
	}
	l.submitted = true
	l.mu.Unlock()
	select {
	case <-l.done:
		return agyapi.ErrLoginNotFound
	default:
	}
	before := l.out.len()
	if _, err := l.stdin.WriteString(code + "\n"); err != nil {
		return agyapi.ErrLoginNotFound
	}
	t := time.NewTimer(loginFinishTimeout)
	defer t.Stop()
	select {
	case <-l.done:
	case <-t.C:
		l.cancel()
		return agyapi.Errorf(http.StatusGatewayTimeout, "login_failed", "agy 在 %s 内没完成登录", loginFinishTimeout)
	case <-ctx.Done():
		l.cancel()
		return ctx.Err()
	}
	if l.err == nil {
		return nil
	}
	said := lastLine(l.out.since(before))
	if said == "" {
		said = lastLine(l.out.since(0))
	}
	said = strings.ReplaceAll(said, code, "***")
	if strings.Contains(said, "invalid_grant") {
		return agyapi.Errorf(http.StatusBadRequest, "invalid_code", "Google 拒绝了这个授权码：输错了、已用过或来自另一次登录。请重新开始登录（%s）", said)
	}
	if said == "" {
		said = l.err.Error()
	}
	return agyapi.Errorf(http.StatusBadGateway, "login_failed", "agy 登录失败：%s", said)
}

// Cancel 结束这次登录。
func (l *Login) Cancel() {
	l.cancel()
	l.h.releaseLogin(l)
}
