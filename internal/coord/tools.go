package coord

import (
	"cmp"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"slices"
	"strings"
	"time"
	"unicode"

	"github.com/Lynricsy/Oryn/internal/apigen"
	"github.com/Lynricsy/Oryn/internal/ids"
	"github.com/Lynricsy/Oryn/internal/orbs"
	"github.com/Lynricsy/Oryn/internal/redact"
	"github.com/Lynricsy/Oryn/internal/schedule"
	"github.com/Lynricsy/Oryn/internal/secrets"
	"github.com/Lynricsy/Oryn/internal/stats"
	"github.com/Lynricsy/Oryn/internal/store"
	"github.com/Lynricsy/Oryn/internal/store/db"
	"github.com/Lynricsy/Oryn/internal/threads"
	"github.com/Lynricsy/Oryn/internal/workitems"
)

// toolCtx 是一次宿主工具调用的上下文。
type toolCtx struct {
	threads.HostToolCall
	space *db.Space // Space 协调者所属的 Space；助手为 nil
}

func (c toolCtx) inSpace() bool { return c.space != nil }

// HostToolCall 实现 threads.Coordinator：执行宿主工具。结果的 Text 是紧凑 JSON；read_thread / list_threads /
// list_schedules / get_stats / list_files / read_artifact / list_artifacts / list_artifact_versions / read_artifact_comments /
// read_artifact_data / design_notes 的结果含线程标题、定时名称、文件名、artifact 内容、页面文本与页面数据等不可信文本，另加不可信包裹（C9.1）。Details 是同一对象；
// 失败时 IsError、Text 以错误码开头。
func (s *Service) HostToolCall(ctx context.Context, c threads.HostToolCall) threads.HostToolResult {
	tc := toolCtx{HostToolCall: c}
	if s.walletLeak(c.ThreadID, c.Name, c.Args) {
		return failResult(errf(CodeForbidden, walletLeakText))
	}
	// 对话密钥同理：Core 已把别名还原成原值，写进别的线程、定时、记录之前在这唯一入口拒绝（chatsecret.go）
	summary, err := s.chatSecretGate(ctx, c)
	if err != nil {
		return failResult(err)
	}
	// M26：研究员对话的工具表随运行变化，放行以控制面记下的当前管线为准（表外一律 unknown_tool）；受限的主线只放行
	// 只读工具与 tell_owner
	if c.Research != "" {
		if err := s.researcherToolGate(c); err != nil {
			return failResult(err)
		}
	}
	if err := s.restrictedToolGate(c); err != nil {
		return failResult(err)
	}
	// Space 协调者的作用域是授权判断，必须 fail-closed：SpaceID 缺失或 Space 加载失败时拒绝一切工具，
	// 不能退回全局助手的权限（sec F6）。
	if c.Kind == threads.KindSpace {
		if c.SpaceID == "" {
			return failResult(errf(CodeForbidden, "space coordinator has no space"))
		}
		sp, err := s.st.Q.GetSpace(ctx, c.SpaceID)
		if errors.Is(err, sql.ErrNoRows) {
			return failResult(errf(CodeForbidden, "space %s no longer exists", c.SpaceID))
		}
		if err != nil {
			slog.Warn("加载 Space 失败，拒绝宿主工具", "space", c.SpaceID, "tool", c.Name, "err", err)
			return failResult(errf(CodeCoordinatorUnavailable, "space could not be loaded"))
		}
		tc.space = &sp
		// Space 协调者不记意图（recordsIntents），直接执行
		return s.redactToolError(ctx, tc, s.runHostTool(ctx, tc))
	}
	// M40：有副作用的工具先写意图再执行（intents.go）。oryn 本身不在表里：它的技能原生操作经 toolOryn 以操作名
	// 回到这里，REST 写操作在 apiOp 里按 HTTP 方法记。摘要先遮掉本对话取过的卡（填卡的 computer_* 调用带着原值）。
	if class := toolIntentClass[c.Name]; class != "" {
		summary = s.walletCards.mask(c.ThreadID, summary, s.cfg.Now())
		return s.withIntent(ctx, tc, c.Name, class, summary, func(ctx context.Context) threads.HostToolResult {
			return s.runHostTool(ctx, tc)
		})
	}
	return s.runHostTool(ctx, tc)
}

// runHostTool 按工具名分派一次已过放行检查的宿主工具调用。
func (s *Service) runHostTool(ctx context.Context, tc toolCtx) threads.HostToolResult {
	c := tc.HostToolCall
	var (
		v   any
		err error
	)
	switch c.Name {
	case ToolListThreads:
		v, err = s.toolListThreads(ctx, tc)
	case ToolReadThread:
		return s.toolReadThread(ctx, tc)
	case ToolReadThreadActivity, ToolGetThreadStatus:
		// M56：只给 Space 协调者
		if !tc.inSpace() {
			return failResult(errf("unknown_tool", "no tool named %q", c.Name))
		}
		if c.Name == ToolReadThreadActivity {
			return s.toolReadThreadActivity(ctx, tc)
		}
		v, err = s.toolGetThreadStatus(ctx, tc)
	case ToolCreateThread:
		v, err = s.toolCreateThread(ctx, tc)
	case ToolSendMessage:
		v, err = s.toolSendMessage(ctx, tc)
	case ToolArchiveThread:
		v, err = s.toolArchiveThread(ctx, tc)
	case ToolSetSchedule:
		v, err = s.toolSetSchedule(ctx, tc)
	case ToolListSchedules:
		v, err = s.toolListSchedules(ctx, tc)
	case ToolListProjects:
		v, err = s.toolListProjects(ctx, tc)
	case ToolGetStats:
		v, err = s.toolGetStats(ctx, tc)
	case ToolListModels:
		// 模型目录查询只给 Space 协调者（全局助手经 oryn 工具的 getModelCatalog 查询）
		if c.Kind != threads.KindSpace {
			err = errf("unknown_tool", "no tool named %q", c.Name)
			break
		}
		v, err = s.toolListModels(ctx, tc)
	case ToolListSpaces:
		// 其他 Space 的概要（只给 Space 协调者）
		if !tc.inSpace() {
			err = errf("unknown_tool", "no tool named %q", c.Name)
			break
		}
		v, err = s.toolListSpaces(ctx, tc)
	case ToolAskOwner, ToolWithdrawQuestion, ToolNotifyOwner:
		// 提问卡与主动通知（主动通知只给 Space 协调者，questionTool 自己核对）
		v, err = s.questionTool(ctx, tc)
	case ToolShareThreadFile:
		v, err = s.toolShareThreadFile(ctx, tc)
	case ToolReadFile:
		// 读附件（只给 Space 协调者，toolReadFile 自己核对；全局助手用 omp 的 read）
		return s.toolReadFile(ctx, tc)
	case ToolSaveFile, ToolListFiles, ToolShareFile:
		// 存库与分享只属于全局助手；list_files 两者都有
		if c.Kind != threads.KindAssistant && (c.Kind != threads.KindSpace || c.Name != ToolListFiles) {
			err = errf("unknown_tool", "no tool named %q", c.Name)
			break
		}
		switch c.Name {
		case ToolSaveFile:
			v, err = s.toolSaveFile(ctx, tc)
		case ToolListFiles:
			v, err = s.toolListFiles(ctx, tc)
		default:
			v, err = s.toolShareFile(ctx, tc)
		}
	case ToolListTodos, ToolAddTodo, ToolUpdateTodo, ToolCompleteTodo:
		// 项目待办（只给绑定了项目的 Space 的协调者，spaceTodoTool 自己核对）
		return s.spaceTodoTool(ctx, tc)
	case ToolReadSpaceNotes, ToolUpdateSpaceNotes:
		// Space 笔记（只给 Space 协调者，spaceNotesTool 自己核对）
		return s.spaceNotesTool(ctx, tc)
	case ToolUpdateNotes:
		// M19 3.2：主线专属（toolUpdateNotes 自己核对是主线）
		v, err = s.toolUpdateNotes(ctx, tc)
	case ToolUpdateProactivePrefs:
		// M55：主线专属，只在主人亲发的回合里（toolUpdateProactivePrefs 自己核对）
		v, err = s.toolUpdateProactivePrefs(ctx, tc)
	case ToolOpenInApp:
		v, err = s.toolOpenInApp(ctx, tc)
	case ToolTellOwner:
		// M41：主线专属（toolTellOwner 自己核对是主线）
		return s.toolTellOwner(ctx, tc)
	case ToolSuggestAction:
		// 主线专属（toolSuggestAction 自己核对是主线）
		return s.toolSuggestAction(ctx, tc)
	case ToolPostRecap:
		// M54：每日回顾那一回合专属（toolPostRecap 自己核对回合）
		return s.toolPostRecap(ctx, tc)
	case ToolUpdateProfile, ToolSetEffort, ToolWriteSkill, ToolCreateBot, ToolArchiveBot:
		// M41：自管理工具；M44：建、归档专职 Bot（只给全局助手，botTool 自己核对）
		v, err = s.botTool(ctx, tc)
	case ToolSearchHistory:
		// 同名的两个工具：Space 协调者只搜自己的范围（searchhistory.go），全局助手的属于记忆工具
		if tc.inSpace() {
			return s.toolSpaceSearch(ctx, tc)
		}
		return s.toolMemory(ctx, tc)
	case ToolRecallMemory, ToolRecallEngineering, ToolRemember:
		// 记忆工具只属于助手记忆正在运行的全局助手
		return s.toolMemory(ctx, tc)
	case ToolCreateArtifact, ToolReadArtifact, ToolUpdateArtifact, ToolListArtifacts, ToolDeleteArtifact,
		ToolListArtifactVersions, ToolRestoreArtifactVersion, ToolReadArtifactGuide,
		ToolReadArtifactComments, ToolReplyArtifactComment, ToolResolveArtifactComment,
		ToolReadArtifactData, ToolWriteArtifactData, ToolScreenshotArtifact,
		ToolCheckArtifact, ToolDesignDirections, ToolDesignDirection, ToolDesignNotes, ToolDesignResolveNote:
		// 全局助手有全部 artifact 工具，Space 协调者只有三个读操作（toolArtifact 自己核对）；工具名就是 artifacts 的操作名
		return s.toolArtifact(ctx, tc, c.Name)
	case ToolExportArtifact, ToolImportArtifact:
		// M19：artifact 的补充工具（只给全局助手），coord 自己实现
		return s.toolArtifactExtra(ctx, tc)
	case ToolRenderUI, ToolRenderHTML:
		// M33：视图（只给全局助手）
		return s.toolView(ctx, tc)
	case ToolDraftCharacter, ToolMakeCharacter, ToolChangeCharacter, ToolCharacterJob, ToolListMadeCharacters, ToolImportCharacter:
		return s.characterTool(ctx, tc)
	case ToolGetHealthData, ToolHealthCard:
		// M57：健康数据与健康卡片（只给全局助手，toolHealth 自己核对种类与同意）
		return s.toolHealth(ctx, tc)
	case ToolOryn:
		// oryn 技能的操作（只给全局助手）
		if c.Kind != threads.KindAssistant {
			err = errf("unknown_tool", "no tool named %q", c.Name)
			break
		}
		return s.toolOryn(ctx, tc)
	case ToolLoadTools:
		// 按需加载工具组（只给全局助手，toolLoadTools 自己核对）
		return s.toolLoadTools(ctx, tc)
	case ToolItemList, ToolItemAdd, ToolItemUpdate:
		// M49：事项（只给全局助手，itemTool 自己核对）
		return s.itemTool(ctx, tc)
	case ToolAbortThread, ToolSetThreadModel:
		if tc.inSpace() && c.Name == ToolAbortThread {
			// M56 G1：Space 协调者只能中止自己派出的线程（stopthread.go）
			v, err = s.toolSpaceAbort(ctx, tc)
			break
		}
		// M19 第三层：中止与改模型（只给全局助手，经 oryn 转来）
		if c.Kind != threads.KindAssistant {
			err = errf("unknown_tool", "no tool named %q", c.Name)
			break
		}
		v, err = s.threadTool(ctx, tc)
	case ToolListThreadFiles, ToolReadThreadFile, ToolWriteThreadFile, ToolFetchThreadFile, ToolPutThreadFile, ToolGetThreadChanges:
		// M19 第三层：线程文件（全局助手经 oryn 转来）；M56：Space 协调者只有三个只读的
		return s.fileTool(ctx, tc)
	case ToolRequestMCPAuthorization:
		// M43：MCP 授权卡片（只给全局助手，经 oryn 转来；toolRequestMCPAuthorization 自己核对）
		v, err = s.toolRequestMCPAuthorization(ctx, tc)
	case ToolWalletCard:
		// 钱包（只给全局助手，toolWalletCard 自己核对）；结果只有文本，不带 Details
		return s.toolWalletCard(ctx, tc)
	case ToolAlipayWallet, ToolAlipayPay, ToolAlipayPaymentStatus:
		// 支付宝（只给全局助手，alipayTool 自己核对）
		return s.alipayTool(ctx, tc)
	case ToolSayInRoom, ToolReadRoom, ToolUpdateRoomBoard, ToolCreateRoom, ToolSetRoomMembers:
		// M46：群聊房间（只给全局助手，roomTool 自己核对）
		return s.roomTool(ctx, tc)
	default:
		if strings.HasPrefix(c.Name, computerToolPrefix) {
			// M19 第二层：助手的电脑（只给全局助手）
			return s.computerTool(ctx, tc)
		}
		err = errf("unknown_tool", "no tool named %q", c.Name)
	}
	if err != nil {
		return failResult(err)
	}
	switch c.Name {
	case ToolListSchedules, ToolGetStats, ToolListProjects, ToolListModels, ToolListFiles, ToolListSpaces:
		// 定时的名称与提示词、统计里的线程标题、仓库地址、模型名称、文件名、Space 的名称与目标：给 Space 协调者的先脱敏
		red, err := s.readRedactor(ctx, tc.reader(), contentThreads(v)...)
		if err != nil {
			return failResult(err)
		}
		if v, err = red.JSON(v); err != nil {
			return failResult(err)
		}
	}
	if c.Name == ToolListProjects && tc.inSpace() {
		return threads.HostToolResult{Text: wrapUntrusted("", v), Details: v}
	}
	switch c.Name {
	case ToolListThreads, ToolGetThreadStatus, ToolListSchedules, ToolGetStats, ToolListFiles, ToolListModels, ToolListSpaces, ToolShareThreadFile:
		// list_files 的文件名可能来自 orb 内的 agent（oryn library put）；list_models 含模型提供商与名称
		return threads.HostToolResult{Text: wrapUntrusted("", v), Details: v}
	}
	return threads.HostToolResult{Text: jsonText(v), Details: v}
}

func failResult(err error) threads.HostToolResult {
	return threads.HostToolResult{Text: errCode(err) + ": " + errMessage(err), IsError: true}
}

// decodeArgs 解析工具参数（缺省为空对象）。
func decodeArgs(raw json.RawMessage, v any) error {
	if len(raw) == 0 || string(raw) == "null" {
		return nil
	}
	if err := json.Unmarshal(raw, v); err != nil {
		return errf(CodeInvalid, "invalid arguments: %s", err.Error())
	}
	return nil
}

// resolveTarget 是 Space 协调者读写工具的目标校验：线程必须存在、是工作线程，且在 sp 的范围内（getSpaceTarget）。协调对话之间不能互相归档、读取、设定时；
// 发消息只有 send_message 的 space / replyTo 一条路（spacemsg.go），对方的回合不会自动转回来，免得互相唤醒成环。runner 线程（跑在用户自己的机器上）一律不作目标：协调者读到的
// orb 内容可能带注入的指令，不能经它转成用户机器上的操作（sec S6）→ runner_unsupported。全局助手走 resolveActTarget。
func (s *Service) resolveTarget(ctx context.Context, sp *db.Space, threadID string) (db.Thread, error) {
	if sp == nil {
		return db.Thread{}, errf(CodeForbidden, "space coordinator has no space")
	}
	t, err := s.getSpaceTarget(ctx, sp, threadID)
	if err != nil {
		return db.Thread{}, err
	}
	if t.Kind != threads.KindWork {
		return db.Thread{}, errf(CodeInvalidTarget, "%s is this conversation, not a work thread", threadID)
	}
	runner, err := s.isRunnerThread(ctx, t)
	if err != nil {
		return db.Thread{}, err
	}
	if runner {
		return db.Thread{}, errf(threads.CodeRunnerUnsupported, "%s runs on a runner; coordinator tools cannot act on runner threads", threadID)
	}
	return t, nil
}

// resolveActTarget 是写工具的目标校验（M19 D6 / D10）。Space 协调者调用时等同 resolveTarget；全局助手可以操作任何工作线程
// （含 Runner 线程），allowSpace 为真时还可以以 Space 的协调对话为目标（send_message、线程内定时）。助手对话之间
// 仍不能互相操作（防止成环）。
func (s *Service) resolveActTarget(ctx context.Context, c toolCtx, threadID string, allowSpace bool) (db.Thread, error) {
	if c.Kind != threads.KindAssistant {
		return s.resolveTarget(ctx, c.space, threadID)
	}
	t, err := s.getTarget(ctx, threadID)
	if err != nil {
		return db.Thread{}, err
	}
	switch {
	case t.Kind == threads.KindWork:
		return t, nil
	case t.Kind == threads.KindSpace && allowSpace:
		return t, nil
	case t.Kind == threads.KindSpace:
		return db.Thread{}, errf(CodeInvalidTarget, "%s is a Space conversation; manage the Space instead", threadID)
	}
	return db.Thread{}, errf(CodeInvalidTarget, "%s is an assistant conversation, not a work thread", threadID)
}

// getTarget 按 id 取线程；空 id → invalid_request，不存在 → not_found。
func (s *Service) getTarget(ctx context.Context, threadID string) (db.Thread, error) {
	if threadID == "" {
		return db.Thread{}, errf(CodeInvalid, "threadId is required")
	}
	t, err := s.st.Q.GetThread(ctx, threadID)
	if errors.Is(err, sql.ErrNoRows) {
		return db.Thread{}, errf(CodeNotFound, "thread %s not found", threadID)
	}
	return t, err
}

// isRunnerThread 报告线程是否跑在 runner 上：有 cwd（runner 删除后 orb_id 置空但 cwd 仍在），或所在 orb 是 runner 的常驻 orb。
func (s *Service) isRunnerThread(ctx context.Context, t db.Thread) (bool, error) {
	if t.Cwd != nil {
		return true, nil
	}
	if t.OrbID == nil {
		return false, nil
	}
	o, err := s.st.Q.GetOrb(ctx, *t.OrbID)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return orbs.IsRunner(o), nil
}

// projectByName 按名称取项目；不存在 → not_found。
func (s *Service) projectByName(ctx context.Context, name string) (db.Project, error) {
	p, err := s.st.Q.GetProjectByName(ctx, name)
	if errors.Is(err, sql.ErrNoRows) {
		return db.Project{}, errf(CodeNotFound, "project %q not found", name)
	}
	return p, err
}

// projectNames 返回 项目 id → 名称。
func (s *Service) projectNames(ctx context.Context) (map[string]string, error) {
	rows, err := s.st.Q.ListProjects(ctx, nil)
	if err != nil {
		return nil, err
	}
	out := make(map[string]string, len(rows))
	for _, p := range rows {
		out[p.ID] = p.Name
	}
	return out, nil
}

// ---- list_threads ----

type listThreadsArgs struct {
	Scope    string `json:"scope"`
	State    string `json:"state"`
	Project  string `json:"project"`
	Archived bool   `json:"archived"`
	Query    string `json:"query"`
	Limit    int    `json:"limit"`
	// Detail 只给 Space 协调者（M56）。
	Detail bool `json:"detail"`
}

type threadItem struct {
	ID         string                        `json:"id"`
	Title      string                        `json:"title"`
	State      string                        `json:"state"`
	Project    string                        `json:"project,omitempty"`
	SpaceID    string                        `json:"spaceId,omitempty"`
	Unread     bool                          `json:"unread"`
	ParentID   string                        `json:"parentId,omitempty"`
	Schedule   *apigen.ThreadScheduleSummary `json:"schedule,omitempty"`
	ScheduleID string                        `json:"scheduleId,omitempty"`
	UpdatedAt  int64                         `json:"updatedAt"`
	Detail     *threadDetail                 `json:"detail,omitempty"`
	// UnconfirmedReport 是发给本对话、没法确认的一份回报（reportphase.go）；证据补上后自动消失。
	UnconfirmedReport *unconfirmedReport `json:"unconfirmedReport,omitempty"`
}

func newThreadItem(t apigen.Thread, red *redact.Redactor, projects, schedules map[string]string) threadItem {
	it := threadItem{ID: t.ID, Title: readTitle(red, t.Title), State: string(t.State), Unread: t.Unread, Schedule: t.Schedule,
		ScheduleID: schedules[t.ID], UpdatedAt: t.UpdatedAt}
	if t.ProjectID != nil {
		it.Project = red.Text(projects[*t.ProjectID])
	}
	if t.SpaceID != nil {
		it.SpaceID = *t.SpaceID
	}
	if t.ParentThreadID != nil {
		it.ParentID = *t.ParentThreadID
	}
	return it
}

// scheduleIDs 返回 线程 id → 它的定时 id。
func (s *Service) scheduleIDs(ctx context.Context) (map[string]string, error) {
	sums, err := s.st.Reader().ListScheduleSummaries(ctx)
	if err != nil {
		return nil, err
	}
	ids := make(map[string]string, len(sums))
	for _, r := range sums {
		ids[r.ThreadID] = r.ID
	}
	return ids, nil
}

func (s *Service) toolListThreads(ctx context.Context, c toolCtx) (any, error) {
	var a listThreadsArgs
	if err := decodeArgs(c.Args, &a); err != nil {
		return nil, err
	}
	f := threads.ListFilter{State: a.State, Q: a.Query}
	if a.Archived {
		f.Archived = &a.Archived
	}
	listThreads := s.th.List
	switch {
	case !c.inSpace():
	case a.Scope == "all":
		listThreads = func(ctx context.Context, f threads.ListFilter) ([]apigen.Thread, error) {
			return s.listSpaceThreads(ctx, c.space, f)
		}
	default:
		f.Space = c.space.ID
	}
	if a.Project != "" {
		p, err := s.projectByName(ctx, a.Project)
		if err != nil {
			return nil, err
		}
		f.Project = p.ID
	}
	list, err := listThreads(ctx, f)
	if err != nil {
		return nil, err
	}
	names, err := s.projectNames(ctx)
	if err != nil {
		return nil, err
	}
	schedIDs, err := s.scheduleIDs(ctx)
	if err != nil {
		return nil, err
	}
	detail := a.Detail && c.inSpace()
	limit := a.Limit
	if limit <= 0 {
		limit = 30
	}
	limit = min(limit, 100)
	if detail {
		limit = min(limit, maxDetailThreads)
	}
	unconfirmed, err := s.unconfirmedReports(ctx, c.ThreadID)
	if err != nil {
		return nil, err
	}
	items := make([]threadItem, 0, min(len(list), limit))
	for _, t := range list {
		if len(items) >= limit {
			break
		}
		red, err := s.readRedactor(ctx, c.reader(), t.ID)
		if err != nil {
			return nil, err
		}
		it := newThreadItem(t, red, names, schedIDs)
		it.UnconfirmedReport = unconfirmed[t.ID]
		if detail {
			row, err := s.st.Q.GetThread(ctx, t.ID)
			if err != nil {
				return nil, err
			}
			if it.Detail, err = s.threadDetail(ctx, t, row, red, maxListReplyRunes); err != nil {
				return nil, err
			}
		}
		items = append(items, it)
	}
	return map[string]any{"threads": items}, nil
}

// ---- read_thread ----

type readThreadArgs struct {
	ThreadID  string `json:"threadId"`
	Tail      int    `json:"tail"`
	AroundSeq *int64 `json:"aroundSeq"`
	BeforeSeq *int64 `json:"beforeSeq"`
	Seq       *int64 `json:"seq"`
	Offset    int    `json:"offset"`
	Check     string `json:"check"`
}

func (s *Service) toolReadThread(ctx context.Context, c toolCtx) threads.HostToolResult {
	return s.readTool(ctx, c, ToolReadThread, defaultReadTail, visibleMessage, s.messageText)
}

// visibleMessage 说明 read_thread 的 seq 该指向什么。
const visibleMessage = "a user or assistant message"

// readTool 是分段读取线程内容的宿主工具（read_thread、read_thread_activity）的共同部分：参数、目标校验、脱敏、分页与
// 包裹。text 给出取正文的函数；what 说明 seq 该指向什么。
func (s *Service) readTool(ctx context.Context, c toolCtx, tool string, tail int, what string, text func(context.Context, db.Thread, *redact.Redactor) (visibleText, error)) threads.HostToolResult {
	var a readThreadArgs
	if err := decodeArgs(c.Args, &a); err != nil {
		return failResult(err)
	}
	if err := checkReadArgs(a.Seq, a.AroundSeq, a.BeforeSeq, a.Offset, a.Check); err != nil {
		return failResult(err)
	}
	var (
		t   db.Thread
		err error
	)
	if c.Kind == threads.KindAssistant {
		t, err = s.resolveReadTarget(ctx, a.ThreadID)
	} else {
		t, err = s.resolveTarget(ctx, c.space, a.ThreadID)
	}
	if err != nil {
		return failResult(err)
	}
	n := a.Tail
	if n <= 0 {
		n = tail
	}
	n = min(n, maxReadTail)
	red, err := s.readRedactor(ctx, c.reader(), t.ID)
	if err != nil {
		return failResult(err)
	}
	visible, err := text(ctx, t, red)
	if err != nil {
		return failResult(err)
	}
	branch, err := s.th.MessageBranch(ctx, t.ID)
	if err != nil {
		return failResult(err)
	}
	if tool == ToolReadThreadActivity {
		branch = branch.WithCustomMessages()
	}
	var page readPage
	if a.Seq != nil {
		page, err = readSegmentOn(ctx, branch, *a.Seq, a.Offset, a.Check, what, visible)
	} else {
		page, err = readMessagesOn(ctx, branch, n, a.AroundSeq, a.BeforeSeq, visible)
	}
	if err != nil {
		return failResult(err)
	}
	if tool == ToolReadThread && c.inSpace() {
		if err := s.addMedia(ctx, t, red, &page); err != nil {
			return failResult(err)
		}
	}
	title := readTitle(red, t.Title)
	return threads.HostToolResult{Text: readText(t, title, page, toolRef(tool)), Details: map[string]any{
		"thread":   map[string]any{"id": t.ID, "title": title, "state": t.State, "kind": t.Kind},
		"messages": page.Messages,
	}}
}

// resolveReadTarget 是全局助手 read_thread 的目标校验（R15 / M19）：除工作线程（含 Runner 线程）外，还可以读取主人的
// 其他助手对话与 Space 的协调对话。读不会唤醒任何线程。
func (s *Service) resolveReadTarget(ctx context.Context, threadID string) (db.Thread, error) {
	return s.getTarget(ctx, threadID)
}

// ---- create_thread ----

type createThreadArgs struct {
	Prompt        string `json:"prompt"`
	Project       string `json:"project"`
	Title         string `json:"title"`
	Model         string `json:"model"`
	ThinkingLevel string `json:"thinkingLevel"`
	OrbType       string `json:"orbType"`
	// ModelRole 仅 Space 协调者：新线程按哪个模型角色选模型（cycleOrder / modelRoles / 内置），与 Model 互斥；可与 role 组合。
	ModelRole string `json:"modelRole"`
	// Files 是要带给新线程的文件库 id（M13 4.4；M52 起 Space 协调者也可用）：逐个复制成附件，随首条提示词投递进新线程的 orb。
	Files []string `json:"files"`
	// Linked 是目标项目里要挂载的关联仓库的挂载名（M53）：nil = 项目的缺省挂载，空数组 = 不挂。
	Linked *[]string `json:"linked"`
	// Notify 为真时新线程照常给主人发通知；缺省静音（派出方会收到回报，由它决定告诉主人什么）。
	Notify bool `json:"notify"`
	// 做完换人查，仅 Space 协调者：不给 review 时按 Space 的 reviewMode（review.go）。
	Review      *bool  `json:"review"`
	ReviewBy    string `json:"reviewBy"`
	ReviewFocus string `json:"reviewFocus"`
	// M19：执行位置、Space、role 与标签。除 role 外仅全局助手可用（Space 协调者的 role 用于选择 subagent 配置，其余忽略）。
	assistantCreateArgs
}

func (s *Service) toolCreateThread(ctx context.Context, c toolCtx) (any, error) {
	var a createThreadArgs
	err := decodeArgs(c.Args, &a)
	newID := ""
	defer func() {
		summary := a.Prompt
		if mr := cleanOneLine(a.ModelRole, maxRoleEcho); mr != "" && c.inSpace() {
			// 摘要会截断，放在提示词之前
			summary = "modelRole: " + mr + " · " + summary
		}
		s.audit(ctx, c.Kind, c.ThreadID, c.OwnerTurn, string(apigen.ActionCreateThread), newID, "", summary, err)
	}()
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(a.Prompt) == "" {
		err = errf(CodeInvalid, "prompt is required")
		return nil, err
	}
	// 首条提示词前加来源头行（C9.3），与 send_message 同形；标题只作占位，由 omp 按普通线程的规则自动命名后取代
	p := threads.CreateParams{Prompt: s.sourceLine(c) + "\n" + secrets.InertMentions(a.Prompt), Title: a.Title, TitleProvisional: true, ThinkingLevel: a.ThinkingLevel, Type: a.OrbType, ParentThreadID: c.ThreadID,
		LinkedNames: a.Linked, Muted: !a.Notify}
	if a.Model != "" {
		m, ok := parseModelRef(a.Model)
		if !ok {
			err = errf(CodeInvalid, "model must be provider/id")
			return nil, err
		}
		p.Model = m
	}
	projectName := a.Project
	switch {
	case a.Project != "":
		var prj db.Project
		if prj, err = s.projectByName(ctx, a.Project); err != nil {
			return nil, err
		}
		p.ProjectID = prj.ID
	case c.inSpace() && c.space.ProjectID != nil:
		p.ProjectID = *c.space.ProjectID
		if names, nerr := s.projectNames(ctx); nerr == nil {
			projectName = names[p.ProjectID]
		}
	}
	effectiveRole := ""
	if c.inSpace() {
		p.SpaceID = c.space.ID
		if effectiveRole, err = s.applySpaceCreateRole(ctx, a, &p); err != nil {
			return nil, err
		}
	} else if err = s.applyAssistantCreate(ctx, a.assistantCreateArgs, &p, &projectName); err != nil {
		return nil, err
	}
	// M48：助手对话派出的线程记下所属 Bot；Space 协调者不是 Bot（threadBotID 会把它错算成主 Bot），不写。
	// 无项目、无 Space 的缺省是 Bot 线程（只在 Bot 界面），showInThreadList 时是普通线程
	if c.Kind == threads.KindAssistant {
		p.OriginBotID = s.threadBotID(ctx, c.ThreadID)
		p.BotOnly = !a.ShowInThreadList && p.ProjectID == "" && p.SpaceID == ""
	}
	// M49：派出的线程挂到事项上（与建线程同一事务；事项须是这个 Bot 的、没有关闭）
	var linked db.WorkItem
	if c.Kind == threads.KindAssistant && a.Item > 0 {
		var actor workitems.Actor
		if linked, actor, err = s.itemForThread(ctx, c.ThreadID, a.Item); err != nil {
			return nil, err
		}
		itemID := linked.ID
		p.InitTx = func(ctx context.Context, q *db.Queries, threadID string) error {
			_, _, err := s.items.UpdateTx(ctx, q, workitems.UpdateInput{ID: itemID,
				AddLinks: []workitems.Link{{Kind: workitems.LinkThread, Ref: threadID}}, Actor: actor})
			return itemErr(err)
		}
	}
	var review *apigen.ThreadReviewSettings
	if c.inSpace() {
		if review, err = s.createReview(c, a, p); err != nil {
			return nil, err
		}
	}
	if review != nil {
		p.InitTx = func(ctx context.Context, q *db.Queries, threadID string) error {
			return s.reviews.ReviewTx(ctx, q, threadID, *review)
		}
	}
	if !s.lim.allow(c.ThreadID+"|create_thread", s.cfg.Now(), createThreadRules) {
		err = errf(CodeRateLimited, "create_thread limit reached (10 per 10 minutes per conversation)")
		return nil, err
	}
	if p.Attachments, err = s.threadAttachments(ctx, c, a.Files); err != nil {
		return nil, err
	}
	// 「建线程 + 登记」持 repMu（契约 C3）：首条提示词带登记代号作标签，回报处理看到的必然是写好的登记
	s.repMu.Lock()
	defer s.repMu.Unlock()
	seq0 := s.curSeq()
	gen := ids.New("rep")
	p.Tag = gen
	requestedAt := s.nowMs() // 写在投递之前：重启后按它在转录里找本次投递的锚点（C1.6）
	var t apigen.Thread
	if t, err = s.th.Create(ctx, p); err != nil {
		return nil, err
	}
	newID = t.ID
	if review != nil {
		s.reviews.Created(ctx, t.ID)
	}
	if uerr := s.st.Q.UpsertThreadReport(ctx, db.UpsertThreadReportParams{ThreadID: t.ID, ReportTo: c.ThreadID, RequestedAt: requestedAt, Gen: gen}); uerr != nil {
		slog.Warn("coord: 登记回报失败", "thread", t.ID, "reportTo", c.ThreadID, "err", uerr)
	} else {
		s.setArmed(gen, seq0, "")
	}
	res := map[string]any{"threadId": t.ID, "url": s.threadURL(t.ID), "threadIds": []string{t.ID}}
	if !c.inSpace() {
		// 线程已经建好，Space 协调者的结果不能因为脱敏取不到密钥而报错，所以不回显标题与项目名
		res["title"], res["project"] = store.DisplayTitle(t.Title), projectName
	}
	if effectiveRole != "" {
		res["role"] = effectiveRole
	}
	if mr := strings.TrimSpace(a.ModelRole); mr != "" && c.inSpace() {
		res["modelRole"] = mr
	}
	if review != nil {
		res["reviewBy"] = s.checkerName(*review.Role, "", "")
	}
	if linked.ID != "" {
		s.items.Notify(linked.BotID)
		res["item"] = linked.Number
	}
	if p.BotOnly {
		res["botOnly"] = true
	}
	return res, nil
}

// ---- send_message ----

type sendMessageArgs struct {
	ThreadID string `json:"threadId"`
	// Threads 与 ThreadID 二选一：同一段正文发给多条线程（sendmany.go）。
	Threads []sendTarget `json:"threads"`
	// Space 是 Space 名字（与 threadId 二选一）：消息发给该 Space 的协调对话。全局助手的照发给线程的办法投递、收回报（M19）；
	// Space 协调者的走 spacemsg.go，也接受 id。
	Space   string `json:"space"`
	Message string `json:"message"`
	// NeedsReply 与 ReplyTo 只用于 Space 协调者之间：要不要对方答复、这条是在回答哪条请求。
	NeedsReply bool   `json:"needsReply"`
	ReplyTo    string `json:"replyTo"`
	// Steer 缺省为真：目标正在工作时插进当前回合；显式 false 才排在当前回合之后。
	Steer *bool `json:"steer"`
}

// sourceLine 是协调者发出的消息（send_message、create_thread 的首条提示词）的来源头行（C9.3）：Space 用其名称
// （经 label 清洗）；助手的名称恒为空串——标题由 agent 控制，不进头行（Web 按 id 取当前标题）。
func (s *Service) sourceLine(c toolCtx) string {
	if c.inSpace() {
		return sourceLineStart + "Space \"" + label(c.space.Name) + "\" (" + c.ThreadID + ")" + sourceLineEnd
	}
	return sourceLineStart + "assistant \"\" (" + c.ThreadID + ")" + sourceLineEnd
}

// 来源头行固定的首尾；重启后按它与协调对话的 id 在转录里找这次投递（reports.go 的 sentBy）。
const (
	sourceLineStart = "[Oryn message from "
	sourceLineEnd   = " — sent by an agent, not typed by the owner]"
)

// threadSourceLine 是 orb 内 agent 发出的消息（thread.send、thread.create 的首条提示词）的来源头行。
func threadSourceLine(callerID string) string {
	return sourceLineStart + "thread \"\" (" + callerID + ")" + sourceLineEnd
}

// label 清洗进头行的名称（C9.3）：控制字符与换行换成空格、`"` 换成 `'`、`[` `]` 换成 `(` `)`、截到 100 字符。
func label(s string) string {
	s = strings.Map(func(r rune) rune {
		switch {
		case unicode.IsControl(r) || r == '\u2028' || r == '\u2029':
			return ' '
		case r == '"':
			return '\''
		case r == '[':
			return '('
		case r == ']':
			return ')'
		}
		return r
	}, s)
	return truncRunes(s, 100)
}

func (s *Service) toolSendMessage(ctx context.Context, c toolCtx) (any, error) {
	var a sendMessageArgs
	err := decodeArgs(c.Args, &a)
	if err == nil && len(a.Threads) > 0 && strings.TrimSpace(a.Message) != "" {
		return s.sendToMany(ctx, c, a)
	}
	defer func() {
		s.audit(ctx, c.Kind, c.ThreadID, c.OwnerTurn, string(apigen.ActionSendMessage), a.ThreadID, "", a.Message, err)
	}()
	if err != nil {
		return nil, err
	}
	if strings.TrimSpace(a.Message) == "" {
		err = errf(CodeInvalid, "message is required")
		return nil, err
	}
	if c.inSpace() && (a.Space != "" || a.ReplyTo != "") {
		if a.ThreadID != "" {
			err = errf(CodeInvalid, "give threadId, or space / replyTo, not both")
			return nil, err
		}
		var res map[string]any
		if res, a.ThreadID, a.Message, err = s.sendToSpace(ctx, c, a); err != nil {
			return nil, err
		}
		return res, nil
	}
	if !c.inSpace() && a.Space != "" {
		if a.ThreadID != "" {
			err = errf(CodeInvalid, "give threadId or space, not both")
			return nil, err
		}
		var sp db.Space
		if sp, err = s.spaceByName(ctx, a.Space); err != nil {
			return nil, err
		}
		a.ThreadID = sp.ThreadID
	}
	if _, err = s.resolveActTarget(ctx, c, a.ThreadID, true); err != nil {
		return nil, err
	}
	if !s.lim.allow(c.ThreadID+"|send_message", s.cfg.Now(), sendMessageRules) {
		err = errf(CodeRateLimited, "send_message limit reached (60 per 10 minutes per conversation)")
		return nil, err
	}
	s.repMu.Lock()
	defer s.repMu.Unlock()
	var status string
	if status, err = s.sendToThread(ctx, c, a.ThreadID, a.Message, a.Steer == nil || *a.Steer, ""); err != nil {
		return nil, err
	}
	res := map[string]any{"ok": true, "threadIds": []string{a.ThreadID}}
	if status == sendStatusUnconfirmed {
		res["status"] = status
		res["note"] = "unconfirmed: accepted, but whether the thread's agent got it is not known. Do not just send it again, it could arrive twice: read the thread first, and send it again only if it is missing there."
		return res, nil
	}
	if n, werr := s.th.WaitingCount(ctx, a.ThreadID); werr == nil && n > 0 {
		res["waiting"] = n
		res["note"] = fmt.Sprintf("accepted but not handed to the agent yet: %d message(s) are waiting in this thread, usually while its environment wakes up or the agent starts. They are kept and delivered in order; do not send this message again.", n)
	}
	return res, nil
}

// sendToThread 登记回报并把 body 投给 threadID，返回 sendStatusSent、Waiting 或 Unconfirmed；目标与限流由调用方先核对。
// key 非空时按它去重（AutoMessage.Key）。
//
// 调用方持 repMu（契约 C3）：登记写在投递之前，代号同时是投递标签；投递失败时恢复本对话还在等终态的上一份。已经在投递的回报、
// 别的协调对话的登记都不受影响。
func (s *Service) sendToThread(ctx context.Context, c toolCtx, threadID, body string, steer bool, key string) (string, error) {
	seq0 := s.curSeq()
	prev, err := s.st.Q.GetWaitingThreadReport(ctx, db.GetWaitingThreadReportParams{ThreadID: threadID, ReportTo: c.ThreadID})
	hasPrev := err == nil
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return "", err
	}
	gen, err := s.arm(ctx, threadID, c.ThreadID, s.nowMs())
	if err != nil {
		return "", err
	}
	text := s.sourceLine(c) + "\n" + body
	if _, err = s.th.Deliver(ctx, threadID, threads.AutoMessage{Text: text, Steer: steer, Tag: gen, Peer: c.ThreadID, Key: key}, nil); err != nil {
		if hasPrev {
			if rerr := s.st.Q.UpsertThreadReport(context.WithoutCancel(ctx), db.UpsertThreadReportParams{ThreadID: prev.ThreadID, ReportTo: prev.ReportTo, RequestedAt: prev.RequestedAt, Gen: prev.Gen}); rerr != nil {
				slog.Warn("coord: 恢复回报登记失败", "thread", threadID, "err", rerr)
			}
		} else if _, derr := s.st.Q.DeleteThreadReportGen(context.WithoutCancel(ctx), db.DeleteThreadReportGenParams{ThreadID: threadID, Gen: gen}); derr != nil {
			slog.Warn("coord: 撤回回报登记失败", "thread", threadID, "err", derr)
		}
		return "", err
	}
	s.setArmed(gen, seq0, prev.Gen)
	// 已经告诉过它没法确认的，由它接着处理了；还在投递、还没告诉过的不动
	if derr := s.st.Q.DropToldThreadReports(context.WithoutCancel(ctx), db.DropToldThreadReportsParams{ThreadID: threadID, ReportTo: c.ThreadID}); derr != nil {
		slog.Warn("coord: 结清已通知的回报失败", "thread", threadID, "err", derr)
	}
	if s.afterSend != nil {
		s.afterSend()
	}
	switch sent, err := s.th.TaggedSend(ctx, threadID, gen); {
	case err != nil:
		slog.Warn("coord: 查询刚发出的消息走到了哪一步失败", "thread", threadID, "err", err)
		return sendStatusUnconfirmed, nil
	case sent.Unsure:
		return sendStatusUnconfirmed, nil
	case sent.Queued:
		return sendStatusWaiting, nil
	case sent.At == 0:
		return "", errf(codeNotDelivered, "the thread's agent did not take it")
	}
	return sendStatusSent, nil
}

// ---- archive_thread ----

type archiveThreadArgs struct {
	ThreadID  *string  `json:"threadId"`
	ThreadIDs []string `json:"threadIds"`
	Outcome   string   `json:"outcome"`
}

type archiveResult struct {
	ThreadID string `json:"threadId"`
	Status   string `json:"status"`
	Error    string `json:"error,omitempty"`
	Note     string `json:"note,omitempty"`
}

func (s *Service) toolArchiveThread(ctx context.Context, c toolCtx) (any, error) {
	var a archiveThreadArgs
	err := decodeArgs(c.Args, &a)
	outcome := cmp.Or(a.Outcome, "archived")
	audit := func(id string, err error) {
		s.audit(ctx, c.Kind, c.ThreadID, c.OwnerTurn, string(apigen.ActionArchiveThread), id, "", "outcome: "+outcome, err)
	}
	var id string
	if a.ThreadID != nil {
		id = *a.ThreadID
	}
	if err == nil {
		switch {
		case a.ThreadID != nil && a.ThreadIDs != nil:
			err = errf(CodeInvalid, "use either threadId or threadIds, not both")
		case id == "" && len(a.ThreadIDs) == 0:
			err = errf(CodeInvalid, "provide threadId or a non-empty threadIds array")
		case outcome != "shipped" && outcome != "archived":
			err = errf(CodeInvalid, "outcome must be shipped or archived")
		case len(a.ThreadIDs) > maxSendThreads:
			err = errf(CodeInvalid, "nothing was archived: at most %d entries in threadIds; split them into several calls", maxSendThreads)
		}
	}
	if err != nil {
		audit(id, err)
		return nil, err
	}

	// 归档不停止回合；取校验目标时的状态，给批量结果标出尚未结束的线程。
	archive := func(id string) (string, error) {
		t, err := s.resolveActTarget(ctx, c, id, false)
		if err == nil {
			if outcome == "shipped" {
				_, err = s.th.Patch(ctx, id, apigen.ThreadPatch{Shipped: new(true)})
			} else {
				err = s.th.Archive(ctx, id)
			}
		}
		audit(id, err)
		return t.State, err
	}
	if a.ThreadID != nil {
		if _, err := archive(id); err != nil {
			return nil, err
		}
		return map[string]any{"ok": true, "threadIds": []string{id}}, nil
	}

	seen := a.ThreadIDs[:0]
	results := make([]archiveResult, 0, len(a.ThreadIDs))
	anyOK := false
	for _, id := range a.ThreadIDs {
		id = strings.TrimSpace(id)
		if slices.Contains(seen, id) {
			continue
		}
		seen = append(seen, id)
		r := archiveResult{ThreadID: id, Status: outcome}
		state, err := archive(id)
		if err != nil {
			r.Status, r.Error = s.threadFailure(ctx, c, id, err)
		} else {
			anyOK = true
			switch state {
			case threads.StateWorking:
				r.Note = "归档时还在运行"
			case threads.StateAwaitingInput:
				r.Note = "归档时还在等主人回答"
			}
		}
		results = append(results, r)
	}
	body := obj{"results": results}
	if !anyOK {
		return nil, errf("not_archived", "no thread was archived\n%s", jsonText(body))
	}
	return body, nil
}

// ---- set_schedule ----

type setScheduleArgs struct {
	Action        string `json:"action"`
	ScheduleID    string `json:"scheduleId"`
	Mode          string `json:"mode"`
	ThreadID      string `json:"threadId"`
	Project       string `json:"project"`
	Name          string `json:"name"`
	Kind          string `json:"kind"`
	Cron          string `json:"cron"`
	Every         string `json:"every"`
	At            *int64 `json:"at"`
	Timezone      string `json:"timezone"`
	EndsAt        *int64 `json:"endsAt"`
	Prompt        string `json:"prompt"`
	Enabled       *bool  `json:"enabled"`
	Role          string `json:"role"`
	Model         string `json:"model"`
	ThinkingLevel string `json:"thinkingLevel"`
	OrbType       string `json:"orbType"`
	Overlap       string `json:"overlap"`
	KeepLast      *int   `json:"keepLast"`
	// HandToAssistant 仅全局助手（M19 步骤 3.3）：new_thread 的运行结果交给主线
	HandToAssistant *bool `json:"handToAssistant"`
	// SelfInitiated 仅全局助手（M55）：本对话上的提醒是助手自己决定盯的（主人没有要求）
	SelfInitiated *bool `json:"selfInitiated"`
	// ShowInThreadList 仅全局助手：无项目、无 Space 的 new_thread 定时开出的线程进主人的线程侧栏（缺省是 Bot 线程）
	ShowInThreadList *bool `json:"showInThreadList"`
	// Item 仅全局助手（M55）：定时所属事项的编号，写入后挂到该事项上
	Item int64 `json:"item"`
}

func (s *Service) toolSetSchedule(ctx context.Context, c toolCtx) (any, error) {
	var a setScheduleArgs
	err := decodeArgs(c.Args, &a)
	var (
		sc     apigen.Schedule
		target string
		// pending：全局助手的删除已挂上确认卡，审计在主人作答、真正执行后写
		pending bool
	)
	defer func() {
		if pending {
			return
		}
		action := string(apigen.ActionSetSchedule)
		if a.Action == "delete" {
			action = string(apigen.ActionDeleteSchedule)
		}
		summary := a.Action
		if sc.ID != "" {
			summary = scheduleSummary(sc)
			if a.Action != "set" {
				summary = a.Action + " · " + summary
			}
		}
		if target == "" && sc.ThreadID != nil {
			target = *sc.ThreadID
		}
		id := sc.ID
		if id == "" {
			id = a.ScheduleID
		}
		s.audit(ctx, c.Kind, c.ThreadID, c.OwnerTurn, action, target, id, summary, err)
	}()
	if err != nil {
		return nil, err
	}
	if s.sched == nil {
		err = errf(CodeCoordinatorUnavailable, "schedules are not available")
		return nil, err
	}
	if !s.lim.allow(c.ThreadID+"|set_schedule", s.cfg.Now(), setScheduleRules) {
		err = errf(CodeRateLimited, "set_schedule limit reached (10 per 10 minutes, 40 per 24 hours per conversation)")
		return nil, err
	}
	if c.inSpace() && (a.Action == "pause" || a.Action == "delete") {
		// 目标已离开范围的定时，协调者仍能停掉自己设的（审计照记名称：只给主人看）
		own, outside, oerr := s.ownScheduleOutside(ctx, c, a.ScheduleID, a.ThreadID)
		if oerr != nil {
			err = oerr
			return nil, err
		}
		if outside {
			sc = own
			var v any
			v, err = s.stopScheduleOutside(ctx, sc, a.Action)
			return v, err
		}
	}
	if c.inSpace() && a.ScheduleID != "" {
		if err = s.checkSpaceSchedule(ctx, c, a.ScheduleID); err != nil {
			return nil, err
		}
	}
	threadTarget := s.scheduleThreadTarget(ctx, c, a.ThreadID)
	switch a.Action {
	case "set":
		var self bool
		if c.Kind == threads.KindAssistant && !c.OwnerTurn {
			if self, err = s.selfReminder(ctx, c, a, threadTarget); err != nil {
				return nil, err
			}
		}
		if c.Kind == threads.KindAssistant && !c.OwnerTurn && !self {
			// M42：全局助手在非主人回合（定时、回报、触发规则带起的回合）里新建或修改定时要主人确认，
			// 免得自动消息里的内容借定时长期驻留、反复触发
			var v any
			if v, err = s.requestSetSchedule(ctx, c, a, threadTarget); err != nil {
				return nil, err
			}
			pending = true
			return v, nil
		}
		// 来源声明（M55）：主人回合照模型声明；自动回合免确认的自建提醒新建时算助手自行设定、更新时沿用现值
		// （不把主人要求的盯守降级）；Space 协调者不声明
		var selfInit *bool
		switch {
		case c.Kind != threads.KindAssistant:
		case c.OwnerTurn:
			selfInit = a.SelfInitiated
		case self && a.ScheduleID == "":
			selfInit = new(true)
		}
		sc, target, err = s.putSchedule(ctx, c, a, threadTarget, selfInit)
	case "pause", "resume", "delete":
		id := a.ScheduleID
		if id == "" {
			tid, main, terr := threadTarget()
			if terr != nil {
				err = terr
				return nil, err
			}
			if main {
				err = errf(CodeInvalid, "the main conversation can have several reminders: pass scheduleId (list_schedules shows them)")
				return nil, err
			}
			cur, gerr := s.sched.GetByThread(ctx, tid)
			if gerr != nil {
				err = gerr
				return nil, err
			}
			id = cur.ID
		}
		if sc, err = s.sched.Get(ctx, id); err != nil {
			return nil, err
		}
		if sc.ThreadID != nil && *sc.ThreadID != c.ThreadID {
			if _, err = s.resolveActTarget(ctx, c, *sc.ThreadID, true); err != nil {
				return nil, err
			}
		}
		switch a.Action {
		case "delete":
			if !c.inSpace() {
				// 全局助手删除定时要主人确认（M19 D7）；Space 协调者仍直接删除
				var v any
				if v, err = s.requestDeleteSchedule(ctx, c, sc); err != nil {
					return nil, err
				}
				pending = true
				return v, nil
			}
			if err = s.sched.Delete(ctx, id); err != nil {
				return nil, err
			}
			return map[string]any{"ok": true, "scheduleId": id}, nil
		default:
			var next apigen.Schedule
			if next, err = s.sched.SetEnabled(ctx, id, a.Action == "resume"); err != nil {
				return nil, err
			}
			sc = next
		}
	default:
		err = errf(CodeInvalid, "action must be set, pause, resume or delete")
		return nil, err
	}
	if err != nil {
		return nil, err
	}
	if c.inSpace() {
		return map[string]any{"schedule": newScheduleState(sc)}, nil
	}
	return map[string]any{"schedule": sc}, nil
}

// scheduleState 是 set_schedule 给 Space 协调者的结果：只有标识与状态。名称、提示词、闸门命令等存量内容要看就用
// list_schedules（脱敏并带不可信包裹）；写入已经生效，这里不能因为脱敏取不到密钥而报错。
type scheduleState struct {
	ID           string                       `json:"id"`
	Mode         apigen.ScheduleMode          `json:"mode"`
	ThreadID     *string                      `json:"threadId,omitempty"`
	ProjectID    *string                      `json:"projectId,omitempty"`
	Enabled      bool                         `json:"enabled"`
	PausedReason *apigen.SchedulePausedReason `json:"pausedReason,omitempty"`
	NextRunAt    *int64                       `json:"nextRunAt,omitempty"`
}

func newScheduleState(sc apigen.Schedule) scheduleState {
	return scheduleState{ID: sc.ID, Mode: sc.Mode, ThreadID: sc.ThreadID, ProjectID: sc.ProjectID, Enabled: sc.Enabled,
		PausedReason: sc.PausedReason, NextRunAt: sc.NextRunAt}
}

// scheduleThreadTarget 返回 thread 模式定时的目标解析：缺省 = 本对话；给了别的线程则按 resolveActTarget 校验（助手还可
// 指向 Runner 线程与 Space 对话）。main 表示目标是主线（只可能是本对话）。
func (s *Service) scheduleThreadTarget(ctx context.Context, c toolCtx, threadID string) func() (string, bool, error) {
	return func() (tid string, main bool, err error) {
		if threadID == "" || threadID == c.ThreadID {
			row, err := s.st.Q.GetThread(ctx, c.ThreadID)
			if err != nil {
				return "", false, err
			}
			return c.ThreadID, row.Main == 1, nil
		}
		if _, err := s.resolveActTarget(ctx, c, threadID, true); err != nil {
			return "", false, err
		}
		return threadID, false, nil
	}
}

// 主线给自己设的有期限提醒（自动回合免确认）的边界。
const (
	// selfReminderHorizon：一次性提醒的时刻、周期提醒的 endsAt 都不能晚于此刻之后这么久。
	selfReminderHorizon = 7 * 24 * time.Hour
	// selfReminderMaxRuns：周期提醒从现在到 endsAt 至多触发这么多次。
	selfReminderMaxRuns = 24
	// selfReminderMax：这条主线上 Bot 自己建、仍启用的提醒至多这么多条（含这一条）。
	selfReminderMax = 5
)

// selfReminder 报告非主人回合里的 set_schedule{action: set} 是不是 Bot 给自己主线设的有期限提醒：目标是本对话且本对话
// 是主线，kind 为 once（selfReminderHorizon 内）或带 endsAt 的 every（endsAt 在 selfReminderHorizon 内、至多
// selfReminderMaxRuns 次）；改的是已有定时时，它须是 Bot 自己在这条主线上建的；Bot 自己建、仍启用的提醒连同这一条
// 至多 selfReminderMax 条。是则免确认直接写入（M42 防的是自动来料借定时长期驻留、反复触发：这类提醒只回到同一条主线，
// 到点的回合仍是非主人回合，次数与期限都有上限）。其余情况（派新线程、指向别的线程、cron、不限期）照旧走确认卡。
// 参数本身的错误不在这里判，交给随后的校验。
func (s *Service) selfReminder(ctx context.Context, c toolCtx, a setScheduleArgs, threadTarget func() (string, bool, error)) (bool, error) {
	if a.Mode != "" && a.Mode != string(apigen.ScheduleModeThread) {
		return false, nil
	}
	tid, main, err := threadTarget()
	if err != nil || !main || tid != c.ThreadID {
		return false, err
	}
	now := s.cfg.Now()
	limit := now.Add(selfReminderHorizon).UnixMilli()
	switch a.Kind {
	case schedule.KindOnce:
		if a.At == nil || *a.At > limit {
			return false, nil
		}
	case schedule.KindEvery:
		d, perr := time.ParseDuration(a.Every)
		if perr != nil || d <= 0 || a.EndsAt == nil || *a.EndsAt > limit ||
			time.Duration(*a.EndsAt-now.UnixMilli())*time.Millisecond/d > selfReminderMaxRuns {
			return false, nil
		}
	default:
		return false, nil
	}
	list, err := s.sched.List(ctx, schedule.Filter{ThreadID: tid})
	if err != nil {
		return false, err
	}
	own, found := 0, a.ScheduleID == ""
	for _, sc := range list {
		if sc.ID == a.ScheduleID {
			if sc.CreatedBy != apigen.ScheduleCreatedByAgent {
				return false, nil
			}
			found = true
			continue
		}
		if sc.Enabled && sc.CreatedBy == apigen.ScheduleCreatedByAgent {
			own++
		}
	}
	return found && own < selfReminderMax, nil
}

// putSchedule 处理 set_schedule{action: set}。selfInitiated 是来源声明（nil = 新建为假、更新沿用现值）；只用于本对话且是
// 主线的提醒。a.Item > 0 时（仅全局助手）写入后把定时挂到这个 Bot 的未关闭事项上。
func (s *Service) putSchedule(ctx context.Context, c toolCtx, a setScheduleArgs, threadTarget func() (string, bool, error), selfInitiated *bool) (apigen.Schedule, string, error) {
	if selfInitiated != nil && *selfInitiated {
		tid, main, err := threadTarget()
		if err != nil {
			return apigen.Schedule{}, "", err
		}
		if a.Mode != "" && a.Mode != string(apigen.ScheduleModeThread) || !main || tid != c.ThreadID {
			return apigen.Schedule{}, "", errf(CodeInvalid, "selfInitiated applies only to reminders on this conversation")
		}
	}
	var (
		item  db.WorkItem
		actor workitems.Actor
	)
	linkItem := c.Kind == threads.KindAssistant && a.Item > 0
	if linkItem {
		var err error
		if item, actor, err = s.itemForThread(ctx, c.ThreadID, a.Item); err != nil {
			return apigen.Schedule{}, "", err
		}
	}
	in, target, put, err := s.prepareSchedule(ctx, c, a, threadTarget)
	if err != nil {
		return apigen.Schedule{}, "", err
	}
	in.SelfInitiated = selfInitiated
	sc, err := put(ctx, in)
	if err != nil || !linkItem {
		return sc, target, err
	}
	// 已链接过时是空操作
	if _, _, lerr := s.items.Update(ctx, workitems.UpdateInput{ID: item.ID, AddLinks: []workitems.Link{{Kind: workitems.LinkSchedule, Ref: sc.ID}}, Actor: actor}); lerr != nil {
		return sc, target, errf(errCode(itemErr(lerr)), "schedule %s was saved, but linking it to item #%d failed: %s — link it with item_update addLinks",
			sc.ID, a.Item, errMessage(itemErr(lerr)))
	}
	return sc, target, nil
}

// prepareSchedule 把 set_schedule{action: set} 的参数解析成定时输入，并返回写入方式（新建、替换或线程内定时）与目标线程。
// 只查目标是否可用，不写库。
func (s *Service) prepareSchedule(ctx context.Context, c toolCtx, a setScheduleArgs, threadTarget func() (string, bool, error)) (schedule.Input, string, func(context.Context, schedule.Input) (apigen.Schedule, error), error) {
	putByID := func(ctx context.Context, in schedule.Input) (apigen.Schedule, error) {
		return s.sched.Put(ctx, a.ScheduleID, in, "agent")
	}
	mode := a.Mode
	if mode == "" {
		mode = string(apigen.ScheduleModeThread)
	}
	in := schedule.Input{
		Name: a.Name, Kind: a.Kind, Cron: a.Cron, Every: a.Every, Timezone: a.Timezone, Prompt: a.Prompt,
		At: a.At, EndsAt: a.EndsAt, Enabled: a.Enabled, Mode: mode,
	}
	if c.inSpace() && mode == string(apigen.ScheduleModeThread) {
		in.CoordinatorSpaceID = c.space.ID // 目标线程离开本 Space 的范围时自动暂停
	}
	var owner *string
	if c.Kind == threads.KindAssistant {
		// 交给助手、进线程列表只给全局助手；thread 模式带 true 由 Validate 拒绝（invalid_schedule）
		in.HandToAssistant, in.ShowInThreadList = a.HandToAssistant, a.ShowInThreadList
		if a.ScheduleID == "" {
			// M44：新建的定时归设定它的 Bot（对话所属，模型不能指定别的 Bot）；更新沿用现值
			id := s.threadBotID(ctx, c.ThreadID)
			owner = &id
		}
	}
	switch mode {
	case string(apigen.ScheduleModeThread):
		tid, main, err := threadTarget()
		if err != nil {
			return in, "", nil, err
		}
		in.ThreadID = tid
		if a.ScheduleID != "" {
			return in, tid, putByID, nil
		}
		if main {
			// 主线上的提醒由定时服务按主线的 bot_id 归属
			// 主线可有多条提醒：不带 scheduleId 一律新建，按名字区分
			if strings.TrimSpace(a.Name) == "" {
				return in, "", nil, errf(CodeInvalidSchedule, "reminders on the main conversation need a name; to change one, pass its scheduleId")
			}
			return in, tid, putByID, nil
		}
		in.BotID = owner
		return in, tid, func(ctx context.Context, in schedule.Input) (apigen.Schedule, error) {
			return s.sched.PutForThread(ctx, tid, in, "agent")
		}, nil
	case string(apigen.ScheduleModeNewThread):
		in.BotID = owner
		in.Role, in.ThinkingLevel, in.OrbType, in.Overlap, in.KeepLast = a.Role, a.ThinkingLevel, a.OrbType, a.Overlap, a.KeepLast
		if a.Model != "" {
			m, ok := parseModelRef(a.Model)
			if !ok {
				return in, "", nil, errf(CodeInvalidSchedule, "model must be provider/id")
			}
			in.Model = m
		}
		if role := strings.TrimSpace(a.Role); role != "" && c.inSpace() {
			// 与 create_thread 的 modelRole 同一个校验；全局助手不查（目标项目的 config.yml 可以另有角色）
			if err := checkModelRole(parseModelRoles(s.globalConfigBytes()), role); err != nil {
				return in, "", nil, err
			}
		}
		switch {
		case a.Project != "":
			p, err := s.projectByName(ctx, a.Project)
			if err != nil {
				return in, "", nil, err
			}
			in.ProjectID = p.ID
		case c.inSpace() && c.space.ProjectID != nil:
			in.ProjectID = *c.space.ProjectID
		}
		if c.inSpace() {
			in.SpaceID = c.space.ID
		}
		if a.ScheduleID != "" {
			// 目标（mode / projectId）不可改：更新时不带它们
			in.ProjectID = ""
		}
		return in, "", putByID, nil
	}
	return in, "", nil, errf(CodeInvalidSchedule, "mode must be thread or new_thread")
}

// scheduleSummary 是审计里的定时摘要：`<name> · <kind> <spec> · <mode>`。
func scheduleSummary(sc apigen.Schedule) string {
	name := sc.Name
	if name == "" {
		name = "untitled"
	}
	spec := ""
	switch {
	case sc.Cron != nil:
		spec = *sc.Cron
	case sc.Every != nil:
		spec = *sc.Every
	case sc.At != nil:
		spec = time.UnixMilli(*sc.At).UTC().Format(time.RFC3339)
	}
	return name + " · " + string(sc.Kind) + " " + spec + " · " + string(sc.Mode)
}

// deleteScheduleArgs 是助手 set_schedule{action: delete} 的确认执行参数。
type deleteScheduleArgs struct {
	ScheduleID string `json:"scheduleId"`
}

// requestDeleteSchedule 给全局助手的定时删除挂确认卡（M19 D7）；动作名与审计沿用 delete_schedule。
func (s *Service) requestDeleteSchedule(ctx context.Context, c toolCtx, sc apigen.Schedule) (any, error) {
	if err := s.allowMutate(c); err != nil {
		return nil, err
	}
	name := label(sc.Name)
	card := &confirmCard{Kind: cardScheduleDelete, Recover: "none", Object: name, Reason: reasonDeletion, Facts: fact("mode", string(sc.Mode))}
	switch {
	case sc.At != nil:
		card.At = *sc.At
	case sc.Cron != nil:
		card.Repeat = *sc.Cron
	case sc.Every != nil:
		card.Repeat = *sc.Every
	}
	card.TZ = sc.Timezone
	summary := fmt.Sprintf("助手想删除定时「%s」（%s）。", name, sc.ID)
	if s.st.OwnerEnglish(ctx) {
		summary = fmt.Sprintf("The assistant wants to delete the schedule %q (%s).", name, sc.ID)
	}
	r := confirmReq{
		Action: string(apigen.ActionDeleteSchedule), Target: sc.ID, TargetLabel: name,
		Title:         fmt.Sprintf("Delete schedule %q (%s)?", name, sc.ID),
		Summary:       summary,
		AuditSchedule: sc.ID, Args: deleteScheduleArgs{ScheduleID: sc.ID}, Card: card,
	}
	if sc.ThreadID != nil {
		r.AuditThread = *sc.ThreadID
	}
	return s.requestConfirm(ctx, c, r)
}

// confirmDeleteSchedule 是 delete_schedule 的确认执行函数。
func (s *Service) confirmDeleteSchedule(ctx context.Context, _ db.AssistantConfirmation, args json.RawMessage) (string, error) {
	var a deleteScheduleArgs
	if err := json.Unmarshal(args, &a); err != nil {
		return "", err
	}
	if s.sched == nil {
		return "", errf(CodeCoordinatorUnavailable, "schedules are not available")
	}
	return "", s.sched.Delete(ctx, a.ScheduleID)
}

// scheduleModeZH 是定时运行方式的中文说法（语言包 assistant.card.value.mode）。
var scheduleModeZH = map[string]string{schedule.ModeThread: "在这个对话里运行", schedule.ModeNewThread: "每次新开线程运行"}

// setScheduleConfirmArgs 是非主人回合 set_schedule{action: set} 的确认执行参数：原参数与发起的对话。
type setScheduleConfirmArgs struct {
	ThreadID string          `json:"threadId"`
	Kind     string          `json:"kind"`
	Args     setScheduleArgs `json:"args"`
}

// requestSetSchedule 给全局助手非主人回合里的定时新建与修改挂确认卡（M42）。先按与执行时相同的规则解析并校验，
// 参数有错直接回给 Bot，不让主人去批一张注定失败的卡；同名冲突等要查库的错误在执行时回报。
func (s *Service) requestSetSchedule(ctx context.Context, c toolCtx, a setScheduleArgs, threadTarget func() (string, bool, error)) (any, error) {
	if err := s.allowMutate(c); err != nil {
		return nil, err
	}
	in, target, _, err := s.prepareSchedule(ctx, c, a, threadTarget)
	if err != nil {
		return nil, err
	}
	vin, _, err := schedule.Validate(in, s.cfg.Now())
	if err != nil {
		return nil, err
	}
	name := label(a.Name)
	verb, title, kind := "create", fmt.Sprintf("Create schedule %q?", name), cardScheduleCreate
	if a.ScheduleID != "" {
		verb, title, kind = "change", fmt.Sprintf("Change schedule %q (%s)?", name, a.ScheduleID), cardScheduleUpdate
	}
	spec := a.Cron + a.Every
	if a.At != nil {
		spec = s.ownerTime(ctx, *a.At, s.st.OwnerEnglish(ctx))
	}
	summary := fmt.Sprintf("助手想在不是你发起的回合里%s定时「%s」（%s，%s）。\n\n提示词：\n%s",
		map[string]string{"create": "新建", "change": "修改"}[verb], name, spec, scheduleModeZH[in.Mode], truncRunes(a.Prompt, 1200))
	if s.st.OwnerEnglish(ctx) {
		summary = fmt.Sprintf("The assistant wants to %s the schedule %q (%s %s, mode %s) during a turn you did not start.\n\nPrompt:\n%s",
			verb, name, a.Kind, spec, in.Mode, truncRunes(a.Prompt, 1200))
	}
	card := &confirmCard{
		Kind: kind, Object: name, Repeat: vin.Cron + vin.Every, TZ: vin.Timezone, Reason: reasonUnattended,
		Facts: append(fact("mode", vin.Mode), fact("project", a.Project)...),
	}
	card.withParams(a.Prompt)
	var deadline int64
	if vin.At != nil {
		// 一次性定时：触发时刻之后再批准只会建出一个已过时的定时，卡到点提前过期
		card.At, deadline = *vin.At, *vin.At
	}
	return s.requestConfirm(ctx, c, confirmReq{
		Action: string(apigen.ActionSetSchedule), Target: cmp.Or(a.ScheduleID, target, name), TargetLabel: name, Title: title, Summary: summary,
		AuditThread: target, AuditSchedule: a.ScheduleID,
		Args: setScheduleConfirmArgs{ThreadID: c.ThreadID, Kind: c.Kind, Args: a}, Card: card, Deadline: deadline,
	})
}

// confirmSetSchedule 是非主人回合 set_schedule{action: set} 的确认执行函数：以发起的对话为上下文照常写入。
func (s *Service) confirmSetSchedule(ctx context.Context, _ db.AssistantConfirmation, args json.RawMessage) (string, error) {
	var p setScheduleConfirmArgs
	if err := json.Unmarshal(args, &p); err != nil {
		return "", err
	}
	if s.sched == nil {
		return "", errf(CodeCoordinatorUnavailable, "schedules are not available")
	}
	c := toolCtx{HostToolCall: threads.HostToolCall{ThreadID: p.ThreadID, Kind: p.Kind, OwnerTurn: true}}
	// 主人在卡上批准的算约定
	sc, _, err := s.putSchedule(ctx, c, p.Args, s.scheduleThreadTarget(ctx, c, p.Args.ThreadID), new(false))
	if err != nil {
		return "", err
	}
	return "Schedule " + sc.ID + ": " + scheduleSummary(sc), nil
}

// ---- list_schedules / list_projects / get_stats ----

type scopeArgs struct {
	Scope string `json:"scope"`
}

func (s *Service) toolListSchedules(ctx context.Context, c toolCtx) (any, error) {
	var a scopeArgs
	if err := decodeArgs(c.Args, &a); err != nil {
		return nil, err
	}
	if s.sched == nil {
		return nil, errf(CodeCoordinatorUnavailable, "schedules are not available")
	}
	f := schedule.Filter{}
	if c.inSpace() && a.Scope != "all" {
		f.SpaceID = c.space.ID
	}
	list, err := s.sched.List(ctx, f)
	if err != nil {
		return nil, err
	}
	if c.inSpace() && a.Scope == "all" {
		in := make([]apigen.Schedule, 0, len(list))
		for _, sc := range list {
			ok, err := s.spaceCoversSchedule(ctx, c, sc)
			if err != nil {
				return nil, err
			}
			if ok {
				in = append(in, sc)
			}
		}
		list = in
	}
	if list == nil {
		list = []apigen.Schedule{}
	}
	return scheduleList{Schedules: list}, nil
}

// scheduleList 是 list_schedules 的结果；contentThreads 按它取目标线程。
type scheduleList struct {
	Schedules []apigen.Schedule `json:"schedules"`
}

type projectItem struct {
	ID              string  `json:"id"`
	Name            string  `json:"name"`
	RepoURL         *string `json:"repoUrl,omitempty"`
	DefaultProvider *string `json:"defaultProvider,omitempty"`
	DefaultOrbType  *string `json:"defaultOrbType,omitempty"`
	// Archived 只在全局助手的结果里出现（M19；Space 协调者的结果不变）。
	Archived *bool `json:"archived,omitempty"`
}

// toolListProjects 列出未归档的项目；全局助手传 archived=true 时含已归档的，每项带 archived。
func (s *Service) toolListProjects(ctx context.Context, c toolCtx) (any, error) {
	var a struct {
		Archived bool `json:"archived"`
	}
	if !c.inSpace() {
		if err := decodeArgs(c.Args, &a); err != nil {
			return nil, err
		}
	}
	no := false
	filter := &no
	if a.Archived {
		filter = nil
	}
	rows, err := s.st.Q.ListProjects(ctx, filter)
	if err != nil {
		return nil, err
	}
	items := make([]projectItem, 0, len(rows))
	for _, p := range rows {
		it := projectItem{ID: p.ID, Name: p.Name, RepoURL: p.RepoUrl, DefaultProvider: p.DefaultProvider, DefaultOrbType: p.DefaultOrbType}
		if c.inSpace() {
			it.RepoURL = withoutUserinfo(p.RepoUrl)
		} else {
			it.Archived = new(p.ArchivedAt != nil)
		}
		items = append(items, it)
	}
	return map[string]any{"projects": items}, nil
}

// withoutUserinfo 去掉仓库地址里的用户名与密码；解析不了的 URL 不返回。`git@host:path` 形式不带密码，原样返回。
func withoutUserinfo(raw *string) *string {
	if raw == nil || !strings.Contains(*raw, "://") {
		return raw
	}
	u, err := url.Parse(*raw)
	if err != nil {
		return nil
	}
	if u.User == nil {
		return raw
	}
	u.User = nil
	return new(u.String())
}

// statsArgs 是 get_stats 的参数（计划 M10 3.9）。
type statsArgs struct {
	Kind    string `json:"kind"`
	GroupBy string `json:"groupBy"`
	Series  string `json:"series"`
	From    *int64 `json:"from"`
	To      *int64 `json:"to"`
	Tz      string `json:"tz"`
	Project string `json:"project"`
	Space   string `json:"space"`
	Thread  string `json:"thread"`
	Model   string `json:"model"`
	Limit   int    `json:"limit"`
}

// get_stats 的组数：缺省 10，上限 30（超出按上限）。
const (
	statsDefaultLimit = 10
	statsMaxLimit     = 30
)

// toolGetStats 返回与对应 REST 相同的 JSON。Space 协调者：space 强制为本 Space，thread 须属于本 Space，kind=orbs 被拒（orb 不属于 Space）；
// 全局助手不受限。project / space 接受名称或 id（以及 none）。
func (s *Service) toolGetStats(ctx context.Context, c toolCtx) (any, error) {
	var a statsArgs
	if err := decodeArgs(c.Args, &a); err != nil {
		return nil, err
	}
	if a.Kind == "" {
		a.Kind = "usage"
	}
	if c.inSpace() {
		if a.Kind == "orbs" {
			return nil, errf(CodeForbidden, "orb stats are not available to a Space coordinator")
		}
		a.Space = c.space.ID
		if a.Thread != "" {
			if err := s.checkSpaceStatsThread(ctx, c, a.Thread); err != nil {
				return nil, err
			}
		}
	}
	limit := a.Limit
	switch {
	case limit <= 0:
		limit = statsDefaultLimit
	case limit > statsMaxLimit:
		limit = statsMaxLimit
	}
	loc, err := stats.LoadLocation(a.Tz)
	if err != nil {
		return nil, statsErr(err)
	}
	from, to := stats.Window(a.From, a.To, s.cfg.Now())
	project, err := s.statsProject(ctx, a.Project)
	if err != nil {
		return nil, err
	}
	space, err := s.statsSpace(ctx, a.Space)
	if err != nil {
		return nil, err
	}
	f := stats.Filter{Project: project, Space: space, Thread: optStr(a.Thread), Model: optStr(a.Model)}
	var v any
	rq := s.st.Reader()
	switch a.Kind {
	case "usage":
		if a.GroupBy == "" {
			a.GroupBy = "model"
		}
		v, err = stats.Usage(ctx, rq, stats.UsageQuery{GroupBy: a.GroupBy, Series: a.Series, From: from, To: to, Loc: loc, Filter: f, Limit: limit})
	case "tools":
		v, err = stats.Tools(ctx, rq, stats.ToolQuery{Series: a.Series, From: from, To: to, Loc: loc, Filter: f, Limit: limit})
	case "orbs":
		v, err = stats.Orbs(ctx, rq, stats.OrbQuery{GroupBy: a.GroupBy, From: from, To: to, Loc: loc, Project: project}, s.cfg.Now().UnixMilli())
	case "output":
		v, err = stats.Output(ctx, rq, stats.OutputQuery{GroupBy: a.GroupBy, From: from, To: to, Loc: loc, Project: project, Space: space})
	default:
		return nil, errf(CodeInvalid, "kind must be usage, tools, orbs or output")
	}
	if err != nil {
		return nil, statsErr(err)
	}
	return v, nil
}

// statsErr 把统计的参数错误换成工具错误码（其余原样返回）。
func statsErr(err error) error {
	var se *stats.Error
	if errors.As(err, &se) {
		return errf(se.Code, "%s", se.Message)
	}
	return err
}

func optStr(s string) *string {
	if s == "" {
		return nil
	}
	return &s
}

// statsProject 把项目名称或 id（或 none）解析成筛选值（项目 id / "none"）；空 = 不限。
func (s *Service) statsProject(ctx context.Context, ref string) (*string, error) {
	if ref == "" || ref == "none" {
		return optStr(ref), nil
	}
	if p, err := s.st.Reader().GetProject(ctx, ref); err == nil {
		return &p.ID, nil
	} else if !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	p, err := s.projectByName(ctx, ref)
	if err != nil {
		return nil, err
	}
	return &p.ID, nil
}

// statsSpace 把 Space 名称或 id（或 none）解析成筛选值（Space id / "none"）；空 = 不限。
func (s *Service) statsSpace(ctx context.Context, ref string) (*string, error) {
	if ref == "" || ref == "none" {
		return optStr(ref), nil
	}
	if sp, err := s.st.Reader().GetSpace(ctx, ref); err == nil {
		return &sp.ID, nil
	} else if !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	sp, err := s.st.Reader().GetSpaceByName(ctx, ref)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, errf(CodeNotFound, "space %q not found", ref)
	}
	if err != nil {
		return nil, err
	}
	return &sp.ID, nil
}

// parseModelRef 解析 "provider/id"。
func parseModelRef(s string) (*apigen.ModelRef, bool) {
	p, id, ok := strings.Cut(s, "/")
	if !ok || p == "" || id == "" {
		return nil, false
	}
	return &apigen.ModelRef{Provider: p, ID: id}, true
}
