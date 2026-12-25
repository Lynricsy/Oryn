// Package config 读取并校验 orynd 与 provider 的 YAML 配置。
package config

import (
	"bytes"
	"errors"
	"fmt"
	"math"
	"net"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

// Duration 支持在 YAML 中用 "5m" 这类字符串表示时长。
type Duration time.Duration

// UnmarshalYAML 解析 Go 时长字符串。
func (d *Duration) UnmarshalYAML(n *yaml.Node) error {
	var s string
	if err := n.Decode(&s); err != nil {
		return err
	}
	v, err := time.ParseDuration(s)
	if err != nil {
		return fmt.Errorf("无效时长 %q: %w", s, err)
	}
	*d = Duration(v)
	return nil
}

// D 返回 time.Duration。
func (d Duration) D() time.Duration { return time.Duration(d) }

// Idle 是 orb 空闲策略。
type Idle struct {
	AgentIdle       Duration `yaml:"agent_idle"`
	UserIdle        Duration `yaml:"user_idle"`
	StopAfterFrozen Duration `yaml:"stop_after_frozen"`
	WakeOnFocus     bool     `yaml:"wake_on_focus"`
}

// OrbDefaults 是新建 orb 时的默认 provider 与类型。
type OrbDefaults struct {
	Provider string `yaml:"provider"`
	Type     string `yaml:"type"`
}

// Gateway 是官方推送网关（M28，iOS 包与 Android `gms` 包的推送通道）。
type Gateway struct {
	// URL 是网关的 origin（不带路径）：https，或回环主机的 http（本机验收）；空串 = 关闭网关。
	URL string `yaml:"url"`
}

// Push 是推送通道配置。
type Push struct {
	Gateway Gateway `yaml:"gateway"`
}

// Coordinator 是协调宿主配置（M9 协调宿主分册 H6）。
type Coordinator struct {
	// OmpPath 是宿主上的 omp 二进制（与 orb 镜像同一份发布产物）。
	OmpPath string `yaml:"omp_path"`
	// Dir 是协调宿主的工作目录（omp 副本、HOME、host.log）；空 = <data_dir>/coordinator。
	Dir string `yaml:"dir"`
	// User 是 orynd 以 root 运行时协调宿主降权到的账号。空（缺省）、nobody、nfsnobody 或 uid 65534 的账号 =
	// 自动：使用（必要时用 useradd 创建）本实例专用的系统账号 oryn-coord-<协调目录路径的 fnv32a>。
	// 写别的名字则用该账号（须不是 root，且不被本实例以外的进程使用）。
	User string `yaml:"user"`
	// EgressPort 是协调宿主内模型代理监听的回环端口。
	EgressPort int `yaml:"egress_port"`
	// VerifyOmp 为 nil 或 true 时校验 omp 的 sha256 与 core/source.json 一致。
	VerifyOmp *bool `yaml:"verify_omp"`
	// Model 是协调对话的默认模型（"provider/id"）；空 = omp 配置的默认模型。
	Model string `yaml:"model"`
	// WebAllowHosts 是全局助手联网时允许连接的非公网目标（M19）：小写的 host 或 host:port，只对域名有意义；
	// 不在表里的目标若解析到回环、私网、链路本地等地址，正向代理一律拒绝。
	WebAllowHosts []string `yaml:"web_allow_hosts"`
}

// Verify 报告是否校验 omp 的版本钉（缺省 true）。
func (c Coordinator) Verify() bool { return c.VerifyOmp == nil || *c.VerifyOmp }

// ArtifactsRender 是控制面渲染 artifact（缩略图、PNG、PDF）用的 headless Chromium（M14 步骤 4.1）。
type ArtifactsRender struct {
	// Chromium 是可执行文件路径；空 = 依次在 PATH 里找 chromium、chromium-browser、google-chrome-stable、google-chrome。
	Chromium string `yaml:"chromium"`
	// User 是 orynd 以 root 运行时跑 Chromium 的账号（不能是 root）；root 下为空则渲染停用。非 root 时不用。
	User string `yaml:"user"`
	// NoSandbox 为真时给 Chromium 传 --no-sandbox：只在 orynd 自己跑在专用容器里、Chromium 的命名空间沙箱起不来时才打开。
	NoSandbox bool `yaml:"no_sandbox"`
	// Concurrency 是同时运行的 Chromium 上限；0（缺省）= 2。
	Concurrency int `yaml:"concurrency"`
	// Dir 是作业目录的上级目录；空 = <data_dir>/artifacts/render。渲染账号必须能进入它的每一级上级目录
	// （data_dir 是 root 的 0700 目录时，要设到 /var/tmp/oryn-render 这类位置）。
	Dir string `yaml:"dir"`
}

// ArtifactsOffice 是 Office 引擎（WOPI 客户端，参考实现 Collabora Online；M32）。三个地址都是不带路径与查询的
// http(s) 绝对地址，加载时去掉结尾斜杠。
type ArtifactsOffice struct {
	// URL 是浏览器访问引擎的地址（编辑器 iframe 与表单提交的目标）；空 = 不启用引擎。
	URL string `yaml:"url"`
	// InternalURL 是控制面访问引擎的地址（discovery、能力、转换）；空 = 同 URL。
	InternalURL string `yaml:"internal_url"`
	// WOPIBase 是引擎回调控制面 WOPI 端点的地址；空 = public_url。
	WOPIBase string `yaml:"wopi_base"`
}

// Enabled 报告是否配置了引擎。
func (o ArtifactsOffice) Enabled() bool { return o.URL != "" }

// Internal 返回控制面访问引擎的地址（缺省同 URL）。
func (o ArtifactsOffice) Internal() string {
	if o.InternalURL != "" {
		return o.InternalURL
	}
	return o.URL
}

// validate 校验三个地址：都是不带路径、查询与片段的 http(s) 绝对地址；internal_url 与 wopi_base 只在配置了 url 时有意义。
func (o ArtifactsOffice) validate() []error {
	var errs []error
	for _, f := range []struct{ key, v string }{{"url", o.URL}, {"internal_url", o.InternalURL}, {"wopi_base", o.WOPIBase}} {
		if f.v == "" {
			continue
		}
		u, err := url.Parse(f.v)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.User != nil ||
			(u.Path != "" && u.Path != "/") || u.RawQuery != "" || u.Fragment != "" {
			errs = append(errs, fmt.Errorf("artifacts.office.%s %q 必须是不带路径与查询的 http(s) 绝对地址", f.key, f.v))
		}
	}
	if o.URL == "" && (o.InternalURL != "" || o.WOPIBase != "") {
		errs = append(errs, errors.New("artifacts.office.internal_url 与 wopi_base 需要同时配置 artifacts.office.url"))
	}
	return errs
}

// Artifacts 是 M14 Artifacts 的配置。
type Artifacts struct {
	Render ArtifactsRender `yaml:"render"`
	Office ArtifactsOffice `yaml:"office"`
}

// OfficeWOPIBase 返回引擎回调控制面的地址（artifacts.office.wopi_base，缺省 public_url；不带结尾斜杠）。
func (c Orynd) OfficeWOPIBase() string {
	if c.Artifacts.Office.WOPIBase != "" {
		return c.Artifacts.Office.WOPIBase
	}
	return strings.TrimRight(c.PublicURL, "/")
}

// MaxAttachmentMB 是 attachments.max_mb 可取的最大值（10 GiB）；orbd 接收附件的上限（orbdrt.MaxAttachmentBytes）与它一致。
const MaxAttachmentMB = 10 << 10

// Attachments 是消息附件（M3）的配置。
type Attachments struct {
	// MaxMB 是单个附件的上限（MiB）：上传时控制面校验，Web 上传前经 GET attachments/limits 预检。
	// 只管线程附件；全局助手文件库与公开的环境文件仍是各自的 100 MiB。
	MaxMB int `yaml:"max_mb"`
}

// MaxBytes 返回单个附件上限的字节数。
func (a Attachments) MaxBytes() int64 { return int64(a.MaxMB) << 20 }

// Repos 是项目仓库的控制面裸仓库（M24 阶段 ②）。
type Repos struct {
	// Git 是 git 可执行文件；空 = 在 PATH 里找 git（不带斜杠的名字也按 PATH 查找）。
	Git string `yaml:"git"`
	// MaxMirrorGB 是单个镜像的大小上限；0（缺省）= 5。拉取后超出即删除镜像并记 too_large。
	MaxMirrorGB int `yaml:"max_mirror_gb"`
	// MinFreeGB 是数据盘要保留的可用空间：低于它时不克隆、不拉取、不接受推送；0（缺省）= 2。
	MinFreeGB int `yaml:"min_free_gb"`
	// MaxLFSCacheGB 是镜像项目 Git LFS 对象缓存的总上限（所有项目合计，按最近使用淘汰）；0（缺省）= 2。
	MaxLFSCacheGB int `yaml:"max_lfs_cache_gb"`
}

// Schedule 是定时调度参数（M9）。
type Schedule struct {
	DeliverTimeout Duration `yaml:"deliver_timeout"`
	MaxFailures    int      `yaml:"max_failures"`
}

// StatsRetention 是统计数据的保留期（M10；0 = 永久，非零值至少 24h）。
type StatsRetention struct {
	// Samples 是 orb 资源采样（orb_samples）的保留期。
	Samples Duration `yaml:"samples"`
	// Events 是已删除 orb 的事件与 setup 记录、预算告警账本的保留期（活 orb 的事件永不删）。
	Events Duration `yaml:"events"`
	// Usage 是用量 / 工具调用 / 回合事实行的保留期。
	Usage Duration `yaml:"usage"`
}

// Stats 是统计分析配置（M10）。
type Stats struct {
	Retention StatsRetention `yaml:"retention"`
}

// Snapshots 是项目快照配置（M11a）。
type Snapshots struct {
	// Enabled 是全局开关；关闭后既不建立也不使用项目快照（项目自己的开关之上）。
	Enabled bool `yaml:"enabled"`
	// MaxAge 是一条快照血统（从基础镜像全新 setup 起算，刷新不重置）的最长复用时间。
	MaxAge Duration `yaml:"max_age"`
	// MaxDepth 是同一血统内的刷新次数上限，超过即退役、下次从基础镜像重建。
	MaxDepth int `yaml:"max_depth"`
	// MinSetup 是值得建立新血统的最短 setup 耗时；更快的 setup 不建快照。
	MinSetup Duration `yaml:"min_setup"`
	// MaxTotalGB 是每个 provider 上项目快照（相对基础镜像）合计占用的上限。
	MaxTotalGB int `yaml:"max_total_gb"`
	// MaxSnapshotGB 是单个快照（相对基础镜像）的大小上限；超出即退役删除，不挤占其它快照。
	// 0 = 未设置：取 min(DefaultMaxSnapshotGB, MaxTotalGB)，见 MaxSnapshotBytes。
	MaxSnapshotGB int `yaml:"max_snapshot_gb"`
	// Prebuild 是后台预构建（M35）：由不绑定线程的构建 orb 跟着基线制作项目快照，用户线程不再发布快照。
	Prebuild Prebuild `yaml:"prebuild"`
}

// Prebuild 是项目快照后台预构建的配置（M35）。
type Prebuild struct {
	// Enabled 是全局开关；关闭后用户线程的 orb 照旧自己发布快照（M11a 行为）。
	Enabled bool `yaml:"enabled"`
	// Debounce 是基线新提交首次被观察到之后等多久才开建：合并连续推送。
	Debounce Duration `yaml:"debounce"`
	// MinInterval 是同一个键（项目、provider、类型）两次开建之间的最小间隔。
	MinInterval Duration `yaml:"min_interval"`
	// MaxConcurrent 是每个 provider 上同时进行的预构建上限。
	MaxConcurrent int `yaml:"max_concurrent"`
	// MaxTotal 是全局同时进行的预构建上限。
	MaxTotal int `yaml:"max_total"`
	// RenewBefore 是血统到 snapshots.max_age 之前多久从基础镜像提前重建（旧快照在新快照发布之前照常使用）。
	RenewBefore Duration `yaml:"renew_before"`
	// PollInterval 是兜底同步镜像的周期（没有 webhook 的项目靠它发现基线前进）。
	PollInterval Duration `yaml:"poll_interval"`
	// FailureBackoff 是同一个目标提交构建失败后的退避时长。
	FailureBackoff Duration `yaml:"failure_backoff"`
}

// validate 校验预构建配置；maxAge 是 snapshots.max_age。
func (p Prebuild) validate(maxAge Duration) []error {
	var errs []error
	if p.Debounce <= 0 || p.MinInterval < p.Debounce {
		errs = append(errs, errors.New("snapshots.prebuild.debounce 必须为正，min_interval 不能小于 debounce"))
	}
	if n := p.MaxConcurrent; n < 1 || n > 8 {
		errs = append(errs, fmt.Errorf("snapshots.prebuild.max_concurrent %d 必须在 1–8 之间", n))
	}
	if n := p.MaxTotal; n < 1 || n > 32 {
		errs = append(errs, fmt.Errorf("snapshots.prebuild.max_total %d 必须在 1–32 之间", n))
	}
	if p.RenewBefore <= 0 || p.RenewBefore >= maxAge {
		errs = append(errs, errors.New("snapshots.prebuild.renew_before 必须为正且小于 snapshots.max_age"))
	}
	if p.PollInterval.D() < time.Minute {
		errs = append(errs, errors.New("snapshots.prebuild.poll_interval 至少为 1m"))
	}
	if p.FailureBackoff <= 0 {
		errs = append(errs, errors.New("snapshots.prebuild.failure_backoff 必须为正"))
	}
	return errs
}

// MaxTotalBytes 返回 max_total_gb 换算的字节数。
func (s Snapshots) MaxTotalBytes() int64 { return int64(s.MaxTotalGB) << 30 }

// DefaultMaxSnapshotGB 是 max_snapshot_gb 未设置时的单快照上限（再受 max_total_gb 限制）。
const DefaultMaxSnapshotGB = 10

// MaxSnapshotBytes 返回单快照上限的字节数：max_snapshot_gb 为 0（未设置）时取 min(10, max_total_gb) GiB。
func (s Snapshots) MaxSnapshotBytes() int64 {
	g := s.MaxSnapshotGB
	if g == 0 {
		g = min(DefaultMaxSnapshotGB, s.MaxTotalGB)
	}
	return int64(g) << 30
}

// OrbTLS 是 orb link 专用的 TLS 监听（M11a 审查修复）；Listen 为空即不开。
type OrbTLS struct {
	// Listen 是 TLS 监听地址（host:port，host 必须是 IP，例如 172.18.0.1:7643）；这些 IP 总会写进服务端证书。
	Listen []string `yaml:"listen"`
	// Hosts 是服务端证书里额外的 SAN（主机名或 IP）。
	Hosts []string `yaml:"hosts"`
}

// ListenIPs 返回 Listen 各地址的 IP（去重，按出现顺序）；须在 Validate 通过后调用。
func (t OrbTLS) ListenIPs() []net.IP {
	var ips []net.IP
	for _, l := range t.Listen {
		host, _, err := net.SplitHostPort(l)
		if err != nil {
			continue
		}
		ip := net.ParseIP(host)
		if ip == nil || slices.ContainsFunc(ips, ip.Equal) {
			continue
		}
		ips = append(ips, ip)
	}
	return ips
}

// validate 校验 orb_tls：listen 可解析、host 为 IP、端口 1–65535；hosts 为 IP 或合法主机名。
func (t OrbTLS) validate() []error {
	var errs []error
	for _, l := range t.Listen {
		host, port, err := net.SplitHostPort(l)
		if err != nil {
			errs = append(errs, fmt.Errorf("orb_tls.listen %q: %w", l, err))
			continue
		}
		if net.ParseIP(host) == nil {
			errs = append(errs, fmt.Errorf("orb_tls.listen %q：主机部分必须是 IP", l))
		}
		if p, err := strconv.Atoi(port); err != nil || p < 1 || p > 65535 {
			errs = append(errs, fmt.Errorf("orb_tls.listen %q：端口必须在 1–65535 之间", l))
		}
	}
	for _, h := range t.Hosts {
		if net.ParseIP(h) == nil && !sanHostRe.MatchString(h) {
			errs = append(errs, fmt.Errorf("orb_tls.hosts %q 不是合法的 IP 或主机名", h))
		}
	}
	return errs
}

// sanHostRe 是证书 SAN 允许的主机名形态（不带端口与尾点）。
var sanHostRe = regexp.MustCompile(`^[A-Za-z0-9]([A-Za-z0-9-]*[A-Za-z0-9])?(\.[A-Za-z0-9]([A-Za-z0-9-]*[A-Za-z0-9])?)*$`)

// Pool 是预热池配置（M11a）。
type Pool struct {
	// MaxTotal 是全局预热 orb（warming + idle）上限；0 = 关闭预热池。
	MaxTotal int `yaml:"max_total"`
	// MaxAge 是 idle 池 orb 的最长存活时间，到期回收换新。
	MaxAge Duration `yaml:"max_age"`
	// ActiveWindow 是项目「活跃」的判定窗口：窗口内没有新线程的项目不预热。
	ActiveWindow Duration `yaml:"active_window"`
}

// GitHub 是 GitHub 集成的上游地址（M14）；默认 github.com，测试与验收脚本指向假服务。
type GitHub struct {
	APIURL string `yaml:"api_url"`
	WebURL string `yaml:"web_url"`
}

// validate 要求两者都是带 scheme（http/https）与 host 的绝对地址，不带 query 与 fragment。
func (g GitHub) validate() []error {
	var errs []error
	for _, f := range []struct{ key, v string }{{"api_url", g.APIURL}, {"web_url", g.WebURL}} {
		u, err := url.Parse(f.v)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || u.RawQuery != "" || u.Fragment != "" || u.ForceQuery {
			errs = append(errs, fmt.Errorf("github.%s %q 不是合法的 http(s) 地址", f.key, f.v))
		}
	}
	return errs
}

// Sandbox 是 agent 沙箱的控制面配置（M30）。provider 侧还要在 provider.yaml 里显式开启。
type Sandbox struct {
	Enabled bool `yaml:"enabled"`
	// MaxPerOrb 是每台 owner orb 同时在用的沙箱上限；MaxTotal 是全局上限。
	MaxPerOrb int `yaml:"max_per_orb"`
	MaxTotal  int `yaml:"max_total"`
	// Idle 是缺省空闲超时（创建时可设 5–240 分钟覆盖）；MaxLifetime 是最长寿命硬上限。
	Idle        Duration `yaml:"idle"`
	MaxLifetime Duration `yaml:"max_lifetime"`
	// DefaultBackend 是 backend 省略时优先选的后端：kvm 或 docker。
	DefaultBackend string `yaml:"default_backend"`
}

// validate 按 docs/deploy.md 的 sandbox 配置表校验；错误前缀均为 sandbox.。
func (s Sandbox) validate() []error {
	var errs []error
	if s.MaxPerOrb < 1 {
		errs = append(errs, fmt.Errorf("sandbox.max_per_orb %d 至少为 1", s.MaxPerOrb))
	}
	if s.MaxTotal < s.MaxPerOrb {
		errs = append(errs, fmt.Errorf("sandbox.max_total %d 不能小于 max_per_orb（%d）", s.MaxTotal, s.MaxPerOrb))
	}
	if d := s.Idle.D(); d < 5*time.Minute || d > 4*time.Hour {
		errs = append(errs, fmt.Errorf("sandbox.idle %s 必须在 5m–4h 之间", d))
	}
	if d := s.MaxLifetime.D(); d < s.Idle.D() || d > 72*time.Hour {
		errs = append(errs, fmt.Errorf("sandbox.max_lifetime %s 必须不小于 idle 且不超过 72h", d))
	}
	if s.DefaultBackend != "kvm" && s.DefaultBackend != "docker" {
		errs = append(errs, fmt.Errorf("sandbox.default_backend %q 无效：只接受 kvm 或 docker", s.DefaultBackend))
	}
	return errs
}

// Alipay 是 Bots 的支付宝 AI 付配置。未指定 BotPath 时由 Oryn 安装；开关在支付设置里。
type Alipay struct {
	// BotPath 是 alipay-bot 的绝对路径（用 @alipay/agent-payment 的 install-cli 以 Home 为 HOME 装出，
	// 在 <home>/.local/bin/alipay-bot）。
	BotPath string `yaml:"bot_path"`
	// Home 是运行 alipay-bot 的 HOME（钱包凭据在这里）；空 = <data_dir>/alipay（见 Orynd.AlipayHome）。
	Home string `yaml:"home"`
}

func (a Alipay) validate() []error {
	var errs []error
	if a.BotPath != "" && !filepath.IsAbs(a.BotPath) {
		errs = append(errs, fmt.Errorf("alipay.bot_path %q 必须是绝对路径", a.BotPath))
	}
	if a.Home != "" && !filepath.IsAbs(a.Home) {
		errs = append(errs, fmt.Errorf("alipay.home %q 必须是绝对路径", a.Home))
	}
	return errs
}

// Link 是 Bots 的 Link 钱包配置。未指定 CLIPath 时由 Oryn 安装。
type Link struct {
	CLIPath string `yaml:"cli_path"`
	Dir     string `yaml:"dir"`
	Port    int    `yaml:"port"`
}

func (l Link) validate() []error {
	var errs []error
	if l.CLIPath != "" && !filepath.IsAbs(l.CLIPath) {
		errs = append(errs, fmt.Errorf("link.cli_path %q 必须是绝对路径", l.CLIPath))
	}
	if l.Dir != "" && !filepath.IsAbs(l.Dir) {
		errs = append(errs, fmt.Errorf("link.dir %q 必须是绝对路径", l.Dir))
	}
	if l.Port < 0 || l.Port > 65535 {
		errs = append(errs, fmt.Errorf("link.port %d 必须是 0 或 1–65535", l.Port))
	}
	return errs
}

// Antigravity 是 M50 Antigravity 订阅模型供应商（控制面里的 agy 网关）的配置；不进 opsconf，改动要重启。
type Antigravity struct {
	// Dir 存 agy 的凭据、会话库、网关账本与托管的二进制；空 = <data_dir>/antigravity（见 Orynd.AntigravityDir）。
	Dir string `yaml:"dir"`
	// AgyPath 指向自备的 agy；空 = 用设置页安装到 <dir>/bin 下的版本。
	AgyPath string `yaml:"agy_path"`
	// User 是 orynd 以 root 运行时 agy 降权到的账号；空 = 本实例的专用账号 oryn-agy-<后缀>（不存在时自动创建）。
	User string `yaml:"user"`
	// MaxSessions 是同时活着的 agy 会话（worker）上限。
	MaxSessions int `yaml:"max_sessions"`
	// IdleTimeout 是会话空闲多久后回收 worker（账本留在盘上）。
	IdleTimeout Duration `yaml:"idle_timeout"`
	// HoldLimit 是挂起的工具调用最多等多久；超时取消本轮（agy 的 MCP 调用上限是 180 s）。
	HoldLimit Duration `yaml:"hold_limit"`
	// SessionTTL 是会话库与账本空闲多久后清掉。
	SessionTTL Duration `yaml:"session_ttl"`
	// AllowHosts 是 agy 出口代理放行的主机：精确主机名，或 `*.<域名>`（只匹配子域名）。
	AllowHosts []string `yaml:"allow_hosts"`
}

// validate 按 docs/plan-m50.md 第 1 节校验；错误前缀均为 antigravity.。
func (a Antigravity) validate() []error {
	var errs []error
	if a.AgyPath != "" && !filepath.IsAbs(a.AgyPath) {
		errs = append(errs, fmt.Errorf("antigravity.agy_path %q 必须是绝对路径", a.AgyPath))
	}
	if a.User == "root" {
		errs = append(errs, errors.New("antigravity.user 不能是 root"))
	}
	if n := a.MaxSessions; n < 1 || n > 64 {
		errs = append(errs, fmt.Errorf("antigravity.max_sessions %d 必须在 1–64 之间", n))
	}
	if d := a.IdleTimeout.D(); d < time.Minute || d > 24*time.Hour {
		errs = append(errs, fmt.Errorf("antigravity.idle_timeout %s 必须在 1m–24h 之间", d))
	}
	if d := a.HoldLimit.D(); d < 30*time.Second || d > 170*time.Second {
		errs = append(errs, fmt.Errorf("antigravity.hold_limit %s 必须在 30s–170s 之间（agy 的工具调用上限是 180s）", d))
	}
	if d := a.SessionTTL.D(); d < time.Hour || d > 8760*time.Hour {
		errs = append(errs, fmt.Errorf("antigravity.session_ttl %s 必须在 1h–8760h 之间", d))
	}
	if len(a.AllowHosts) == 0 {
		errs = append(errs, errors.New("antigravity.allow_hosts 不能为空：agy 要连 Google 的服务"))
	}
	for _, h := range a.AllowHosts {
		if !validHostPattern(h) {
			errs = append(errs, fmt.Errorf("antigravity.allow_hosts %q 无效：只接受小写主机名或 *.<域名>，不带端口", h))
		}
	}
	return errs
}

// validHostPattern 报告 p 是小写的主机名（至少两段），或 `*.` 加这样的主机名；不接受 IP 字面量与端口。
func validHostPattern(p string) bool {
	host := strings.TrimPrefix(p, "*.")
	if host == "" || strings.Contains(host, "*") || net.ParseIP(host) != nil || !strings.Contains(host, ".") || len(host) > 253 {
		return false
	}
	for _, label := range strings.Split(host, ".") {
		if label == "" || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return false
		}
		for _, c := range label {
			if (c < 'a' || c > 'z') && (c < '0' || c > '9') && c != '-' {
				return false
			}
		}
	}
	return true
}

// BrowserProxy 是 orb 桌面浏览器出口代理的控制面配置（M36）。
type BrowserProxy struct {
	// IPEchoURL 是测试连通时经代理访问的回显地址：必须是 https；正文取 ip= 行，否则整段当 IP。
	IPEchoURL string `yaml:"ip_echo_url"`
	// DialTimeout 是拨上游代理并建好隧道的期限。
	DialTimeout Duration `yaml:"dial_timeout"`
	// MaxTunnelsPerOrb 是每台 orb 同时经代理的隧道上限；MaxTunnels 是全局上限。
	MaxTunnelsPerOrb int `yaml:"max_tunnels_per_orb"`
	MaxTunnels       int `yaml:"max_tunnels"`
	// TunnelIdle 是隧道两个方向都没有数据多久后回收。
	TunnelIdle Duration `yaml:"tunnel_idle"`
	// GeoIPDB 是 MaxMind DB 格式城市库（要带 location.time_zone，如 GeoLite2 City）的绝对路径：桌面 Chromium
	// 按出口 IP 查到的时区在下次启动时生效（desktop.proxy 的 timezone）。空 = 不查，浏览器沿用镜像的 UTC。
	GeoIPDB string `yaml:"geoip_db"`
}

// browserPolicyConns 是镜像策略 images/orb/chromium-policy.json 的 MaxConnectionsPerProxy：
// 每台 orb 的隧道上限不能比它小，否则 Chromium 以为还能开的连接会被控制面拒绝。
const browserPolicyConns = 99

// validate 按 docs/plan-m36.md 第 7 节校验；错误前缀均为 browser_proxy.。
func (b BrowserProxy) validate() []error {
	var errs []error
	if u, err := url.Parse(b.IPEchoURL); err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil ||
		u.Fragment != "" || strings.Contains(b.IPEchoURL, "#") {
		errs = append(errs, fmt.Errorf("browser_proxy.ip_echo_url %q 必须是不带 userinfo 与 fragment 的 https 地址", b.IPEchoURL))
	}
	if d := b.DialTimeout.D(); d < time.Second || d > time.Minute {
		errs = append(errs, fmt.Errorf("browser_proxy.dial_timeout %s 必须在 1s–60s 之间", d))
	}
	if n := b.MaxTunnelsPerOrb; n < max(16, browserPolicyConns) || n > 512 {
		errs = append(errs, fmt.Errorf("browser_proxy.max_tunnels_per_orb %d 必须在 16–512 之间，且不小于浏览器策略的 MaxConnectionsPerProxy（%d）", n, browserPolicyConns))
	}
	if n := b.MaxTunnels; n < b.MaxTunnelsPerOrb || n > 8192 {
		errs = append(errs, fmt.Errorf("browser_proxy.max_tunnels %d 必须不小于 max_tunnels_per_orb（%d）且不超过 8192", n, b.MaxTunnelsPerOrb))
	}
	if d := b.TunnelIdle.D(); d < time.Minute {
		errs = append(errs, fmt.Errorf("browser_proxy.tunnel_idle %s 至少为 1m", d))
	}
	if b.GeoIPDB != "" && !filepath.IsAbs(b.GeoIPDB) {
		errs = append(errs, fmt.Errorf("browser_proxy.geoip_db %q 必须是绝对路径", b.GeoIPDB))
	}
	return errs
}

// Swap 是 orb 热换（M37：同 provider 换规格）的安全边界；不进运维参数覆盖层（很少调整）。
type Swap struct {
	// RetainOld 是热换完成后被换下的旧 orb 保留多久供回滚；0 = 完成即回收（此时没有回滚）。
	RetainOld Duration `yaml:"retain_old"`
	// QuiesceTimeout 是等待全部线程当前回合结束的上限；0 = 不限（可随时取消）。
	QuiesceTimeout Duration `yaml:"quiesce_timeout"`
	// ProbeTimeout 是新 orb 上会话续传探测（ctl swap.probe）的总时限；须为正。
	ProbeTimeout Duration `yaml:"probe_timeout"`
}

// validate 校验 swap 段；错误前缀均为 swap.。
func (s Swap) validate() []error {
	var errs []error
	if s.RetainOld < 0 {
		errs = append(errs, errors.New("swap.retain_old 不能为负（0 = 完成即回收旧 orb）"))
	}
	if s.QuiesceTimeout < 0 {
		errs = append(errs, errors.New("swap.quiesce_timeout 不能为负（0 = 不限）"))
	}
	if s.ProbeTimeout <= 0 {
		errs = append(errs, errors.New("swap.probe_timeout 必须为正"))
	}
	return errs
}

// AccessTokens 是访问令牌（oat_…）与对外线程 API 的限流参数（M38）；不进 opsconf，改动要重启。
type AccessTokens struct {
	Rate AccessTokenRate `yaml:"rate"`
	// ThreadsPerHour 是每个令牌每小时最多新建的线程数（以 access_token_threads 计，重启不清零）。
	ThreadsPerHour int `yaml:"threads_per_hour"`
}

// AccessTokenRate 是每令牌的请求令牌桶：可连发 Burst 次，每分钟补充 PerMinute 次；四个对外接口共用。
type AccessTokenRate struct {
	Burst     int `yaml:"burst"`
	PerMinute int `yaml:"per_minute"`
}

// validate 按 docs/plan-m38.md 第 9 节校验；错误前缀均为 access_tokens.。
func (a AccessTokens) validate() []error {
	var errs []error
	if n := a.Rate.Burst; n < 1 || n > 1000 {
		errs = append(errs, fmt.Errorf("access_tokens.rate.burst %d 必须在 1–1000 之间", n))
	}
	if n := a.Rate.PerMinute; n < 1 || n > 6000 {
		errs = append(errs, fmt.Errorf("access_tokens.rate.per_minute %d 必须在 1–6000 之间", n))
	}
	if n := a.ThreadsPerHour; n < 1 || n > 500 {
		errs = append(errs, fmt.Errorf("access_tokens.threads_per_hour %d 必须在 1–500 之间", n))
	}
	return errs
}

// Workspace 是工作区回收与备份归档（M39）：停机久了的 orb 把工作区存成归档后删盘，发消息时再恢复。
// 四个键都可在设置 → 回收与存储覆盖（见 internal/opsconf）；取值 0 表示不做对应的回收或限制。
type Workspace struct {
	// ReclaimAfter 是 orb 无活动多久后回收（保存工作区并删除 orb）；0 = 永不回收。
	ReclaimAfter Duration `yaml:"reclaim_after"`
	// ReclaimNotice 是到期前多久在线程里显示提示条；0 = 不提示。ReclaimAfter 非 0 时须小于它。
	ReclaimNotice Duration `yaml:"reclaim_notice"`
	// ArchiveRetention 是删盘后归档保留多久；0 = 跟随线程（引用它的线程全部删除后才删）。
	ArchiveRetention Duration `yaml:"archive_retention"`
	// ArchiveMaxTotalGB 是全部归档合计的大小上限；0 = 不限。达到上限时不再回收，保留原 orb。
	ArchiveMaxTotalGB int `yaml:"archive_max_total_gb"`
}

// ArchiveMaxTotalBytes 返回归档总量上限的字节数；0 = 不限。
func (w Workspace) ArchiveMaxTotalBytes() int64 { return int64(w.ArchiveMaxTotalGB) << 30 }

// validate 按 docs/plan-m39.md 第 10 节校验；错误前缀均为 workspace.。
func (w Workspace) validate() []error {
	var errs []error
	if w.ReclaimAfter < 0 {
		errs = append(errs, errors.New("workspace.reclaim_after 不能为负（0 = 永不回收）"))
	}
	if w.ReclaimNotice < 0 {
		errs = append(errs, errors.New("workspace.reclaim_notice 不能为负（0 = 不提示）"))
	}
	if w.ReclaimAfter > 0 && w.ReclaimNotice >= w.ReclaimAfter {
		errs = append(errs, fmt.Errorf("workspace.reclaim_notice %s 必须小于 workspace.reclaim_after（%s）", w.ReclaimNotice.D(), w.ReclaimAfter.D()))
	}
	if w.ArchiveRetention < 0 {
		errs = append(errs, errors.New("workspace.archive_retention 不能为负（0 = 跟随线程）"))
	}
	if w.ArchiveMaxTotalGB < 0 {
		errs = append(errs, errors.New("workspace.archive_max_total_gb 不能为负（0 = 不限）"))
	}
	return errs
}

// Orynd 对应 /etc/oryn/orynd.yaml。
type Orynd struct {
	Listen       []string     `yaml:"listen"`
	PublicURL    string       `yaml:"public_url"`
	PortalDomain string       `yaml:"portal_domain"`
	DataDir      string       `yaml:"data_dir"`
	LogLevel     string       `yaml:"log_level"`
	Idle         Idle         `yaml:"idle"`
	OrbDefaults  OrbDefaults  `yaml:"orb_defaults"`
	Push         Push         `yaml:"push"`
	Coordinator  Coordinator  `yaml:"coordinator"`
	Schedule     Schedule     `yaml:"schedule"`
	Stats        Stats        `yaml:"stats"`
	Snapshots    Snapshots    `yaml:"snapshots"`
	Pool         Pool         `yaml:"pool"`
	OrbTLS       OrbTLS       `yaml:"orb_tls"`
	GitHub       GitHub       `yaml:"github"`
	Artifacts    Artifacts    `yaml:"artifacts"`
	Attachments  Attachments  `yaml:"attachments"`
	Repos        Repos        `yaml:"repos"`
	Sandbox      Sandbox      `yaml:"sandbox"`
	Antigravity  Antigravity  `yaml:"antigravity"`
	BrowserProxy BrowserProxy `yaml:"browser_proxy"`
	Swap         Swap         `yaml:"swap"`
	AccessTokens AccessTokens `yaml:"access_tokens"`
	Workspace    Workspace    `yaml:"workspace"`
	Alipay       Alipay       `yaml:"alipay"`
	Link         Link         `yaml:"link"`
}

// CoordinatorDir 返回协调宿主目录（未配置时为 <data_dir>/coordinator）。
func (c Orynd) CoordinatorDir() string {
	if c.Coordinator.Dir != "" {
		return c.Coordinator.Dir
	}
	return filepath.Join(c.DataDir, "coordinator")
}

// ModelCatalogDir 返回中央模型目录的缓存目录（<data_dir>/model-catalog）。
func (c Orynd) ModelCatalogDir() string { return filepath.Join(c.DataDir, "model-catalog") }

// ArtifactRenderDir 返回 artifact 渲染作业目录的上级（未配置时为 <data_dir>/artifacts/render）。
func (c Orynd) ArtifactRenderDir() string {
	if c.Artifacts.Render.Dir != "" {
		return c.Artifacts.Render.Dir
	}
	return filepath.Join(c.DataDir, "artifacts", "render")
}

// ReposDir 返回项目仓库裸仓库的目录（<data_dir>/repos）。
func (c Orynd) ReposDir() string { return filepath.Join(c.DataDir, "repos") }

// AntigravityDir 返回 agy 网关的目录（未配置时为 <data_dir>/antigravity）。
func (c Orynd) AntigravityDir() string {
	if c.Antigravity.Dir != "" {
		return c.Antigravity.Dir
	}
	return filepath.Join(c.DataDir, "antigravity")
}

// AlipayHome 返回运行 alipay-bot 的 HOME（未配置时为 <data_dir>/alipay）。
func (c Orynd) AlipayHome() string {
	if c.Alipay.Home != "" {
		return c.Alipay.Home
	}
	return filepath.Join(c.DataDir, "alipay")
}

// LinkDir 返回 Link 钱包的安装与凭据目录。
func (c Orynd) LinkDir() string {
	if c.Link.Dir != "" {
		return c.Link.Dir
	}
	return filepath.Join(c.DataDir, "link")
}

// LinkPort 返回 link-cli serve 的回环监听端口。
func (c Orynd) LinkPort() int {
	if c.Link.Port != 0 {
		return c.Link.Port
	}
	return 54321
}

// DefaultOrynd 返回带默认值的配置。
func DefaultOrynd() Orynd {
	return Orynd{
		Listen:   []string{"127.0.0.1:7600"},
		DataDir:  "/var/lib/oryn",
		LogLevel: "info",
		Idle: Idle{
			AgentIdle:       Duration(5 * time.Minute),
			UserIdle:        Duration(20 * time.Minute),
			StopAfterFrozen: Duration(24 * time.Hour),
			WakeOnFocus:     true,
		},
		Coordinator: Coordinator{OmpPath: "/usr/local/lib/oryn/omp", EgressPort: 7811},
		Schedule:    Schedule{DeliverTimeout: Duration(10 * time.Minute), MaxFailures: 3},
		Stats: Stats{Retention: StatsRetention{
			Samples: Duration(720 * time.Hour),
			Events:  Duration(8760 * time.Hour),
		}},
		Snapshots: Snapshots{
			Enabled:    true,
			MaxAge:     Duration(72 * time.Hour),
			MaxDepth:   16,
			MinSetup:   Duration(10 * time.Second),
			MaxTotalGB: 40,
			Prebuild: Prebuild{
				Enabled:        true,
				Debounce:       Duration(time.Minute),
				MinInterval:    Duration(15 * time.Minute),
				MaxConcurrent:  1,
				MaxTotal:       4,
				RenewBefore:    Duration(12 * time.Hour),
				PollInterval:   Duration(10 * time.Minute),
				FailureBackoff: Duration(time.Hour),
			},
		},
		Pool:        Pool{MaxTotal: 2, MaxAge: Duration(12 * time.Hour), ActiveWindow: Duration(72 * time.Hour)},
		GitHub:      GitHub{APIURL: "https://api.github.com", WebURL: "https://github.com"},
		Attachments: Attachments{MaxMB: 1024},
		Push:        Push{Gateway: Gateway{URL: DefaultPushGateway}},
		Sandbox: Sandbox{
			Enabled:        true,
			MaxPerOrb:      2,
			MaxTotal:       8,
			Idle:           Duration(30 * time.Minute),
			MaxLifetime:    Duration(12 * time.Hour),
			DefaultBackend: "kvm",
		},
		Antigravity: Antigravity{
			MaxSessions: 6,
			IdleTimeout: Duration(5 * time.Minute),
			HoldLimit:   Duration(150 * time.Second),
			SessionTTL:  Duration(336 * time.Hour),
			AllowHosts:  []string{"*.googleapis.com", "*.google.com", "antigravity.google", "*.antigravity.google"},
		},
		BrowserProxy: BrowserProxy{
			IPEchoURL:        "https://www.cloudflare.com/cdn-cgi/trace",
			DialTimeout:      Duration(15 * time.Second),
			MaxTunnelsPerOrb: 128,
			MaxTunnels:       1024,
			TunnelIdle:       Duration(10 * time.Minute),
		},
		Swap: Swap{
			RetainOld:      Duration(24 * time.Hour),
			QuiesceTimeout: Duration(2 * time.Hour),
			ProbeTimeout:   Duration(5 * time.Minute),
		},
		AccessTokens: AccessTokens{Rate: AccessTokenRate{Burst: 60, PerMinute: 60}, ThreadsPerHour: 20},
		Workspace: Workspace{
			ReclaimAfter:      Duration(168 * time.Hour),
			ReclaimNotice:     Duration(72 * time.Hour),
			ArchiveMaxTotalGB: 200,
		},
	}
}

// DefaultPushGateway 是官方推送网关的 origin（push.gateway.url 的缺省值）。
const DefaultPushGateway = "https://push.oryn.best"

// LoadOrynd 读取文件，未出现的键保持默认值；data_dir 相对路径按当前工作目录解析。
func LoadOrynd(path string) (Orynd, error) {
	c := DefaultOrynd()
	if err := decodeStrict(path, &c); err != nil {
		return c, err
	}
	c.GitHub.APIURL = strings.TrimRight(c.GitHub.APIURL, "/")
	c.GitHub.WebURL = strings.TrimRight(c.GitHub.WebURL, "/")
	for _, p := range []*string{&c.Artifacts.Office.URL, &c.Artifacts.Office.InternalURL, &c.Artifacts.Office.WOPIBase} {
		*p = strings.TrimRight(*p, "/")
	}
	if err := c.Validate(); err != nil {
		return c, fmt.Errorf("%s: %w", path, err)
	}
	abs, err := filepath.Abs(c.DataDir)
	if err != nil {
		return c, err
	}
	c.DataDir = abs
	if c.Coordinator.OmpPath, err = filepath.Abs(c.Coordinator.OmpPath); err != nil {
		return c, err
	}
	if c.Coordinator.Dir != "" {
		if c.Coordinator.Dir, err = filepath.Abs(c.Coordinator.Dir); err != nil {
			return c, err
		}
	}
	if c.Artifacts.Render.Dir != "" {
		if c.Artifacts.Render.Dir, err = filepath.Abs(c.Artifacts.Render.Dir); err != nil {
			return c, err
		}
	}
	if c.Antigravity.Dir != "" {
		if c.Antigravity.Dir, err = filepath.Abs(c.Antigravity.Dir); err != nil {
			return c, err
		}
	}
	// chromium 写的是不带斜杠的名字时按 PATH 查找，不转绝对路径
	if p := c.Artifacts.Render.Chromium; strings.Contains(p, "/") {
		if c.Artifacts.Render.Chromium, err = filepath.Abs(p); err != nil {
			return c, err
		}
	}
	// repos.git 同理：不带斜杠的名字按 PATH 查找
	if p := c.Repos.Git; strings.Contains(p, "/") {
		if c.Repos.Git, err = filepath.Abs(p); err != nil {
			return c, err
		}
	}
	return c, nil
}

// Validate 校验字段取值。
func (c Orynd) Validate() error {
	var errs []error
	if len(c.Listen) == 0 {
		errs = append(errs, errors.New("listen 不能为空"))
	}
	for _, l := range c.Listen {
		if _, _, err := net.SplitHostPort(l); err != nil {
			errs = append(errs, fmt.Errorf("listen %q: %w", l, err))
		}
	}
	if u, err := url.Parse(c.PublicURL); err != nil || u.Scheme == "" || u.Host == "" {
		errs = append(errs, fmt.Errorf("public_url %q 必须是绝对 URL", c.PublicURL))
	} else if err := validatePortalDomain(c.PortalDomain, u); err != nil {
		errs = append(errs, err)
	}
	if c.DataDir == "" {
		errs = append(errs, errors.New("data_dir 不能为空"))
	}
	errs = append(errs, c.GitHub.validate()...)
	switch c.LogLevel {
	case "debug", "info", "warn", "error":
	default:
		errs = append(errs, fmt.Errorf("log_level %q 无效", c.LogLevel))
	}
	errs = append(errs, c.opsErrors()...)
	if err := validatePushGatewayURL(c.Push.Gateway.URL); err != nil {
		errs = append(errs, err)
	}
	if p := c.Coordinator.EgressPort; p < 1 || p > 65535 {
		errs = append(errs, fmt.Errorf("coordinator.egress_port %d 必须在 1–65535 之间", p))
	}
	if m := c.Coordinator.Model; m != "" && !strings.Contains(m, "/") {
		errs = append(errs, fmt.Errorf("coordinator.model %q 必须是 provider/id", m))
	}
	if c.Coordinator.OmpPath == "" {
		errs = append(errs, errors.New("coordinator.omp_path 不能为空"))
	}
	if c.OrbDefaults.Provider == "@host" {
		errs = append(errs, errors.New(`orb_defaults.provider 不能是保留的 "@host"`))
	}
	if c.Schedule.MaxFailures < 1 {
		errs = append(errs, errors.New("schedule.max_failures 至少为 1"))
	}
	if c.Schedule.DeliverTimeout.D() < time.Minute {
		errs = append(errs, errors.New("schedule.deliver_timeout 至少为 1m"))
	}
	if c.Snapshots.MaxAge <= 0 || c.Snapshots.MinSetup <= 0 {
		errs = append(errs, errors.New("snapshots.max_age 与 snapshots.min_setup 必须为正"))
	}
	if d := c.Snapshots.MaxDepth; d < 1 || d > 64 {
		errs = append(errs, fmt.Errorf("snapshots.max_depth %d 必须在 1–64 之间", d))
	}
	if c.Snapshots.MaxAge > 0 {
		errs = append(errs, c.Snapshots.Prebuild.validate(c.Snapshots.MaxAge)...)
	}
	if n := c.Pool.MaxTotal; n < 0 || n > 16 {
		errs = append(errs, fmt.Errorf("pool.max_total %d 必须在 0–16 之间（0 = 关闭预热池）", n))
	}
	if c.Pool.MaxAge <= 0 || c.Pool.ActiveWindow <= 0 {
		errs = append(errs, errors.New("pool.max_age 与 pool.active_window 必须为正"))
	}
	errs = append(errs, c.OrbTLS.validate()...)
	if n := c.Artifacts.Render.Concurrency; n < 0 || n > 16 {
		errs = append(errs, fmt.Errorf("artifacts.render.concurrency %d 必须在 0–16 之间（0 = 2）", n))
	}
	if c.Artifacts.Render.User == "root" {
		errs = append(errs, errors.New("artifacts.render.user 不能是 root"))
	}
	errs = append(errs, c.Artifacts.Office.validate()...)
	if n := c.Attachments.MaxMB; n < 1 || n > MaxAttachmentMB {
		errs = append(errs, fmt.Errorf("attachments.max_mb %d 必须在 1–%d 之间", n, MaxAttachmentMB))
	}
	errs = append(errs, c.Swap.validate()...)
	errs = append(errs, c.Sandbox.validate()...)
	errs = append(errs, c.Antigravity.validate()...)
	errs = append(errs, c.BrowserProxy.validate()...)
	errs = append(errs, c.AccessTokens.validate()...)
	errs = append(errs, c.Alipay.validate()...)
	errs = append(errs, c.Link.validate()...)
	return errors.Join(errs...)
}

// ValidateOps 只校验可在运行时覆盖的字段（见 internal/opsconf）；Validate 包含它。
func (c Orynd) ValidateOps() error { return errors.Join(c.opsErrors()...) }

// opsErrors 是可在运行时覆盖的字段（空闲、统计保留期、快照容量、仓库容量、工作区回收）的校验。
func (c Orynd) opsErrors() []error {
	var errs []error
	if c.Idle.AgentIdle <= 0 || c.Idle.UserIdle <= 0 || c.Idle.StopAfterFrozen <= 0 {
		errs = append(errs, errors.New("idle 的各项时长必须为正"))
	}
	for _, r := range []struct {
		key string
		d   Duration
	}{
		{"stats.retention.samples", c.Stats.Retention.Samples},
		{"stats.retention.events", c.Stats.Retention.Events},
		{"stats.retention.usage", c.Stats.Retention.Usage},
	} {
		if r.d != 0 && r.d.D() < 24*time.Hour {
			errs = append(errs, fmt.Errorf("%s 必须为 0（永久）或至少 24h", r.key))
		}
	}
	if c.Snapshots.MaxTotalGB < 1 {
		errs = append(errs, fmt.Errorf("snapshots.max_total_gb %d 至少为 1", c.Snapshots.MaxTotalGB))
	}
	if g := c.Snapshots.MaxSnapshotGB; g < 0 || g > max(c.Snapshots.MaxTotalGB, 1) {
		errs = append(errs, fmt.Errorf("snapshots.max_snapshot_gb %d 必须在 1 与 snapshots.max_total_gb（%d）之间（0 = 自动）", g, c.Snapshots.MaxTotalGB))
	}
	if c.Repos.MaxMirrorGB < 0 {
		errs = append(errs, errors.New("repos.max_mirror_gb 不能为负"))
	}
	if c.Repos.MinFreeGB < 0 {
		errs = append(errs, errors.New("repos.min_free_gb 不能为负"))
	}
	if c.Repos.MaxLFSCacheGB < 0 {
		errs = append(errs, errors.New("repos.max_lfs_cache_gb 不能为负"))
	}
	errs = append(errs, c.Workspace.validate()...)
	return errs
}

// validatePushGatewayURL 校验 push.gateway.url：空串 = 关闭；否则必须是不带路径、查询串与 userinfo 的 origin，
// 且为 https，或回环主机（localhost / 回环 IP）的 http。
func validatePushGatewayURL(raw string) error {
	if raw == "" {
		return nil
	}
	bad := fmt.Errorf("push.gateway.url %q 必须是不带路径的 origin（https，或回环主机的 http）", raw)
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" || u.Opaque != "" || u.User != nil || u.Path != "" || u.RawQuery != "" || u.ForceQuery || u.Fragment != "" ||
		strings.HasSuffix(raw, "/") || u.String() != raw {
		return bad
	}
	switch u.Scheme {
	case "https":
		return nil
	case "http":
		host := u.Hostname()
		if ip := net.ParseIP(host); host == "localhost" || (ip != nil && ip.IsLoopback()) {
			return nil
		}
	}
	return bad
}

// portalDomainRe 是 portal_domain 允许的形态：小写主机名，不带端口与尾点。
var portalDomainRe = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]*[a-z0-9])?(\.[a-z0-9]([a-z0-9-]*[a-z0-9])?)*$`)

// validatePortalDomain 校验 portal_domain（空 = 不启用 portal）。public_url 的主机名不得是
// `<单标签>.<portal_domain>`，否则主域名的请求会被当成 portal 主机分流；主域名等于 portal_domain 本身是允许的
// （开发：localhost + *.localhost）。
func validatePortalDomain(domain string, public *url.URL) error {
	if domain == "" {
		return nil
	}
	if !portalDomainRe.MatchString(domain) {
		return fmt.Errorf("portal_domain %q 必须是小写主机名（如 orb.example.com）", domain)
	}
	host := strings.TrimSuffix(strings.ToLower(public.Hostname()), ".")
	if label, ok := strings.CutSuffix(host, "."+domain); ok && label != "" && !strings.Contains(label, ".") {
		return fmt.Errorf("public_url 的主机名 %q 落在 portal_domain %q 的单级子域上，会被当成 portal 主机", host, domain)
	}
	return nil
}

// DockerType 是一种 orb 规格。CPUs 为 0 表示不限 CPU，Memory 为空或 "0" 表示不限内存
// （docker 驱动此时不传 `--cpus` / `--memory`）。
type DockerType struct {
	CPUs   float64 `yaml:"cpus"`
	Memory string  `yaml:"memory"`
	// Runtime 是 `docker run --runtime` 的值（M11a）；只接受空（Docker 默认）或 sysbox-runc。
	Runtime string `yaml:"runtime"`
	// NestedDocker 为 true 时该类型的 orb 内由 orbd 监督 dockerd（M11a）；要求 Runtime 为 sysbox-runc。
	NestedDocker bool `yaml:"nested_docker"`
}

// dockerMemoryMinBytes 是 docker 接受的最小内存上限（`--memory` 低于 6MiB 时 docker 拒绝创建容器）。
const dockerMemoryMinBytes = 6 << 20

// dockerMemoryRe 是 docker CLI 接受的 `--memory` 写法（go-units RAMInBytes）：数字、可选一个空格、
// 可选后缀——单独的 b，或单位 k/m/g/t/p 后跟可选的 b / ib（不区分大小写，按 1024 进位）；没有后缀时是字节。
// 单位后只跟 i（如 6mi）docker 不认，这里同样拒绝。
var dockerMemoryRe = regexp.MustCompile(`^(\d+(?:\.\d+)?) ?((?i:[kmgtp](?:i?b)?|b))?$`)

// MemoryBytes 把 Memory 解析为整数字节数。空串或数值恰为 0 返回 0（不限内存）；写法不合 docker、
// 正数换算后低于 docker 下限 6MiB（先比较再取整，0.5、1k 这类正数不会截成 0 变成不限）时报错。
func (t DockerType) MemoryBytes() (int64, error) {
	s := strings.TrimSpace(t.Memory)
	if s == "" {
		return 0, nil
	}
	m := dockerMemoryRe.FindStringSubmatch(s)
	if m == nil {
		return 0, fmt.Errorf("%q 不是 docker 的内存写法（如 4g、512m；0 = 不限）", t.Memory)
	}
	v, err := strconv.ParseFloat(m[1], 64)
	if err != nil {
		return 0, fmt.Errorf("%q 不是 docker 的内存写法（如 4g、512m；0 = 不限）", t.Memory)
	}
	if v == 0 {
		return 0, nil
	}
	if u := strings.ToLower(m[2]); u != "" && u[0] != 'b' {
		v *= math.Pow(1024, float64(strings.IndexByte("kmgtp", u[0])+1))
	}
	if v < dockerMemoryMinBytes {
		return 0, fmt.Errorf("%q 至少为 6m（0 = 不限）", t.Memory)
	}
	if v >= math.MaxInt64 {
		return 0, fmt.Errorf("%q 超出范围", t.Memory)
	}
	return int64(v), nil
}

// MemoryMB 返回内存上限的 MiB 数；0 表示不限（写法无效时也是 0，加载配置时已校验）。
func (t DockerType) MemoryMB() int {
	b, _ := t.MemoryBytes()
	return int(b >> 20)
}

// SysboxRuntime 是嵌套 Docker 唯一支持的容器运行时。
const SysboxRuntime = "sysbox-runc"

// validateDockerTypes 校验各类型的 cpus / memory 与 runtime / nested_docker（M11a）。
func validateDockerTypes(types map[string]DockerType) []error {
	names := make([]string, 0, len(types))
	for name := range types {
		names = append(names, name)
	}
	slices.Sort(names)
	var errs []error
	for _, name := range names {
		t := types[name]
		if !(t.CPUs >= 0) || math.IsInf(t.CPUs, 0) {
			errs = append(errs, fmt.Errorf("docker.types.%s.cpus %v 必须是非负数（0 = 不限）", name, t.CPUs))
		}
		if _, err := t.MemoryBytes(); err != nil {
			errs = append(errs, fmt.Errorf("docker.types.%s.memory: %w", name, err))
		}
		if t.Runtime != "" && t.Runtime != SysboxRuntime {
			errs = append(errs, fmt.Errorf("docker.types.%s.runtime %q 无效：只接受空或 %s", name, t.Runtime, SysboxRuntime))
		}
		if t.NestedDocker && t.Runtime != SysboxRuntime {
			errs = append(errs, fmt.Errorf("docker.types.%s：nested_docker 需要 runtime: %s；特权模式不受支持，见 docs/deploy.md", name, SysboxRuntime))
		}
	}
	return errs
}

// Docker 是 docker 驱动配置。
type Docker struct {
	Image        string                `yaml:"image"`
	ExtraRunArgs []string              `yaml:"extra_run_args"`
	Types        map[string]DockerType `yaml:"types"`
	DefaultType  string                `yaml:"default_type"`
	// PidsLimit 是所有类型的 `docker run --pids-limit`（M11a 审查修复）；缺省 4096，0 = 不限。
	PidsLimit int `yaml:"pids_limit"`
	// PullInterval 是 provider 定时 `docker pull` Image 的间隔：标签指向新构建时，之后新建的 orb 用新镜像（GHCR 的
	// oryn-orb:<版本> 每周重建）。缺省 DefaultPullInterval，0 = 不检查；本机构建、从没拉取过的镜像（没有 RepoDigests）跳过。
	PullInterval Duration `yaml:"pull_interval"`
	// Sandbox 是 docker 后端的 agent 沙箱设置（M30）。
	Sandbox DockerSandbox `yaml:"sandbox"`
}

// DockerSandbox 是 docker 驱动的沙箱配置（M30）。
type DockerSandbox struct {
	Enabled bool `yaml:"enabled"`
	// Network 是 egress 模式接入的 docker 网络（由 deploy/docker/oryn-sbx-net.sh 建立）；Enabled 时必填。
	Network string `yaml:"network"`
	// DNS 是 egress 模式的 --dns，每项须是 IP。
	DNS []string `yaml:"dns"`
	// SocketDir 存各沙箱的 link 中继 socket（<socket_dir>/<orbId>/link.sock）；须是绝对路径，缺省 DefaultSandboxSocketDir。
	SocketDir string `yaml:"socket_dir"`
}

// DefaultSandboxSocketDir 是 docker.sandbox.socket_dir 的缺省值。
const DefaultSandboxSocketDir = "/run/oryn-sbx"

// validate 只在 Enabled 时校验；错误前缀均为 docker.sandbox.。
func (s DockerSandbox) validate() []error {
	if !s.Enabled {
		return nil
	}
	var errs []error
	if s.Network == "" {
		errs = append(errs, errors.New("docker.sandbox.network 在 enabled 时必填（见 deploy/docker/oryn-sbx-net.sh）"))
	}
	if !filepath.IsAbs(s.SocketDir) {
		errs = append(errs, fmt.Errorf("docker.sandbox.socket_dir %q 必须是绝对路径", s.SocketDir))
	}
	for _, d := range s.DNS {
		if _, err := netip.ParseAddr(d); err != nil {
			errs = append(errs, fmt.Errorf("docker.sandbox.dns %q 不是 IP 地址", d))
		}
	}
	return errs
}

// DefaultPidsLimit 是 docker.pids_limit 的缺省值。
const DefaultPidsLimit = 4096

// DefaultPullInterval 是 docker.pull_interval 的缺省值。
const DefaultPullInterval = Duration(time.Hour)

// Dispatch 是 dispatch 驱动配置。
type Dispatch struct {
	Script string `yaml:"script"`
}

// Provider 对应 /etc/oryn/provider.yaml。
type Provider struct {
	URL         string      `yaml:"url"`
	TokenFile   string      `yaml:"token_file"`
	OrbURL      string      `yaml:"orb_url"`
	Driver      string      `yaml:"driver"`
	Docker      Docker      `yaml:"docker"`
	Dispatch    Dispatch    `yaml:"dispatch"`
	Firecracker Firecracker `yaml:"firecracker"`
}

// DefaultDockerTypes 是默认 orb 规格。
func DefaultDockerTypes() map[string]DockerType {
	return map[string]DockerType{
		"small":  {CPUs: 2, Memory: "4g"},
		"medium": {CPUs: 4, Memory: "8g"},
		"large":  {CPUs: 8, Memory: "16g"},
	}
}

// LoadProvider 读取 provider 配置并补默认值。
func LoadProvider(path string) (Provider, error) {
	c := Provider{
		Driver:      "docker",
		Docker:      Docker{Image: "oryn-orb:dev", DefaultType: "medium", PidsLimit: DefaultPidsLimit, PullInterval: DefaultPullInterval},
		Firecracker: DefaultFirecracker(),
	}
	if err := decodeStrict(path, &c); err != nil {
		return c, err
	}
	if len(c.Docker.Types) == 0 {
		c.Docker.Types = DefaultDockerTypes()
	}
	if len(c.Firecracker.Types) == 0 {
		c.Firecracker.Types = DefaultFirecrackerTypes()
	}
	if c.OrbURL == "" {
		c.OrbURL = c.URL
	}
	if c.Docker.Sandbox.SocketDir == "" {
		c.Docker.Sandbox.SocketDir = DefaultSandboxSocketDir
	}
	var errs []error
	if u, err := url.Parse(c.URL); err != nil || u.Scheme == "" || u.Host == "" {
		errs = append(errs, fmt.Errorf("url %q 必须是绝对 URL", c.URL))
	}
	if c.TokenFile == "" {
		errs = append(errs, errors.New("token_file 不能为空"))
	}
	errs = append(errs, validateDockerTypes(c.Docker.Types)...)
	if c.Docker.PidsLimit < 0 {
		errs = append(errs, fmt.Errorf("docker.pids_limit %d 不能为负（0 = 不限）", c.Docker.PidsLimit))
	}
	if c.Docker.PullInterval < 0 {
		errs = append(errs, fmt.Errorf("docker.pull_interval %s 不能为负（0 = 不检查）", c.Docker.PullInterval.D()))
	}
	switch c.Driver {
	case "docker":
		if _, ok := c.Docker.Types[c.Docker.DefaultType]; !ok {
			errs = append(errs, fmt.Errorf("docker.default_type %q 不在 types 中", c.Docker.DefaultType))
		}
		errs = append(errs, c.Docker.Sandbox.validate()...)
	case "dispatch":
		if c.Dispatch.Script == "" {
			errs = append(errs, errors.New("driver=dispatch 时 dispatch.script 必填"))
		}
	case "process":
	case "firecracker":
		errs = append(errs, c.Firecracker.validate()...)
	case "runner":
		errs = append(errs, errors.New(`driver "runner" 无效：runner 不经 provider 进程，在那台机器上以 orbd run --runner 接入`))
	default:
		errs = append(errs, fmt.Errorf("driver %q 无效", c.Driver))
	}
	if err := errors.Join(errs...); err != nil {
		return c, fmt.Errorf("%s: %w", path, err)
	}
	return c, nil
}

func decodeStrict(path string, out any) error {
	b, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	dec := yaml.NewDecoder(bytes.NewReader(b))
	dec.KnownFields(true)
	if err := dec.Decode(out); err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	return nil
}
