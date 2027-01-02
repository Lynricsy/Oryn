// Package orbdrt 是 orbd（orb 内守护进程）的运行时（计划 C2 / C4 / H3.3 / H4 / H6.1）：
// 维持到控制面的出站 link、服务 ctl 请求、监督每线程的 omp 进程、tail 会话 JSONL、
// 执行 setup / resume、提供本机 egress 代理入口并上报指标。M11b 起另有 runner 形态（Config.Runner，见 runner.go）。
//
// 本包中所有计划里写作 `/home/user/…` 的路径一律以 $HOME（Config.Home）为根。
package orbdrt

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"math/rand/v2"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Lynricsy/Oryn/core"
	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/fsarchive"
	"github.com/Lynricsy/Oryn/internal/link"
	"github.com/Lynricsy/Oryn/internal/orbsock"
	"github.com/Lynricsy/Oryn/schema"
)

// 计划中固定的默认值。
const (
	DefaultEgressAddr      = "127.0.0.1:7811"
	DefaultSSHAddr         = "127.0.0.1:7823" // M18：orb 内 SSH 网关的回环端口；不能与桌面 CDP 前门（DefaultDesktopCDPAddr）同端口
	DefaultMetricsInterval = 15 * time.Second
	DefaultPollInterval    = 2 * time.Second
	// DefaultReconcileInterval 是 tailer 在 fsnotify 正常时的全量核对间隔（变化本身靠事件驱动）。
	DefaultReconcileInterval = time.Minute
	// DefaultStopGrace 是 SIGTERM / shutdown 时等待 omp 退出的默认时长（C4 第 6 步）。
	DefaultStopGrace = 20 * time.Second

	backoffMin = 500 * time.Millisecond
	backoffMax = 15 * time.Second
)

// Config 是 orbd 运行时配置。
type Config struct {
	URL   string // ORYN_URL：控制面基础地址
	OrbID string // ORYN_ORB_ID
	Token string // ORYN_ORB_TOKEN（oot_…）

	Home       string // 默认 $HOME
	AgentBin   string // 默认 ORYN_AGENT_BIN；再缺省时 orb 为 "omp"，runner 为下载校验后的 Oryn Core（M21，见 corefetch.go）
	EgressAddr string // 默认 127.0.0.1:7811；测试用 127.0.0.1:0
	// EgressListener 非 nil 时就是 egress 的监听（New 不再自己监听 EgressAddr）：协调宿主在施加沙箱之前建好它，
	// 沙箱内因此不需要任何 bind 权限（M9 L3）。
	EgressListener net.Listener
	// SSHAddr 是 orb 内 SSH 网关的监听地址（M18），默认 127.0.0.1:7823；测试用 127.0.0.1:0。
	SSHAddr string
	// SSHListener 非 nil 时就是 SSH 网关的监听（测试注入）。
	SSHListener net.Listener
	Version     string // orbd 版本（hello.orbdVersion）

	MetricsInterval time.Duration // 默认 15s
	// PollInterval 是 tailer 在 fsnotify 不可用或有目录没能监视时的轮询间隔，以及同步失败后的重试间隔，默认 2s。
	PollInterval time.Duration
	// ReconcileInterval 是 tailer 在 fsnotify 正常时的全量核对间隔，默认 1 分钟（agent 停止后再放大 tailIdleFactor 倍）。
	ReconcileInterval time.Duration
	// RestartDelays 是 agent 崩溃后的重启间隔，默认 1s/2s/4s（长度即最大重启次数）。
	RestartDelays []time.Duration
	// InitTimeout 是等待 `ready` 与每个初始化命令应答的上限，默认 60s。
	InitTimeout time.Duration
	// StallLimit 是启动一直被拖住（startStalled）时最多重试多久，默认 30 分钟：实测最长的磁盘停顿约 70 秒，更久多半是别的原因，要让主人看到。
	StallLimit time.Duration
	// ResumeWait 是 setup.run / resume.run 等待 resume 脚本的时长，超出后转入后台，默认 10s。
	ResumeWait time.Duration

	// 指标数据源（测试可替换）：默认 /sys/fs/cgroup、/sys/class/net/eth0、/proc/meminfo、/。
	CgroupDir string
	NetDir    string
	MemInfo   string
	DiskPath  string

	// OnLocalRequest 仅供测试：本机 API（fs 流上的 HTTP）收到的每个请求在路由之前交给它（e2e 断言到达 orbd 的请求头）。
	// ConfigFromEnv 在设置了 ORYN_ORBD_REQUEST_LOG=<文件> 时把它设为「每个请求追加一行 JSON」（process 驱动的子进程 orbd 用）。
	OnLocalRequest func(*http.Request)

	// 受管服务的测试钩子（生产为零值）：ServiceBackoff 是第 n 次（从 1 起）连续短命退出后的重启等待
	// （缺省 1s/2s/4s/8s/16s/30s）；ServiceProbeInterval 是就绪探测间隔（缺省 500ms，慢速探测按它的
	// 倍数缩放）；ServiceUnhealthyAfter 是多久没就绪就标 unhealthy（缺省 60s）；OnServiceStatus 在每次服务状态变化时同步回调。
	ServiceBackoff        func(n int) time.Duration
	ServiceProbeInterval  time.Duration
	ServiceUnhealthyAfter time.Duration
	OnServiceStatus       func(apigen.OrbService)

	// 桌面（M8）：Desktop 为真且找得到 Xvnc、openbox、chromium 时启用（ConfigFromEnv 读 ORYN_DESKTOP=1）。
	// DesktopCDPAddr 是 CDP 前门的监听地址（默认 127.0.0.1:7822，ORYN_DESKTOP_CDP_ADDR 覆盖，测试用 127.0.0.1:0）。
	Desktop        bool
	DesktopCDPAddr string
	// 桌面的测试钩子（生产为零值）：OnDesktopState 在每次桌面状态变化时同步回调；DesktopBackoff 是显示栈
	// 第 n 次（从 1 起）连续失败后的重启等待（缺省 1s/2s/4s/8s/16s/30s）；DesktopTmpDir 是启动 Xvnc 前清理
	// X 锁与 X socket 的目录（缺省 /tmp；在宿主机上跑 e2e 时用 ORYN_DESKTOP_X11_TMPDIR 指向临时目录，
	// 免得删掉宿主机自己的 :1 显示的锁）。
	OnDesktopState func(apigen.LinkCtlDesktopStateParams)
	DesktopBackoff func(n int) time.Duration
	DesktopTmpDir  string
	// DesktopUserNS 报告能否建立 user namespace（决定 Chromium 是否加 --no-sandbox）；nil = 真实探测
	// （userNamespacesUsable）。测试用它固定结果。
	DesktopUserNS func() bool
	// DesktopControlTimings 覆盖桌面控制的三个时限（测试用；nil = 生产缺省，见 deskcontrol.go）。
	DesktopControlTimings *DeskControlTimings
	// DesktopWM 按 X 显示的 unix 套接字路径创建窗口管理器客户端（测试钩子；nil = xgb 实现 newXWM，见 deskwin.go）。
	DesktopWM func(sock string) wmClient
	// DesktopDevtoolsPort 选桌面 Chromium 的 --remote-debugging-port（测试钩子；nil = devtoolsPortArg 取空闲端口）。
	DesktopDevtoolsPort func() (int, error)

	// Coordinator 为真时以协调宿主的受限模式运行（M9，见 coordinator.go）：不要求 URL / Token，
	// link 只经 Connect 建立且不重连，只服务 setup.run / resume.run / agent.start / agent.stop / shutdown。
	Coordinator bool
	// Connect 非 nil 时取代 link.Dial 建立 link；返回 ErrNoRedial 表示不能再建，Run 随之返回。
	Connect func(ctx context.Context) (*link.Session, error)
	// ThreadPollInterval 是 orbd.sock 的 thread.wait 轮询 thread.get 的间隔，默认 2s（测试可调小）。
	ThreadPollInterval time.Duration

	// NestedDocker 为真时由 orbd 监督 orb 内的 dockerd（M11a 4.3；ConfigFromEnv 读 ORYN_NESTED_DOCKER=1）。
	// DockerdBackoff 是 dockerd 第 n 次（从 1 起）连续失败后的重启等待（缺省 1s 起翻倍、上限 30s；测试钩子）。
	NestedDocker   bool
	DockerdBackoff func(n int) time.Duration
	// DockerdReadyTimeout 是 setup / resume 等 dockerd API 就绪的上限（缺省 2 分钟）；DockerdProbeInterval 是
	// `docker info` 探测的起始间隔（缺省 500ms，失败后翻倍、上限 5s）。OnDockerdWait 仅供测试：setup / resume
	// 开始等待 dockerd 就绪时同步回调（就绪后不等待则不回调）。
	DockerdReadyTimeout  time.Duration
	DockerdProbeInterval time.Duration
	OnDockerdWait        func()

	// OrbCAPEM 是 link 的 TLS CA（PEM，ConfigFromEnv 读 ORYN_ORB_CA_PEM；只含空白视同未给）。非空时对 URL 的
	// 一切 HTTPS 请求只信任这里的证书（不合并系统根）；为空且 URL 为 https 时用系统根（反代场景）。
	// 解析失败时 New 返回错误。
	OrbCAPEM string
	// LinkVia 是拨 URL 时底层连接的走法（M30，ConfigFromEnv 读 ORYN_LINK_VIA）：`unix:<绝对路径>` 或 `vsock:<端口>`；
	// 空 = 按 URL 直连。无法解析时 New 返回错误。
	LinkVia string
	// Sandbox 为真时以 Agent 沙箱的精简模式运行（M30，ConfigFromEnv 读 ORYN_SANDBOX=1）：只服务控制面的 fs 流
	// （`/fs/*` 与 `/sandbox/*`）与 shutdown；不开 egress、orbd.sock、SSH 网关、桌面、box 与受管服务的上报。
	Sandbox bool
	// Keeper 为真时只做工作区保存（见 keeper.go）：同样是精简模式，本机 API 只有 /workspace/*。
	Keeper bool
	// HomeOnly 为真时保存与恢复只涉及 $HOME，且不起 root 助手进程（ORYN_HOME_ONLY=1，process 驱动）。
	HomeOnly bool

	// Runner 非 nil 时以 runner 形态运行（M11b，`orbd run --runner`，见 runner.go）：用户自己的机器与真实 $HOME，
	// 只服务声明的目录；不开 orbd.sock / 受管服务 / 桌面，不写技能。OrbID 为空时 New 经 whoami 取得。
	Runner *RunnerConfig
	// ProcStat 是 /proc 指标源读取的 CPU 计数文件（默认 /proc/stat；测试可替换）。
	ProcStat string
	// 客户端浏览器中继（M27）的测试钩子（生产为零值）：覆盖子进程启动与流断开后的空闲回收宽限期。
	BrowserRelayStart     func(ctx context.Context, port int, token string) (stop func(), err error)
	BrowserRelayIdleGrace time.Duration
	// ComputerIdleExit 是工具执行器（M19 助手的电脑）没有调用后停掉进程的时长，默认 DefaultComputerIdleExit（测试可调小）。
	ComputerIdleExit time.Duration

	// 桌面 Chromium 的出口转发器（M36，browserproxy.go）：只在普通 orb 上运行（协调宿主、runner、沙箱没有）。
	// BrowserProxyAddr 是监听地址（默认 127.0.0.1:7824，ORYN_BROWSER_PROXY_ADDR 覆盖，测试用 127.0.0.1:0）；
	// BrowserPolicyPath 是 Chromium 受管策略（默认 /etc/chromium/policies/managed/oryn.json），指向转发器时 hello 才带
	// browser-proxy；ProcRoot 是来源归属读取的 procfs（默认 /proc，测试注入假目录）。
	BrowserProxyAddr  string
	BrowserPolicyPath string
	ProcRoot          string
}

// ConfigFromEnv 从环境变量读取 orbd 配置。ORYN_ORB_TOKEN 可缺省：$HOME/.oryn/orb-token 存在时以它为准
// （控制面每次 spawn 轮换令牌，已存在的容器由 provider 写入该文件并发 SIGHUP）。
func ConfigFromEnv(version string) (Config, error) {
	cfg := Config{
		URL:      os.Getenv("ORYN_URL"),
		OrbID:    os.Getenv("ORYN_ORB_ID"),
		Token:    os.Getenv("ORYN_ORB_TOKEN"),
		AgentBin: os.Getenv("ORYN_AGENT_BIN"),
		// ORYN_EGRESS_ADDR 仅供测试：同一主机上并行多个 process 驱动的 orbd 时设 127.0.0.1:0
		// （git 的 `http.<url>.proxy` 按实际端口写；控制面下发的 models.yml 仍指向固定的 7811）。
		EgressAddr: os.Getenv("ORYN_EGRESS_ADDR"),
		// ORYN_SSH_ADDR 同样仅供测试（同机并行多个 orbd）。
		SSHAddr: os.Getenv("ORYN_SSH_ADDR"),
		// ORYN_BROWSER_PROXY_ADDR 同理（M36 出口转发器）。
		BrowserProxyAddr: os.Getenv("ORYN_BROWSER_PROXY_ADDR"),
		Version:          version,
	}
	var missing []string
	for k, v := range map[string]string{"ORYN_URL": cfg.URL, "ORYN_ORB_ID": cfg.OrbID} {
		if v == "" {
			missing = append(missing, k)
		}
	}
	if cfg.Token == "" {
		if home, err := os.UserHomeDir(); err != nil || readTokenFile(home) == "" {
			missing = append(missing, "ORYN_ORB_TOKEN (or $HOME/.oryn/orb-token)")
		}
	}
	if len(missing) > 0 {
		return cfg, fmt.Errorf("missing environment: %s", strings.Join(missing, ", "))
	}
	if p := os.Getenv("ORYN_ORBD_REQUEST_LOG"); p != "" {
		cfg.OnLocalRequest = requestLogger(p)
	}
	cfg.Desktop = os.Getenv("ORYN_DESKTOP") == "1"
	cfg.DesktopCDPAddr = os.Getenv("ORYN_DESKTOP_CDP_ADDR")
	cfg.DesktopTmpDir = os.Getenv("ORYN_DESKTOP_X11_TMPDIR")
	cfg.NestedDocker = os.Getenv("ORYN_NESTED_DOCKER") == "1"
	cfg.OrbCAPEM = os.Getenv("ORYN_ORB_CA_PEM")
	cfg.LinkVia = os.Getenv("ORYN_LINK_VIA")
	cfg.Sandbox = os.Getenv("ORYN_SANDBOX") == "1"
	cfg.Keeper = os.Getenv(keeperEnv) != ""
	// process 驱动的 orb 没有自己的根文件系统：保存工作区时只收 $HOME
	cfg.HomeOnly = os.Getenv("ORYN_HOME_ONLY") == "1"
	return cfg, nil
}

// TokenFile 返回令牌文件路径（契约 §3：每次拨号前优先读取）。
func TokenFile(home string) string { return filepath.Join(home, ".oryn", "orb-token") }

// readTokenFile 读取令牌文件并去掉首尾空白；不存在或为空时返回空串。
func readTokenFile(home string) string {
	b, err := os.ReadFile(TokenFile(home))
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(b))
}

// dialToken 返回本次拨号使用的令牌：令牌文件优先，缺省时用环境变量给出的令牌。
// runner 形态只用 runner 令牌（$HOME/.oryn/orb-token 属于 orb，不在用户机器上生效）。
func (r *Runtime) dialToken() string {
	if r.runner != nil {
		return r.cfg.Token
	}
	if tok := readTokenFile(r.home); tok != "" {
		return tok
	}
	return r.cfg.Token
}

// Runtime 是一个 orbd 实例。
type Runtime struct {
	cfg          Config
	home         string
	agentVersion string
	log          *slog.Logger
	// boot 是本 orbd 进程启动时生成的随机标识（16 位十六进制）：agent 流的进程代 proc = boot.epoch（见 internal/agentlink）。
	boot     string
	egressLn net.Listener
	// sshLn 是 SSH 网关的本机监听（M18；M21 起 runner 也有）；协调宿主或监听失败时为 nil。
	sshLn net.Listener
	// projPending 是 runner 上正在启动、已选定项目层目录但尚未被 agent 引用的目录计数（M21，runnerproject.go）；
	// projMu 保护它，并串行化清理。
	projMu      sync.Mutex
	projPending map[string]int

	// ctx 是运行时寿命：New 创建，Run 的 ctx 结束时取消。后台 goroutine 一律挂在它上面。
	ctx    context.Context
	cancel context.CancelFunc

	mu      sync.Mutex
	cur     *conn
	changed chan struct{} // 连接变化时关闭并替换
	redial  chan struct{}
	// unauthorized 在托管 runner（--managed）的令牌被控制面拒绝后为真：linkLoop 停止重连，Run 返回 link.ErrUnauthorized。
	unauthorized atomic.Bool

	// 协调宿主先报 hello；首次 setup/resume 准备数据期间不接受使用这些数据的请求。
	coordMu    sync.Mutex
	coordReady atomic.Bool

	threadsMu sync.Mutex
	threads   map[string]*thread
	reg       *registry

	// starts 是已受理、尚未发布监督器的 agent.start 预约；agentsClosed 在 stopAllAgents 之后为真，此后的预约一律作废。
	// 两者由 threadsMu 保护（见 reserveStart）。
	starts       map[*startResv]struct{}
	agentsClosed bool

	// setupSem（容量 1）让自动 setup / resume（含转入后台的 resume）与手动重跑互斥。
	setupSem chan struct{}
	// autoOp 是最近一次自动 setup / resume 请求；semHolder 是当前持有 setupSem 的自动运行（手动重跑或空闲时为 nil）。
	autoMu    sync.Mutex
	autoOp    *autoSetup
	semHolder *autoSetup
	// ompSeq 按到达顺序给会写 omp 文本配置的请求（setup.run / resume.run / omphome.apply）编号；ompWritten / projWritten
	// 是用户层 / 项目层已写入的最大编号。写入时编号更小的请求跳过该层：先到、却因等 setup 互斥而晚写的 setup
	// 不会用旧内容盖掉 omphome.apply 的新内容。
	ompMu       sync.Mutex
	ompSeq      uint64
	ompWritten  uint64
	projWritten uint64
	// managedStencil 只由最新一份成功下发的 models.yml 决定，受 ompMu 保护。
	managedStencil bool
	// configUnsaved 表示上一轮有改过的配置没能留底，控制面那边记着（configkeep.go，受 ompMu 保护）。
	configUnsaved bool
	// sshWritten 是 orb 内 SSH 配置已写入的最大编号（M18，与 ompWritten 同一编号序列）。
	sshWritten uint64
	// sshGlobal 是 runner 最近一次下发的全局 SSH 主机名（M21，ompMu 保护；nil = 尚未下发）：重写 SSH 配置时与各项目层
	// ssh.json 里的主机名合并（rewriteRunnerSSHConfig）。
	sshGlobal []string
	// 以下为最近一次 setup.run / resume.run 的参数（手动重跑用；haveParams 另进 hello 的 configured）。
	envMu       sync.Mutex
	setupEnv    map[string]string
	workdir     string
	lastScripts apigen.LinkCtlSetupScripts
	haveParams  bool
	// gitIdentity 是最近一次下发的提交身份（M15，github_prepare 校验区间内提交的作者）；nil = 未下发、不校验。
	gitIdentity *apigen.GitIdentity

	statusMu sync.Mutex
	status   orbsock.Status
	// pendingResults 是尚未成功发出的 setup.result（断连期间结束的运行，重连后补发）。
	resultsMu      sync.Mutex
	pendingResults []apigen.LinkCtlSetupResultParams

	metrics *metricsReader

	// local 是本机 API 的虚拟监听：控制面打开的 fs 流经它交给 localSrv（http.Server）。
	local    *link.StreamListener
	localSrv *http.Server
	// maxFileBytes / maxAttachmentBytes 是 PUT /fs/file 与 PUT /attachments/file 的上限（测试可调小）。
	maxFileBytes       int64
	maxAttachmentBytes int64
	// maxTarBytes 是 PUT /fs/tar 的上限（M30，fstar.go；测试可调小）。
	maxTarBytes int64

	// svc 是受管服务监督器（M4）。
	svc *serviceSupervisor
	// box 是 box app 的运行时（M23，boxapps.go）；runner 与协调宿主为 nil。
	box *boxManager
	// desk 是桌面（M8）；未启用为 nil。
	desk *desktop
	// dockerd 是嵌套 Docker 的守护进程监督器（M11a）；未启用为 nil。
	dockerd *dockerd
	// dockerdOn 在第一次收到 setup.run / resume.run 时打开（沙箱一启动就打开），desktopOn 在进入 resume 阶段时打开，
	// 之后才起 dockerd / 显示栈。为保存工作区而唤醒的 orb 收不到这两个命令，等着导入工作区的 orb 停在 resume 之前
	// （控制面 internal/orbs/hold.go）：两种情况下都不能有它们（以及它们拉起的容器与桌面程序）在写文件。
	dockerdOn, desktopOn latch

	// syncs 串行化并按仓库合并 /sync/prepare（见 syncapi.go）；零值可用。
	syncs syncCoord
	// gitStatus 合并同参数的并发 /git/status 并限制同时在算的份数（见 gitapi.go）；零值可用。
	gitStatus gitStatusFlights
	// gitBlobs 供完整 status 和单文件 diff 复用工作区 blob 版本。
	gitBlobs gitBlobCache
	// 不同线程（包括同一仓库的多个 worktree）可能共用一份回合 ref 目录。
	snapshotSaveMu sync.Mutex
	// turns 记着各线程正在进行的一轮与这期间主人存过的文件（见 turnnote.go）；零值可用。
	turns turnSpans
	// turnIndexes 是拍快照用的、刷新过的索引副本（见 turnindex.go）；零值可用。
	turnIndexes turnIndexes
	// undoMu：撤回、恢复与中断后的收拾独占，拍快照与预览共享（见 turnundo.go）。
	undoMu sync.RWMutex
	// turnFiles 是各轮首尾两棵树之间改了什么（只有数的那几项的 GitTurnRepo），键为两个树 id；数了行的另存，键后加 `+`。
	turnFiles sync.Map

	// lib 是全局助手文件库的同步清单与正在存入的路径（M13，见 library.go）。
	lib libraryState
	// copies 让 fs.copyTree 按目标单飞（见 fsops.go）；零值可用。
	copies treeCopier
	// swapProbeMu 让 swap.probe 同一时刻只有一个在跑（见 swapprobe.go）。
	swapProbeMu sync.Mutex
	// wsArchiveMu 让工作区导出与导入同一时刻只有一个在跑（见 wsarchive.go），另一个回 409 busy。
	// wsFrozen 记着保存工作区时暂停了 orb 里的其它进程（见 wsThaw）。
	wsFrozen atomic.Bool
	// wsFailure 是上一次导出中途失败的原因（没有失败为 nil）。
	wsFailure   atomic.Pointer[fsarchive.Failure]
	wsArchiveMu sync.Mutex
	// tailScans 是全部线程 tailer 的全量核对并发预算（见 tailer.go），满时排队。
	tailScans chan struct{}
	// design 是设计画布工作副本的内存状态（M29，design.go）；零值可用。
	design designState

	// bins 把 orbd 自己起的子进程解析到可信 PATH 目录里的绝对路径（不经 $HOME 下的 PATH 项）。
	bins binResolver
	// httpClient 是对 cfg.URL 的一切请求（link 握手与 runner 的 whoami）所用的 client；nil = http.DefaultClient（系统根）。
	httpClient *http.Client

	// runner 是 runner 形态的状态（声明的目录、实例锁、worktree 登记）；orb 形态为 nil。
	runner *runnerState

	// comp 是工具执行器（M19 助手的电脑，见 computer.go）；runner 与协调宿主为 nil。
	comp *computer
	// browserRelay 是客户端浏览器中继前门与按需子进程管理器（M27）；协调宿主为 nil。
	browserRelay *browserRelayManager
	// browserProxy 是桌面 Chromium 的出口转发器（M36）；协调宿主、runner、沙箱与监听失败时为 nil。
	browserProxy *browserProxy
	// sbxJobs 是沙箱里的后台作业（M30，sandboxjobs.go）；只在精简模式下非 nil。
	sbxJobs *sandboxJobs
}

// conn 是一条已建立并发过 hello 的 link。
type conn struct {
	sess *link.Session
	ctl  *link.Ctl
	// done 在 conn 不再是当前 link 时关闭（各组件据此改用下一条 link）；会话本身可能还在为在途转发保留（见 retireConn）。
	done chan struct{}

	// pmu 保护 pipes / retired / drained：pipes 是会话上在途的转发（egress / ssh，见 pipeToLink）。
	pmu     sync.Mutex
	pipes   int
	retired bool
	drained chan struct{}
}

// beginPipe 在 conn 上登记一条转发；conn 已退役时返回 false（调用方改等下一条 link）。
func (c *conn) beginPipe() bool {
	c.pmu.Lock()
	defer c.pmu.Unlock()
	if c.retired {
		return false
	}
	c.pipes++
	return true
}

// endPipe 注销一条转发。
func (c *conn) endPipe() {
	c.pmu.Lock()
	defer c.pmu.Unlock()
	c.pipes--
	if c.retired && c.pipes == 0 && c.drained != nil {
		close(c.drained)
		c.drained = nil
	}
}

// retire 标记退役（不再接新转发），返回在途转发全部结束时关闭的通道。
func (c *conn) retire() <-chan struct{} {
	c.pmu.Lock()
	defer c.pmu.Unlock()
	c.retired = true
	ch := make(chan struct{})
	if c.pipes == 0 {
		close(ch)
	} else {
		c.drained = ch
	}
	return ch
}

// linkDrainTimeout 是退役连接等在途转发结束的上限（与控制面一致）。
const linkDrainTimeout = 10 * time.Minute

// closeRetired 关闭已退役（c.retire）的连接的会话：没有在途转发时立即关闭；否则保留到转发全部结束、对端关闭会话、
// ctx 结束或 linkDrainTimeout。重拨（SIGHUP 送达轮换后的令牌）由此不再打断正在进行的模型请求：新请求走新 link，
// 旧请求在旧会话上跑完。
func (r *Runtime) closeRetired(ctx context.Context, c *conn, drained <-chan struct{}) {
	select {
	case <-drained:
		_ = c.sess.Close()
		return
	default:
	}
	r.log.Info("link retired; keeping session for in-flight proxied connections")
	go func() {
		t := time.NewTimer(linkDrainTimeout)
		defer t.Stop()
		select {
		case <-drained:
		case <-c.sess.CloseChan():
		case <-ctx.Done():
		case <-t.C:
			r.log.Warn("in-flight proxied connections outlived the drain timeout; closing retired link")
		}
		_ = c.sess.Close()
	}()
}

// New 校验配置、绑定 egress 监听并探测 agent 版本。runner 形态另取实例锁并经 whoami 取得 orb id。
func New(cfg Config) (_ *Runtime, err error) {
	if cfg.Sandbox && (cfg.Runner != nil || cfg.Coordinator) {
		return nil, errors.New("orbdrt: sandbox mode cannot be combined with runner or coordinator mode")
	}
	if cfg.Coordinator {
		if cfg.OrbID == "" || cfg.Connect == nil {
			return nil, errors.New("orbdrt: OrbID and Connect are required in coordinator mode")
		}
	} else if cfg.URL == "" || (cfg.OrbID == "" && cfg.Runner == nil) {
		return nil, errors.New("orbdrt: URL and OrbID are required")
	}
	if cfg.Home == "" {
		h, err := os.UserHomeDir()
		if err != nil {
			return nil, fmt.Errorf("orbdrt: resolve $HOME: %w", err)
		}
		cfg.Home = h
	}
	home, err := filepath.Abs(cfg.Home)
	if err != nil {
		return nil, err
	}
	switch {
	case cfg.Runner != nil:
		if cfg.Token == "" {
			return nil, errors.New("orbdrt: Token is required in runner mode")
		}
	case !cfg.Coordinator && cfg.Token == "" && readTokenFile(home) == "":
		return nil, errors.New("orbdrt: Token is required (ORYN_ORB_TOKEN or $HOME/.oryn/orb-token)")
	}
	if cfg.AgentBin == "" && cfg.Runner == nil {
		cfg.AgentBin = "omp"
	}
	if cfg.EgressAddr == "" {
		cfg.EgressAddr = DefaultEgressAddr
	}
	if cfg.Runner != nil && cfg.EgressListener == nil {
		if err := checkRunnerEgressAddr(cfg.EgressAddr); err != nil {
			return nil, fmt.Errorf("orbdrt: %w", err)
		}
	}
	if cfg.SSHAddr == "" {
		cfg.SSHAddr = DefaultSSHAddr
	}
	if cfg.BrowserProxyAddr == "" {
		cfg.BrowserProxyAddr = DefaultBrowserProxyAddr
	}
	if cfg.BrowserPolicyPath == "" {
		cfg.BrowserPolicyPath = defaultBrowserPolicyPath
	}
	if cfg.ProcRoot == "" {
		cfg.ProcRoot = defaultProcRoot
	}
	if cfg.MetricsInterval <= 0 {
		cfg.MetricsInterval = DefaultMetricsInterval
	}
	if cfg.PollInterval <= 0 {
		cfg.PollInterval = DefaultPollInterval
	}
	if cfg.ReconcileInterval <= 0 {
		cfg.ReconcileInterval = DefaultReconcileInterval
	}
	if cfg.RestartDelays == nil {
		cfg.RestartDelays = []time.Duration{time.Second, 2 * time.Second, 4 * time.Second}
	}
	if cfg.InitTimeout <= 0 {
		cfg.InitTimeout = 60 * time.Second
	}
	if cfg.StallLimit <= 0 {
		cfg.StallLimit = 30 * time.Minute
	}
	if cfg.ResumeWait <= 0 {
		cfg.ResumeWait = 10 * time.Second
	}
	if cfg.ThreadPollInterval <= 0 {
		cfg.ThreadPollInterval = DefaultPollInterval
	}
	if cfg.CgroupDir == "" {
		cfg.CgroupDir = "/sys/fs/cgroup"
	}
	if cfg.NetDir == "" {
		cfg.NetDir = "/sys/class/net/eth0"
	}
	if cfg.MemInfo == "" {
		cfg.MemInfo = "/proc/meminfo"
	}
	if cfg.DiskPath == "" && cfg.Runner == nil {
		cfg.DiskPath = "/"
	}
	if cfg.ProcStat == "" {
		cfg.ProcStat = "/proc/stat"
	}
	if cfg.DesktopCDPAddr == "" {
		cfg.DesktopCDPAddr = DefaultDesktopCDPAddr
	}
	if cfg.DesktopUserNS == nil {
		cfg.DesktopUserNS = userNamespacesUsable
	}
	if cfg.DockerdReadyTimeout <= 0 {
		cfg.DockerdReadyTimeout = defaultDockerdReadyTimeout
	}
	if cfg.DockerdProbeInterval <= 0 {
		cfg.DockerdProbeInterval = defaultDockerdProbeInterval
	}
	// 先于任何资源分配：CA 或 link 走法无效直接启动失败。
	if cfg.LinkVia != "" {
		if _, _, err := parseLinkVia(cfg.LinkVia); err != nil {
			return nil, fmt.Errorf("orbdrt: ORYN_LINK_VIA: %w", err)
		}
	}
	hc, err := orbHTTPClient(cfg.OrbCAPEM, cfg.LinkVia)
	if err != nil {
		return nil, fmt.Errorf("orbdrt: ORYN_ORB_CA_PEM: %w", err)
	}
	// runner：先取实例锁（第二个实例不得清掉第一个的上传临时目录），再经 whoami 得知 orb id。
	var rs *runnerState
	if cfg.Runner != nil {
		if rs, err = newRunnerState(home, cfg.Runner); err != nil {
			return nil, fmt.Errorf("orbdrt: %w", err)
		}
		defer func() {
			if err != nil {
				rs.unlock()
			}
		}()
		if cfg.OrbID == "" {
			wctx, cancel := context.WithTimeout(context.Background(), whoamiTimeout)
			who, werr := whoami(wctx, hc, cfg.URL, cfg.Token)
			cancel()
			if werr != nil {
				return nil, fmt.Errorf("orbdrt: %w", werr)
			}
			cfg.OrbID = string(who.OrbID)
		}
		if cfg.DiskPath == "" {
			cfg.DiskPath = rs.dirs[0]
		}
		// M21：agent 一律是钉住的 Oryn Core（下载并校验，不回退 PATH 里的 omp）；ORYN_AGENT_BIN 只留给开发与测试。
		if cfg.AgentBin == "" {
			fctx, cancel := context.WithTimeout(context.Background(), coreFetchTimeout)
			bin, ferr := ensureCore(fctx, home, core.Source(), nil)
			cancel()
			if ferr != nil {
				return nil, fmt.Errorf("orbdrt: %w", ferr)
			}
			cfg.AgentBin = bin
		}
	}
	if err := os.MkdirAll(filepath.Join(home, ".oryn", "threads"), 0o755); err != nil {
		return nil, fmt.Errorf("orbdrt: %w", err)
	}
	// 上传临时目录：上次运行中断留下的残片在启动时清空（上传不做断点续传）。
	if err := resetDir(filepath.Join(home, ".oryn", "tmp")); err != nil {
		return nil, fmt.Errorf("orbdrt: %w", err)
	}
	// runner 只写 orbd 自带的扩展（ORYN_RUNNER=1 时只注册 artifact / 文件库 / 设计发牌与便签工具、视图工具与 Runner 的指引）与
	// 视图工具契约 view-tools.json 到 orbd 自己的目录，以及 runner 版的 oryn-library、oryn-design、oryn-office 技能到自己的
	// agent 目录（M21、M29、M31、M33；oryn-setup 只用于 orb 的 setup，不写）。
	if rs != nil {
		design := runnerDesignSkillDir(home)
		files := map[string][]byte{
			runnerExtensionPath(home): orbExtension, runnerLibrarySkillPath(home): runnerLibrarySkill,
			filepath.Join(design, "SKILL.md"): runnerDesignSkill, filepath.Join(design, "NOTICE.md"): designNotice,
			runnerViewToolsPath(home):          schema.ViewTools,
			runnerToolChangesOverlayPath(home): []byte(toolChangesOverlay),
		}
		maps.Copy(files, officeSkillFiles(runnerOfficeSkillDir(home), runnerOfficeSkill))
		for path, data := range files {
			if err := writeFileAtomic(path, data, 0o644); err != nil {
				return nil, fmt.Errorf("orbdrt: write %s: %w", path, err)
			}
		}
	}
	// 出站通道常驻（M21 起 runner 也是）：控制面在其上注入密钥，runner 只被放行模型中转与记忆。
	// 协调宿主由调用方给好监听（EgressListener）。沙箱没有出站通道（M30）。
	ln := cfg.EgressListener
	slim := cfg.Sandbox || cfg.Keeper
	if ln == nil && !slim {
		if ln, err = net.Listen("tcp", cfg.EgressAddr); err != nil {
			if rs != nil {
				return nil, fmt.Errorf("orbdrt: egress listen %s: %w (another process holds the port; set ORYN_EGRESS_ADDR to another address)", cfg.EgressAddr, err)
			}
			return nil, fmt.Errorf("orbdrt: egress listen %s: %w", cfg.EgressAddr, err)
		}
	}
	defer func() {
		if err != nil && ln != nil {
			_ = ln.Close()
		}
	}()
	r := &Runtime{
		cfg:      cfg,
		home:     home,
		log:      slog.Default().With("component", "orbd", "orb", cfg.OrbID),
		boot:     newBoot(),
		egressLn: ln,
		changed:  make(chan struct{}),
		redial:   make(chan struct{}, 1),
		threads:  map[string]*thread{},
		starts:   map[*startResv]struct{}{},
		reg:      loadRegistry(filepath.Join(home, ".oryn", "orbd", "threads.json"), cfg.OrbID),
		metrics:  newMetricsReader(cfg),
		setupSem: make(chan struct{}, 1),

		local:              link.NewStreamListener("oryn-fs"),
		maxFileBytes:       MaxFileBytes,
		maxAttachmentBytes: MaxAttachmentBytes,
		maxTarBytes:        MaxTarBytes,

		bins:       newBinResolver(os.Getenv("PATH"), home),
		httpClient: hc,
		runner:     rs,
	}
	if strings.TrimSpace(cfg.OrbCAPEM) != "" && !strings.HasPrefix(cfg.URL, "https://") && !strings.HasPrefix(cfg.URL, "wss://") {
		r.log.Warn("ORYN_ORB_CA_PEM is set but ORYN_URL is not https; the link stays unencrypted", "url", cfg.URL)
	}
	if rs != nil && plainRemoteURL(cfg.URL) {
		r.log.Warn("ORYN_URL is plain http to a non-loopback host; the runner link (and everything the control plane can run on this machine) is unprotected", "url", cfg.URL)
	}
	r.localSrv = &http.Server{Handler: r.localHandler(), ReadHeaderTimeout: 30 * time.Second}
	r.svc = newServiceSupervisor(r)
	if cfg.Sandbox {
		// 精简模式（M30）：没有 box、桌面、工具执行器，不写 agent 的扩展与技能；嵌套 Docker 照旧。
		if cfg.NestedDocker {
			r.dockerd = newDockerd(r)
		}
		if r.sbxJobs, err = newSandboxJobs(r); err != nil {
			return nil, fmt.Errorf("orbdrt: %w", err)
		}
	}
	if !cfg.Coordinator && rs == nil && !slim {
		// 协调宿主没有桌面，也不写 orb 扩展与技能（协调档的 omp 以 --no-extensions 启动；全局助手只加载控制面经
		// omp-home 下发的内置技能 oryn，Space 协调者 --no-skills）；
		// runner 的扩展与技能见上，也没有桌面、工具执行器与嵌套 Docker。
		r.box = newBoxManager(r)
		r.desk = newDesktop(r)
		r.comp = newComputer(r)
		if cfg.NestedDocker {
			r.dockerd = newDockerd(r)
		}
		if err := r.writeAgentAssets(); err != nil {
			if r.desk != nil {
				for _, d := range r.desk.set.all() {
					_ = d.cdpLn.Close()
				}
			}
			return nil, fmt.Errorf("orbdrt: %w", err)
		}
	}
	if !cfg.Coordinator && rs == nil && !slim {
		// 不依赖桌面：桌面未启用时同样监听，别的进程的连接照常直连。
		if bln := r.listenBrowserProxy(); bln != nil {
			r.browserProxy = newBrowserProxy(bln, cfg.ProcRoot, r.desktopBrowser, r.log, r.browserProxyChanged)
			r.browserProxy.openProxy = r.openProxyStream
			if !browserPolicyOK(cfg.BrowserPolicyPath, r.browserProxy.port()) {
				r.log.Info("chromium policy does not point at the browser proxy; browser-proxy is not reported", "policy", cfg.BrowserPolicyPath)
			}
		}
	}
	if !cfg.Coordinator && !slim {
		r.sshLn = r.listenSSH()
		r.browserRelay = newBrowserRelayManager(r)
	}
	r.loadSetupStatus()
	r.ctx, r.cancel = context.WithCancel(context.Background())
	r.tailScans = make(chan struct{}, maxConcurrentTailScans)
	if !slim {
		r.agentVersion = detectAgentVersion(r.bins, cfg.AgentBin)
	}
	return r, nil
}

// latch 是只打开一次的闸门，零值为关着。
type latch struct {
	mu sync.Mutex
	ch chan struct{}
	on bool
}

func (l *latch) open() {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.on {
		return
	}
	l.on = true
	if l.ch != nil {
		close(l.ch)
	}
}

// wait 等闸门打开；ctx 先结束则返回 false。
func (l *latch) wait(ctx context.Context) bool {
	l.mu.Lock()
	if l.on {
		l.mu.Unlock()
		return ctx.Err() == nil
	}
	if l.ch == nil {
		l.ch = make(chan struct{})
	}
	ch := l.ch
	l.mu.Unlock()
	select {
	case <-ch:
		return true
	case <-ctx.Done():
		return false
	}
}

// EgressAddr 返回 egress 实际监听地址；沙箱没有 egress（空串）。
func (r *Runtime) EgressAddr() string {
	if r.egressLn == nil {
		return ""
	}
	return r.egressLn.Addr().String()
}

// AgentVersion 返回 `<agent> --version` 的输出（探测失败为空）。
func (r *Runtime) AgentVersion() string { return r.agentVersion }

func detectAgentVersion(bins binResolver, bin string) string {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	out, err := bins.command(ctx, bin, "--version").Output()
	if err != nil {
		slog.Warn("orbd: agent --version failed", "bin", bin, "err", err)
		return ""
	}
	line, _, _ := strings.Cut(strings.TrimSpace(string(out)), "\n")
	return strings.TrimSpace(line)
}

// Run 运行到 ctx 结束：恢复已登记线程的 tailer、egress、指标与 link 重连循环。
// 优雅退出（停 agent、冲刷 tailer）由调用方在取消 ctx 之前调用 Shutdown 完成。
// 协调宿主模式只起 egress 与 tailer；link 断开（Connect 返回 ErrNoRedial）后即返回。
// runner 形态不起 orbd.sock 与受管服务的上报，另起只认 artifact.call 的 runner.sock；返回时释放实例锁。
// 托管 runner（RunnerConfig.Managed）的令牌被拒时停掉全部 agent 并返回 link.ErrUnauthorized。
func (r *Runtime) Run(ctx context.Context) error {
	stop := context.AfterFunc(ctx, r.cancel)
	defer stop()
	defer r.cancel()
	if rs := r.runner; rs != nil {
		defer rs.unlock()
	}
	ctx = r.ctx
	// 上次运行遗留的同步 bundle（含打包半成品）一律作废
	r.sweepSyncBundles(true)
	// 上次撤回文件改动时被杀：在 agent 起来之前退回原样
	if err := r.finishTurnUndo(ctx); err != nil {
		r.log.Warn("could not put back files of an interrupted undo; it is retried on the next undo", "err", err)
	}
	// 上次放回没推送的代码时被杀：在 agent 起来之前做完
	if err := r.finishKeepRestore(ctx, true); err != nil {
		r.log.Warn("could not finish putting back kept code; it is retried on the next restore", "err", err)
	}
	for id, dir := range r.reg.list() {
		if r.cfg.Keeper {
			break // 会话由原来的 orbd 复制，这里只保存
		}
		if st, err := os.Stat(dir); err == nil && st.IsDir() {
			r.thread(id, dir)
		}
	}
	var wg sync.WaitGroup
	if r.egressLn != nil {
		wg.Go(func() { r.serveEgress(ctx, r.egressLn) })
	}
	if r.sshLn != nil {
		wg.Go(func() { r.serveSSH(ctx, r.sshLn) })
	}
	if bp := r.browserProxy; bp != nil {
		wg.Go(func() { bp.serve(ctx) })
	}
	if !r.cfg.Coordinator {
		wg.Go(func() { r.metricsLoop(ctx) })
		wg.Go(func() { _ = r.localSrv.Serve(r.local) })
	}
	if !r.cfg.Coordinator && r.runner == nil && !r.cfg.Sandbox && !r.cfg.Keeper {
		wg.Go(func() { r.serveSocket(ctx) })
		wg.Go(func() { r.serveGh(ctx) })
		wg.Go(func() { r.svc.reportLoop(ctx) })
	}
	if r.runner != nil {
		wg.Go(func() { r.serveRunnerSocket(ctx) })
	}
	if d := r.desk; d != nil {
		// 显示栈常驻；ctx 结束时三者的进程组都被 SIGKILL（优雅停浏览器由 Shutdown 负责）。
		wg.Go(func() {
			if r.desktopOn.wait(ctx) {
				d.run(ctx)
			}
		})
		wg.Go(func() { d.serveCDP(ctx) })
		wg.Go(func() { d.reportLoop(ctx) })
		// M45：非 main 屏的 CDP 前门与显示栈；ctx 结束后等它们退出。
		d.set.start(ctx)
		wg.Go(func() {
			<-ctx.Done()
			d.set.wait()
		})
	}
	if dk := r.dockerd; dk != nil {
		if r.cfg.Sandbox {
			r.dockerdOn.open()
		}
		wg.Go(func() {
			if r.dockerdOn.wait(ctx) {
				dk.run(ctx)
			}
		})
	}
	r.linkLoop(ctx)
	if r.cfg.Coordinator {
		// socketpair 断开即退出。取消预热并等准备者收尾，再允许下一代接管。
		r.cancel()
		r.coordMu.Lock()
		r.coordMu.Unlock()
	}
	if r.unauthorized.Load() {
		// 托管 runner 的令牌被拒：没有调用方会取消 ctx，在这里结束后台 goroutine。
		r.cancel()
	}
	// 仍存活的服务进程组直接 SIGKILL（优雅停止由 Shutdown 负责）。
	r.svc.killAll()
	if r.egressLn != nil {
		_ = r.egressLn.Close()
	}
	if r.sshLn != nil {
		_ = r.sshLn.Close()
	}
	_ = r.localSrv.Close()
	_ = r.local.Close()
	wg.Wait()
	if r.unauthorized.Load() {
		return link.ErrUnauthorized
	}
	return nil
}

// Redial 立即丢弃当前 link 并重连（SIGHUP）。
func (r *Runtime) Redial() {
	select {
	case r.redial <- struct{}{}:
	default:
	}
}

// Shutdown 优雅停止全部 agent（关闭 stdin、读完输出，超时 SIGKILL），并行停掉全部受管服务（不改期望状态）
// 与桌面上的浏览器，服务停完后停 dockerd（服务可能依赖它；TERM 至多等 15 秒），然后在 link 可用时冲刷 tailer。
func (r *Runtime) Shutdown(grace time.Duration) {
	var wg sync.WaitGroup
	wg.Go(func() {
		r.svc.StopAll(grace)
		if dk := r.dockerd; dk != nil {
			dk.stop()
		}
	})
	if d := r.desk; d != nil {
		wg.Go(func() { d.set.stopBrowsers(min(grace, browserStopGrace)) })
	}
	if c := r.comp; c != nil {
		wg.Go(func() { c.stop(min(grace, computerStopGrace)) })
	}
	if j := r.sbxJobs; j != nil {
		wg.Go(j.killAll)
	}
	if br := r.browserRelay; br != nil {
		wg.Go(func() { br.Close() })
	}
	r.stopAllAgents(grace)
	wg.Wait()
	r.flushTailers(5 * time.Second)
}

// ---- 连接管理 ----

func (r *Runtime) current() *conn {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.cur
}

// changedCh 返回当前的连接变化信号；须在检查状态之前取得，避免漏掉唤醒。
func (r *Runtime) changedCh() <-chan struct{} {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.changed
}

func (r *Runtime) setConn(c *conn) {
	r.mu.Lock()
	r.cur = c
	close(r.changed)
	r.changed = make(chan struct{})
	r.mu.Unlock()
}

// waitConn 等待一条可用 link。
func (r *Runtime) waitConn(ctx context.Context) (*conn, error) {
	for {
		ch := r.changedCh()
		if c := r.current(); c != nil {
			return c, nil
		}
		select {
		case <-ch:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
}

// notify 在 link 可用时发出通知；断连时丢弃（hello 与状态重发负责补齐）。
func (r *Runtime) notify(method string, params any) {
	if c := r.current(); c != nil {
		if err := c.ctl.Notify(method, params); err != nil {
			r.log.Debug("notify failed", "method", method, "err", err)
		}
	}
}

var errRedial = errors.New("redial requested")

// linkStableAfter 是 link 须连续在线多久，断开后才把重拨退避重置为最小值。只要建连就重置时，控制面一边接受一边
// 很快断开（过载、重启中）会让几十台 orb 一直以 500ms 的节奏同时重拨，进一步压垮 orynd。
const linkStableAfter = 30 * time.Second

// linkBackoff 是 orbd 拨号控制面的退避（零值可用）：指数增长到 backoffMax，只在 link 稳定在线 linkStableAfter
// 之后才重置；每次等待在 [cur/2, cur] 内随机取值，让同时掉线的一批 orb 错开重拨。
type linkBackoff struct{ cur time.Duration }

// delay 返回下一次重拨前的等待；up 是刚断开的 link 的在线时长（没建立起来为 0），randN(n) 返回 [0, n) 的随机数。
func (b *linkBackoff) delay(up time.Duration, randN func(int64) int64) time.Duration {
	if b.cur == 0 || up >= linkStableAfter {
		b.cur = backoffMin
	} else {
		b.cur = min(b.cur*2, backoffMax)
	}
	half := b.cur / 2
	return half + time.Duration(randN(int64(b.cur-half)+1))
}

// reset 让下一次等待回到最小值（显式要求的重拨）。
func (b *linkBackoff) reset() { b.cur = 0 }

func (r *Runtime) linkLoop(ctx context.Context) {
	var backoff linkBackoff
	for ctx.Err() == nil {
		up, err := r.connectOnce(ctx)
		if ctx.Err() != nil || errors.Is(err, ErrNoRedial) {
			return
		}
		// 托管 runner（桌面 App）的令牌被拒：服务器上已删除或换发了这台 runner，重连没有意义；停掉 agent 后退出，
		// 由托管方决定是否换发令牌重启。手动运行的 runner 仍无限重试。
		if errors.Is(err, link.ErrUnauthorized) && r.runner != nil && r.runner.managed {
			r.log.Error("runner token rejected; stopping", "err", err)
			r.unauthorized.Store(true)
			r.stopAllAgents(DefaultStopGrace)
			return
		}
		if errors.Is(err, errRedial) {
			backoff.reset()
			continue
		}
		wait := backoff.delay(up, rand.Int64N)
		r.log.Warn("link down; reconnecting", "err", err, "up", up, "in", wait)
		t := time.NewTimer(wait)
		select {
		case <-t.C:
		case <-r.redial:
			t.Stop()
			backoff.reset()
			continue
		case <-ctx.Done():
			t.Stop()
			return
		}
	}
}

// connectOnce 建立一条 link 并阻塞到它断开；up 是它在线的时长（没能建立时为 0）。
func (r *Runtime) connectOnce(ctx context.Context) (up time.Duration, err error) {
	// 丢弃断连期间积压的重连信号。
	select {
	case <-r.redial:
	default:
	}
	dctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	var sess *link.Session
	if r.cfg.Connect != nil {
		sess, err = r.cfg.Connect(dctx)
	} else {
		// 令牌文件每次拨号重新读取：控制面每次 spawn 轮换令牌，provider 写文件后发 SIGHUP 触发重拨。
		sess, err = link.DialClient(dctx, link.URL(r.cfg.URL), r.dialToken(), r.httpClient)
	}
	if err != nil {
		cancel()
		return 0, err
	}
	st, err := sess.Open(dctx, link.StreamHeader{T: link.StreamCtl})
	cancel()
	if err != nil {
		_ = sess.Close()
		return 0, err
	}
	c := &conn{sess: sess, done: make(chan struct{})}
	c.ctl = link.NewCtl(st, link.CtlHandlers{
		OnRequest: func(ctx context.Context, method string, params json.RawMessage) (any, error) {
			return r.onRequest(ctx, c, method, params)
		},
	})
	defer func() {
		r.mu.Lock()
		if r.cur == c {
			r.cur = nil
			close(r.changed)
			r.changed = make(chan struct{})
		}
		r.mu.Unlock()
		// 先退役（不再接新转发）再通知各组件换 link、关 ctl
		drained := c.retire()
		close(c.done)
		_ = c.ctl.Close()
		r.closeRetired(ctx, c, drained)
	}()
	// hello 必须是 ctl 上的第一条消息；其后重发每个线程最近一次非 ready 的 agent.status
	// （ready 由转发器在新 agent 流打开后重发，保证控制面收到 ready 时流已可用）。
	if err := c.ctl.Notify("hello", r.hello()); err != nil {
		return 0, err
	}
	for _, t := range r.threadList() {
		if s := t.lastStatus(); s != nil && s.Status != apigen.LinkCtlAgentStatusParamsStatusReady {
			_ = c.ctl.Notify("agent.status", s)
		}
	}
	r.log.Info("link up")
	upAt := time.Now()
	r.setConn(c)
	r.resultsMu.Lock()
	r.flushResultsLocked(c)
	r.resultsMu.Unlock()
	// 服务与桌面快照在每条新 link 上补发一次（断连期间的变化被丢弃了）。
	if !r.cfg.Coordinator && r.runner == nil && !r.cfg.Sandbox {
		r.svc.markDirty()
	}
	if r.desk != nil {
		r.desk.markDirty()
	}
	go r.acceptLoop(sess)

	select {
	case <-sess.CloseChan():
		err = errors.New("session closed")
	case <-c.ctl.Done():
		err = fmt.Errorf("ctl closed: %w", c.ctl.Err())
	case <-r.redial:
		err = errRedial
	case <-ctx.Done():
		err = ctx.Err()
	}
	return time.Since(upAt), err
}

// acceptLoop 分派控制面主动打开的流：`fs` 流交给本机 API 的 http.Server，`portal` 流对接本机端口，
// `desk` 流对接 Xvnc（桌面未启用时关闭），其余类型直接关闭。协调宿主只接受同步文件库的 `library` 流（M13），
// 沙箱只接受 `fs` 流（M30）。
func (r *Runtime) acceptLoop(sess *link.Session) {
	for {
		st, err := sess.AcceptStream(context.Background())
		if err != nil {
			var he *link.HeaderError
			if errors.As(err, &he) {
				continue
			}
			return
		}
		if r.cfg.Coordinator {
			if st.Header.T == link.StreamLibrary {
				go r.serveLibraryPush(st)
				continue
			}
			r.log.Warn("coordinator host refuses streams from the control plane", "t", st.Header.T)
			_ = st.Close()
			continue
		}
		if r.cfg.Sandbox && st.Header.T != link.StreamFS {
			r.log.Warn("sandbox refuses streams other than fs", "t", st.Header.T)
			_ = st.Close()
			continue
		}
		switch st.Header.T {
		case link.StreamFS:
			r.local.Push(link.NewHTTPServerConn(st, localWriteTimeout))
		case link.StreamPortal:
			if r.runner != nil {
				// runner 没有 portal（也没有受管服务）。
				_ = st.Close()
				continue
			}
			go r.servePortal(st)
		case link.StreamDesk:
			if r.desk == nil {
				_ = st.Close()
				continue
			}
			go r.serveDesk(st)
		case link.StreamBrowserRelay:
			if r.browserRelay == nil {
				_ = st.Close()
				continue
			}
			go r.browserRelay.handleStream(st)
		default:
			r.log.Warn("unexpected stream from control plane", "t", st.Header.T)
			_ = st.Close()
		}
	}
}

func (r *Runtime) hello() apigen.LinkCtlHelloParams {
	threads := []apigen.LinkCtlHelloThread{}
	seen := map[string]bool{}
	for _, t := range r.threadList() {
		seen[t.id] = true
		threads = append(threads, apigen.LinkCtlHelloThread{ThreadID: t.id, AgentRunning: t.agentRunning()})
	}
	for id := range r.reg.list() {
		if !seen[id] {
			threads = append(threads, apigen.LinkCtlHelloThread{ThreadID: id})
		}
	}
	// terminal（终端面板）与 metrics（metrics.sample）是 M11b 才有名字的既有能力，orb 一直具备。
	// memory（M16）：agent.start 接受 memory 参数。computer（M19）：认识 computer.*（工具执行器）。
	// swap-probe（M37）：认识 swap.probe（热换目标 orb 改绑前的会话续传探测）。
	// workspace-archive-2：完整保存与恢复，本机 API 的 /workspace/*（wsfull.go）。只含工作区的旧特性 workspace-archive 不再声明：
	// 旧控制面据此不回收这台 orb，而不是把新格式当旧格式用。
	// entries-flush：认识 entries.flush（会话文件读到末尾再答）。
	// linked-repos（M53）：认识 linked.apply 与 setup 参数里的 linkedRepos，本机 git 接口认 mount（linked.go）。
	// sync-apply：本机 API 的 /sync/apply（syncapply.go）。
	features := []string{"fs", "git", "snapshot-range", "attachments", "services", "portal", "sync", "threads", "repo-update", "setup-defer-resume", "terminal", "metrics", "proc", "omphome-apply", "memory", "computer", "browser-relay", "fs-tar", "swap-probe", "workspace-archive-2", featureSessionRestore, featureSessionFiles, featureKeepRepos, featureTurnUndo, featureTurnShip, featureSyncApply, "linked-repos", "entries-flush"}
	if r.box != nil {
		features = append(features, "box") // M23：/box/*（app 运行时与 exec）
	}
	if r.desk != nil {
		features = append(features, "desktop", "desktop-apps") // M25：/desktop/apps、/desktop/windows，快照带 apps / windows
		// M45：每 Bot 一块屏（desk 流头、computer.call / cancel、profile.mode 与本机 API 认识 screen，desktop.state 带 screens[]）
		features = append(features, "desktop-screens")
		// M47：/desktop/demo/*（主人持有控制时的演示录制），control 带 demo
		features = append(features, "desktop-demo")
	}
	if bp := r.browserProxy; bp != nil && browserPolicyOK(r.cfg.BrowserPolicyPath, bp.port()) {
		features = append(features, "browser-proxy") // M36：桌面 Chromium 的出口转发器与 desktop.proxy；镜像策略须指向它
	}
	if r.dockerd != nil {
		features = append(features, "docker")
	}
	if r.sshLn != nil {
		features = append(features, "ssh") // M18：本机 SSH 网关端口，认识 setup.run / omphome.apply 的 ssh
	}
	if r.cfg.Coordinator {
		features = []string{"coordinator", "omphome-apply", "library", "entries-flush", "conversation-output"}
	}
	if r.cfg.Sandbox {
		// M30：精简模式只有本机 API 的 /fs/* 与 /sandbox/*、指标，监督着 dockerd 时另有 docker。
		// 删盘前验收在沙箱里完整恢复一遍，另有 /workspace/import。
		features = []string{"fs", "fs-tar", "metrics", "sandbox", "workspace-archive-2"}
		if r.dockerd != nil {
			features = append(features, "docker")
		}
	}
	if r.cfg.Keeper {
		features, threads = []string{"fs", "workspace-archive-2", "archive-keeper"}, []apigen.LinkCtlHelloThread{}
	}
	var runnerInfo *apigen.LinkRunnerInfo
	if r.runner != nil {
		features = r.runnerFeatures()
		runnerInfo = r.runnerInfo()
	}
	// configured：只由普通 orbd 上报。工作目录、setup 环境等只存在进程内，orbd 进程重启（如宿主重启后容器被手动拉起）
	// 就没了；控制面据此把仍是 ready 的 orb 退回 connecting 重跑 resume.run。runner、协调宿主与沙箱有各自的接入流程，省略。
	var configured, freshHome *bool
	if !r.cfg.Coordinator && !r.cfg.Sandbox && r.runner == nil {
		r.envMu.Lock()
		configured = new(r.haveParams)
		r.envMu.Unlock()
		if r.homeFresh() {
			freshHome = new(true)
		}
	}
	return apigen.LinkCtlHelloParams{
		OrbdVersion:  r.cfg.Version,
		AgentVersion: r.agentVersion,
		Os:           runtime.GOOS,
		Arch:         runtime.GOARCH,
		Threads:      threads,
		Features:     features,
		Runner:       runnerInfo,
		Configured:   configured,
		FreshHome:    freshHome,
	}
}

// ---- ctl 请求分派 ----

func ctlErr(code, format string, args ...any) *link.CtlError {
	return &link.CtlError{Code: code, Message: fmt.Sprintf(format, args...)}
}

func decode[T any](params json.RawMessage) (T, error) {
	var v T
	if len(params) == 0 {
		params = json.RawMessage("{}")
	}
	if err := json.Unmarshal(params, &v); err != nil {
		return v, ctlErr(link.CodeInvalidParams, "%v", err)
	}
	return v, nil
}

func (r *Runtime) onRequest(reqCtx context.Context, c *conn, method string, params json.RawMessage) (any, error) {
	// 长操作使用运行时 ctx：link 断开不应中断 setup 或 agent 停止。
	ctx := r.ctx
	if r.cfg.Sandbox && method != "shutdown" {
		return nil, link.ErrMethodNotFound
	}
	if r.cfg.Keeper {
		if method == "shutdown" {
			return apigen.LinkCtlOkResult{Ok: true}, nil // 没有要停的东西
		}
		if method != string(apigen.MethodResumeRun) {
			return nil, link.ErrMethodNotFound
		}
		// 不保存了：叫醒原来的 orbd 与其它进程，自己退出；resume 由原来的 orbd 重新连上后照常跑
		r.wsFrozen.Store(true)
		r.wsThaw(ctx)
		r.cancel()
		return apigen.LinkCtlSetupRunResult{}, nil
	}
	if computerMethods[method] && r.comp == nil {
		return nil, ctlErr(CodeNotSupported, "%s is only available on an orb", method)
	}
	if r.cfg.Coordinator && !coordinatorMethods[method] {
		return nil, link.ErrMethodNotFound
	}
	if r.cfg.Coordinator && !r.coordReady.Load() {
		switch method {
		case "agent.start", string(apigen.MethodOmpHomeApply), string(apigen.MethodBlobFetch), string(apigen.MethodEntriesFlush):
			return nil, ctlErr("busy", "协调宿主正在准备，请稍后重试")
		}
	}
	if r.runner != nil && runnerUnsupported[method] {
		return nil, ctlErr(CodeNotSupported, "%s is not available on a runner", method)
	}
	switch method {
	case "setup.run", "resume.run":
		p, err := decode[apigen.LinkCtlSetupRunParams](params)
		if err != nil {
			return nil, err
		}
		if r.cfg.Coordinator {
			return r.coordinatorSetup(p)
		}
		return r.runSetup(ctx, p, method == "setup.run")
	case string(apigen.MethodLinkedApply):
		p, err := decode[apigen.LinkCtlSetupRunParams](params)
		if err != nil {
			return nil, err
		}
		return r.runLinkedApply(ctx, p)
	case "agent.start":
		p, err := decode[apigen.LinkCtlAgentStartParams](params)
		if err != nil {
			return nil, err
		}
		return r.agentStart(p)
	case "agent.stop":
		p, err := decode[apigen.LinkCtlAgentStopParams](params)
		if err != nil {
			return nil, err
		}
		return r.agentStop(p)
	case string(apigen.MethodEntriesFlush):
		p, err := decode[apigen.LinkCtlEntriesFlushParams](params)
		if err != nil {
			return nil, err
		}
		return r.entriesFlush(ctx, p.ThreadID), nil
	case string(apigen.MethodOmpHomeApply):
		p, err := decode[apigen.LinkCtlOmpHomeApplyParams](params)
		if err != nil {
			return nil, err
		}
		// 项目层只在请求带了 projectConfig 时写（缺省 = 不动项目层）；协调宿主没有项目层，runner 的项目层按线程随
		// agent.start 下发（M21，runnerproject.go），这里忽略。
		setProject := p.ProjectConfig != nil && !r.cfg.Coordinator && r.runner == nil
		if _, _, err := r.writeOmpConfigAt(r.nextOmpSeq(), p.OmpHome, p.ProjectConfig, setProject, p.SSH); err != nil {
			return nil, ctlErr("failed", "%v", err)
		}
		return apigen.LinkCtlOkResult{Ok: true}, nil
	case string(apigen.MethodLibrarySync):
		if !r.cfg.Coordinator {
			return nil, link.ErrMethodNotFound
		}
		p, err := decode[apigen.LinkCtlLibrarySyncParams](params)
		if err != nil {
			return nil, err
		}
		return r.librarySync(reqCtx, p)
	case string(apigen.MethodLibraryFetch):
		p, err := decode[apigen.LinkCtlLibraryFetchParams](params)
		if err != nil {
			return nil, err
		}
		return r.libraryFetch(ctx, c, p)
	case string(apigen.MethodSpotlightRead):
		p, err := decode[apigen.LinkCtlSpotlightReadParams](params)
		if err != nil {
			return nil, err
		}
		return r.spotlightRead(p)
	case "blob.fetch":
		p, err := decode[apigen.LinkCtlBlobFetchParams](params)
		if err != nil {
			return nil, err
		}
		return r.blobFetch(ctx, c, p)
	case "fs.copyTree":
		p, err := decode[apigen.LinkCtlFsCopyTreeParams](params)
		if err != nil {
			return nil, err
		}
		return r.fsCopyTree(reqCtx, p.From, p.To)
	case "fs.move":
		p, err := decode[apigen.LinkCtlFsMoveParams](params)
		if err != nil {
			return nil, err
		}
		return r.fsMove(reqCtx, p)
	case string(apigen.MethodSwapProbe):
		if r.runner != nil {
			return nil, ctlErr(CodeNotSupported, "swap.probe is not available on a runner")
		}
		p, err := decode[apigen.LinkCtlSwapProbeParams](params)
		if err != nil {
			return nil, err
		}
		// 探测跟着请求：控制面断开时不再拉起后面的 omp。
		return r.swapProbe(reqCtx, p)
	case "shutdown":
		p, err := decode[apigen.LinkCtlShutdownParams](params)
		if err != nil {
			return nil, err
		}
		grace := time.Duration(p.GraceSeconds) * time.Second
		if grace <= 0 {
			grace = DefaultStopGrace
		}
		r.Shutdown(grace)
		return apigen.LinkCtlOkResult{Ok: true}, nil
	case string(apigen.MethodPortalConfigure):
		p, err := decode[apigen.LinkCtlPortalConfigureParams](params)
		if err != nil {
			return nil, err
		}
		primary := ""
		if p.PrimaryThreadID != nil && validThreadID(*p.PrimaryThreadID) {
			primary = *p.PrimaryThreadID
		}
		r.svc.configure(p.URLTemplate, primary)
		return apigen.LinkCtlOkResult{Ok: true}, nil
	case string(apigen.MethodProfileMode):
		if r.desk == nil {
			return nil, ctlErr("not_supported", "the desktop is not enabled on this orb")
		}
		p, err := decode[apigen.LinkCtlProfileModeParams](params)
		if err != nil {
			return nil, err
		}
		d := r.desk.set.get(screenArg(p.Screen))
		if d == nil {
			return nil, ctlErr("profile_mismatch", "no screen %q on this orb", screenArg(p.Screen))
		}
		return d.setProfileMode(p)
	case string(apigen.MethodDesktopProxy):
		// 不要求桌面：转发器不依赖桌面，归属规则对所有非桌面来源都是直连。
		if r.browserProxy == nil {
			return nil, ctlErr(CodeNotSupported, "the browser proxy is not running on this orb")
		}
		p, err := decode[apigen.LinkCtlDesktopProxyParams](params)
		if err != nil {
			return nil, err
		}
		return r.browserProxy.configure(p)
	case string(apigen.MethodSnapshotPrepare):
		return r.snapshotPrepare(ctx)
	case string(apigen.MethodWorktreeAdd):
		if r.runner == nil {
			return nil, ctlErr(CodeNotSupported, "worktrees are only available on a runner")
		}
		p, err := decode[apigen.LinkCtlWorktreeAddParams](params)
		if err != nil {
			return nil, err
		}
		return r.worktreeAdd(ctx, reqCtx, p)
	case string(apigen.MethodWorktreeRemove):
		if r.runner == nil {
			return nil, ctlErr(CodeNotSupported, "worktrees are only available on a runner")
		}
		p, err := decode[apigen.LinkCtlWorktreeRemoveParams](params)
		if err != nil {
			return nil, err
		}
		return r.worktreeRemove(ctx, p)
	case string(apigen.MethodComputerStart):
		p, err := decode[apigen.LinkCtlComputerStartParams](params)
		if err != nil {
			return nil, err
		}
		return r.comp.start(ctx, p)
	case string(apigen.MethodComputerCall):
		p, err := decode[apigen.LinkCtlComputerCallParams](params)
		if err != nil {
			return nil, err
		}
		// 调用跟着 link：控制面那头已经断开时取消工具，不让它跑到时限。
		return r.comp.call(reqCtx, p)
	case string(apigen.MethodComputerCancel):
		p, err := decode[apigen.LinkCtlComputerCancelParams](params)
		if err != nil {
			return nil, err
		}
		return r.comp.cancel(p)
	case string(apigen.MethodComputerStop):
		return r.comp.stop(computerStopGrace), nil
	default:
		return nil, link.ErrMethodNotFound
	}
}

// ---- 线程表 ----

func (r *Runtime) threadList() []*thread {
	r.threadsMu.Lock()
	defer r.threadsMu.Unlock()
	out := make([]*thread, 0, len(r.threads))
	for _, t := range r.threads {
		out = append(out, t)
	}
	return out
}

func (r *Runtime) lookupThread(id string) *thread {
	r.threadsMu.Lock()
	defer r.threadsMu.Unlock()
	return r.threads[id]
}

// startResv 是一次 agent.start 的启动预约：从受理到 thread.start 发布监督器（其间要跑登录 shell 等耗时准备）。
// 之后到达的 agent.stop / stopAllAgents 作废它；thread.start 在 t.mu 下复查，作废的预约不再发布监督器。
// 停止方先作废预约、再在 t.mu 下查看监督器，因此两者必有其一：启动看见作废而放弃，或停止看见已发布的监督器并停掉它。
type startResv struct {
	id        string
	cancelled atomic.Bool
}

// reserveStart 登记线程 id 的启动预约；agent 已全部停止（stopAllAgents）时返回已作废的预约。须配对 releaseStart。
func (r *Runtime) reserveStart(id string) *startResv {
	v := &startResv{id: id}
	r.threadsMu.Lock()
	defer r.threadsMu.Unlock()
	if r.agentsClosed {
		v.cancelled.Store(true)
	} else {
		r.starts[v] = struct{}{}
	}
	return v
}

func (r *Runtime) releaseStart(v *startResv) {
	r.threadsMu.Lock()
	delete(r.starts, v)
	r.threadsMu.Unlock()
}

// cancelStarts 作废线程 id 已受理、尚未发布监督器的启动预约。
func (r *Runtime) cancelStarts(id string) {
	r.threadsMu.Lock()
	defer r.threadsMu.Unlock()
	for v := range r.starts {
		if v.id == id {
			v.cancelled.Store(true)
		}
	}
}

// thread 返回（必要时创建并启动）线程对象；dir 为会话目录。
func (r *Runtime) thread(id, dir string) *thread {
	r.threadsMu.Lock()
	defer r.threadsMu.Unlock()
	if t := r.threads[id]; t != nil {
		if t.dir != dir {
			r.log.Warn("thread session dir change ignored", "thread", id, "have", t.dir, "want", dir)
		}
		return t
	}
	t := newThread(r, id, dir)
	t.ctx, t.cancel = context.WithCancel(r.ctx)
	r.threads[id] = t
	go t.forward(t.ctx)
	go t.tail.run(t.ctx)
	return t
}

// CodeForeignThread 是控制面对不该由本 orb 续传的线程返回的 ctl 错误码：快照源 orb 的线程，或已被删除的线程。
const CodeForeignThread = "foreign_thread"

func isForeignThread(err error) bool {
	var ce *link.CtlError
	return errors.As(err, &ce) && ce.Code == CodeForeignThread
}

// dropThread 放弃一个控制面声明不属于本 orb 的线程：移出登记表与线程表，
// 停止其 tailer 与转发器，停掉 agent（不再重启）。之后的 agent.start 会重新登记。
func (r *Runtime) dropThread(t *thread) {
	r.threadsMu.Lock()
	if r.threads[t.id] == t {
		delete(r.threads, t.id)
	}
	r.threadsMu.Unlock()
	if err := r.reg.remove(t.id); err != nil {
		r.log.Warn("persist thread registry failed", "err", err)
	}
	r.log.Warn("control plane reports foreign thread; dropped", "thread", t.id)
	t.cancel()
	go t.stopAgent(5 * time.Second)
}

// stopAllAgents 停掉全部 agent：先作废全部在途启动并拒绝之后的启动，再停已有的监督器。
func (r *Runtime) stopAllAgents(grace time.Duration) {
	r.threadsMu.Lock()
	r.agentsClosed = true
	for v := range r.starts {
		v.cancelled.Store(true)
	}
	r.threadsMu.Unlock()
	var wg sync.WaitGroup
	for _, t := range r.threadList() {
		wg.Add(1)
		go func() {
			defer wg.Done()
			t.stopAgent(grace)
		}()
	}
	wg.Wait()
}

func (r *Runtime) flushTailers(timeout time.Duration) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	var wg sync.WaitGroup
	for _, t := range r.threadList() {
		wg.Add(1)
		go func() {
			defer wg.Done()
			t.tail.flush(ctx)
		}()
	}
	wg.Wait()
}

// baseEnv 是 orbd 子进程（agent、setup 脚本、受管服务）的基础环境：继承 orbd 环境但去掉 orb / runner 令牌；
// 桌面启用时设 DISPLAY=:1，以及 session dbus 与无障碍（AT-SPI）相关变量（M25）。
// runner 形态设 ORYN_RUNNER=1，不设 ORYN_ORB / ORYN_ORB_ID，也不改 HOME。
func (r *Runtime) baseEnv() map[string]string {
	env := map[string]string{}
	for _, kv := range os.Environ() {
		k, v, ok := strings.Cut(kv, "=")
		// 键为空的是 Windows 的各盘当前目录（`=C:=C:\…`），不是真正的变量，不往下传。
		if !ok || k == "" || k == "ORYN_ORB_TOKEN" || k == "ORYN_RUNNER_TOKEN" {
			continue
		}
		env[k] = v
	}
	if r.runner != nil {
		delete(env, "ORYN_ORB")
		delete(env, "ORYN_ORB_ID")
		env["ORYN_RUNNER"] = "1"
		return env
	}
	env["HOME"] = r.home
	env["ORYN_ORB"] = "1"
	env["ORYN_ORB_ID"] = r.cfg.OrbID
	if d := r.desk; d != nil {
		env["DISPLAY"] = desktopDisplay
		// dbus-daemon 可能没装或还没起来：变量照设，GTK 应用连不上总线时只是没有无障碍树。
		env["DBUS_SESSION_BUS_ADDRESS"] = "unix:path=" + d.busPath()
		env["XDG_RUNTIME_DIR"] = d.runtimeDir()
		env["GTK_A11Y"] = "atspi"
		env["ACCESSIBILITY_ENABLED"] = "1"
	}
	// M14：项目连接了 GitHub 时 gh 读 orbd 写的配置（经 gh.sock 代理，令牌由 egress 注入）。
	// 不导出 GH_TOKEN：其它读这个变量的工具会拿占位值直连 GitHub。
	if _, err := os.Stat(filepath.Join(r.ghDir(), "config.yml")); err == nil {
		env["GH_CONFIG_DIR"] = r.ghDir()
	}
	return env
}

// reservedPort 报告端口是否被 orbd 保留：egress 端口、CDP 前门端口、Chromium 当前的 DevTools 端口、浏览器中继与
// 出口转发器（M36）的端口。保留端口不经 portal 暴露，也不能分配给受管服务（M8 计划 2.11）。
func (r *Runtime) reservedPort(port int) bool {
	if port <= 0 {
		return false
	}
	if bp := r.browserProxy; bp != nil && port == bp.port() {
		return true
	}
	if r.egressLn == nil {
		return false
	}
	if tcp, ok := r.egressLn.Addr().(*net.TCPAddr); ok && port == tcp.Port {
		return true
	}
	if d := r.desk; d != nil && d.set.reservedPort(port) {
		return true
	}
	if r.browserRelay != nil && r.browserRelay.reservedPort(port) {
		return true
	}
	return false
}

func envList(m map[string]string) []string {
	out := make([]string, 0, len(m))
	for k, v := range m {
		out = append(out, k+"="+v)
	}
	return out
}
