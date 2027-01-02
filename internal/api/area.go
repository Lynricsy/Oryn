package api

import (
	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/bots"
	"github.com/Lynricsy/Oryn/internal/bots/importer"
	"github.com/Lynricsy/Oryn/internal/cfgkeep"
	"github.com/Lynricsy/Oryn/internal/crosscheck"
	"github.com/Lynricsy/Oryn/internal/keep"
	"github.com/Lynricsy/Oryn/internal/portal"
	"github.com/Lynricsy/Oryn/internal/providerlogin"
	"github.com/Lynricsy/Oryn/internal/quota"
	"github.com/Lynricsy/Oryn/internal/relayquota"
	"github.com/Lynricsy/Oryn/internal/rooms"
	"github.com/Lynricsy/Oryn/internal/rules"
)

// area 聚合各领域处理器的依赖。每个领域在自己的 server_<领域>.go 中定义 <领域>Deps，
// 并在此处加一个指针字段（这是唯一需要多方编辑的位置，改动只加行）。
type area struct {
	Auth    *AuthDeps
	Orbs    *OrbsDeps
	Threads *ThreadsDeps
	// ConfigCopies 是 orb 里改过的全局配置的留底（configcopies.go）；nil 时回 501。
	ConfigCopies *cfgkeep.Service
	// SessionFiles 是会话附属文件的留存（sessionfiles.go）；nil 时回 501。
	SessionFiles *keep.Service
	Attachments  *AttachmentsDeps
	// PortalShares 为 nil（未配置 portal_domain）时分享接口回 409 portal_disabled。
	PortalShares *PortalDeps
	// Shares 是线程公开分享与文件发布（shares.go）；Notify 是通知与渠道（notifications.go）。
	Shares *ShareDeps
	Notify *NotifyDeps
	// Desktop 是 M8 桌面与浏览器 Profile（desktop.go）；nil 时这些接口回 501。
	Desktop *DesktopDeps
	// BrowserProxies 是 M36 浏览器出口代理（browser_proxies.go）；nil 时这些接口回 501。
	BrowserProxies *BrowserProxiesDeps
	// Coord 是 M9 的 Space、全局助手、协调宿主状态与操作记录（spaces.go、coordinator.go）；nil 时回 501。
	Coord *CoordDeps
	// Schedules 是 M9 的定时（schedules.go）；nil 时回 501。
	Schedules *ScheduleDeps
	// Stats 是 M10 的统计 meta 与预算（stats.go）；nil 时这两类接口回 501（只读聚合不依赖它）。
	Stats *StatsDeps
	// Ops 是控制面运维参数（ops_settings.go）；nil 时回 501。
	Ops *OpsDeps
	// Library 是 M13 的全局助手文件库（library.go）；nil 时文件库接口回 501。
	Library *LibraryDeps
	// Search 是对话内容全文搜索（search.go）；nil 时回 501。
	Search *SearchDeps
	// Favicon 是转录站点标记的网站图标代取（favicon.go）；nil 时回 501。
	Favicon *FaviconDeps
	// GitHub 是 M14 的 GitHub 集成（github.go）；nil 时回 501。
	GitHub *GitHubDeps
	// Artifacts 是 M14 的 Artifacts（artifacts.go）；nil 时回 501。
	Artifacts *ArtifactsDeps
	// Memory 是 M16 的内置 Hindsight 记忆（memory.go）；nil 时回 501 memory_unavailable。
	Memory *MemoryDeps
	// OwnerMemory 是 M17 全局助手的主人记忆（owner_memory.go）；nil 时回 501 owner_memory_unavailable。
	OwnerMemory *OwnerMemoryDeps
	// SSH 是 M18 的 SSH 主机与网关（ssh.go）；nil 时回 501。
	SSH *SSHDeps
	// Repos 是 M24 的项目仓库镜像（projectrepo.go）；nil 时回 501。
	Repos *ReposDeps
	// Boxes 是 M23 的 box（boxes.go）；nil 时回 501。
	Boxes *BoxesDeps
	// Sandboxes 是 M30 的 agent 沙箱（sandboxes.go）；nil 时回 501。
	Sandboxes *SandboxesDeps
	// Research 是 M26 全局助手的后台研究（research.go）；nil 时回 501。
	Research *ResearchDeps
	// Checks 是「做完换人查」（checks.go）；nil 时回 501。
	Checks *crosscheck.Service
	// BrowserRelay 是 M27 客户端浏览器中继（browser_relay.go）；nil 时回 501。
	BrowserRelay *BrowserRelayDeps
	// Todos 是项目待办（projecttodos.go）；nil 时回 501。
	Todos *TodosDeps
	// Rules 是项目规矩；nil 时回 501。
	Rules *rules.Service
	// Links 是 M53 的项目关联（projectlinks.go）；nil 时回 501。
	Links *LinksDeps
	// WorkspaceArchives 是 M39 的工作区归档（备份用量、Orb.reclaimAt；workspace_archives.go）；nil 时用量接口回 501、
	// Orb 不带回收时刻。
	WorkspaceArchives *WorkspaceArchivesDeps
	// Bots 是 M41 的 Bot（主 Bot 即全局助手）身份与技能；nil 时回 501。
	Bots *BotsDeps
	// Characters 是自己做的角色（characters.go）；nil 时回 501。
	Characters *CharactersDeps
	// Rooms 是 M46 的群聊房间（rooms.go）；nil 时回 501。
	Rooms *RoomsDeps
	// MCPOAuth 是 M43 控制面统一的 MCP OAuth（mcpoauth.go）；nil 时授权相关接口回 501。
	MCPOAuth *MCPOAuthDeps
	// Composer 是 M47 输入框的常用语与习惯（composer.go）；nil 时回 501。
	Composer *ComposerDeps
	// Patrol 是 M49 的巡视与建议（patrol.go）；nil 时回 501。
	Patrol *PatrolDeps
	// Recap 是 M54 的每日回顾（recap.go）；nil 时回 501。
	Recap *RecapDeps
	// DiskLow 返回数据盘快满的提醒（attention.go），空间够时返回 nil。
	DiskLow func() *apigen.DiskLow
	// Antigravity 是 M50 的 Antigravity 订阅模型供应商（antigravity.go）；nil 时回 501。
	Antigravity    *AntigravityDeps
	ProviderLogins *providerlogin.Service
	RelayQuotas    *relayquota.Service
	// Quota 判断哪份额度给哪些模型用、用完没有。
	Quota *quota.Service
	// Payments 是 Bots 的付款后端（payments.go）；nil 时回 501。
	Payments *PaymentsDeps
	// OnePassword 是 1Password 代填登录的设置（onepassword.go）；nil 时回 501。
	OnePassword *OnePasswordDeps
	// Refs 是 M51 agent 回复里 `oryn://` 控制面引用的解析（refs.go）；nil 时回 501。
	Refs *RefsDeps
}

// PortalDeps 是 portal 限时公开接口（portals.go）的依赖。
type PortalDeps struct {
	Service *portal.Service
}

// BotsDeps 是 Bot 接口的依赖。
type BotsDeps struct {
	Service *bots.Service
	// Import 是 M47 的 Bot 导入导出（bot_import.go）；nil 时预览、导入、导出回 501（模板与提示词不依赖它）。
	Import *importer.Service
}

// RoomsDeps 是房间接口的依赖。
type RoomsDeps struct {
	Service *rooms.Service
}
