package onepassword

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"syscall"
	"time"
)

const (
	// runTimeout 是一次 op 调用的时限（登录要做密钥派生与网络往返）。
	runTimeout = time.Minute
	// versionTimeout 是 `op --version` 的时限。
	versionTimeout = 10 * time.Second
	// stdoutMax 是读取 op 标准输出的上限（登录项多的库，列表也在几 MiB 内）；超出算失败。
	stdoutMax = 32 << 20
	// stderrMax 是读取 op 报错的上限（超出的丢弃）。
	stderrMax = 64 << 10
	// errMax 是对外报错的字符数上限。
	errMax = 300
	// redacted 替换报错里出现的凭据。
	redacted = "[redacted]"
)

// passEnv 是从控制面环境透传给 op 的变量：只有出站代理与证书位置，不含任何密钥。
var passEnv = []string{
	"HTTPS_PROXY", "https_proxy", "HTTP_PROXY", "http_proxy", "NO_PROXY", "no_proxy", "ALL_PROXY", "all_proxy",
	"SSL_CERT_FILE", "SSL_CERT_DIR",
}

func (s *Service) homeDir() string    { return filepath.Join(s.root, "home") }
func (s *Service) configDir() string  { return filepath.Join(s.root, "config") }
func (s *Service) managedBin() string { return filepath.Join(s.root, "bin", "op") }

func isExecutable(path string) bool {
	fi, err := os.Stat(path)
	return err == nil && fi.Mode().IsRegular() && fi.Mode().Perm()&0o111 != 0
}

// resolve 返回要用的 op：数据目录里由 Oryn 安装的优先，否则找 PATH；都没有时 path 为空。
func (s *Service) resolve() (path string, managed bool) {
	if p := s.managedBin(); isExecutable(p) {
		return p, true
	}
	if p, err := exec.LookPath("op"); err == nil {
		if abs, err := filepath.Abs(p); err == nil {
			return abs, false
		}
	}
	return "", false
}

// versionCache 按路径、修改时间与大小缓存 `op --version`。
type versionCache struct {
	path    string
	mtime   time.Time
	size    int64
	version string
}

// version 返回 op 的版本号（如 `2.43.0`，与 Release.Version 同一格式）；取不到时为空。
func (s *Service) version(ctx context.Context, path string) string {
	fi, err := os.Stat(path)
	if err != nil {
		return ""
	}
	s.verMu.Lock()
	defer s.verMu.Unlock()
	if c := s.ver; c.path == path && c.mtime.Equal(fi.ModTime()) && c.size == fi.Size() {
		return c.version
	}
	v, err := s.probeVersion(ctx, path)
	if err != nil {
		v = ""
	}
	s.ver = versionCache{path: path, mtime: fi.ModTime(), size: fi.Size(), version: v}
	return v
}

func (s *Service) probeVersion(ctx context.Context, path string) (string, error) {
	ctx, cancel := context.WithTimeout(ctx, versionTimeout)
	defer cancel()
	out, err := s.run(ctx, path, opCall{}, "--version")
	if err != nil {
		return "", err
	}
	return strings.TrimPrefix(strings.TrimSpace(string(out)), "v"), nil
}

// opCall 是一次 op 调用的输入。
type opCall struct {
	// stdin 为空时 op 读到 EOF。
	stdin string
	// env 是附加的环境变量（Secret Key、会话令牌）。
	env []string
	// secrets 是要从报错里整串替换掉的值。
	secrets []string
}

// opError 是 op 以非 0 退出或没能运行；msg 已去掉凭据并截断。
type opError struct{ msg string }

func (e *opError) Error() string { return e.msg }

// baseEnv 是 op 的最小环境：私有 HOME 与配置目录，不起后台进程、不读桌面 App 设置、不走生物识别。
// 不设 OP_FORMAT：signin / account add 要输出 `export OP_SESSION_…` 行、`--otp` 要输出纯验证码，需要 JSON 的命令各自带 --format=json。
func (s *Service) baseEnv() []string {
	env := []string{
		"HOME=" + s.homeDir(),
		"PATH=/usr/local/bin:/usr/bin:/bin",
		"LANG=C.UTF-8",
		"OP_CONFIG_DIR=" + s.configDir(),
		"OP_CACHE=false",
		"OP_LOAD_DESKTOP_APP_SETTINGS=false",
		"OP_BIOMETRIC_UNLOCK_ENABLED=false",
		"NO_COLOR=1",
	}
	for _, k := range passEnv {
		if v, ok := os.LookupEnv(k); ok {
			env = append(env, k+"="+v)
		}
	}
	return env
}

// ensureDirs 建好私有 HOME 与配置目录；op 要求配置目录不能对别人可读。
func (s *Service) ensureDirs() error {
	for _, d := range []string{s.homeDir(), s.configDir()} {
		if err := os.MkdirAll(d, 0o700); err != nil {
			return err
		}
		if err := os.Chmod(d, 0o700); err != nil {
			return err
		}
	}
	return nil
}

// run 运行一次 op。参数一律由调用方写成 --flag=value 或已校验的标识符；凭据只经 stdin 与环境变量。
// 取消或超时时连同 op 起的子进程一起结束。
func (s *Service) run(ctx context.Context, bin string, c opCall, args ...string) ([]byte, error) {
	if err := s.ensureDirs(); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, runTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, args...)
	cmd.Dir = s.homeDir()
	cmd.Env = append(s.baseEnv(), c.env...)
	if c.stdin != "" {
		cmd.Stdin = strings.NewReader(c.stdin)
	}
	stdout, stderr := &capped{max: stdoutMax}, &capped{max: stderrMax}
	cmd.Stdout, cmd.Stderr = stdout, stderr
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	cmd.Cancel = func() error { return syscall.Kill(-cmd.Process.Pid, syscall.SIGKILL) }
	cmd.WaitDelay = 2 * time.Second
	err := cmd.Run()
	name := "op"
	if len(args) > 0 {
		name += " " + args[0]
	}
	if ctx.Err() != nil {
		return nil, &opError{msg: fmt.Sprintf("%s did not finish: %v", name, ctx.Err())}
	}
	if err != nil {
		var exitErr *exec.ExitError
		if !errors.As(err, &exitErr) {
			return nil, &opError{msg: sanitize(fmt.Sprintf("run %s: %v", name, err), c.secrets)}
		}
		msg := sanitize(stderr.String(), c.secrets)
		if msg == "" {
			msg = fmt.Sprintf("%s failed (%s)", name, exitErr.ProcessState)
		}
		return nil, &opError{msg: msg}
	}
	if stdout.over {
		return nil, &opError{msg: name + " printed too much output"}
	}
	return stdout.Bytes(), nil
}

var (
	ansiEscape = regexp.MustCompile(`\x1b(?:\[[0-?]*[ -/]*[@-~]|[@-Z\\-_])`)
	// logPrefix 是 op 报错行首的 `[ERROR] 2026/12/15 08:01:54 `。
	logPrefix = regexp.MustCompile(`^\[(?:ERROR|WARN|INFO)\]\s+\d{4}/\d{2}/\d{2} \d{2}:\d{2}:\d{2}\s*`)
	spaces    = regexp.MustCompile(`\s+`)
)

// sanitize 把 op 的报错整理成一行对外文字：先把出现的凭据整串替换掉，再去掉转义序列、日志前缀与配置目录提示，最后截断。
func sanitize(text string, secretVals []string) string {
	vals := make([]string, 0, len(secretVals)*2)
	for _, v := range secretVals {
		if v == "" {
			continue
		}
		vals = append(vals, v)
		// Secret Key 也可能以不带连字符的形式出现
		if d := strings.ReplaceAll(v, "-", ""); d != v && d != "" {
			vals = append(vals, d)
		}
	}
	// 长的先换：一个值是另一个的子串时不留下残段
	slices.SortFunc(vals, func(a, b string) int { return len(b) - len(a) })
	for _, v := range vals {
		text = strings.ReplaceAll(text, v, redacted)
	}
	text = ansiEscape.ReplaceAllString(text, "")
	var kept []string
	for _, line := range strings.Split(text, "\n") {
		line = strings.TrimSpace(logPrefix.ReplaceAllString(strings.TrimSpace(line), ""))
		if line == "" || strings.HasPrefix(line, "Using configuration at non-standard location") {
			continue
		}
		kept = append(kept, line)
	}
	out := spaces.ReplaceAllString(strings.Join(kept, " "), " ")
	if r := []rune(out); len(r) > errMax {
		out = string(r[:errMax]) + "…"
	}
	return out
}

// capped 是只留前 max 字节的缓冲；over 记录是否丢过内容。
type capped struct {
	bytes.Buffer
	max  int
	over bool
}

func (b *capped) Write(p []byte) (int, error) {
	room := b.max - b.Len()
	if room < len(p) {
		b.over = true
	}
	if room > 0 {
		b.Buffer.Write(p[:min(len(p), room)])
	}
	return len(p), nil
}

// session 是 `op signin` 给的会话：name 是环境变量名（OP_SESSION_…），token 只经环境变量交给 op。
type session struct{ name, token string }

var exportLine = regexp.MustCompile(`(?m)^\s*export\s+(OP_SESSION_[A-Za-z0-9_]+)="([^"\s]+)"`)

func parseSession(out []byte) (*session, bool) {
	m := exportLine.FindSubmatch(out)
	if m == nil {
		return nil, false
	}
	return &session{name: string(m[1]), token: string(m[2])}, true
}

// authMarkers 是 op 在会话失效、没登录时报错里的字样（小写比较）。
var authMarkers = []string{
	"not currently signed in", "not signed in", "session expired", "session has expired", "sign in again",
	"authentication required", "invalid session", "no accounts configured", "account is not signed in",
	"(401)", "401: ",
}

func isAuthError(err error) bool {
	var oe *opError
	if !errors.As(err, &oe) {
		return false
	}
	msg := strings.ToLower(oe.msg)
	for _, m := range authMarkers {
		if strings.Contains(msg, m) {
			return true
		}
	}
	return false
}

// notFoundMarkers 是 op 找不到登录项或保险库时报错里的字样（小写比较）。
var notFoundMarkers = []string{"isn't an item", "isn't a vault", "not found", "no item found", "isn't in vault"}

func isNotFound(err error) bool {
	var oe *opError
	if !errors.As(err, &oe) {
		return false
	}
	msg := strings.ToLower(oe.msg)
	for _, m := range notFoundMarkers {
		if strings.Contains(msg, m) {
			return true
		}
	}
	return false
}

// resetConfig 忘掉私有配置里登记过的账号（失败也继续）并清空配置目录。调用方持有 s.mu。
func (s *Service) resetConfig(ctx context.Context, bin string) {
	if bin != "" {
		_, _ = s.run(ctx, bin, opCall{}, "account", "forget", "--all")
	}
	_ = os.RemoveAll(s.configDir())
}

// addAccount 清掉旧登记后以 `op account add --signin` 登记并登录 c。调用方持有 s.mu。
func (s *Service) addAccount(ctx context.Context, bin string, c credentials) (*session, error) {
	s.resetConfig(ctx, bin)
	out, err := s.run(ctx, bin, opCall{
		stdin:   c.password + "\n",
		env:     []string{"OP_SECRET_KEY=" + c.secretKey},
		secrets: []string{c.password, c.secretKey},
	}, "account", "add", "--address="+c.address, "--email="+c.email, "--shorthand="+shorthand, "--signin")
	if err != nil {
		return nil, err
	}
	sess, ok := parseSession(out)
	if !ok {
		return nil, errors.New("op did not print a session token")
	}
	return sess, nil
}

// hasAccount 报告私有配置里是否已登记账号（`op account list` 不需要登录）。调用方持有 s.mu。
func (s *Service) hasAccount(ctx context.Context, bin string) bool {
	out, err := s.run(ctx, bin, opCall{}, "account", "list", "--format=json")
	if err != nil {
		return false
	}
	var list []json.RawMessage
	return json.Unmarshal(out, &list) == nil && len(list) > 0
}

// signin 用库里的账号登录：已登记时 `op signin`，否则（或 signin 失败时）重新 account add。失败后 signinBackoff 内
// 直接返回上次的错误。调用方持有 s.mu。
func (s *Service) signin(ctx context.Context, bin string, a account) error {
	if s.signinErr != nil && s.now().Sub(s.signinErrAt) < signinBackoff {
		return s.signinErr
	}
	err := s.signinOnce(ctx, bin, a)
	if err != nil {
		s.signinErr, s.signinErrAt = err, s.now()
		s.setFailed(err.Error())
		return err
	}
	s.signinErr = nil
	s.markSignedIn()
	return nil
}

func (s *Service) signinOnce(ctx context.Context, bin string, a account) error {
	c, err := s.open(a)
	if err != nil {
		return err
	}
	if s.hasAccount(ctx, bin) {
		out, err := s.run(ctx, bin, opCall{stdin: c.password + "\n", secrets: []string{c.password, c.secretKey}},
			"signin", "--account="+shorthand)
		if err == nil {
			if sess, ok := parseSession(out); ok {
				s.session = sess
				return nil
			}
		}
		// 登记可能已失效：下面清掉重新登记
	}
	sess, err := s.addAccount(ctx, bin, c)
	if err != nil {
		return err
	}
	s.session = sess
	return nil
}

// runSession 以当前会话运行 op；令牌只经环境变量。调用方持有 s.mu 且 s.session 非空。
func (s *Service) runSession(ctx context.Context, bin string, args ...string) ([]byte, error) {
	sess := s.session
	return s.run(ctx, bin, opCall{env: []string{sess.name + "=" + sess.token}, secrets: []string{sess.token}},
		append(args, "--account="+shorthand)...)
}

// call 以库里的账号运行需要登录的 op 命令：还没会话时先登录（含控制面重启后首次使用），会话失效时重新登录并重试一次。
// 返回的 *opError 已去掉凭据。调用方持有 s.mu。
func (s *Service) call(ctx context.Context, args ...string) ([]byte, error) {
	a, err := s.loadAccount(ctx)
	if err != nil {
		return nil, err
	}
	bin, _ := s.resolve()
	if bin == "" {
		return nil, newErr(0, CodeUnavailable, "the op CLI is not installed on the control plane")
	}
	if s.session == nil {
		if err := s.signin(ctx, bin, a); err != nil {
			return nil, signinUnavailable(err)
		}
	}
	out, err := s.runSession(ctx, bin, args...)
	if err != nil && isAuthError(err) {
		s.session = nil
		if err := s.signin(ctx, bin, a); err != nil {
			return nil, signinUnavailable(err)
		}
		out, err = s.runSession(ctx, bin, args...)
	}
	return out, err
}

func signinUnavailable(err error) error {
	return newErr(0, CodeUnavailable, "cannot sign in to 1Password: "+err.Error())
}
