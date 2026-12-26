package orbdrt

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/Lynricsy/Oryn/internal/agentcfg"
	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/link"
	"github.com/Lynricsy/Oryn/internal/orbsock"
)

// runner 形态（M11b 计划 7.2）：用户自己的机器以 `orbd run --runner --dir <目录> …` 主动接入，线程直接跑在
// 声明的目录里。runner 完全信任控制面（能以本用户身份执行任意命令），但控制面的密钥不来这里。M21 起 agent 是 orbd
// 下载校验的 Oryn Core（~/.oryn/core/<tag>/omp），以独立的配置根 ~/.oryn/omp（PI_CONFIG_DIR）运行、屏蔽用户级发现源，
// 配置由控制面经 omphome.apply 下发（只有占位符，密钥由常驻 egress 注入；控制面对 runner 只放行模型中转与记忆）；
// SSH 网关照 orb 接入，但不碰用户的 ~/.ssh。不改 git 配置；只写自带的扩展（orbd 自己的目录）与 runner 版 oryn-library
// 技能（自己的 agent 目录），并监听只认 artifact.call 与 library.put 的 runner.sock；本机 API 只看得到线程的工作目录
// （X-Oryn-Workdir）。

// RunnerTokenPrefix 是 runner 令牌的前缀。
const RunnerTokenPrefix = "ort_"

// WorkdirHeader 是控制面转给 runner 本机 API 的线程工作目录（runner 形态必填）。
const WorkdirHeader = "X-Oryn-Workdir"

// ctl 错误码（M11b；config_pending 为 M21）。
const (
	CodeNotSupported  = "not_supported"
	CodeDirNotServed  = "dir_not_served"
	CodeWorktreeDirty = "worktree_dirty"
	// CodeConfigPending：runner 还没收到首个 omphome.apply，拒绝 agent.start（控制面在 hello 后、ready 前先下发）。
	CodeConfigPending = "config_pending"
)

// whoamiTimeout 是启动时 GET /orb/v1/whoami 的上限。
const whoamiTimeout = 20 * time.Second

// RunnerConfig 是 runner 形态的配置（`orbd run --runner` 的参数）。
type RunnerConfig struct {
	// Dirs 是 --dir 声明的目录；New 解析符号链接后存绝对路径（必须存在且是目录）。
	Dirs []string
	// Terminal 为真时上报 terminal 特性（终端面板可用）。
	Terminal bool
	// AnyDir 为真时服务任意绝对目录（上报 any-dir 特性）；Dirs 为空时 hello 声明的目录取 $HOME。
	AnyDir bool
	// Managed 为真时 runner 由桌面 App 托管：令牌被拒（401）即停止全部 agent 并让 Run 返回 link.ErrUnauthorized，
	// 不再无限重连。
	Managed bool
}

// RunnerOptions 是 `orbd run --runner` 的命令行参数。
type RunnerOptions struct {
	Dirs     []string
	Terminal bool
	AnyDir   bool
	Managed  bool
	// TokenFile 是 ORYN_RUNNER_TOKEN 缺省时读取令牌的文件（空 = $HOME/.config/oryn/runner.token）。
	TokenFile string
}

// runnerUnsupported 是 runner 形态回 not_supported 的 ctl 方法（runner 没有 setup / 快照 / 受管服务 / 桌面，
// 也不由控制面关机）。
var runnerUnsupported = map[string]bool{
	string(apigen.MethodSetupRun):          true,
	string(apigen.MethodResumeRun):         true,
	string(apigen.MethodLinkedApply):       true,
	string(apigen.MethodProjectScriptsGet): true,
	string(apigen.MethodProjectScriptsSet): true,
	string(apigen.MethodSnapshotPrepare):   true,
	string(apigen.MethodShutdown):          true,
	string(apigen.MethodPortalConfigure):   true,
	string(apigen.MethodProfileMode):       true,
	string(apigen.MethodDesktopProxy):      true,
}

// RunnerConfigFromEnv 读取 runner 形态的配置：ORYN_URL 必填；令牌取 ORYN_RUNNER_TOKEN，否则读令牌文件，
// 必须以 ort_ 开头。orb id 不在这里取得（New 经 whoami）。ORYN_AGENT_BIN 只供开发与测试，缺省时 New 下载 Core。
func RunnerConfigFromEnv(version string, opts RunnerOptions) (Config, error) {
	cfg := Config{
		URL:      os.Getenv("ORYN_URL"),
		AgentBin: os.Getenv("ORYN_AGENT_BIN"),
		// ORYN_EGRESS_ADDR 覆盖常驻出站通道的监听地址（缺省 127.0.0.1:7811；只能是回环地址，见 checkRunnerEgressAddr；
		// 端口被占用时启动失败）。下发的 models.yml 随之改写到这个地址。
		EgressAddr: os.Getenv("ORYN_EGRESS_ADDR"),
		Version:    version,
		OrbCAPEM:   os.Getenv("ORYN_ORB_CA_PEM"),
		Runner:     &RunnerConfig{Dirs: opts.Dirs, Terminal: opts.Terminal, AnyDir: opts.AnyDir, Managed: opts.Managed},
	}
	if cfg.URL == "" {
		return cfg, errors.New("missing environment: ORYN_URL")
	}
	if len(opts.Dirs) == 0 && !opts.AnyDir {
		return cfg, errors.New("at least one --dir (or --any-dir) is required")
	}
	tok, err := runnerToken(opts.TokenFile)
	if err != nil {
		return cfg, err
	}
	cfg.Token = tok
	if p := os.Getenv("ORYN_ORBD_REQUEST_LOG"); p != "" {
		cfg.OnLocalRequest = requestLogger(p)
	}
	return cfg, nil
}

// runnerToken 取 runner 令牌：ORYN_RUNNER_TOKEN 优先，否则读 tokenFile（缺省 $HOME/.config/oryn/runner.token）。
func runnerToken(tokenFile string) (string, error) {
	tok := strings.TrimSpace(os.Getenv("ORYN_RUNNER_TOKEN"))
	if tok == "" {
		if tokenFile == "" {
			home, err := os.UserHomeDir()
			if err != nil {
				return "", fmt.Errorf("resolve $HOME: %w", err)
			}
			tokenFile = filepath.Join(home, ".config", "oryn", "runner.token")
		}
		b, err := os.ReadFile(tokenFile)
		if err != nil {
			return "", fmt.Errorf("no runner token: set ORYN_RUNNER_TOKEN or write it to %s (%w)", tokenFile, err)
		}
		tok = strings.TrimSpace(string(b))
	}
	if !strings.HasPrefix(tok, RunnerTokenPrefix) {
		return "", fmt.Errorf("the runner token must start with %q", RunnerTokenPrefix)
	}
	return tok, nil
}

// checkRunnerEgressAddr 要求 runner 的出站通道监听回环地址（127.0.0.0/8 或 ::1，带端口）：模型中转与记忆只给本机的
// agent 用，不能开到其它网卡上；下发的 models.yml 也按这个地址改写（见 runnerModelsContent）。
func checkRunnerEgressAddr(addr string) error {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return fmt.Errorf("ORYN_EGRESS_ADDR %q: %w", addr, err)
	}
	if ip := net.ParseIP(host); ip == nil || !ip.IsLoopback() {
		return fmt.Errorf("ORYN_EGRESS_ADDR %q must be a loopback address with a port (127.0.0.0/8 or [::1])", addr)
	}
	return nil
}

// runnerModelsContent 是 runner 上 omp-home 文件 path 实际写入的内容：控制面按默认出站地址（agentcfg.EgressAddr）渲染
// models.yml 的模型 baseUrl（http://<地址>/llm/<路由>…），runner 经 ORYN_EGRESS_ADDR 改了监听地址时把这一确切前缀
// 改写为实际地址，其余内容与其它文件原样返回。
func (r *Runtime) runnerModelsContent(path string, data []byte) []byte {
	if r.runner == nil || path != agentcfg.ModelsFile {
		return data
	}
	addr := r.EgressAddr()
	if addr == agentcfg.EgressAddr {
		return data
	}
	return bytes.ReplaceAll(data, []byte("http://"+agentcfg.EgressAddr+"/llm/"), []byte("http://"+addr+"/llm/"))
}

// plainRemoteURL 报告 u 是否为明文（http / ws）且主机不是回环地址。
func plainRemoteURL(u string) bool {
	pu, err := url.Parse(u)
	if err != nil || (pu.Scheme != "http" && pu.Scheme != "ws") {
		return false
	}
	host := pu.Hostname()
	if host == "localhost" {
		return false
	}
	ip := net.ParseIP(host)
	return ip == nil || !ip.IsLoopback()
}

// whoami 以 runner 令牌请求 GET <url>/orb/v1/whoami 得到自己的 orb id；hc 与 link 拨号是同一个
// （钉死 ORYN_ORB_CA_PEM 的）client，nil = http.DefaultClient。
func whoami(ctx context.Context, hc *http.Client, base, token string) (apigen.OrbWhoami, error) {
	var who apigen.OrbWhoami
	switch {
	case strings.HasPrefix(base, "ws://"):
		base = "http://" + strings.TrimPrefix(base, "ws://")
	case strings.HasPrefix(base, "wss://"):
		base = "https://" + strings.TrimPrefix(base, "wss://")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(base, "/")+"/orb/v1/whoami", nil)
	if err != nil {
		return who, fmt.Errorf("whoami: %w", err)
	}
	req.Header.Set("Authorization", "Bearer "+token)
	if hc == nil {
		hc = http.DefaultClient
	}
	resp, err := hc.Do(req)
	if err != nil {
		return who, fmt.Errorf("whoami: %w", err)
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 64<<10))
	switch {
	case resp.StatusCode == http.StatusUnauthorized:
		return who, fmt.Errorf("whoami: the runner token was rejected (unknown or revoked): %w", link.ErrUnauthorized)
	case resp.StatusCode != http.StatusOK:
		return who, fmt.Errorf("whoami: unexpected status %s: %s", resp.Status, strings.TrimSpace(string(body)))
	}
	if err := json.Unmarshal(body, &who); err != nil {
		return who, fmt.Errorf("whoami: decode: %w", err)
	}
	if who.OrbID == "" {
		return who, errors.New("whoami: empty orbId")
	}
	if who.Kind != apigen.OrbKindRunner {
		return who, fmt.Errorf("whoami: the token belongs to a %q, not a runner", who.Kind)
	}
	return who, nil
}

// runnerState 是 runner 形态的运行时状态。
type runnerState struct {
	dirs     []string // 声明的目录（EvalSymlinks 后的绝对路径，去重，按声明顺序）
	terminal bool
	// anyDir：任意已存在部分可解析的绝对路径都可服务（--any-dir）；managed：由桌面 App 托管（--managed）。
	anyDir   bool
	managed  bool
	lock     *os.File
	unlockMu sync.Once

	// wtMu 串行化 worktree.add / worktree.remove（目录与分支名的探测和创建之间不能被插队）。
	wtMu sync.Mutex
	wt   *worktreeStore
}

// newRunnerState 校验并解析声明的目录、对 $HOME/.oryn/orbd/runner.lock 取 flock（同一用户第二个实例报错），
// 读取 worktree 登记。--any-dir 且没有 --dir 时声明的目录取 $HOME（hello 里列出的起点）。
func newRunnerState(home string, cfg *RunnerConfig) (*runnerState, error) {
	in := cfg.Dirs
	if len(in) == 0 && cfg.AnyDir {
		in = []string{home}
	}
	dirs, err := resolveRunnerDirs(in)
	if err != nil {
		return nil, err
	}
	lock, err := lockRunner(filepath.Join(home, ".oryn", "orbd", "runner.lock"))
	if err != nil {
		return nil, err
	}
	return &runnerState{
		dirs:     dirs,
		terminal: cfg.Terminal,
		anyDir:   cfg.AnyDir,
		managed:  cfg.Managed,
		lock:     lock,
		wt:       loadWorktrees(filepath.Join(home, ".oryn", "orbd", "worktrees.json")),
	}, nil
}

func (s *runnerState) unlock() {
	s.unlockMu.Do(func() { _ = s.lock.Close() }) // 关闭即释放 flock
}

// resolveRunnerDirs 要求每个目录存在且是目录，返回 EvalSymlinks 之后的绝对路径（去重）。
func resolveRunnerDirs(in []string) ([]string, error) {
	if len(in) == 0 {
		return nil, errors.New("runner: at least one --dir is required")
	}
	var out []string
	seen := map[string]bool{}
	for _, d := range in {
		abs, err := filepath.Abs(d)
		if err != nil {
			return nil, fmt.Errorf("--dir %s: %w", d, err)
		}
		real, err := filepath.EvalSymlinks(abs)
		if err != nil {
			return nil, fmt.Errorf("--dir %s: %w", d, err)
		}
		st, err := os.Stat(real)
		if err != nil {
			return nil, fmt.Errorf("--dir %s: %w", d, err)
		}
		if !st.IsDir() {
			return nil, fmt.Errorf("--dir %s: not a directory", d)
		}
		if !seen[real] {
			seen[real] = true
			out = append(out, real)
		}
	}
	return out, nil
}

// lockRunner 以不等待的排他锁（Unix flock、Windows LockFileEx）锁住 path；已被另一个实例锁住时报错。
func lockRunner(path string) (*os.File, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return nil, err
	}
	if busy, err := lockFile(f); err != nil || busy {
		_ = f.Close()
		if busy {
			return nil, fmt.Errorf("another orbd runner of this user is already running (%s is locked)", path)
		}
		return nil, fmt.Errorf("lock %s: %w", path, err)
	}
	return f, nil
}

// allowedRoots 返回 runner 可服务的根：声明的目录与已登记的 worktree。
func (r *Runtime) allowedRoots() []string {
	return append(append([]string(nil), r.runner.dirs...), r.runner.wt.dirs()...)
}

// allowed 报告绝对路径 p（解析已存在部分的符号链接后）是否等于或位于某个声明的目录或已登记的 worktree 之下
// （--any-dir 时任意绝对路径都可以），并返回解析后的路径。orb 形态恒为 false。
func (r *Runtime) allowed(p string) (string, bool) {
	if r.runner == nil || !filepath.IsAbs(p) || strings.ContainsRune(p, 0) {
		return "", false
	}
	real, err := evalExisting(filepath.Clean(p))
	if err != nil {
		return "", false
	}
	if r.runner.anyDir {
		return real, true
	}
	for _, root := range r.allowedRoots() {
		if within(real, root) {
			return real, true
		}
	}
	return "", false
}

// scope 返回一次本机 API 请求可见的范围：root 是路径范围的根（已展开符号链接，本次请求内固定不变，见 relTo），
// workdir 是缺省工作目录（git 面板的缺省根、不可删除的目录）。orb 形态为 (真实 $HOME, 最近一次 setup 的
// 工作目录)，请求带了可采用的 X-Oryn-Workdir（box 上的线程，M23；见 headerWorkdir）时工作目录换成它；
// runner 形态取请求头 X-Oryn-Workdir（缺失 400 workdir_required，不在声明的目录或已登记的
// worktree 之内 403 dir_not_served），两者都是 allowed 解析出的真实路径：请求进行中工作目录被换成指向别处
// 的链接，也不会把范围跟着带过去。
func (r *Runtime) scope(req *http.Request) (root, workdir string, err error) {
	if r.runner == nil {
		home, err := filepath.EvalSymlinks(r.home)
		if err != nil {
			return "", "", err
		}
		if abs, _, ok := r.headerWorkdir(req); ok {
			return home, abs, nil
		}
		return home, r.currentWorkdir(), nil
	}
	wd := req.Header.Get(WorkdirHeader)
	if wd == "" {
		return "", "", errf(http.StatusBadRequest, "workdir_required", "%s is required on a runner", WorkdirHeader)
	}
	real, ok := r.allowed(wd)
	if !ok {
		return "", "", errf(http.StatusForbidden, CodeDirNotServed, "%q is not inside a directory served by this runner", wd)
	}
	return real, real, nil
}

// headerWorkdir 解析 orb 形态请求里的 X-Oryn-Workdir（控制面为有 cwd 的线程带上，M23 box 线程是
// `~/apps/<app>/current[/<root>]`）：given 表示请求带了这个头；ok 表示采用——展开后存在、是目录、跟随符号链接后
// 落在真实 $HOME 之下。abs 是词法路径（保留 `current` 这一段：文件面板的根不随 release 目录变）。
func (r *Runtime) headerWorkdir(req *http.Request) (abs string, given, ok bool) {
	v := req.Header.Get(WorkdirHeader)
	if v == "" {
		return "", false, false
	}
	if strings.ContainsRune(v, 0) {
		return "", true, false
	}
	abs = r.resolvePath(v)
	real, err := evalExisting(abs)
	if err != nil {
		return "", true, false
	}
	if st, err := os.Stat(real); err != nil || !st.IsDir() {
		return "", true, false
	}
	home, err := filepath.EvalSymlinks(r.home)
	if err != nil || !within(real, home) {
		return "", true, false
	}
	return abs, true, true
}

// threadsDir 是会话目录的父目录（$HOME/.oryn/threads）。
func (r *Runtime) threadsDir() string { return filepath.Join(r.home, ".oryn", "threads") }

// underThreads 解析路径并要求它（跟随已存在部分的符号链接后）严格位于 $HOME/.oryn/threads 之下；
// runner 形态的 sessionDir、fs.copyTree、fs.move 只能动这里。
func (r *Runtime) underThreads(p string) (string, error) {
	if strings.TrimSpace(p) == "" {
		return "", errors.New("empty path")
	}
	abs := r.resolvePath(p)
	real, err := evalExisting(abs)
	if err != nil {
		return "", err
	}
	base, err := filepath.EvalSymlinks(r.threadsDir())
	if err != nil {
		return "", err
	}
	if !within(real, base) || real == base {
		return "", fmt.Errorf("path %q is outside $HOME/.oryn/threads", p)
	}
	return abs, nil
}

// runnerFeatures 是 runner 的 hello 特性：fs、attachments、metrics、memory、omphome-apply；PATH 里有 git 时加 git，
// --terminal 时加 terminal，SSH 网关端口监听成功时加 ssh，--any-dir 时加 any-dir。
func (r *Runtime) runnerFeatures() []string {
	features := []string{"fs", "attachments", "metrics", "memory", "omphome-apply", "browser-relay", "entries-flush"}
	if _, err := r.bins.look("git"); err == nil {
		features = append(features, "git")
	}
	if r.runner.terminal {
		features = append(features, "terminal")
	}
	if r.sshLn != nil {
		features = append(features, "ssh")
	}
	if r.runner.anyDir {
		features = append(features, "any-dir")
	}
	return features
}

// runnerInfo 是 hello 的 runner 附加信息：主机名与声明的目录（git = 目录本身含 .git）。
func (r *Runtime) runnerInfo() *apigen.LinkRunnerInfo {
	host, _ := os.Hostname()
	dirs := make([]apigen.RunnerDir, 0, len(r.runner.dirs))
	for _, d := range r.runner.dirs {
		_, err := os.Lstat(filepath.Join(d, ".git"))
		dirs = append(dirs, apigen.RunnerDir{Path: wirePath(d), Name: filepath.Base(d), Git: err == nil})
	}
	return &apigen.LinkRunnerInfo{Hostname: host, Dirs: dirs}
}

// serveRunnerSocket 在 runner.sock（0600）上服务到 ctx 结束，只认 artifact.call（M14，runner 上 agent 的 artifact
// 工具经它转给控制面）、library.put（M21，oryn_library_put 工具，只收线程工作目录内的文件）与 refs.list（M51，list_refs
// 工具）以及本线程工作目录的快照屏障，其余方法回 method_not_found；监听失败只记日志（不影响 runner 其它功能）。
func (r *Runtime) serveRunnerSocket(ctx context.Context) {
	path := orbsock.RunnerPath(r.home)
	ln, err := orbsock.Listen(path)
	if err != nil {
		r.log.Warn("runner artifact socket unavailable", "path", path, "err", err)
		return
	}
	orbsock.Serve(ctx, ln, func(ctx context.Context, method string, params json.RawMessage, _ *orbsock.Responder) (any, error) {
		switch method {
		case orbsock.MethodSnapshotResumed:
			return r.snapshotResumed(ctx, params)
		case orbsock.MethodSnapshotCapture, orbsock.MethodSnapshotConfirm:
			return r.snapshotCall(ctx, method, params)
		case orbsock.MethodArtifactCall:
			return r.artifactCall(ctx, params)
		case orbsock.MethodLibraryPut:
			return r.libraryPut(ctx, params)
		case orbsock.MethodRefsList:
			res, _, err := r.handleThreadSock(ctx, method, params)
			return res, err
		}
		return nil, orbsock.Errorf(orbsock.CodeMethodNotFound, "unknown method %q", method)
	})
	_ = os.Remove(path)
}
