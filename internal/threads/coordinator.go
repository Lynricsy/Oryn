package threads

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/ids"
	"github.com/Lynricsy/Oryn/internal/omprpc"
	"github.com/Lynricsy/Oryn/internal/secrets"
	"github.com/Lynricsy/Oryn/internal/store/db"
)

// 线程种类（M9）。协调对话（Space 的聊天与全局助手）也是 threads 表里的线程。
const (
	KindWork      = "work"
	KindSpace     = "space"
	KindAssistant = "assistant"
)

// CodeCoordinatorRestricted 是协调线程不允许的操作（命令、附件、fork、分享、挂到协调 orb）的错误码。
const CodeCoordinatorRestricted = "coordinator_restricted"

// CodeMainConversation 是主线对话不允许的操作（归档、标记已交付、删除；M19）的错误码。
const CodeMainConversation = "main_conversation"

// hostToolTimeout 是单次宿主工具调用的上限。
const hostToolTimeout = 60 * time.Second

// cmdOrigin 区分命令来源：客户端（主人）或自动化投递（定时、线程回报、agent 间消息）。
type cmdOrigin int

const (
	originUser cmdOrigin = iota
	originAuto
	// originAssistant 是全局助手的中止（只用于 abort）：同 originAuto，回报里另写明是助手中止的。
	originAssistant
)

// AutoMessage 是自动化（定时、线程回报、agent 间消息）投递的一条消息。
type AutoMessage struct {
	Text string
	// Steer 为真且线程正在工作时作为 steer 送达；否则排在当前回合之后。
	Steer bool
	// Tag 非空时跟踪这次投递的终态：恰好得到一次 Observer.TurnEnded（契约 C1）；空 = 不跟踪。
	Tag string
	// Peer 是这次投递涉及的另一方：派发它的协调对话，或回报说的是哪条线程。控制面重启后续投前按它重新核对范围（Coordinator.MayResume）；
	// 空 = 不涉及。
	Peer string
	// Key 非空时按它去重（须带 Tag 或 Peer）：消息落库，同一个线程对同一个 Key 只收一次，控制面重启后也一样；再投一次得到第一次的结果，还没有结果
	// 的等它的结果。确定没有送达的可以用同一个 Key 重投。没有送达时只答复发起方，不放到输入框上方。
	Key string
	// Kept 非空时（须带 Key，不带 Peer）agent 应答之后由发送队列负责到底：收下它的进程没了、追平的会话记录里没有它，说明没有读到，换进程后再送；
	// 没法确认的不再送，把 Kept 作为副本放到输入框上方并通知主人，OwnerReply 为真的可以取回重发。应答之前失败的仍答复发起方；副本已经留下时
	// 错误码是 CodeSendReturned，不要再投。
	Kept string
	// OwnerReply 为真表示正文是主人在卡片上的答复：带起的回合在通知上按主人发起（StateEvent.Auto 为假），其余仍按自动消息处理。
	OwnerReply bool
	// OwnerRefs 为真表示正文里有主人写的字，其中的密钥引用（@s:<id>）照常生效，别人写的部分由发起方先经 secrets.InertMentions。
	// 自动消息的正文多半是 agent 写的，缺省（OwnerReply 也为假时）引用一律失效。
	OwnerRefs bool
}

// autoInfo 是自动投递随命令记下的事（AutoMessage 的 Tag、Peer 与 OwnerReply）；主人的命令为零值。
type autoInfo struct {
	tag, peer  string
	ownerReply bool
}

// HostToolCall 是协调线程里 omp 发来的一次宿主工具调用。
type HostToolCall struct {
	// ThreadID 是协调对话；Kind 为其种类（space / assistant）；SpaceID 为 Space 聊天所属的 Space。
	ThreadID, Kind, SpaceID string
	// CallID 是 host_tool_call 帧的 id；ToolCallID 是模型侧的工具调用 id。
	CallID, ToolCallID, Name string
	Args                     json.RawMessage
	// OwnerTurn 为真表示这段活动里没有下发过自动化消息（主人亲发的回合）。用于审计的 origin，也参与放行：
	// 非主人回合里改身份与技能（M41）、新建或修改定时（M42）要主人确认，守门人按它区分 allow 档是否放行（M42）。
	OwnerTurn bool
	// TurnTag 是当前回合实际在执行的投递标签（M46：由注入的 user 输入认出，见 turntag.go）；空 = 主人消息、无标签的投递
	// 或归属不明（steer 并入、同一批注入多条、认不出），不得据它猜成某个带标签的回合。
	TurnTag string
	// Research 是研究员对话的角色（"web" / "private"，M26；其余为空）；Variant 是 orbd 报回的、在跑的 agent 的启动变体
	// （见 AgentProfile.Variant；未知为空）。两者都是控制面的事实，放行判断以它们为准。
	Research, Variant string
	// Update 把一份流式部分结果（`{content, details?}`）作为 host_tool_update 发给 omp（M19）；调用已结束或 agent 不在线时
	// 丢弃。可在任意 goroutine 调用。
	Update func(partial json.RawMessage)
}

// HostToolResult 是宿主工具的结果：Text 写进 content，Details 原样作为 details；Images 跟在 text 块之后
// （M19，出错时不带图）。Raw 非空时原样作为 result（M19：助手的电脑里的工具结果透传），其 isError 决定帧的 isError，
// 其余字段忽略。
type HostToolResult struct {
	Text    string
	Details any
	IsError bool
	Images  []HostToolImage
	Raw     json.RawMessage
}

// HostToolImage 是宿主工具结果里的一张图片（Data 为 base64）。
type HostToolImage struct {
	MimeType, Data string
}

// AgentProfile 是协调线程启动 agent 时的系统提示词与宿主工具表（set_host_tools 的 tools）。
type AgentProfile struct {
	SystemPrompt string
	Tools        []apigen.OmpFrame
	// Setup 非 nil 时，每次 agent.start 之前先以它对协调宿主执行一次 setup.run（M13 4.5）：还原受管的 omp 文件
	// （models.yml、config.yml），助手在上一次运行里用 write 改过的会被覆盖回来。
	Setup *apigen.LinkCtlSetupRunParams
	// Web 为真时 agent.start 带 web（M19 第一层：内置联网与生图、PI_PROXY、MCP 地址前缀）与 MCPToken（/mcp/ 路由的
	// 凭据）；只给全局助手，Space 协调者两者都没有（D10）。
	Web      bool
	MCPToken string
	// Variant 非空时 agent.start 带 variant（space_web / research_web / research_private / main_restricted，与 Web 互斥）；
	// MCPToken 在 Variant 为 research_private 时同样生效。
	Variant string
	// Skills 是全局助手对话加载的技能白名单（M44：agent.start 的 skills，按对话所属的 Bot 算出；只在 Web 时下发）；
	// nil = 不带，协调宿主用内置缺省。
	Skills []string
	// Advisor 非 nil 时，初始化帧以 set_setting（scope runtime）把 advisor.enabled 覆盖为它（按 Bot 开关顾问；研究员恒为关）：只作用于
	// 这个 agent 进程，不写回 config.yml；nil = 跟随全局 config.yml。
	Advisor *bool
}

// RecoveryTagPrefix 是恢复提示的投递标签前缀：它自己就让 agent 接着做被重启打断的一轮，不再另投续跑。
const RecoveryTagPrefix = "rcv_"

// RecoveryHead 是恢复提示的开头。
const RecoveryHead = "[Oryn recovery · automatic]"

// Coordinator 由 internal/coord 实现。
type Coordinator interface {
	// MayResume 报告控制面重启前投递、还没写给 agent 的消息现在还能不能投给 threadID（一方可能已不在另一方的范围内）。peer 见 AutoMessage.Peer，
	// 空的是升级之前受理的，只有 tag。
	MayResume(ctx context.Context, threadID, peer, tag string) bool
	// ResumesTurn 报告被控制面重启打断的一轮能不能由线程服务让 agent 接着做；tag 是开启它的投递的标签。受限的一段与房间回合由 coord
	// 自己重来。
	ResumesTurn(tag string) bool
	// EnsureOrb 返回（必要时创建）协调 orb。
	EnsureOrb(ctx context.Context) (orbID string, err error)
	AgentProfile(ctx context.Context, threadID string) (AgentProfile, error)
	// HostToolCall 执行一次宿主工具调用；ctx 在 omp 取消调用或超时时结束。
	HostToolCall(ctx context.Context, c HostToolCall) HostToolResult
	// HostToolTimeout 返回工具 name 的单次调用上限；0 表示缺省的 hostToolTimeout。
	HostToolTimeout(name string) time.Duration
	// SerialHostTool 报告工具 name 的调用是否须在本线程内按到达顺序串行执行（M41 tell_owner：消息按模型写的顺序落库）；
	// 其余工具照旧并发。
	SerialHostTool(name string, main bool) bool
	// UIAnswered 收到主人对控制面发起的待答请求（RequestUI）的应答；response 是 extension_ui_response 帧。
	// 在后台调用，每个请求至多一次。
	UIAnswered(ctx context.Context, threadID, requestID string, response json.RawMessage)
	// ReadThreadURI 解析调用方线程的一次 thread:// 读取（见 threaduri.go）；ctx 在 Core 取消或超时时结束。
	ReadThreadURI(ctx context.Context, r ThreadURIRequest) ThreadURIResult
}

// SetCoordinator 设置协调服务；须在服务对外可用之前调用。
func (s *Service) SetCoordinator(c Coordinator) { s.coord = c }

// 只把本机协调宿主的系统提示送进对话。普通 orb 的安装日志可能有密钥，不转发。
func (s *Service) onCoordPrepareLog(ctx context.Context, orbID string, raw json.RawMessage) {
	var log apigen.LinkCtlSetupLogParams
	if json.Unmarshal(raw, &log) != nil || log.Phase != apigen.OmpHome || log.Stream != apigen.LinkCtlSetupLogParamsStreamSystem || log.Data == "" {
		return
	}
	o, err := s.st.Reader().GetOrb(ctx, orbID)
	if err != nil || !o.Coordinator {
		return
	}
	rows, err := s.st.Reader().ListThreadsByOrb(ctx, &orbID)
	if err != nil {
		return
	}
	for _, th := range rows {
		if (th.Kind == KindAssistant || th.Kind == KindSpace) && th.ArchivedAt == nil && th.Hidden == 0 {
			s.notice(log.Data, th.ID)
		}
	}
}

// CoordinatorParams 是新建协调对话的参数。Model 为 "provider/id"（空 = omp 配置的默认模型）。
// Extra 非空时在插入线程的同一事务里执行（Space 用它写 spaces 行：agent 启动时读系统提示词必须已能读到 Space）。
type CoordinatorParams struct {
	Kind, OrbID, Title, SpaceID, Model string
	// ThinkingLevel 非空时作为对话的思考档位（每次启动随初始化帧下发）。
	ThinkingLevel string
	// Prompt、Images、Files 是全局助手新对话的第一条用户消息（M13 计划 5.2；全空 = 空对话）。Files 是文件库 id，
	// 与线程行同一事务绑定到新对话，消息末尾追加沙箱路径的附件块；首条消息与线程行一起落库为首批命令。
	Prompt string
	Images []apigen.ImageContent
	Files  []string
	// HomeDraft 非空时，随新建或认领助手对话一起认领首页草稿。
	HomeDraft *apigen.ComposerDraftClaim
	// Main 为真时新建的是全局助手的主线对话（只允许 kind = assistant；每个 Bot 至多一条，由 coord.EnsureMain 创建）。
	Main bool
	// BotID 是助手对话所属的 Bot（M44，threads.bot_id；只允许 kind = assistant）；空 = 主 Bot。
	BotID string
	// Hidden 为真时新建的是备用助手对话（只允许 kind = assistant、不带首条消息）：照常起 agent，但认领（ClaimSpare）之前
	// 不进线程列表与 index 推送。
	Hidden bool
	// Research 非空（"web" / "private"）时新建的是后台研究员对话（M26）：必须同时 Hidden、kind = assistant、非主线；
	// 每种全库至多一个，永远不会被当作备用对话认领。
	Research string
	Extra    func(q *db.Queries, threadID string) error
}

// CreateCoordinator 新建一个协调对话（kind = space | assistant），挂到协调 orb 上并唤醒它。
func (s *Service) CreateCoordinator(ctx context.Context, p CoordinatorParams) (apigen.Thread, error) {
	if p.Kind != KindSpace && p.Kind != KindAssistant {
		return apigen.Thread{}, errf("invalid", "coordinator kind must be space or assistant")
	}
	if p.OrbID == "" {
		return apigen.Thread{}, errf("invalid", "coordinator orb required")
	}
	if p.Main && p.Kind != KindAssistant {
		return apigen.Thread{}, errf("invalid", "only assistant conversations can be the main conversation")
	}
	if p.Hidden && (p.Kind != KindAssistant || p.Main) {
		return apigen.Thread{}, errf("invalid", "only plain assistant conversations can be spares")
	}
	if p.Research != "" && (p.Kind != KindAssistant || !p.Hidden || p.Main || (p.Research != "web" && p.Research != "private")) {
		return apigen.Thread{}, errf("invalid", "researcher conversations must be hidden assistant conversations")
	}
	if p.BotID != "" && p.Kind != KindAssistant {
		return apigen.Thread{}, errf("invalid", "only assistant conversations belong to a bot")
	}
	if err := checkStartupPrompt(p.Prompt, false); err != nil {
		return apigen.Thread{}, err
	}
	first := strings.TrimSpace(p.Prompt) != "" || len(p.Images) > 0 || len(p.Files) > 0
	if first && (p.Kind != KindAssistant || p.Hidden) {
		return apigen.Thread{}, errf("invalid", "only visible assistant conversations accept a first message")
	}
	if err := checkIDList("files", p.Files); err != nil {
		return apigen.Thread{}, err
	}
	if len(p.Files) > 0 && s.lib == nil {
		return apigen.Thread{}, errf("invalid", "library files are not supported")
	}
	id := ids.Thread()
	row := db.CreateThreadParams{
		Kind: p.Kind, ID: id, OrbID: &p.OrbID, TitleSource: "auto", State: StateProvisioning, SessionDir: sessionDirOf(id),
		ShortCode: shortCode(id),
	}
	if title := cleanTitle(p.Title); title != "" {
		row.Title, row.TitleSource = title, "user"
	}
	if p.SpaceID != "" {
		row.SpaceID = &p.SpaceID
	}
	if p.Model != "" {
		row.Model = &p.Model
	}
	if p.ThinkingLevel != "" {
		row.ThinkingLevel = &p.ThinkingLevel
	}
	if p.Main {
		row.Main = new(int64(1))
	}
	if p.Hidden {
		row.Hidden = new(int64(1))
	}
	if p.Research != "" {
		row.Research = &p.Research
	}
	if p.BotID != "" {
		row.BotID = &p.BotID
	}
	var mark *composerMark
	extra := func(q *db.Queries) error {
		var err error
		mark, err = s.claimHomeDraftTx(ctx, q, p.HomeDraft)
		if err != nil {
			return err
		}
		if p.Extra != nil {
			if err := p.Extra(q, id); err != nil {
				return err
			}
		}
		if !first {
			return nil
		}
		prompt := map[string]any{"type": "prompt", "message": p.Prompt}
		if len(p.Images) > 0 {
			if err := CheckWithheld(ctx, q, "", imageRefs(p.Images)); err != nil {
				return err
			}
			prompt["images"] = p.Images
		}
		frame, _ := json.Marshal(prompt)
		if len(p.Files) > 0 {
			if frame, err = s.libraryBlockTx(ctx, q, id, frame, p.Files); err != nil {
				return err
			}
		}
		// 首条消息与线程行同一事务落库（同工作线程的 Create）：加载线程时按 startup_frames 排队
		return q.SetThreadStartupFrames(ctx, db.SetThreadStartupFramesParams{StartupFrames: startupFrames(frame), ID: id})
	}
	if err := s.insertThread(ctx, row, nil, nil, extra); err != nil {
		return apigen.Thread{}, asThreadErr(err)
	}
	s.notifyHomeDraft(mark)
	t, err := s.get(ctx, id)
	if err != nil {
		return apigen.Thread{}, err
	}
	t.mu.Lock()
	s.recompute(ctx, t)
	t.mu.Unlock()
	if first && !p.Main {
		s.standIn(ctx, t, p.Prompt, len(p.Images), nil)
	}
	out, err := s.Get(ctx, id)
	if err != nil {
		return apigen.Thread{}, err
	}
	if !p.Hidden {
		s.out().IndexUpsert(out)
	}
	s.wake(id, p.OrbID)
	return out, nil
}

// ErrSpareUnavailable 表示备用助手对话不在可认领的状态（agent 没就绪、会话不静止，或已被认领）。
var ErrSpareUnavailable = errors.New("threads: spare conversation is not ready")

// Spare 是协调 orb 上的备用助手对话（见 CoordinatorParams.Hidden）。
type Spare struct {
	ID        string
	CreatedAt int64
	// Ready 为真表示 agent 已就绪、没有回合在跑，可以直接认领。
	Ready bool
}

// FindSpare 返回协调 orb 上最早的备用助手对话；没有时 ok 为假。
func (s *Service) FindSpare(ctx context.Context, orbID string) (sp Spare, ok bool, err error) {
	row, err := s.st.Q.GetSpareThread(ctx, &orbID)
	if errors.Is(err, sql.ErrNoRows) {
		return Spare{}, false, nil
	}
	if err != nil {
		return Spare{}, false, err
	}
	t, err := s.get(ctx, row.ID)
	if err != nil {
		return Spare{}, false, err
	}
	t.mu.Lock()
	ready := spareReadyLocked(t)
	t.mu.Unlock()
	return Spare{ID: row.ID, CreatedAt: row.CreatedAt, Ready: ready}, true, nil
}

// spareReadyLocked：agent 已就绪且没有回合在跑。启动收尾时控制面自己的命令（get_state、会话来源标记等）在途
// 不影响认领：认领下发的命令在同一条流上排在它们后面。调用方持有 t.mu。
func spareReadyLocked(t *thread) bool {
	return t.agentReady() && !t.starting && !t.stopping && !t.failed && t.state == StateIdle
}

// ClaimSpare 把就绪的备用对话交给用户（全局助手的新对话免冷启动）。与 CreateCoordinator 的首条消息同一套持久化：
// 在一个事务里解除 hidden、绑定文件库文件、把首批命令写进 startup_frames（模型 / 思考档位与备用对话不同时的
// set_model / set_thinking_level，再是首条消息 p.Prompt / Images / Files；全空 = 空对话），提交后经 queueStartupLocked
// 排队、推送 index.patch。认领返回成功后控制面在 agent 接收前重启，加载线程时照样重发；事务失败则什么也没下发，
// 备用对话保持隐藏、原样可用。备用对话不在可认领状态或已被认领时返回 ErrSpareUnavailable，调用方改走 CreateCoordinator。
func (s *Service) ClaimSpare(ctx context.Context, id string, p CoordinatorParams) (apigen.Thread, error) {
	if err := checkIDList("files", p.Files); err != nil {
		return apigen.Thread{}, err
	}
	if err := checkStartupPrompt(p.Prompt, false); err != nil {
		return apigen.Thread{}, err
	}
	if len(p.Files) > 0 && s.lib == nil {
		return apigen.Thread{}, errf("invalid", "library files are not supported")
	}
	t, err := s.get(ctx, id)
	if err != nil {
		return apigen.Thread{}, err
	}
	t.mu.Lock()
	ready := spareReadyLocked(t)
	cur, orbID := t.model, t.orbID
	t.mu.Unlock()
	if !ready {
		return apigen.Thread{}, ErrSpareUnavailable
	}
	var setup [][]byte
	if m := parseModel(&p.Model); m != nil && (cur == nil || *cur != p.Model) {
		f, _ := json.Marshal(map[string]string{"type": "set_model", "provider": m.Provider, "modelId": m.ID})
		setup = append(setup, f)
	}
	if p.ThinkingLevel != "" {
		f, _ := json.Marshal(map[string]string{"type": "set_thinking_level", "level": p.ThinkingLevel})
		setup = append(setup, f)
	}
	first := strings.TrimSpace(p.Prompt) != "" || len(p.Images) > 0 || len(p.Files) > 0
	var frames [][]byte
	var mark *composerMark
	err = s.st.Tx(ctx, func(q *db.Queries) error {
		n, err := q.ClaimSpareThread(ctx, db.ClaimSpareThreadParams{Now: s.now(), ID: id})
		if err != nil {
			return err
		}
		if n == 0 {
			return ErrSpareUnavailable
		}
		mark, err = s.claimHomeDraftTx(ctx, q, p.HomeDraft)
		if err != nil {
			return err
		}
		frames = append([][]byte(nil), setup...)
		if first {
			prompt := map[string]any{"type": "prompt", "message": p.Prompt, orynKeyField: ids.New("start")}
			if len(p.Images) > 0 {
				if err := CheckWithheld(ctx, q, "", imageRefs(p.Images)); err != nil {
					return err
				}
				prompt["images"] = p.Images
			}
			frame, _ := json.Marshal(prompt)
			if len(p.Files) > 0 {
				if frame, err = s.libraryBlockTx(ctx, q, id, frame, p.Files); err != nil {
					return err
				}
			}
			frames = append(frames, frame)
		}
		if len(frames) == 0 {
			return nil
		}
		return q.SetThreadStartupFrames(ctx, db.SetThreadStartupFramesParams{StartupFrames: startupFrames(frames...), ID: id})
	})
	if errors.Is(err, ErrSpareUnavailable) {
		return apigen.Thread{}, err
	}
	if err != nil {
		return apigen.Thread{}, asThreadErr(err)
	}
	s.notifyHomeDraft(mark)
	if len(p.Files) > 0 {
		s.waitForLibrary(ctx, id, orbID, attachmentSyncWait)
	}
	raw := make([]json.RawMessage, len(frames))
	for i, f := range frames {
		raw[i] = f
	}
	t.mu.Lock()
	t.hidden = false
	if err := s.queueStartupLocked(t, raw); err != nil {
		t.mu.Unlock()
		return apigen.Thread{}, err
	}
	s.recompute(ctx, t)
	s.publish(ctx, id)
	needWake := len(raw) > 0 && !t.agentReady()
	t.mu.Unlock()
	if first {
		s.standIn(ctx, t, p.Prompt, len(p.Images), nil)
	}
	if needWake {
		// 就绪检查之后 agent 退出了：首批命令已排队，照新建对话那样唤醒
		s.wake(id, orbID)
	}
	return s.Get(ctx, id)
}

// SetCoordinatorTitle 改协调对话的标题（Space 改名时同步聊天线程），并通知 agent。
func (s *Service) SetCoordinatorTitle(ctx context.Context, id, title string) error {
	_, err := s.Patch(ctx, id, apigen.ThreadPatch{Title: &title})
	return err
}

// RefreshAgent 让协调线程在静止后停掉 agent；下一条命令用新的 AgentProfile 启动。
func (s *Service) RefreshAgent(ctx context.Context, threadID string) {
	t, err := s.get(ctx, threadID)
	if err != nil {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.kind == KindWork {
		return
	}
	s.refreshLocked(t, "agent profile")
}

// RefreshAgentTo 让协调线程换成启动变体为 variant 的 agent：同 RefreshAgent，但正在换成（或已经是）这个变体时什么都
// 不做，可以反复调用。调用方须先让 AgentProfile 返回该变体。重试时改用 RefreshAgent 会把上一次重试拉起、还没就绪的
// agent 又停掉：启动比重试间隔慢时永远换不成。
func (s *Service) RefreshAgentTo(ctx context.Context, threadID, variant string) {
	t, err := s.get(ctx, threadID)
	if err != nil {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.kind == KindWork || t.becomingLocked(variant) {
		return
	}
	s.refreshLocked(t, "agent variant")
}

// becomingLocked 报告线程在途的启动会用 variant，或最近一次启动已报回 variant 且进程还在启动、流还在路上或已接上。启动还没取
// AgentProfile 时也算：它随后取到的就是调用方刚设好的变体；恰好在那之前取走旧变体的，应答到达后由下一次重试停掉。
// 调用方持有 t.mu。
func (t *thread) becomingLocked(variant string) bool {
	if t.starting {
		return !t.startVariantSet || t.startVariant == variant
	}
	if !t.variantKnown || t.variant != variant {
		return false
	}
	// ready 之后流断了没再接上：进程多半已经不在，照常停掉重来；从没接上过的是 ready 先到、流还在路上
	return t.agentStatus == apigen.AgentStatusStarting ||
		(t.agentStatus == apigen.AgentStatusReady && (t.agent != nil || !t.streamSeen))
}

// CoordinatorModelUpdate 描述全局助手主线的一次模型或思考档位同步变更。
type CoordinatorModelUpdate struct {
	SetModel bool
	// Model 为 "provider/id"；SetModel 为真且 Model 为空时，通过 oryn_select_model{role:"default"} 显式切回默认角色。
	Model       string
	SetThinking bool
	// Thinking 为非空思考档位（显式设定值，或恢复默认时由 config.yml 解析出的 defaultThinkingLevel）。
	Thinking string
	// ResetToDefaultThinking 为真表示本次是恢复默认思考档位；与切回 default role 同时发生时，
	// 先恢复全局默认档位再切 default role，保证 default role 自带的 :level 后缀（若有）生效。
	ResetToDefaultThinking bool
	// WillRestart 表示外层随后会重启该线程（如联网/MCP 策略变更）。
	WillRestart bool
}

func coordinatorModelFrames(u CoordinatorModelUpdate) [][]byte {
	var out [][]byte
	addModel := func() {
		if !u.SetModel {
			return
		}
		if u.Model != "" {
			if ref := parseModel(&u.Model); ref != nil {
				f, _ := json.Marshal(map[string]string{"type": "oryn_select_model", "provider": ref.Provider, "modelId": ref.ID})
				out = append(out, f)
			}
			return
		}
		f, _ := json.Marshal(map[string]string{"type": "oryn_select_model", "role": "default"})
		out = append(out, f)
	}
	addThinking := func() {
		if !u.SetThinking || u.Thinking == "" {
			return
		}
		f, _ := json.Marshal(map[string]string{"type": "set_thinking_level", "level": u.Thinking})
		out = append(out, f)
	}
	if u.SetModel && u.Model == "" && u.SetThinking && u.ResetToDefaultThinking {
		addThinking()
		addModel()
	} else {
		addModel()
		addThinking()
	}
	return out
}

// SyncCoordinatorModel 将协调线程（全局助手主线）的模型与思考档位同步为新设置。
// 无论是切换到具体值还是恢复默认，都显式下发 oryn_select_model / set_thinking_level，
// 避免有历史会话的主线在 open_session → switchSession 时恢复磁盘里的旧模型或旧思考档位：
//   - 会话已就绪且无需重启时：直接在线按序下发显式切换帧并紧跟 get_state 写回数据库与推送客户端；
//   - 会话离线、启动中或即将重启时：更新内存与数据库行，并在需要切回 default role（或合并到已有待切回 default role 的
//     挂起帧）时把显式切换帧持久化到 startup_frames / pendingModelSync，等下次 onReadyLocked 优先执行并刷新落库。
func (s *Service) SyncCoordinatorModel(ctx context.Context, threadID string, u CoordinatorModelUpdate) error {
	if !u.SetModel && !u.SetThinking {
		return nil
	}
	t, err := s.get(ctx, threadID)
	if err != nil {
		return err
	}
	t.mu.Lock()
	if t.kind == KindWork {
		t.mu.Unlock()
		return nil
	}
	ready := t.agentReady()
	running := ready || t.agent != nil || t.agentStatus == apigen.AgentStatusReady || t.starting
	frames := coordinatorModelFrames(u)
	if ready && !u.WillRestart {
		clearPending := len(t.pendingModelSync) > 0
		t.pendingModelSync = nil
		t.mu.Unlock()
		if clearPending {
			_ = s.st.Q.SetThreadStartupFrames(ctx, db.SetThreadStartupFramesParams{StartupFrames: nil, ID: t.id})
		}
		for _, f := range frames {
			if _, err := s.command(ctx, threadID, f, nil, originAuto, autoInfo{}); err != nil {
				return err
			}
		}
		if len(frames) > 0 {
			s.refreshState(t)
		}
		return nil
	}

	// 离线、启动中或外层即将重启：先更新内存与数据库行，并维护下次就绪时需显式应用的复位帧。
	if u.SetModel {
		if u.Model != "" {
			v := u.Model
			t.model = &v
		} else {
			t.model = nil
		}
	}
	if u.SetThinking && u.Thinking != "" {
		v := u.Thinking
		t.thinking = &v
	}
	var rawPending [][]byte
	if u.SetModel && u.Model == "" {
		// 切回 default role：open_session 无法覆盖有历史会话的旧模型，须持久化显式切换帧
		rawPending = frames
	} else if u.SetModel && u.Model != "" {
		// 改回具体模型：下次 initFrames 的 open_session{provider, modelId} + set_thinking_level 会显式覆盖历史
		rawPending = nil
	} else if len(t.pendingModelSync) > 0 && u.SetThinking && u.Thinking != "" {
		// 之前已挂起切回 default role，本次只改思考档位：合并重排，确保新思考档位按正确顺序生效
		merged := CoordinatorModelUpdate{
			SetModel:               true,
			Model:                  "",
			SetThinking:            true,
			Thinking:               u.Thinking,
			ResetToDefaultThinking: u.ResetToDefaultThinking,
		}
		rawPending = coordinatorModelFrames(merged)
	}
	updateStartup := u.SetModel || (len(t.pendingModelSync) > 0 && u.SetThinking)
	var startupBlob []byte
	if updateStartup {
		if len(rawPending) > 0 {
			raw := make([]json.RawMessage, len(rawPending))
			for i, f := range rawPending {
				raw[i] = f
			}
			t.pendingModelSync = raw
			startupBlob = startupFrames(rawPending...)
		} else {
			t.pendingModelSync = nil
		}
	}
	dbModel, dbThinking := t.model, t.thinking
	if running && !u.WillRestart {
		s.refreshLocked(t, "assistant model")
	}
	t.mu.Unlock()

	if updateStartup {
		if err := s.st.Q.SetThreadStartupFrames(ctx, db.SetThreadStartupFramesParams{StartupFrames: startupBlob, ID: t.id}); err != nil {
			return err
		}
	}
	if err := s.st.Q.SetThreadModel(ctx, db.SetThreadModelParams{
		Model: dbModel, ThinkingLevel: dbThinking, UpdatedAt: s.now(), ID: t.id,
	}); err != nil {
		return err
	}
	s.publish(ctx, t.id)
	return nil
}

// refreshLocked 让线程在静止后停掉 agent（正在跑的回合不受影响），下一条命令经唤醒路径重新 agent.start、以
// open_session 拉起原会话：协调线程借此取新的 AgentProfile，工作线程借此让需重启的 omp 配置生效（M13 6.3）。
// agent 不在运行时什么都不做并返回 false（下次启动自然用新的）。调用方持有 t.mu。
func (s *Service) refreshLocked(t *thread, reason string) bool {
	if t.stopping {
		return true // 停止已在途；下一代启动时会读取最新配置
	}
	if t.agent == nil && t.agentStatus != apigen.AgentStatusReady && !t.starting {
		return false
	}
	if !t.refresh {
		slog.Debug("threads: 线程将在静止后重启 agent", "thread", t.id, "reason", reason)
	}
	t.refresh = true
	s.stopIfQuiescentLocked(t)
	return true
}

// stopIfQuiescentLocked 在会话静止、已同步且没有排队或在途命令时停掉 agent（refreshLocked 与在途命令的最后一条
// 应答都会调用）。调用方持有 t.mu。
func (s *Service) stopIfQuiescentLocked(t *thread) {
	if t.settled && !t.unsynced && len(t.queue) == 0 && len(t.pending) == 0 && t.mainLeafCheck == nil {
		s.stopForRefreshLocked(t)
	}
}

// stopForRefreshLocked 在后台停掉线程的 agent（refreshLocked）。调用方持有 t.mu。
func (s *Service) stopForRefreshLocked(t *thread) {
	t.refresh = false
	t.stopping = true
	orbID := t.orbID
	s.go_(func(ctx context.Context) {
		ctl, ok := s.orbs.Ctl(orbID)
		var err error
		if ok {
			cctx, cancel := context.WithTimeout(ctx, 15*time.Second)
			err = ctl.Call(cctx, "agent.stop", apigen.LinkCtlAgentStopParams{ThreadID: t.id, GraceSeconds: 5}, nil)
			cancel()
			if err != nil {
				slog.Debug("threads: 刷新 agent 时 agent.stop 失败", "thread", t.id, "err", err)
			}
		}
		t.mu.Lock()
		defer t.mu.Unlock()
		if t.orbID != orbID {
			return
		}
		t.stopping = false
		if ok && err == nil {
			// exited 在监督器完成清理前发送。直到同一条 ctl 回复 stop，新的 start 才不会命中旧监督器。
			if t.staleMainBrief {
				t.staleMainBrief, t.resumeMainLeaf = false, true
			}
			t.agent = nil
			t.sessionStartPending = false
			s.setAgentStatusLocked(t, apigen.AgentStatusExited)
			s.dropPassiveLocked(t, "agent stopped")
		} else if t.staleMainBrief {
			// 不能把消息交回含旧分支的进程。保留队列，下次唤醒时先重试停止。
			if err == nil {
				err = errors.New("coordinator unavailable during branch switch")
			}
			s.markFailedLocked(ctx, t, err)
			return
		} else if t.agentReady() && !orbSuspended(s.orbState(orbID)) {
			// 停止失败且旧流仍可用：恢复发送，不能让停止期间排队的命令等一个不会来的 ready。
			if len(t.queue) > 0 {
				s.onReadyLocked(ctx, t)
				s.recompute(ctx, t)
			}
			return
		}
		s.wakeAfterRefreshLocked(t)
		s.recompute(ctx, t)
	})
}

// stopStartRetryLocked 在主人停止之后不让 orbd 继续重试启动：启动被慢磁盘拖住时它会一直试下去（orbdrt 的 startStalled）。还有消息
// 等着送的不停。线程回到空闲，再发一条消息才重新启动。调用方持有 t.mu。
func (s *Service) stopStartRetryLocked(t *thread) {
	if !t.startIdleLocked() || t.stopping || !t.unsynced {
		return
	}
	t.live.AgentReady() // 一直没就绪过的线程也算空闲，不停在准备中
	s.stopForRefreshLocked(t)
}

// startIdleLocked 报告 agent 没能起来、主人停止了，之后也没有再发消息：不再自动启动它（首批的模型、标题等命令留到下一条消息）。
// 调用方持有 t.mu。
func (t *thread) startIdleLocked() bool {
	stopped := t.agentStatus == apigen.AgentStatusExited || t.agentStatus == apigen.AgentStatusNone && t.firstReturned && t.archivedAt != nil
	return t.startStopped && stopped && !queuedMessage(t.queue) && !slices.ContainsFunc(t.msgOrder, func(sl *msgSlot) bool {
		return sl.p != nil && !t.takenBackLocked(sl.p)
	})
}

// wakeAfterRefreshLocked 接续停止后仍排队的消息；调用方持有 t.mu。
func (s *Service) wakeAfterRefreshLocked(t *thread) {
	if t.stopping || t.orbID == "" || t.startIdleLocked() {
		return
	}
	if t.starting {
		// 旧 start 的应答仍在途，立即唤醒会被挡掉。即使现在队列为空，也要等旧应答后重查。
		t.wakeAfterStart = true
		return
	}
	if (t.queueNeedsWake() || len(t.msgOrder) > 0) && !orbGoingDown(s.orbState(t.orbID)) {
		s.wake(t.id, t.orbID)
	}
}

// Archive 归档线程（等价于 PATCH {archived: true}；不算用户交互）。供定时的保留策略调用。
func (s *Service) Archive(ctx context.Context, id string) error {
	yes := true
	_, err := s.Patch(ctx, id, apigen.ThreadPatch{Archived: &yes})
	return err
}

// Deliver 以自动化身份向线程追加一条消息：不清未读、不通知 Seen、不记用户交互（记 agent 活动），需要时唤醒 orb。
// ack 在 omp 应答该命令时调用一次（nil = 已被 agent 接受）；带 Key 的消息上次就送达了的也是 nil。cancel 在消息仍在控制面排队时撤回它并返回 true
// （撤回后 ack 不会被调用）。ack 为 nil 时消息落库，控制面重启后继续投递；没能送达的，带 Tag 的按失败结算，其余放到那个线程的输入框上方。同步错误码：not_found、archived、no_orb、queue_full。
// m.Tag 非空时，返回 nil 错误的投递恰好得到一次 Observer.TurnEnded（被 cancel 撤回、orynd 重启除外；契约 C1）。
func (s *Service) Deliver(ctx context.Context, threadID string, m AutoMessage, ack func(err error)) (cancel func() bool, err error) {
	t, err := s.get(ctx, threadID)
	if err != nil {
		return nil, err
	}
	row, err := s.st.Q.GetThread(ctx, threadID)
	if err != nil {
		return nil, ErrNotFound
	}
	if row.ArchivedAt != nil {
		return nil, errf("archived", "thread is archived")
	}
	if t.kind != KindWork {
		if err := s.ensureCoordOrb(ctx, t); err != nil {
			return nil, err
		}
	} else if row.OrbID != nil {
		// 机器已经不在：不收下，发起方马上知道原因（主人自己发的照常排队，见 wake）
		if o, err := s.st.Q.GetOrb(ctx, *row.OrbID); err != nil {
			return nil, err
		} else if o.LostAt != nil {
			return nil, errf(CodeOrbLost, orbLostMessage)
		}
	}
	if !m.OwnerRefs && !m.OwnerReply {
		m.Text = secrets.InertMentions(m.Text)
	}
	t.mu.Lock()
	working := t.state == StateWorking
	t.mu.Unlock()
	msg := map[string]any{"type": "prompt", "message": m.Text, "streamingBehavior": "followUp"}
	if m.Steer && working {
		msg = map[string]any{"type": "steer", "message": m.Text}
	}
	if ack == nil && t.research == "" {
		// 不等应答的投递由这里保证送达（见 outbox.go）；要应答的由发起方自己记着、重启后重投，研究员的运行随重启作废
		msg[orynKeyField] = newSendKey()
	}
	frame, _ := json.Marshal(msg)
	var once sync.Once
	reply := func(resp json.RawMessage) {
		var e error
		env, err := omprpc.ParseEnvelope(resp)
		switch {
		case err != nil:
			e = err
		case env.Code == CodeSendReturned:
			e = errf(CodeSendReturned, env.ErrorText())
		case !env.OK():
			e = errf("agent_error", env.ErrorText())
		}
		once.Do(func() {
			if ack != nil {
				ack(e)
			}
		})
	}
	var p *pendingCmd
	dispatch := func(ctx context.Context, threadID string, frame json.RawMessage, reply func(json.RawMessage)) (err error) {
		if m.Key != "" {
			add := map[string]any{orynAttemptKey: newSendKey()}
			if m.Kept != "" {
				add[orynKeptKey] = keptCopy{Text: m.Kept, Owner: m.OwnerReply}
			}
			if frame, err = setFrameKeys(frame, add); err != nil {
				return err
			}
		}
		p, err = s.command(ctx, threadID, frame, reply, originAuto, autoInfo{tag: m.Tag, peer: m.Peer, ownerReply: m.OwnerReply})
		return err
	}
	if m.Kept != "" {
		m.Key = keptKeyPrefix + m.Key
	}
	if m.Key == "" {
		err = dispatch(ctx, threadID, frame, reply)
	} else if err = s.forgetReturned(ctx, t, m.Key); err == nil {
		// 等应答的不随发起它的请求结束
		err = s.commandKeyed(context.WithoutCancel(ctx), threadID, m.Key, frame, reply, dispatch)
	}
	if err != nil {
		return nil, err
	}
	return func() bool { return s.cancelQueued(t, p) }, nil
}

// cancelQueued 撤回仍在控制面排队（尚未写到 agent 流，含搬迁期间暂持）的命令。
func (s *Service) cancelQueued(t *thread, p *pendingCmd) bool {
	if p == nil {
		return false
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if p.sent {
		return false
	}
	if s.dropHeldLocked(t, p) {
		return true
	}
	for _, sl := range t.msgOrder {
		if sl.p == p && sl.frame != nil {
			sl.frame = nil
			return true
		}
	}
	for i, f := range t.queue {
		if _, id, ok := frameHeader(f); ok && id == p.id {
			t.queue = append(t.queue[:i], t.queue[i+1:]...)
			delete(t.pending, p.id)
			s.recompute(context.Background(), t)
			return true
		}
	}
	return false
}

// coordinatorCommands 是协调线程允许客户端下发的命令（`get_*` 另行判定）。
var coordinatorCommands = map[string]bool{
	"prompt": true, "steer": true, "follow_up": true, "abort": true, "abort_and_prompt": true, "abort_and_deliver_queue": true, "abort_and_restore_queue": true, "abort_retry": true, "resume": true,
	"queue_edit": true, "queue_remove": true, "queue_move": true, "queue_clear": true, "promote_queued_message": true,
	"set_model": true, "oryn_select_model": true, "set_thinking_level": true, "set_fast_mode": true, "set_ultrafast_mode": true, "set_slow_mode": true,
	"switch_leaf": true, "navigate_tree": true, "abort_branch_summary": true, "set_label": true, "set_entry_label": true,
	"compact": true, "cancel_pending_cold_compaction": true, "clear_context": true, "retry": true, "set_session_name": true,
}

// spaceCommands 是只有 Space 协调者另外放行的旁路提问。Core 的旁路提问自带读文件的工具，靠会话限定的工具名单收掉
// （Oryn Core #21，见 docs/plan-m56.md「协调宿主上的文件」）；全局助手与研究员没有核对过，不放行。
// btw_aside 会让模型自己把话送进主对话，也不放行。
var spaceCommands = map[string]bool{
	"btw": true, "btw_cancel": true, "btw_inject": true, "btw_steer": true,
}

// coordinatorDeniedQueries 是协调线程不放行的只读查询（会读宿主上的 git / ssh 状态）。
var coordinatorDeniedQueries = map[string]bool{
	"get_git_changes": true, "get_git_diff": true, "get_git_status": true, "get_ssh_hosts": true,
}

// coordinatorAllowed 报告 kind 这种协调线程是否接受客户端的 cmd。
func coordinatorAllowed(kind, cmdType string) bool {
	if strings.HasPrefix(cmdType, "get_") {
		return !coordinatorDeniedQueries[cmdType]
	}
	return coordinatorCommands[cmdType] || kind == KindSpace && spaceCommands[cmdType]
}

// ensureCoordOrb 让没有 orb 的协调线程（协调 orb 被删除后）挂到协调 orb 上：转录保留，模型上下文从新会话开始。
func (s *Service) ensureCoordOrb(ctx context.Context, t *thread) error {
	t.mu.Lock()
	has := t.orbID != ""
	t.mu.Unlock()
	if has {
		return nil
	}
	if s.coord == nil {
		return errf("orb_unavailable", "coordinator is not configured")
	}
	orbID, err := s.coord.EnsureOrb(ctx)
	if err != nil {
		var ce codedError
		if errors.As(err, &ce) {
			code, msg := ce.Coded()
			return errf(code, msg)
		}
		return errf("orb_unavailable", err.Error())
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.orbID != "" {
		return nil
	}
	if err := s.st.Q.SetThreadOrb(ctx, db.SetThreadOrbParams{OrbID: &orbID, UpdatedAt: s.now(), ID: t.id}); err != nil {
		return err
	}
	t.orbID = orbID
	s.recompute(ctx, t)
	s.publish(ctx, t.id)
	return nil
}

// HasPendingKept 报告还有没有由发送队列负责到底的自动消息。主线的这类投递只能由完整 agent 接手；
// 已写出但还没读到的也算，进程退出时它们可能重新排队。
func (s *Service) HasPendingKept(ctx context.Context, threadID string) bool {
	t, err := s.get(ctx, threadID)
	if err != nil {
		return true // 读不到队列时先不切换
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	return slices.ContainsFunc(t.sends, (*outSend).kept)
}

// hasQueued 报告线程是否有排队（尚未下发）的命令或消息。
func (s *Service) hasQueued(ctx context.Context, threadID string) bool {
	t, err := s.get(ctx, threadID)
	if err != nil {
		return false
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	return len(t.queue) > 0 || len(t.msgOrder) > 0
}

// hostToolCallFrame 是 omp 的 host_tool_call 帧。
type hostToolCallFrame struct {
	ID         string          `json:"id"`
	ToolCallID string          `json:"toolCallId"`
	ToolName   string          `json:"toolName"`
	Arguments  json.RawMessage `json:"arguments"`
}

// hostToolCallLocked 在后台执行一次宿主工具调用并把结果写回 agent 流。调用方持有 t.mu。
func (s *Service) hostToolCallLocked(t *thread, line []byte) {
	var f hostToolCallFrame
	if json.Unmarshal(line, &f) != nil || f.ID == "" {
		return
	}
	if _, dup := t.hostCalls[f.ID]; dup {
		// orbd 在新流上重放的同一调用：已在执行
		return
	}
	coord := s.coord
	timeout := hostToolTimeout
	if coord != nil {
		if d := coord.HostToolTimeout(f.ToolName); d > 0 {
			timeout = d
		}
	}
	ctx, cancel := context.WithTimeout(s.ctx, timeout)
	t.hostCalls[f.ID] = cancel
	call := HostToolCall{
		ThreadID: t.id, Kind: t.kind, SpaceID: t.spaceID,
		CallID: f.ID, ToolCallID: f.ToolCallID, Name: f.ToolName, Args: f.Arguments,
		OwnerTurn: !t.autoActive, TurnTag: t.turnTag, Research: t.research, Variant: t.variant,
		Update: func(partial json.RawMessage) { s.hostToolUpdate(t, f.ID, partial) },
	}
	// 串行工具排在本线程上一个串行调用之后（帧按到达顺序在 t.mu 下处理，链即到达顺序）
	var prev, done chan struct{}
	if coord != nil && coord.SerialHostTool(f.ToolName, t.main) {
		prev, done = t.serialTail, make(chan struct{})
		t.serialTail = done
	}
	s.go_(func(context.Context) {
		defer cancel()
		if done != nil {
			defer close(done)
		}
		if prev != nil {
			select {
			case <-prev:
			case <-ctx.Done():
			}
		}
		res := HostToolResult{Text: "coordinator_unavailable: coordinator is not configured", IsError: true}
		if coord != nil {
			res = coord.HostToolCall(ctx, call)
		}
		t.mu.Lock()
		defer t.mu.Unlock()
		if _, live := t.hostCalls[f.ID]; !live {
			// omp 已取消该调用（host_tool_cancel）或 agent 已退出：结果作废
			return
		}
		delete(t.hostCalls, f.ID)
		if t.agent == nil {
			return
		}
		frame, err := hostToolResultFrame(f.ID, res)
		if err != nil {
			slog.Warn("threads: 编码宿主工具结果失败", "thread", t.id, "tool", f.ToolName, "err", err)
			frame, _ = hostToolResultFrame(f.ID, HostToolResult{Text: "internal_error: " + err.Error(), IsError: true})
		}
		if !t.agent.send(frame) {
			slog.Warn("threads: 宿主工具结果未能写入 agent 流", "thread", t.id, "tool", f.ToolName)
		}
	})
}

// SetHostTools 以 tools 整体替换协调线程在跑的 agent 的宿主工具表（set_host_tools）并等到应答。在宿主工具调用里用它
// （按需加载工具组）时，须在写回该调用的结果之前返回：host_tool_result 走 Core 的旁路、立即生效，set_host_tools 排在
// 串行命令队列里，先等应答才能保证模型的下一步看得到新工具。没有在跑的 agent 时什么都不发、返回 nil。同一线程的并发
// 替换由调用方串行化。
func (s *Service) SetHostTools(ctx context.Context, threadID string, tools []apigen.OmpFrame) error {
	t, err := s.get(ctx, threadID)
	if err != nil {
		return err
	}
	t.mu.Lock()
	kind, live := t.kind, t.agentReady() && !t.stopping
	t.mu.Unlock()
	if kind == KindWork {
		return errf(CodeCoordinatorRestricted, "host tools belong to coordinator threads")
	}
	if !live {
		// 没有在跑的 agent：没有工具表可换，下次启动按 AgentProfile 取（调用方已先存库）
		return nil
	}
	frame, err := json.Marshal(apigen.OmpFrame{"type": "set_host_tools", "tools": tools})
	if err != nil {
		return err
	}
	_, _, err = s.call(ctx, t, frame)
	return err
}

// hostToolUpdate 把一次在途宿主工具调用的部分结果写给 omp：调用已结束（结果已写回或已取消）或 agent 不在线时丢弃。
func (s *Service) hostToolUpdate(t *thread, id string, partial json.RawMessage) {
	if len(partial) == 0 {
		return
	}
	frame, err := json.Marshal(map[string]any{"type": "host_tool_update", "id": id, "partialResult": partial})
	if err != nil {
		return
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if _, live := t.hostCalls[id]; !live || t.agent == nil {
		return
	}
	t.agent.send(frame)
}

// hostToolResultFrame 构造 host_tool_result 帧。
func hostToolResultFrame(id string, r HostToolResult) ([]byte, error) {
	if len(r.Raw) > 0 {
		var flag struct {
			IsError bool `json:"isError"`
		}
		if err := json.Unmarshal(r.Raw, &flag); err != nil {
			return nil, err
		}
		return json.Marshal(map[string]any{"type": "host_tool_result", "id": id, "result": r.Raw, "isError": flag.IsError})
	}
	content := []map[string]string{{"type": "text", "text": r.Text}}
	if !r.IsError {
		for _, img := range r.Images {
			content = append(content, map[string]string{"type": "image", "data": img.Data, "mimeType": img.MimeType})
		}
	}
	result := map[string]any{"content": content}
	if r.Details != nil {
		result["details"] = r.Details
	}
	return json.Marshal(map[string]any{"type": "host_tool_result", "id": id, "result": result, "isError": r.IsError})
}

// cancelHostCallLocked 处理 host_tool_cancel{targetId}。调用方持有 t.mu。
func cancelHostCallLocked(t *thread, line []byte) {
	var f struct {
		TargetID string `json:"targetId"`
	}
	if json.Unmarshal(line, &f) != nil {
		return
	}
	if cancel, ok := t.hostCalls[f.TargetID]; ok {
		delete(t.hostCalls, f.TargetID)
		cancel()
	}
}

// cancelHostCallsLocked 取消全部在途的宿主工具调用（agent 退出、线程删除）。调用方持有 t.mu。
func cancelHostCallsLocked(t *thread) {
	for id, cancel := range t.hostCalls {
		delete(t.hostCalls, id)
		cancel()
	}
}
