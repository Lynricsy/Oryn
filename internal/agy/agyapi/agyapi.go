// Package agyapi 是 M50 Antigravity 订阅模型供应商的控制面契约：网关服务（internal/agy）实现 Service，
// HTTP API（internal/api/antigravity.go）只依赖本包，两边不互相 import。时间一律是 Unix 毫秒，0 = 没有。
package agyapi

import (
	"context"
	"errors"
	"fmt"
	"net/http"
)

// AccountState 是 Antigravity 账号的状态（与 antigravity_settings.account_state 同值）。
type AccountState string

const (
	AccountSignedOut    AccountState = "signed_out"   // 没登录过或已登出
	AccountOK           AccountState = "ok"           // 可用
	AccountReauth       AccountState = "reauth"       // 登录过期，要重新登录
	AccountVerification AccountState = "verification" // Google 要求验证（Detail 是验证链接）
	AccountSuspended    AccountState = "suspended"    // 被停用（TOS_VIOLATION）：熔断，重新登录前不再起任何会话
)

// SystemPlacement 是系统提示词的放置方式。
const (
	PlacementUser   = "user"   // 首条用户消息的 <external_system_instructions>（默认）
	PlacementAppend = "append" // _meta.antigravity.systemPrompt.append
)

// CloakScope 是改写规则的作用范围。
const (
	ScopeSystem = "system" // 只改系统块
	ScopeAll    = "all"    // 系统块、用户轮次与历史都改
)

// CloakRule 是一条句子级改写规则：Pattern 是 Go 正则（匹配时忽略大小写、词间空白宽松）。
type CloakRule struct {
	ID          string `json:"id"`
	Pattern     string `json:"pattern"`
	Replacement string `json:"replacement"`
	Scope       string `json:"scope"` // ScopeSystem / ScopeAll
}

// Settings 是主人可改的选项。
type Settings struct {
	Cloak           bool        `json:"cloak"`
	SystemPlacement string      `json:"systemPlacement"`
	CloakRules      []CloakRule `json:"cloakRules"` // 主人追加的规则（不含内置）
	// BuiltinRules 是内置改写规则（只读，供设置页展示）。
	BuiltinRules []CloakRule `json:"builtinRules"`
}

// SettingsPatch 是 PUT /api/v1/antigravity/settings 的请求体；nil 字段不改。
type SettingsPatch struct {
	Enabled *bool `json:"enabled,omitempty"`
	// AcknowledgeRisk 为真时记录风险确认时刻；为假时清除确认（同时停用）。
	AcknowledgeRisk *bool        `json:"acknowledgeRisk,omitempty"`
	Cloak           *bool        `json:"cloak,omitempty"`
	SystemPlacement *string      `json:"systemPlacement,omitempty"`
	CloakRules      *[]CloakRule `json:"cloakRules,omitempty"`
}

// InstallJob 是一次 agy 安装或更新。
type InstallJob struct {
	State      string `json:"state"` // running / done / failed
	Version    string `json:"version,omitempty"`
	Downloaded int64  `json:"downloaded"`
	Total      int64  `json:"total"` // 0 = 未知
	Error      string `json:"error,omitempty"`
	StartedAt  int64  `json:"startedAt"`
	FinishedAt int64  `json:"finishedAt,omitempty"`
}

// Binary 是 agy 二进制的状态。
type Binary struct {
	Path     string `json:"path,omitempty"`    // 空 = 没装
	Version  string `json:"version,omitempty"` // agy --version 的版本号
	Verified bool   `json:"verified"`          // 在代码记录的验证过的版本区间内
	// Managed 为真时由 Oryn 安装在 <dir>/bin 下；为假时来自 antigravity.agy_path。
	Managed bool `json:"managed"`
	// MinVersion 是最低支持版本；Version 低于它时 Available 为假。
	MinVersion string      `json:"minVersion"`
	Install    *InstallJob `json:"install,omitempty"`
}

// Account 是账号状态。授权码与令牌从不出现在这里。
type Account struct {
	State  AccountState `json:"state"`
	Email  string       `json:"email,omitempty"`
	Detail string       `json:"detail,omitempty"` // verification 时是验证链接，suspended 时是停用原文
}

// Model 是名单里的一个模型（注入 models.yml 时的元数据）。
type Model struct {
	ID            string   `json:"id"`
	Name          string   `json:"name"`
	Efforts       []string `json:"efforts,omitempty"` // 思考档位；空 = 不支持思考档位
	DefaultEffort string   `json:"defaultEffort,omitempty"`
	ContextWindow int      `json:"contextWindow"`
	MaxTokens     int      `json:"maxTokens"`
	Input         []string `json:"input"` // text / image / audio / video；后两种只在当前的 agy 能传时才有
}

// QuotaBucket 是一个额度桶。
type QuotaBucket struct {
	ID                string  `json:"id"`
	Name              string  `json:"name"`
	Window            string  `json:"window,omitempty"`
	RemainingFraction float64 `json:"remainingFraction"`
	ResetTime         int64   `json:"resetTime,omitempty"`
	Disabled          bool    `json:"disabled"`
}

// QuotaGroup 是一组额度桶。
type QuotaGroup struct {
	Name    string        `json:"name"`
	Buckets []QuotaBucket `json:"buckets"`
	// Models 是这组额度管的模型 id，交给网页前由 quota.MarkAntigravity 填
	Models []string `json:"models,omitempty"`
}

// Quota 是额度查询结果（只在内存，缓存 5 分钟）。
type Quota struct {
	Groups    []QuotaGroup `json:"groups"`
	FetchedAt int64        `json:"fetchedAt"`
	Error     string       `json:"error,omitempty"`
}

// Sandbox 是本机对 agy 的隔离能力报告（任何一层不满足都如实显示）。
type Sandbox struct {
	User            string   `json:"user,omitempty"` // agy 运行的系统账号；空 = 与 orynd 同账号
	SwitchUser      bool     `json:"switchUser"`     // 能换到专用账号（orynd 是 root）
	RestrictPaths   bool     `json:"restrictPaths"`  // Landlock 文件访问限制生效
	RestrictConnect bool     `json:"restrictConnect"`
	LandlockABI     int      `json:"landlockAbi"`
	Notes           []string `json:"notes,omitempty"`
}

// DeniedHost 是 agy 出口代理拒绝过的主机。
type DeniedHost struct {
	Host   string `json:"host"`
	Count  int    `json:"count"`
	LastAt int64  `json:"lastAt"`
}

// Diagnostics 是设置页诊断区的内容。
type Diagnostics struct {
	DeniedHosts          []DeniedHost `json:"deniedHosts"`
	LastPromptRejectedAt int64        `json:"lastPromptRejectedAt,omitempty"`
	LastError            string       `json:"lastError,omitempty"`
	LogTail              string       `json:"logTail,omitempty"` // agy stderr 与 acp.log 的尾部
}

// Status 是 GET /api/v1/antigravity 的响应。
type Status struct {
	// Available 为假时本机不能运行 agy（平台、沙箱、二进制缺失或过旧），UnavailableReason 说明原因。
	Available         bool        `json:"available"`
	UnavailableReason string      `json:"unavailableReason,omitempty"`
	Enabled           bool        `json:"enabled"`
	RiskAckAt         int64       `json:"riskAckAt,omitempty"`
	Binary            Binary      `json:"binary"`
	Account           Account     `json:"account"`
	Models            []Model     `json:"models"`
	RosterAt          int64       `json:"rosterAt,omitempty"`
	Quota             *Quota      `json:"quota,omitempty"`
	Settings          Settings    `json:"settings"`
	ActiveSessions    int         `json:"activeSessions"`
	MaxSessions       int         `json:"maxSessions"`
	Sandbox           Sandbox     `json:"sandbox"`
	Diagnostics       Diagnostics `json:"diagnostics"`
	// LoginID 非空时有一次进行中的登录。
	LoginID string `json:"loginId,omitempty"`
}

// LoginStart 是 POST /api/v1/antigravity/login 的响应。
type LoginStart struct {
	LoginID   string `json:"loginId"`
	URL       string `json:"url"` // Google 授权地址：主人在自己的浏览器里打开
	ExpiresAt int64  `json:"expiresAt"`
}

// Service 是网关对控制面 API 提供的操作。全部方法只该由主人本人（网页会话或设备）调用，鉴权由 API 层做。
type Service interface {
	Status(ctx context.Context) (Status, error)
	// UpdateSettings 应用补丁。启用而没有确认风险 → ErrRiskAckRequired；规则不合法 → *Error{400, "invalid_rule"}。
	UpdateSettings(ctx context.Context, p SettingsPatch) (Status, error)
	// InstallBinary 开始安装或更新 agy（后台作业）；已有进行中的 → ErrInstallBusy。
	InstallBinary(ctx context.Context) (Status, error)
	// BeginLogin 起 `agy acp --login` 并返回授权地址；已有进行中的 → ErrLoginBusy；本机不可用 → ErrUnavailable。
	BeginLogin(ctx context.Context) (LoginStart, error)
	// FinishLogin 提交授权码，等登录完成并探一次会话；id 不对 → ErrLoginNotFound。
	FinishLogin(ctx context.Context, loginID, code string) (Status, error)
	// CancelLogin 取消进行中的登录；id 不对 → ErrLoginNotFound。
	CancelLogin(ctx context.Context, loginID string) error
	// SignOut 关全部会话，删凭据、会话库与账本。
	SignOut(ctx context.Context) (Status, error)
	// RefreshQuota 立即查一次额度，并重新查看模型名单与各模型的档位、窗口。
	RefreshQuota(ctx context.Context) (Status, error)
}

// Error 是带 HTTP 状态与错误码的业务错误；API 层原样映射。
type Error struct {
	Status  int
	Code    string
	Message string
}

func (e *Error) Error() string { return fmt.Sprintf("antigravity: %s", e.Message) }

// Errorf 构造一个 *Error。
func Errorf(status int, code, format string, args ...any) *Error {
	return &Error{Status: status, Code: code, Message: fmt.Sprintf(format, args...)}
}

// 常用错误。比较用 errors.Is。
var (
	ErrRiskAckRequired = &Error{http.StatusConflict, "risk_ack_required", "启用前要先确认风险说明"}
	ErrLoginBusy       = &Error{http.StatusConflict, "login_busy", "已有一次进行中的登录"}
	ErrLoginNotFound   = &Error{http.StatusNotFound, "login_not_found", "登录不存在或已结束"}
	ErrInstallBusy     = &Error{http.StatusConflict, "install_busy", "已有一次进行中的安装"}
	ErrUnavailable     = &Error{http.StatusConflict, "antigravity_unavailable", "本机不能运行 agy"}
)

// AsError 把 err 解析成 *Error；不是业务错误时 ok 为假。
func AsError(err error) (e *Error, ok bool) {
	ok = errors.As(err, &e)
	return e, ok
}
