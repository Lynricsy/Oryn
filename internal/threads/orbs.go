package threads

import (
	"context"
	"encoding/json"
	"io"
	"time"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/link"
	"github.com/Lynricsy/Oryn/internal/orbs"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

// orb 状态中本包关心的几个（与 internal/orbs 的状态名一致）。
const (
	orbStateReady   = "ready"
	orbStateStopped = "stopped"
	orbStateDeleted = "deleted"
	orbStateFailed  = "failed"
)

// orbSuspended 判断 orb 是否处于暂停或恢复途中（此时现有 agent 流不可用于下发命令）。
func orbSuspended(state string) bool {
	switch state {
	case "freezing", "frozen", "stopping", "stopped", "waking", "failed", "deleting":
		return true
	}
	return false
}

// orbStopped 判断 orb 是否正在或已经停机（唤醒要冷启动；聚焦不唤醒它）。
func orbStopped(state string) bool {
	return state == "stopping" || state == "stopped"
}

// orbGoingDown 判断 orb 是否正在或已经挂起 / 失败 / 删除（不会自行恢复，只有唤醒才能让 agent 再次可用）。
// 与 orbSuspended 的区别：waking 等恢复途中的状态不算（agent 会自行就绪）。
func orbGoingDown(state string) bool {
	switch state {
	case "freezing", "frozen", "stopping", "stopped", "failed", "deleting", orbStateDeleted:
		return true
	}
	return false
}

// Orb 事件种类（与 internal/orbs 的 Event.Kind 一致）。
const (
	OrbEventState    = "state"
	OrbEventLinkUp   = "link_up"
	OrbEventLinkDown = "link_down"
	// OrbEventSetup 表示 orb 新增了一条 setup / resume 运行记录（只需推送 orb 更新）。
	OrbEventSetup = "setup"
	// OrbEventServices 表示 orb 的服务镜像、portal 或公开分享变化（只需推送 orb 更新，与 orbs.EventServices 同值）。
	OrbEventServices = "services"
	// OrbEventPressure 表示 orb 持续紧张的资源有变化（只需推送 orb 更新，与 orbs.EventPressure 同值）。
	OrbEventPressure = "pressure"
	// OrbEventDesktop 表示 orb 的桌面镜像或浏览器 Profile 绑定变化（只需推送 orb 更新，与 orbs.EventDesktop 同值）。
	OrbEventDesktop = "desktop"
	// OrbEventMissing 表示暂时查不到机器的原因有变化（只需推送 orb 更新，与 orbs.EventMissing 同值）。
	OrbEventMissing = "missing"
	// OrbEventPool 表示 orb 的预热池状态或项目快照发布进展变化（只需推送 orb 更新，与 orbs.EventPool 同值；M11a）。
	OrbEventPool = "pool"
	// OrbEventLinkedRepos 表示 orb 的关联仓库挂载（orb_repos）有增加或状态变化（M53，与 orbs 的 linked_repos 同值）：
	// 只需重推该 orb 上各线程的 linkedRepos。
	OrbEventLinkedRepos = "linked_repos"
	// OrbEventConfigKept 表示 orb 里改过的配置有了新的留底（只需推送 orb 更新，与 orbs.EventConfigKept 同值）。
	OrbEventConfigKept = "config_kept"
)

// orbEventResync 是线程服务自己排入的事件（不来自 orbs）：按库里的当前行重读 orb 状态，走 handleOrbEvent 的同一条路径。
// 启动对账（unbindDeletedOrbs）用它补上重启时丢失的 deleted 事件。
const orbEventResync = "resync"

// OrbCreate 是新建 orb 的参数（对应 orbs.CreateParams）；空 Provider / Type 由 orbs 按 C3 规则取默认。
// 字段须与 orbs.CreateParams 逐一相同（适配器直接做类型转换）。
type OrbCreate struct {
	// Provider 是 provider 的名字；ProviderID 是它的 id，非空时只用它。
	Provider, ProviderID, Type, ProjectID, SnapshotOf, SnapshotID string
	// BrowserProfileID 非空时新 orb 选用该浏览器 Profile（M8）；ProfileMode 为 apigen.BrowserProfileMode（空 = exclusive）。
	BrowserProfileID string
	ProfileMode      string
	// Coordinator 对应 orbs.CreateParams.Coordinator（本包从不置位：协调 orb 由 internal/coord 直接创建）。
	Coordinator bool
	// Pool 对应 orbs.CreateParams.Pool（M11a 预热池 orb；本包从不置位）。
	Pool bool
	// Prebuild / FromBase / PrebuildTarget 对应 orbs.CreateParams 的同名字段（M35 预构建的构建 orb；本包从不置位）。
	Prebuild, FromBase bool
	PrebuildTarget     string
	// Computer 对应 orbs.CreateParams.Computer（M19 助手的电脑；本包从不置位）。
	Computer bool
	// GithubIdentity 对应 orbs.CreateParams.GithubIdentity（M14：user / agent；空串等同 user）。
	GithubIdentity string
	// Automation 对应 orbs.CreateParams.Automation（M18：新 orb 是否标为全自动）。
	Automation bool
	// Box 对应 orbs.CreateParams.Box（M23 box 的常驻 orb；本包从不置位）。
	Box bool
	// SandboxNetwork 对应 orbs.CreateParams.SandboxNetwork（M30 agent 沙箱；本包从不置位）。
	SandboxNetwork string
	// SwapOp 对应 orbs.CreateParams.SwapOp（M37：新 orb 是该搬迁的目标，与 orb 同一事务写入 swap_ops.to_orb_id）。
	SwapOp string
	// Untrusted 对应 orbs.CreateParams.Untrusted（M38：不可信线程的新 orb；快照派生由 orbs 按来源 orb 再置一次）。
	Untrusted bool
	// CheckOnly 对应 orbs.CreateParams.CheckOnly；线程服务自己不建这种环境。
	CheckOnly bool
	// EgressOverride 对应 orbs.CreateParams.EgressOverride（M39 恢复：原样还原来源 orb 的桌面出口覆盖）。
	EgressOverride *string
}

// CodeOrbIsPooled 是把线程挂到预热池 orb 上（executor.kind = orb 指向池 orb）的错误码（M11a，HTTP 409）。
const CodeOrbIsPooled = "orb_is_pooled"

// CodeOrbIsComputer 是把线程挂到助手的电脑上的错误码（M19，HTTP 409）：那台 orb 只给全局助手遥控。
const CodeOrbIsComputer = "orb_is_computer"

// Profiles 决定新 orb 选用的浏览器 Profile（internal/desktop.Service 实现）。
type Profiles interface {
	// ResolveForNewOrb：explicit == nil → 项目默认；空串 → 不用；否则须存在。以 exclusive 选用正被独占持有的 Profile
	// 返回带 ProfileInUseConflict 的错误（Coded() = profile_in_use）。
	ResolveForNewOrb(ctx context.Context, explicit *string, projectID string, mode apigen.BrowserProfileMode) (string, error)
}

// ProfileHandOver 是热换改绑时的桌面状态移交（M37，internal/desktop.Service 实现）。
type ProfileHandOver interface {
	// HandOver 把 from 的 Profile 绑定、独占租约与桌面出口临时覆盖移交给 to，并在同一事务里执行 inTx（改绑线程）；
	// 事务失败时什么都不变。
	HandOver(ctx context.Context, from, to string, inTx func(q *db.Queries) error) error
}

// WorkspaceArchives 是恢复工作区与跨 provider 热换用到的归档服务（M39，internal/wsarchive.Service 实现；见 workspace.go）。
// 本包不引用 wsarchive：失败原因从归档行的 error_code 读，桌面状态从 desktop_state 的 JSON 解。
type WorkspaceArchives interface {
	// Get 读归档行；不存在时返回错误。
	Get(ctx context.Context, id string) (db.WorkspaceArchive, error)
	// Begin 为 orb 写 exporting 的归档行（同时是「保存中」标记：orb 唤醒后不跑 resume、不起服务与 agent）。
	Begin(ctx context.Context, orbID, purpose string) (db.WorkspaceArchive, error)
	// Write 导出 threads 的工作区并加密落盘；purpose = transfer 成功即 ready，失败时行已置 failed(error_code)。
	Write(ctx context.Context, archiveID string, threads []string) (db.WorkspaceArchive, error)
	// Import 把 verifying / ready 的归档流给 orb。
	Import(ctx context.Context, archiveID, orbID string) (apigen.WorkspaceImportResult, error)
	// Release 软删归档（同事务清线程引用）并删文件；重复释放无操作（仍删文件）。
	Release(ctx context.Context, archiveID string) error
}

// OrbEvent 是 orb 状态或 link 变化（对应 orbs.Event，字段须与之逐一相同）。
type OrbEvent struct {
	OrbID string
	Kind  string
	From  string
	To    string
	Orb   db.Orb
	// Seq 是该次状态变化写入的 orb_events.id（单调）；非状态事件为当时已知的最大值。
	// 事件在事务提交后才发出、可能乱序到达：Seq 小于已应用值的状态事件是过时的。
	Seq int64
	// Link 是 link_up / link_down 所说的那条 link 的代号（见 Orbs.LinkGen）。
	Link uint64
}

// Orbs 是线程服务依赖的 orb 生命周期接口（契约 §2.1，由 internal/orbs.Service 经薄适配实现）。
type Orbs interface {
	// Resize 就地把 orb 改成类型 typ 并等待完成；provider 报告的失败是 *orbs.ResizeError，其它错误不能说明变没变。
	Resize(ctx context.Context, orbID, typ string) error
	// ApplyLink 给 ready 却没有 link 的 orb 补上断开的时刻（Orb.linkDownAt）。
	ApplyLink(v *apigen.Orb)
	// Pressure 返回 orb 现在持续紧张的资源。
	Pressure(orbID string) []apigen.OrbPressureKind
	// Terminals 返回 orb 的终端里正在运行的程序（有它们时 orb 不休眠）。
	Terminals(orbID string) []string
	Create(ctx context.Context, p OrbCreate) (db.Orb, error)
	Wake(ctx context.Context, orbID string) error
	// WakeIf 同 Wake，但在改状态的那个事务里先问 check（只能用传入的 q），它返回错误就不唤醒并原样返回；orb 正在暂停时什么也不做。
	WakeIf(ctx context.Context, orbID string, check func(q *db.Queries) error) error
	// Snapshot 以 snapID 为名拍快照并等待完成；按 (orb, snapID) 幂等，同名任务已存在时加入它。
	Snapshot(ctx context.Context, orbID, snapID string) error
	Ctl(orbID string) (*link.Ctl, bool)
	// LinkGen 是 orb 最近一条 link 的代号（可能已断开），越新越大；0 = 还没连上过。
	LinkGen(orbID string) uint64
	// FlushOmpApply 在起 agent 之前把已保存、还没下发的 omp 配置发完；没有待下发的立即返回（internal/orbs/apply.go）。
	FlushOmpApply(ctx context.Context)
	HandleRequest(method string, fn func(ctx context.Context, orbID string, params json.RawMessage) (any, error))
	HandleNotify(method string, fn func(ctx context.Context, orbID string, params json.RawMessage))
	HandleStream(t string, fn func(ctx context.Context, orbID string, h link.StreamHeader, st *link.Stream))
	Subscribe(fn func(OrbEvent))
	// StopForArchive / Resume / AwaitingImport 见 internal/orbs/hold.go：跨 provider 更换的来源停机后再保存，目标导入完成
	// 之后才跑 resume、起服务。
	StopForArchive(ctx context.Context, orbID string) error
	Resume(orbID string)
	AwaitingImport(orbID string) bool
	// ReadyForArchive 让搁置中的来源能完整保存（internal/orbs/keeper.go）；还没连上时返回 orbs.ErrOrbNotReady。
	ReadyForArchive(ctx context.Context, orbID string) error
	// CloseWrites / OpenWrites / BeginThreadWrite 是 orb 的写入口（internal/orbs/writegate.go）：更换环境从拍快照之前到
	// 改绑或失败之后关着它。
	CloseWrites(orbID string) bool
	OpenWrites(orbID string, moved bool)
	BeginThreadWrite(ctx context.Context, orbID, threadID string) (t db.Thread, done func(), err error)
	TouchUser(ctx context.Context, orbID string)
	TouchAgent(ctx context.Context, orbID string)
	// SetQuiescence 注册冻结 / 停机闸门（契约 §1 TryQuiesce）：fn 持有该 orb 全部线程的锁确认静止后调用 commit
	// （orbs 在其中做状态 CAS），返回 commit 的结果；命令准入同样持线程锁，因此与冻结串行。
	SetQuiescence(fn func(orbID string, commit func() bool) bool)
	Kick(orbID, reason string)
	// HasFeature 报告 orb 当前已 hello 的 link 是否声明了 feature（M9：协调线程要求 "coordinator"）。
	HasFeature(orbID, feature string) bool
	// Delete 删除 orb（先 shutdown 再入队 delete）；契约 C4：建线程事务失败时回收本次新建的 orb。
	Delete(ctx context.Context, orbID string) error
	// DeleteUnused 在除 except 之外没有任何线程（含已归档的）引用 orb 时删除它（判定与删除同一事务），返回是否删除；
	// runner、协调 orb、助手的电脑与 box 从不删除。线程删除后回收它的 orb（except 为空）。
	DeleteUnused(ctx context.Context, orbID, except string) (bool, error)
	// ClaimPool 认领一台与 p 匹配（项目、provider、类型、配置哈希）的预热池 orb（M11a）；没有可认领的返回 false，
	// 调用方照常 Create。认领成功的 orb 已离开池（或处于 claimed，刷新后进入 ready）。
	ClaimPool(ctx context.Context, p OrbCreate) (db.Orb, bool)
	// RunnerOrb 返回 provider id 对应的在用 runner（其常驻 orb 与最近一次上报的目录 / 特性，M11b）；不是在用的 runner →
	// orbs.ErrNotFound。
	RunnerOrb(ctx context.Context, providerID string) (orbs.Runner, error)
	// Features 返回 orb 的种类（orbs.KindOrb / KindRunner）与已知特性（活动 link 的 hello；没有 link 时 runner 取
	// 最近一次上报的，普通 orb 为 nil）。M11b：runner 未上报 terminal 时不发 terminal_configure。
	Features(orbID string) (kind string, features []string)
	// FlushEntries 让 orb 把线程的会话文件读到末尾，返回库里的条目是否追平；没有 link 返回 ErrOrbNotReady，orbd 不认识返回 ErrOrbdOutdated。
	FlushEntries(ctx context.Context, orbID, threadID string) (current bool, err error)
	// BoxStopped 报告 orbID 是不是一台被闸门挡住的 box（M23：主人或时段停下了它）；不是 box 时为 false。
	BoxStopped(ctx context.Context, orbID string) bool
	// Pause 手动冻结（orbs.PauseFreeze）或停机（M37：热换完成后冻结被换下的旧 orb）。
	Pause(ctx context.Context, orbID, mode string) error
	// PutBlob 把会话引用的一个附件放进 orb（恢复后补回备份里没有的图片）。
	PutBlob(ctx context.Context, orbID, sha string, body io.Reader) error
	// RestoreSessions 把控制面记录的会话文件写进新环境；GiveUp 停止等待机器不见了的 orb（renew.go）。
	RestoreSessions(ctx context.Context, orbID string, body io.Reader) (apigen.WorkspaceImportResult, error)
	GiveUp(ctx context.Context, orbID string) error
	// SwapProbe 对 orb 发 ctl swap.probe（M37：改绑前验证线程的会话能在目标 orb 上续上；见 orbs.Service.SwapProbe）。
	SwapProbe(ctx context.Context, orbID string, threads []apigen.LinkCtlSwapProbeThread, timeout time.Duration) (apigen.LinkCtlSwapProbeResult, error)
	// MountLinked 给 orb 挂载关联仓库（M53）：写入 orb_repos（pending）并在后台同步；挂载总数超过上限时返回
	// orbs.ErrMountLimit。
	MountLinked(ctx context.Context, orbID string, mounts []orbs.LinkedMount) error
	// CopyLinked 把来源 orb 的挂载复制给新 orb（分叉、热换、恢复；不触发同步，新 orb 的 setup 会带上）。
	CopyLinked(ctx context.Context, fromOrb, toOrb string) error
	// SyncLinked 对 orb 下发一次 linked.apply 并回写挂载状态（orb 不在 ready 时无操作）。
	SyncLinked(ctx context.Context, orbID string) error
}
