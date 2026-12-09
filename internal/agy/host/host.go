// Package host 管 agy（Antigravity CLI）在控制面上的运行机制（M50 S1，docs/plan-m50.md 第 1 节）：
// 文件布局与预置、专用账号与 `orynd agy-exec` 沙箱、只放行名单主机的出口代理（兼 MCP 桥入口）、
// 长驻 `agy acp` 父进程的监督、登录、额度与二进制安装。它不懂 ACP：握手由上层经 Supervisor 的 ready 回调完成。
//
// 目录布局（<dir> = antigravity.dir）：
//
//	<dir>/gemini/     agy 的 --gemini-dir：凭据、设置、会话库；HOME 与 TMPDIR 也在这里（agy 可读写）
//	<dir>/work/<键>/  每个 ACP 会话的 cwd，空目录（agy 可读写）
//	<dir>/logs/       agy 的 --log-file（agy 可读写）
//	<dir>/bin/<版本>/agy  托管的二进制（orynd 写，agy 只读、可执行）
package host

import (
	"bytes"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/Lynricsy/Oryn/internal/agy/agyapi"
	"github.com/Lynricsy/Oryn/internal/config"
)

// Config 是 antigravity 配置块。
type Config = config.Antigravity

// Options 是 New 的可选项（多数只给测试注入）。
type Options struct {
	// Exe 是带 agy-exec 子命令的 orynd 可执行文件；空 = os.Executable()。
	Exe string
	// Log 记录运行日志；nil = slog.Default()。
	Log *slog.Logger
	// Now 是时钟（额度缓存、登录期限、拒绝记录的时刻）；nil = time.Now。
	Now func() time.Time
	// SkipSandbox 为真时直接执行 agy、不经 agy-exec，也不校验本机隔离能力（只给测试用）。
	SkipSandbox bool
	// HTTPClient 下载 manifest 与二进制；nil = 读 orynd 进程环境里代理变量的客户端。
	HTTPClient *http.Client
	// ManifestURL 是 manifest 的根（<根>/<平台键>.json）；空 = DefaultManifestURL。
	ManifestURL string
	// Dial 是出口代理拨上游的函数；nil = egress.DialPublic（只连公网地址）。
	Dial DialFunc
}

// Host 管一个 antigravity 目录下的 agy。并发安全。
type Host struct {
	cfg    Config
	opts   Options
	log    *slog.Logger
	now    func() time.Time
	exe    string
	proxy  *Proxy
	stderr *tailBuffer

	// lookupUser / addUser 是解析与创建专用账号的函数（测试替换）。
	lookupUser func(string) (uid, gid int, err error)
	addUser    func(string) error

	acctMu sync.Mutex
	acct   *account

	loginMu sync.Mutex
	login   *Login

	installMu sync.Mutex

	quotaMu  sync.Mutex
	quota    *agyapi.Quota
	quotaAt  time.Time
	quotaRun chan struct{}

	verMu    sync.Mutex
	verCache map[string]versionEntry
}

// New 建好 <dir>（0700）并在 127.0.0.1 上起出口代理。cfg.Dir 必须是绝对路径（见 config.Orynd.AntigravityDir）。
func New(cfg Config, opts Options) (*Host, error) {
	if !filepath.IsAbs(cfg.Dir) {
		return nil, fmt.Errorf("antigravity: 目录 %q 必须是绝对路径", cfg.Dir)
	}
	h := &Host{cfg: cfg, opts: opts, log: opts.Log, now: opts.Now, exe: opts.Exe, stderr: newTailBuffer(stderrTail),
		lookupUser: lookupUser, addUser: runUseradd, verCache: map[string]versionEntry{}}
	if h.log == nil {
		h.log = slog.Default()
	}
	if h.now == nil {
		h.now = time.Now
	}
	if h.exe == "" && !opts.SkipSandbox {
		exe, err := os.Executable()
		if err != nil {
			return nil, fmt.Errorf("antigravity: 找不到 orynd 自身：%w", err)
		}
		h.exe = exe
	}
	if err := os.MkdirAll(cfg.Dir, 0o700); err != nil {
		return nil, fmt.Errorf("antigravity: %w", err)
	}
	p, err := newProxy(cfg.AllowHosts, opts.Dial, h.now, h.log)
	if err != nil {
		return nil, err
	}
	h.proxy = p
	return h, nil
}

// Close 关掉出口代理并取消进行中的登录。监督器由调用方各自 Close。
func (h *Host) Close() error {
	if l := h.ActiveLogin(); l != nil {
		l.Cancel()
	}
	return h.proxy.Close()
}

// Dir 返回 antigravity 目录。
func (h *Host) Dir() string { return h.cfg.Dir }

// GeminiDir 返回 agy 的 --gemini-dir（凭据、设置与会话库都在其下）。
func (h *Host) GeminiDir() string { return filepath.Join(h.cfg.Dir, "gemini") }

// Proxy 返回出口代理（agy 唯一能连的端口；/mcp/ 交给 SetMCP 设置的 handler）。
func (h *Host) Proxy() *Proxy { return h.proxy }

func (h *Host) homeDir() string  { return filepath.Join(h.GeminiDir(), "home") }
func (h *Host) tmpDir() string   { return filepath.Join(h.GeminiDir(), "tmp") }
func (h *Host) workRoot() string { return filepath.Join(h.cfg.Dir, "work") }
func (h *Host) logDir() string   { return filepath.Join(h.cfg.Dir, "logs") }
func (h *Host) acpLog() string   { return filepath.Join(h.logDir(), "acp.log") }
func (h *Host) binDir() string   { return filepath.Join(h.cfg.Dir, "bin") }

// workKey 是 WorkDir 接受的键：会话键的十六进制摘要一类，不含路径分隔符。
var workKey = regexp.MustCompile(`^[A-Za-z0-9_-]{1,128}$`)

// WorkDir 返回 <dir>/work/<key>/，保证它是归 agy 账号所有、0700 的空目录（已有的内容清掉）。
func (h *Host) WorkDir(key string) (string, error) {
	if !workKey.MatchString(key) {
		return "", fmt.Errorf("antigravity: 工作目录键 %q 无效", key)
	}
	a, err := h.account()
	if err != nil {
		return "", err
	}
	if err := h.prepare(a); err != nil {
		return "", err
	}
	dir := filepath.Join(h.workRoot(), key)
	if err := os.RemoveAll(dir); err != nil {
		return "", fmt.Errorf("antigravity: %w", err)
	}
	if err := os.Mkdir(dir, 0o700); err != nil {
		return "", fmt.Errorf("antigravity: %w", err)
	}
	if err := a.own(dir); err != nil {
		return "", err
	}
	return dir, nil
}

// RemoveWorkDir 删掉 <dir>/work/<key>/；不存在不算错。
func (h *Host) RemoveWorkDir(key string) error {
	if !workKey.MatchString(key) {
		return fmt.Errorf("antigravity: 工作目录键 %q 无效", key)
	}
	return os.RemoveAll(filepath.Join(h.workRoot(), key))
}

// SignOut 删掉 <dir>/gemini（登录凭据、设置、会话库）与全部工作目录，并清掉额度缓存。调用前先停掉全部 agy 进程；
// 下次起进程时重新预置。
func (h *Host) SignOut() error {
	if l := h.ActiveLogin(); l != nil {
		l.Cancel()
	}
	h.quotaMu.Lock()
	h.quota, h.quotaAt = nil, time.Time{}
	h.quotaMu.Unlock()
	return errors.Join(os.RemoveAll(h.GeminiDir()), os.RemoveAll(h.workRoot()))
}

// stderrTail / acpLogTail 是 LogTail 取的 agy stderr 与 acp.log 的尾部大小。
const (
	stderrTail = 32 << 10
	acpLogTail = 16 << 10
)

// LogTail 返回 agy 父进程 stderr 与 acp.log 的尾部（设置页诊断用；登录进程的输出不在其中）。
func (h *Host) LogTail() string {
	var b strings.Builder
	if s := h.stderr.String(); s != "" {
		b.WriteString("== stderr ==\n")
		b.WriteString(s)
		if !strings.HasSuffix(s, "\n") {
			b.WriteByte('\n')
		}
	}
	if s := readTail(h.acpLog(), acpLogTail); s != "" {
		b.WriteString("== acp.log ==\n")
		b.WriteString(s)
	}
	return b.String()
}

// readTail 读文件最后至多 n 字节，从第一个完整行开始；读不到返回空串。
func readTail(path string, n int64) string {
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return ""
	}
	off := max(st.Size()-n, 0)
	buf := make([]byte, st.Size()-off)
	if _, err := f.ReadAt(buf, off); err != nil {
		return ""
	}
	if off > 0 {
		if i := bytes.IndexByte(buf, '\n'); i >= 0 {
			buf = buf[i+1:]
		}
	}
	return string(buf)
}

// tailBuffer 是只留最后 max 字节的并发安全 io.Writer（agy 的 stderr）。
type tailBuffer struct {
	mu  sync.Mutex
	max int
	buf []byte
}

func newTailBuffer(n int) *tailBuffer { return &tailBuffer{max: n} }

func (t *tailBuffer) Write(p []byte) (int, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.buf = append(t.buf, p...)
	if over := len(t.buf) - t.max; over > 0 {
		cut := over
		if i := bytes.IndexByte(t.buf[over:], '\n'); i >= 0 && i < 1024 {
			cut = over + i + 1
		}
		t.buf = append(t.buf[:0], t.buf[cut:]...)
	}
	return len(p), nil
}

func (t *tailBuffer) String() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	return string(t.buf)
}
