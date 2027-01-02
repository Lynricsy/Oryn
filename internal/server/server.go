// Package server 组装 orynd 的全部组件（cmd/orynd 与端到端测试共用）。
package server

import (
	"cmp"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/Lynricsy/Oryn/internal/agentcfg"
	"github.com/Lynricsy/Oryn/internal/agy"
	"github.com/Lynricsy/Oryn/internal/agy/agyapi"
	"github.com/Lynricsy/Oryn/internal/agy/host"
	"github.com/Lynricsy/Oryn/internal/aiconsent"
	"github.com/Lynricsy/Oryn/internal/api"
	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/artifacts"
	"github.com/Lynricsy/Oryn/internal/artifacts/office"
	"github.com/Lynricsy/Oryn/internal/artifacts/render"
	"github.com/Lynricsy/Oryn/internal/artifacts/sample"
	"github.com/Lynricsy/Oryn/internal/attachments"
	"github.com/Lynricsy/Oryn/internal/auth"
	"github.com/Lynricsy/Oryn/internal/billing"
	"github.com/Lynricsy/Oryn/internal/bots"
	"github.com/Lynricsy/Oryn/internal/bots/importer"
	"github.com/Lynricsy/Oryn/internal/boxes"
	"github.com/Lynricsy/Oryn/internal/browserproxy"
	"github.com/Lynricsy/Oryn/internal/browserrelay"
	"github.com/Lynricsy/Oryn/internal/cfgkeep"
	"github.com/Lynricsy/Oryn/internal/cfgsync"
	"github.com/Lynricsy/Oryn/internal/characters"
	"github.com/Lynricsy/Oryn/internal/charmaker"
	"github.com/Lynricsy/Oryn/internal/composer"
	"github.com/Lynricsy/Oryn/internal/config"
	"github.com/Lynricsy/Oryn/internal/coord"
	"github.com/Lynricsy/Oryn/internal/coordhost"
	"github.com/Lynricsy/Oryn/internal/crosscheck"
	"github.com/Lynricsy/Oryn/internal/desktop"
	"github.com/Lynricsy/Oryn/internal/diskwatch"
	"github.com/Lynricsy/Oryn/internal/egress"
	"github.com/Lynricsy/Oryn/internal/favicon"
	"github.com/Lynricsy/Oryn/internal/gate"
	"github.com/Lynricsy/Oryn/internal/geoip"
	"github.com/Lynricsy/Oryn/internal/github"
	"github.com/Lynricsy/Oryn/internal/ids"
	"github.com/Lynricsy/Oryn/internal/jobs"
	"github.com/Lynricsy/Oryn/internal/keep"
	"github.com/Lynricsy/Oryn/internal/library"
	"github.com/Lynricsy/Oryn/internal/link"
	"github.com/Lynricsy/Oryn/internal/links"
	"github.com/Lynricsy/Oryn/internal/localgate"
	"github.com/Lynricsy/Oryn/internal/mcpauth"
	"github.com/Lynricsy/Oryn/internal/memory"
	"github.com/Lynricsy/Oryn/internal/memory/relayroute"
	"github.com/Lynricsy/Oryn/internal/modelcat"
	"github.com/Lynricsy/Oryn/internal/notify"
	"github.com/Lynricsy/Oryn/internal/onepassword"
	"github.com/Lynricsy/Oryn/internal/opsconf"
	"github.com/Lynricsy/Oryn/internal/orbs"
	"github.com/Lynricsy/Oryn/internal/orbtls"
	"github.com/Lynricsy/Oryn/internal/ownermem"
	"github.com/Lynricsy/Oryn/internal/patrol"
	"github.com/Lynricsy/Oryn/internal/payments"
	"github.com/Lynricsy/Oryn/internal/portal"
	"github.com/Lynricsy/Oryn/internal/portalhost"
	"github.com/Lynricsy/Oryn/internal/providerlogin"
	"github.com/Lynricsy/Oryn/internal/quota"
	"github.com/Lynricsy/Oryn/internal/realtime"
	"github.com/Lynricsy/Oryn/internal/recap"
	"github.com/Lynricsy/Oryn/internal/redact"
	"github.com/Lynricsy/Oryn/internal/refs"
	"github.com/Lynricsy/Oryn/internal/relayquota"
	"github.com/Lynricsy/Oryn/internal/repos"
	"github.com/Lynricsy/Oryn/internal/research"
	"github.com/Lynricsy/Oryn/internal/rooms"
	"github.com/Lynricsy/Oryn/internal/runnerdist"
	"github.com/Lynricsy/Oryn/internal/sandboxes"
	"github.com/Lynricsy/Oryn/internal/schedule"
	"github.com/Lynricsy/Oryn/internal/search"
	"github.com/Lynricsy/Oryn/internal/secrets"
	"github.com/Lynricsy/Oryn/internal/share"
	"github.com/Lynricsy/Oryn/internal/sshgw"
	"github.com/Lynricsy/Oryn/internal/stats"
	"github.com/Lynricsy/Oryn/internal/store"
	"github.com/Lynricsy/Oryn/internal/threads"
	"github.com/Lynricsy/Oryn/internal/todos"
	"github.com/Lynricsy/Oryn/internal/version"
	"github.com/Lynricsy/Oryn/internal/webui"
	"github.com/Lynricsy/Oryn/internal/workitems"
	"github.com/Lynricsy/Oryn/internal/workstate"
	"github.com/Lynricsy/Oryn/internal/wsarchive"
)

// evalInterval 是 orb 空闲评估周期；0 = orbs 默认（30s）。测试可调小。
var evalInterval time.Duration

// notifyDoneDelay / notifyInputDelay 是通知去抖时长；0 = notify 默认（3s / 2s）。测试可调小。
var notifyDoneDelay, notifyInputDelay time.Duration

// boxesTick / boxesUnlinkedAfter 是 box 对账周期与「ready 却没有 link」多久之后重新拉起；零值 = boxes 默认（30s / 90s）。
// e2e 在 newStack 之前设、t.Cleanup 里还原。
var boxesTick, boxesUnlinkedAfter time.Duration

// sandboxesTick / sandboxesNow 是沙箱对账周期与时钟；零值 = sandboxes 默认（30s / time.Now）。e2e 在 newStack 之前设、
// t.Cleanup 里还原。
var (
	sandboxesTick time.Duration
	sandboxesNow  func() time.Time
)

// scheduleNow / scheduleAfterFunc 是定时（与协调层限速、进度图、主线的静止与收件合并定时器）的时钟；零值 = 真实时钟。e2e 注入。
var (
	scheduleNow       func() time.Time
	scheduleAfterFunc func(d time.Duration, f func()) (stop func())
)

// coordhostConfig 供 e2e 注入协调宿主子进程命令与预绑定的出站监听。
var coordhostConfig func(*coordhost.Config)

// deskParkConfig 只供测试：非 nil 时在 desktop.New 之前改写桌面服务的 Config（M45 e2e 用它缩短 park 循环的周期、
// 换掉空闲判定用的时钟）；零值 = desktop 默认（ParkIdle 15 分钟、ParkInterval 1 分钟、真实时钟）。
var deskParkConfig func(*desktop.Config)

// renderExe 返回带 render-exec 子命令的可执行文件（orynd 自己）；返回空串时控制面渲染停用。
// 测试置空：测试二进制不认 render-exec，被当成 orynd 拉起会把整套测试再跑一遍。
var renderExe = os.Executable

// agyHostOptions 是 M50 agy 宿主的选项；生产为零值（agy-exec 用 orynd 自己）。测试把 Exe 换成编译好的 orynd。
var agyHostOptions host.Options

// researchMineIdle 读 ORYN_RESEARCH_MINE_IDLE（Go duration）：只给 M26 的真机验收缩短挖掘前的静止时长；没设或不合法时为 0
// （= 研究服务的缺省 30 分钟）。
func researchMineIdle() time.Duration {
	d, err := time.ParseDuration(os.Getenv("ORYN_RESEARCH_MINE_IDLE"))
	if err != nil || d <= 0 {
		return 0
	}
	return d
}

// statsNow / statsBudgetInterval 是统计服务的时钟与预算评估周期；零值 = stats 默认（真实时钟 / 60s）。e2e 注入。
var (
	statsNow            func() time.Time
	statsBudgetInterval time.Duration
)

// Server 持有控制面全部组件。
type Server struct {
	Config config.Orynd
	Store  *store.Store
	Vault  *secrets.Vault
	// ChatSecrets 是对话密钥库（/chat-secrets；线程服务写消息前向 Core 注册其中的值）。
	ChatSecrets *secrets.ChatSecrets
	Home        *agentcfg.Home
	Auth        *auth.Service
	Tickets     *auth.Tickets
	Jobs        *jobs.Queue
	Orbs        *orbs.Service
	Threads     *threads.Service
	Attachments *attachments.Service
	// Library 是全局助手文件库（M13）。
	Library *library.Service
	// Characters 是自己做的角色（角色库）。
	Characters *characters.Service
	// CharMaker 做新角色、改做好的角色。
	CharMaker *charmaker.Maker
	// LibrarySync 把文件库同步进协调宿主，并从 orb 取回文件（M13）。
	LibrarySync *library.Syncer
	// Artifacts 是 M14 的 artifact 存储与版本（实时通知经 Hub）。
	Artifacts *artifacts.Service
	// ProjectHomes 是项目级 omp 配置（M12.2）。
	ProjectHomes *agentcfg.ProjectHomes
	// Desktop 是浏览器 Profile 与桌面 WS（M8）。
	Desktop *desktop.Service
	// BrowserProxies 是 M36 orb 桌面浏览器的出口代理（代理的增删改、凭据与测试连通）。
	BrowserProxies *browserproxy.Service
	// BrowserRelay 是 M27 客户端浏览器中继控制面（扩展直连 WS + orb 流桥接）。
	BrowserRelay *browserrelay.Service
	// Host 是协调宿主（M9，内置 provider @host）；Schedules 是定时；Coord 是 Space / 助手 / 宿主工具。
	Host      *coordhost.Host
	Schedules *schedule.Service
	Coord     *coord.Service
	// Stats 是 M10 的统计后台（提交采样、保留期、预算）与 meta / 预算接口。
	Stats *stats.Service
	Work  *workstate.Service
	// Ops 是控制面运维参数的覆盖层（设置 → 回收与存储）：Config 是纯 YAML，Ops.Current() 才是叠上覆盖后的生效值。
	Ops *opsconf.Conf
	// GitHub 是 M14 的 GitHub 集成。
	GitHub *github.Service
	// MCPAuth 是 M43 控制面统一的 MCP OAuth（令牌只在控制面，经出站代理注入）。
	MCPAuth *mcpauth.Service
	// OnePassword 是 1Password 代填登录（op CLI 与主人的账号只在控制面）。
	OnePassword *onepassword.Service
	// Antigravity 是 M50 Antigravity 订阅模型网关（agy 进程与凭据只在控制面）。
	Antigravity    *agy.Service
	ProviderLogins *providerlogin.Service
	// RelayQuotas 读 models.yml 里反代的订阅额度。
	RelayQuotas *relayquota.Service
	// SSH 是 M18 的 SSH 主机目录与控制面 SSH 网关。
	SSH *sshgw.Service
	// Repos 是 M24 的项目仓库裸镜像（克隆、拉取与仓库浏览）。
	Repos *repos.Service
	// Boxes 是 M23 的 box（常驻机器与应用部署）。
	Boxes *boxes.Service
	// Sandboxes 是 M30 的 agent 沙箱。
	Sandboxes *sandboxes.Service
	// WorkspaceArchives 是 M39 的工作区归档（导出加密落盘、导入、比对）与闲置回收的对账循环。
	WorkspaceArchives *wsarchive.Service
	// ConfigCopies 是 orb 里改过的全局 omp 配置的留底。
	ConfigCopies *cfgkeep.Service
	// SessionFiles 是会话附属文件的留存。
	SessionFiles *keep.Service
	// Todos 是项目待办。
	Todos *todos.Service
	// Links 是 M53 的项目关联。
	Links *links.Service
	// Bots 是 M41 的 Bot（主 Bot 即全局助手）
	Bots *bots.Service
	// Rooms 是 M46 的群聊房间（房间、成员与房间行；调度引擎在 Coord 里）。
	Rooms *rooms.Service
	// Memory 是 M16 的内置 Hindsight 记忆（连接设置、状态与 .env 生成）。
	Memory *memory.Service
	// OwnerMemory 是 M17 全局助手的主人记忆（bank `oryn-owner`，连接与 key 与 Memory 共用）。
	OwnerMemory *ownermem.Service
	// Composer 是 M47 输入框的常用语与习惯学习。
	Composer *composer.Service
	// Patrol 是 M49 的巡视与建议（按规则，不调模型）。
	Patrol *patrol.Service
	Recap  *recap.Service
	// Disk 看数据目录所在的盘，快满时在收件箱与设置里提醒
	Disk   *diskwatch.Watcher
	Hub    *realtime.Hub
	Notify *notify.Service
	// Checks 是「做完换人查」。
	Checks *crosscheck.Service
	// Research 是 M26 全局助手的后台研究。
	Research *research.Service
	Share    *share.Service
	// Portal 是 portal 数据面；未配置 portal_domain 时为 nil。
	Portal  *portal.Service
	API     *api.Server
	Handler http.Handler
	// OrbTLS 是 orb link 专用 TLS 监听的服务端配置（orb_tls.listen 为空时为 nil）；OrbCAPEM 是其 CA 证书，
	// 经 spawn 参数下发给 orb。
	OrbTLS   *tls.Config
	OrbCAPEM []byte

	closers []func()
}

// New 打开存储并构造全部组件；调用方负责 Close。
func New(ctx context.Context, cfg config.Orynd) (*Server, error) {
	st, err := store.Open(ctx, cfg.DataDir)
	if err != nil {
		return nil, err
	}
	s := &Server{Config: cfg, Store: st}
	s.closers = append(s.closers, func() { _ = st.Close() })
	if err := s.init(ctx); err != nil {
		s.Close()
		return nil, err
	}
	return s, nil
}

func (s *Server) init(ctx context.Context) error {
	cfg := s.Config
	base, err := portalhost.NewBase(cfg.PublicURL, cfg.PortalDomain)
	if err != nil {
		return err
	}
	// threadPortalTemplate 是线程的 portal 地址模板（短码已代入、保留 {port}）；未启用 portal 时为空。
	threadPortalTemplate := func(threadID string) string {
		code, ok := portalhost.Code(threadID)
		if !base.Enabled() || !ok {
			return ""
		}
		return portalhost.Expand(base.Template(), code, 0)
	}
	box, err := secrets.LoadOrCreate(cfg.DataDir)
	if err != nil {
		return err
	}
	s.Vault = secrets.NewVault(s.Store, box)
	s.ChatSecrets = secrets.NewChatSecrets(s.Store, box)
	if s.Home, err = agentcfg.NewHome(cfg.DataDir); err != nil {
		return err
	}
	if s.ProjectHomes, err = agentcfg.NewProjectHomes(cfg.DataDir); err != nil {
		return err
	}
	if s.Auth, err = auth.NewService(s.Store, cfg.DataDir, cfg.PublicURL); err != nil {
		return err
	}
	s.Tickets = auth.NewTickets()

	s.Jobs = jobs.New(s.Store)
	key, err := orbs.LoadOrCreateTokenKey(cfg.DataDir)
	if err != nil {
		return err
	}
	if len(cfg.OrbTLS.Listen) > 0 {
		if s.OrbTLS, s.OrbCAPEM, err = orbtls.Load(cfg.DataDir, cfg.OrbTLS.ListenIPs(), cfg.OrbTLS.Hosts); err != nil {
			return err
		}
	}
	// 协调宿主 /mcp/ 路由的凭据（M19 D10）：每次启动随机生成，只交给全局助手的 agent（协调宿主随 orynd 一起重启）。
	// researchToken 是后台研究的 /mcp/ 凭据（M26）：出站代理只放行研究可用的工具，只交给 MCP 运行里的私有研究员。
	mcpToken := ids.Token("mcp")
	researchToken := ids.Token("mcr")
	// 支付（Bots 的支付宝与 Link）：凭据只在控制面。下发与协调服务读装饰过的配置（托管的 Link 作为 botsOnly MCP 补进
	// mcp.json），文件编辑与变更检测仍读原件。s.Coord 在后面才构造，回调晚绑定；Link 子进程在 init 末尾 pay.Start 才拉起，
	// 它就绪时的回调不会碰到还没装配完的 s.Coord。
	pay, err := payments.New(payments.Config{
		Store: s.Store, Home: s.Home, Alipay: cfg.Alipay, AlipayHome: cfg.AlipayHome(),
		Link: cfg.Link, LinkDir: cfg.LinkDir(), LinkPort: cfg.LinkPort(),
		OnChange: func() { s.Coord.RefreshAssistants(context.Background()) },
	})
	if err != nil {
		return fmt.Errorf("支付：%w", err)
	}
	s.closers = append(s.closers, pay.Close)
	botsHome := pay.BotsHome()
	setup := &orbs.DefaultSetup{
		Store: s.Store, Home: botsHome, Vault: s.Vault, Projects: s.ProjectHomes,
		CoordinatorEgressAddr:    fmt.Sprintf("127.0.0.1:%d", cfg.Coordinator.EgressPort),
		CoordinatorWebAllow:      lowerAll(cfg.Coordinator.WebAllowHosts),
		CoordinatorMCPToken:      mcpToken,
		CoordinatorResearchToken: researchToken,
		PublicURL:                cfg.PublicURL,
		// 全局助手的内置技能 oryn（只下发到协调宿主）
		CoordinatorSkill: coord.SkillFiles,
		// M41：主 Bot 自己写的技能（s.Bots 在后面才构造，回调晚绑定）
		BotSkills: func(ctx context.Context) (map[string][]byte, error) { return s.Bots.SkillFiles(ctx) },
		// 控制面托管的模型提供商在 orbs 之后构造，回调晚绑定。
		Builtins: s.modelBuiltins,
	}
	// 运维参数覆盖层须在第一个用到这些参数的服务（orbs）之前建立
	if s.Ops, err = opsconf.New(ctx, s.Store, cfg); err != nil {
		return err
	}
	live := s.Ops.Current()
	s.Orbs = orbs.New(orbs.Config{
		Idle: live.Idle, Defaults: cfg.OrbDefaults, PublicURL: cfg.PublicURL, TokenKey: key, EvalInterval: evalInterval,
		PortalURLTemplate: base.Template(), Snapshots: live.Snapshots, Pool: cfg.Pool, OrbCAPEM: string(s.OrbCAPEM),
		OrbdDist: func(platform string) (io.ReadCloser, error) {
			bin, _, err := runnerdist.Embedded().Open(platform)
			return bin, err
		},
	}, s.Store, s.Jobs, setup, s.Vault)
	s.Orbs.SetWebConsent(aiconsent.NewGate(s.Store).Check)
	// M50：Antigravity 网关。状态变化（启用、登录、名单、账号）经全局 omp-home 下发流程刷新各 orb 的 models.yml 与出站路由
	agyCfg := cfg.Antigravity
	agyCfg.Dir = cfg.AntigravityDir()
	if s.Antigravity, err = agy.New(agy.Config{
		Antigravity: agyCfg, Store: s.Store, Version: version.Version,
		Apply: s.builtinModelsChanged, HostOptions: agyHostOptions,
	}); err != nil {
		return err
	}
	s.closers = append(s.closers, s.Antigravity.Close)
	s.Orbs.SetAntigravity(s.Antigravity)
	if cfg.Coordinator.OmpPath != "" {
		s.ProviderLogins = providerlogin.New(filepath.Join(cfg.DataDir, "provider-logins"), cfg.Coordinator.OmpPath,
			s.builtinModelsChanged)
		s.closers = append(s.closers, s.ProviderLogins.Close)
		s.Orbs.SetProviderHandler(s.ProviderLogins.Handler)
		s.ProviderLogins.Restore()
	}
	s.Orbs.SetBuiltinBilling(s.builtinBilling)
	s.RelayQuotas = relayquota.New(relayquota.Config{Store: s.Store, Vault: s.Vault, Models: s.modelsFile})
	s.closers = append(s.closers, s.RelayQuotas.Close)
	s.Orbs.SetQuotaObserver(s.RelayQuotas.Observe)
	s.Orbs.OnOmpApplied(func(rep orbs.ApplyReport) {
		if rep.ProjectID == "" && slices.Contains(rep.Changed, agentcfg.ModelsFile) {
			s.RelayQuotas.Reconcile(context.Background())
		}
	})
	// 线程服务须在 orb 服务接受 link / 发出事件之前构造：它在构造时注册 entries.* / agent.* 处理器
	s.Threads = threads.New(threads.Config{
		DataDir: cfg.DataDir, WakeOnFocus: live.Idle.WakeOnFocus, PortalURLTemplate: threadPortalTemplate, Memory: lazyMemory{s},
		Projects: s.ProjectHomes, Billing: s.Orbs.ModelBilling,
		BoxThreadsChanged: func() {
			if s.Boxes != nil {
				s.Boxes.Touch()
			}
		},
		ThreadRetired: func(threadID string, deleted bool) {
			if deleted && s.Host != nil {
				s.Host.ConversationDeleted(threadID)
			}
			if s.Sandboxes != nil {
				s.Sandboxes.ThreadRetired(threadID, deleted)
			}
			if s.Coord != nil {
				s.Coord.QuestionThreadRetired(threadID)
			}
		},
		SpaceMoved: func(ctx context.Context) {
			if s.Schedules != nil {
				s.Schedules.ScopeChanged(ctx)
			}
		},
		ProjectTodosChanged: func(id string) { s.Todos.Notify(id) },
		Swap:                threads.SwapConfig{RetainOld: cfg.Swap.RetainOld.D(), QuiesceTimeout: cfg.Swap.QuiesceTimeout.D(), ProbeTimeout: cfg.Swap.ProbeTimeout.D()},
	}, s.Store, orbsAdapter{s.Orbs})
	// 项目待办：s.Hub 在后面才构造，回调晚绑定
	s.Todos = todos.New(todos.Config{Changed: func(id string) {
		if s.Hub != nil {
			s.Hub.ProjectTodosChanged(id)
		}
		if s.Coord != nil {
			s.Coord.ProjectTodosChanged(id)
		}
	}}, s.Store)
	// M53 项目关联：同样晚绑定 s.Hub；关联两端的项目各推一条
	s.Links = links.New(links.Config{Changed: func(id string) {
		if s.Hub != nil {
			s.Hub.ProjectLinksChanged(id)
		}
	}}, s.Store)
	s.Threads.SetLinks(s.Links)
	if s.ProviderLogins != nil {
		s.ProviderLogins.OnCredentials(s.Threads.RecoveryCredentials)
	}
	s.Vault.AfterPut = func(name string) {
		if provider, ok := strings.CutPrefix(name, "omp/models/"); ok {
			if provider, ok = strings.CutSuffix(provider, "/apiKey"); ok {
				s.Threads.RecoveryCredentials(provider, true, false)
			}
		}
	}
	// M41：Bot 的身份与技能；M44 加专职 Bot 的列表变化与归档连带（主线、卡片、定时）。s.Hub、s.Coord 在后面才构造，回调晚绑定
	identityChanged := func(botID string) {
		if s.Hub != nil {
			s.Hub.AssistantIdentityChanged(botID)
		}
		if s.Coord != nil {
			s.Coord.OnBotChanged(context.Background(), botID)
		}
	}
	if s.Characters, err = characters.New(s.Store, cfg.DataDir, identityChanged); err != nil {
		return fmt.Errorf("characters: %w", err)
	}
	s.Bots = bots.New(bots.Config{
		IdentityChanged: identityChanged,
		CharacterStill: func(ctx context.Context, id string) (string, bool) {
			still, err := s.Characters.Still(ctx, id)
			return still, err == nil
		},
		Changed: func() {
			if s.Hub != nil {
				s.Hub.BotsChanged()
			}
		},
		SkillsChanged: func(botID string) {
			if s.Coord != nil {
				s.Coord.OnBotChanged(context.Background(), botID)
			}
		},
		OnArchived: func(botID string, archived bool) {
			if s.Coord != nil {
				s.Coord.OnBotArchived(context.Background(), botID, archived)
			}
		},
	}, s.Store)
	// M23：box。须在 ctl 方法登记（box.call 与 ssh.call 同处）之前构造，并在 orb 服务接受 link 之前注册闸门；
	// s.Hub 在后面才构造，回调晚绑定
	s.Boxes = boxes.New(boxes.Config{
		Base: base, Box: box,
		OwnerStopped: func(id string) { s.Threads.ReconcileOwnerStop(id) },
		Changed: func() {
			if s.Hub != nil {
				s.Hub.BoxesChanged()
			}
		},
		// M23 4.1：改成私有、下线时断开该 app 的匿名连接；未启用 portal 时 s.Portal 为 nil
		DropApp: func(app string) {
			if s.Portal != nil {
				s.Portal.DropApp(app)
			}
		},
		Tick: boxesTick, UnlinkedAfter: boxesUnlinkedAfter,
	}, s.Store, s.Orbs, boxThreads{s.Store})
	// M30：agent 沙箱。owner orb 内的调用经 sandbox 流到达；s.Hub 在后面才构造，回调晚绑定
	s.Sandboxes = sandboxes.New(sandboxes.Config{
		Sandbox: cfg.Sandbox,
		Changed: func(threadID string) {
			if s.Hub != nil {
				s.Hub.SandboxesChanged(threadID)
			}
		},
		Tick: sandboxesTick, Now: sandboxesNow,
	}, s.Store, s.Orbs)
	s.Orbs.HandleStream(link.StreamSandbox, s.Sandboxes.OnStream)
	// M39：工作区归档。总量上限每次判定时读运维参数的生效值；启动时先把中断的导出置 failed 并清掉残留文件
	ops := s.Ops
	minFree := func() int64 { return int64(cmp.Or(ops.Current().Repos.MinFreeGB, 2)) << 30 } // 与仓库镜像同一条留空线
	s.Jobs.MinFreeBytes = minFree
	if s.WorkspaceArchives, err = wsarchive.New(wsarchive.Config{
		Dir: filepath.Join(cfg.DataDir, wsarchive.DirName), Box: box,
		MaxTotalBytes: func() int64 { return ops.Current().Workspace.ArchiveMaxTotalBytes() },
		DiskFree:      func() (int64, error) { return repos.FreeBytes(cfg.DataDir) },
		MinFree:       minFree,
	}, s.Store, s.Orbs); err != nil {
		return err
	}
	if err := s.WorkspaceArchives.Recover(ctx); err != nil {
		return err
	}
	// M39 S5：闲置回收。参数取运维参数的生效值（下面的订阅里热更新）；维护唤醒不拉起 agent、维护期内的用户活动取消回收、
	// 线程删除后释放没人引用的归档、Orb.reclaimAt，都经线程服务的钩子
	s.WorkspaceArchives.SetWorkspace(ops.Current().Workspace)
	s.WorkspaceArchives.EnableReclaim(s.Orbs, s.Sandboxes)
	s.Threads.SetReclaimer(s.WorkspaceArchives)
	s.Orbs.SetReclaimCanceler(s.Threads.CancelReclaim)
	// M18：SSH 主机与网关。主机变化经 omp 下发链路推到 orb（ssh.json 摘要参与比较，线程据此 reload_plugins）；
	// 回调在被调用时才取 s.Orbs / s.Hub（s.Hub 在后面才构造）
	if s.SSH, err = sshgw.New(sshgw.Config{
		Box: box, DataDir: cfg.DataDir,
		Apply:   func(projectID string) { s.Orbs.ScheduleOmpApply(projectID) },
		Changed: func() { s.Hub.SshChanged() },
	}, s.Store, s.Orbs); err != nil {
		return err
	}
	setup.SSH = s.SSH
	// M21：runner 的无密钥投递校验与分享前扫描同一来源；runner 线程的 SSH 身份与项目层附加交付
	secretSrc := shareSecrets{s.Vault, s.SSH}
	setup.KnownSecrets = secretSrc.All
	s.Threads.SetRunnerAgent(runnerAgent{Service: s.SSH, orbs: s.Orbs, secrets: secretSrc})
	// config.keep：重写 orb 的 omp 配置之前给改过的文件留底
	known := secrets.NewKnown(s.Store, box, share.DeriveRoleKeySecret(key))
	s.ConfigCopies = cfgkeep.New(cfgkeep.Config{Box: box, Secrets: known, Global: s.Home, Projects: s.ProjectHomes, Reach: s.Orbs.ConfigReach, Changed: s.Orbs.ConfigKept}, s.Store)
	s.Orbs.HandleRequest(string(apigen.MethodConfigKeep), s.ConfigCopies.OnKeep)
	// 会话附属文件（local://、大输出全文、旁问记录）每轮结束后存一份
	s.SessionFiles = keep.New(keep.Config{
		DataDir: cfg.DataDir, Box: box, MinFree: minFree, Changed: s.Orbs.ConfigKept,
		DiskFree: func() (int64, error) { return repos.FreeBytes(cfg.DataDir) },
		DiskSize: func() (int64, error) { return repos.DiskBytes(cfg.DataDir) },
	}, s.Store, s.Orbs)
	s.Threads.SetSessionFiles(s.SessionFiles)
	s.Threads.AddObserver(s.SessionFiles)
	s.Orbs.HandleStream(link.StreamSSH, s.SSH.ServeStream)
	// ssh.call：orb 内 agent 的 ssh_exec_many（runner 的 link 不放行，见 orbs.runnerRequests）
	s.Orbs.HandleRequest(string(apigen.MethodSSHCall), s.SSH.OnCall)
	// box.call：orb 内 `oryn boxes …`（M23；runner 的 link 不放行）
	s.Orbs.HandleRequest(string(apigen.MethodBoxCall), s.Boxes.OnCall)
	if s.Attachments, err = attachments.New(s.Store, cfg.DataDir, s.Orbs, cfg.Attachments.MaxBytes()); err != nil {
		return err
	}
	s.Threads.SetAttachments(s.Attachments)
	s.Threads.SetChatSecrets(s.ChatSecrets)
	// M12.2：/omfg 保存的规则由控制面读回并写入中央（全局 omp-home 或项目层）；M13：写入后同样立即下发
	s.Threads.SetConfigSync(&cfgsync.Saver{
		Store: s.Store, Orbs: s.Orbs, Global: s.Home, Projects: s.ProjectHomes, Vault: s.Vault,
		Applied: s.Orbs.ScheduleOmpApply,
	})
	// M13：agent-config 写入后防抖下发到运行中的 orb，再按变化让会话 reload_plugins 或标为需重启
	if err := s.Orbs.EnableOmpApply(orbs.OmpApplyConfig{
		Home: s.Home, Projects: s.ProjectHomes, Dir: filepath.Join(cfg.DataDir, "omp-home-applied"),
		SSHState: s.SSH.LayerState, Builtins: s.modelBuiltins,
	}); err != nil {
		return err
	}
	s.Orbs.OnOmpApplied(func(rep orbs.ApplyReport) { s.Threads.ConfigApplied(context.Background(), rep) })
	if s.Library, err = library.New(s.Store, cfg.DataDir, s.Attachments); err != nil {
		return err
	}
	// 同步器在 orb 服务接受 link 之前注册 library 流的处理器
	s.LibrarySync = library.NewSyncer(s.Library, s.Orbs)
	s.Threads.SetLibrary(library.ThreadFiles{S: s.Library, Sync: s.LibrarySync})
	// M36：浏览器出口代理（凭据用主密钥加密，只在控制面）。在 orb 服务接受 link 之前注册 browser_proxy 流与 hello 时
	// 下发用的有效出口计算；Profile 绑定或 Profile 的代理变了时经 desktop 的回调重新下发。配了城市库时出口带上时区。
	bpCfg := browserproxy.Config{Box: box, Settings: cfg.BrowserProxy}
	if cfg.BrowserProxy.GeoIPDB != "" {
		geo, err := geoip.Open(cfg.BrowserProxy.GeoIPDB)
		if err != nil {
			return fmt.Errorf("browser_proxy.geoip_db: %w", err)
		}
		s.closers = append(s.closers, func() { _ = geo.Close() })
		bpCfg.Timezone = geo.Timezone
	}
	if s.BrowserProxies, err = browserproxy.New(bpCfg, s.Store, s.Orbs); err != nil {
		return err
	}
	s.Orbs.HandleStream(link.StreamBrowserProxy, s.BrowserProxies.ServeStream)
	s.Orbs.SetDesktopProxyResolver(s.BrowserProxies.Resolver)
	// 浏览器 Profile（M8）：在 orb 服务接受 link 之前注册生命周期钩子
	deskCfg := desktop.Config{
		DataDir: cfg.DataDir, Box: box, Valid: s.Auth,
		BindingChanged:      func(ctx context.Context, orbID string) { _ = s.BrowserProxies.Apply(ctx, orbID) },
		ProfileProxyChanged: s.BrowserProxies.ApplyProfile,
	}
	if deskParkConfig != nil {
		deskParkConfig(&deskCfg)
	}
	if s.Desktop, err = desktop.New(deskCfg, s.Store, s.Orbs, s.Tickets); err != nil {
		return err
	}
	s.closers = append(s.closers, s.Desktop.Close)
	s.Threads.SetProfiles(s.Desktop)
	// M37：热换改绑时移交 Profile 租约与桌面出口覆盖；M39：恢复工作区时读归档、导入。之后才续作重启前
	// 未结束的搬迁（归档服务已在上面 Recover：中断的导出已置 failed）
	s.Threads.SetHandOver(s.Desktop)
	s.Threads.SetWorkspaceArchives(s.WorkspaceArchives)
	if err := s.Threads.SettleLegacyRedactions(ctx); err != nil {
		return err
	}
	if err := s.Threads.StartSwaps(); err != nil {
		return err
	}
	// M36：orb 内 `oryn profile ls|use|none`（runner 的 link 不放行，见 orbs.runnerRequests）
	s.Orbs.HandleRequest(string(apigen.MethodDesktopProfileList), s.Desktop.OnProfileList)
	s.Orbs.HandleRequest(string(apigen.MethodDesktopProfileUse), s.Desktop.OnProfileUse)
	// login.list / login.get：orb 内 browser_login 代填登录（凭据只在控制面；runner 的 link 不放行，见 orbs.runnerRequests）
	if s.OnePassword, err = onepassword.New(onepassword.Config{Store: s.Store, Box: box, DataDir: cfg.DataDir}); err != nil {
		return fmt.Errorf("1Password：%w", err)
	}
	s.Orbs.HandleRequest(string(apigen.MethodLoginList), s.OnePassword.OnLoginList)
	s.Orbs.HandleRequest(string(apigen.MethodLoginGet), s.OnePassword.OnLoginGet)
	s.Auth.Subscribe(s.Desktop.Revoke)
	s.Auth.Subscribe(s.SSH.Revoke)
	// 吊销时同时作废该主体未兑换的 WS 票据，连接登记后再向库复核一次主体（H3）
	s.Auth.Subscribe(s.Tickets.Revoke)
	// 吊销桌面设备时删除它托管的 runner（本机 Agent）；订阅回调不得阻塞，放到后台
	s.Auth.Subscribe(func(kind, id string) {
		if kind != auth.KindDevice {
			return
		}
		go func() {
			if err := s.Orbs.DeleteDeviceRunner(context.Background(), id); err != nil {
				slog.Warn("删除已吊销设备的 runner 失败", "device", id, "err", err)
			}
		}()
	})
	s.Hub = realtime.New(s.Threads, s.Tickets, revocations{s.Auth}, s.Auth)
	// M27：客户端浏览器中继（须在 orb link / 鉴权订阅之前挂钩）
	s.BrowserRelay = browserrelay.New(browserrelay.Config{Valid: s.Auth, Hub: s.Hub, Deliver: s.Threads}, s.Store, s.Orbs, s.Tickets)
	s.closers = append(s.closers, s.BrowserRelay.Close)
	s.Auth.Subscribe(s.BrowserRelay.Revoke)
	s.Orbs.Subscribe(s.BrowserRelay.OnOrbEvent)
	if s.Artifacts, err = artifacts.New(artifacts.Config{DataDir: cfg.DataDir, PublicURL: cfg.PublicURL}, s.Store, s.Hub); err != nil {
		return err
	}
	// 实时画布：观看者变化与 artifact.canvas 经 Hub；关停时把未落版本的画布操作写成版本（在关库之前）
	s.Artifacts.AttachCanvasHub(s.Hub)
	s.closers = append(s.closers, s.Artifacts.FlushCanvases)
	// 在场（步骤 6.7）：观看者与 agent 活动合并成 artifact.activity 发给观看者；回合结束的清理在 RunActivity 里
	s.Artifacts.AttachActivityHub(artifactViewers{s.Hub})
	// 用户同意（步骤 7.3）：files / sample 的同意请求发给观看者；没人在看时直接按拒绝处理
	s.Artifacts.AttachConsentHub(artifactViewers{s.Hub})
	// files 能力（步骤 7.4）：经 orb 本机 API 只读地取创建线程的工作目录
	s.Artifacts.AttachOrbFS(s.Orbs)
	// sample 能力（步骤 7.5）：控制面用钉住的 Core（coordinator.omp_path）一次性回答页面的问题，不经过 orb
	s.Artifacts.AttachSampler(sample.New(sample.Config{
		OmpPath: cfg.Coordinator.OmpPath, Home: s.Home, Vault: s.Vault,
		Builtins: s.modelBuiltins, Antigravity: s.Antigravity.Handler, ProviderHandler: s.providerHandler,
	}))
	// artifact.call（orb / Runner 内 agent 的 artifact 工具）：须在 orb 服务接受 link 之前注册
	s.Artifacts.RegisterOrbMethod(s.Orbs, s.LibrarySync)
	s.Notify, err = notify.New(notify.Config{
		PublicURL: cfg.PublicURL, DataDir: cfg.DataDir, Box: box, DoneDelay: notifyDoneDelay, InputDelay: notifyInputDelay,
		Gateway:  notify.GatewayConfig{Origin: cfg.Push.Gateway.URL},
		Presence: &s.Threads.Presence,
		// M46：主人正打开着的房间不发通知
		RoomWatched: s.Hub.RoomWatched,
	}, s.Store, s.Threads, s.Hub)
	if err != nil {
		return err
	}
	// M9：协调宿主（进程内认领 @host 的任务）→ 定时 → 协调层；观察者按 notify、定时、协调的顺序注册。
	// 协调层在构造时向 orbs 注册 orb 内的 thread.* / schedule.* ctl 方法，须在接受 link 之前。
	hostCfg := coordhost.ConfigFrom(cfg, "")
	if coordhostConfig != nil {
		coordhostConfig(&hostCfg)
	}
	s.Host = coordhost.New(hostCfg, s.Store, s.Jobs, s.Orbs)
	s.Host.SetRebuildHome(s.Threads.RebuildCoordinatorHome)
	// 运行前闸门：本机沙箱（orynd schedule-gate 子进程，工作目录是数据目录 gates/ 的副本）与 SSH 网关两种执行位置
	localGate, err := localgate.New(localgate.Config{GatesDir: filepath.Join(cfg.DataDir, "gates")})
	if err != nil {
		return err
	}
	s.closers = append(s.closers, func() { _ = localGate.Close() })
	s.Schedules = schedule.New(schedule.Config{
		Now: scheduleNow, AfterFunc: scheduleAfterFunc,
		DeliverTimeout: cfg.Schedule.DeliverTimeout.D(), MaxFailures: cfg.Schedule.MaxFailures,
		Changed: s.Hub.SchedulesChanged,
		// M19 3.3：交给助手的运行结果进主线（coord 晚于 schedule 构造，用闭包）
		HandOff: func(ctx context.Context, h schedule.HandOff) { s.Coord.PostToMain(ctx, h) },
		SSHGate: s.SSH, LocalGate: localGate,
		// M31：入站 Webhook 的调用地址与签名密钥
		PublicURL: cfg.PublicURL, Box: box,
	}, s.Store, s.Threads, s.Orbs, s.Notify)
	s.Coord = coord.New(coord.Config{Now: scheduleNow, AfterFunc: scheduleAfterFunc, Model: cfg.Coordinator.Model, PublicURL: cfg.PublicURL,
		Watching: s.Notify.Watching, OpenInApp: s.Hub.OpenInApp, SpaceNotesChanged: s.Hub.SpaceNotesChanged,
		PostSystem: s.Notify.PostSystem,
		MCPToken:   mcpToken, ResearchMCPToken: researchToken, KeepWarm: coord.KeepWarmEvery},
		s.Store, s.Threads, s.Orbs, s.Host, s.Schedules)
	s.Coord.SetLibrary(s.Library, s.LibrarySync)
	s.Coord.SetArtifacts(s.Artifacts)
	s.Coord.SetAgentConfig(botsHome, s.Vault)
	// M56：Space 协调者读线程内容前按值脱敏，密钥库部分与分享前扫描同一来源
	s.Coord.SetReadSecrets(s.ChatSecrets, secretSrc)
	s.Coord.SetGateSealer(box)
	s.Coord.SetAlipay(pay.Alipay)
	s.Orbs.OnOmpApplied(s.Coord.ConfigApplied)
	s.Orbs.OnOmpApplied(func(rep orbs.ApplyReport) {
		if rep.ProjectID == "" && slices.Contains(rep.Changed, agentcfg.MCPFile) {
			pay.Refresh()
		}
	})
	s.Coord.SetMachines(coord.OrbMachines{Service: s.Orbs, Q: s.Store.Q})
	// M45：Bot 的屏借用 Profile、Bot 归档时 park 它的屏
	s.Coord.SetScreens(s.Desktop)
	s.Coord.SetBoxes(s.Boxes)
	// M49：事项（变化 → work_items.changed）
	s.Coord.SetWorkItems(workitems.New(workitems.Config{Now: scheduleNow, Changed: s.Hub.WorkItemsChanged}, s.Store))
	s.Coord.SetTodos(s.Todos)
	s.Coord.SetQuestionsChanged(s.Hub.OwnerQuestionsChanged)
	s.Coord.SetOwnerNotices(s.Notify)
	s.Coord.SetBots(s.Bots)
	// M41 D3：主线每条说出口的消息在没人看主线时推送（正文就是这条消息）
	s.Coord.SetMainPush(func(ctx context.Context, threadID, text string) {
		if err := s.Notify.PostThread(ctx, threadID, notify.KindDone, text); err != nil {
			slog.Warn("推送主线消息失败", "thread", threadID, "err", err)
		}
	})
	s.Threads.SetResizeNotify(func(ctx context.Context, threadID, body string) {
		if err := s.Notify.PostThreadDecision(ctx, threadID, body); err != nil {
			slog.Warn("推送换配置申请失败", "thread", threadID, "err", err)
		}
	})
	s.Threads.SetSendOutcomes(s.Notify.SendOutcomes)
	s.Threads.SetCoordinator(s.Coord)
	s.Threads.AddObserver(s.Notify)
	if err := s.Threads.StartHeldAnswers(box, s.Coord, s.Notify, s.Hub.HeldAnswerChanged); err != nil {
		return err
	}
	s.Threads.AddObserver(s.Schedules)
	s.Threads.AddObserver(s.Coord)
	// M26：后台研究（研究员对话由 coord 实现 research.Host；研究运行的回合终态经 Observer 回来）
	s.Research = research.New(research.Config{
		Now: scheduleNow, AfterFunc: scheduleAfterFunc, Store: s.Store, Host: s.Coord, Notifier: s.Notify,
		WebAccess: s.Coord.WebAccess, MineIdle: researchMineIdle(),
	})
	s.Coord.SetResearch(s.Research, s.Research)
	s.Threads.AddObserver(s.Research)
	s.Checks = crosscheck.New(s.Store, s.Threads, s.Orbs, s.Notify, func() []agentcfg.KnownRole {
		b, _, err := s.Home.Get(agentcfg.ConfigFile)
		if err != nil {
			return nil
		}
		known, _ := agentcfg.ParseKnownRoles(b)
		return known
	})
	s.Notify.SetReviews(s.Checks.Holding)
	s.Coord.SetReviews(s.Checks)
	s.Checks.SetMoved(s.Coord.ReviewMoved)
	s.Threads.SetReviewAnswered(s.Checks.Answered)
	s.Threads.SetKnownSecrets(known)
	s.Checks.SetSecrets(func(ctx context.Context) (*redact.Redactor, error) {
		set, err := known.Load(ctx)
		if err != nil {
			return nil, err
		}
		return set.Redactor, nil
	})
	s.Threads.AddObserver(s.Checks)
	// M14：GitHub 集成（webhook、轮询、回流在 Run 里；线程按自动化身份给新 orb 取 GitHub 身份）
	s.GitHub = github.New(github.Config{
		PublicURL: cfg.PublicURL, APIURL: cfg.GitHub.APIURL, WebURL: cfg.GitHub.WebURL, Box: box, Changed: s.Hub.GitHubChanged,
		HandOff: func(ctx context.Context, h schedule.HandOff) { s.Coord.PostToMain(ctx, h) },
	}, s.Store, s.Threads, s.Notify)
	s.Threads.SetGitHub(s.GitHub)
	// orb 的 setup 计划与出站代理：工作 orb 下发 gh 登录名、提交身份，出站代理注入身份槽位的 OAuth 令牌
	setup.GitHub = s.GitHub
	s.Orbs.SetGitHub(s.GitHub)
	// M15 4.3：issue 任务进入终态时冻结 orb；GitHub 投递的回合结束时检查完成提醒
	s.GitHub.SetOrbs(githubOrbs{s.Orbs})
	s.Threads.AddObserver(s.GitHub.TurnObserver())
	// M43：控制面统一的 MCP OAuth。授权完成后撤回等它的授权卡片，并让引用该服务器的会话重连
	s.MCPAuth = mcpauth.New(mcpauth.Config{Store: s.Store, Box: box, PublicURL: cfg.PublicURL})
	s.Orbs.SetMCPAuth(s.MCPAuth)
	s.Coord.SetMCPAuth(s.MCPAuth, s.ProjectHomes)
	s.MCPAuth.OnAuthorized(func(key string) {
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
		defer cancel()
		s.Coord.MCPAuthorized(ctx, key)
		s.Threads.ReconnectMCP(s.Orbs.MCPRouteUsers(key))
	})
	// M16：内置 Hindsight 记忆。Hindsight 的 key 用 Box 加密存库；没有总超时（网关转发的 reflect 可能很慢），
	// 探测与转发各自用 context 限时
	// 模型中转按控制面 models.yml 的出站路由解析模型的协议与上游（密钥注入与脱敏沿用 egress）；记忆的对话请求经钉住的
	// Core 网关（`omp auth-gateway stdio`）转发，思考档位由 Core 按模型换成上游参数。没配 omp_path 时记忆 LLM 中转 503
	memRoutes := relayroute.New(s.Home, s.Vault)
	memRoutes.SetAntigravity(s.modelBuiltins, s.Antigravity.Handler)
	memRoutes.SetProviderHandler(s.providerHandler)
	var memGateway func(context.Context, string, []byte) (memory.GatewayReply, error)
	if gw := memRoutes.Gateway(cfg.Coordinator.OmpPath); gw != nil {
		memGateway = gw.Do
		s.closers = append(s.closers, gw.Close)
	}
	// M42：守门人审查模型由控制面直连（D3）：上游与凭据注入沿用这套模型路由；模型按全局 config.yml 的 modelRoles 解析
	// guard → smol → default。
	s.Coord.SetGate(gate.New(gate.Config{
		Upstream: memRoutes,
		Models: func(context.Context) ([]gate.ModelRef, error) {
			b, _, err := s.Home.Get(agentcfg.ConfigFile)
			if err != nil {
				return nil, fmt.Errorf("%w: %v", gate.ErrModelUnresolved, err)
			}
			return gate.ResolveModels(b, gate.GuardRole)
		},
	}))
	// M46：群聊房间。新行与房间变化经 Hub 推给客户端，新行另交给通知（Bot 的文本帖按触发去抖、主人在看时不发）；主人发言与
	// 成员变化交给协调层的调度引擎（派发成员回合、刷新提示词）。open 行的判官同守门人一样由控制面直连模型，模型按 config.yml
	// 解析 smol → default（拍板 R1）
	s.Rooms = rooms.New(rooms.Config{
		Store: s.Store, Now: scheduleNow, Changed: s.Hub.RoomsChanged,
		Message: func(roomID string, seq int64) {
			s.Hub.RoomMessage(roomID, seq)
			s.Notify.PostRoom(roomID, seq)
		},
		OwnerPosted:    s.Coord.RoomOwnerPosted,
		MembersChanged: s.Coord.RoomMembersChanged,
	})
	smolCaller := gate.NewCaller(gate.Config{
		Upstream: memRoutes,
		Models: func(context.Context) ([]gate.ModelRef, error) {
			b, _, err := s.Home.Get(agentcfg.ConfigFile)
			if err != nil {
				return nil, fmt.Errorf("%w: %v", gate.ErrModelUnresolved, err)
			}
			return gate.ResolveModels(b, gate.JudgeRole)
		},
	})
	s.Coord.SetRooms(s.Rooms, rooms.NewJudge(smolCaller))
	// 主线回合标题（缺省开，开关在全局助手设置）：回合结束后用同一个 smol 入口在后台写标题与一句结果，生成后推 main.turn_title
	s.Coord.SetTurnTitles(smolCaller, s.Hub.MainTurnTitle)
	if err := s.setCharMaker(cfg.DataDir, memRoutes); err != nil {
		return fmt.Errorf("character maker: %w", err)
	}
	// 通知摘要（缺省关闭，开关、超时、模型与思考档位在设置页）：独立于 smol，设置里没选模型时只用 config.yml 的 default 角色
	s.Notify.SetSummaryModel(gate.NewCaller(gate.Config{
		Upstream: memRoutes,
		Models: func(context.Context) ([]gate.ModelRef, error) {
			b, _, err := s.Home.Get(agentcfg.ConfigFile)
			if err != nil {
				return nil, fmt.Errorf("%w: %v", gate.ErrModelUnresolved, err)
			}
			return gate.ResolveModels(b, "default")
		},
	}))
	// M42 S4：MCP 面的守门人：出站代理的 tools/call 经 coord 审查，tools/list 按工具级 deny 与按 Bot 的访问规则剔除工具；批准后由 orynd 重放；
	// 设置页的工具列表与出站代理共用同一份注解缓存
	s.Orbs.SetMCPGate(s.Coord)
	s.Coord.SetMCPTools(s.Orbs.MCPTools())
	s.Coord.OnGateExec(gate.SurfaceMCP, mcpGateExec(s.Orbs))
	// 钱包：wallet_card 由控制面直连协调宿主的 Link MCP 服务器取一次性虚拟卡
	s.Coord.SetWallet(s.Orbs)
	// M42 S6：守门人设置写入（设置页整体替换、卡上「批准并记住」）后通知其它客户端刷新
	s.Coord.OnGateChanged(s.Hub.AssistantGateChanged)
	// M48 现场：跨 Bot 的「等你的」可能变了 → attention.changed（节流在 Hub 里）；电脑屏上的 desktop_ask_user 看 orb 事件
	s.Coord.OnAttentionChanged(s.Hub.AttentionChanged)
	s.Orbs.Subscribe(s.Coord.OrbEvent)
	s.Memory = memory.New(memory.Config{
		Family: memRoutes.Family, Gateway: memGateway, Restart: s.Threads.MarkMemoryRestart,
		Secrets: known, // 与公开分享同一套已知密钥：写入、读出与外发都按它脱敏
		Q:       s.Store.Q, Box: box, PublicURL: cfg.PublicURL, HTTP: &http.Client{Transport: &http.Transport{
			Proxy:                 http.ProxyFromEnvironment,
			DialContext:           (&net.Dialer{Timeout: 5 * time.Second, KeepAlive: 30 * time.Second}).DialContext,
			TLSHandshakeTimeout:   5 * time.Second,
			ResponseHeaderTimeout: 5 * time.Minute,
			IdleConnTimeout:       90 * time.Second,
			MaxIdleConnsPerHost:   8,
			ForceAttemptHTTP2:     true,
		}},
	})
	// 记忆网关：orb 出站代理的 /memory/t/<threadId>/… 经它强制 bank、标签与放行清单（步骤 2.2）
	s.Orbs.SetMemory(memory.NewGateway(s.Memory))
	// M10：统计（提交采样观察线程转入 idle；预算告警经 notify 的系统通知送达）；M14：采样落库后按提交关联 GitHub PR；
	// 同一次采样上报线程仓库的推送状态（侧边栏的未推送提醒），由 workstate 用项目仓库核对
	s.Work = workstate.New(s.Store, s.Threads)
	s.Stats = stats.New(stats.Config{
		Now: statsNow, Retention: live.Stats.Retention, BudgetInterval: statsBudgetInterval, CommitsSampled: s.GitHub.ThreadCommitsSampled,
		Work: s.Work,
	}, s.Store, s.Orbs, s.Notify)
	s.GitHub.SetSampler(s.Stats)
	s.Threads.AddObserver(s.Stats)
	if err := s.Threads.StartResults(ctx, notify.ResultExcerpt, s.Stats.ResultChanges, s.Hub.ThreadResultChanged, crosscheck.BackTagPrefix); err != nil {
		return err
	}
	// M24：项目仓库的控制面裸镜像。git 不可用不是错误（仓库浏览停用）；担保主机拉取沿用进程的代理变量
	maxBytes, minFreeBytes, maxLFSCacheBytes := repoLimits(live.Repos)
	if s.Repos, err = repos.New(repos.Config{
		Dir: cfg.ReposDir(), Git: cfg.Repos.Git, GitHubWebURL: cfg.GitHub.WebURL,
		MaxBytes:         maxBytes,
		MinFreeBytes:     minFreeBytes,
		MaxLFSCacheBytes: maxLFSCacheBytes,
		ProxyEnv:         proxyEnv(os.Environ()),
		// M35：镜像同步完成与托管仓库推送都经 Changed 通知；预构建对账据此重读基线，线程推送状态据此重新核对
		Changed: func(projectID string) {
			s.Hub.ProjectRepoChanged(projectID)
			s.Orbs.PrebuildKick()
			s.Work.ProjectChanged(projectID)
		},
		PublicURL: cfg.PublicURL,
		Ships:     s.GitHub,
		Box:       box,
	}, s.Store, s.Vault, s.GitHub); err != nil {
		return err
	}
	s.closers = append(s.closers, s.Repos.Close)
	s.Work.SetRepos(s.Repos)
	// 设置页改了运维参数 → 推给五个服务（orbs / threads / stats / repos / 工作区归档都已建好）
	s.Ops.Subscribe(func(c config.Orynd) {
		s.Orbs.SetOps(c.Idle, c.Snapshots)
		s.Threads.SetWakeOnFocus(c.Idle.WakeOnFocus)
		s.Stats.SetRetention(c.Stats.Retention)
		s.Repos.SetLimits(repoLimits(c.Repos))
		s.WorkspaceArchives.SetWorkspace(c.Workspace)
	})
	// GitHub push 事件 → 绑定项目的镜像后台拉取（步骤 2.6）
	s.GitHub.SetRepoSync(s.Repos)
	// 出站代理观察到的成功推送 → 镜像拉取后展开成「提交 → 线程」（步骤 2.7）
	s.Orbs.SetPushSink(s.Repos)
	s.Orbs.SetBaseline(s.Repos)
	// orb 经出站代理读写本项目的托管仓库：在本地服务，不转发（步骤 3.6）
	s.Orbs.SetHostedGit(s.Repos)
	s.Threads.AddObserver(s.Artifacts.TurnObserver())
	// M29 I3：设计便签自动投递给 artifact 的创建线程（线程转入 idle 由上面的观察者通知）
	s.Artifacts.SetNotesDelivery(s.Threads.Deliver)
	home := s.Home
	s.Share = share.New(share.Config{PublicURL: cfg.PublicURL, RoleNames: func() map[string]string {
		// 分享页 role 的显示名（config.yml 的 modelTags.<role>.name）；config.yml 解析失败时不给名字
		roles, err := home.CycleRoles()
		if err != nil {
			return map[string]string{}
		}
		names := make(map[string]string, len(roles))
		for _, r := range roles {
			if r.Name != "" {
				names[r.Role] = r.Name
			}
		}
		return names
	}, RoleKeySecret: share.DeriveRoleKeySecret(key), Box: box, Notify: s.notifyShares}, s.Store, s.Threads, s.Hub, s.Attachments, s.Orbs, secretSrc)
	// M14 artifact 渲染帧与发布页（步骤 2.1、8.2）：配置了 portal_domain 时在 a-<令牌> / p-<slug>.<portal_domain>
	// （包在 portal 中间件外层分流），否则挂在主域的 /_af/<令牌>/ 与 /p/<slug>/（帧请求不带 cookie，令牌就是凭证；
	// 发布页的访问由访问级别与授权段决定），SPA 的 CSP 相应放行 frame-src 'self'
	frames := artifacts.NewHost(s.Artifacts, artifacts.HostConfig{Base: base})
	// M14 发布（步骤 8.1）：授权令牌用 orb 令牌主密钥派生的密钥签名；发布为 code / public 前用分享的密钥扫描规则；
	// 访客数来自发布页的心跳（发布状态与在场推送都用它）
	s.Artifacts.ConfigurePublishing(artifacts.PublishConfig{
		Base: base, GrantKey: artifacts.DeriveGrantKey(key), Scan: s.Share.ScanContent, Visitors: frames.Visitors,
	})
	s.Artifacts.SetActivityVisitors(frames.ArtifactVisitors)
	// M17：主人记忆。写入与工具输出先用分享的密钥扫描规则与密钥库值脱敏
	s.OwnerMemory = ownermem.New(ownermem.Config{Store: s.Store, Box: box, Memory: s.Memory, Redact: s.Share.RedactText})
	// 在宿主恢复和 orb 接受连接前，趁转录还没重发、条目还没换序号，先补旧版遗忘界限。
	if err := s.OwnerMemory.BackfillForgottenIDs(ctx); err != nil {
		slog.Warn("补齐助手记忆遗忘界限失败，写入循环将重试", "err", err)
	}
	s.Coord.SetOwnerMemory(s.OwnerMemory, s.Memory)
	// M40：助手宿主工具意图日志的参数摘要同样先脱敏
	s.Coord.SetRedact(s.Share.RedactText)
	// M47：输入框常用语与习惯。习惯从线程条目入库钩子异步学习，命中已知密钥（同分享前扫描）的不入库
	s.Composer = composer.New(composer.Config{Store: s.Store, Redact: s.Share.RedactText, Changed: s.Hub.ComposerChanged})
	s.Threads.AddObserver(s.Composer.Learner())
	// M49 巡视：建议增减 → attention.changed；「开始」写了主线收件 → coord 排投递；why 里的外部文本同分享前扫描脱敏
	s.Patrol = patrol.New(patrol.Config{Now: scheduleNow, Redact: s.Share.RedactText, Changed: s.Hub.AttentionChanged, Started: s.Coord.WakeInbox}, s.Store)
	s.Coord.SetPatrol(s.Patrol)
	// M54 每日回顾：到点汇总、交给 coord 投进主线；设置与运行变化 → attention.changed
	s.Recap = recap.New(recap.Config{Now: scheduleNow, Poster: s.Coord, Changed: s.Hub.AttentionChanged}, s.Store)
	s.Disk = diskwatch.New(cfg.DataDir, s.Hub.AttentionChanged)
	runCtx, cancel := context.WithCancel(context.WithoutCancel(ctx))
	go s.Disk.Run(runCtx)
	go s.Jobs.Run(runCtx)
	go s.Orbs.Run(runCtx)
	go s.Auth.Run(runCtx)
	go s.Attachments.Run(runCtx)
	go s.Library.Run(runCtx)
	go s.Characters.Run(runCtx)
	go s.CharMaker.Run(runCtx)
	go s.Artifacts.Run(runCtx)
	// M32 Office 编辑：配置了引擎时接上；会话与占用的清扫总在跑（去掉引擎配置后也要释放遗留的占用）
	if oc := cfg.Artifacts.Office; oc.Enabled() {
		s.Artifacts.UseOffice(office.New(office.Config{URL: oc.URL, InternalURL: oc.Internal()}), cfg.OfficeWOPIBase())
	}
	go s.Artifacts.RunOffice(runCtx)
	go s.Artifacts.RunActivity(runCtx)
	go s.Artifacts.RecoverNotes(runCtx)
	go s.Artifacts.RecoverFollow(runCtx)
	go s.LibrarySync.Run(runCtx)
	go s.Notify.Run(runCtx)
	s.startShare(runCtx)
	go s.Host.Run(runCtx)
	go s.Schedules.Run(runCtx)
	go s.Coord.Run(runCtx)
	s.Threads.ResumeSends()
	go s.Research.Run(runCtx)
	go s.Checks.Run(runCtx)
	go s.Stats.Run(runCtx)
	go s.Work.Run(runCtx)
	go s.GitHub.Run(runCtx)
	go s.MCPAuth.Run(runCtx)
	go s.SSH.Run(runCtx)
	go s.Boxes.Run(runCtx)
	go s.Sandboxes.Run(runCtx)
	go s.WorkspaceArchives.Run(runCtx)
	go s.SessionFiles.Run(runCtx)
	go s.Repos.Run(runCtx)
	// M16：重试删除失败的 Hindsight 记忆，并在记忆启用时保证 user-preferences 存在
	go s.Memory.RunTombstones(runCtx)
	// M17：主人记忆写入循环（助手对话与线程空闲 30 分钟、归档或交付后写入 bank oryn-owner）
	go s.OwnerMemory.Run(runCtx)
	// M47：输入框习惯的学习队列与过期清理
	go s.Composer.Run(runCtx)
	// M49：巡视每 30 分钟一轮（每分钟检查到期）
	go s.Patrol.Run(runCtx)
	go s.Recap.Run(runCtx)
	// 事实行版本不符时在后台回填（可中断，下次启动从游标续作）
	go func() {
		if err := threads.BackfillFacts(runCtx, s.Store, nil, false); err != nil && runCtx.Err() == nil {
			slog.Warn("统计事实行回填失败", "err", err)
		}
	}()
	// 升级前的线程在后台补上模型 role（可中断，下次启动从游标续作；补完后不再运行）
	go func() {
		if err := s.Threads.BackfillModelRoles(runCtx); err != nil && runCtx.Err() == nil {
			slog.Warn("旧线程的模型 role 回填失败", "err", err)
		}
	}()
	// 对话内容索引版本不符时在后台回填（可中断，下次启动从游标续作）；期间新条目照常由触发器入索引
	go func() {
		if err := search.Backfill(runCtx, s.Store); err != nil && runCtx.Err() == nil {
			slog.Warn("对话内容索引回填失败", "err", err)
		}
	}()
	// orb link 与 whoami（M11b）在同一路由组：明文监听与只放行 /orb/v1/* 的 TLS 监听都可达
	mounts := map[string]http.Handler{"/orb/v1/link": s.Orbs.LinkHandler(), "/orb/v1/whoami": s.Orbs.WhoamiHandler(), api.WSPath: s.Hub}
	// 公开面（M5）：匿名 WS、分享页与 .md 导出、公开文件；均不经 /api/v1 的鉴权组
	mounts["/api/v1/public/shares/{slug}/ws"] = s.Share.WSHandler()
	// 分享页内嵌 HTML 视图帧（M33）：未启用 portal 时帧在主域的 /_af/<令牌>/ 回退路径，frame-src 要放行 'self'
	shareFrameSrc := base.FrameSrc()
	if !base.Enabled() {
		shareFrameSrc = "'self'"
	}
	mounts["/s/*"] = s.Share.PageHandler(webui.Handler(shareFrameSrc, ""))
	// M52 PWA 分享目标：没被 Service Worker 接住的表单 303 到 /intake?lost=1；GET /intake 仍是 SPA 页
	mounts[webui.IntakeRoute] = webui.IntakeLost()
	// WOPI 端点（M32）：引擎凭访问令牌回调，不经 /api/v1 的鉴权组
	mounts[artifacts.WOPIPathPrefix+"*"] = s.Artifacts.WOPIHandler()
	mounts["/f/*"] = s.Share.FileHandler()
	mounts[desktop.WSPath] = s.Desktop.WSHandler()
	mounts[browserrelay.WSPath] = s.BrowserRelay.WSHandler()
	mounts[sshgw.TerminalWSPath] = s.SSH.TerminalHandler(s.Tickets, s.Auth)
	// M16 模型中转：Hindsight 凭中转令牌调用，不经 /api/v1 的鉴权组
	mounts[memory.RelayPathPrefix+"*"] = s.Memory.RelayHandler()
	// M23：启用 portal 时另放行 'self'——内嵌帧里的私有 box app（悬停预览）没有 app 主机 Cookie 时，
	// /__oryn/login 会 302 到主站 /portal/auth 再跳回，frame-src 对重定向的每一跳都生效。主站文档本身仍是 frame-ancestors 'none'。
	frameSrc := "'self' " + base.FrameSrc()
	if !base.Enabled() {
		frameSrc = "'self'"
		mounts[artifacts.FramePathPrefix+"*"] = frames.Handler()
		mounts[artifacts.PublishPathPrefix+"*"] = frames.PublicHandler()
	}
	// M14 控制面渲染（步骤 4.1）：headless Chromium 只经一个放行白名单的代理取 artifact 内容；启动时在后台自检一次
	exe, err := renderExe()
	if err != nil {
		cancel()
		return fmt.Errorf("render: %w", err)
	}
	rc := cfg.Artifacts.Render
	renderer, err := render.New(render.Config{
		Chromium: rc.Chromium, User: rc.User, NoSandbox: rc.NoSandbox, Concurrency: rc.Concurrency,
		Dir: cfg.ArtifactRenderDir(), Exe: exe, CDNs: artifacts.CDNs, Site: frames,
	})
	if err != nil {
		cancel()
		return err
	}
	s.closers = append(s.closers, renderer.Close)
	go renderer.Preflight(runCtx)
	// 缩略图（新版本后延迟入队）、render.png 与 screenshot_artifact 都经 Service 用这个渲染器
	s.Artifacts.UseRenderer(runCtx, renderer)
	// M52 公开分享页的预览卡片：同一个渲染器渲染内嵌模板，结果落盘在 <data_dir>/share-cards
	if err := s.Share.UseCards(runCtx, renderer, filepath.Join(cfg.DataDir, "share-cards")); err != nil {
		cancel()
		return err
	}
	deps := api.Deps{
		Config:         cfg,
		Store:          s.Store,
		AuthMiddleware: auth.Middleware(s.Store),
		Mounts:         mounts,
		FrameSrc:       frameSrc,
		RunnerDist:     runnerdist.Embedded(),
	}
	if base.Enabled() {
		s.Portal = portal.New(portal.Config{Base: base}, s.Store, s.Orbs)
		s.Portal.SetApps(s.Boxes) // M23：app 主机 <app>.<portal_domain>
		go s.Portal.Run(runCtx)
		s.Auth.Subscribe(s.Portal.Revoke)
		deps.Portal = func(next http.Handler) http.Handler { return frames.Middleware(s.Portal.Middleware(next)) }
		mounts["/portal/auth"] = s.Portal.AuthHandler()
	}
	s.closers = append(s.closers, func() { cancel(); s.Threads.Close(); s.Orbs.Close() })

	s.API = &api.Server{Deps: deps}
	// App 会话兑换（M6）：不在 /api/v1 下，壳以顶层导航到达
	mounts[api.AppSessionPath] = s.API.AppSessionHandler()
	// 托管仓库的主人入口（M24 阶段 ③）：先于鉴权组注册，自己按设备令牌鉴权；不进 serverPrefixes（否则与这里冲突）
	mounts["/git/*"] = s.API.GitHandler()
	s.API.Auth = &api.AuthDeps{Service: s.Auth, Tickets: s.Tickets, Vault: s.Vault, ChatSecrets: s.ChatSecrets, Home: s.Home, ProjectHomes: s.ProjectHomes}
	// M13：中央模型目录（控制面用协调宿主的 omp 跑 `omp models`）；未配置 omp 时不建，接口回 503
	if cfg.Coordinator.OmpPath != "" {
		s.API.Auth.ModelCatalog = modelcat.New(modelcat.Config{
			OmpPath: cfg.Coordinator.OmpPath, CacheDir: cfg.ModelCatalogDir(),
			Builtins: s.modelBuiltins, ProviderHandler: s.providerHandler,
		}, s.Home, s.Vault)
		// 6.3：config.yml 的键是否要重启会话按钉住 Core 的设置 schema 判断
		s.Threads.SetConfigSchema(s.API.Auth.ModelCatalog)
		// M15 R14：GitHub 的 `/model <别名>` 指令在中央模型目录里查找
		s.GitHub.SetModelCatalog(githubModels{s.API.Auth.ModelCatalog})
		// Space 协调者：查可用模型目录与解包内置子代理定义
		s.Coord.SetModelCatalog(coordModels{s.API.Auth.ModelCatalog})
	}
	s.API.Orbs = &api.OrbsDeps{Service: s.Orbs}
	s.API.Threads = &api.ThreadsDeps{Service: s.Threads}
	s.API.ConfigCopies = s.ConfigCopies
	s.API.SessionFiles = s.SessionFiles
	s.API.Todos = &api.TodosDeps{Service: s.Todos}
	s.API.Links = &api.LinksDeps{Service: s.Links}
	// M47：Bot 导入导出。例程建成归 Bot 的定时，记忆写专职 Bot 的私有记忆；导入后广播 bots.changed、刷新相关 Bot 的对话
	s.API.Bots = &api.BotsDeps{Service: s.Bots, Import: importer.New(importer.Config{
		Store: s.Store, Bots: s.Bots, Schedules: s.Schedules, Coord: s.Coord, Memory: s.OwnerMemory,
		Changed: func() {
			if s.Hub != nil {
				s.Hub.BotsChanged()
			}
		},
	})}
	s.API.Rooms = &api.RoomsDeps{Service: s.Rooms}
	s.API.Attachments = &api.AttachmentsDeps{Service: s.Attachments}
	s.API.Library = &api.LibraryDeps{Service: s.Library}
	s.API.Characters = &api.CharactersDeps{Service: s.Characters, Maker: s.CharMaker}
	s.API.Shares = &api.ShareDeps{Service: s.Share}
	s.API.Notify = &api.NotifyDeps{Service: s.Notify}
	s.API.Desktop = &api.DesktopDeps{Service: s.Desktop}
	s.API.BrowserProxies = &api.BrowserProxiesDeps{Service: s.BrowserProxies}
	s.API.BrowserRelay = &api.BrowserRelayDeps{Service: s.BrowserRelay}
	s.API.Coord = &api.CoordDeps{Service: s.Coord, Host: s.Host}
	s.API.Research = &api.ResearchDeps{Service: s.Research}
	s.API.Checks = s.Checks
	s.API.Schedules = &api.ScheduleDeps{Service: s.Schedules}
	s.API.Stats = &api.StatsDeps{Service: s.Stats}
	s.API.Ops = &api.OpsDeps{Conf: s.Ops}
	s.API.Search = &api.SearchDeps{Service: search.New(s.Store)}
	s.API.Favicon = &api.FaviconDeps{Service: favicon.New()}
	s.API.GitHub = &api.GitHubDeps{Service: s.GitHub}
	s.API.Memory = &api.MemoryDeps{Service: s.Memory}
	s.API.OwnerMemory = &api.OwnerMemoryDeps{Service: s.OwnerMemory}
	s.API.Composer = &api.ComposerDeps{Service: s.Composer}
	s.API.Patrol = &api.PatrolDeps{Service: s.Patrol}
	s.API.Recap = &api.RecapDeps{Service: s.Recap}
	s.API.DiskLow = s.Disk.Low
	s.API.SSH = &api.SSHDeps{Service: s.SSH}
	s.API.Boxes = &api.BoxesDeps{Service: s.Boxes}
	s.API.Sandboxes = &api.SandboxesDeps{Service: s.Sandboxes}
	s.API.WorkspaceArchives = &api.WorkspaceArchivesDeps{Service: s.WorkspaceArchives}
	s.API.Repos = &api.ReposDeps{Service: s.Repos}
	s.API.MCPOAuth = &api.MCPOAuthDeps{Service: s.MCPAuth}
	s.API.Antigravity = &api.AntigravityDeps{Service: s.Antigravity, Active: s.Antigravity.Active}
	s.API.ProviderLogins = s.ProviderLogins
	s.API.RelayQuotas = s.RelayQuotas
	s.API.Quota = quota.New(s.quotaSources())
	// 模型目录、登录和反代都已就绪。用同一额度服务，根据主人显式设置决定是否自动登记。
	if err := s.Threads.ConfigureRecovery(ctx, s.API.Quota); err != nil {
		return err
	}
	if err := s.Threads.StartRecovery(ctx, s.Stats.Budget); err != nil {
		return err
	}
	s.API.Payments = &api.PaymentsDeps{Service: pay}
	s.API.OnePassword = &api.OnePasswordDeps{Service: s.OnePassword}
	s.API.Artifacts = &api.ArtifactsDeps{Service: s.Artifacts, Host: frames, Render: renderer}
	// M51：agent 回复里 `oryn://` 控制面引用的解析（REST）与发现（orb / Runner 的 refs.list，经 coord 校验调用方）。
	// 没有中央模型目录时 Models 留 nil 接口（不是装着 nil 指针的接口），模型引用一律 unavailable
	refsCfg := refs.Config{Store: s.Store, Artifacts: s.Artifacts, Boxes: s.Boxes, Threads: s.Coord}
	if s.API.Auth.ModelCatalog != nil {
		refsCfg.Models = s.API.Auth.ModelCatalog
	}
	refsSvc := refs.New(refsCfg)
	s.Coord.SetRefs(refsSvc)
	s.API.Refs = &api.RefsDeps{Service: refsSvc}
	if s.Portal != nil {
		s.API.PortalShares = &api.PortalDeps{Service: s.Portal}
	}
	// 全局助手的 oryn 工具：在进程内走与网页相同的 REST 处理器
	s.Coord.SetAPI(api.NewInternal(s.API))
	s.Handler = api.NewRouter(s.API)
	pay.Start()
	return nil
}

// AnnounceSetup 在尚无所有者时生成初始化令牌并打印链接。
func (s *Server) AnnounceSetup(ctx context.Context) error {
	u, created, err := auth.EnsureSetupToken(ctx, s.Store, s.Config.DataDir, s.Config.PublicURL)
	if err != nil {
		return err
	}
	if created {
		slog.Info("尚未初始化，打开以下链接注册 Passkey", "url", u)
		fmt.Println("Oryn 初始化链接：" + u)
	}
	return nil
}

// startShare 在启动时就登记等待，初始化中途失败也能在关库前收尾。
// runCtx 由原有退出路径取消；除最后一次写入的 2 秒，另留 1 秒退出在途检查。
func (s *Server) startShare(runCtx context.Context) {
	done := make(chan struct{})
	go func() {
		defer close(done)
		s.Share.Run(runCtx)
	}()
	s.closers = append(s.closers, func() {
		select {
		case <-done:
		case <-time.After(3 * time.Second):
			slog.Warn("分享：等待退出超时，最后的访问次数可能未写入")
		}
	})
}

// Close 按逆序释放资源。
func (s *Server) Close() {
	for i := len(s.closers) - 1; i >= 0; i-- {
		s.closers[i]()
	}
	s.closers = nil
}

// modelsFile 读全局的 models.yml；还没有时为空。
func (s *Server) modelsFile() ([]byte, error) {
	b, _, err := s.Home.Get(agentcfg.ModelsFile)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	return b, err
}

// builtinBilling 是内置网关 key 此刻的计费方式。
func (s *Server) builtinBilling(key string) billing.Mode {
	switch {
	case key == egress.BuiltinAntigravity:
		return s.Antigravity.Billing()
	case s.ProviderLogins != nil:
		return s.ProviderLogins.Billing(key)
	}
	return billing.Unknown
}

// modelBuiltins 汇总控制面已启用的网关，不含实际凭据。
func (s *Server) modelBuiltins() []agentcfg.BuiltinProvider {
	var out []agentcfg.BuiltinProvider
	if s.Antigravity != nil {
		out = s.Antigravity.Builtins()
	}
	if s.ProviderLogins != nil {
		out = append(out, s.ProviderLogins.Builtins()...)
	}
	return out
}

func (s *Server) providerHandler(key string) http.Handler {
	if s.ProviderLogins == nil {
		return nil
	}
	return s.ProviderLogins.Handler(key)
}

// quotaSources 接上订阅额度的几个来源；没配置的不接。
func (s *Server) quotaSources() quota.Config {
	cfg := quota.Config{Relay: s.RelayQuotas.One}
	if s.ProviderLogins != nil {
		cfg.Logins = s.ProviderLogins.Status
	}
	if s.Antigravity != nil {
		cfg.Antigravity = func(ctx context.Context, refresh bool) (agyapi.Status, error) {
			if refresh {
				return s.Antigravity.RefreshQuota(ctx)
			}
			return s.Antigravity.Status(ctx)
		}
	}
	if c := s.API.Auth.ModelCatalog; c != nil {
		cfg.Models = func(ctx context.Context) ([]quota.Model, error) {
			r, err := c.Get(ctx, false)
			if err != nil {
				return nil, err
			}
			out := make([]quota.Model, len(r.Models))
			for i, m := range r.Models {
				out[i] = quota.Model{Provider: m.Provider, ID: m.ID, Chat: m.Kind == "chat"}
			}
			return out, nil
		}
	}
	return cfg
}

// githubModels 把中央模型目录适配为 github.ModelCatalog（github 不导入 modelcat）：取缓存中的目录（不强制刷新）。
type githubModels struct{ c *modelcat.Catalog }

func (m githubModels) Models(ctx context.Context) ([]apigen.ModelRef, error) {
	r, err := m.c.Get(ctx, false)
	if err != nil {
		return nil, err
	}
	out := make([]apigen.ModelRef, 0, len(r.Models))
	for _, mm := range r.Models {
		out = append(out, apigen.ModelRef{Provider: mm.Provider, ID: mm.ID})
	}
	return out, nil
}

// coordModels 把中央模型目录适配为 coord.ModelCatalog（coord 不导入 modelcat）：取缓存中的目录与解包内置子代理。
type coordModels struct{ c *modelcat.Catalog }

func (m coordModels) Models(ctx context.Context) ([]coord.ModelInfo, error) {
	r, err := m.c.Get(ctx, false)
	if err != nil {
		return nil, err
	}
	out := make([]coord.ModelInfo, 0, len(r.Models))
	for _, mm := range r.Models {
		out = append(out, coord.ModelInfo{
			Provider: mm.Provider, ID: mm.ID, Name: mm.Name, Reasoning: mm.Reasoning,
			Thinking: mm.Thinking, ThinkingDefault: mm.ThinkingDefault.Value, ContextWindow: mm.ContextWindow,
		})
	}
	return out, nil
}

func (m coordModels) BundledAgents(ctx context.Context) ([]agentcfg.AgentSpec, error) {
	return m.c.BundledAgents(ctx)
}

// githubOrbs 把 orbs 服务适配为 github.Orbs：冻结 = orbs.Pause(freeze)。
type githubOrbs struct{ o *orbs.Service }

func (g githubOrbs) Freeze(ctx context.Context, orbID string) error {
	return g.o.Pause(ctx, orbID, orbs.PauseFreeze)
}

// lowerAll 把主机名表转成小写（出站代理按小写比较放行表）。
func lowerAll(hosts []string) []string {
	out := make([]string, 0, len(hosts))
	for _, h := range hosts {
		if h = strings.ToLower(strings.TrimSpace(h)); h != "" {
			out = append(out, h)
		}
	}
	return out
}

// repoLimits 把 repos 配置换成字节数上限，0 取缺省（镜像 5 GB、留空 2 GB、LFS 缓存 2 GB）。
func repoLimits(r config.Repos) (maxBytes, minFreeBytes, maxLFSCacheBytes int64) {
	return int64(cmp.Or(r.MaxMirrorGB, 5)) << 30, int64(cmp.Or(r.MinFreeGB, 2)) << 30, int64(cmp.Or(r.MaxLFSCacheGB, 2)) << 30
}

// proxyEnv 从进程环境里挑出代理变量（HTTPS_PROXY / HTTP_PROXY / NO_PROXY 及小写形式），交给项目仓库镜像在拉取
// 担保主机时使用：出站代理的上游与 GitHub 客户端经 http.DefaultTransport 本来就读这些变量。
func proxyEnv(environ []string) []string {
	var out []string
	for _, kv := range environ {
		k, _, _ := strings.Cut(kv, "=")
		switch k {
		case "HTTPS_PROXY", "https_proxy", "HTTP_PROXY", "http_proxy", "NO_PROXY", "no_proxy":
			out = append(out, kv)
		}
	}
	return out
}

// builtinModelsChanged 在内置供应商（Antigravity、账号登录）的模型变了之后下发配置，并核对单独选了模型的 Bot。
// s.Coord 在它们之后才构造，回调晚绑定。
func (s *Server) builtinModelsChanged() {
	s.Orbs.ScheduleOmpApply("")
	if s.Coord != nil {
		s.Coord.OnModelsChanged()
	}
}
