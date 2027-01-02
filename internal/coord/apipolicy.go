package coord

import (
	"net/url"
	"time"

	"github.com/Lynricsy/Oryn/internal/agentcfg"
)

// apiRecovery 只列已核对的操作；不清楚能否找回的省略。Artifact 按实际请求区分。
var apiRecovery = map[string]string{
	opClearTodos: "none", "deleteProjectTodo": "none", "deleteProject": "none",
	"deleteThread": "none", "deleteSpace": "none", "deleteOrb": "none", "deleteBox": "none",
	"deleteSecret": "none", "deleteProjectSecret": "none", "deleteBoxSecret": "none",
	"deleteSshHost": "none", "deleteGitHubTrigger": "none", "deleteMemoryDocument": "none",
	"deleteArtifact": "none", "deleteArtifact_trash": "30d",
}

// opClass 是全局助手对一个 REST 操作的权限级别。
type opClass uint8

const (
	opDeny    opClass = iota // 零值：表里没有的操作一律拒绝
	opRead                   // 直接执行；结果加不可信包裹；不限速、不审计
	opWrite                  // 直接执行；计 mutate 限速；写审计 api_call
	opConfirm                // 挂确认卡；计 mutate 限速；批准后执行并写审计
)

func (c opClass) String() string {
	switch c {
	case opRead:
		return "read"
	case opWrite:
		return "write"
	case opConfirm:
		return "confirm"
	default:
		return "deny"
	}
}

// opGuard 是操作目标的额外校验。
type opGuard uint8

const (
	guardNone       opGuard = iota
	guardThread             // path 参数 id 必须是工作线程：resolveActTarget(ctx, c, id, false)
	guardOrb                // path 参数 id 不能是协调宿主、助手的电脑、box、预热池 orb：orbTarget(ctx, id)
	guardOwnBot             // path 参数 id 必须是对话所属的 Bot（M44 D4：各 Bot 的技能互不可见）
	guardPrimaryBot         // 主 Bot 的单例别名（/assistant/skills*）：只有主 Bot 的对话能读
)

// opPolicy 是一个 REST 操作对全局助手的策略。
type opPolicy struct {
	Class       opClass
	Domain      string // 技能里的域；内部接口为空串
	Guard       opGuard
	Share       bool                                             // 对外公开类：另计 share 限速
	Review      bool                                             // 对外类 write 操作（M42）：执行前先过守门人；ConfirmWhen 命中改走确认卡时不审查
	ConfirmWhen func(body map[string]any, query url.Values) bool // 非 nil 且返回真时，opWrite 改走确认卡
	ConfirmNote string                                           // ConfirmWhen 的文字说明，进操作文档
	Check       func(path map[string]string) error               // 额外的参数规则
	BodyDigest  func(body any) any                               // 非 nil 时，请求体进确认卡正文与审计摘要前先经它改写（如文件内容换成字节数）
	OwnerOnly   []string                                         // 请求体里只有主人自己能选的字段：协调者给了就拒绝
	NeedQuery   string                                           // 接口里可省、助手必须写明的 query 参数，写进确认卡
	PinBot      bool                                             // 请求体的 botId 固定为对话所属 Bot（M44）：给了别的 Bot 拒绝，POST 没给时补上
	Note        string                                           // 追加到确认卡正文与操作文档
	Deny        string                                           // opDeny 的原因（英文一句，含替代做法）；空串 = 内部接口，不进文档
	Timeout     time.Duration                                    // 0 = apiCallTimeout
}

// 拒绝原因（文案固定，进技能文档与工具错误）。
const (
	denyHuman      = "needs the owner in person; ask the owner to do it in Oryn"
	denyCredential = "its result is a credential that must not pass through a model; ask the owner to do it in Settings"
	denyClient     = "belongs to one browser or app session"
	denySSHFiles   = "work on SSH hosts through a thread: threads have the SSH tools and their approvals"
	denyExternal   = "for external integrations holding an access token; use create_thread and the thread tools instead"
)

func denyNative(tool string) string { return "use " + tool + " instead" }
func denyBinary(alt string) string  { return "binary or streamed content; " + alt }

// apiDomains 是技能的域（顺序即索引表顺序）及其说明。
var apiDomains = []struct{ Name, Desc string }{
	{"threads", "Rename, label, pin, snooze, move, archive, fork, wake and delete threads; restore a saved workspace; stop a turn; switch model; attachments"},
	{"thread-files", "Files and git state in a thread's orb or runner directory"},
	{"projects", "Projects and their settings, repository mirror, hosted repositories and webhooks, snapshots, agent configuration files, project secrets, project todos"},
	{"spaces", "Spaces and their progress"},
	{"assistant", "Your own settings, identity, computer, main-conversation notes and library files; the owner's bots (read-only)"},
	{"rooms", "Group rooms where the owner talks with several bots (owner only; in a room use say_in_room and read_room)"},
	{"orbs", "Orbs (pause, resume, delete, swap, metrics, setup runs, services), providers and runners, workspace backup usage"},
	{"desktop", "Browser profiles and the desktop of an orb"},
	{"boxes", "Boxes and their apps, releases, schedules and secrets"},
	{"shares", "Public share links, published files and public Portal previews"},
	{"artifacts", "Artifact versions, comments, page data, export and import, trash, publication and settings"},
	{"schedules", "Inspect schedules and their runs, preview and trigger them"},
	{"github", "GitHub integration status, identities, trigger rules, tasks and PR links"},
	{"ssh", "SSH hosts and keys"},
	{"memory", "Engineering memory: settings, documents, search, mental models"},
	{"owner-memory", "Your memory about the owner: topics, facts, sources, exclusions"},
	{"notifications", "Notifications, notification channels and push subscriptions"},
	{"settings", "Global language, identities and avatars, git identity, composer and selection actions, global agent configuration, secrets vault, devices, access tokens, control-plane operating limits (read-only)"},
	{"insights", "Search, usage and cost statistics, budget, the automation log, system status"},
}

// apiPolicy 给规格里的每个 REST 操作定级（TestAPIPolicyComplete 强制覆盖全部操作）。
//
// 定级原则：GET → read；会销毁无法自动重建的数据、让未登录者能访问、涉及凭据或安全配置、改变助手自身约束的 → confirm；
// 其余写操作 → write；需要主人本人到场、是「主人把关」的闸门、结果是一次性凭据、二进制 / 流式、或有语义更完整的原生操作的 → deny。
// write 里作用到 Oryn 之外（公开分享、向外部渠道发消息、处理外部事件）的另标 Review，执行前过守门人（M42）；
// 撤回分享、下架、换访问码只会收窄谁能看到，不标。
// 守门人自己的设置与审查记录（/api/v1/assistant/gate*）只有主人能看能改 → deny。
var apiPolicy = buildAPIPolicy()

func buildAPIPolicy() map[string]opPolicy {
	m := map[string]opPolicy{}
	set := func(domain string, class opClass, p opPolicy, ops ...string) {
		for _, op := range ops {
			if _, dup := m[op]; dup {
				panic("coord: 策略重复: " + op)
			}
			p.Class, p.Domain = class, domain
			m[op] = p
		}
	}
	none := opPolicy{}
	thread := opPolicy{Guard: guardThread}
	orb := opPolicy{Guard: guardOrb}
	share := opPolicy{Share: true}
	review := opPolicy{Review: true}
	deny := func(reason string) opPolicy { return opPolicy{Deny: reason} }

	// threads
	set("threads", opRead, none, "listThreads", "getThread", "getThreadSessionFiles", "listThreadEntries", "findInThread", "getThreadOutline", "listMainMessages", "listThreadAttachments", "listSubagentSteers", "getAttachmentLimits", "listThreadDrafts", "listSlashCommands", "listMentionableThreads",
		"listNewThreadMentionableThreads")
	// M51 resolveThreadRefs：POST 只因请求体是一批地址，不改任何数据（同 previewSchedule），按 read
	set("threads", opRead, none, "resolveThreadRefs")
	// M39 restoreThreadWorkspace：从闲置回收的备份恢复到新 orb，不丢数据（备份保留到恢复成功），与 wakeThread 同级
	set("threads", opWrite, thread, "updateThread", "wakeThread", "removeThreadWorktree", "restoreThreadWorkspace",
		"mountThreadLinkedRepo")
	set("threads", opWrite, opPolicy{Guard: guardThread, Timeout: 5 * time.Minute}, "forkThread")
	set("threads", opRead, none, "listThreadChecks", "getThreadReview")
	set("threads", opDeny, deny(denyHuman), "putThreadReview", "actOnThreadReview")
	set("threads", opConfirm, thread, "deleteThread")
	set("threads", opConfirm, none, "deleteAttachment")
	set("threads", opDeny, deny(denyNative("create_thread")), "createThread")
	// 对话附件可包含未清洗的原始条目，密钥命中只能由主人确认。
	set("threads", opDeny, deny(denyClient), "exportThread")
	// orb 里改过的配置原文可能含用户手写、Oryn 认不出的密钥：只给主人看，助手与协调者读不到，也不能替主人关提示或删除
	set("threads", opDeny, deny(denyHuman), "listThreadConfigCopies", "getThreadConfigCopy", "downloadThreadConfigCopy", "markThreadConfigCopiesSeen",
		"deleteThreadConfigCopy", "previewThreadConfigCopyApply", "applyThreadConfigCopy", "undoThreadConfigCopyApply",
		"previewUndoThreadConfigCopyApply", "undoThreadConfigCopyApplyPartly")
	// 会话附属文件的原文与旁问记录同样可能含密钥
	set("threads", opDeny, deny(denyHuman), "readThreadSessionFile", "listThreadKeptBtw")
	// 摘要和完整结论都直接取自线程原文。
	set("threads", opDeny, deny(denyHuman), "listThreadResults", "getThreadResult")
	set("threads", opDeny, deny(denyHuman), "listHeldAnswers", "holdAnswer", "undoHeldAnswer", "stopThreadRecovery")
	set("threads", opDeny, deny(denyHuman), "listLoginRecoveries", "decideLoginRecoveries", "selectRecoveryRole", "retryThreadRecovery")
	set("settings", opDeny, deny(denyHuman), "getQuotaRecoverySettings", "putQuotaRecoverySettings")
	// 没推送代码的留存含差异原文；放回与删除只由主人决定
	set("threads", opDeny, deny(denyHuman), "getThreadKeptCode", "deleteThreadKeptCode", "restoreThreadKeptCode")
	// M38 对外线程 API：只接受访问令牌主体，助手用 create_thread 与线程工具
	set("threads", opDeny, deny(denyExternal), "externalCreateThread", "externalGetThread", "listExternalThreadMessages", "postExternalThreadMessage")
	set("threads", opDeny, deny(denyBinary("pass library file ids in create_thread's files, or use put_thread_file")), "uploadAttachment")
	set("threads", opDeny, deny(denyBinary("use read_thread_file on the copy in the thread's orb")), "getAttachmentContent")
	set("threads", opDeny, deny("draft edits are the owner's own edits; write a new writing block instead"), "putThreadDraft", "deleteThreadDraft")
	// 输入框草稿：主人还没发出的输入，助手不读也不写
	set("threads", opDeny, deny("the composer draft is the owner's unsent input"), "getComposerDraft", "putComposerDraft", "deleteComposerConflict", "dismissWithheldRecall", "closeSubagentSteer",
		"getHomeComposerDraft", "putHomeComposerDraft", "deleteHomeComposerConflict")
	set("threads", opDeny, deny("only the owner decides which images may be sent to an agent"), "withholdComposerAttachments", "releaseComposerAttachments", "recordComposerDerivation", "getComposerImageHistory",
		"withholdHomeComposerAttachments", "releaseHomeComposerAttachments", "recordHomeComposerDerivation", "getHomeComposerImageHistory")
	// 视图帧（M33）：只有浏览器里的 HTML 视图用，令牌就是帧的访问凭证
	set("threads", opDeny, deny(denyClient), "openViewFrame", "getThreadSpotlight")
	// 主线回合标题：Bot 可以读（同 listMainMessages）；补生成只在主人打开主线时由客户端触发（花的是模型额度），Bot 不能调
	set("threads", opRead, none, "listMainTurnTitles")
	set("threads", opDeny, deny(denyClient), "backfillMainTurnTitles")
	// M52 分享进来的落点：只给 App 的选择页、Android 直达目标与 iOS 分享扩展用
	set("threads", opDeny, deny(denyClient), "listIntakeTargets")
	// M52 主人身份的投递：给 iOS 分享扩展这类不连 WS 的客户端；助手向线程发话用 send_message
	set("threads", opDeny, deny(denyNative("send_message")), "postThreadMessage")

	// thread-files
	set("thread-files", opRead, none, "getOrbFsRoots", "statOrbFs", "listOrbGitCommits")
	set("thread-files", opWrite, orb, "mkdirOrbFs", "renameOrbFs", "stageOrbGit", "unstageOrbGit")
	set("thread-files", opConfirm, orb, "deleteOrbFs")
	set("thread-files", opDeny, deny(denyNative("list_thread_files")), "listOrbFs")
	// 搜索结果包含原文；和直接读文件一样，助手须经线程工具，不能按任意 orb id 读取。
	set("thread-files", opDeny, deny(denyNative("read_thread_file")), "readOrbFile", "searchOrbFiles")
	set("thread-files", opDeny, deny("SQLite previews are for the owner's file browser; ask the thread to inspect the database"),
		"listOrbSQLiteTables", "getOrbSQLiteSchema", "getOrbSQLiteRows")
	set("thread-files", opDeny, deny(denyNative("write_thread_file or put_thread_file")), "writeOrbFile")
	set("thread-files", opDeny, deny(denyNative("get_thread_changes")), "getOrbGitStatus", "getOrbGitDiff", "getOrbGitSnapshotDiff")
	set("thread-files", opDeny, deny(denyHuman), "listOrbGitTurns", "getOrbTurnShip", "getOrbTurnShipped", "previewOrbTurnUndo", "getOrbTurnUndoDiff", "undoOrbTurns", "restoreOrbTurnUndo")

	// projects
	set("projects", opRead, none, "listProjects", "getProject", "getProjectRepo", "listProjectRepoRefs", "listProjectRepoCommits",
		"getProjectRepoCommit", "getProjectRepoCommitAvatars", "getProjectRepoCommitDiff", "getProjectRepoTree", "listProjectRepoPaths", "getProjectRepoActivity", "getProjectRepoAnalysis", "getProjectRepoDelivery", "getProjectRepoCounts", "listProjectRepoBranches", "getProjectRepoCleanup", "getProjectRepoCleanupLog", "listProjectRepoTags", "getProjectRepoReleaseNotes", "compareProjectRepo", "getProjectRepoBlob", "listProjectSnapshots",
		"listProjectAgentConfigFiles", "getProjectAgentConfigFile", "listProjectSecrets", "listProjectTodos",
		"listProjectLinks", "searchProjectFiles")
	set("projects", opWrite, none, "createProject", "syncProjectRepo", "createProjectHostedRepo", "deleteProjectSnapshots",
		"putProjectAgentConfigFile", "deleteProjectAgentConfigFile", "createProjectTodo", "updateProjectTodo", "reorderProjectTodos",
		"putProjectLink")
	set("projects", opWrite, opPolicy{BodyDigest: digestAgentConfigBatch}, "applyProjectAgentConfigBatch")
	set("projects", opWrite, opPolicy{
		OwnerOnly: []string{"confirmRepoId"},
		// M38：untrustedCredentials 放宽不可信线程（访问令牌、webhook）的凭据边界，同门禁一样要主人在场；
		// agentAutoResume（issue #9）决定有副作用的工具会不会在崩溃后被自动重来，同全局开关一样要确认
		ConfirmWhen: func(body map[string]any, _ url.Values) bool {
			_, gates := body["githubGates"]
			_, untrusted := body["untrustedCredentials"]
			_, autoResume := body["agentAutoResume"]
			return gates || untrusted || autoResume
		},
		ConfirmNote: "changing githubGates, untrustedCredentials or agentAutoResume needs confirmation",
	}, "updateProject")
	set("projects", opConfirm, opPolicy{Note: "If the project has an Oryn-hosted repository, that repository is the only copy and is deleted permanently."}, "deleteProject")
	set("projects", opConfirm, none, "putProjectWebhook", "deleteProjectWebhook", "putProjectSecret", "deleteProjectSecret",
		"deleteProjectTodo", "clearDoneProjectTodos", "deleteProjectLink")
	set("projects", opRead, none, "getProjectKeptCode")
	set("projects", opDeny, deny(denyHuman), "deleteProjectKeptCode", "startProjectRepoCleanup", "restoreProjectRepoBranch")
	set("projects", opDeny, deny(denyBinary("write a whole entry with applyProjectAgentConfigBatch")), "importProjectAgentConfig")
	// Space 协调者对待办的改动记录只给主人看；助手对待办的权限不随 M56 变化
	set("projects", opDeny, deny("the owner reviews the Space coordinator's changes in the web UI"), "listProjectTodoSpaceEdits")

	// spaces
	set("spaces", opRead, none, "listSpaces", "getSpace", "getSpaceProgress", "getSpaceNotes")
	// 主人的笔记以指令身份进协调者的系统提示词；清空协调者的笔记会抹掉它的记录
	set("spaces", opDeny, deny("only the owner edits their Space notes and clears the coordinator's, on the Space page"),
		"putSpaceOwnerNotes", "clearSpaceAgentNotes")
	set("spaces", opWrite, none, "createSpace", "updateSpace")
	set("spaces", opConfirm, none, "deleteSpace")
	set("spaces", opRead, none, "listOwnerQuestions")
	set("spaces", opDeny, deny(denyHuman), "answerOwnerQuestion", "dismissOwnerQuestion")

	// assistant
	set("assistant", opRead, none, "listAssistantMcpServers", "getAssistantMain", "getAssistantNotes", "getAssistantComputer",
		"listAssistantFiles", "getAssistantSettings", "getAssistantIdentity", "getResearchSettings", "listResearchTopics",
		"getResearchTopic", "listResearchRuns", "getProactiveSettings", "listProactivePrefsVersions")
	set("assistant", opWrite, none, "pauseAssistantComputer", "createResearchTopic",
		"updateResearchTopic", "deleteResearchTopic", "runResearchTopic")
	set("assistant", opConfirm, none, "resetAssistantComputer", "deleteAssistantFile", "putAssistantSettings", "patchAssistantSettings",
		"putResearchSettings", "patchResearchSettings")
	set("assistant", opDeny, deny("only the owner starts assistant conversations"), "createAssistantConversation")
	set("assistant", opDeny, deny(denyNative(ToolUpdateProfile)), "putAssistantIdentity")
	set("assistant", opRead, opPolicy{Guard: guardPrimaryBot}, "listBotSkills", "getBotSkill")
	set("assistant", opDeny, deny(denyNative(ToolWriteSkill+" with delete")), "deleteBotSkill")
	set("assistant", opDeny, deny(denyNative("update_main_notes")), "putAssistantNotes")
	set("assistant", opDeny, deny(denyNative("update_proactive_prefs")), "putProactiveSettings", "patchProactiveSettings")
	set("assistant", opDeny, deny(denyNative("computer_status")), "wakeAssistantComputer")
	set("assistant", opDeny, deny(denyNative("save_file")), "uploadAssistantFile")
	set("assistant", opDeny, deny(denyNative("share_file")), "patchAssistantFile")
	set("assistant", opDeny, deny(denyBinary("read the file at its ~/library path (list_files shows it)")), "getAssistantFileContent")
	set("assistant", opDeny, deny("only the owner inspects MCP servers"), "listAssistantMcpServerTools")
	// 按 Bot 的 MCP 访问：哪些 Bot 能用哪个服务器或工具由主人定，Bot 改了就能给自己放行
	set("assistant", opDeny, deny("only the owner decides which Bots may use an MCP server, in Settings → MCP servers"),
		"getMcpServerAccess", "putMcpServerAccess")
	// M42：守门人的设置与审查记录只有主人能看、能改（Bot 改了就能给自己放行）
	set("assistant", opDeny, deny("only the owner reads the action gate settings"), "getAssistantGate")
	set("assistant", opDeny, deny("only the owner changes the action gate settings"), "putAssistantGate", "patchAssistantGate")
	set("assistant", opDeny, deny("only the owner reviews the action gate's tool table"), "listAssistantGateTools")
	set("assistant", opDeny, deny("only the owner reads the action gate's review log"), "listAssistantGateReviews")
	set("assistant", opDeny, deny("only the owner reads the action gate's statistics"), "getAssistantGateStats")
	// M48：跨 Bot 的「等你的 / 接下来」是主人视角的汇总（收件箱、Bot 主线右栏）；Bot 看自己的卡片与定时走它自己的对话与工具
	set("assistant", opDeny, deny("only the owner reads what bots are waiting on them for, in the Inbox"), "getAssistantAttention")
	// M49：事项 REST 只给主人；Bot 读写自己的事项走 item_list / item_add / item_update（自动回合里的敏感写入出确认卡）
	set("assistant", opDeny, deny(denyNative(ToolItemList)), "listWorkItems", "getWorkItem", "listWorkItemEvents")
	set("assistant", opDeny, deny(denyNative(ToolItemAdd)), "createWorkItem")
	set("assistant", opDeny, deny(denyNative(ToolItemUpdate)), "updateWorkItem")
	set("assistant", opDeny, deny(denyNative(ToolItemUpdate+" with comment")), "commentWorkItem")
	// 自己做的角色：助手能看；换旧版、删、恢复由主人在选头像的面板里做
	set("assistant", opRead, none, "listCharacters", "getCharacter", "listCharacterVersions", "getCharacterJob")
	set("assistant", opDeny, deny("only the owner changes or deletes characters, in the avatar picker"),
		"useCharacterVersion", "deleteCharacter", "restoreCharacter")
	set("assistant", opDeny, deny("use import_character (tool group character)"), "importCharacter")
	set("assistant", opDeny, deny("use character_job (tool group character)"), "cancelCharacterJob")
	// M44：Bot 资源。助手只能读；建、归档、改身份、改备忘、删技能走它自己的工具（只作用于自己或自己建的 Bot），
	// 取消归档只有主人能做
	// getBotMain 同 getAssistantMain：可能建出主线，但那是幂等的「确保」，按读处理
	set("assistant", opRead, none, "listBots", "getBot", "getBotNotes", "getBotMain")
	set("assistant", opRead, opPolicy{Guard: guardOwnBot}, "listSkillsOfBot", "getSkillOfBot")
	set("assistant", opDeny, deny(denyNative(ToolCreateBot)), "createBot")
	set("assistant", opDeny, deny(denyNative(ToolArchiveBot)), "archiveBot")
	set("assistant", opDeny, deny("only the owner unarchives bots, in Settings"), "unarchiveBot")
	set("assistant", opDeny, deny(denyNative(ToolUpdateProfile)), "putBotIdentity")
	set("assistant", opDeny, deny(denyNative("update_main_notes")), "putBotNotes")
	set("assistant", opDeny, deny(denyNative(ToolWriteSkill+" with delete")), "deleteSkillOfBot")
	// M49 备忘旧版：读同 getBotNotes；恢复同 putBotNotes（Bot 改自己的备忘走 update_main_notes）。私有工作日志只经 Bot
	// 自己的 recall_memory 读；列表与删除是主人的审计（Bot 能删自己的日志就能抹掉自己的行为记录）
	set("assistant", opRead, none, "listBotNotesVersions")
	set("assistant", opDeny, deny(denyNative("update_main_notes")), "restoreBotNotes")
	set("assistant", opDeny, deny("only the owner reviews and deletes a bot's work log, in Settings → Bots; recall your own with recall_memory"),
		"listBotJournal", "deleteBotJournal")
	// M46：房间 REST 只给主人。Bot 在房间里说话、读历史走 say_in_room / read_room，建房间、改成员走须确认的
	// create_room / set_room_members；归档只有主人在网页上做
	set("rooms", opDeny, deny("only the owner browses rooms; the rooms you are in are listed in your system prompt, read one with read_room"), "listRooms", "getRoom")
	set("rooms", opDeny, deny(denyNative("create_room (it asks the owner to confirm)")), "createRoom")
	set("rooms", opDeny, deny(denyNative("set_room_members (it asks the owner to confirm)")), "putRoomMembers")
	set("rooms", opDeny, deny("only the owner decides which members reply without being mentioned"), "updateRoomMember")
	set("rooms", opDeny, deny("only the owner renames rooms and changes their topic"), "updateRoom")
	set("rooms", opDeny, deny("only the owner archives and unarchives rooms, in Oryn"), "archiveRoom", "unarchiveRoom")
	set("rooms", opDeny, deny(denyNative("read_room")), "listRoomMessages")
	set("rooms", opDeny, deny(denyNative("say_in_room")), "postRoomMessage")
	set("rooms", opDeny, deny("the read mark is the owner's own"), "markRoomRead")
	set("rooms", opDeny, deny(denyNative("read_room (its first page includes the board)")), "getRoomBoard", "listRoomBoardVersions")
	set("rooms", opDeny, deny(denyNative("update_room_board")), "putRoomBoard")
	set("rooms", opDeny, deny("only the owner restores an earlier board version, in Oryn"), "restoreRoomBoard")
	// M44 电脑绑定：读与暂停同 assistant/computer；唤醒走 computer_status；重置与改绑只有主人能做
	set("assistant", opRead, none, "getBotComputer")
	// M48：这个 Bot 能碰到什么是主人视角的汇总（设置 → Bots）；Bot 要知道自己的能力看系统提示词与工具表
	set("assistant", opDeny, deny("only the owner reviews what a bot can reach, in Settings → Bots"), "getBotReach")
	// M49 巡视：开关、现在看一眼、建议的开始与不要了都是主人的决定（开始会把建议投进 Bot 自己的主线）；Bot 自己的事看它的
	// 工具与主线消息，理由同 putBotNotes
	set("assistant", opDeny, deny("only the owner manages a bot's patrol and its suggestions, in the Inbox and Settings → Bots"),
		"getBotPatrol", "putBotPatrol", "runBotPatrol", "startBotSuggestion", "dismissBotSuggestion", "putBotSuggestLimit")
	// M54 每日回顾：开关、时间与现在回顾一次都是主人的决定；Bot 收到回顾时用 post_recap 写
	set("assistant", opDeny, deny("only the owner manages a bot's daily recap, in Settings → Bots"),
		"getBotRecap", "putBotRecap", "runBotRecap")
	// 按 Bot 开关顾问：顾问是主人给 Bot 配的第二双眼睛，Bot 不能自己关掉或打开
	set("assistant", opDeny, deny("only the owner turns a bot's advisor on or off, in Settings → Bots"),
		"getBotAdvisor", "putBotAdvisor")
	set("assistant", opDeny, deny("only the owner picks a bot's model, in Settings → Bots"),
		"getBotModel", "putBotModel")
	set("assistant", opWrite, none, "pauseBotComputer")
	set("assistant", opDeny, deny(denyNative("computer_status")), "wakeBotComputer")
	set("assistant", opDeny, deny("only the owner resets a bot's computer, in Settings → Bots"), "resetBotComputer")
	set("assistant", opDeny, deny("only the owner changes a bot's computer binding, in Settings → Bots"), "putBotComputerBinding")
	// M45：给 Bot 的屏借用 / 归还浏览器 Profile 只有主人能做（Profile 带登录态，Bot 不能自己拿）
	set("assistant", opDeny, deny("only the owner lends a browser profile to a bot's screen, in Settings → Bots"),
		"putBotComputerProfile", "deleteBotComputerProfile")
	// M47 演示模式：录下的是主人在屏上的全部操作，只有主人能开始 / 结束
	set("assistant", opDeny, deny("only the owner records a demonstration, on the bot's Computer page"),
		"startBotComputerDemo", "stopBotComputerDemo")
	// M47 模板与导入导出：导入包是注入面（persona、技能、例程都会进提示词），全文预览与确认只给主人；导出带主人的数据
	set("assistant", opDeny, deny("only the owner imports and exports bots, in Settings → Bots"),
		"previewBotImport", "importBots", "exportBot", "listBotTemplates", "getBotImportPrompt")

	// orbs
	set("orbs", opRead, none, "listOrbs", "getOrb", "getOrbMetrics", "getOrbProcTop", "listOrbSetupRuns", "getOrbSetupRunLog", "listOrbServices",
		"getOrbServiceLog", "getOrbTimeline", "listProviders", "getProvidersOverview", "listRunners", "getWorkspaceArchiveUsage")
	set("orbs", opWrite, orb, "pauseOrb", "resumeOrb", "stopOrbService", "cancelOrbSwap")
	set("orbs", opWrite, opPolicy{Guard: guardOrb, Timeout: 90 * time.Second}, "startOrbService", "restartOrbService")
	set("orbs", opConfirm, orb, "deleteOrb")
	// M37 热换 / 回滚会重启服务、重开浏览器，回滚还会丢掉新 orb 上的改动：确认卡正文写明后果
	set("orbs", opConfirm, opPolicy{Guard: guardOrb, Note: "Moves every thread on this orb (archived ones included) to a new orb of the requested type " +
		"once their current turns end: services restart, in-memory process state is lost and the browser reopens. " +
		"The previous orb is kept for a while so the swap can be rolled back. " +
		"With a different provider the orb is saved and restored instead of snapshotted: the home directory and installed system software " +
		"are carried over, caches and running programs are not, and nothing is switched if some content cannot be saved."}, "swapOrb")
	set("orbs", opConfirm, opPolicy{Guard: guardOrb, Note: "Moves the threads back to the retained previous orb: changes made on this orb's disk since the swap are lost, " +
		"and this orb is deleted afterwards. Refused if a thread has had a new turn on this orb."}, "rollbackOrbSwap")
	set("orbs", opConfirm, opPolicy{Guard: guardOrb, Note: "This orb's machine cannot be found. Moves every thread on it to a new, empty orb: the repository is cloned again, " +
		"setup runs again and the conversation is written back, but commits that were not pushed, uncommitted changes and all other files are not there. " +
		"The missing orb is kept until the owner deletes it."}, "renewOrb")
	// agent 换配置的申请只由主人处理：助手能替线程出面批准的话，就绕过了主人
	set("orbs", opDeny, deny(denyHuman), "decideOrbResize", "restoreOrbResize")
	set("orbs", opConfirm, none, "deleteProvider", "deleteRunner")
	set("orbs", opDeny, deny(denyCredential), "createProvider", "createRunner", "ensureDeviceRunner")
	set("orbs", opDeny, deny("only the desktop app fetches the runner binary"), "getRunnerDist", "downloadRunnerDist")

	// desktop
	set("desktop", opRead, none, "listBrowserProfiles")
	set("desktop", opWrite, none, "createBrowserProfile")
	set("desktop", opWrite, opPolicy{
		// M36 D2：agentSelectable 给 orb 内的 agent 授予选用这个 Profile（主人的登录态）的权限；proxyId 改变主人登录态的出口
		ConfirmWhen: func(body map[string]any, _ url.Values) bool {
			_, sel := body["agentSelectable"]
			_, proxy := body["proxyId"]
			return sel || proxy
		},
		ConfirmNote: "changing agentSelectable or proxyId needs confirmation",
	}, "updateBrowserProfile")
	set("desktop", opWrite, orb, "setOrbDesktopProfile", "saveOrbDesktopProfile", "startOrbBrowser", "stopOrbBrowser",
		"launchOrbDesktopApp", "operateOrbDesktopWindow", "setOrbDesktopProxy")
	set("desktop", opConfirm, none, "deleteBrowserProfile")
	set("desktop", opDeny, deny(denyHuman), "setOrbDesktopControl")
	set("desktop", opDeny, deny(denyBinary("an image")), "getOrbDesktopAppIcon")
	// M36 D2：出口代理的列表与测试不含凭据；增改删的请求体带凭据
	set("desktop", opRead, none, "listBrowserProxies")
	set("desktop", opWrite, none, "testBrowserProxy")
	set("desktop", opDeny, deny(denyCredential), "createBrowserProxy", "updateBrowserProxy", "deleteBrowserProxy")

	// boxes
	set("boxes", opRead, none, "listBoxes", "listAllBoxActivity", "getBox", "listBoxActivity", "getBoxUsage", "listBoxReleases", "listBoxSecrets")
	set("boxes", opWrite, none, "createBox", "updateBox", "startBox", "stopBox", "restartBoxApp", "rollbackBoxApp", "cancelBoxDeploy")
	set("boxes", opWrite, opPolicy{
		Share:       true,
		Review:      true,
		ConfirmWhen: func(body map[string]any, _ url.Values) bool { return body["public"] == true },
		ConfirmNote: "public: true needs confirmation",
	}, "updateBoxApp")
	set("boxes", opConfirm, none, "deleteBox", "undeployBoxApp", "putBoxSecret", "deleteBoxSecret")
	set("boxes", opDeny, deny(denyBinary("streamed; start a thread on the box (create_thread with box) to run commands")), "execBox")

	// sandboxes（M30）
	set("orbs", opRead, none, "listSandboxes")
	set("orbs", opDeny, deny("sandboxes are destroyed by the thread that owns them or by the owner"), "deleteSandbox")

	// shares（全部另计 share 限速；撤回只收窄可见范围，不过守门人）
	set("shares", opRead, share, "listThreadShares", "listShares", "getShareProtection")
	set("shares", opWrite, share, "revokeShare", "remaskShare", "revokePublishedFile")
	set("shares", opDeny, deny("it publishes secrets in plain text; only the owner can confirm that, in the share dialog"), "revealShare")
	set("shares", opWrite, opPolicy{Share: true, Guard: guardOrb}, "endOrbPortalShare")
	set("shares", opConfirm, opPolicy{Share: true, Guard: guardThread, OwnerOnly: []string{"reveal"},
		Note: "Known secrets in the shared content are always masked. Only the owner can publish them in plain text, in the share dialog."}, "createThreadShare")
	set("shares", opConfirm, opPolicy{Share: true, Guard: guardOrb}, "publishOrbFile", "setOrbPortalShare")
	set("shares", opConfirm, share, "publishAttachment")

	// artifacts
	set("artifacts", opRead, none, "listArtifacts", "getArtifact", "listArtifactVersions", "getArtifactCapabilities",
		"listArtifactComments", "getArtifactCanvas", "listArtifactConsents", "getArtifactPublication", "listArtifactPublications", "getArtifactPrefs",
		"getArtifactDesign")
	set("artifacts", opWrite, none, "patchArtifact", "undeleteArtifact", "revokeArtifactConsents", "putArtifactPrefs", "patchArtifactDesign")
	set("artifacts", opWrite, share, "unpublishArtifact", "rotateArtifactPublicationCode")
	set("artifacts", opWrite, opPolicy{
		Share:  true,
		Review: true,
		ConfirmWhen: func(body map[string]any, _ url.Values) bool {
			return body["access"] == "code" || body["access"] == "public"
		},
		ConfirmNote: "access code or public needs confirmation",
	}, "publishArtifact")
	set("artifacts", opConfirm, opPolicy{Note: "Only permanent=true deletes the artifact for good."}, "deleteArtifact")
	set("artifacts", opDeny, deny(denyNative("restore_artifact_version")), "restoreArtifactVersion")
	set("artifacts", opDeny, deny(denyNative("reply_artifact_comment")), "replyArtifactComment")
	set("artifacts", opDeny, deny(denyNative("resolve_artifact_comment")), "patchArtifactComment")
	set("artifacts", opDeny, deny(denyNative("update_artifact")), "editArtifactElement", "applyArtifactCanvasOps", "setArtifactParams",
		"uploadArtifactVersion")
	set("artifacts", opDeny, deny(denyNative("import_artifact")), "importArtifact")
	set("artifacts", opDeny, deny(denyNative("export_artifact")), "exportArtifact")
	set("artifacts", opDeny, deny(denyNative("read_artifact")), "getArtifactFile")
	set("artifacts", opDeny, deny(denyNative("screenshot_artifact")), "getArtifactThumbnail", "renderArtifactPng")
	set("artifacts", opDeny, deny(denyHuman), "createArtifactComment", "answerArtifactConsent")
	set("artifacts", opDeny, deny(denyClient), "markArtifactOpened", "markArtifactCommentsSent", "openArtifactFrame",
		"closeArtifactFrame", "openArtifactLink", "grantArtifactPublication",
		// Office 编辑会话（M32）：只有浏览器里的编辑器用，令牌就是对文档的写权限
		"openArtifactOfficeSession", "beatArtifactOfficeSession", "closeArtifactOfficeSession")

	// schedules：REST 路径会把定时记成主人定义的，绕过 agent 定时的间隔、overlap、keepLast 与数量上限
	set("schedules", opRead, none, "listSchedules", "getSchedule", "listScheduleRuns", "getThreadSchedule", "previewSchedule")
	set("schedules", opWrite, none, "runSchedule")
	set("schedules", opDeny, deny(denyNative("set_schedule")), "createSchedule", "putSchedule", "deleteSchedule", "pauseSchedule",
		"resumeSchedule", "putThreadSchedule", "deleteThreadSchedule")
	// 入站 Webhook（M31）：开启 / 换新的响应里是调用地址（凭据），只能主人本人做；关闭要主人确认
	set("schedules", opDeny, deny(denyCredential), "putScheduleWebhook")
	set("schedules", opConfirm, none, "deleteScheduleWebhook")

	// github
	set("github", opRead, none, "getGitHubStatus", "listGitHubRepos", "listGitHubHooks", "listGitHubAudit", "listGitHubTasks",
		"listGitHubPresets", "listGitHubTriggers", "listGitHubRefs", "getThreadPullDetail", "getThreadPullJobLog")
	set("github", opWrite, none, "cleanupGitHubTask")
	// 分诊与重放把外部 issue / 投递交给触发规则开线程处理；触发规则决定以后对哪些外部事件动手
	set("github", opWrite, review, "triageGitHubIssue", "replayGitHubDelivery")
	// 触发规则归设定它的 Bot（M44）：助手建的规则交给助手时投给它自己的主线，不能指定别的 Bot
	set("github", opWrite, opPolicy{Review: true, PinBot: true}, "createGitHubTrigger", "updateGitHubTrigger")
	set("github", opWrite, thread, "putThreadPull")
	set("github", opConfirm, none, "deleteGitHubTrigger", "deleteGitHubIdentity", "putGitHubSettings", "setGitHubOAuthApp", "deleteGitHubOAuthApp")
	set("github", opConfirm, thread, "deleteThreadPull")
	set("github", opDeny, deny(denyHuman), "authorizeGitHubIdentity")

	// ssh
	set("ssh", opRead, none, "listSshHosts", "getSshHost", "listSshKeys", "listSshAudit", "listThreadSshHosts")
	set("ssh", opWrite, none, "testSshHost", "renameSshKey")
	set("ssh", opConfirm, none, "createSshHost", "updateSshHost", "deleteSshHost", "resetSshHostKey", "createSshKey", "deleteSshKey")
	set("ssh", opDeny, deny(denySSHFiles), "getSshFsRoots", "listSshFs", "statSshFs", "readSshFile", "writeSshFile",
		"mkdirSshFs", "renameSshFs", "deleteSshFs")

	// memory
	set("memory", opRead, none, "getMemorySettings", "getMemoryStatus", "listMemoryProjects", "getMemoryModels", "getMemoryEndpoints",
		"getMemoryUsage", "listMemoryDocuments", "searchMemory", "listMemoryCandidates", "listMemoryMentalModels",
		"listMemoryPendingDeletes", "getMemoryExport")
	set("memory", opWrite, none, "putMemoryProject", "putMemoryModels", "refreshMemoryMentalModel", "createMemoryExport")
	set("memory", opConfirm, none, "putMemorySettings", "putMemoryEndpoint", "deleteMemoryEndpoint", "deleteMemoryDocument", "forgetMemoryThread")
	set("memory", opDeny, deny(denyHuman), "confirmMemoryModelsDeployed", "approveMemoryCandidate", "rejectMemoryCandidate",
		"createGlobalMemory", "updateGlobalMemory")
	set("memory", opDeny, deny(denyCredential), "createMemoryEnvFile")
	set("memory", opDeny, deny(denyBinary("the owner downloads it in Settings")), "downloadMemoryExport")

	// owner-memory
	set("owner-memory", opRead, none, "getOwnerMemorySettings", "getOwnerMemoryStatus", "listOwnerMemoryTopics", "getOwnerMemoryBrief",
		"listOwnerMemoryFacts", "listOwnerMemorySources", "listOwnerMemoryExclusions", "listOwnerMemoryExplicit",
		"listOwnerMemoryChanges", "listOwnerMemoryTopicVersions")
	set("owner-memory", opWrite, none, "refreshOwnerMemoryTopic", "curateOwnerMemoryTopics", "setOwnerMemoryFactState")
	// M49：撤销整理改动与固定主题旧版会改注入内容，口径同 forgetOwnerMemorySource
	set("owner-memory", opConfirm, none, "putOwnerMemorySettings", "putOwnerMemoryDecideEndpoint", "deleteOwnerMemoryDecideEndpoint",
		"forgetOwnerMemorySource", "putOwnerMemoryExclusion", "deleteOwnerMemoryExplicit", "undoOwnerMemoryChange", "pinOwnerMemoryTopicVersion")
	// 取消「忘掉」会把整段旧对话重新写进记忆并外发：要主人确认，也要写明取消哪一种
	set("owner-memory", opConfirm, opPolicy{NeedQuery: "forgotten", Note: "forgotten=true undoes \"forget in memory\": the thread's whole earlier conversation is written to memory again and sent to the model providers. " +
		"forgotten=false only lets the thread or project back into assistant memory."}, "deleteOwnerMemoryExclusion")
	set("owner-memory", opDeny, deny(denyNative("remember")), "createOwnerMemoryExplicit")
	set("owner-memory", opDeny, deny(denyHuman), "updateOwnerMemoryExplicit", "approveOwnerMemoryExplicit")

	// notifications
	set("notifications", opRead, none, "listNotifications", "listNotificationChannels", "getVapidKey", "getPushGateway", "listPushSubscriptions",
		"getNotificationSummarySettings")
	set("notifications", opWrite, none, "markNotificationsRead")
	set("notifications", opWrite, review, "testNotificationChannel") // 向外部渠道发一条消息
	// 通知摘要会把线程的回复交给模型并产生费用，同渠道配置一样要确认
	set("notifications", opConfirm, none, "createNotificationChannel", "updateNotificationChannel", "deleteNotificationChannel", "deletePushSubscription",
		"putNotificationSummarySettings")
	set("notifications", opDeny, deny(denyHuman), "answerNotification")       // 它能作答助手自己的确认卡
	set("notifications", opDeny, deny(denyCredential), "linkTelegramChannel") // 绑定码泄露等于把确认卡交给别人
	set("notifications", opDeny, deny(denyClient), "createPushSubscription")

	// settings
	set("settings", opRead, none, "getGitIdentity", "getAgentIdentity", "listRoleIdentities", "listAgentAvatars", "getComposerPrefs",
		"getLanguageSettings", "getGenerativeUISettings", "getAgentAutoResumeSettings", "getSelectionActions", "getModelCatalog", "getUserIdentity", "listAgentConfigFiles", "getAgentConfigApplyStatus", "listSecrets", "listDevices",
		"getOpsSettings", "getAiDataConsent")
	set("settings", opRead, opPolicy{Check: func(path map[string]string) error {
		// 与 Home.Get 同一套规范化（agentcfg.CleanPath）：./mcp.json、x/../mcp.json 之类的等价路径同样拒绝。
		// 规范化失败的路径 Home.Get 也会以同一错误拒绝、读不到文件，交给处理器回原有错误码。
		if c, err := agentcfg.CleanPath(path["path"]); err == nil && c == agentcfg.MCPFile {
			return errf(CodeNotAvailable, "MCP credentials stay outside your sandbox; use listAssistantMcpServers")
		}
		return nil
	}}, "getAgentConfigFile")
	set("settings", opWrite, none, "putGitIdentity", "deleteGitIdentity", "putAgentIdentity", "putRoleIdentity", "putAgentAvatar",
		"putComposerPrefs", "putLanguageSettings", "putSelectionActions", "putUserIdentity")
	// 生成式 UI 开关改变助手自己的工具表与指引（关掉的视图不能由助手自己打开），同其它约束助手的设置一样要确认；
	// 崩溃后自动续跑（issue #9）决定有副作用的工具会不会被自动重来，主人关掉的不能由助手自己打开
	set("settings", opConfirm, none, "putAgentConfigFile", "deleteAgentConfigFile", "restartAgentConfigSessions", "putSecret", "deleteSecret", "revokeDevice",
		"putGenerativeUISettings", "putAgentAutoResumeSettings")
	set("settings", opConfirm, opPolicy{BodyDigest: digestAgentConfigBatch}, "applyAgentConfigBatch")
	set("settings", opDeny, deny(denyBinary("write a whole entry with applyAgentConfigBatch")), "importAgentConfig")
	set("settings", opDeny, deny(denyClient), "getMe")
	set("settings", opDeny, deny(denyHuman), "getAuthState", "authSetupBegin", "authSetupFinish", "authLoginBegin", "authLoginFinish", "authRecovery",
		"authLogout", "createAppSession", "devicePairStart", "getDevicePairing", "devicePairApprove", "devicePairPoll", "patchOpsSettings",
		"listPasskeys", "addPasskeyBegin", "addPasskeyFinish", "renamePasskey", "deletePasskey", "reauthBegin", "reauthFinish",
		"getRecoveryCodeStatus", "regenerateRecoveryCodes", "authPasswordSetupBegin", "authPasswordSetupFinish", "authPasswordLogin",
		"passwordReauth", "setPasswordBegin", "setPasswordFinish", "deletePassword")
	// 对话密钥：助手只能看元数据；明文只由主人在输入框里粘贴（经模型传明文正是它要避免的），删除经确认卡
	set("settings", opRead, none, "listChatSecrets")
	set("settings", opDeny, deny("chat secret values are pasted by the owner in the composer and must not pass through a model"), "createChatSecret")
	set("settings", opConfirm, none, "deleteChatSecret")
	// AI 数据共享同意（App Store 5.1.2(i)）只能由主人本人在界面上给出或撤回，助手只读
	set("settings", opDeny, deny(denyHuman), "putAiDataConsent", "deleteAiDataConsent")
	// 健康数据的同意（M57）同样只能由主人本人给出或撤回；上传只接受 App 的设备令牌
	set("settings", opRead, none, "getHealthSettings")
	set("settings", opDeny, deny(denyHuman), "putHealthSettings")
	set("settings", opDeny, deny(denyClient), "putHealthDays")
	// M38 访问令牌：明文是凭据，只能由主人在设置页创建；助手可列出、看审计，吊销经确认卡（只会收紧权限，D4）
	set("settings", opDeny, deny(denyCredential), "createAccessToken")
	set("settings", opRead, none, "listAccessTokens", "listAccessTokenAudit")
	set("settings", opConfirm, none, "revokeAccessToken")
	// MCP OAuth（M43）：授权地址只能由主人的客户端取（助手经 request_mcp_authorization 挂授权卡片）；client secret 只由主人登记
	set("settings", opRead, none, "listMcpOAuthServers")
	set("settings", opConfirm, none, "disconnectMcpOAuthServer", "putMcpServer")
	set("settings", opDeny, deny("only the owner authorizes MCP servers; use request_mcp_authorization to ask"), "authorizeMcpOAuthServer")
	set("settings", opDeny, deny(denyCredential), "putMcpOAuthClient")
	set("settings", opDeny, deny("only the owner authorizes MCP servers; use request_mcp_authorization to ask"), "finishMcpOAuthManual")
	// M50 Antigravity：启用与风险确认要主人本人；登录的授权地址与授权码是凭据；安装与登出经确认卡
	set("settings", opRead, none, "getAntigravity")
	set("settings", opWrite, none, "refreshAntigravityQuota")
	set("settings", opConfirm, none, "installAntigravityBinary", "signOutAntigravity")
	set("settings", opDeny, deny(denyHuman), "putAntigravitySettings", "cancelAntigravityLogin")
	set("settings", opDeny, deny(denyCredential), "beginAntigravityLogin", "finishAntigravityLogin")
	// 提供商账号、授权进度与配额只对主人客户端开放。
	set("settings", opDeny, deny(denyCredential), "getProviderLogins", "refreshProviderLogins", "beginProviderLogin",
		"getProviderLogin", "cancelProviderLogin", "submitProviderLogin", "deleteProviderAccount", "setStencilKey")
	// 反代的额度：账号名、单位都是对方写的文字，不能进模型的上下文；单独地址的令牌是凭据
	set("settings", opDeny, deny("relay quota text comes from third-party servers and never reaches a model"), "getRelayQuotas", "refreshRelayQuotas", "putRelayQuota", "tryRelayQuota", "getQuotaStatus")
	// 付款后端：启用与退出要主人本人；Link 登录的验证地址是凭据；支付宝钱包经 alipay_wallet 工具；安装经确认卡
	set("settings", opRead, none, "getPayments")
	set("settings", opConfirm, none, "installAlipayCli", "installLinkCli")
	set("settings", opDeny, deny(denyHuman), "putPaymentsSettings", "cancelLinkLogin", "signOutLink")
	set("settings", opDeny, deny(denyCredential), "beginLinkLogin")
	set("settings", opDeny, deny("use the alipay_wallet tool (alipay group) instead"), "alipayWallet")
	// 1Password 代填登录：状态不含凭据；账号本身是凭据；断开与安装 op 要主人本人
	set("settings", opRead, none, "getOnePassword")
	set("settings", opDeny, deny(denyCredential), "putOnePasswordAccount")
	set("settings", opDeny, deny(denyHuman), "deleteOnePasswordAccount", "installOnePasswordCli")
	// M47 输入框常用语与习惯：数据是主人亲手发的原话，只在控制面与 Web 之间流动、不进模型
	set("settings", opDeny, deny("the owner's composer phrases and learned habits stay between Oryn and the owner's client; only the owner manages them in Settings"),
		"getComposerSettings", "putComposerSettings", "listComposerPhrases", "createComposerPhrase", "updateComposerPhrase",
		"deleteComposerPhrase", "reorderComposerPhrases", "getComposerSuggestions", "markComposerShown", "postComposerFeedback",
		"clearComposerHabits")

	// insights
	set("insights", opRead, none, "getHealthz", "searchMessages", "getStatsMeta", "getUsageStats", "getUsageChanges", "exportUsageRecords", "getToolStats",
		"getOrbStats", "getOutputStats", "getBudget", "getCoordinator", "listAutomationActions", "listSystemJobs")
	set("insights", opWrite, none, "putBudget")

	// browser-relay（M27）：只读查询开放，解绑放行，绑定本机 Chrome 必须经主人确认；线程路径写操作均加 guardThread；WS 升级为内部通道
	set("desktop", opRead, none, "listBrowserRelayClients", "getThreadBrowserRelay")
	set("desktop", opWrite, thread, "unbindThreadBrowserRelay")
	set("desktop", opConfirm, thread, "bindThreadBrowserRelay")
	// 内部接口：不是用户操作，不进文档
	set("", opDeny, none, "getBlob", "getCharacterFile", "getCharacterJobPicture", "getFavicon", "createWsTicket", "connectWs", "orbDesktopSocket", "browserRelaySocket", "sshHostTerminal", "connectPublicShareWs",
		"getPublicShare", "getPublicShareIdentity", "listPublicShareEntries", "getPublicShareBlob", "openPublicShareViewFrame",
		"getBlobPoster", "getPublicShareBlobPoster", "getAssistantFilePoster",
		"receiveGitHubWebhook", "receiveScheduleWebhook",
		"finishGitHubOAuth", "finishMcpOAuth", "providerHello", "providerClaimJob", "providerCompleteJob", "providerBye", "providerClaimFs",
		"providerReplyFs", "orbLink", "orbWhoami", "prepareOrbSync", "getOrbSyncBundle")
	return m
}

// AllowedAPIOps 返回助手可用（Class != opDeny）的 operationId（规格顺序），供 internal/api 的测试遍历。
func AllowedAPIOps() []string {
	var out []string
	for _, op := range apiOps() {
		if apiPolicy[op].Class != opDeny {
			out = append(out, op)
		}
	}
	return out
}

// APIEndpoint 返回操作的 HTTP 方法与路径模板（供 internal/api 的测试构造请求）。
func APIEndpoint(op string) (method, path string, ok bool) {
	rt, ok := apiRoutes()[op]
	return rt.Method, rt.Path, ok
}

// policyNoteZH 是 opPolicy.Note 的中文，与语言包 assistant.card.value.note 同一句（TestConfirmCardZhStrings 核对）：
// 通知、推送与 Telegram 只看确认卡的正文，删了什么、丢了什么必须写在里面。
var policyNoteZH = map[string]string{
	"deleteProject":                        "如果项目有 Oryn 托管的仓库，那是唯一的一份，会被永久删除。",
	"swapOrb":                              "等这台 orb 上的全部线程（含已归档）当前回合结束后，搬到一台新类型的 orb：服务重启、进程里的状态丢失、浏览器重开。旧 orb 保留一段时间，可以回滚。换节点时整份保存再恢复：家目录与装过的系统软件都会带过去，缓存和运行中的程序不会；有内容保存不了就不切换。",
	"renewOrb":                             "给找不到环境的线程新建一个环境：对话会写回，仓库重新克隆；没推送的提交、未提交的改动和其它文件不会带过来。原来的环境一直保留到你删除。",
	"rollbackOrbSwap":                      "把线程搬回保留的旧 orb：热换之后这台 orb 磁盘上的改动会丢失，之后删除这台 orb。热换后有线程在这台 orb 上跑过新回合时会被拒绝。",
	"createThreadShare":                    "里面已知的密钥会遮住。要公开原文，只能由你在分享对话框里选。",
	"deleteArtifact":                       "删了找不回来。",
	"deleteArtifact_trash":                 "移到最近删除，30 天内可以恢复。",
	"deleteOwnerMemoryExclusion":           "以后有新内容时再写入。",
	"deleteOwnerMemoryExclusion_forgotten": "整段旧对话会重新写进记忆，并发给记忆用的模型供应商。",
}

// policyNoteEN 改写 opPolicy.Note 里写给模型看的英文；没列的直接用 Note。
var policyNoteEN = map[string]string{
	"deleteArtifact":                       "It can't be recovered.",
	"deleteArtifact_trash":                 "Move to trash. You can restore it within 30 days.",
	"deleteOwnerMemoryExclusion":           "New content will be written from now on.",
	"deleteOwnerMemoryExclusion_forgotten": "The whole earlier conversation is written to memory again and sent to the model providers used for memory.",
}
