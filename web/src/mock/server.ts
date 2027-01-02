/**
 * 浏览器内 mock 服务端：实现足够的 REST 与 WS（计划 C3）让界面无需后端即可体验。
 * 发送提示词时按 fakeomp 的帧序列回放：agent_start → 用户消息 → 流式 assistant（思考 / 文本 / 工具调用）→
 * bash 工具生命周期 → 最终回答 → agent_end → prompt_result → session_settled，期间按序复制条目；
 * 回合结束稍后再推一帧 `oryn_composer_prediction`（下一条消息预测）。
 * 提示词含 `ask` 时发一个 ask 对话框并等待作答；含 `plan` 时发计划提案并等待审批。
 * 环境（M2.5）：orb 带 `lastSetup` / `lastResume`，提供 setup-runs 与日志接口；failed orb 的线程 `wake` 后恢复；
 * 提示词点名 `oryn-setup` 技能时，回合结束后补一条手动重跑成功的记录（模拟 agent 修好环境）。
 * 设置：Git 身份（GET / PUT / DELETE）与项目的新建 / 修改（含 git 身份覆盖，空串清除）。
 * 受管服务与 portal（M4）：主线程的 orb 带两个服务（`web` 有 portal、`worker` 失败）；线程带 `data:` 形态的
 * `portalUrlTemplate`；服务启停 / 重启 / 日志与 portal 公开 / 终止改内存状态并广播 `orb`。
 * 终端（M3，同 fakeomp 2.4）：`terminal_*` 命令的替身 shell（回显；`flood <n>` 洪泛、`count <n>` 逐行输出、`echo …`、`exit`），
 * `term.watch` 开关、`term.resized` 广播、按单连接 1s 窗口的输出量模拟背压（`term.lagged`）；提示词含 `pty` 时
 * bash 工具以 `pty:true` 在 `kind:"command"` 终端里等用户输入 `y`。orb 的 fs / git REST 由 `./orbfs` 应答。
 * `localStorage["oryn.debug"]==="1"` 时挂 `window.__orynMock`（验收脚本用：断线、重启 agent 等）。
 * 公开分享（M5）：主线程带一条快照分享与一条实时分享（固定 slug 见 `MOCK_SHARE_SLUGS`）与一个已发布的附件；
 * 分享 / 发布的增删查、匿名 REST（`public/shares/*`）与匿名 WS（按 URL 识别，只转发公开白名单内的消息），
 * 创建分享前按服务端同一套正则扫描疑似密钥（409 `secrets_found`）。通知相关接口交给 `./notify`。
 * 桌面与浏览器 Profile（M8）交给 `./desktop`：新建线程按 `browserProfileId` / `profileMode` 给新 orb 定 Profile。
 */
import type { Entry, Orb, Project, Schemas, Thread } from "../api/client";
import { runeCount } from "../lib/artifacts/editable";
import { AGENT_DEFAULT_GLYPHS } from "../lib/avatar-defaults";
import { PRIMARY_BOT_ID, PRIMARY_CHARACTER } from "../lib/bots";
import {
	DESKTOP_ASK_DONE,
	DESKTOP_ASK_SKIP,
	desktopAskTitle,
} from "../lib/desktop-ask";
import { MAIN_SCREEN } from "../lib/desktop-screens";
import { buildDraftEditsBlock } from "../lib/draft-edits";
import { readConfigDoc } from "../lib/omp-config";
import recoveryCommands from "../lib/recovery-commands.json";
import { parseSideQuestion } from "../lib/side-ask";
import { parseModelSource } from "../lib/turn-role";
import { parseTurnShip, type TurnShip } from "../lib/turn-ship";
import type {
	PromptCacheStatus,
	RpcBtwHistoryRecord,
	RpcTerminalInfo,
	SessionState,
} from "../omp/types";
import { activeBranch, isMainFile } from "../state/transcript";
import { isRecord, normalizeWs, truncate } from "../tool-render/util";
import { MockAccessTokens } from "./access-tokens";
import { MockAntigravity } from "./antigravity";
import { mockApprovals } from "./approvals";
import { MockArtifacts } from "./artifacts";
import { MOCK_MCP_SERVERS, MockAssistant, xdevMountNotice } from "./assistant";
import { MockAttention } from "./attention";
import { MockAutomation } from "./automation";
import { MockBotImport } from "./bot-import";
import { MockBotMemory } from "./bot-memory";
import { MockBots, type ReachGlobals } from "./bots";
import { MockBoxes } from "./boxes";
import { MockCharacters } from "./characters";
import { MockChatSecrets } from "./chat-secrets";
import { MockComposer } from "./composer";
import { MockConfigCopies } from "./config-copies";
import { MockDesktop } from "./desktop";
import {
	CHART_SHA,
	embedBlobResponse,
	embedDemoEntries,
	resolveMockRefs,
} from "./embeds";
import {
	ACTIVE_TOOLS,
	ARTIFACT_IDS,
	assistant,
	buildM9Transcripts,
	buildM11bTranscripts,
	buildM96Transcripts,
	buildMainTranscript,
	buildToolZooTranscript,
	DESKTOP_THREADS,
	projects as fixtureProjects,
	runners as fixtureRunners,
	threads as fixtureThreads,
	GATE_CARD_THREAD,
	gateCardRequest,
	M9_IDS,
	M39_IDS,
	M96_IDS,
	M96_ROLE_THREAD_MODEL,
	MAIN_THREAD,
	MOCK_PORTAL_TEMPLATE,
	MOCK_ROLE_AVATARS,
	MODEL_SOURCE_TYPE,
	mainState,
	makeOrb,
	mockMainMessages,
	mockSpeedCaps,
	mockTurnTitles,
	NOW,
	orbEnv,
	poolOrbs,
	projectPrebuilds,
	projectSecrets,
	projectSnapshots,
	providers,
	RECLAIM_BLOCKED,
	runnerOrb,
	SESSION_FILE,
	serviceLogs,
	setupLogs,
	TOOL_ZOO_THREAD,
	toolZooLiveFrames,
	toolZooReplayFrames,
	ZOO_JOB_OUTPUT,
	ZOO_RUNNING_JOB,
	ZOO_SPOTLIGHT_TEXT,
	zooJobDelivery,
	zooJobFrame,
	zooJobsSnapshot,
} from "./fixtures";
import { MockGate } from "./gate";
import { MockGitHub } from "./github";
import { MockHeldAnswers } from "./held-answers";
import { intakeTargets } from "./intake";
import { MockKeptCode } from "./kept-code";
import { MockLibrary } from "./library";
import { MockMcpOAuth } from "./mcp-oauth";
import { MockMemory } from "./memory";
import { mockMentionCandidates } from "./mentions";
import { handleNotifyFetch, notificationOf, openInputNote } from "./notify";
import { MockOnePassword } from "./onepassword";
import {
	handleOrbFetch,
	seedBashSnapshot,
	seedLargeSnapshot,
	seedLinkedRepo,
	seedOrbFiles,
	seedReviewSnapshot,
	seedShipped,
} from "./orbfs";
import { MockOwnerMemory } from "./owner-memory";
import { MockOwnerQuestions } from "./owner-questions";
import { MockPasskeys } from "./passkeys";
import { MockPatrol } from "./patrol";
import { MockPayments } from "./payments";
import { previewSamples } from "./preview-files";
import { MockProjectLinks } from "./project-links";
import { MockProjectTodos } from "./project-todos";
import { MockProviderLogins } from "./provider-logins";
import { buildMockProvidersOverview } from "./providers-overview";
import { MockRecap } from "./recap";
import { MockRelayQuotas } from "./relay-quotas";
import { MockRepo } from "./repo";
import { MockReviews } from "./reviews";
import { MockRooms } from "./rooms";
import { MockSandboxes } from "./sandboxes";
import { handleSearchFetch } from "./search";
import { mockSessionFiles } from "./session-files";
import { redact, SHARE_RULES, scanFiles } from "./share-scan";
import { MockSsh } from "./ssh";
import { handleStatsFetch } from "./stats";
import { MockSubagents } from "./subagents";
import { MockThreadResults } from "./thread-results";
import { MockUsage } from "./usage";
import { WithheldModel } from "./withheld-model";
import { MockWorkItems } from "./workitems";

type Json = Record<string, unknown>;
const recoveryPolicy: Readonly<Record<string, string>> = recoveryCommands;

/** 多步工具调用示例里的一步（`runToolSteps`）。 */
interface MockToolStep {
	/** 动手之前说的一句话 */
	say?: string;
	thinking: string;
	/** 预先定好的调用 id（返回后还要按它推帧时）；缺省自动生成。 */
	toolCallId?: string;
	name: string;
	args: Json;
	result: Json;
	isError?: boolean;
	/** 执行到它时才定的结果（提问要等作答）。 */
	run?: () => Promise<{ result: Json; isError: boolean }>;
	/** 这条助手消息带的图片存档（提问里的图片） */
	embeds?: Entry["embeds"];
}

export interface MockSocket {
	/** FakeWebSocket 的连接地址：匿名分享 WS 据此分流。 */
	readonly url?: string;
	deliver(msg: Json): void;
	close?(): void;
}

/** 固定 slug 的分享（截图脚本直接打开 `/s/<slug>`）：主线程两条，M9.6 的 role 线程两条（回合头身份）。 */
export const MOCK_SHARE_SLUGS = {
	snapshot: "5a0c1e7f3b9d42a8c6e1f0b2d4a69c3e",
	live: "c3e9a14b7d2f4e6a8b0c5d1e9f2a7b64",
	roleSnapshot: "9d6e2b17c4a84f30b5e1d8c27a9f0e61",
	roleLive: "4b8f1c3e9a2d47e6b0c5a1d8e7f29c03",
} as const;

/** 匿名 WS 转发的帧类型（同 orynd `internal/realtime/public.go` 的白名单）。 */
const PUBLIC_FRAMES: Record<string, true> = {
	message_start: true,
	message_update: true,
	message_end: true,
	oryn_entry_committed: true,
	tool_execution_start: true,
	tool_execution_update: true,
	tool_stream_update: true,
	tool_execution_end: true,
	agent_start: true,
	agent_end: true,
	subagent_lifecycle: true,
	subagent_progress: true,
};

/** 16 字节随机 → 32 位小写十六进制（同 orynd 的 slug）。 */
function newSlug(): string {
	const b = new Uint8Array(16);
	crypto.getRandomValues(b);
	return Array.from(b, (x) => x.toString(16).padStart(2, "0")).join("");
}

/** 匿名接口的响应：一律 noindex、不缓存。 */
function publicJson(body: unknown, status = 200): Response {
	return new Response(JSON.stringify(body), {
		status,
		headers: {
			"Content-Type": "application/json",
			"X-Robots-Tag": "noindex, nofollow",
			"Cache-Control": "no-store",
		},
	});
}

type MockShare = Schemas["ThreadShare"] & {
	leafEntryId?: string;
	/** 快照分享创建时固化的身份（同 `thread_share_identities`）；实时分享不存。 */
	identity?: Schemas["PublicShareIdentity"];
};
type MockPublished = Schemas["PublishedFile"] & { slug: string };

/** omp 快照返回的回滚上限（字符）。 */
const SNAPSHOT_CHARS = 262_144;
const FLOOD_FRAME = 32_768;
/** 提示符出现时窗口标题是所在目录，命令开始时是命令行（同 `images/orb/bashrc`）。 */
const PROMPT = "\x1b]0;~/workspace\x07fake$ ";
/** CSI 序列与其它 ESC 双字节序列。 */
// biome-ignore lint/suspicious/noControlCharactersInRegex: 匹配终端转义序列必须用 ESC
const ESCAPE_SEQ = /\u001b\[[0-9;]*[A-Za-z~]|\u001b./g;

/** 角色模型的候选（get_model_roles 的 candidates）与 set_model 的查找表。 */
const MOCK_ROLE_MODELS = [
	{ provider: "anthropic", id: "claude-sonnet-5", name: "Claude Sonnet 5" },
	{ provider: "anthropic", id: "claude-opus-5-5", name: "Claude Opus 5.5" },
	{ provider: "anthropic", id: "claude-fable-5-2", name: "Claude Fable 5.2" },
	{ provider: "openai", id: "gpt-6.1-sol", name: "GPT-6.1 Sol" },
	{ provider: "openai-codex", id: "gpt-6-astra", name: "GPT-6 Astra" },
	{ provider: "openai-codex", id: "gpt-6.3-astra", name: "GPT-6.3 Astra" },
	{ provider: "google", id: "gemini-4-carbon", name: "Gemini 4 Carbon" },
	{ provider: "deepseek", id: "deepseek-flash", name: "DeepSeek Flash" },
];

/** 中央模型目录里的一个模型（`omp models --json` 的子集；按新版 Core 报告 thinkingDefault，空串 = 没有自带默认档位）。 */
function mockCatalogModel(
	provider: string,
	id: string,
	name: string,
	kind: string,
	thinking?: string[],
): Schemas["CatalogModel"] {
	return {
		provider,
		id,
		selector: `${provider}/${id}`,
		name,
		kind,
		reasoning: thinking !== undefined,
		...(thinking ? { thinking } : {}),
		thinkingDefault: "",
		input: ["text"],
	};
}

/** `GET /api/v1/models/catalog`：多厂商，方便核对 ModelLogo；ids 取自主人实际在用的模型。含非对话模型，核对选择器只列 chat。 */
const MOCK_CATALOG_MODELS: Schemas["CatalogModel"][] = [
	{
		...mockCatalogModel(
			"anthropic",
			"claude-sonnet-5",
			"Claude Sonnet 5",
			"chat",
			["low", "medium", "high", "xhigh"],
		),
		contextWindow: 200_000,
		cost: { input: 3, output: 15, cacheRead: 0.3, cacheWrite: 3.75 },
	},
	mockCatalogModel("anthropic", "claude-opus-5-5", "Claude Opus 5.5", "chat", [
		"low",
		"medium",
		"high",
		"xhigh",
		"max",
	]),
	mockCatalogModel(
		"anthropic",
		"claude-fable-5-2",
		"Claude Fable 5.2",
		"chat",
		["low", "medium", "high", "xhigh", "max"],
	),
	mockCatalogModel("openai", "gpt-6.1-sol", "GPT-6.1 Sol", "chat", [
		"minimal",
		"low",
		"medium",
		"high",
		"xhigh",
	]),
	mockCatalogModel("openai-codex", "gpt-6-astra", "GPT-6 Astra", "chat", [
		"low",
		"medium",
		"high",
		"xhigh",
	]),
	// persistent（长时自主）档位：只有 Codex 通道的 GPT-6.3 Astra 支持
	mockCatalogModel("openai-codex", "gpt-6.3-astra", "GPT-6.3 Astra", "chat", [
		"low",
		"medium",
		"high",
		"xhigh",
		"max",
		"persistent",
	]),
	{
		...mockCatalogModel(
			"google",
			"gemini-4-carbon",
			"Gemini 4 Carbon",
			"chat",
			["low", "medium", "high"],
		),
		contextWindow: 1_000_000,
		input: ["text", "image", "audio", "video"],
	},
	mockCatalogModel("deepseek", "deepseek-flash", "DeepSeek Flash", "chat", [
		"low",
		"high",
		"max",
	]),
	mockCatalogModel("openrouter", "qwen/qwen3-max", "Qwen3 Max", "chat"),
	mockCatalogModel("xai", "grok-5", "Grok 5", "chat", ["low", "high"]),
	mockCatalogModel("typesafe", "jev-latest", "Jev", "chat"),
	// 补足真实目录的规模（几十个对话模型）与长名称：选择器的筛选框、滚动、截断都在这种量下才看得出问题
	mockCatalogModel("anthropic", "claude-haiku-5", "Claude Haiku 5", "chat"),
	mockCatalogModel("openai", "gpt-6.1-mini", "GPT-6.1 Mini", "chat", [
		"low",
		"medium",
		"high",
	]),
	mockCatalogModel("openai", "o7-pro", "o7 Pro", "chat", ["high", "xhigh"]),
	mockCatalogModel(
		"google",
		"gemini-4-flash-lite",
		"Gemini 4 Flash Lite",
		"chat",
	),
	mockCatalogModel("mistral", "mistral-large-3", "Mistral Large 3", "chat"),
	mockCatalogModel("mistral", "codestral-2611", "Codestral 2611", "chat"),
	mockCatalogModel("moonshot", "kimi-k3-thinking", "Kimi K3 Thinking", "chat", [
		"low",
		"high",
	]),
	mockCatalogModel("zhipu", "glm-5.1-air", "GLM-5.1 Air", "chat"),
	mockCatalogModel(
		"openrouter",
		"meta-llama/llama-5-405b-instruct-preview-2611",
		"Llama 5 405B Instruct Preview (November 2026 snapshot)",
		"chat",
	),
	mockCatalogModel("openrouter", "minimax/minimax-m3", "MiniMax M3", "chat"),
	mockCatalogModel(
		"bedrock",
		"us.anthropic.claude-opus-5-5-v1:0",
		"Claude Opus 5.5 (Bedrock us-east-1)",
		"chat",
	),
	mockCatalogModel(
		"vertex",
		"gemini-4-carbon-001",
		"Gemini 4 Carbon (Vertex)",
		"chat",
	),
	mockCatalogModel("ollama", "qwen3-coder:32b", "Qwen3 Coder 32B", "chat"),
	mockCatalogModel(
		"lmstudio",
		"deepseek-r3-distill-qwen-14b",
		"DeepSeek R3 Distill Qwen 14B",
		"chat",
	),
	mockCatalogModel("web", "exa", "Exa", "search"),
	mockCatalogModel(
		"openai",
		"text-embedding-3-small",
		"Text Embedding 3 Small",
		"embedding",
	),
];

/** 切模型后会话状态里的可选档位（同 omp：off 加目录里的档位；不推理的模型为空）；目录里没有的模型保持原值。 */
function mockThinkingCaps(provider: string, id: string): Partial<SessionState> {
	const m = MOCK_CATALOG_MODELS.find(
		(x) => x.provider === provider && x.id === id,
	);
	if (!m) return {};
	return {
		availableThinkingLevels: (m.reasoning
			? ["off", ...(m.thinking ?? [])]
			: []) as SessionState["availableThinkingLevels"],
	};
}

/** mock 的 cycleOrder（同 `get_settings`）。 */
const MOCK_CYCLE = ["Hyacinthia", "Nahida", "Mare", "Cyrene", "Arianna"];

/** 各 role 的配置值（`modelRoles.<role>`，同 `get_model_roles` 的 `model`）：default 用 @ 引用 Cyrene，writer 是裸 id。 */
const MOCK_ROLE_SELECTORS: Record<string, string> = {
	default: "@Cyrene",
	smol: "anthropic/claude-sonnet-5:medium",
	slow: "openai/gpt-6.1-sol:high",
	commit: "openai/gpt-6.1-sol:medium",
	web: "openai-codex/gpt-6-astra",
	Hyacinthia: "anthropic/claude-fable-5-2:high",
	Nahida: "google/gemini-4-carbon:high",
	Mare: "openai/gpt-6.1-sol:high",
	Cyrene: "anthropic/claude-opus-5-5:high",
	Arianna: "deepseek/deepseek-flash:max",
	writer: "gemini-4-carbon:high",
};

/** 一次按 role 或手动的模型选择：模型、role 预设的思考级别、别名目标。 */
interface MockRolePick {
	model: (typeof MOCK_ROLE_MODELS)[number];
	level?: string;
	alias?: string;
}

/**
 * 按 role 解析模型（`oryn_select_model{role}` 用，同 Core 的 `resolveRoleModelWithThinking` 的静态子集）：
 * `@<role>` 只跟一跳并记为别名；`provider/id:level` 或裸 id 在 MOCK_ROLE_MODELS 里查。
 */
function resolveMockRole(role: string): MockRolePick | undefined {
	if (!Object.hasOwn(MOCK_ROLE_SELECTORS, role)) return undefined;
	const raw = MOCK_ROLE_SELECTORS[role];
	if (!raw) return undefined;
	const target = raw.startsWith("@") ? raw.slice(1).split(":")[0] : undefined;
	const value = target ? MOCK_ROLE_SELECTORS[target] : raw;
	const m = value?.match(/^(?:([^/]+)\/)?(.+?)(?::(\w+))?$/);
	const model = m
		? MOCK_ROLE_MODELS.find(
				(x) => x.id === m[2] && (!m[1] || x.provider === m[1]),
			)
		: undefined;
	if (!model) return undefined;
	return { model, level: m?.[3], ...(target ? { alias: target } : {}) };
}

/** 卡片和普通菜单用同一套角色、模型表，区分参数错误和确实没有可用模型。 */
function resolveMockSelection({
	role,
	provider,
	modelId,
}: Json):
	| { pick: MockRolePick; role?: string }
	| { code: "invalid_request" | "model_unavailable"; error: string } {
	if (
		typeof role === "string" &&
		role.trim() &&
		provider === undefined &&
		modelId === undefined
	) {
		const pick = resolveMockRole(role);
		return pick
			? { pick, role }
			: {
					code: "model_unavailable",
					error: `Role has no available model: ${role}`,
				};
	}
	if (
		role === undefined &&
		typeof provider === "string" &&
		provider.trim() &&
		typeof modelId === "string" &&
		modelId.trim()
	) {
		const model = MOCK_ROLE_MODELS.find(
			(m) => m.provider === provider && m.id === modelId,
		);
		return model
			? { pick: { model } }
			: {
					code: "model_unavailable",
					error: `Model not found: ${provider}/${modelId}`,
				};
	}
	return {
		code: "invalid_request",
		error:
			role === undefined && (provider || modelId)
				? "provider and modelId must be given together"
				: "oryn_select_model requires either role or provider+modelId",
	};
}

/**
 * 分享里 role 的不透明键（同 orynd `roleKey` 的用途：每个分享各不相同、不可反推）。mock 没有同步 sha256，
 * 用两路 32 位 FNV 拼成 16 位十六进制；只需「同分享同 role 稳定、不同分享不同」。
 */
function roleKey(shareId: string, role: string): string {
	let a = 0x811c9dc5;
	let b = 0x9747b28c;
	for (const ch of `${shareId}\u0000${role}`) {
		const c = ch.codePointAt(0) ?? 0;
		a = Math.imul(a ^ c, 0x01000193) >>> 0;
		b = Math.imul(b ^ c, 0x5bd1e995) >>> 0;
	}
	return a.toString(16).padStart(8, "0") + b.toString(16).padStart(8, "0");
}

/** omp 的保留 role（`model_change.role` 里不是 role id 的取值）：匿名面上原样保留。 */
const RESERVED_ROLES: Record<string, true> = {
	default: true,
	fallback: true,
	prewalk: true,
	temporary: true,
};

/** 名字与 role id 里不得出现的控制字符（同 orynd 的 `unicode.IsControl` 校验的 ASCII 部分）。 */
// biome-ignore lint/suspicious/noControlCharactersInRegex: 正是要匹配控制字符
const CONTROL_CHARS = /[\u0000-\u001f\u007f]/;

/** Core 打包的内置 agent（固定顺序，同 orynd `agentcfg.BundledAgents`）；默认字形表正好按这个顺序列出。 */
const BUNDLED_AGENTS = Object.keys(AGENT_DEFAULT_GLYPHS);

/** 名字：去首尾空白，空 = 未设置；超过 40 个字符或含控制字符 → 错误文案。 */
function identityName(raw: unknown): { name?: string; error?: string } {
	const name = typeof raw === "string" ? raw.trim() : "";
	if (!name) return {};
	if ([...name].length > 40 || CONTROL_CHARS.test(name))
		return { error: "name 须是 1–40 个字符且不含控制字符" };
	return { name };
}

/** 头像两字段的校验（同 orynd `validAvatar`）；通过时返回清洗后的值。 */
function avatarFields(
	b: Schemas["AvatarIdentity"],
): { avatar: Schemas["AvatarIdentity"] } | { error: Response } {
	const avatarIcon = b.avatarIcon?.trim() || undefined;
	const avatarImage = b.avatarImage || undefined;
	if (avatarIcon && avatarImage)
		return {
			error: json(
				{
					code: "invalid_request",
					message: "avatarIcon 与 avatarImage 至多给一个",
				},
				400,
			),
		};
	if (avatarImage && !/^data:image\/(png|webp|jpeg);base64,/.test(avatarImage))
		return {
			error: json(
				{ code: "invalid_request", message: "avatarImage 格式无效" },
				400,
			),
		};
	if (avatarImage && avatarImage.length > 128 << 10)
		return {
			error: json(
				{ code: "too_large", message: "avatarImage 超过 128KiB" },
				413,
			),
		};
	return { avatar: { avatarIcon, avatarImage } };
}

/** Bot 头衔、工作内容与 persona：去首尾空白，空 = 未设置；头衔 ≤80 个字符、不含控制字符；
 * 工作内容与 persona 各 ≤30000 个字符（超过 → 413），只允许换行与制表符这两种控制字符。 */
function botProfile(
	b: Schemas["AssistantIdentity"],
): { profile: Schemas["AssistantIdentity"] } | { error: Response } {
	const title = typeof b.title === "string" ? b.title.trim() : "";
	if ([...title].length > 80 || CONTROL_CHARS.test(title))
		return {
			error: json(
				{
					code: "invalid_request",
					message: "title 须不超过 80 个字符且不含控制字符",
				},
				400,
			),
		};
	const profile: Schemas["AssistantIdentity"] = {};
	if (title) profile.title = title;
	for (const key of ["duties", "persona"] as const) {
		const raw = b[key];
		const text = typeof raw === "string" ? raw.trim() : "";
		if (!text) continue;
		if (text.length > 30000 && runeCount(text) > 30000)
			return {
				error: json(
					{ code: "too_large", message: `${key} 超过 30000 个字符` },
					413,
				),
			};
		if (/(?![\n\t])\p{Cc}/u.test(text))
			return {
				error: json(
					{ code: "invalid_request", message: `${key} 含控制字符` },
					400,
				),
			};
		profile[key] = text;
	}
	return { profile };
}

/** 整份 Bot 身份的校验与清洗（名字、头衔、工作内容、persona、头像；同 orynd，`settings/assistant-identity` 与 `bots/*` 共用）。 */
function botIdentity(
	b: Schemas["AssistantIdentity"],
): { identity: Schemas["AssistantIdentity"] } | { error: Response } {
	const name = identityName(b.name);
	if (name.error)
		return {
			error: json({ code: "invalid_request", message: name.error }, 400),
		};
	const bot = botProfile(b);
	if ("error" in bot) return bot;
	const av = avatarFields(b.avatarCharacter ? { avatarIcon: b.avatarIcon } : b);
	if ("error" in av) return av;
	if (b.avatarCharacter && av.avatar.avatarIcon)
		return {
			error: json(
				{
					code: "invalid_request",
					message: "avatarIcon 与 avatarCharacter 至多给一个",
				},
				400,
			),
		};
	return {
		identity: {
			...(b.avatarCharacter ? { avatarCharacter: b.avatarCharacter } : {}),
			...(name.name ? { name: name.name } : {}),
			...bot.profile,
			...av.avatar,
		},
	};
}

interface MockTerm {
	info: RpcTerminalInfo;
	data: string;
	seq: number;
	line: string;
	/** 正在执行的命令被 ^C 中断。 */
	aborted: boolean;
	/** `kind:"command"` 终端的输入回调（pty 命令等待作答）。 */
	onInput?: (data: string) => void;
}

function json(body: unknown, status = 200): Response {
	return new Response(body === undefined ? null : JSON.stringify(body), {
		status,
		headers: { "Content-Type": "application/json" },
	});
}

// 主线程工作区的 demo.sqlite：超过两页，含带空格的列名、NULL 和 BLOB 展示值。
const sqliteSamples: {
	name: string;
	columns: Schemas["SQLiteColumn"][];
	rows: Schemas["SQLiteRows"]["rows"];
}[] = [
	{
		name: "events",
		columns: [
			{ name: "id", type: "INTEGER", notNull: true, primaryKey: 1 },
			{ name: "event name", type: "TEXT", notNull: true, primaryKey: 0 },
			{ name: "payload", type: "BLOB", notNull: false, primaryKey: 0 },
		],
		rows: Array.from({ length: 237 }, (_, i) => [
			String(i + 1),
			`Event ${String(i + 1).padStart(3, "0")}`,
			i % 3 === 0 ? "<BLOB 128 字节>" : null,
		]),
	},
	{
		name: "projects",
		columns: [
			{ name: "id", type: "INTEGER", notNull: true, primaryKey: 1 },
			{ name: "name", type: "TEXT", notNull: true, primaryKey: 0 },
			{ name: "note", type: "TEXT", notNull: false, primaryKey: 0 },
		],
		// 空串与 NULL 各一行：界面上要能分清
		rows: [
			["1", "Oryn", ""],
			["2", "Oryn Core", null],
		],
	},
];

function mockSQLite(op: string, q: URLSearchParams): Response {
	const invalid = (message: string) =>
		json({ code: "invalid_request", message }, 400);
	const path = q.get("path");
	if (!path) return invalid("缺少 path");
	if (q.has("root") && q.has("mount")) return invalid("root 与 mount 互斥");
	if (path.split("/").includes(".."))
		return json({ code: "invalid_path", message: "路径不能包含 .." }, 400);
	if (op === "tables")
		return json({
			tables: sqliteSamples.map((t) => t.name),
		} satisfies Schemas["SQLiteTables"]);
	const name = q.get("table");
	if (!name) return invalid("缺少 table");
	const table = sqliteSamples.find((t) => t.name === name);
	if (!table) return json({ code: "table_not_found", message: name }, 404);
	if (op === "schema")
		return json({ columns: table.columns } satisfies Schemas["SQLiteSchema"]);

	const limit = Number(q.get("limit") ?? 100);
	const offset = Number(q.get("offset") ?? 0);
	if (
		!Number.isInteger(limit) ||
		limit < 1 ||
		limit > 500 ||
		!Number.isSafeInteger(offset) ||
		offset < 0
	)
		return invalid("分页参数无效");
	const columns = table.columns.map((c) => c.name);
	let rows = table.rows;
	const order = q.get("order");
	if (order !== null) {
		const match = /^(.+) (asc|desc)$/i.exec(order);
		const index = match?.[1] ? columns.indexOf(match[1]) : -1;
		if (!match || index < 0) return invalid("排序列或方向无效");
		const direction = match[2]?.toLowerCase() === "desc" ? -1 : 1;
		const numeric = table.columns[index]?.type === "INTEGER";
		rows = rows.toSorted((a, b) => {
			const x = a[index] ?? null;
			const y = b[index] ?? null;
			if (x === y) return 0;
			if (x === null) return -direction;
			if (y === null) return direction;
			if (numeric) return direction * (Number(x) - Number(y));
			return x < y ? -direction : direction;
		});
	}
	return json({
		columns,
		rows: rows.slice(offset, offset + limit),
		hasMore: offset + limit < rows.length,
	} satisfies Schemas["SQLiteRows"]);
}

const OPS_HOUR = 3_600_000;

/** 控制面运维参数在 orynd.yaml 里的值（mock 取内建缺省）。 */
const OPS_YAML: Schemas["OpsSettings"] = {
	idle: {
		agentIdleMs: 5 * 60_000,
		userIdleMs: 20 * 60_000,
		stopAfterFrozenMs: 24 * OPS_HOUR,
		wakeOnFocus: true,
	},
	statsRetention: {
		samplesMs: 720 * OPS_HOUR,
		eventsMs: 8760 * OPS_HOUR,
		usageMs: 0,
	},
	repos: { maxMirrorGb: 0, minFreeGb: 0, maxLfsCacheGb: 0 },
	snapshots: { maxTotalGb: 40, maxSnapshotGb: 0 },
	workspace: {
		reclaimAfterMs: 168 * OPS_HOUR,
		reclaimNoticeMs: 72 * OPS_HOUR,
		archiveRetentionMs: 0,
		archiveMaxTotalGb: 200,
	},
};

/** 可覆盖的字段：JSON 路径（分组.字段）→ YAML 点路径（`overridden` 的元素），同 internal/opsconf 的键表。 */
const OPS_KEYS: Readonly<Record<string, string>> = {
	"idle.agentIdleMs": "idle.agent_idle",
	"idle.userIdleMs": "idle.user_idle",
	"idle.stopAfterFrozenMs": "idle.stop_after_frozen",
	"idle.wakeOnFocus": "idle.wake_on_focus",
	"statsRetention.samplesMs": "stats.retention.samples",
	"statsRetention.eventsMs": "stats.retention.events",
	"statsRetention.usageMs": "stats.retention.usage",
	"repos.maxMirrorGb": "repos.max_mirror_gb",
	"repos.minFreeGb": "repos.min_free_gb",
	"repos.maxLfsCacheGb": "repos.max_lfs_cache_gb",
	"snapshots.maxTotalGb": "snapshots.max_total_gb",
	"snapshots.maxSnapshotGb": "snapshots.max_snapshot_gb",
	"workspace.reclaimAfterMs": "workspace.reclaim_after",
	"workspace.reclaimNoticeMs": "workspace.reclaim_notice",
	"workspace.archiveRetentionMs": "workspace.archive_retention",
	"workspace.archiveMaxTotalGb": "workspace.archive_max_total_gb",
};

/** 托管仓库的克隆地址（同 orbs.HostedCloneURL；mock 的 public_url 是 https://oryn.example.com）。 */
function hostedCloneUrl(projectId: string): string {
	return `https://oryn.example.com/git/${projectId}.git`;
}

/** 项目 git 身份覆盖须两项同时给出（与服务端一致）；两项都为空串表示清除。 */
function badGitPair(name?: string, email?: string): Response | null {
	if (name === undefined && email === undefined) return null;
	const n = name?.trim() ?? "";
	const e = email?.trim() ?? "";
	if ((n === "" && e === "") || (n !== "" && e.includes("@"))) return null;
	return json(
		{
			code: "invalid_request",
			message: "gitAuthorName 与 gitAuthorEmail 须同时给出",
		},
		400,
	);
}

/** 进程排行：只展示进程名，受管服务随启停状态变化。 */
function procTop(orb: Orb, query: URLSearchParams): Response {
	const limits = query.getAll("limit");
	const sorts = query.getAll("sort");
	const raw = limits[0] ?? "10";
	const limit = /^[+-]?\d+$/.test(raw) ? BigInt(raw) : null;
	const sort = sorts[0] ?? "cpu";
	// 与控制面的查询绑定一致：拒绝重复参数、非整数和 int64 溢出。
	if (
		limits.length > 1 ||
		sorts.length > 1 ||
		limit === null ||
		BigInt.asIntN(64, limit) !== limit
	)
		return json({ code: "bad_request", message: "limit / sort" }, 400);
	if (limit <= 0 || (sort !== "cpu" && sort !== "rss"))
		return json({ code: "invalid_request", message: "limit / sort" }, 400);

	const processes: Schemas["OrbProcess"][] = [];
	const add = (
		pid: number,
		name: string,
		cpuPct: number,
		rssMiB: number,
		owner: Schemas["OrbProcessOwner"],
	) => {
		processes.push({
			pid,
			name,
			cpuPct,
			rssBytes: rssMiB * 1024 * 1024,
			owner,
		});
	};
	add(813, "orbd", 2, 16, { kind: "other" });
	const threadId = orb.threadIds[0];
	if (threadId) {
		add(808, "zsh", 2, 16, { kind: "terminal", threadId, terminalId: "t1" });
		add(815, "esbuild", 2, 160, {
			kind: "background",
			threadId,
			terminalId: "build",
		});
		add(1000, "omp", 112.5, 160, { kind: "agent", threadId });
	}
	for (const svc of orb.services ?? []) {
		if (svc.status === "running" && svc.pid)
			add(svc.pid, "bun", 8, 512, { kind: "service", serviceName: svc.name });
	}
	// 空闲的浏览器子进程使列表足够长，可体验不同的截取条数。
	for (let i = 0; i < 48; i++) {
		add(200 + i, "chromium", 0, 12, { kind: "other" });
	}
	processes.sort((a, b) => {
		const cpu = b.cpuPct - a.cpuPct;
		const rss = b.rssBytes - a.rssBytes;
		return (sort === "cpu" ? cpu || rss : rss || cpu) || a.pid - b.pid;
	});
	processes.length = Math.min(processes.length, Number(limit), 50);
	return json({ processes });
}

/** 预热 orb 数越界（0–3，M11a；与服务端一致回 400）。 */
function badWarmOrbs(n?: number): Response | null {
	if (n === undefined || (Number.isInteger(n) && n >= 0 && n <= 3)) return null;
	return json(
		{ code: "invalid_request", message: "warmOrbs 须在 0–3 之间" },
		400,
	);
}

/** 自定义选区快捷动作的校验与规整（同 internal/api/selection_actions.go）：不合法时返回错误说明。 */
function normalizeSelectionActions(
	input: unknown,
): Schemas["SelectionActions"] | string {
	const list = (input as { actions?: unknown } | null)?.actions;
	if (!Array.isArray(list)) return "actions 须为数组";
	if (list.length > 12) return "actions 至多 12 条";
	const seen = new Set<string>();
	const actions: Schemas["SelectionAction"][] = [];
	for (const [i, raw] of list.entries()) {
		const a = (raw ?? {}) as Partial<Schemas["SelectionAction"]>;
		const id = String(a.id ?? "");
		if (!/^[a-z0-9]{8}$/.test(id))
			return `actions[${i}].id 须为 8 位小写字母或数字`;
		if (seen.has(id)) return `actions[${i}].id 重复`;
		seen.add(id);
		const name = String(a.name ?? "").trim();
		if (name === "" || [...name].length > 24)
			return `actions[${i}].name 须为 1-24 个字符`;
		const prompt = String(a.prompt ?? "").trim();
		if (prompt === "" || [...prompt].length > 2000)
			return `actions[${i}].prompt 须为 1-2000 个字符`;
		actions.push({ id, name, prompt });
	}
	return { actions };
}

/** 搬迁未结束（M37）：`swap` 在且不在终态。 */
function swapRunning(orb: Orb | undefined): boolean {
	const stage = orb?.swap?.stage;
	return (
		stage !== undefined &&
		stage !== "done" &&
		stage !== "failed" &&
		stage !== "cancelled"
	);
}

function sleep(ms: number) {
	return new Promise((r) => setTimeout(r, ms));
}

/** 消息正文：字符串内容原样，块内容取各文本块按行拼接。 */
function mockMessageText(m: Json): string {
	const content = m.content;
	if (typeof content === "string") return content;
	if (!Array.isArray(content)) return "";
	return content
		.flatMap((b) =>
			b && typeof b === "object" && "text" in b ? [String(b.text)] : [],
		)
		.join("\n");
}

/** 模拟下载的正文；HTML 不解析消息里的标签或加载外部资源。 */
function renderThreadExport(entries: Entry[], format: "md" | "json" | "html") {
	if (format === "json") return JSON.stringify(entries);
	const html = format === "html";
	const escapeHtml = (s: string) =>
		s.replaceAll("&", "&amp;").replaceAll("<", "&lt;").replaceAll(">", "&gt;");
	const parts: string[] = [];
	// 只关联本次范围内的调用和结果。单独选中的结果也保留。
	const calls = new Map<string, number>();
	for (const e of entries) {
		const m = e.payload.message;
		if (e.type !== "message" || !isRecord(m)) continue;
		const text = mockMessageText(m);
		if (m.role === "toolResult") {
			const excerpt = text || JSON.stringify(m.details ?? m.content ?? "");
			const result = `<pre>结果：${escapeHtml(truncate(excerpt, 4000))}</pre>`;
			const at = typeof m.toolCallId === "string" && calls.get(m.toolCallId);
			if (typeof at === "number") parts[at] = result;
			else
				parts.push(
					`<details><summary>${escapeHtml(String(m.toolName ?? "工具"))}</summary>${result}</details>`,
				);
			continue;
		}
		if (m.role !== "user" && m.role !== "assistant") continue;
		if (text) {
			const role = m.role === "user" ? "用户" : "助手";
			parts.push(
				html
					? `<h2>${role}</h2><p>${escapeHtml(text)}</p>`
					: `## ${role}\n\n${text}`,
			);
		}
		if (m.role !== "assistant" || !Array.isArray(m.content)) continue;
		for (const block of m.content) {
			if (!isRecord(block) || block.type !== "toolCall") continue;
			const name = normalizeWs(String(block.name ?? "工具"));
			const args = JSON.stringify(block.arguments ?? {}, null, 2);
			parts.push(
				`<details><summary>${escapeHtml(name)}</summary><pre>参数：${escapeHtml(args)}</pre>`,
			);
			if (typeof block.id === "string") calls.set(block.id, parts.length);
			parts.push("", "</details>");
		}
	}
	const body = parts.join("\n\n");
	return html
		? `<!doctype html><html><head><meta charset="utf-8"><style>body{font:16px/1.5 system-ui}p,pre{white-space:pre-wrap}</style></head><body>${body}</body></html>`
		: body;
}

/** 同 orynd（internal/threads/activity.go）：工具调用的意图，缺省时取 path / pattern / command，再缺省取工具名。 */
function toolActivity(name: string, args: unknown, intent?: unknown): string {
	const a = (args && typeof args === "object" ? args : {}) as Json;
	const pick = (...keys: string[]) =>
		[intent, ...keys.map((k) => a[k])]
			.map((v) => (typeof v === "string" ? v.replace(/\s+/g, " ").trim() : ""))
			.find(Boolean);
	const v = pick("i", "intent", "path", "pattern", "command") || name;
	return v.length > 120 ? `${v.slice(0, 119)}…` : v;
}

/** 帧里的线程活动：tool_execution_start，或 message_update 的 toolcall_end（带完整 toolCall）。 */
function frameActivity(frame: Json): string | undefined {
	if (frame.type === "tool_execution_start")
		return toolActivity(String(frame.toolName), frame.args, frame.intent);
	const ev = frame.assistantMessageEvent as Json | undefined;
	if (frame.type !== "message_update" || ev?.type !== "toolcall_end") return;
	const call = ev.toolCall as Json | undefined;
	return call && toolActivity(String(call.name), call.arguments, call.intent);
}

/** 离开 working 的线程不带活动。 */
function settleActivity(t: Thread): Thread {
	if (t.state === "working" || t.activity === undefined) return t;
	const { activity: _, ...rest } = t;
	return rest;
}

/** 全局密钥（`GET secrets`；「能碰到什么」只取名字与方式）。 */
const GLOBAL_SECRETS: Schemas["SecretMeta"][] = [
	{
		name: "omp/models/anthropic/apiKey",
		mode: "proxy",
		createdAt: NOW,
		updatedAt: NOW - 3_600_000,
	},
	{
		name: "git/github.com/token",
		mode: "proxy",
		hosts: ["github.com"],
		createdAt: NOW,
		updatedAt: NOW - 86_400_000,
	},
	{
		name: "omp/models/mistral/apiKey",
		mode: "proxy",
		sentToOrb: "no_address",
		createdAt: NOW,
		updatedAt: NOW - 86_400_000,
	},
	{
		name: "omp/models/tavily/apiKey",
		mode: "proxy",
		sentToOrb: "search",
		createdAt: NOW,
		updatedAt: NOW - 86_400_000,
	},
	{
		name: "omp/models/amazon-bedrock/apiKey",
		mode: "proxy",
		sentToOrb: "signed",
		createdAt: NOW,
		updatedAt: NOW - 86_400_000,
	},
	{
		name: "NPM_TOKEN",
		mode: "env",
		createdAt: NOW,
		updatedAt: NOW - 2 * 86_400_000,
	},
];

export class MockServer {
	readonly threads = new Map<string, Thread>();
	readonly entries = new Map<string, Entry[]>();
	readonly states = new Map<string, SessionState>();
	readonly orbs = new Map<string, Orb>();
	/** runner（M11b）：列表、新建、删除；它们的常驻 orb 在 `orbs` 里（`kind: "runner"`）。 */
	readonly runners: Schemas["Runner"][] = fixtureRunners.map((r) => ({ ...r }));
	readonly pendingUi = new Map<string, Json[]>();
	readonly answeredUi = new Map<
		string,
		{ requestId: string; key?: string }[]
	>();
	/** setup / resume 运行记录（按 orb，新的在前）与日志。 */
	readonly setupRuns = new Map<string, Schemas["OrbSetupRun"][]>();
	private readonly keptCode = new MockKeptCode();
	private readonly usage = new MockUsage();
	private readonly configCopies = new MockConfigCopies(MAIN_THREAD);
	readonly setupLogs = new Map<string, string>(Object.entries(setupLogs));
	/** 受管服务日志（服务名 → 文本）。 */
	readonly serviceLogs = new Map<string, string>(Object.entries(serviceLogs));
	readonly planProposals = new Map<string, Json>();
	/** 受理了、还没写给 agent 的消息（按线程）。 */
	readonly waiting = new Map<string, Schemas["WaitingMessage"][]>();
	/** 最近一次非空的输入框预测（同控制面缓存，进 `thread.snapshot` 的 `agent.composerPrediction`）。 */
	readonly predictions = new Map<string, string[]>();
	/** 快照 `agent.live` 里的在途帧（按线程）。 */
	readonly liveFrames = new Map<string, Json[]>();
	/** 正在跑的回合（按线程；同 orynd 的 runturn.go）。 */
	readonly turns = new Map<string, Schemas["RunningTurn"]>();
	private turnSeq = 0;
	/** 首次订阅（afterSeq=0）时按位置插在条目之间投递的帧（按线程）。 */
	readonly replayFrames = new Map<
		string,
		{ afterSeq: number; frame: Json }[]
	>();
	readonly projects: Project[] = fixtureProjects.map((p) => ({ ...p }));
	/** 项目快照（M11a），按项目 id。 */
	readonly snapshots = new Map<string, Schemas["ProjectSnapshot"][]>(
		Object.entries(projectSnapshots).map(([k, v]) => [
			k,
			v.map((s) => ({ ...s })),
		]),
	);
	/** 项目级密钥与环境变量（M24 阶段 ④），按项目 id；保密条目不存值。 */
	readonly projectSecrets = new Map<string, Schemas["ProjectSecret"][]>(
		Object.entries(projectSecrets).map(([k, v]) => [
			k,
			v.map((s) => ({ ...s })),
		]),
	);
	/** Passkey 管理与恢复码。 */
	readonly passkeys = new MockPasskeys();
	/** 访问令牌管理与审计（M38）。 */
	readonly accessTokens = new MockAccessTokens({
		projects: () => this.projects,
	});
	/** 对话密钥（`@s:`）。 */
	readonly chatSecrets = new MockChatSecrets({
		projects: () => this.projects,
		threadProject: (id) => {
			const t = this.threads.get(id);
			return t ? (t.projectId ?? null) : undefined;
		},
	});
	/** 浏览器 Profile 与 orb 桌面（M8）。 */
	readonly desktop = new MockDesktop({
		orbs: this.orbs,
		setOrb: (orb) => this.setOrb(orb),
		projects: () => this.projects,
		threadTitle: (id) => this.threads.get(id)?.title,
	});
	/** 全局助手文件库（M13）。 */
	readonly library = new MockLibrary(this.threads);
	/** Artifacts（M14）：列表、详情、版本、帧与观看者。 */
	readonly artifacts = new MockArtifacts(this.threads, {
		changed: () => this.broadcast({ type: "artifacts.changed" }),
	});
	/** 全局助手设置、MCP 列表与助手的电脑（M19）。 */
	readonly assistant = new MockAssistant({
		orbs: this.orbs,
		setOrb: (orb) => this.setOrb(orb),
		desktop: () => this.desktop.computerDesktop(),
		mcpOAuthStatus: (key) => this.mcpOAuth.status(key),
		botState: (id): "ok" | "archived" | undefined => this.bots.state(id),
	});
	/** Antigravity 订阅模型供应商（M50）：状态、选项、安装、登录与额度。 */
	readonly antigravity = new MockAntigravity();
	readonly providerLogins = new MockProviderLogins();
	readonly relayQuotas = new MockRelayQuotas();
	private catalogModels(): Schemas["CatalogModel"][] {
		return this.relayQuotas.catalog(
			this.providerLogins.catalog(MOCK_CATALOG_MODELS),
		);
	}
	readonly payments = new MockPayments();
	/** 1Password 代填登录：`op` CLI 状态、连接账号、断开与安装。 */
	readonly onePassword = new MockOnePassword();
	/** MCP 授权（M43）：OAuth 服务器列表、授权、断开、登记客户端与新增 MCP 条目。 */
	readonly mcpOAuth = new MockMcpOAuth({
		projectExists: (id) => this.projects.some((x) => x.id === id),
	});
	/** 守门人（M42）：设置、工具表与判定预览、审查记录、近 7 天统计。 */
	readonly gate = new MockGate({
		disabledServers: () => this.assistant.settings.disabledMcpServers,
		researchTools: () =>
			this.assistant.research.enabled && this.assistant.research.mcp
				? this.assistant.research.mcpTools
				: {},
		changed: () => this.broadcast({ type: "assistant.gate.changed" }),
	});
	/** Space、助手对话、定时、操作记录与协调宿主状态（M9）。 */
	readonly automation = new MockAutomation({
		threads: this.threads,
		addThread: (t) => this.addThread(t),
		upsertThread: (t) => this.upsertThread(t),
		removeThread: (id) => {
			this.threads.delete(id);
			this.broadcast({
				type: "index.patch",
				upsert: [],
				remove: [id],
				rev: ++this.rev,
			});
		},
		schedulesChanged: (scheduleId) =>
			this.broadcast({ type: "schedules.changed", scheduleId }),
		spaceNotesChanged: (spaceId) =>
			this.broadcast({ type: "space_notes.changed", spaceId }),
		botState: (id) => this.bots.state(id),
	});
	/** 输入框常用语与习惯（M47）：主人发的消息经 `learn` 增量学习。 */
	readonly composer = new MockComposer({
		threads: this.threads,
		broadcast: (msg) => this.broadcast(msg),
	});
	/** 多 Bot（M44）：主 Bot 的身份、备忘与技能就是全局助手那一份。 */
	readonly bots: MockBots = new MockBots({
		threads: this.threads,
		addThread: (t) => this.addThread(t),
		upsertThread: (t) => this.upsertThread(t),
		broadcast: (msg) => this.broadcast(msg),
		primaryIdentity: () => this.shownAssistant(),
		setPrimaryIdentity: (v) => {
			this.assistantIdentity = v;
		},
		validIdentity: (b) => {
			const v = botIdentity(b);
			const id = "error" in v ? undefined : v.identity.avatarCharacter;
			if ("error" in v || !id?.startsWith("chr_")) return v;
			const look = this.characters.wearable(id);
			return look
				? { identity: { ...v.identity, ...look } }
				: {
						error: json(
							{ code: "character_gone", message: "没有这个角色，或已删除" },
							400,
						),
					};
		},
		primaryNotes: () => this.assistant.notes,
		setPrimaryNotes: (v) => {
			this.assistant.notes = v;
		},
		handleSkills: (req, name, m, versions) =>
			this.assistant.handleSkills(req, name, m, versions),
		primarySkills: () => this.assistant.skills,
		computers: this.assistant,
		setScreenProfile: (orbId, screen, profileId, mode) =>
			this.desktop.setProfile(orbId, screen, profileId, mode),
		botArchived: (botId, archived) => this.rooms.botArchived(botId, archived),
		generalModel: () => this.assistant.settings.model,
		hasModel: (ref) =>
			this.providerLogins
				.catalog(MOCK_CATALOG_MODELS)
				.some((c) => c.provider === ref.provider && c.id === ref.id),
		globalAdvisor: () => {
			const cfg: unknown = readConfigDoc(this.files["config.yml"] ?? "").toJS();
			const get = (o: unknown, k: string): unknown =>
				o && typeof o === "object"
					? (o as Record<string, unknown>)[k]
					: undefined;
			const roles = get(cfg, "modelRoles");
			const role = (r: string) => {
				const v = get(roles, r);
				return Array.isArray(v) ? v.join(", ") : typeof v === "string" ? v : "";
			};
			const model = role("advisor") || role("slow");
			return {
				enabled: get(get(cfg, "advisor"), "enabled") === true,
				...(model ? { model } : {}),
			};
		},
		reach: {
			globals: (): ReachGlobals => ({
				web: this.assistant.settings.webAccess,
				customPrompt: Boolean(this.assistant.settings.systemPrompt?.trim()),
				mcp: (botId) =>
					MOCK_MCP_SERVERS.map((s) => ({
						name: s.name,
						enabled: !this.assistant.settings.disabledMcpServers.includes(
							s.name,
						),
						usable: s.usable,
						untrusted: this.gate.settings.untrustedServers.includes(s.name),
						...this.assistant.mcpReach(botId, s.name),
					})),
				gate: this.gate.settings,
				github: this.github.status,
				ssh: this.ssh.globalHosts(),
				secrets: GLOBAL_SECRETS,
			}),
			profile: (id) => this.desktop.profiles.find((p) => p.id === id),
		},
		demo: {
			start: (orbId, screen) => this.desktop.demoStart(orbId, screen),
			stop: (orbId, screen) => this.desktop.demoStop(orbId, screen),
			save: (threadId, name, size) =>
				this.library.putDemo(threadId, name, size),
		},
	}); /** 角色库：自己做的会动的角色。 */
	readonly characters: MockCharacters = new MockCharacters(this.bots);

	/** Bot 模板与导入导出（M47）：Bot 的增改经 `MockBots`，例程经定时的 `POST schedules`。 */
	readonly botImport = new MockBotImport({
		activeBots: () => this.bots.activeBots(),
		bot: (id) => this.bots.find(id),
		createBot: (identity, notes, onboarding) =>
			this.bots.importCreate(identity, notes, onboarding),
		writeSkill: (botId, name, description, content) =>
			this.bots.importSkill(botId, name, description, content),
		exportData: (id) => this.bots.exportData(id),
		createSchedule: async (input) => {
			const url = new URL("http://mock/api/v1/schedules");
			const res = await this.automation.handle(
				new Request(url, { method: "POST", body: JSON.stringify(input) }),
				"schedules",
				"POST",
				url,
			);
			return res ?? json({ code: "not_found", message: "schedules" }, 404);
		},
		botSchedules: (botId) =>
			this.automation.schedules.filter((s) => s.botId === botId),
	});
	/** 群聊房间（M46）：房间、成员、行与已读；主人发言后 mock 成员稍后回帖。 */
	readonly rooms = new MockRooms({
		broadcast: (msg) => this.broadcast(msg),
		botState: (id) => this.bots.state(id),
		botName: (id) => this.bots.name(id),
	});
	/** SSH 主机与网关（M18）。 */
	readonly ssh = new MockSsh({
		changed: () => this.broadcast({ type: "ssh.changed" }),
		threads: this.threads,
		orbs: this.orbs,
	});
	/** Space 协调者的提问卡。 */
	readonly ownerQuestions = new MockOwnerQuestions((threadId) =>
		this.broadcast({ type: "owner_questions.changed", threadId }),
	);
	/** 项目待办。 */
	readonly projectTodos = new MockProjectTodos({
		changed: (projectId) =>
			this.broadcast({ type: "project_todos.changed", projectId }),
		projects: () => this.projects,
		threads: this.threads,
	});
	/** 项目关联（M53）：两端项目各推一条 `project_links.changed`。 */
	readonly projectLinks = new MockProjectLinks({
		changed: (projectId) =>
			this.broadcast({ type: "project_links.changed", projectId }),
		projects: () => this.projects,
	});
	/** 项目仓库镜像（M24）。 */
	readonly repo = new MockRepo({
		changed: (projectId) =>
			this.broadcast({ type: "project_repo.changed", projectId }),
		projects: () => this.projects,
		threads: this.threads,
	});
	/** Boxes（M23）：box 的常驻 orb 由它放进 `orbs`。 */
	readonly boxes = new MockBoxes({
		changed: () => this.broadcast({ type: "boxes.changed" }),
		threads: this.threads,
		orbs: this.orbs,
		orbChanged: (orb) => this.broadcast({ type: "orb", orb }),
		serviceLogs: this.serviceLogs,
	});
	/** Agent 沙箱（M30）：线程信息页的「沙箱」区块。 */
	readonly sandboxes = new MockSandboxes({
		changed: (threadId) =>
			this.broadcast({ type: "sandboxes.changed", threadId }),
	});
	/** 子 agent 演示（T41）：提示词含「子代理」。 */
	readonly subagents = new MockSubagents((threadId, frame) =>
		this.frame(threadId, frame),
	);
	/** GitHub 集成（M14）。 */
	readonly github = new MockGitHub({
		changed: () => this.broadcast({ type: "github.changed" }),
		threads: this.threads,
		upsertThread: (t) => this.upsertThread(t),
		projects: () => this.projects,
		startThread: (t, prompt) => {
			this.addThread(t);
			this.appendEntry(t.id, {
				role: "user",
				content: prompt,
				timestamp: Date.now(),
			});
		},
		botState: (id) => this.bots.state(id),
	});
	/** 巡视与建议（M49）：建议并进 attention 的「接下来」，开始时往该 Bot 主线追加自动消息。 */
	readonly patrol = new MockPatrol({
		threads: this.threads,
		botState: (id) => this.bots.state(id),
		schedules: () => this.automation.schedules,
		appendAuto: (threadId, text) =>
			this.appendEntry(threadId, {
				role: "user",
				content: text,
				timestamp: Date.now(),
			}),
		broadcast: (msg) => this.broadcast(msg),
	});
	/** 每日回顾（M54）：设置与运行记录，变化时推 `attention.changed`。 */
	readonly recap = new MockRecap({
		botState: (id) => this.bots.state(id),
		broadcast: (msg) => this.broadcast(msg),
	});
	/** 备忘旧版与私有工作日志（M49）。 */
	readonly botMemory = new MockBotMemory({
		botState: (id) => this.bots.state(id),
		notes: (id) => this.bots.notesOf(id),
		setNotes: (id, text) => this.bots.setNotes(id, text),
	});
	/** 跨 Bot「等你的」与「接下来」（M48）：广播经 `observe` 节流重算，变了推 `attention.changed`。 */
	readonly attention = new MockAttention({
		threads: this.threads,
		pendingUi: this.pendingUi,
		botState: (id) => this.bots.state(id),
		schedules: () => this.automation.schedules,
		triggers: this.github.triggers,
		projects: () => this.projects,
		topics: () => this.assistant.topics,
		broadcast: (msg) => this.broadcast(msg),
		inputNote: openInputNote,
		suggestions: () => this.patrol.upcoming(),
	});
	/** 事项（M49）：写入后推 `work_items.changed`。 */
	readonly workItems = new MockWorkItems({
		threads: this.threads,
		pendingUi: this.pendingUi,
		schedules: () => this.automation.schedules,
		botState: (id) => this.bots.state(id),
		changed: (botId) => this.broadcast({ type: "work_items.changed", botId }),
	});
	/** 内置 Hindsight 记忆（M16）。 */
	readonly memory = new MockMemory({
		restart: (reason) => this.noteRestartReason(reason),
		threadTitle: (id) => this.threads.get(id)?.title,
	});
	/** 全局助手的主人记忆（M17）：以工程记忆已启用并配置为前提。 */
	readonly ownerMemory = new MockOwnerMemory({
		engineeringReady: () => this.memory.ready(),
		thread: (id) => this.threads.get(id),
		projectName: (id) => this.projects.find((x) => x.id === id)?.name,
	});
	gitIdentity: Schemas["GitIdentity"] | undefined = {
		name: "Oryn Owner",
		email: "owner@oryn.example",
	};
	/** 全局 agent 身份（名字 + 头像，内存态）；都缺省 = 默认品牌标、不显示名字。 */
	agentIdentity: Schemas["AgentIdentity"] = {};
	/** 全局助手（主 Bot）身份（原始值；缺省时客户端显示「全局助手」与 sparkle，不跟随 agent）；另有头衔、工作内容与 persona。 */
	assistantIdentity: Schemas["AssistantIdentity"] = {};
	/** 读出来的主 Bot 身份：没设过头像时补上缺省角色（同 orynd）。 */
	private shownAssistant(): Schemas["AssistantIdentity"] {
		const v = this.assistantIdentity;
		return v.avatarIcon || v.avatarImage || v.avatarCharacter
			? v
			: { ...v, avatarCharacter: PRIMARY_CHARACTER };
	}
	/** 用户头像（内存态）；默认给一个 emoji，截图里能看到效果。 */
	userIdentity: Schemas["AvatarIdentity"] = { avatarIcon: "🦊" };
	/** 模型目录的读取时间；`?refresh=true` 时更新。 */
	catalogFetchedAt = Date.now();
	/** 暂存的回答。 */
	readonly heldAnswers = new MockHeldAnswers({
		changed: (answer) =>
			this.broadcast({ type: "held_answer.changed", answer }),
		target: (b) => this.heldTarget(b),
		deliver: async (b) => {
			const post = (path: string, body: unknown) =>
				this.handleFetch(
					new Request(new URL(`/api/v1/${path}`, location.origin), {
						method: "POST",
						body: JSON.stringify(body),
					}),
				);
			if (b.question)
				await post(`owner-questions/${b.question.id}/answer`, b.question);
			else if (b.notification)
				await post(`notifications/${b.notification.id}/answer`, b.notification);
			else if (b.ui)
				this.resolveUi(b.ui.threadId, b.ui.response as Json, b.key);
		},
	});
	/** role 头像（`role_avatars`）：行存在 = 设了头像。 */
	roleAvatars: Record<string, Schemas["AvatarIdentity"]> = {
		...MOCK_ROLE_AVATARS,
	};
	/** 做完的活。 */
	readonly threadResults = new MockThreadResults(this.threads, {
		addSpace: (s) => this.automation.spaces.push(s),
		setFace: (role, face) => {
			this.roleAvatars[role] = face;
		},
		changed: (threadId) =>
			this.broadcast({ type: "thread_result.changed", threadId }),
	});
	/** 子 agent 头像（`agent_avatars`）：行存在 = 设了头像。 */
	agentAvatars: Record<string, Schemas["AvatarIdentity"]> = {};
	/** 新对话输入框偏好（`owner.new_thread_target`）。 */
	composerPrefs: Schemas["ComposerPrefs"] = { defaultTarget: "role" };
	/** 全局语言设置（`owner.language`）。 */
	languageSettings: Schemas["LanguageSettings"] = { language: "zh-CN" };
	/** 接收方清单与助手联网的同意（`owner.ai_consent_*`）：默认已同意联网，与升级前同意过全部接收方的主人一致。 */
	aiConsent: Schemas["AiDataConsent"] = {
		recipients: [
			{
				id: "model:anthropic@api.anthropic.com",
				name: "Anthropic",
				host: "api.anthropic.com",
				purposes: ["chat"],
			},
			{ id: "web:public", name: "Web", purposes: ["web"] },
		],
		consentedAt: Date.now(),
		consentedRecipientIds: ["model:anthropic@api.anthropic.com", "web:public"],
		required: false,
	};
	/** 健康数据的同意与同步状态（M57）。 */
	healthSettings: Schemas["HealthSettings"] = {
		consentedAt: null,
		lastSyncAt: null,
		metrics: [],
	};
	/** 生成式 UI 总开关（`owner.generative_ui`，M33）。 */
	generativeUiSettings: Schemas["GenerativeUISettings"] = { enabled: true };
	/** agent 崩溃后自动续跑（`owner.agent_auto_resume`，issue #9）。 */
	agentAutoResumeSettings: Schemas["AgentAutoResumeSettings"] = {
		enabled: true,
	};
	private quotaRecoverySettings: Schemas["QuotaRecoverySettings"] = {
		enabled: false,
	};
	/** 控制面运维参数的覆盖：JSON 路径（分组.字段）→ 值与写入时间。 */
	opsOverrides = new Map<string, { value: number | boolean; at: number }>();
	/** 自定义选区快捷动作（`owner.selection_actions`，M22）。 */
	selectionActions: Schemas["SelectionActions"] = { actions: [] };
	/** config.yml 解析失败的原因（模拟 `configError`）。 */
	roleConfigError: string | undefined;
	/** 旧 Core 的线程：不认识 `oryn_*` 命令（应答 `Unknown command`），也不写来源记录。 */
	readonly legacyThreads = new Set<string>([M96_IDS.legacyThread]);
	readonly queues = new Map<
		string,
		{ steering: string[]; followUp: string[] }
	>();
	/** 写作块改稿（C5）：threadId → `entryId/block` → 最新改稿。 */
	private readonly drafts = new Map<
		string,
		Map<string, Schemas["ThreadDraft"]>
	>();
	/** 输入框草稿（跨设备同步）：threadId → 主草稿与冲突副本。不模拟发送认领（单设备开发用）。 */
	private readonly composerDrafts = new Map<
		string,
		Omit<Schemas["ComposerDraft"], "withheld">
	>();
	/** 不可发送的附件与图片来源（T28）。 */
	private readonly withheld = new WithheldModel();
	private readonly sockets = new Set<MockSocket>();
	private readonly subs = new Map<MockSocket, Set<string>>();
	/** 线程 → 正在等作答的 ask 请求 id。 */
	private readonly askWaits = new Map<string, string>();
	private readonly waiters = new Map<string, (value: Json) => void>();
	private rev = 1;
	private idSeq = 100;
	/** btw 旁路提问的话题记录（按线程）；验收脚本经 `__orynMock.btwRecords` 读发出去的问题。 */
	readonly btwRecords = new Map<string, RpcBtwHistoryRecord[]>();
	/** loop 开场的线程 → `/loop` 参数原文（同 Core 受理 set_loop_mode{enabled:true, args}；mock 不解析次数 / 条件） */
	readonly loopStarts = new Map<string, string>();
	/** 每线程至多一个在答的 btw：逐段推送回答的计时器 */
	private readonly asides = new Map<string, Schemas["ThreadAside"][]>();
	private readonly reviews = new MockReviews({
		thread: (id) => this.threads.get(id),
		upsert: (t) => this.upsertThread(t),
		send: (id, text) => void this.runPrompt(id, text),
		ask: async (id, req) => {
			this.pendingUi.set(id, [...(this.pendingUi.get(id) ?? []), req]);
			this.frame(id, req);
			this.refreshThreadState(id);
			return this.waitFor(req.id);
		},
		withdraw: (id, reqId) => {
			this.pendingUi.set(
				id,
				(this.pendingUi.get(id) ?? []).filter((r) => r.id !== reqId),
			);
			this.broadcast(
				{ type: "ui.resolved", threadId: id, requestId: reqId },
				id,
			);
			this.waiters.delete(reqId);
			this.refreshThreadState(id);
		},
	});
	private readonly btwTimers = new Map<
		string,
		{ recordId: string; timer: ReturnType<typeof setInterval> }
	>();
	private btwSeq = 0;
	/**
	 * 各线程提示缓存的最后触达时刻（`get_session_stats` 的 `promptCache.touchedAt`）：首次取数时记为 28 秒前，
	 * 之后保持不变，页脚倒计时不会随每次取数回弹；5 分钟后照实变成「存活期已到」。
	 */
	readonly cacheTouchedAt = new Map<string, number>();
	/**
	 * 工具样例线程里一直在跑的后台任务 `bg_9`：第一次 `get_jobs` 起按时推输出帧（同 Core 的分离进度帧），
	 * 跑满几行后结束并追加交付；`oryn_cancel_job` 可提前停止。
	 */
	private zooJob: {
		status: "running" | "completed" | "cancelled";
		lines: string[];
		startTime: number;
		endTime?: number;
		timer?: ReturnType<typeof setInterval>;
	} = {
		status: "running",
		lines: [...ZOO_JOB_OUTPUT],
		startTime: NOW - 2 * 60_000,
	};
	private readonly terms = new Map<string, Map<string, MockTerm>>();
	private readonly termWatch = new Map<MockSocket, Set<string>>();
	private readonly termWindow = new Map<
		MockSocket,
		{ start: number; chars: number }
	>();
	private termSeq = 0;
	/** `switch_leaf` 移过的活动叶子（"" = 空分支，回退到了第一条消息之前）；没移过的线程以最后一条会话条目为叶子。 */
	private readonly leaves = new Map<string, string>();
	/** 消息附件（控制面副本）：id → 元数据与内容。 */
	readonly attachments = new Map<
		string,
		{ meta: Schemas["Attachment"]; data: Blob }
	>();
	/** 公开分享（未撤销的）：id → 分享；撤销即删除。 */
	readonly shares = new Map<string, MockShare>();
	/** 已发布的附件：id → 发布记录。 */
	readonly published = new Map<string, MockPublished>();
	/** 匿名分享 WS：连接 → 所属分享与上次推送的状态 / 标题。 */
	private readonly publicSockets = new Map<
		MockSocket,
		{ shareId: string; threadId: string; state: string; title: string }
	>();
	/** 单连接 1s 内可收的终端输出（字符）；超出即模拟服务端丢帧并发 `term.lagged`。 */
	termLag = 2 << 20;
	/** 帧间隔（毫秒）；测试里设为 0。 */
	delay = 45;
	files: Record<string, string> = {
		// 带一条失败回退链（M47）：两项在目录里，一项不在（设置页给警告）
		"config.yml":
			"theme: dark\ndefaultThinkingLevel: high\nretry:\n  fallbackChains:\n    default:\n      - anthropic/claude-opus-5-5:high\n      - openai/gpt-6.1-sol\n      - acme/legacy-1\n",
		"models.yml": `providers:\n  anthropic:\n    apiKey: \${oryn:secret:omp/models/anthropic/apiKey}\n  openrouter:\n    baseUrl: https://openrouter.ai/api/v1\n    apiKey: \${oryn:secret:omp/models/openrouter/apiKey}\n`,
		"AGENTS.md": "# 约定\n\n- 中文注释\n- 先写测试\n",
		"skills/review/SKILL.md": "---\nname: review\n---\n审查改动。\n",
	};
	/**
	 * omp 配置的会话级生效（M13 apply-status）：需重启的线程 → 原因与安排重启的时间；等回合结束才能重新加载的会话数与截止时间。
	 * 模拟里「agent 在跑」的会话取最近更新的 3 个未归档工作线程；安排重启后 5 秒视为已重启，回合中的会话 8 秒后视为已重新加载。
	 */
	readonly applyRestarts = new Map<
		string,
		{ reasons: Set<string>; scheduledAt?: number }
	>();
	applyReloads = { count: 0, until: 0 };
	/** 全局 omp-home 的模拟下发：写入后 1 秒（服务端的防抖时长）完成。 */
	applyPushAt?: number;

	/** 非 omp-home 的设置改动（如记忆开关）要求重启：同样记到「agent 在跑」的那几个线程上。 */
	private noteRestartReason(reason: string): void {
		const live = [...this.threads.values()]
			.filter(
				(t) =>
					!t.archivedAt &&
					(t.kind ?? "work") === "work" &&
					t.state !== "error" &&
					t.state !== "provisioning",
			)
			.sort((a, b) => b.updatedAt - a.updatedAt)
			.slice(0, 3);
		for (const t of live) {
			const entry = this.applyRestarts.get(t.id) ?? { reasons: new Set() };
			entry.reasons.add(reason);
			entry.scheduledAt = undefined;
			this.applyRestarts.set(t.id, entry);
		}
	}

	/** 全局 omp-home 的一次写入或删除：按 docs/protocol.md「会话级生效与懒重启」的分类记到线程上（`config.yml` 只比较 `disabledExtensions`）。 */
	private noteOmpHomeChange(path: string, before: string | undefined): void {
		this.applyPushAt = Date.now() + 1_000;
		const restart: string[] = [];
		let reload = false;
		if (path === "config.yml") {
			const ids = (text: string | undefined): Set<string> => {
				const list: unknown = readConfigDoc(text ?? "").toJS()
					?.disabledExtensions;
				return new Set(
					Array.isArray(list)
						? list.filter((v): v is string => typeof v === "string")
						: [],
				);
			};
			const prev = ids(before);
			const next = ids(this.files[path]);
			for (const id of [...prev, ...next]) {
				if (prev.has(id) && next.has(id)) continue;
				const prefix = id.split(":")[0] ?? "";
				if (
					/^(skill|slash-command|rule|prompt|instruction|context-file|mcp)$/.test(
						prefix,
					)
				)
					reload = true;
				else restart.push(id);
			}
		} else if (
			/^(skills|commands|rules|prompts|instructions)\/|^(AGENTS\.md|RULES\.md|mcp\.json)$/.test(
				path,
			)
		)
			reload = true;
		else if (!path.startsWith("agents/")) restart.push(path);
		const live = [...this.threads.values()]
			.filter(
				(t) =>
					!t.archivedAt &&
					(t.kind ?? "work") === "work" &&
					t.state !== "error" &&
					t.state !== "provisioning",
			)
			.sort((a, b) => b.updatedAt - a.updatedAt)
			.slice(0, 3);
		for (const t of live) {
			if (restart.length === 0) break;
			const entry = this.applyRestarts.get(t.id) ?? { reasons: new Set() };
			for (const r of restart) entry.reasons.add(r);
			this.applyRestarts.set(t.id, entry);
		}
		const working = live.filter((t) => t.state === "working").length;
		if (reload && working > 0)
			this.applyReloads = { count: working, until: Date.now() + 8_000 };
	}

	private applyStatus(): Schemas["AgentConfigApplyStatus"] {
		const now = Date.now();
		const threads: Schemas["AgentConfigRestartThread"][] = [];
		for (const [id, entry] of [...this.applyRestarts].sort(([a], [b]) =>
			a.localeCompare(b),
		)) {
			const t = this.threads.get(id);
			if (
				!t ||
				(entry.scheduledAt !== undefined && now - entry.scheduledAt > 5_000)
			) {
				this.applyRestarts.delete(id);
				continue;
			}
			threads.push({
				threadId: id,
				kind: t.kind ?? "work",
				title: t.title,
				reasons: [...entry.reasons],
				scheduled: entry.scheduledAt !== undefined,
			});
		}
		const pushAt = this.applyPushAt;
		return {
			threads,
			pendingReloads:
				now < this.applyReloads.until ? this.applyReloads.count : 0,
			push: {
				pending: pushAt !== undefined && now < pushAt,
				...(pushAt !== undefined && now >= pushAt ? { appliedAt: pushAt } : {}),
				failed: [],
			},
		};
	}

	/** 项目级 Agent 配置（M12.2）：项目 id → 相对项目配置根的路径 → 内容。 */
	projectFiles: Record<string, Record<string, string>> = {
		[fixtureProjects[0]?.id ?? ""]: {
			"AGENTS.md": "# 本项目\n\n- 前端用 bun，不用 npm\n",
			"mcp.json": `{\n  "mcpServers": {\n    "linear": {\n      "url": "https://mcp.linear.app/sse",\n      "headers": { "Authorization": "Bearer \${LINEAR_TOKEN}" }\n    }\n  }\n}\n`,
			"rules/no-npm.md":
				'---\nname: no-npm\ndescription: 用 bun\ncondition: ["\\\\bnpm install\\\\b"]\nscope: text\n---\n\n用 `bun install`。\n',
			"skills/release/SKILL.md": "---\nname: release\n---\n按发版清单走。\n",
		},
	};

	constructor() {
		// runner 的常驻 orb（M11b）：先放进去，下面按线程补 orb 时跳过
		for (const r of this.runners)
			this.orbs.set(
				r.orbId,
				runnerOrb(
					r,
					fixtureThreads.filter((x) => x.orbId === r.orbId).map((x) => x.id),
				),
			);
		for (const t of fixtureThreads) {
			this.threads.set(t.id, { ...t, portalUrlTemplate: MOCK_PORTAL_TEMPLATE });
			if (t.id === MAIN_THREAD && t.orbId)
				seedOrbFiles(t.orbId, previewSamples);
			// M53：克隆好的关联仓库在 orb 文件树里（文件面板的根、改动面板的 `mount=`）
			if (t.orbId)
				for (const r of t.linkedRepos ?? [])
					if (r.state === "ready") seedLinkedRepo(t.orbId, r.mountName);
			this.entries.set(t.id, []);
			if (t.orbId && !this.orbs.has(t.orbId)) {
				const ids = fixtureThreads
					.filter((x) => x.orbId === t.orbId)
					.map((x) => x.id);
				this.orbs.set(t.orbId, {
					...makeOrb(t.orbId, ids),
					...orbEnv[t.orbId],
				});
			}
		}
		this.seedResize();
		// 预热池 orb（M11a）没有线程，单独加入
		for (const o of poolOrbs) this.orbs.set(o.id, { ...o });
		// 任务栏（M25）：有桌面的 orb 带上应用与初始窗口
		this.desktop.seed();
		for (const orb of this.orbs.values())
			this.setupRuns.set(
				orb.id,
				[orb.lastResume, orb.lastSetup]
					.filter((r): r is Schemas["OrbSetupRun"] => Boolean(r))
					.sort((a, b) => b.finishedAt - a.finishedAt),
			);
		this.entries.set(MAIN_THREAD, buildMainTranscript());
		const zoo = buildToolZooTranscript();
		// M51 内嵌与引用的演示回合接在工具样例之后
		zoo.push(
			...embedDemoEntries(zoo.at(-1), {
				mainThread: MAIN_THREAD,
				artifact: ARTIFACT_IDS.web,
			}),
		);
		this.entries.set(TOOL_ZOO_THREAD, zoo);
		for (const [id, list] of Object.entries({
			...buildM9Transcripts(),
			...buildM96Transcripts(),
			...buildM11bTranscripts(),
		}))
			this.entries.set(id, list);
		this.liveFrames.set(TOOL_ZOO_THREAD, toolZooLiveFrames());
		this.replayFrames.set(TOOL_ZOO_THREAD, toolZooReplayFrames(zoo));
		for (const t of fixtureThreads)
			this.states.set(t.id, {
				...mainState(),
				...(this.legacyThreads.has(t.id) ? {} : { preciseModeEnabled: false }),
				todoPhases: t.id === MAIN_THREAD ? mainState().todoPhases : [],
			});
		const roleState = this.states.get(M96_IDS.roleThread);
		if (roleState)
			this.states.set(M96_IDS.roleThread, {
				...roleState,
				model: {
					...M96_ROLE_THREAD_MODEL,
					api: "mock",
				} as unknown as SessionState["model"],
				...mockSpeedCaps(M96_ROLE_THREAD_MODEL.provider),
			});
		// 发送前压缩：上下文过了触发线、提示缓存已冷的线程
		const coldState = this.states.get(DESKTOP_THREADS.takenOver);
		if (coldState) {
			this.cacheTouchedAt.set(
				DESKTOP_THREADS.takenOver,
				Date.now() - 40 * 60_000,
			);
			this.states.set(DESKTOP_THREADS.takenOver, {
				...coldState,
				contextUsage: { tokens: 236_000, contextWindow: 400_000, percent: 59 },
				compactionBoundaries: {
					thresholdPercent: 50,
					speculationPercent: null,
				},
				pendingColdCompaction: {
					method: "spotlight",
					methods: ["spotlight", "shake"],
					reason: "expired",
					targetTokens: 64_000,
					contextTokens: 236_000,
					thresholdTokens: 200_000,
				},
			});
		}
		try {
			if (globalThis.localStorage?.getItem("oryn.debug") === "1")
				(globalThis as { __orynMock?: MockServer }).__orynMock = this;
			const scene = globalThis.localStorage?.getItem("oryn.mock.recovery");
			if (scene) this.seedRecovery(scene);
		} catch {
			// 无 localStorage
		}
		this.pendingUi.set("T-0193a1b2-0000-7000-8000-00000000a004", [
			{
				type: "extension_ui_request",
				id: "ui-mock-1",
				method: "select",
				title: "允许执行 `docker exec orb-… pkill -HUP -x orbd`？",
				options: ["允许一次", "本会话总是允许", "拒绝"],
			},
		]);
		// Space 里一条线程在问：侧栏里就地答
		this.pendingUi.set(M9_IDS.spaceNeedsYou, [
			{
				type: "extension_ui_request",
				id: "ui-mock-space",
				method: "form",
				html: `<form><fieldset><legend>失败的那次运行，要不要留在分组外面？</legend>
<label><input type="radio" name="fail" value="out" checked> 留在外面：一眼能看到失败</label>
<label><input type="radio" name="fail" value="in"> 一起收进去：和其他运行放一处</label></fieldset></form>`,
			},
		]);
		// 主线上待答的守门人卡（M42）
		this.pendingUi.set(GATE_CARD_THREAD, [gateCardRequest]);
		this.seedShares();
	}

	/**
	 * 主线程：一条快照分享（2 小时前）、一条实时分享（20 分钟前）与一个已发布的附件；
	 * M9.6 的 role 线程：一条快照分享与一条实时分享（分享页的回合头身份）。
	 */
	private seedShares() {
		const roleMain = this.entries.get(M96_IDS.roleThread) ?? [];
		const roleLast = roleMain[roleMain.length - 1];
		this.addShare(M96_IDS.roleThread, "snapshot", NOW - 30 * 60_000, {
			slug: MOCK_SHARE_SLUGS.roleSnapshot,
			untilSeq: roleLast?.seq ?? 0,
			leafEntryId: roleLast?.entryId,
		});
		this.addShare(M96_IDS.roleThread, "live", NOW - 25 * 60_000, {
			slug: MOCK_SHARE_SLUGS.roleLive,
		});
		const main = (this.entries.get(MAIN_THREAD) ?? []).filter((e) =>
			isMainFile(e.file),
		);
		const last = main[main.length - 1];
		this.addShare(MAIN_THREAD, "snapshot", NOW - 2 * 3_600_000, {
			slug: MOCK_SHARE_SLUGS.snapshot,
			untilSeq: last?.seq ?? 0,
			leafEntryId: last?.entryId,
		});
		this.addShare(MAIN_THREAD, "live", NOW - 20 * 60_000, {
			slug: MOCK_SHARE_SLUGS.live,
		});
		const meta: Schemas["Attachment"] = {
			id: "att_01JCZ8MOCKRECONNECTTRACE00",
			threadId: MAIN_THREAD,
			name: "reconnect-trace.log",
			mime: "text/plain; charset=utf-8",
			size: 1834,
			sha256: "0".repeat(64),
			createdAt: NOW - 3 * 3_600_000,
		};
		this.attachments.set(meta.id, {
			meta,
			data: new Blob(["ws open\nws close 1006\nretry in 500ms\n"]),
		});
		this.publishAttachment(meta.id, NOW - 90 * 60_000);
		// 附件对话框的压力数据：超长文件名、图片、大文件、未发布（ui-audit thread.dlg.attachments）
		for (const [i, name, mime, size, ago] of [
			[
				1,
				"screenshot-2026-11-20-reconnect-backoff-timeline-full-page@2x.png",
				"image/png",
				1_482_331,
				2,
			],
			[2, "afterSeq-replay-fixture.json", "application/json", 48_211, 26],
			[
				3,
				"WebSocket 断线重连设计评审纪要（第二版，含时序图与回退方案）.pdf",
				"application/pdf",
				12_604_118,
				50,
			],
		] as const) {
			const extra: Schemas["Attachment"] = {
				id: `att_01JCZ8MOCKRECONNECTEXTRA0${i}`,
				threadId: MAIN_THREAD,
				name,
				mime,
				size,
				sha256: "0".repeat(64),
				createdAt: NOW - ago * 3_600_000,
				...(i === 1 ? { inForks: true } : {}),
			};
			this.attachments.set(extra.id, { meta: extra, data: new Blob(["x"]) });
		}
	}

	private origin(): string {
		return globalThis.location?.origin ?? "http://localhost";
	}

	private addShare(
		threadId: string,
		mode: Schemas["ShareMode"],
		createdAt: number,
		opts: {
			slug?: string;
			untilSeq?: number;
			leafEntryId?: string;
			findings?: number;
		} = {},
	): MockShare {
		const slug = opts.slug ?? newSlug();
		const share: MockShare = {
			id: `shr_${(this.idSeq++).toString(36).toUpperCase().padStart(26, "0")}`,
			threadId,
			threadTitle: this.threads.get(threadId)?.title ?? "",
			mode,
			slug,
			url: `${this.origin()}/s/${slug}`,
			createdAt,
			findings: opts.findings ?? 0,
			protection: {
				masked: 0,
				exposed: 0,
				opens: 0,
				recordedFrom: createdAt,
				oldContent: false,
				lostKeys: 0,
				needsConfirm: false,
			},
			...(mode === "snapshot"
				? { untilSeq: opts.untilSeq, leafEntryId: opts.leafEntryId }
				: {}),
		};
		// 快照的身份在创建时固化（之后改名字、换头像都不影响）；实时分享每次现算
		if (mode === "snapshot") share.identity = this.shareIdentity(share);
		this.shares.set(share.id, share);
		this.syncPublicShares(threadId);
		return share;
	}

	/** 线程摘要里的未撤销分享数（0 时省略），变化经 index.patch 推送。 */
	private syncPublicShares(threadId: string) {
		const t = this.threads.get(threadId);
		if (!t) return;
		const n = [...this.shares.values()].filter(
			(s) => s.threadId === threadId,
		).length;
		if ((t.publicShares ?? 0) === n) return;
		const { publicShares: _, ...rest } = t;
		this.upsertThread(n > 0 ? { ...rest, publicShares: n } : rest);
	}

	private publishAttachment(id: string, createdAt = Date.now()): MockPublished {
		const existing = [...this.published.values()].find(
			(f) => f.attachmentId === id,
		);
		if (existing) return existing;
		const a = this.attachments.get(id);
		if (!a) throw new Error(`mock: 附件 ${id} 不存在`);
		const slug = newSlug();
		const file: MockPublished = {
			id: `pub_${(this.idSeq++).toString(36).toUpperCase().padStart(26, "0")}`,
			attachmentId: id,
			threadId: a.meta.threadId,
			name: a.meta.name,
			mime: a.meta.mime,
			size: a.meta.size,
			url: `${this.origin()}/f/${slug}/${encodeURIComponent(a.meta.name)}`,
			createdAt,
			slug,
		};
		this.published.set(file.id, file);
		a.meta = { ...a.meta, publicUrl: file.url };
		return file;
	}

	private revokeShare(share: MockShare) {
		this.shares.delete(share.id);
		for (const [s, sub] of this.publicSockets) {
			if (sub.shareId !== share.id) continue;
			s.deliver({ type: "share.revoked" });
			this.publicSockets.delete(s);
			setTimeout(() => s.close?.(), 10);
		}
		this.syncPublicShares(share.threadId);
	}

	/** 公开范围：活动分支上、`until` 之内的主会话条目（快照取创建时的上界与叶子，实时取当前）。 */
	private shareScope(share: MockShare): {
		until: number;
		leaf?: string;
		entries: Entry[];
	} {
		const main = (this.entries.get(share.threadId) ?? []).filter((e) =>
			isMainFile(e.file),
		);
		const until =
			share.mode === "snapshot"
				? (share.untilSeq ?? 0)
				: (main[main.length - 1]?.seq ?? 0);
		const within = main.filter((e) => e.seq <= until);
		const leaf =
			share.mode === "snapshot"
				? share.leafEntryId
				: within[within.length - 1]?.entryId;
		const entries = activeBranch(within, leaf)
			.flat()
			.sort((a, b) => a.seq - b.seq);
		return { until, leaf, entries };
	}

	private scanShare(entries: Entry[], exported?: string): Schemas["ShareScan"] {
		const findings: Schemas["ShareFinding"][] = [];
		for (const e of entries) {
			const text = JSON.stringify(exported === undefined ? e.payload : e);
			const p = (e.payload ?? {}) as Json;
			const msg = (p.message ?? {}) as Json;
			for (const { rule, re } of SHARE_RULES) {
				const hits = text.match(re);
				if (!hits) continue;
				findings.push({
					rule,
					seq: e.seq,
					entryId: e.entryId,
					preview: redact(hits[0] ?? ""),
					count: hits.length,
					...(typeof msg.role === "string" ? { role: msg.role } : {}),
					...(typeof msg.toolName === "string" ? { tool: msg.toolName } : {}),
				});
			}
		}
		// 原始条目没有命中时，再检查格式转换、文本拼接后才出现的命中。
		if (exported !== undefined && !findings.length)
			findings.push(...scanFiles([["__export__", exported]]).findings);
		return {
			findings: findings.slice(0, 200),
			scanned: entries.length,
			truncated: findings.length > 200,
		};
	}

	private activeShareBySlug(slug: string): MockShare | undefined {
		return [...this.shares.values()].find((s) => s.slug === slug);
	}

	/** role 头像列表里的一项（同 orynd `role_identity.go` 的组装）。 */
	private roleIdentity(role: string): Schemas["RoleIdentity"] {
		const inCycle = MOCK_CYCLE.includes(role);
		const selector = inCycle ? MOCK_ROLE_SELECTORS[role] : undefined;
		return {
			role,
			inCycle,
			...(selector ? { selector } : {}),
			...this.roleAvatars[role],
		};
	}

	/** 先是 cycleOrder 里的 role（按其顺序），再是只剩头像的遗留项（按 role 升序）。 */
	roleIdentities(): Schemas["RoleIdentityList"] {
		const orphans = Object.keys(this.roleAvatars)
			.filter((r) => !MOCK_CYCLE.includes(r))
			.sort();
		const level: unknown = readConfigDoc(this.files["config.yml"] ?? "").toJS()
			?.defaultThinkingLevel;
		return {
			roles: [...MOCK_CYCLE, ...orphans].map((r) => this.roleIdentity(r)),
			...(this.roleConfigError ? { configError: this.roleConfigError } : {}),
			defaultThinkingLevel: typeof level === "string" ? level : "high",
		};
	}

	/** omp-home `agents/*.md` 里的自定义 agent（frontmatter 的 name / description；没有 name 的跳过），按名字排序。 */
	private userAgents(): { name: string; description?: string }[] {
		const out: { name: string; description?: string }[] = [];
		for (const [path, text] of Object.entries(this.files)) {
			if (!/^agents\/[^/]+\.md$/.test(path)) continue;
			const fm = /^---\n([\s\S]*?)\n---/.exec(text)?.[1] ?? "";
			const name = /^name:\s*(.+)$/m.exec(fm)?.[1]?.trim();
			if (!name) continue;
			const description = /^description:\s*(.+)$/m.exec(fm)?.[1]?.trim();
			out.push(description ? { name, description } : { name });
		}
		return out.sort((a, b) => (a.name < b.name ? -1 : a.name > b.name ? 1 : 0));
	}

	/** 子 agent 头像列表（同 orynd `listAgentAvatars`）：内置（固定顺序）→ 自定义（按名字）→ 只剩头像的遗留项（按名字）。 */
	agentAvatarList(): Schemas["AgentAvatarList"] {
		const user = this.userAgents();
		const known = new Set([...BUNDLED_AGENTS, ...user.map((a) => a.name)]);
		const orphans = Object.keys(this.agentAvatars)
			.filter((n) => !known.has(n))
			.sort();
		return {
			agents: [
				...BUNDLED_AGENTS.map((name) => ({
					name,
					source: "bundled" as const,
					...this.agentAvatars[name],
				})),
				...user.map((a) => ({
					...a,
					source: "user" as const,
					...this.agentAvatars[a.name],
				})),
				...orphans.map((name) => ({
					name,
					source: "orphan" as const,
					...this.agentAvatars[name],
				})),
			],
		};
	}

	/**
	 * 分享页的身份（同 orynd `buildIdentity`）：全局 agent 身份 + 这段对话里「用到」的 role——
	 * `role` / `startup` 记录生效期间（到下一条记录或下一条非 fallback / prewalk 的 model_change）出现过消息条目，
	 * 取候选 `[role, alias]` 里第一个设了头像的；没用到的 role 不出现。
	 */
	private shareIdentity(share: MockShare): Schemas["PublicShareIdentity"] {
		const a = this.agentIdentity;
		const roles: Schemas["PublicRoleIdentity"][] = [];
		let open: string[] | undefined;
		let used = false;
		const flush = () => {
			const role = used ? open?.find((r) => this.roleAvatars[r]) : undefined;
			if (role && !roles.some((x) => x.role === role))
				roles.push({
					key: roleKey(share.id, role),
					role,
					...this.roleAvatars[role],
				});
			open = undefined;
			used = false;
		};
		for (const e of this.shareScope(share).entries) {
			const r = parseModelSource(e);
			if (r) {
				flush();
				if (r.source !== "manual")
					open = [r.role, r.alias].filter((x): x is string => !!x);
			} else if (e.type === "model_change") {
				const role = (e.payload as Json | undefined)?.role;
				if (role !== "fallback" && role !== "prewalk") flush();
			} else if (e.type === "message") used = true;
		}
		flush();
		return a.name || a.avatarIcon || a.avatarImage
			? { agent: { ...a }, roles }
			: { roles };
	}

	/**
	 * 匿名面上的条目：来源记录的 role / alias 换成该分享的不透明键、只留白名单字段；`model_change` 的 role 名
	 * 同样换成键（`fallback` / `prewalk` / `temporary` / `default` 这些保留值原样，判定要用）；其余原样。
	 */
	private publicEntry(share: MockShare, e: Entry): Entry {
		const r = parseModelSource(e);
		if (!r) {
			const p = e.payload as Json | undefined;
			const role = e.type === "model_change" ? p?.role : undefined;
			if (typeof role !== "string" || Object.hasOwn(RESERVED_ROLES, role))
				return e;
			return { ...e, payload: { ...p, role: roleKey(share.id, role) } };
		}
		return {
			...e,
			payload: {
				type: "custom",
				customType: MODEL_SOURCE_TYPE,
				data: {
					v: 1,
					source: r.source,
					model: r.model,
					...(r.role ? { role: roleKey(share.id, r.role) } : {}),
					...(r.alias ? { alias: roleKey(share.id, r.alias) } : {}),
				},
			},
		};
	}

	/** 分享、文件发布与匿名接口（计划 M5 1.1）。 */
	private async handleShareFetch(
		req: Request,
		p: string,
		m: string,
		url: URL,
	): Promise<Response | null> {
		const pub =
			/^public\/shares\/([0-9a-f]{32})(?:\/(entries|identity|blobs\/[0-9a-f]{64}))?$/.exec(
				p,
			);
		if (pub) {
			const share = this.activeShareBySlug(pub[1] ?? "");
			const t = share && this.threads.get(share.threadId);
			if (!share || !t || m !== "GET")
				return publicJson({ code: "not_found", message: "share" }, 404);
			const scope = this.shareScope(share);
			if (pub[2] === "identity")
				return publicJson(
					share.mode === "snapshot"
						? (share.identity ?? { roles: [] })
						: this.shareIdentity(share),
				);
			if (pub[2] === "entries") {
				const after = Number(url.searchParams.get("after") ?? 0);
				const limit = Math.min(
					500,
					Math.max(1, Number(url.searchParams.get("limit") ?? 200)),
				);
				const rest = scope.entries.filter((e) => e.seq > after);
				return publicJson({
					entries: rest.slice(0, limit).map((e) => this.publicEntry(share, e)),
					hasMore: rest.length > limit,
					lastSeq: scope.until,
					leafEntryId: scope.leaf,
				});
			}
			// mock 的转录图片都是内联 base64；blob 只有 M51 的演示快照，且须登记在分享范围内的条目里
			if (pub[2]) {
				const sha = pub[2].slice("blobs/".length);
				const shared = scope.entries.some((e) =>
					e.embeds?.some((x) => x.sha256 === sha),
				);
				return (
					(shared && embedBlobResponse(sha)) ||
					publicJson({ code: "not_found", message: "blob" }, 404)
				);
			}
			const attachments = [...this.attachments.values()]
				.map((a) => a.meta)
				.filter(
					(a) =>
						a.threadId === t.id &&
						(share.mode === "live" || a.createdAt <= share.createdAt),
				)
				.map((a) => ({
					id: a.id,
					name: a.name,
					size: a.size,
					mime: a.mime,
					...(a.publicUrl ? { url: a.publicUrl } : {}),
				}));
			const body: Schemas["PublicShare"] = {
				mode: share.mode,
				title: t.title || "Untitled",
				sharedAt: share.createdAt,
				threadCreatedAt: t.createdAt,
				lastSeq: scope.until,
				leafEntryId: scope.leaf,
				transcriptRev: 0,
				attachments,
				...(share.mode === "live" ? { state: t.state } : {}),
			};
			return publicJson(body);
		}
		const body = async (): Promise<Json> => {
			try {
				return (await req.json()) as Json;
			} catch {
				return {};
			}
		};
		const strip = ({ leafEntryId: _, ...s }: MockShare) => s;
		const newest = <T extends { createdAt: number }>(a: T, b: T) =>
			b.createdAt - a.createdAt;
		if (m === "GET" && /^threads\/[^/]+\/session-files$/.test(p))
			return json(mockSessionFiles());
		const keptCode = await this.keptCode.handle(m, p, body);
		if (keptCode) return keptCode;
		const configCopies = await this.configCopies.handle(m, p, url, body);
		if (configCopies) return configCopies;
		const threadExport = /^threads\/([^/]+)\/export$/.exec(p);
		if (threadExport && m === "GET") {
			const tid = threadExport[1] ?? "";
			const thread = this.threads.get(tid);
			if (!thread || (thread.kind ?? "work") !== "work")
				return json({ code: "not_found", message: "thread" }, 404);
			const q = url.searchParams;
			const format = q.get("format");
			const mode = q.get("mode") ?? "snapshot";
			const ack = q.get("acknowledgeFindings") ?? "false";
			const after = Number(q.get("after") ?? 0);
			const until = Number(q.get("untilSeq") ?? Number.MAX_SAFE_INTEGER);
			if (
				(format !== "md" && format !== "json" && format !== "html") ||
				(mode !== "live" && mode !== "snapshot") ||
				(ack !== "true" && ack !== "false") ||
				!Number.isSafeInteger(after) ||
				after < 0 ||
				!Number.isSafeInteger(until) ||
				until < after
			)
				return json({ code: "invalid_request", message: "export" }, 400);

			// 先按当前叶子回溯，再裁范围；否则 untilSeq 可能把旧分支当作活动分支。
			const list = this.entries.get(tid) ?? [];
			const leaf = thread.leafEntryId ?? this.leafOf(tid, list);
			const untilSeq = Math.min(until, list.at(-1)?.seq ?? 0);
			const entries = activeBranch(list, leaf)
				.flat()
				.filter(
					(e) =>
						e.seq > after &&
						e.seq <= untilSeq &&
						(format === "json" || e.type === "message"),
				);
			const content = renderThreadExport(entries, format);
			const scan = this.scanShare(entries, content);
			if (scan.findings.length || ack === "true" || q.has("ackToken")) {
				const digest = await crypto.subtle.digest(
					"SHA-256",
					new TextEncoder().encode(
						JSON.stringify([
							tid,
							format,
							leaf,
							after,
							untilSeq,
							entries,
							content,
							scan,
						]),
					),
				);
				const scanToken = Array.from(new Uint8Array(digest), (b) =>
					b.toString(16).padStart(2, "0"),
				).join("");
				if (ack !== "true" || q.get("ackToken") !== scanToken)
					return json(
						{
							code: "secrets_found",
							message: "请检查最新扫描结果",
							scan,
							scanToken,
							untilSeq,
						},
						409,
					);
			}
			const mime = {
				md: "text/markdown",
				json: "application/json",
				html: "text/html",
			};
			return new Response(content, {
				headers: {
					"Content-Type": `${mime[format]}; charset=utf-8`,
					"Content-Disposition": `attachment; filename*=UTF-8''${tid}.${format}`,
					"Cache-Control": "no-store",
				},
			});
		}
		const threadShares = /^threads\/([^/]+)\/shares$/.exec(p);
		if (threadShares) {
			const tid = threadShares[1] ?? "";
			if (!this.threads.has(tid))
				return json({ code: "not_found", message: "thread" }, 404);
			if (m === "GET")
				return json({
					shares: [...this.shares.values()]
						.filter((s) => s.threadId === tid)
						.sort(newest)
						.map(strip),
				});
			if (m === "POST") {
				const b = await body();
				const mode = b.mode === "live" ? "live" : "snapshot";
				const main = (this.entries.get(tid) ?? []).filter((e) =>
					isMainFile(e.file),
				);
				const last = main[main.length - 1];
				const draft: MockShare = {
					id: "",
					threadId: tid,
					threadTitle: "",
					mode,
					slug: "",
					url: "",
					createdAt: Date.now(),
					findings: 0,
					protection: {
						masked: 0,
						exposed: 0,
						opens: 0,
						recordedFrom: 0,
						oldContent: false,
						lostKeys: 0,
						needsConfirm: false,
					},
					untilSeq: last?.seq ?? 0,
					leafEntryId: last?.entryId,
				};
				const scan = this.scanShare(this.shareScope(draft).entries);
				const hits = scan.findings.reduce((n, f) => n + f.count, 0);
				if (hits > 0 && b.reveal === true && b.ackToken !== "seen")
					return json(
						{
							code: "secrets_found",
							message: `发现 ${hits} 处疑似密钥`,
							scan,
							ackToken: "seen",
						},
						409,
					);
				const share = this.addShare(tid, mode, Date.now(), {
					untilSeq: last?.seq ?? 0,
					leafEntryId: last?.entryId,
					findings: b.reveal === true ? hits : 0,
				});
				if (b.reveal !== true) share.protection.masked = hits;
				return json(strip(share), 201);
			}
		}
		if (/^shares\/[^/]+\/protection$/.test(p) && m === "GET") {
			const share = this.shares.get(p.split("/")[1] ?? "");
			if (!share) return json({ code: "not_found", message: "not found" }, 404);
			return json({
				masked: share.protection.masked,
				exposed: share.protection.exposed,
				items: [],
				truncated: false,
			});
		}
		const revealMatch = /^shares\/([^/]+)\/reveal$/.exec(p);
		if (revealMatch && (m === "POST" || m === "DELETE")) {
			const share = this.shares.get(revealMatch[1] ?? "");
			if (!share) return json({ code: "not_found", message: "not found" }, 404);
			const scan = this.scanShare(this.shareScope(share).entries);
			const hits = scan.findings.reduce((n, f) => n + f.count, 0);
			if (m === "POST" && hits > 0 && (await body()).ackToken !== "seen")
				return json(
					{ code: "secrets_found", message: "x", scan, ackToken: "seen" },
					409,
				);
			share.findings = m === "POST" ? hits : 0;
			share.protection = {
				...share.protection,
				needsConfirm: false,
				masked: m === "POST" ? 0 : hits,
				exposed: Math.max(share.protection.exposed, hits),
			};
			return json(strip(share));
		}
		if (p === "shares" && m === "GET")
			return json({
				shares: [...this.shares.values()].sort(newest).map(strip),
				files: [...this.published.values()]
					.sort(newest)
					.map(({ slug: _, ...f }) => f),
			});
		const shareMatch = /^shares\/([^/]+)$/.exec(p);
		if (shareMatch && m === "DELETE") {
			const share = this.shares.get(shareMatch[1] ?? "");
			if (!share) return json({ code: "not_found", message: "share" }, 404);
			this.revokeShare(share);
			return new Response(null, { status: 204 });
		}
		const attPublish = /^attachments\/([^/]+)\/publish$/.exec(p);
		if (attPublish && m === "POST") {
			const a = this.attachments.get(attPublish[1] ?? "");
			if (!a) return json({ code: "not_found", message: "attachment" }, 404);
			if (!a.meta.threadId)
				return json({ code: "invalid", message: "附件尚未绑定线程" }, 400);
			const { slug: _, ...f } = this.publishAttachment(a.meta.id);
			return json(f);
		}
		const orbPublish = /^orbs\/([^/]+)\/fs\/publish$/.exec(p);
		if (orbPublish && m === "POST") {
			const b = await body();
			const path = typeof b.path === "string" ? b.path : "";
			const threadId = typeof b.threadId === "string" ? b.threadId : "";
			const t = this.threads.get(threadId);
			if (!t || t.orbId !== orbPublish[1])
				return json({ code: "not_found", message: "thread" }, 404);
			const file = await handleOrbFetch(
				new Request(
					`${this.origin()}/api/v1/orbs/${orbPublish[1]}/fs/file?path=${encodeURIComponent(path)}`,
				),
			);
			if (!file?.ok) return file ?? json({ code: "not_found" }, 404);
			const data = await file.blob();
			const name = path.slice(path.lastIndexOf("/") + 1) || "file";
			const meta: Schemas["Attachment"] = {
				id: `att_${(this.idSeq++).toString(36).toUpperCase().padStart(26, "0")}`,
				threadId,
				name,
				mime: data.type || "application/octet-stream",
				size: data.size,
				sha256: "0".repeat(64),
				createdAt: Date.now(),
			};
			this.attachments.set(meta.id, { meta, data });
			const { slug: _, ...f } = this.publishAttachment(meta.id);
			return json(f, 201);
		}
		const pubFile = /^published-files\/([^/]+)$/.exec(p);
		if (pubFile && m === "DELETE") {
			const f = this.published.get(pubFile[1] ?? "");
			if (!f) return json({ code: "not_found", message: "file" }, 404);
			this.published.delete(f.id);
			const a = this.attachments.get(f.attachmentId);
			if (a) {
				const { publicUrl: __, ...meta } = a.meta;
				a.meta = meta;
			}
			return new Response(null, { status: 204 });
		}
		return null;
	}

	// ------------------------------------------------------------ REST

	async handleFetch(req: Request): Promise<Response | null> {
		const url = new URL(req.url, location.origin);
		const path = url.pathname;
		if (path === "/healthz") return json({ ok: true, version: "0.1.0-mock" });
		if (!path.startsWith("/api/v1/")) return null;
		// 视图帧（M33）：mock 没有帧服务，HtmlView 显示可重试的错误态；真实运行由 accept:m33 覆盖
		if (/^\/api\/v1\/(threads|public\/shares)\/[^/]+\/view-frames$/.test(path))
			return json(
				{ code: "not_implemented", message: "view frames need orynd" },
				501,
			);
		const notifyRes = await handleNotifyFetch(req, {
			// 通知按钮作答 = 线程收到回复：等你处理 → 工作中
			answered: (id, notificationId, at) => {
				this.broadcast({
					type: "notifications.resolved",
					ids: [notificationId],
					at,
					reason: "answered",
				});
				const t = this.threads.get(id);
				if (t?.state === "awaiting_input")
					this.upsertThread({
						...t,
						state: "working",
						stateChangedAt: Date.now(),
						activity: "按你的选择继续",
					});
			},
		});
		if (notifyRes) return notifyRes;
		const shareRes = await this.handleShareFetch(
			req,
			path.slice("/api/v1/".length),
			req.method.toUpperCase(),
			url,
		);
		if (shareRes) return shareRes;
		const readyRead =
			/^\/api\/v1\/orbs\/([^/]+)\/(fs\/search|proc\/top|git\/snapshot-diff|git\/turns)$/.exec(
				path,
			);
		if (readyRead && req.method === "GET") {
			const orb = this.orbs.get(decodeURIComponent(readyRead[1] ?? ""));
			if (!orb) return json({ code: "not_found", message: "orb" }, 404);
			if (orb.state !== "ready")
				return json({ code: "orb_not_ready", message: orb.state }, 409);
			if (readyRead[2] === "proc/top") return procTop(orb, url.searchParams);
			const thread = url.searchParams.get("thread");
			if (thread && this.threads.get(thread)?.orbId !== orb.id)
				return json({ code: "invalid_request", message: "thread" }, 400);
		}
		const sqlite =
			/^\/api\/v1\/orbs\/([^/]+)\/fs\/sqlite\/(tables|schema|rows)$/.exec(path);
		if (req.method === "GET" && sqlite?.[1] && sqlite[2]) {
			const orbId = decodeURIComponent(sqlite[1]);
			const scope = this.runnerScope(orbId, url.searchParams.get("thread"));
			if (scope instanceof Response) return scope;
			const orb = this.orbs.get(orbId);
			if (!orb) return json({ code: "not_found", message: "orb" }, 404);
			if (orb.state !== "ready")
				return json({ code: "orb_not_ready", message: orb.state }, 409);
			return mockSQLite(sqlite[2], url.searchParams);
		}
		// 演示审阅刷新：用 PUT fs/file 覆盖 data.bin，再查 git/status 和 git/diff；
		// 即使同大小、无 patch，两个响应的 contentVersion 也会一起变化。
		const wroteRes = this.threadResults.diffOf(url);
		if (wroteRes) return wroteRes;
		const orbRes = await handleOrbFetch(req, this.runnerScope);
		if (orbRes) return orbRes;
		const p = path.slice("/api/v1/".length);
		const m = req.method.toUpperCase();
		const body = async (): Promise<Json> => {
			try {
				return (await req.json()) as Json;
			} catch {
				return {};
			}
		};
		const importRes = await this.botImport.handle(req, p, m, url);
		if (importRes) return importRes;
		const assistantCreate =
			p === "assistant/conversations" && m === "POST" ? req.clone() : null;
		const autoRes = await this.automation.handle(req, p, m, url);
		if (autoRes) {
			if (assistantCreate && autoRes.status === 201)
				this.clearHomeDraft(
					(await assistantCreate.json().catch(() => null))?.homeDraft,
				);
			return autoRes;
		}
		const libRes = await this.library.handle(req, p, m, url);
		if (libRes) return libRes;
		const artRes = await this.artifacts.handle(req, p, m, url);
		if (artRes) return artRes;
		const deskRes = await this.desktop.handle(req, p, m);
		if (deskRes) return deskRes;
		const passkeyRes = await this.passkeys.handle(req, p, m);
		if (passkeyRes) return passkeyRes;
		const tokenRes = await this.accessTokens.handle(req, p, m, url);
		if (tokenRes) return tokenRes;
		const chatSecretRes = await this.chatSecrets.handle(req, p, m, url);
		if (chatSecretRes) return chatSecretRes;
		const statsRes = await handleStatsFetch(req, p, m, url, {
			threads: () => [...this.threads.values()],
			projects: () => this.projects,
			spaces: () => this.automation.spaces,
			orbs: () => [...this.orbs.values()],
		});
		if (statsRes) return statsRes;
		const searchRes = handleSearchFetch(p, m, url, {
			threads: () => [...this.threads.values()],
			entries: (id) => this.entries.get(id) ?? [],
		});
		if (searchRes) return searchRes;
		const attnRes = await this.attention.handle(req, p, m);
		if (attnRes) return attnRes;
		const itemsRes = await this.workItems.handle(req, p, m, url);
		if (itemsRes) return itemsRes;
		const asstRes = await this.assistant.handle(req, p, m);
		if (asstRes) return asstRes;
		const patrolRes = await this.patrol.handle(req, p, m);
		if (patrolRes) return patrolRes;
		const recapRes = await this.recap.handle(req, p, m);
		if (recapRes) return recapRes;
		const botMemoryRes = await this.botMemory.handle(req, p, m);
		if (botMemoryRes) return botMemoryRes;
		const botsRes = await this.bots.handle(req, p, m);
		if (botsRes) return botsRes;
		const charactersRes = this.characters.handle(p, m, url.searchParams);
		if (charactersRes) return charactersRes;
		const composerRes = await this.composer.handle(req, p, m);
		if (composerRes) return composerRes;
		const roomsRes = await this.rooms.handle(req, p, m);
		if (roomsRes) return roomsRes;
		const gateRes = await this.gate.handle(req, p, m);
		if (gateRes) return gateRes;
		const mcpRes = await this.mcpOAuth.handle(req, p, m);
		if (mcpRes) return mcpRes;
		const agyRes = await this.antigravity.handle(req, p, m);
		if (agyRes) return agyRes;
		const relayRes = await this.relayQuotas.handle(
			req,
			p,
			m,
			this.catalogModels(),
		);
		if (relayRes) return relayRes;
		if (p === "provider-logins" || p.startsWith("provider-logins/"))
			return this.providerLogins.handle(req, p, m);
		const paymentsRes = await this.payments.handle(req, p, m);
		if (paymentsRes) return paymentsRes;
		const onePasswordRes = await this.onePassword.handle(req, p, m);
		if (onePasswordRes) return onePasswordRes;
		if (p === "me")
			return json({
				displayName: "owner",
				createdAt: NOW - 90 * 86_400_000,
				auth: { kind: "web" },
				...this.passkeys.counts(),
			});
		if (p === "ws-ticket")
			return json({ ticket: "mock-ticket", expiresIn: 30 });
		if (p === "projects" && m === "GET") {
			// 与 ListProjects 一致：archived=true 只列已归档，否则只列未归档
			const archived = url.searchParams.get("archived") === "true";
			return json({
				projects: this.projects.filter(
					(x) => Boolean(x.archivedAt) === archived,
				),
			});
		}
		if (p === "projects" && m === "POST") {
			const b = (await body()) as Schemas["ProjectCreate"];
			const bad =
				badGitPair(b.gitAuthorName, b.gitAuthorEmail) ??
				badWarmOrbs(b.warmOrbs);
			if (bad) return bad;
			if (b.hosted && b.repoUrl)
				return json(
					{
						code: "invalid_request",
						message: "hosted 与 repoUrl 只能二选一",
					},
					400,
				);
			const { emptyRepo: _emptyRepo, agentAutoResume, ...rest } = b;
			const id = `prj_mock${this.idSeq++}`;
			const created: Project = {
				// 新建时空串等同缺省；agentAutoResume 为 null 时继承全局（省略）
				...(Object.fromEntries(
					Object.entries(rest).filter(([, v]) => v !== ""),
				) as Omit<Schemas["ProjectCreate"], "agentAutoResume">),
				...(typeof agentAutoResume === "boolean" ? { agentAutoResume } : {}),
				id,
				shallowClone: Boolean(b.shallowClone),
				keepUnpushed: true,
				snapshots: b.snapshots ?? true,
				warmOrbs: b.warmOrbs ?? 0,
				untrustedCredentials: [],
				createdAt: Date.now(),
				updatedAt: Date.now(),
			};
			// M24 阶段 ③：托管仓库，克隆地址指向控制面，基线缺省 main
			if (b.hosted) {
				created.hosted = true;
				created.cloneUrl = hostedCloneUrl(id);
				created.baseBranch = b.baseBranch || "main";
			} else delete created.hosted;
			// M14：仓库地址是 App 可访问的 mock 仓库时自动绑定
			const gh = this.github.projectGitHub(created.repoUrl);
			if (gh) created.github = gh;
			this.projects.push(created);
			return json(created, 201);
		}
		const snapMatch = /^projects\/([^/]+)\/snapshots$/.exec(p);
		if (snapMatch) {
			const pid = snapMatch[1] ?? "";
			if (!this.projects.some((x) => x.id === pid))
				return json({ code: "not_found", message: "project" }, 404);
			const list = this.snapshots.get(pid) ?? [];
			if (m === "DELETE") {
				// 与服务端一致：把匹配的 ready 快照退役（原因 manual），镜像由回收器异步删除
				const type = url.searchParams.get("type");
				this.snapshots.set(
					pid,
					list.map((s) =>
						s.state === "ready" && (!type || s.type === type)
							? { ...s, state: "retired", retireReason: "manual" }
							: s,
					),
				);
				return new Response(null, { status: 204 });
			}
			return json({ snapshots: list, prebuilds: projectPrebuilds[pid] ?? [] });
		}
		const prjCfg = /^projects\/([^/]+)\/agent-config\/files(?:\/(.+))?$/.exec(
			p,
		);
		if (prjCfg) {
			const pid = prjCfg[1] ?? "";
			if (!this.projects.some((x) => x.id === pid))
				return json({ code: "not_found", message: "项目不存在" }, 404);
			const files = this.projectFiles[pid] ?? {};
			this.projectFiles[pid] = files;
			if (prjCfg[2] === undefined)
				return json({
					files: Object.entries(files).map(([path, content]) => ({
						path,
						size: content.length,
						mode: 420,
						sha256: "0".repeat(64),
						updatedAt: NOW - 3_600_000,
					})),
				});
			const fp = decodeURIComponent(prjCfg[2]);
			if (m === "GET")
				return files[fp] === undefined
					? json({ code: "not_found", message: fp }, 404)
					: new Response(files[fp]);
			if (m === "PUT") {
				const text = await req.text();
				files[fp] = text;
				// 与服务端一致：项目层不抽取密钥，形似令牌的明文只给 possible_secret 警告
				const line = text.split("\n").findIndex((l) => /Bearer [^$\s]/.test(l));
				return json({
					file: {
						path: fp,
						size: text.length,
						mode: 420,
						sha256: "0".repeat(64),
						updatedAt: Date.now(),
					},
					extractedSecrets: [],
					warnings:
						line < 0
							? []
							: [
									{
										path: fp,
										line: line + 1,
										kind: "possible_secret",
										message: "looks like a bearer token",
									},
								],
				});
			}
			if (m === "DELETE") {
				delete files[fp];
				return new Response(null, { status: 204 });
			}
		}
		const secMatch = /^projects\/([^/]+)\/secrets(?:\/(.+))?$/.exec(p);
		if (secMatch) {
			const pid = secMatch[1] ?? "";
			if (!this.projects.some((x) => x.id === pid))
				return json({ code: "not_found", message: "项目不存在" }, 404);
			const list = this.projectSecrets.get(pid) ?? [];
			if (secMatch[2] === undefined) return json({ secrets: list });
			const name = decodeURIComponent(secMatch[2]);
			const bad = (message: string) =>
				json({ code: "invalid_request", message }, 400);
			if (m === "PUT") {
				const b = (await req.json()) as Schemas["ProjectSecretPut"];
				const secret = b.secret ?? true;
				// 与服务端 secrets.ValidProjectEntry 同顺序、同文案
				if (b.mode !== "env" && b.mode !== "proxy")
					return bad("mode 必须是 proxy 或 env");
				if (b.mode === "env" && !/^[A-Z_][A-Z0-9_]*$/.test(name))
					return bad(
						`env 模式的密钥名必须匹配 [A-Z_][A-Z0-9_]*：${JSON.stringify(name)}`,
					);
				if (b.mode === "proxy" && name.startsWith("omp/models/"))
					return bad(
						`模型供应商密钥只能在全局密钥里设置：${JSON.stringify(name)}`,
					);
				if (
					b.mode === "proxy" &&
					!/^git\/[a-z0-9]([a-z0-9.-]{0,251}[a-z0-9])?\/token$/.test(name)
				)
					return bad(
						`项目级 proxy 条目只能是 git/<主机>/token（主机名小写）：${JSON.stringify(name)}`,
					);
				if (b.mode === "proxy" && !secret) return bad("Git 令牌只能保密保存");
				if (!b.value) return bad("值不能为空");
				const prev = list.find((s) => s.name === name);
				const now = Date.now();
				const next: Schemas["ProjectSecret"] = {
					name,
					mode: b.mode,
					secret,
					...(secret ? {} : { value: b.value }),
					createdAt: prev?.createdAt ?? now,
					updatedAt: now,
				};
				this.projectSecrets.set(
					pid,
					[...list.filter((s) => s.name !== name), next].sort((a, b) =>
						a.name < b.name ? -1 : a.name > b.name ? 1 : 0,
					),
				);
				return json(next);
			}
			if (m === "DELETE") {
				if (!list.some((s) => s.name === name))
					return json({ code: "not_found", message: "条目不存在" }, 404);
				this.projectSecrets.set(
					pid,
					list.filter((s) => s.name !== name),
				);
				return new Response(null, { status: 204 });
			}
		}
		const hostedMatch = /^projects\/([^/]+)\/repo\/hosted$/.exec(p);
		if (hostedMatch && m === "POST") {
			const i = this.projects.findIndex((x) => x.id === hostedMatch[1]);
			const cur = this.projects[i];
			if (!cur) return json({ code: "not_found", message: "项目不存在" }, 404);
			if (cur.archivedAt)
				return json({ code: "project_archived", message: "项目已归档" }, 409);
			if (cur.repoUrl || cur.hosted)
				return json({ code: "repo_exists", message: "项目已有仓库" }, 409);
			const next: Project = {
				...cur,
				hosted: true,
				cloneUrl: hostedCloneUrl(cur.id),
				baseBranch: cur.baseBranch || "main",
				updatedAt: Date.now(),
			};
			this.projects[i] = next;
			return json(next, 201);
		}
		// 推送后 Webhook（M24 阶段 ③）：校验同服务端；密钥省略 = 不改、空串 = 清除；DELETE 幂等
		const hookMatch = /^projects\/([^/]+)\/webhook$/.exec(p);
		if (hookMatch && (m === "PUT" || m === "DELETE")) {
			const i = this.projects.findIndex((x) => x.id === hookMatch[1]);
			const cur = this.projects[i];
			if (!cur) return json({ code: "not_found", message: "项目不存在" }, 404);
			if (m === "DELETE") {
				const { webhook: _gone, ...rest } = cur;
				this.projects[i] = rest;
				return new Response(null, { status: 204 });
			}
			const b = (await body()) as Schemas["ProjectWebhookInput"];
			// 不用 URL.canParse（Chrome 120+）：mock 也跑在 CI 的 Android 模拟器（WebView 113）里
			let u: URL | null = null;
			try {
				u = new URL(b.url);
			} catch {
				// 不是合法地址：下面按 null 拒收
			}
			if (
				!u ||
				(u.protocol !== "http:" && u.protocol !== "https:") ||
				!u.host ||
				u.username ||
				u.password ||
				b.url.length > 2048
			)
				return json(
					{
						code: "invalid_request",
						message: "url 必须是不带用户名密码的 http(s) 地址",
					},
					400,
				);
			if (!cur.hosted)
				return json(
					{
						code: "repo_not_hosted",
						message: "只有托管仓库的项目能设置 Webhook",
					},
					409,
				);
			const next: Project = {
				...cur,
				webhook: {
					...cur.webhook,
					url: b.url,
					hasSecret:
						b.secret === undefined
							? (cur.webhook?.hasSecret ?? false)
							: b.secret !== "",
				},
			};
			this.projects[i] = next;
			return json(next);
		}
		const projectMatch = /^projects\/([^/]+)$/.exec(p);
		if (projectMatch) {
			const i = this.projects.findIndex((x) => x.id === projectMatch[1]);
			const cur = this.projects[i];
			if (!cur) return json({ code: "not_found", message: "project" }, 404);
			if (m === "PATCH") {
				const { archived, githubListen, ifUpdatedAt, confirmRepoId, ...b } =
					(await body()) as Schemas["ProjectPatch"];
				if (ifUpdatedAt !== undefined && ifUpdatedAt !== cur.updatedAt)
					return json(
						{ code: "project_changed", message: "项目刚在别处改过" },
						409,
					);
				const bad =
					badGitPair(b.gitAuthorName, b.gitAuthorEmail) ??
					badWarmOrbs(b.warmOrbs);
				if (bad) return bad;
				// M24 阶段 ③：托管项目不能改用外部仓库地址，基线分支不能清空
				if (cur.hosted && b.repoUrl)
					return json(
						{
							code: "repo_hosted",
							message: "托管仓库的项目不能改用外部仓库地址",
						},
						409,
					);
				if (cur.hosted && b.baseBranch === "")
					return json(
						{
							code: "invalid_request",
							message: "托管仓库的基线分支不能清空",
						},
						400,
					);
				const next: Project = {
					...cur,
					updatedAt: Math.max(Date.now(), cur.updatedAt + 1),
				};
				for (const [k, v] of Object.entries(b)) {
					const key = k as keyof Project;
					// 空串清除；null（agentAutoResume）改回继承
					if (v === "" || v === null) delete next[key];
					else Object.assign(next, { [key]: v });
				}
				if (archived !== undefined)
					next.archivedAt = archived ? Date.now() : undefined;
				// M14：仓库地址变了就重新绑定；回流开关合并进绑定
				if (
					confirmRepoId !== undefined ||
					(b.repoUrl !== undefined && b.repoUrl !== cur.repoUrl)
				) {
					const gh = this.github.projectGitHub(next.repoUrl);
					if (
						confirmRepoId !== undefined &&
						(!cur.github?.repoId ||
							cur.github.bound ||
							!b.repoUrl ||
							!gh?.bound ||
							gh.repoId !== confirmRepoId)
					)
						return json(
							{ code: "github_repo_unavailable", message: "请重新选择仓库" },
							409,
						);
					if (gh) next.github = gh;
					else delete next.github;
				}
				if (githubListen && next.github)
					next.github = { ...next.github, listen: githubListen };
				this.projects[i] = next;
				return json(next);
			}
			if (m === "DELETE") {
				this.projects.splice(i, 1);
				return new Response(null, { status: 204 });
			}
			return json(cur);
		}
		if (
			p === "settings/agent-identity" ||
			p === "settings/assistant-identity"
		) {
			const assistant = p === "settings/assistant-identity";
			const key = assistant ? "assistantIdentity" : "agentIdentity";
			if (m === "PUT") {
				const b = (await body()) as Schemas["AssistantIdentity"];
				// Agent 身份只取名字与头像
				const v = assistant
					? botIdentity(b)
					: botIdentity({
							name: b.name,
							avatarIcon: b.avatarIcon,
							avatarImage: b.avatarImage,
						});
				if ("error" in v) return v.error;
				this[key] = v.identity;
				// 主 Bot 身份变了：推给全部连接（Bot 用 update_profile 自己改时同样会推）
				if (assistant)
					this.broadcast({
						type: "assistant.identity.changed",
						botId: "bot_primary",
					});
			}
			return json(assistant ? this.shownAssistant() : this[key]);
		}
		if (p === "models/catalog") {
			if (url.searchParams.get("refresh") === "true")
				this.catalogFetchedAt = Date.now();
			return json({
				models: this.catalogModels(),
				fetchedAt: this.catalogFetchedAt,
				stale: false,
			} satisfies Schemas["ModelCatalog"]);
		}
		if (p === "settings/user-identity") {
			if (m === "PUT") {
				const av = avatarFields((await body()) as Schemas["AvatarIdentity"]);
				if ("error" in av) return av.error;
				this.userIdentity = av.avatar;
			}
			return json(this.userIdentity);
		}
		if (p === "settings/role-identities") {
			if (m === "PUT") {
				const b = (await body()) as Schemas["RoleIdentityInput"];
				const role = typeof b.role === "string" ? b.role : "";
				if (!role.trim() || role.length > 128 || CONTROL_CHARS.test(role))
					return json({ code: "invalid_request", message: "role 无效" }, 400);
				const av = avatarFields(b);
				if ("error" in av) return av.error;
				if (!av.avatar.avatarIcon && !av.avatar.avatarImage)
					delete this.roleAvatars[role];
				else if (!MOCK_CYCLE.includes(role))
					return json(
						{ code: "invalid_request", message: "role 不在 cycleOrder 里" },
						400,
					);
				else this.roleAvatars[role] = av.avatar;
				return json(this.roleIdentity(role));
			}
			return json(this.roleIdentities());
		}
		if (p === "settings/agent-avatars") {
			if (m === "PUT") {
				const b = (await body()) as Schemas["AgentAvatarInput"];
				const name = typeof b.name === "string" ? b.name : "";
				if (
					!name.trim() ||
					new TextEncoder().encode(name).length > 128 ||
					CONTROL_CHARS.test(name)
				)
					return json({ code: "invalid_request", message: "name 无效" }, 400);
				const av = avatarFields(b);
				if ("error" in av) return av.error;
				if (!av.avatar.avatarIcon && !av.avatar.avatarImage)
					delete this.agentAvatars[name];
				else if (
					!this.agentAvatarList().agents.some(
						(a) => a.name === name && a.source !== "orphan",
					)
				)
					return json(
						{ code: "invalid_request", message: "没有这个 agent" },
						400,
					);
				else this.agentAvatars[name] = av.avatar;
				return json(
					this.agentAvatarList().agents.find((a) => a.name === name) ?? {
						name,
						source: "orphan",
					},
				);
			}
			return json(this.agentAvatarList());
		}
		// 输入框 `@` 线程作用域的候选（同 orynd `listMentionableThreads`）：工作线程列亲属、同项目、同 Space 的（双方有一边在
		// 全自动 orb 上时只列亲属，runner 线程不列）；Space 协调对话列本 Space 的非 runner 线程；主 Bot 列全部，其它 Bot 列它派出的
		const mentionable = p.match(/^threads\/([^/]+)\/mentionable-threads$/);
		if (mentionable && m === "GET") {
			const self = this.threads.get(decodeURIComponent(mentionable[1] ?? ""));
			if (!self) return json({ code: "not_found", message: "线程不存在" }, 404);
			const kind = self.kind ?? "work";
			const auto = (t: Thread) =>
				!!t.orbId && this.orbs.get(t.orbId)?.automation === true;
			const allowed = (t: Thread): boolean => {
				if (kind === "assistant")
					return (
						(self.botId ?? PRIMARY_BOT_ID) === PRIMARY_BOT_ID ||
						t.originBotId === self.botId
					);
				if (t.cwd) return false;
				if (kind === "space")
					return !!self.spaceId && t.spaceId === self.spaceId;
				if (t.parentThreadId === self.id || self.parentThreadId === t.id)
					return true;
				if (auto(self) || auto(t)) return false;
				return (
					(!!self.projectId && t.projectId === self.projectId) ||
					(!!self.spaceId && t.spaceId === self.spaceId)
				);
			};
			const at = (t: Thread) => t.lastMessageAt ?? t.updatedAt;
			// 同 orynd：先按标题过滤、按最近活动排序（不看置顶），再取前 100 条
			const q = (url.searchParams.get("q") ?? "").trim().toLowerCase();
			const threadIds = [...this.threads.values()]
				.filter(
					(t) =>
						t.id !== self.id &&
						(t.kind ?? "work") === "work" &&
						!t.archivedAt &&
						(!q || t.title.toLowerCase().includes(q)) &&
						allowed(t),
				)
				.sort((a, b) => at(b) - at(a))
				.slice(0, 100)
				.map((t) => t.id);
			return json({ threadIds } satisfies Schemas["MentionableThreadList"]);
		}
		// 首页输入框的线程候选（同 orynd `listNewThreadMentionableThreads`）：全局助手列全部工作线程；工作线程列同项目与
		// 所挂关联项目的（全自动 orb 上的、runner 线程不列；mock 不校验关联关系）
		if (p === "mentionable-threads" && m === "GET") {
			const assistant = url.searchParams.get("target") === "assistant";
			const projectId = url.searchParams.get("projectId") ?? "";
			const projects = projectId
				? new Set([projectId, ...url.searchParams.getAll("linkedProjectId")])
				: new Set<string>();
			const q = (url.searchParams.get("q") ?? "").trim().toLowerCase();
			const at = (t: Thread) => t.lastMessageAt ?? t.updatedAt;
			const threadIds = [...this.threads.values()]
				.filter(
					(t) =>
						(t.kind ?? "work") === "work" &&
						!t.archivedAt &&
						(!q || t.title.toLowerCase().includes(q)) &&
						(assistant ||
							(!t.cwd &&
								!!t.projectId &&
								projects.has(t.projectId) &&
								!(t.orbId && this.orbs.get(t.orbId)?.automation))),
				)
				.sort((a, b) => at(b) - at(a))
				.slice(0, 100)
				.map((t) => t.id);
			return json({ threadIds } satisfies Schemas["MentionableThreadList"]);
		}
		// 新建线程的命令补全（同 orynd `listSlashCommands`）：mock 固定给两个技能、一条文件命令与一条 MCP prompt
		if (p === "slash-commands" && m === "GET")
			return json({
				commands: [
					{
						name: "skill:code-review",
						description: "按团队规范审查当前分支的改动",
						hint: "arguments",
						source: "skill",
					},
					{
						name: "skill:release-notes",
						description: "根据最近的提交整理发布说明",
						hint: "arguments",
						source: "skill",
					},
					{
						name: "deploy",
						description: "构建并部署到指定环境",
						hint: "<env>",
						source: "file",
					},
					{
						name: "github:triage",
						description: "分拣新开的 issue",
						source: "mcp_prompt",
					},
				],
			} satisfies Schemas["SlashCommandList"]);
		if (p === "settings/composer") {
			if (m === "PUT") {
				const b = (await body()) as Schemas["ComposerPrefs"];
				if (b.defaultTarget !== "role" && b.defaultTarget !== "assistant")
					return json(
						{ code: "invalid_request", message: "defaultTarget 无效" },
						400,
					);
				this.composerPrefs = { defaultTarget: b.defaultTarget };
			}
			return json(this.composerPrefs);
		}
		if (p === "settings/language") {
			if (m === "PUT") {
				const b = (await body()) as Schemas["LanguageSettings"];
				if (b.language !== "zh-CN" && b.language !== "en")
					return json(
						{ code: "invalid_request", message: "language 无效" },
						400,
					);
				this.languageSettings = { language: b.language };
			}
			return json(this.languageSettings);
		}
		if (p === "settings/ai-data-consent") {
			const c = this.aiConsent;
			if (m === "PUT") {
				const b = (await body()) as Schemas["AiDataConsentUpdate"];
				c.consentedAt = Date.now();
				c.consentedRecipientIds = [...new Set(b.recipientIds)].sort();
			} else if (m === "DELETE") {
				c.consentedAt = null;
				c.consentedRecipientIds = [];
			}
			c.required = !c.consentedRecipientIds.includes("web:public");
			return json(c);
		}
		if (p === "settings/health") {
			if (m === "PUT") {
				const b = (await body()) as Schemas["HealthSettingsUpdate"];
				this.healthSettings = b.enabled
					? {
							consentedAt: this.healthSettings.consentedAt ?? Date.now(),
							lastSyncAt: Date.now(),
							metrics: ["steps", "heartRate", "sleep", "workouts"],
						}
					: { consentedAt: null, lastSyncAt: null, metrics: [] };
			}
			return json(this.healthSettings);
		}
		if (p === "settings/generative-ui") {
			if (m === "PUT") {
				const b = (await body()) as Schemas["GenerativeUISettings"];
				if (typeof b.enabled !== "boolean")
					return json(
						{ code: "invalid_request", message: "enabled 必须是布尔值" },
						400,
					);
				this.generativeUiSettings = { enabled: b.enabled };
			}
			return json(this.generativeUiSettings);
		}
		if (p === "settings/quota-recovery" && (m === "GET" || m === "PUT")) {
			if (m === "PUT") {
				const enabled = (await body())?.enabled;
				if (typeof enabled !== "boolean")
					return json(
						{ code: "invalid_request", message: "enabled 须为布尔值" },
						400,
					);
				this.quotaRecoverySettings = { enabled };
				if (!enabled) {
					for (const t of this.threads.values()) {
						if (t.recovery?.actions.includes("stop_waiting"))
							this.stopRecovery(t.id, "disabled");
					}
				}
			}
			return json(this.quotaRecoverySettings);
		}
		if (p === "settings/agent-auto-resume") {
			if (m === "PUT") {
				const b = (await body()) as Schemas["AgentAutoResumeSettings"];
				if (typeof b.enabled !== "boolean")
					return json(
						{ code: "invalid_request", message: "enabled 须为布尔值" },
						400,
					);
				this.agentAutoResumeSettings = { enabled: b.enabled };
			}
			return json(this.agentAutoResumeSettings);
		}
		if (p === "server/ops-settings") {
			if (m === "PATCH") {
				const b = (await body()) as Record<string, unknown>;
				const changes: [string, number | boolean | null][] = [];
				for (const [section, group] of Object.entries(b)) {
					if (!group || typeof group !== "object" || Array.isArray(group))
						return json(
							{ code: "invalid_request", message: `${section} 必须是对象` },
							400,
						);
					for (const [name, v] of Object.entries(group)) {
						const path = `${section}.${name}`;
						const ok =
							path in OPS_KEYS &&
							(v === null ||
								(name === "wakeOnFocus"
									? typeof v === "boolean"
									: Number.isInteger(v) && (v as number) >= 0));
						if (!ok)
							return json(
								{ code: "invalid_request", message: `${path} 无效` },
								400,
							);
						if (
							section === "statsRetention" &&
							typeof v === "number" &&
							v > 0 &&
							v < 86_400_000
						)
							return json(
								{
									code: "invalid_request",
									message: `stats.retention.${name.replace(/Ms$/, "")} 必须为 0 或不短于 24h`,
								},
								400,
							);
						changes.push([path, v as number | boolean | null]);
					}
				}
				// 叠上后 reclaim_notice 须小于非 0 的 reclaim_after（同 config.Workspace.validate）
				const ws = (name: "reclaimAfterMs" | "reclaimNoticeMs"): number => {
					const path = `workspace.${name}`;
					const c = changes.find(([k]) => k === path);
					const v = c ? c[1] : this.opsOverrides.get(path)?.value;
					return typeof v === "number" ? v : OPS_YAML.workspace[name];
				};
				const reclaim = ws("reclaimAfterMs");
				if (reclaim > 0 && ws("reclaimNoticeMs") >= reclaim)
					return json(
						{
							code: "invalid_request",
							message:
								"workspace.reclaim_notice 必须小于 workspace.reclaim_after",
						},
						400,
					);
				const at = Date.now();
				for (const [path, v] of changes) {
					if (v === null) this.opsOverrides.delete(path);
					else this.opsOverrides.set(path, { value: v, at });
				}
			}
			const effective = structuredClone(OPS_YAML);
			const sections = effective as unknown as Record<
				string,
				Record<string, number | boolean>
			>;
			let updatedAt: number | null = null;
			for (const [path, o] of this.opsOverrides) {
				const [section = "", name = ""] = path.split(".");
				const group = sections[section];
				if (group) group[name] = o.value;
				updatedAt = Math.max(updatedAt ?? 0, o.at);
			}
			const state: Schemas["OpsSettingsState"] = {
				effective,
				yaml: OPS_YAML,
				overridden: [...this.opsOverrides.keys()]
					.map((k) => OPS_KEYS[k] ?? k)
					.sort(),
				updatedAt,
			};
			return json(state);
		}
		if (p === "settings/selection-actions") {
			if (m === "PUT") {
				const next = normalizeSelectionActions(await body());
				if (typeof next === "string")
					return json({ code: "invalid_request", message: next }, 400);
				this.selectionActions = next;
			}
			return json(this.selectionActions);
		}
		if (p === "settings/git-identity") {
			if (m === "PUT") {
				const b = (await body()) as Schemas["GitIdentity"];
				const name = String(b.name ?? "").trim();
				const email = String(b.email ?? "").trim();
				if (!name || !email.includes("@"))
					return json(
						{ code: "invalid_request", message: "git 名字与邮箱无效" },
						400,
					);
				this.gitIdentity = { name, email };
			} else if (m === "DELETE") {
				this.gitIdentity = undefined;
				return new Response(null, { status: 204 });
			}
			return json(this.gitIdentity ? { identity: this.gitIdentity } : {});
		}
		const questionsRes = await this.ownerQuestions.handle(p, m, body);
		if (questionsRes) return questionsRes;
		const heldRes = await this.heldAnswers.handle(p, m, body);
		if (heldRes) return heldRes;
		const resultRes = this.threadResults.handle(p, m);
		if (resultRes) return resultRes;
		const todosRes = await this.projectTodos.handle(p, m, body);
		if (todosRes) return todosRes;
		const linksRes = await this.projectLinks.handle(p, m, body);
		if (linksRes) return linksRes;
		const repoRes = await this.repo.handle(req, p, m, url);
		if (repoRes) return repoRes;
		const githubRes = await this.github.handle(p, m, body, url);
		if (githubRes) return githubRes;
		const sshRes = await this.ssh.handle(req, p, m, url);
		if (sshRes) return sshRes;
		const boxRes = await this.boxes.handle(req, p, m, url);
		if (boxRes) return boxRes;
		const sandboxRes = this.sandboxes.handle(p, m, url);
		if (sandboxRes) return sandboxRes;
		const memoryRes = await this.memory.handle(p, m, body, url);
		if (memoryRes) return memoryRes;
		const ownerMemoryRes = await this.ownerMemory.handle(p, m, body, url);
		if (ownerMemoryRes) return ownerMemoryRes;
		const runnerRes = await this.handleRunnerFetch(p, m, body);
		if (runnerRes) return runnerRes;
		if (p === "providers/overview" && m === "GET")
			return json(
				buildMockProvidersOverview({
					providers: () => providers,
					orbs: () => [...this.orbs.values()],
					threads: () => [...this.threads.values()],
					projects: () => this.projects,
				}),
			);
		if (p === "providers" && m === "GET") return json({ providers });
		if (p === "providers" && m === "POST") {
			const b = await body();
			return json(
				{
					provider: {
						...providers[0],
						id: `prov_${this.idSeq++}`,
						name: String(b.name),
					},
					token: "opv_mock_ONLY_SHOWN_ONCE",
				},
				201,
			);
		}
		if (p === "devices" && m === "GET") {
			return json({
				devices: [
					{
						id: "dev_1",
						name: "laptop-cli",
						kind: "cli",
						platform: "linux-x64",
						createdAt: NOW - 86_400_000,
						lastSeenAt: NOW - 600_000,
						current: false,
					},
					{
						id: "dev_2",
						name: "iPad",
						kind: "mobile",
						platform: "ios",
						createdAt: NOW - 7 * 86_400_000,
						lastSeenAt: NOW - 3 * 3_600_000,
					},
				],
			});
		}
		const pairMatch = /^devices\/pair\/([A-Z0-9-]+)$/.exec(p);
		if (pairMatch && m === "GET") {
			if (pairMatch[1] !== "ABCD-EFGH")
				return json({ code: "not_found", message: "unknown pairing" }, 404);
			return json({
				code: "ABCD-EFGH",
				name: "laptop-cli",
				kind: "cli",
				platform: "linux-x64",
				ip: "203.0.113.7",
				userAgent: "oryn/0.1.0 (linux; amd64)",
				createdAt: Date.now() - 30_000,
				expiresAt: Date.now() + 570_000,
			});
		}
		if (p === "devices/pair/approve")
			return new Response(null, { status: 204 });
		if (p === "secrets" && m === "GET")
			return json({ secrets: GLOBAL_SECRETS });
		if (p.startsWith("secrets/")) return new Response(null, { status: 204 });
		if (p === "agent-config/files") {
			return json({
				files: Object.entries(this.files).map(([path, content]) => ({
					path,
					size: content.length,
					mode: 420,
					sha256: "0".repeat(64),
					updatedAt: NOW - 3_600_000,
				})),
			});
		}
		if (p.startsWith("agent-config/files/")) {
			const fp = decodeURIComponent(p.slice("agent-config/files/".length));
			if (m === "GET")
				return new Response(this.files[fp] ?? "", {
					status: this.files[fp] === undefined ? 404 : 200,
				});
			if (m === "PUT") {
				const before = this.files[fp];
				this.files[fp] = await req.text();
				this.noteOmpHomeChange(fp, before);
				return json({
					file: {
						path: fp,
						size: this.files[fp]?.length ?? 0,
						mode: 420,
						sha256: "0".repeat(64),
						updatedAt: Date.now(),
					},
					extractedSecrets: [],
					warnings: [],
				});
			}
			if (m === "DELETE") {
				const before = this.files[fp];
				delete this.files[fp];
				this.noteOmpHomeChange(fp, before);
				return new Response(null, { status: 204 });
			}
		}
		if (p === "agent-config/batch" && m === "POST") {
			const batch = (await req.json()) as Schemas["AgentConfigBatch"];
			const taken = (batch.requireAbsent ?? []).find((a) =>
				Object.keys(this.files).some(
					(fp) => fp === a || fp.startsWith(`${a}/`),
				),
			);
			if (taken !== undefined)
				return json({ code: "exists", message: `目标已存在：${taken}` }, 409);
			const deleted: string[] = [];
			for (const d of batch.delete ?? [])
				for (const fp of Object.keys(this.files))
					if (fp === d || fp.startsWith(`${d}/`)) {
						const before = this.files[fp];
						delete this.files[fp];
						this.noteOmpHomeChange(fp, before);
						deleted.push(fp);
					}
			const written = (batch.files ?? []).map((f) => {
				const before = this.files[f.path];
				this.files[f.path] =
					f.encoding === "base64" ? atob(f.content) : f.content;
				this.noteOmpHomeChange(f.path, before);
				return {
					path: f.path,
					size: this.files[f.path]?.length ?? 0,
					mode: f.mode ?? 420,
					sha256: "0".repeat(64),
					updatedAt: Date.now(),
				};
			});
			return json({
				files: written,
				deleted: deleted.filter((d) => this.files[d] === undefined).sort(),
				extractedSecrets: [],
				warnings: [],
			});
		}
		if (p === "agent-config/apply-status" && m === "GET")
			return json(this.applyStatus());
		if (p === "agent-config/restart-sessions" && m === "POST") {
			const now = Date.now();
			for (const entry of this.applyRestarts.values())
				entry.scheduledAt ??= now;
			return json({
				threadIds: [...this.applyRestarts.keys()].sort(),
			});
		}
		if (p === "orbs" && m === "GET")
			return json({ orbs: [...this.orbs.values()] });
		const metricsMatch = /^orbs\/([^/]+)\/metrics$/.exec(p);
		if (metricsMatch) {
			const samples = Array.from({ length: 60 }, (_, i) => {
				const ts = Date.now() - (59 - i) * 30_000;
				return {
					ts,
					// 单核 = 100：4 核里用掉约 0.4–1.3 核
					cpuPct: 2 * (18 + 30 * Math.abs(Math.sin(i / 6)) + (i % 7) * 2),
					cpuLimitCores: 4,
					memUsedMB: 2100 + 400 * Math.sin(i / 11) + i * 6,
					memCacheMB: 1800 + 300 * Math.cos(i / 9),
					memLimitMB: 8192,
					diskUsedMB: 5400,
					netRxBytes: i * 120_000,
					netTxBytes: i * 40_000,
				};
			});
			return json({ orbId: metricsMatch[1], step: 30, samples });
		}
		const runsMatch = /^orbs\/([^/]+)\/setup-runs(?:\/([^/]+)\/log)?$/.exec(p);
		if (runsMatch && m === "GET") {
			const runs = this.setupRuns.get(runsMatch[1] ?? "") ?? [];
			if (!runsMatch[2]) return json({ runs: runs.slice(0, 20) });
			const log = runs.some((r) => r.id === runsMatch[2])
				? this.setupLogs.get(runsMatch[2])
				: undefined;
			if (log === undefined)
				return json({ code: "not_found", message: "setup run" }, 404);
			return new Response(log, {
				headers: { "Content-Type": "text/plain; charset=utf-8" },
			});
		}
		// orb 热换（M37）：受理、取消、回滚；阶段推进见 `runSwap`
		const swapMatch = /^orbs\/([^/]+)\/swap(\/rollback)?$/.exec(p);
		if (swapMatch) {
			const orb = this.orbs.get(swapMatch[1] ?? "");
			if (!orb) return json({ code: "not_found", message: "orb" }, 404);
			if (swapMatch[2]) return m === "POST" ? this.rollbackSwap(orb) : null;
			if (m === "DELETE") return this.cancelSwap(orb);
			if (m === "POST") return this.startSwap(orb, await body());
			return null;
		}
		const resizeMatch =
			/^orbs\/([^/]+)\/resize\/([^/]+)\/(decision|restore)$/.exec(p);
		if (resizeMatch && m === "POST") {
			const orb = this.orbs.get(resizeMatch[1] ?? "");
			if (!orb) return json({ code: "not_found", message: "orb" }, 404);
			return resizeMatch[3] === "restore"
				? this.restoreResize(orb, resizeMatch[2] ?? "")
				: this.decideResize(orb, resizeMatch[2] ?? "", await body());
		}
		const orbMatch = /^orbs\/([^/]+)$/.exec(p);
		if (orbMatch && m === "GET") {
			const orb = this.orbs.get(orbMatch[1] ?? "");
			return orb ? json(orb) : json({ code: "not_found", message: "orb" }, 404);
		}
		const orbAction = /^orbs\/([^/]+)\/(pause|resume)$/.exec(p);
		if (orbAction) {
			const orb = this.orbs.get(orbAction[1] ?? "");
			if (!orb) return json({ code: "not_found", message: "orb" }, 404);
			if (orb.kind === "runner")
				return json({ code: "runner_unsupported", message: "runner" }, 409);
			if (orb.box)
				return json(
					{
						code: "orb_is_box",
						message: "this orb is a box; use /api/v1/boxes",
					},
					409,
				);
			const next = {
				...orb,
				state:
					orbAction[2] === "pause" ? ("frozen" as const) : ("ready" as const),
				stateChangedAt: Date.now(),
			};
			this.orbs.set(orb.id, next);
			this.broadcast({ type: "orb", orb: next });
			return json(next, 202);
		}
		const renew = /^orbs\/([^/]+)\/renew$/.exec(p);
		if (renew) {
			const orb = this.orbs.get(renew[1] ?? "");
			if (!orb) return json({ code: "not_found", message: "orb" }, 404);
			if (!orb.missing)
				return json({ code: "orb_not_missing", message: "orb" }, 409);
			const now = Date.now();
			const swap = {
				id: `swp_mock${now}`,
				kind: "renew" as const,
				stage: "create_orb" as const,
				fromOrbId: orb.id,
				targetProvider: orb.providerId,
				targetType: orb.type,
				threadIds: [...this.threads.values()]
					.filter((x) => x.orbId === orb.id)
					.map((x) => x.id),
				cancellable: false,
				createdAt: now,
				updatedAt: now,
			};
			const next = { ...orb, swap };
			this.orbs.set(orb.id, next);
			this.broadcast({ type: "orb", orb: next });
			return json(swap, 202);
		}
		const svcRes = await this.handleServiceFetch(req, p, m, url);
		if (svcRes) return svcRes;
		if (p === "threads" && m === "GET") {
			const archived = url.searchParams.get("archived") === "true";
			// project=none 只留无项目线程；其它值按项目 id 过滤；不给则不过滤
			const project = url.searchParams.get("project");
			// linkedProject（M53）：只留挂载了该项目的线程
			const linkedProject = url.searchParams.get("linkedProject");
			return json({
				threads: [...this.threads.values()].filter(
					(t) =>
						Boolean(t.archivedAt) === archived &&
						(project === null ||
							(project === "none" ? !t.projectId : t.projectId === project)) &&
						(linkedProject === null ||
							(t.linkedRepos?.some((r) => r.projectId === linkedProject) ??
								false)),
				),
			});
		}
		const attRes = await this.handleAttachmentFetch(req, p, m, url);
		if (attRes) return attRes;
		if (p === "threads" && m === "POST") {
			const b = await body();
			// 从项目待办派发：先预检待办（不白建 orb），建好后把待办挂到新线程
			const todoId = typeof b.todoId === "string" ? b.todoId : undefined;
			if (todoId) {
				const bad = this.projectTodos.checkLinkable(b.projectId, todoId);
				if (bad) return bad;
			}
			const res = this.postThread(b);
			if (res.status === 201) this.clearHomeDraft(b.homeDraft);
			if (todoId && res.status === 201) {
				const { thread } = (await res.clone().json()) as { thread: Thread };
				this.projectTodos.link(String(b.projectId), todoId, thread.id);
			}
			return res;
		}
		if (p === "recovery/login" && m === "GET") {
			const provider = url.searchParams.get("provider");
			if (!provider?.trim())
				return json({ code: "invalid_request", message: "provider" }, 400);
			return json(
				Array.from(this.threads.values()).flatMap((t) => {
					const r = t.recovery;
					return !t.archivedAt &&
						r?.provider === provider &&
						r.reason === "login_ready"
						? [
								{
									threadId: t.id,
									id: r.id,
									revision: r.revision,
									title: t.title,
								},
							]
						: [];
				}),
			);
		}
		if (p === "recovery/login" && m === "POST") {
			const { provider, action, items } = await body();
			const bad = () =>
				json({ code: "invalid_request", message: "items" }, 400);
			if (
				typeof provider !== "string" ||
				!provider.trim() ||
				(action !== "continue" && action !== "dismiss") ||
				!Array.isArray(items) ||
				!items.length
			)
				return bad();
			const seen = new Set<string>();
			for (const item of items) {
				if (
					!item ||
					typeof item.threadId !== "string" ||
					!item.threadId ||
					seen.has(item.threadId) ||
					typeof item.id !== "string" ||
					!item.id ||
					!Number.isSafeInteger(item.revision) ||
					item.revision < 1
				)
					return bad();
				seen.add(item.threadId);
			}
			const results = [];
			for (const { threadId, id, revision } of items) {
				const t = this.threads.get(threadId);
				const r = t?.recovery;
				if (
					!t ||
					t.archivedAt ||
					!r ||
					r.id !== id ||
					r.revision !== revision ||
					r.provider !== provider ||
					r.phase !== "stopped" ||
					!(
						r.reason === "login_ready" ||
						(action === "continue" &&
							(r.reason === "login_dismissed" || r.reason === "disabled"))
					)
				) {
					results.push({
						threadId,
						status: "changed",
						reason: "recovery_changed",
					});
					continue;
				}
				results.push({
					threadId,
					status: action === "continue" ? "continued" : "dismissed",
				});
				const now = Date.now();
				this.upsertThread({
					...t,
					recovery:
						action === "dismiss"
							? { ...r, revision: revision + 1, reason: "login_dismissed" }
							: {
									...r,
									revision: revision + 1,
									phase: "waiting",
									reason:
										r.reason === "disabled"
											? "manual_continue"
											: "login_continue",
									since: now,
									checkAt: now,
									resumeAt: r.reason === "disabled" ? now : undefined,
									attempt: 0,
									wakeAttempts: 0,
									actions: ["stop_waiting", "change_role"],
								},
				});
			}
			return json(results);
		}
		const recoveryAction =
			/^threads\/([^/]+)\/recovery\/(stop|role|retry)$/.exec(p);
		if (recoveryAction && m === "POST") {
			const data = await body();
			const { id, revision } = data ?? {};
			const action = recoveryAction[2];
			const thread = this.threads.get(recoveryAction[1] ?? "");
			if (!thread) return json({ code: "not_found", message: "thread" }, 404);
			if (
				typeof id !== "string" ||
				!id ||
				typeof revision !== "number" ||
				!Number.isSafeInteger(revision) ||
				revision < 1
			)
				return json(
					{ code: "invalid_request", message: "等待标识或版本无效" },
					400,
				);
			const { recovery } = thread;
			const stale = (code: string) => json({ code, message: code }, 409);
			if (!recovery || thread.archivedAt) return stale("recovery_gone");
			if (id !== recovery.id) return stale("recovery_replaced");
			const canStop = recovery.actions.includes("stop_waiting");
			if (recovery.phase === "resuming" && !canStop)
				return stale("recovery_sent");
			if (action === "stop" && !canStop) return stale("recovery_gone");
			if (revision !== recovery.revision) return stale("recovery_changed");
			if (action === "stop") {
				this.stopRecovery(thread.id, "owner_stopped");
			} else {
				if (
					!recovery.actions.includes(
						action === "role" ? "change_role" : "retry",
					)
				)
					return stale("recovery_gone");
				const selection =
					action === "role" ? resolveMockSelection(data) : undefined;
				if (
					selection &&
					"code" in selection &&
					selection.code === "invalid_request"
				)
					return json({ code: selection.code, message: selection.error }, 400);
				// 换代后不沿用旧额度窗口或定时，仍指向原来的失败消息。
				const now = Date.now();
				const next: Schemas["ThreadRecovery"] = {
					id: `rec_${this.idSeq++}`,
					entryId: recovery.entryId,
					revision: revision + 1,
					phase: "waiting",
					reason: "manual_retry",
					provider: recovery.provider,
					model: recovery.model,
					role: recovery.role,
					since: now,
					resumeAt: now,
					attempt: 0,
					maxAttempts: recovery.maxAttempts,
					wakeAttempts: 0,
					actions: ["stop_waiting", "change_role"],
				};
				if (selection) {
					if ("code" in selection || this.legacyThreads.has(thread.id)) {
						this.upsertThread({
							...thread,
							recovery: {
								...next,
								phase: "stopped",
								reason: "model_unavailable",
								resumeAt: undefined,
								actions: ["change_role", "retry"],
							},
						});
						return stale("model_unavailable");
					}
					const { pick, role } = selection;
					const result = this.applyModelSelection(thread.id, pick, role);
					const { provider, id: model } = pick.model;
					this.upsertThread({
						...(this.threads.get(thread.id) ?? thread),
						model: { provider, id: model },
						modelRole: role,
						modelRoleAlias: pick.alias,
						thinkingLevel: result.thinkingLevel,
						recovery: {
							...next,
							revision: next.revision + 1,
							reason: "model_selected",
							provider,
							model,
							role,
							actions: ["stop_waiting"],
						},
					});
				} else this.upsertThread({ ...thread, recovery: next });
			}
			return new Response(null, { status: 204 });
		}
		const refsMatch = /^threads\/([^/]+)\/refs\/resolve$/.exec(p);
		if (refsMatch && m === "POST") {
			const tid = refsMatch[1] ?? "";
			if (!this.threads.has(tid))
				return json({ code: "not_found", message: "thread" }, 404);
			const b = await body();
			const refs = Array.isArray(b.refs)
				? b.refs.filter((r): r is string => typeof r === "string")
				: [];
			if (refs.length === 0 || refs.length > 100)
				return json({ code: "invalid_request", message: "refs" }, 400);
			return json({
				refs: resolveMockRefs(tid, refs, {
					threads: this.threads,
					projects: this.projects,
					artifact: (id) => this.artifacts.lookup(id),
					box: (name) => this.boxes.refInfo(name),
					item: (n) => this.workItems.refInfo(n),
				}),
			});
		}
		const blobMatch = /^blobs\/([0-9a-f]{64})$/.exec(p);
		if (blobMatch && m === "GET")
			return (
				embedBlobResponse(blobMatch[1] ?? "") ??
				json({ code: "not_found", message: "blob" }, 404)
			);
		const spotlight = /^threads\/([^/]+)\/entries\/(\d+)\/spotlight$/.exec(p);
		if (spotlight && m === "GET") {
			const row = this.entries
				.get(TOOL_ZOO_THREAD)
				?.find((e) => e.seq === Number(spotlight[2]));
			if (
				spotlight[1] === TOOL_ZOO_THREAD &&
				row &&
				url.searchParams.get("variant") === "original"
			) {
				const index = url.searchParams.get("commandIndex");
				const payload = JSON.stringify(row.payload);
				if (index === null && payload.includes("local://3.log"))
					return json({ text: ZOO_SPOTLIGHT_TEXT, truncated: false });
				if (
					payload.includes("local://5.log") &&
					(index === null || index === "0")
				) {
					const text = "正在尝试第 2 次重连\n连接恢复";
					return json({
						text: index === null ? text : `连接超时，等待重试\n${text}`,
						truncated: false,
					});
				}
			}
			return json({ code: "not_found", message: "spotlight" }, 404);
		}
		const entriesMatch = /^threads\/([^/]+)\/entries$/.exec(p);
		if (entriesMatch && m === "GET") {
			const list = this.entries.get(entriesMatch[1] ?? "");
			if (!list) return json({ code: "not_found", message: "thread" }, 404);
			const q = url.searchParams;
			if (q.has("after") && q.has("before"))
				return json(
					{ code: "invalid_request", message: "after and before" },
					400,
				);
			const limit = Math.min(500, Math.max(1, Number(q.get("limit") ?? 200)));
			const last = list[list.length - 1];
			let page: Entry[];
			let hasMore: boolean;
			if (q.has("before")) {
				// M19 向前翻页：seq < before 的最近 limit 条，升序
				const earlier = list.filter((e) => e.seq < Number(q.get("before")));
				page = earlier.slice(-limit);
				hasMore = earlier.length > limit;
			} else {
				const rest = list.filter((e) => e.seq > Number(q.get("after") ?? 0));
				page = rest.slice(0, limit);
				hasMore = rest.length > limit;
			}
			return json({
				entries: page,
				hasMore,
				lastSeq: last?.seq ?? 0,
				leafEntryId: this.leafOf(entriesMatch[1] ?? "", list),
			});
		}
		const mainMsgMatch = /^threads\/([^/]+)\/main-messages$/.exec(p);
		if (mainMsgMatch && m === "GET") {
			const tid = mainMsgMatch[1] ?? "";
			const t = this.threads.get(tid);
			if (!t) return json({ code: "not_found", message: "thread" }, 404);
			const page = mockMainMessages(this.entries.get(tid) ?? []);
			return json(t.main ? page : { items: [], speechSince: page.speechSince });
		}
		const titlesMatch = /^threads\/([^/]+)\/turn-titles(\/backfill)?$/.exec(p);
		if (titlesMatch) {
			const tid = titlesMatch[1] ?? "";
			const t = this.threads.get(tid);
			if (!t) return json({ code: "not_found", message: "thread" }, 404);
			if (titlesMatch[2] && m === "POST")
				return t.main
					? new Response(null, { status: 202 })
					: json(
							{ code: "invalid_request", message: "not a main conversation" },
							400,
						);
			if (!titlesMatch[2] && m === "GET")
				return json(
					t.main ? mockTurnTitles(this.entries.get(tid) ?? []) : { items: [] },
				);
		}
		const composerMatch =
			/^(?:threads\/([^/]+)\/composer-draft|composer\/home-draft)(?:\/conflicts\/([^/]+)|\/(withheld(?:\/release)?|derivations))?$/.exec(
				p,
			);
		const historyMatch =
			/^(?:threads\/([^/]+)\/composer-draft|composer\/home-draft)\/image-history$/.exec(
				p,
			);
		if (historyMatch && m === "GET") {
			// 不翻转录：只看附件块里有没有列着它
			const refs = url.searchParams.getAll("ref");
			const log = JSON.stringify(this.entries.get(historyMatch[1] ?? "") ?? []);
			const files = refs.filter((r) => /^(att|afl)[_-]/.test(r));
			return json({
				history: files.some((r) => log.includes(r)) ? "sent" : "none",
				fileKept: files.some((r) => r.startsWith("afl")),
			});
		}
		if (composerMatch) {
			const tid = composerMatch[1] ?? "home";
			if (composerMatch[1] && !this.threads.has(tid))
				return json({ code: "not_found", message: "thread" }, 404);
			const cur = this.composerDrafts.get(tid) ?? {
				rev: 0,
				text: "",
				state: "",
				updatedAt: 0,
				conflicts: [],
			};
			if (composerMatch[2] && m === "DELETE") {
				const id = decodeURIComponent(composerMatch[2]);
				if (!cur.conflicts.some((c) => c.id === id))
					return json(
						{ code: "composer_conflict_not_found", message: "conflict" },
						404,
					);
				this.composerDrafts.set(tid, {
					...cur,
					conflicts: cur.conflicts.filter((c) => c.id !== id),
				});
				return new Response(null, { status: 204 });
			}
			if (composerMatch[3] === "derivations") {
				const b = (await body()) as Schemas["ComposerDerivationInput"];
				let source: Schemas["WithheldAttachments"]["source"];
				const res = this.changeWithheld(tid, b.device, b.parents, () => {
					source = this.withheld.derive(b, tid);
				});
				return res.ok ? json({ ...(await res.json()), source }) : res;
			}
			if (composerMatch[3]) {
				const b = (await body()) as Schemas["WithheldAttachmentsInput"];
				const release = composerMatch[3] !== "withheld";
				if (release && !b.withdraw) {
					let ok = true;
					const res = this.changeWithheld(tid, b.device, b.refs, () => {
						ok = this.withheld.confirm(b.refs, b.marks, b.seenRev ?? 0);
					});
					if (ok) return res;
					return json(
						{
							code: "withheld_changed",
							message: "redacted again",
							withheld: this.withheldRecord(tid),
						},
						409,
					);
				}
				return this.changeWithheld(tid, b.device, b.refs, () =>
					this.withheld.set(b.refs, b.marks, release, b.withdraw, tid),
				);
			}
			const full = (d: typeof cur): Schemas["ComposerDraft"] => ({
				...d,
				withheld: this.withheldRecord(tid),
			});
			if (m === "GET") return json(full(cur));
			if (m === "PUT") {
				// 同 orynd：基于当前版本才写入；内容相同视同已保存；其余存成冲突副本（空内容不存）
				const b = (await body()) as Schemas["ComposerDraftInput"];
				if (b.text === cur.text && b.state === cur.state)
					return json({ saved: true, draft: full(cur) });
				if (b.baseRev === cur.rev) {
					const next = {
						...cur,
						rev: cur.rev + 1,
						text: b.text,
						state: b.state,
						device: b.device,
						updatedAt: Date.now(),
						conflicts: cur.conflicts.filter(
							(c) => c.text !== b.text || c.state !== b.state,
						),
					};
					this.composerDrafts.set(tid, next);
					return json({ saved: true, draft: full(next) });
				}
				if (b.text === "" && b.state === "")
					return json({ saved: false, draft: full(cur) });
				const conflictId = `tcc_${++this.idSeq}`;
				const next = {
					...cur,
					conflicts: [
						...cur.conflicts.filter(
							(c) =>
								c.device !== b.device ||
								(c.id !== b.replaces &&
									(c.text !== b.text || c.state !== b.state)),
						),
						{
							id: conflictId,
							device: b.device,
							text: b.text,
							state: b.state,
							baseRev: b.baseRev,
							createdAt: Date.now(),
						},
					],
				};
				this.composerDrafts.set(tid, next);
				return json({ saved: false, conflictId, draft: full(next) });
			}
		}
		const draftsMatch = /^threads\/([^/]+)\/drafts$/.exec(p);
		if (draftsMatch && m === "GET") {
			const tid = draftsMatch[1] ?? "";
			if (!this.threads.has(tid))
				return json({ code: "not_found", message: "thread" }, 404);
			const drafts = [...(this.drafts.get(tid)?.values() ?? [])].sort(
				(a, b) => a.updatedAt - b.updatedAt,
			);
			return json({ drafts });
		}
		const draftMatch = /^threads\/([^/]+)\/drafts\/([^/]+)\/([^/]+)$/.exec(p);
		if (draftMatch && (m === "PUT" || m === "DELETE")) {
			const tid = draftMatch[1] ?? "";
			if (!this.threads.has(tid))
				return json({ code: "not_found", message: "thread" }, 404);
			const entryId = decodeURIComponent(draftMatch[2] ?? "");
			const block = decodeURIComponent(draftMatch[3] ?? "");
			const key = `${entryId}/${block}`;
			const byKey = this.drafts.get(tid) ?? new Map();
			this.drafts.set(tid, byKey);
			if (m === "DELETE") {
				if (!byKey.delete(key))
					return json({ code: "draft_not_found", message: "draft" }, 404);
				return new Response(null, { status: 204 });
			}
			// 同 orynd 的校验（不校验条目是否存在）
			const b = (await body()) as Partial<Schemas["ThreadDraftInput"]>;
			if (
				!/^\d{1,4}\.\d{1,4}$/.test(block) ||
				(b.kind !== "email" && b.kind !== "message" && b.kind !== "doc") ||
				typeof b.title !== "string" ||
				[...b.title].length > 200 ||
				typeof b.text !== "string" ||
				new TextEncoder().encode(b.text).length > 102_400
			)
				return json({ code: "invalid_draft", message: "draft" }, 400);
			const prev = byKey.get(key);
			const now = Date.now();
			const draft: Schemas["ThreadDraft"] = {
				entryId,
				block,
				kind: b.kind,
				title: b.title,
				text: b.text,
				// 时间戳单调递增：同一毫秒内连续保存也能区分新旧
				updatedAt: prev && now <= prev.updatedAt ? prev.updatedAt + 1 : now,
				...(prev?.deliveredAt !== undefined
					? { deliveredAt: prev.deliveredAt }
					: {}),
			};
			byKey.set(key, draft);
			return json(draft);
		}
		if (p === "workspace-archives/usage" && m === "GET")
			return json(this.archiveUsage());
		const linkedMatch = /^threads\/([^/]+)\/linked-repos$/.exec(p);
		if (linkedMatch && m === "POST") {
			const t = this.threads.get(linkedMatch[1] ?? "");
			if (!t) return json({ code: "not_found", message: "thread" }, 404);
			return this.mountLinkedRepo(t, await body());
		}
		const reviewMatch =
			/^threads\/([^/]+)\/(checks|review|review\/action)$/.exec(p);
		if (reviewMatch) {
			const t = this.threads.get(reviewMatch[1] ?? "");
			if (!t) return json({ code: "not_found", message: "thread" }, 404);
			if (reviewMatch[2] === "checks")
				return json({ checks: this.reviews.checks(t.id) });
			if (m === "GET") return json(this.reviews.detail(t.id));
			if (m === "PUT") {
				const r = this.reviews.settings(
					t.id,
					(await body()) as Schemas["ThreadReviewSettings"],
				);
				return r ? json(r) : json({ code: "invalid", message: "role" }, 400);
			}
			const r = this.reviews.act(
				t.id,
				(await body()) as Schemas["ThreadReviewActionRequest"],
			);
			return r
				? json(r)
				: json({ code: "review_step", message: "not now" }, 409);
		}
		const restoreMatch = /^threads\/([^/]+)\/workspace\/restore$/.exec(p);
		if (restoreMatch && m === "POST") {
			const t = this.threads.get(restoreMatch[1] ?? "");
			if (!t) return json({ code: "not_found", message: "thread" }, 404);
			return this.startRestore(t);
		}
		const messageMatch = /^threads\/([^/]+)\/messages$/.exec(p);
		if (messageMatch && m === "POST") {
			const t = this.threads.get(messageMatch[1] ?? "");
			if (!t)
				return json({ code: "not_found", message: "thread not found" }, 404);
			return this.postThreadMessage(t, await body());
		}
		const threadMatch = /^threads\/([^/]+)(?:\/(fork|wake))?$/.exec(p);
		if (threadMatch) {
			const id = threadMatch[1] ?? "";
			const t = this.threads.get(id);
			if (!t) return json({ code: "not_found", message: "thread" }, 404);
			if (threadMatch[2] === "fork") {
				// 工作区已保存（M39）：fork 不触发恢复，同 orynd 的 `workspace_saved`
				if (!t.orbId && t.workspace)
					return json(
						{
							code: "workspace_saved",
							message: "工作区已保存，发消息即可恢复",
						},
						409,
					);
				const b = await body();
				// box 上的线程（M23）：只能共用环境，子线程留在同一台 orb、沿用 cwd
				if (this.boxes.isBoxOrb(t.orbId)) {
					const orb = this.orbs.get(t.orbId ?? "");
					if (b.env === "copy" || !orb)
						return json(
							{
								code: "box_unsupported",
								message:
									"threads on a box cannot be forked with a copied environment; fork with env=share",
							},
							409,
						);
					const child = this.attachThread({ prompt: "" }, orb, {
						title: `fork：${t.title}`,
						parentThreadId: id,
						cwd: t.cwd,
					});
					this.boxes.threadsChanged(orb.id);
					return json({ thread: child }, 201);
				}
				const copy = this.createThread({
					prompt: "",
					title: `fork：${t.title}`,
					parent: id,
					env: b.env,
				});
				return json({ thread: copy }, 201);
			}
			if (threadMatch[2] === "wake") {
				// 工作区已保存（M39）：唤醒即恢复
				if (!t.orbId && t.workspace) {
					this.startRestore(t);
					return new Response(null, { status: 202 });
				}
				const orb = t.orbId ? this.orbs.get(t.orbId) : undefined;
				if (this.boxes.isStopped(t.orbId) && orb?.state !== "ready")
					return json(
						{
							code: "box_stopped",
							message: "this box is stopped; start it from the Boxes page",
						},
						409,
					);
				if (orb?.state === "failed") void this.recoverOrb(orb);
				else if (orb?.state === "frozen" || orb?.state === "stopped")
					void this.wakeOrb(orb);
				return new Response(null, { status: 202 });
			}
			if (m === "PATCH") {
				const b = await body();
				const next: Thread = { ...t, updatedAt: Date.now() };
				if (typeof b.title === "string")
					Object.assign(next, { title: b.title, titleSource: "user" });
				if (typeof b.pinned === "boolean") next.pinned = b.pinned;
				if (typeof b.muted === "boolean") next.muted = b.muted || undefined;
				if (typeof b.color === "string") next.color = b.color || undefined;
				if (Array.isArray(b.labels)) next.labels = b.labels as string[];
				if (typeof b.archived === "boolean")
					next.archivedAt = b.archived ? Date.now() : undefined;
				if (typeof b.snoozedUntil === "number")
					next.snoozedUntil = b.snoozedUntil || undefined;
				if (typeof b.unread === "boolean") next.unread = b.unread;
				if (typeof b.spaceId === "string") {
					if (t.kind && t.kind !== "work")
						return json(
							{ code: "coordinator_restricted", message: "space chat" },
							400,
						);
					if (
						b.spaceId &&
						!this.automation.spaces.some((s) => s.id === b.spaceId)
					)
						return json({ code: "space_not_found", message: "space" }, 404);
					next.spaceId = b.spaceId || undefined;
				}
				if (b.shipped === true) {
					next.shippedAt = Date.now();
					next.archivedAt ??= Date.now();
				} else if (b.shipped === false) next.shippedAt = undefined;
				this.upsertThread(next);
				return json(next);
			}
			if (m === "DELETE") {
				this.threads.delete(id);
				this.boxes.threadsChanged(t.orbId);
				// 线程删除即撤销其全部分享（同 orynd 的级联删除）
				for (const s of [...this.shares.values()])
					if (s.threadId === id) this.revokeShare(s);
				for (const [aid, a] of this.attachments)
					if (a.meta.threadId === id) this.attachments.delete(aid);
				this.broadcast({
					type: "index.patch",
					upsert: [],
					remove: [id],
					rev: ++this.rev,
				});
				return new Response(null, { status: 204 });
			}
			return json(t);
		}
		return json({ code: "not_found", message: `mock: ${m} ${p}` }, 404);
	}

	/** 受管服务（列表、启停、重启、日志）与 portal 公开 / 终止（计划 M4 1.1）。 */
	private async handleServiceFetch(
		req: Request,
		p: string,
		m: string,
		url: URL,
	): Promise<Response | null> {
		const svc =
			/^orbs\/([^/]+)\/services(?:\/([^/]+)\/(start|stop|restart|log))?$/.exec(
				p,
			);
		const share = /^orbs\/([^/]+)\/portals\/(\d+)\/share$/.exec(p);
		const orb = this.orbs.get((svc ?? share)?.[1] ?? "");
		if (!svc && !share) return null;
		if (!orb) return json({ code: "not_found", message: "orb" }, 404);
		if (svc) {
			const [, , name, op] = svc;
			if (!name)
				return json({
					services: orb.services ?? [],
					portals: orb.portals ?? [],
				});
			const cur = orb.services?.find((s) => s.name === name);
			if (!cur)
				return json(
					{ code: "service_not_found", message: `service ${name}` },
					404,
				);
			if (op === "log") {
				if (url.searchParams.has("bg") && orb.state !== "ready")
					return json({ code: "orb_not_ready", message: orb.state }, 409);
				return new Response(this.serviceLogs.get(name) ?? "", {
					headers: { "Content-Type": "text/plain; charset=utf-8" },
				});
			}
			if (m !== "POST") return null;
			const running = op !== "stop";
			const { pid: _, error: __, exitCode: ___, ...rest } = cur;
			const next: Schemas["OrbService"] = running
				? {
						...rest,
						status: "running",
						pid: 5000 + this.idSeq++,
						restarts: op === "restart" ? cur.restarts : 0,
						startedAt: Date.now(),
					}
				: { ...rest, status: "stopped" };
			const log = this.serviceLogs.get(name) ?? "";
			this.serviceLogs.set(
				name,
				`${log}${running ? `[orbd] starting ${name} (port ${cur.port ?? 0})` : "[orbd] exited code=143 (signal: terminated)"}\n`,
			);
			this.setOrb({
				...orb,
				services: orb.services?.map((s) => (s.name === name ? next : s)),
			});
			return json(next);
		}
		const port = Number(share?.[2]);
		const portal = orb.portals?.find((x) => x.port === port);
		if (!portal)
			return json({ code: "portal_not_found", message: `port ${port}` }, 404);
		let next: Schemas["OrbPortal"];
		if (m === "PUT") {
			const b = (await req.json()) as Schemas["PortalShareRequest"];
			const sec = { "1h": 3600, "3h": 10_800, "1d": 86_400, "7d": 604_800 }[
				b.duration
			];
			if (!sec)
				return json({ code: "invalid_request", message: "duration" }, 400);
			next = { ...portal, public: { expiresAt: Date.now() + sec * 1000 } };
		} else if (m === "DELETE") {
			const { public: _, ...rest } = portal;
			next = rest;
		} else return null;
		this.setOrb({
			...orb,
			portals: orb.portals?.map((x) => (x.port === port ? next : x)),
		});
		return m === "PUT" ? json(next) : new Response(null, { status: 204 });
	}

	/**
	 * agent 换配置的申请与资源压力：`oryn.mock.resize` 决定主线程那台 orb 刷新后的样子——`pending`（就地生效）、
	 * `swap`（待批准，要换 orb）、`applying`、`applied`、`busy`（已扩容但占用放不下，「现在恢复」回 409）；缺省没有申请。
	 */
	private seedResize() {
		const scene = localStorage.getItem("oryn.mock.resize");
		const orbId = this.threads.get(MAIN_THREAD)?.orbId;
		const orb = orbId ? this.orbs.get(orbId) : undefined;
		if (!scene || !orb) return;
		const applied = scene === "applied" || scene === "busy";
		const now = Date.now();
		const resize: Schemas["OrbResize"] = {
			id: "rsz_01JD50RESIZE00000000000001",
			orbId: orb.id,
			threadId: MAIN_THREAD,
			fromType: orb.type,
			toType: "large",
			reason:
				"并行编译时 4 个核一直占满，任务在排队；链接阶段内存用到 7.6 GB，已经有一个 rustc 进程因为内存不足被杀。\n换成 large 后可以把 `cargo build -j8` 一次跑完，预计 20 分钟。",
			state: applied
				? "applied"
				: scene === "applying"
					? "applying"
					: "pending",
			mode: scene === "swap" ? "swap" : "live",
			...(scene === "busy"
				? { error: "内存占用 9.8 GB，放不进 medium 的 8 GB" }
				: {}),
			createdAt: now - 60_000,
			...(applied ? { appliedAt: now - 30_000 } : {}),
		};
		this.orbs.set(orb.id, {
			...orb,
			...(applied ? this.typeSpec(orb, resize.toType) : {}),
			resize,
			...(scene === "applied"
				? {}
				: { pressure: scene === "busy" ? ["tmp", "disk"] : ["cpu", "memory"] }),
		});
	}

	private typeSpec(orb: Orb, type: string): Partial<Orb> {
		const spec = providers
			.find((x) => x.id === orb.providerId)
			?.orbTypes.find((x) => x.name === type);
		return { type, ...(spec && { cpus: spec.cpus, memoryMB: spec.memoryMB }) };
	}

	/** 批准：`live` 停 `oryn.mock.swap-delay` 毫秒后生效，`swap` 转为一次热换；拒绝：收起申请。 */
	private decideResize(orb: Orb, id: string, b: Json): Response {
		const { resize, ...rest } = orb;
		if (resize?.id !== id || resize.state !== "pending")
			return json({ code: "resize_not_pending", message: "not pending" }, 409);
		if (b.decision === "decline") {
			this.setOrb(rest);
			return json({ ...resize, state: "declined" });
		}
		if (resize.mode === "swap") {
			const res = this.startSwap(rest, { type: resize.toType });
			return res.ok ? json({ ...resize, state: "swapped" }) : res;
		}
		const applying = { ...resize, state: "applying" as const };
		this.setOrb({ ...orb, resize: applying });
		const delay = Number(localStorage.getItem("oryn.mock.swap-delay") ?? 1500);
		void sleep(delay).then(() => {
			const cur = this.orbs.get(orb.id);
			if (cur?.resize?.id !== id) return;
			const { pressure: _, ...calm } = cur;
			this.setOrb({
				...calm,
				...this.typeSpec(cur, resize.toType),
				resize: { ...resize, state: "applied", appliedAt: Date.now() },
			});
		});
		return json(applying);
	}

	private restoreResize(orb: Orb, id: string): Response {
		const { resize, ...rest } = orb;
		if (resize?.id !== id || resize.state !== "applied")
			return json({ code: "resize_not_applied", message: "not applied" }, 409);
		if (resize.error)
			return json({ code: "resize_busy", message: "still in use" }, 409);
		this.setOrb({ ...rest, ...this.typeSpec(orb, resize.fromType) });
		return json({ ...resize, state: "restored" });
	}

	/** 热换（M37）的单号 */
	private swapSeq = 0;

	/**
	 * 受理热换：校验同 orynd（特殊 orb、搬迁中、同类型、未知 provider / 类型），然后后台推进阶段。
	 * 目标 provider 与来源不同 = 跨 provider（M39 `transfer`）：导出 → 建 orb → 导入 → 验证 → 切换，不拍快照。
	 */
	private startSwap(orb: Orb, b: Json): Response {
		if (
			orb.kind === "runner" ||
			orb.box ||
			orb.computer ||
			orb.sandbox ||
			orb.coordinator ||
			orb.pool ||
			orb.threadIds.length === 0
		)
			return json({ code: "swap_unsupported", message: "unsupported" }, 400);
		if (swapRunning(orb))
			return json({ code: "orb_swapping", message: "swapping" }, 409);
		const provider = typeof b.provider === "string" ? b.provider : "";
		const target = provider
			? providers.find((x) => x.id === provider || x.name === provider)
			: providers.find((x) => x.id === orb.providerId);
		if (!target)
			return json({ code: "invalid", message: `provider ${provider}` }, 400);
		const transfer = target.id !== orb.providerId;
		const type = typeof b.type === "string" ? b.type : "";
		const ot = target.orbTypes.find((x) => x.name === type);
		if (!ot) return json({ code: "invalid", message: `type ${type}` }, 400);
		if (!transfer && type === orb.type)
			return json({ code: "swap_same_type", message: "same type" }, 400);
		const now = Date.now();
		const op: Schemas["OrbSwap"] = {
			id: `swp_01JD37SWAP${String(++this.swapSeq).padStart(15, "0")}`,
			kind: transfer ? "transfer" : "snapshot",
			stage: "quiesce",
			fromOrbId: orb.id,
			targetProvider: target.id,
			targetType: type,
			threadIds: [...orb.threadIds],
			cancellable: true,
			createdAt: now,
			updatedAt: now,
		};
		this.setOrb({ ...orb, swap: op });
		const toId = `orb-01jd37sw${String(this.swapSeq).padStart(18, "0")}`;
		const stages: Schemas["OrbSwapStage"][] = transfer
			? ["export", "create_orb", "import", "probe", "rebind"]
			: ["snapshot", "create_orb", "probe", "rebind"];
		void this.runSwap(op, stages, {
			create_orb: (cur) => {
				const { rollback: _, swap: __, nestedDocker: ___, ...base } = cur;
				this.setOrb({
					...base,
					id: toId,
					type: ot.name,
					cpus: ot.cpus,
					memoryMB: ot.memoryMB,
					...(ot.features?.includes("docker") ? { nestedDocker: true } : {}),
					providerId: target.id,
					providerName: target.name,
					...(transfer
						? {}
						: {
								snapshotOf: `oryn-snap-${op.id.slice(4).toLowerCase()}`,
								snapshotKind: "swap" as const,
							}),
					state: "ready",
					stateChangedAt: Date.now(),
					createdAt: Date.now(),
					threadIds: [],
				});
				return toId;
			},
			done: (from, to) => {
				const until = Date.now() + 24 * 3600_000;
				this.setOrb({
					...to,
					threadIds: op.threadIds,
					rollback: { fromOrbId: from.id, until },
				});
				this.setOrb({
					...from,
					threadIds: [],
					state: "frozen",
					stateChangedAt: Date.now(),
				});
			},
		});
		return json(op, 202);
	}

	/** 取消：只在等待回合结束时接受。 */
	private cancelSwap(orb: Orb): Response {
		const swap = orb.swap;
		if (swap?.stage !== "quiesce")
			return json(
				{ code: "swap_not_cancellable", message: "not cancellable" },
				409,
			);
		const now = Date.now();
		const { swap: _, ...rest } = orb;
		this.setOrb(rest);
		return json({
			...swap,
			stage: "cancelled",
			cancellable: false,
			updatedAt: now,
			finishedAt: now,
		});
	}

	/** 回滚到保留的旧 orb：quiesce → create_orb（唤醒旧 orb）→ probe → rebind → done，被回滚掉的 orb 立即回收。 */
	private rollbackSwap(orb: Orb): Response {
		const old = orb.rollback && this.orbs.get(orb.rollback.fromOrbId);
		if (!orb.rollback || !old || orb.rollback.until <= Date.now())
			return json({ code: "swap_no_rollback", message: "no rollback" }, 409);
		if (swapRunning(orb))
			return json({ code: "orb_swapping", message: "swapping" }, 409);
		const now = Date.now();
		const op: Schemas["OrbSwap"] = {
			id: `swp_01JD37SWAP${String(++this.swapSeq).padStart(15, "0")}`,
			kind: "rollback",
			stage: "quiesce",
			fromOrbId: orb.id,
			toOrbId: old.id,
			targetProvider: old.providerId,
			targetType: old.type,
			threadIds: [...orb.threadIds],
			cancellable: true,
			createdAt: now,
			updatedAt: now,
		};
		const { rollback: _, ...rest } = orb;
		this.setOrb({ ...rest, swap: op });
		void this.runSwap(op, ["create_orb", "probe", "rebind"], {
			create_orb: () => {
				const cur = this.orbs.get(old.id) ?? old;
				this.setOrb({ ...cur, state: "ready", stateChangedAt: Date.now() });
				return old.id;
			},
			done: (from, to) => {
				this.setOrb({ ...to, threadIds: op.threadIds });
				this.setOrb({
					...from,
					threadIds: [],
					state: "deleted",
					stateChangedAt: Date.now(),
					deletedAt: Date.now(),
				});
			},
		});
		return json(op, 202);
	}

	/**
	 * 推进一次搬迁：每个阶段停 `oryn.mock.swap-delay` 毫秒（默认 1500，等待回合结束停两倍），被取消（来源 orb 上的
	 * `swap` 换了或没了）就停下。`create_orb` 回调建出 / 唤醒目标 orb 并返回其 id；`done` 时改绑线程、收起 `swap`。
	 */
	private async runSwap(
		start: Schemas["OrbSwap"],
		stages: Schemas["OrbSwapStage"][],
		hooks: {
			create_orb: (from: Orb) => string;
			done: (from: Orb, to: Orb) => void;
		},
	) {
		const delay = Number(localStorage.getItem("oryn.mock.swap-delay") ?? 1500);
		let op = start;
		const current = () => {
			const from = this.orbs.get(op.fromOrbId);
			return from?.swap?.id === op.id ? from : undefined;
		};
		const publish = (from: Orb) => {
			this.setOrb({ ...from, swap: op });
			const to = op.toOrbId ? this.orbs.get(op.toOrbId) : undefined;
			if (to) this.setOrb({ ...to, swap: op });
		};
		await sleep(delay * 2);
		for (const stage of stages) {
			const from = current();
			if (!from) return;
			op = { ...op, stage, cancellable: false, updatedAt: Date.now() };
			if (stage === "create_orb")
				op = { ...op, toOrbId: hooks.create_orb(from) };
			// 跨 provider：导出完成后给出中转归档（同 orynd 的 `SetSwapOpArchive`）
			if (stage === "create_orb" && op.kind === "transfer")
				op = {
					...op,
					archiveId: `wsa_01JD39XFER${String(this.swapSeq).padStart(16, "0")}`,
				};
			publish(from);
			await sleep(delay);
		}
		const from = current();
		const to = op.toOrbId ? this.orbs.get(op.toOrbId) : undefined;
		if (!from || !to) return;
		const { swap: _, ...fromRest } = from;
		const { swap: __, ...toRest } = to;
		// 先推目标 orb，线程改绑后页面立即能取到它
		hooks.done(fromRest, toRest);
		for (const tid of op.threadIds) {
			const t = this.threads.get(tid);
			if (t) this.upsertThread({ ...t, orbId: to.id });
		}
	}

	private setOrb(orb: Orb) {
		// M45：`screens[]` 里 main 一项的桌面镜像与顶层 `desktop` 相同
		const next: Orb =
			orb.screens && orb.desktop
				? {
						...orb,
						screens: orb.screens.map((s) =>
							s.id === MAIN_SCREEN ? { ...s, desktop: orb.desktop } : s,
						),
					}
				: orb;
		this.orbs.set(next.id, next);
		this.broadcast({ type: "orb", orb: next });
	}

	/** 进行中的工作区恢复（M39），按归档 id。 */
	private restoreOps = new Map<string, Schemas["OrbSwap"]>();

	/**
	 * 恢复已保存的工作区（M39 `restoreThreadWorkspace`，也由发消息、唤醒触发）：同一归档上已有恢复就加入它。
	 * 引用同一归档的线程一起进入 `restoring`，按 `create_orb → import → probe → rebind` 推进（每阶段停
	 * `oryn.mock.swap-delay`），完成后全部改绑到新 orb、去掉 `workspace`。
	 */
	private startRestore(t: Thread): Response {
		const ws = t.workspace;
		if (t.orbId)
			return json({ code: "conflict", message: "thread has an orb" }, 409);
		if (!ws) return json({ code: "no_orb", message: "no workspace" }, 409);
		const running = this.restoreOps.get(ws.archiveId);
		if (running) return json(running, 202);
		const now = Date.now();
		const seq = String(++this.swapSeq);
		const target = providers[0];
		const threadIds = [...this.threads.values()]
			.filter((x) => x.workspace?.archiveId === ws.archiveId)
			.map((x) => x.id);
		const op: Schemas["OrbSwap"] = {
			id: `swp_01JD37SWAP${seq.padStart(15, "0")}`,
			kind: "restore",
			stage: "create_orb",
			fromOrbId: `orb-01jd39gone${seq.padStart(16, "0")}`,
			targetProvider: target?.id ?? "",
			targetType: target?.defaultType ?? "medium",
			threadIds,
			cancellable: false,
			archiveId: ws.archiveId,
			createdAt: now,
			updatedAt: now,
		};
		this.restoreOps.set(ws.archiveId, op);
		for (const id of threadIds) {
			const th = this.threads.get(id);
			if (!th?.workspace) continue;
			const { error: _, ...rest } = th;
			const { errorCode: __, error: ___, ...saved } = th.workspace;
			this.upsertThread({
				...rest,
				state: "provisioning",
				stateChangedAt: now,
				workspace: { ...saved, state: "restoring" },
			});
		}
		void this.runRestore(op, `orb-01jd39rs${seq.padStart(18, "0")}`);
		return json(op, 202);
	}

	private async runRestore(start: Schemas["OrbSwap"], toId: string) {
		const delay = Number(localStorage.getItem("oryn.mock.swap-delay") ?? 1500);
		let op = start;
		for (const stage of ["create_orb", "import", "probe", "rebind"] as const) {
			op = { ...op, stage, updatedAt: Date.now() };
			if (stage === "create_orb") {
				this.setOrb({
					...makeOrb(toId, [], "ready"),
					stateChangedAt: Date.now(),
				});
				op = { ...op, toOrbId: toId };
			}
			this.restoreOps.set(op.archiveId ?? "", op);
			await sleep(delay);
		}
		const orb = this.orbs.get(toId);
		if (orb) this.setOrb({ ...orb, threadIds: op.threadIds });
		for (const id of op.threadIds) {
			const th = this.threads.get(id);
			if (!th) continue;
			const { workspace: _, ...rest } = th;
			this.upsertThread({
				...rest,
				orbId: toId,
				state: "idle",
				stateChangedAt: Date.now(),
			});
		}
		this.restoreOps.delete(op.archiveId ?? "");
	}

	/** 等线程的工作区恢复完成（线程挂上 orb）。 */
	private async releaseWhenRestored(threadId: string) {
		for (;;) {
			const t = this.threads.get(threadId);
			if (!t || t.orbId) return;
			await sleep(200);
		}
	}

	/** 工作区备份用量（M39 `getWorkspaceArchiveUsage`）：按线程上的 `workspace` 汇总，失败记录是固定样例。 */
	private archiveUsage(): Schemas["WorkspaceArchiveUsage"] {
		const archives = new Map<string, number>();
		for (const t of this.threads.values())
			if (t.workspace)
				archives.set(t.workspace.archiveId, t.workspace.sizeBytes);
		const gb = this.opsOverrides.get("workspace.archiveMaxTotalGb")?.value;
		const limitGb =
			typeof gb === "number" ? gb : OPS_YAML.workspace.archiveMaxTotalGb;
		const now = Date.now();
		return {
			count: archives.size,
			totalBytes: [...archives.values()].reduce((a, b) => a + b, 0),
			limitBytes: limitGb * 1024 ** 3,
			reclaimable: [...this.orbs.values()].filter(
				(o) =>
					o.state === "stopped" &&
					o.reclaimAt !== undefined &&
					o.reclaimAt <= now,
			).length,
			lastFailures: [
				{
					orbId: "orb-01jd39fail00000000000000001",
					archiveId: "wsa_01JD39WSA00000000000000009",
					purpose: "reclaim",
					errorCode: "verify_failed",
					error: "import into the restore-check sandbox: a file differs",
					at: NOW - 6 * 3600_000,
				},
				{
					orbId: M39_IDS.blockedOrb,
					purpose: "reclaim",
					errorCode: "incomplete",
					threadId: M39_IDS.blockedThread,
					threadTitle: "整理导出脚本",
					issues: RECLAIM_BLOCKED.issues,
					issueCount: RECLAIM_BLOCKED.issueCount,
					bytes: RECLAIM_BLOCKED.bytes,
					at: NOW - 30 * 3600_000,
				},
			],
		};
	}

	/** failed orb 重试：waking → connecting → resuming → ready，其线程回到 idle。 */
	private async recoverOrb(orb: Orb) {
		const { failureReason: _, ...rest } = orb;
		for (const state of [
			"waking",
			"connecting",
			"resuming",
			"ready",
		] as const) {
			await sleep(this.delay * 8);
			this.setOrb({ ...rest, state, stateChangedAt: Date.now() });
			if (state === "waking")
				for (const tid of orb.threadIds) {
					const t = this.threads.get(tid);
					if (!t) continue;
					const { error: __, ...clean } = t;
					this.upsertThread({ ...clean, state: "provisioning" });
				}
		}
		for (const tid of orb.threadIds) {
			const t = this.threads.get(tid);
			if (t) this.upsertThread({ ...t, state: "idle" });
		}
	}

	/** 冻结 / 停机的 orb 唤醒：waking → connecting → resuming → ready（终端随 omp 进程保留）。 */
	private async wakeOrb(orb: Orb) {
		for (const state of [
			"waking",
			"connecting",
			"resuming",
			"ready",
		] as const) {
			await sleep(this.delay * 6);
			const cur = this.orbs.get(orb.id) ?? orb;
			this.setOrb({ ...cur, state, stateChangedAt: Date.now() });
		}
	}

	/** 记一条手动重跑成功的 setup 运行并推送 orb 更新。 */
	private recordManualSetup(orbId: string) {
		const orb = this.orbs.get(orbId);
		if (!orb) return;
		const now = Date.now();
		const run: Schemas["OrbSetupRun"] = {
			id: `osr_mock${(this.idSeq++).toString(16)}`,
			orbId,
			phase: "setup",
			trigger: "manual",
			startedAt: now - 38_000,
			finishedAt: now,
			ok: true,
			setupRan: true,
			durationMs: 38_000,
			hasRepoScript: true,
			hasProjectScript: orb.lastSetup?.hasProjectScript ?? false,
		};
		this.setupRuns.set(orbId, [run, ...(this.setupRuns.get(orbId) ?? [])]);
		this.setupLogs.set(run.id, "[setup] + oryn orb setup run\n[setup] ok\n");
		this.setOrb({ ...orb, lastSetup: run, stateChangedAt: now });
	}

	/** 线程里的一个待答请求有了回答。 */
	private resolveUi(threadId: string, frame: Json, key?: string): void {
		const reqId = String(frame.id ?? "");
		this.answeredUi.set(threadId, [
			...(this.answeredUi.get(threadId) ?? []),
			{ requestId: reqId, key },
		]);
		this.pendingUi.set(
			threadId,
			(this.pendingUi.get(threadId) ?? []).filter((r) => r.id !== reqId),
		);
		this.broadcast(
			{ type: "ui.resolved", threadId, requestId: reqId },
			threadId,
		);
		this.waiters.get(reqId)?.(frame);
		this.waiters.delete(reqId);
		this.refreshThreadState(threadId);
	}

	/** 暂存的回答答的是哪个提问；审批、确认不能暂存。 */
	private heldTarget(
		b: Schemas["HoldAnswerRequest"],
	): ReturnType<ConstructorParameters<typeof MockHeldAnswers>[0]["target"]> {
		if (b.question) {
			const q = this.ownerQuestions.open.find((x) => x.id === b.question?.id);
			return q ? { threadId: q.threadId, requestId: q.id } : null;
		}
		if (b.notification) {
			const n = notificationOf(b.notification.id);
			if (!n?.threadId) return null;
			if (!n.quickAnswer?.ask) return "direct";
			return {
				threadId: n.threadId,
				requestId: String((n.request as Json | undefined)?.id ?? n.id),
				notificationId: n.id,
			};
		}
		const { threadId = "", response } = b.ui ?? {};
		const req = (this.pendingUi.get(threadId) ?? []).find(
			(r) => r.id === response?.id,
		);
		if (!req) return null;
		return "confirmed" in (response ?? {})
			? "direct"
			: { threadId, requestId: String(req.id) };
	}

	/** 登记一个新线程（空转录、默认会话状态）并推送 index.patch。 */
	private addThread(t: Thread) {
		this.entries.set(t.id, []);
		this.states.set(t.id, {
			...mainState(),
			todoPhases: [],
			contextUsage: { tokens: 0, contextWindow: 200_000, percent: 0 },
		});
		this.upsertThread(t);
	}

	/** 样例也要把卡挂在实际失败的助手消息上；普通模型错误只保留消息。 */
	private seedRecovery(scene: string) {
		const demo = this.threads.get(MAIN_THREAD);
		if (
			!demo?.model ||
			![
				"waiting",
				"stopped",
				"login_ready",
				"unsafe_retry",
				"resuming",
				"model_error",
			].includes(scene)
		)
			return;
		const since = Date.now();
		const entryId = this.appendEntry(
			demo.id,
			assistant([], since, {
				stopReason: "error",
				errorMessage:
					scene === "model_error"
						? "模型响应失败"
						: scene === "login_ready"
							? "登录已失效"
							: "模型额度用完了",
				...this.turnModel(demo.id),
			}),
		);
		demo.state = "error";
		if (scene === "model_error") return;
		const r: Schemas["ThreadRecovery"] = {
			id: scene === "login_ready" ? "rec_login" : "rec_demo",
			entryId,
			revision: 1,
			phase: "stopped",
			reason: scene,
			provider: demo.model.provider,
			model: demo.model.id,
			role: demo.modelRole,
			since,
			attempt: 0,
			maxAttempts: 3,
			wakeAttempts: 0,
			actions: ["continue", "change_role"],
		};
		if (scene === "waiting" || scene === "stopped") {
			const waiting = scene === "waiting";
			r.phase = scene;
			r.reason = waiting ? "quota" : "weekly";
			r.groupId = "demo";
			r.window = waiting
				? { label: "5 小时", windowMs: 18_000_000 }
				: { label: "7 天", windowMs: 604_800_000 };
			r.resumeAt = since + (waiting ? 2 * 60_000 : 3 * 86_400_000);
			if (waiting) r.checkAt = r.resumeAt;
			r.actions = waiting
				? ["stop_waiting", "change_role"]
				: ["change_role", "wait"];
		} else if (scene === "unsafe_retry") {
			r.actions = ["view_previous", "retry"];
		} else if (scene === "resuming") {
			demo.state = "working";
			r.phase = "resuming";
			r.reason = "quota";
			r.actions = [];
		}
		demo.recovery = r;
	}

	private stopRecovery(
		threadId: string,
		reason: "owner_took_over" | "owner_stopped" | "disabled",
	) {
		const t = this.threads.get(threadId);
		const r = t?.recovery;
		if (!t || !r || r.reason === "owner_took_over") return;
		this.upsertThread({
			...t,
			recovery: {
				...r,
				revision: r.revision + 1,
				phase: "stopped",
				reason,
				checkAt: undefined,
				resumeAt: undefined,
				wakeReason: undefined,
				actions:
					reason === "disabled"
						? ["continue", "change_role"]
						: reason === "owner_stopped"
							? ["change_role", "retry"]
							: [],
			},
		});
	}

	private upsertThread(input: Thread) {
		const was = this.threads.get(input.id);
		// 同 orynd：离开 working 即清空活动，状态一变就记下时刻
		const t = settleActivity(
			was &&
				was.state !== input.state &&
				was.stateChangedAt === input.stateChangedAt
				? { ...input, stateChangedAt: Date.now() }
				: input,
		);
		const prev = was?.state;
		this.threads.set(t.id, t);
		this.broadcast({
			type: "index.patch",
			upsert: [t],
			remove: [],
			rev: ++this.rev,
		});
		// 匿名分享连接只收标题 / 状态的变化
		for (const [s, sub] of this.publicSockets) {
			if (sub.threadId !== t.id) continue;
			if (sub.state === t.state && sub.title === t.title) continue;
			sub.state = t.state;
			sub.title = t.title;
			s.deliver({ type: "share.state", state: t.state, title: t.title });
		}
		this.reviews.changed(prev, t);
	}

	// ------------------------------------------------------------ 附件

	private async handleAttachmentFetch(
		req: Request,
		p: string,
		m: string,
		url: URL,
	): Promise<Response | null> {
		// 同 orynd.yaml 的 attachments.max_mb 缺省值（1 GiB）
		const maxBytes = 1024 * 1024 * 1024;
		if (p === "attachments/limits" && m === "GET") return json({ maxBytes });
		if (p === "intake/targets" && m === "GET")
			return json(
				intakeTargets({
					threads: this.threads.values(),
					bots: this.bots.activeBots(),
					botName: (id) => this.bots.name(id),
					spaces: this.automation.spaces,
					projects: this.projects,
					attachmentBytes: maxBytes,
				}),
			);
		if (p === "attachments" && m === "POST") {
			const data = await req.blob();
			if (data.size > maxBytes)
				return json({ code: "too_large", message: "attachment" }, 413);
			const name = (url.searchParams.get("name") ?? "file")
				.split("/")
				.pop() as string;
			const threadId = url.searchParams.get("threadId") ?? undefined;
			const ext = name.slice(name.lastIndexOf(".") + 1).toLowerCase();
			const mimeByExt: Record<string, string> = {
				png: "image/png",
				jpg: "image/jpeg",
				jpeg: "image/jpeg",
				gif: "image/gif",
				webp: "image/webp",
				pdf: "application/pdf",
				txt: "text/plain; charset=utf-8",
				md: "text/markdown; charset=utf-8",
			};
			const meta: Schemas["Attachment"] = {
				id: `att_${(this.idSeq++).toString(36).toUpperCase().padStart(26, "0")}`,
				name,
				mime: mimeByExt[ext] ?? "application/octet-stream",
				size: data.size,
				sha256: "0".repeat(64),
				createdAt: Date.now(),
				...(threadId ? { threadId } : {}),
			};
			this.attachments.set(meta.id, { meta, data });
			const itemKey = url.searchParams.get("itemKey");
			if (itemKey) this.withheld.link(itemKey, meta.id);
			return json(meta, 201);
		}
		const listMatch = /^threads\/([^/]+)\/attachments$/.exec(p);
		if (listMatch && m === "GET") {
			if (!this.threads.has(listMatch[1] ?? ""))
				return json({ code: "not_found", message: "thread" }, 404);
			return json({
				attachments: [...this.attachments.values()]
					.map((a) => a.meta)
					.filter((a) => a.threadId === listMatch[1]),
			});
		}
		// mock 的子 agent 不收插话
		if (/^threads\/[^/]+\/subagents\/[^/]+\/steers$/.test(p) && m === "GET")
			return json({ steers: [] });
		const attMatch = /^attachments\/([^/]+)(\/content)?$/.exec(p);
		if (!attMatch) return null;
		const a = this.attachments.get(attMatch[1] ?? "");
		if (!a) return json({ code: "not_found", message: "attachment" }, 404);
		if (attMatch[2] && m === "GET")
			return new Response(a.data, {
				headers: { "Content-Type": "application/octet-stream" },
			});
		if (!attMatch[2] && m === "DELETE") {
			this.attachments.delete(a.meta.id);
			return new Response(null, { status: 204 });
		}
		return null;
	}

	/**
	 * 同 orynd `takePendingDrafts`：把该线程尚未交给 agent 的改稿拼成 `<oryn-draft-edits>` 块追加到消息末尾
	 * （附件块之前），并标记为已送达。
	 */
	private withDraftEdits(threadId: string, message: string): string {
		const byKey = this.drafts.get(threadId);
		if (!byKey) return message;
		const due = [...byKey.entries()]
			.filter(
				([, d]) => d.deliveredAt === undefined || d.deliveredAt < d.updatedAt,
			)
			.sort(([, a], [, b]) => a.updatedAt - b.updatedAt);
		if (due.length === 0) return message;
		for (const [key, d] of due)
			byKey.set(key, { ...d, deliveredAt: d.updatedAt });
		const block = buildDraftEditsBlock(due.map(([, d]) => d));
		return message ? `${message}${block}` : block.replace(/^\n+/, "");
	}

	/**
	 * 模拟控制面投递：绑定到线程并在消息末尾追加 `<oryn-attachments>` 块（路径形如 orb 内的投递位置）；
	 * `extra` 是文件库文件的行（`orynFiles`，见 `MockLibrary.deliver`）。有附件属于别的线程时返回 null（投递失败）。
	 */
	private withAttachments(
		threadId: string,
		message: string,
		ids: unknown,
		extra: string[] = [],
	): string | null {
		const lines: string[] = [];
		for (const id of Array.isArray(ids) ? ids : []) {
			const a = this.attachments.get(String(id));
			if (!a || (a.meta.threadId && a.meta.threadId !== threadId)) return null;
			a.meta = { ...a.meta, threadId };
			lines.push(
				`- /home/user/.oryn/attachments/${threadId}/${a.meta.id}/${a.meta.name} (${a.meta.mime}, ${a.meta.size} bytes)`,
			);
		}
		lines.push(...extra);
		if (lines.length === 0) return message;
		const block = `<oryn-attachments>\nThe user attached these files. They are stored outside the repository; read them when relevant and do not copy them into the repository unless asked.\n${lines.join("\n")}\n</oryn-attachments>`;
		return message ? `${message}\n\n${block}` : block;
	}

	/** `POST threads/{id}/messages` 已受理的幂等键（按线程）；被拒的请求不记键，同 orynd 的 `CommandKeyed`。 */
	private readonly messageKeys = new Map<string, Set<string>>();

	/**
	 * `POST threads/{id}/messages`（M52）：主人身份发一条消息，同 orynd `internal/api/thread_messages.go`：
	 * 空消息、`/` 开头、key 不合法 → 400；归档 → 409；同一个 key 重发只投递一次；工作线程不收 `files`、
	 * 协调对话（助手、Bot、Space）不收 `attachments`。附件或文件找不到时 mock 同步回 404（orynd 的附件投递是异步失败）。
	 */
	private postThreadMessage(t: Thread, b: Json): Response {
		const message = typeof b.message === "string" ? b.message : "";
		const key = typeof b.key === "string" ? b.key : "";
		if (!message.trim())
			return json(
				{ code: "invalid_request", message: "message 不能为空" },
				400,
			);
		if (message.startsWith("/"))
			return json(
				{ code: "invalid_request", message: "message 不能以 / 开头" },
				400,
			);
		if (!/^[A-Za-z0-9_-]{8,64}$/.test(key))
			return json(
				{
					code: "invalid_request",
					message: "key 须为 8–64 个 [A-Za-z0-9_-] 字符",
				},
				400,
			);
		if (t.archivedAt)
			return json({ code: "archived", message: "thread is archived" }, 409);
		const accepted = { threadId: t.id, queued: true };
		const keys = this.messageKeys.get(t.id) ?? new Set<string>();
		if (keys.has(key)) return json(accepted, 202);
		if ((t.kind ?? "work") === "work") {
			if (Array.isArray(b.files) && b.files.length > 0)
				return json(
					{
						code: "invalid",
						message:
							"orynFiles is only accepted in assistant and Space conversations",
					},
					400,
				);
		} else if (Array.isArray(b.attachments) && b.attachments.length > 0)
			return json(
				{
					code: "coordinator_restricted",
					message: "coordinator conversations do not accept attachments",
				},
				400,
			);
		const files = this.library.deliver(t.id, b.files);
		if (!files)
			return json(
				{ code: "not_found", message: "library file not found" },
				404,
			);
		const text = this.withAttachments(
			t.id,
			this.withDraftEdits(t.id, message),
			b.attachments,
			files,
		);
		if (text === null)
			return json(
				{ code: "attachment_not_found", message: "attachment not found" },
				404,
			);
		keys.add(key);
		this.messageKeys.set(t.id, keys);
		this.stopRecovery(t.id, "owner_took_over");
		this.composer.learn(t.id, message);
		this.bots.endFirstRun(t.id);
		void this.runPrompt(t.id, text);
		return json(accepted, 202);
	}

	/** 一个输入框看得到的不可发送记录：自己登记的，加上本线程附件在别处登记的。 */
	private withheldRecord(scope: string): Schemas["WithheldAttachments"] {
		return this.withheld.record(
			(ref, at) =>
				at === scope || this.attachments.get(ref)?.meta.threadId === scope,
		);
	}

	private changeWithheld(
		scope: string,
		device: string,
		refs: readonly string[],
		change: () => void,
	): Response {
		const missing = refs.filter((ref) => {
			if (!ref.startsWith("att_")) return false;
			const a = this.attachments.get(ref);
			return !a || (a.meta.threadId && a.meta.threadId !== scope);
		});
		if (missing.length > 0)
			return json(
				{
					code: "attachment_not_found",
					message: "attachment not found",
					attachmentIds: missing,
				},
				404,
			);
		change();
		const event = {
			type: "composer.draft" as const,
			threadId: scope,
			rev: this.composerDrafts.get(scope)?.rev ?? 0,
			device,
			cause: "withheld" as const,
		};
		for (const s of this.sockets) s.deliver(event);
		return json(this.withheldRecord(scope));
	}

	/** 这批附件里不可发送的，点名给出错误；没有时返回 null。 */
	/** 收到过的 cmd 幂等键，供 `check: true` 核对 */
	private readonly commandKeys = new Set<string>();

	private withheldError(ids: unknown): Schemas["AttachmentRefsError"] | null {
		const hit = Array.isArray(ids)
			? ids.filter((id) => this.withheld.has(id))
			: [];
		return hit.length === 0
			? null
			: {
					code: "attachment_withheld",
					message: `not sent: the original of a redacted image is withheld (${hit.join(", ")})`,
					attachmentIds: hit,
				};
	}

	private clearHomeDraft(b: unknown) {
		const claim = b as Schemas["ComposerDraftClaim"] | undefined;
		const draft = this.composerDrafts.get("home");
		if (draft && draft.rev === claim?.rev)
			this.composerDrafts.set("home", {
				...draft,
				rev: draft.rev + 1,
				text: "",
				state: claim.kept ?? "",
				updatedAt: Date.now(),
			});
	}

	/** `POST threads` 按执行位置建线程（runner、box、已有 orb 或新 orb）。 */
	private postThread(b: Json): Response {
		const ids = Array.isArray(b.attachments) ? (b.attachments as string[]) : [];
		if (ids.some((a) => this.attachments.get(a)?.meta.threadId))
			return json({ code: "attachment_not_found", message: "attachment" }, 404);
		const withheld = this.withheldError(ids);
		if (withheld) return json(withheld, 409);
		// 挂到已有 orb 时沿用那台 orb 的 Profile，不解析项目默认（与 internal/threads 一致），不做冲突预检；
		// mock 照旧另起一台 orb 演示，给它一张不带 Profile 的桌面
		const executor = b.executor as Json | undefined;
		if (executor?.kind === "runner")
			return this.createRunnerThread(b, executor);
		if (executor?.kind === "box") {
			const target = this.boxes.threadTarget(
				String(executor.boxId ?? ""),
				typeof executor.app === "string" ? executor.app : undefined,
			);
			if (target instanceof Response) return target;
			const orb = this.orbs.get(target.orbId);
			if (!orb) return json({ code: "box_not_found", message: "box" }, 404);
			const t = this.attachThread(b, orb, { cwd: target.cwd });
			this.boxes.threadsChanged(orb.id);
			return json({ thread: t }, 201);
		}
		const existing = executor?.kind === "orb";
		const desktop = this.desktop.forNewOrb(
			existing ? { browserProfileId: "" } : b,
		);
		if (desktop instanceof Response) return desktop;
		return json({ thread: this.createThread(b, desktop) }, 201);
	}

	private createThread(
		b: Json,
		desktop?: (orb: Orb) => Schemas["OrbDesktop"],
	): Thread {
		const id = `T-mock-${(this.idSeq++).toString(16)}`;
		const orbId = `orb-mock${this.idSeq.toString().padStart(22, "0")}`;
		const prompt =
			this.withAttachments(
				id,
				typeof b.prompt === "string" ? b.prompt : "",
				b.attachments,
			) ?? "";
		const t: Thread = {
			id,
			title:
				typeof b.title === "string" && b.title
					? b.title
					: prompt.slice(0, 40) || "新线程",
			titleSource: "auto",
			state: "provisioning",
			stateChangedAt: Date.now(),
			pinned: false,
			labels: [],
			unread: false,
			createdAt: Date.now(),
			updatedAt: Date.now(),
			orbId,
			projectId: typeof b.projectId === "string" ? b.projectId : undefined,
			parentThreadId: typeof b.parent === "string" ? b.parent : undefined,
			portalUrlTemplate: MOCK_PORTAL_TEMPLATE,
			...this.newOrbLinkedRepos(b),
		};
		this.entries.set(id, []);
		if (orbId)
			for (const r of t.linkedRepos ?? []) seedLinkedRepo(orbId, r.mountName);
		this.states.set(id, {
			...mainState(),
			todoPhases: [],
			planModeEnabled: b.startMode === "plan",
			preciseModeEnabled: b.startMode === "precise",
			// goal 开场：同 Core 受理 set_goal{objective}，目标即首条任务
			goal:
				b.startMode === "goal" && prompt
					? {
							enabled: true,
							mode: "active",
							goal: {
								id: `goal-${id}`,
								objective: prompt,
								status: "active",
								tokensUsed: 0,
								timeUsedSeconds: 0,
								createdAt: Date.now(),
								updatedAt: Date.now(),
							},
						}
					: null,
			contextUsage: { tokens: 0, contextWindow: 200_000, percent: 0 },
		});
		if (b.startMode === "loop" && prompt) this.loopStarts.set(id, prompt);
		const orb = makeOrb(orbId, [id], "spawning");
		this.orbs.set(orbId, orb);
		this.upsertThread(t);
		if (b.review)
			this.reviews.settings(id, b.review as Schemas["ThreadReviewSettings"]);
		// 新 orb 都带桌面；Profile 在线程登记之后再定（持有者要带线程标题）
		if (desktop) orb.desktop = desktop(orb);
		void (async () => {
			for (const state of ["connecting", "setting_up", "ready"] as const) {
				await sleep(this.delay * 8);
				const next = { ...orb, state, stateChangedAt: Date.now() };
				this.orbs.set(orbId, next);
				this.broadcast({ type: "orb", orb: next });
			}
			this.upsertThread({
				...(this.threads.get(id) ?? t),
				state: "idle",
				...(t.linkedRepos
					? {
							linkedRepos: t.linkedRepos.map((r) => ({
								...r,
								state: "ready" as const,
							})),
						}
					: {}),
			});
			// 同 Core 受理 set_loop_mode：开启时推 loop_mode_update，随后把任务作为第一轮提交
			const loop = this.loopStarts.get(id);
			if (loop !== undefined)
				this.frame(id, {
					type: "loop_mode_update",
					state: { enabled: true, state: "running", prompt: loop },
				});
			await this.startFirstTurn(id, b.startMode, prompt);
		})();
		return t;
	}

	/**
	 * 新 orb 的工作线程挂载的关联仓库（M53，同 `internal/threads`）：`linkedProjects` 省略取项目里可用且缺省挂载的关联，
	 * 给了就按项目 id 取；先是 `pending`，orb 就绪时转 `ready`。
	 */
	private newOrbLinkedRepos(b: Json): Pick<Thread, "linkedRepos"> {
		const kind = (b.executor as Json | undefined)?.kind;
		if (typeof b.projectId !== "string" || (kind && kind !== "new_orb"))
			return {};
		const sel = Array.isArray(b.linkedProjects)
			? (b.linkedProjects as string[])
			: null;
		const repos = this.projectLinks
			.links(b.projectId)
			.filter(
				(l) =>
					l.available && (sel ? sel.includes(l.linkedProjectId) : l.autoMount),
			)
			.map((l): Schemas["LinkedRepo"] => ({
				projectId: l.linkedProjectId,
				projectName: l.linkedProjectName,
				mountName: l.mountName,
				...(l.repo ? { repo: l.repo } : {}),
				state: "pending",
			}));
		return repos.length > 0 ? { linkedRepos: repos } : {};
	}

	/**
	 * 主人在信息面板中途挂载（M53，同 `internal/threads.MountLinkedRepo`）：新挂载回 202（`pending`，片刻后转 `ready`），
	 * 已挂载回 200 与现有的那条；没有项目、项目没有这条可用关联、线程不在自己的 orb 上 → 400 `invalid`；orb 已回收 →
	 * 409 `workspace_saved`；已挂 8 个 → 409 `mount_limit`。
	 */
	private mountLinkedRepo(t: Thread, b: Json): Response {
		const invalid = (message: string) =>
			json({ code: "invalid", message }, 400);
		if (!t.projectId) return invalid("thread has no project");
		const orbId = t.orbId;
		if (!orbId)
			return t.workspace
				? json({ code: "workspace_saved", message: "orb released" }, 409)
				: invalid("thread has no orb");
		const orb = this.orbs.get(orbId);
		if (orb?.kind === "runner" || orb?.box)
			return invalid("linked repositories need the thread's own orb");
		const link = this.projectLinks
			.links(t.projectId)
			.find((l) => l.linkedProjectId === b.projectId);
		if (!link?.available)
			return invalid("project has no available linked repository");
		const repos = t.linkedRepos ?? [];
		const cur = repos.find((r) => r.projectId === link.linkedProjectId);
		if (cur) return json(cur);
		if (repos.length >= 8)
			return json({ code: "mount_limit", message: "8 mounted" }, 409);
		const repo: Schemas["LinkedRepo"] = {
			projectId: link.linkedProjectId,
			projectName: link.linkedProjectName,
			mountName: link.mountName,
			...(link.repo ? { repo: link.repo } : {}),
			state: "pending",
		};
		this.upsertThread({ ...t, linkedRepos: [...repos, repo] });
		seedLinkedRepo(orbId, repo.mountName);
		void (async () => {
			await sleep(this.delay * 8);
			const now = this.threads.get(t.id);
			if (!now) return;
			this.upsertThread({
				...now,
				linkedRepos: (now.linkedRepos ?? []).map((r) =>
					r.projectId === repo.projectId ? { ...r, state: "ready" } : r,
				),
			});
		})();
		return json(repo, 202);
	}

	// ------------------------------------------------------------ runner（M11b）

	/**
	 * orb 文件 / 改动接口的范围：runner 的 orb 必须带 `thread`（同 orynd 的 orb 代理），范围是线程的工作目录；
	 * box 线程（M23）带 `thread` 时工作目录换成线程的 cwd（`$HOME` 不变）。
	 */
	private runnerScope = (
		orbId: string,
		threadId: string | null,
	): { cwd: string } | { workdir: string } | Response | undefined => {
		const orb = this.orbs.get(orbId);
		if (orb?.box) {
			const t = threadId ? this.threads.get(threadId) : undefined;
			return t?.orbId === orbId && t.cwd ? { workdir: t.cwd } : undefined;
		}
		if (orb?.kind !== "runner") return undefined;
		if (!threadId)
			return json({ code: "thread_required", message: "thread" }, 400);
		const t = this.threads.get(threadId);
		if (!t || t.orbId !== orbId || !t.cwd)
			return json({ code: "invalid_request", message: "thread" }, 400);
		return { cwd: t.cwd };
	};

	/** `runners*` 与 `threads/{id}/worktree/remove`；其它请求返回 null。 */
	private async handleRunnerFetch(
		p: string,
		m: string,
		body: () => Promise<Json>,
	): Promise<Response | null> {
		if (p === "runners" && m === "GET")
			return json({
				runners: this.runners.map((r) => ({
					...r,
					online: this.orbs.get(r.orbId)?.state === "ready",
				})),
			});
		if (p === "runners" && m === "POST") {
			const name = String((await body()).name ?? "").trim();
			if (!name) return json({ code: "invalid_request", message: "name" }, 400);
			if (
				this.runners.some((r) => r.name === name) ||
				providers.some((x) => x.name === name)
			)
				return json(
					{ code: "conflict", message: `名称 ${name} 已被占用` },
					409,
				);
			const seq = (this.idSeq++).toString().padStart(14, "0");
			const runner: Schemas["Runner"] = {
				id: `prov_01JD2M11BMOCK${seq}`,
				name,
				online: false,
				orbId: `orb-01jd2m11bmock${seq}`,
				dirs: [],
				features: [],
				createdAt: Date.now(),
			};
			this.runners.push(runner);
			const orb = runnerOrb(runner, []);
			this.orbs.set(orb.id, orb);
			this.broadcast({ type: "orb", orb });
			return json({ runner, token: "ort_mock_ONLY_SHOWN_ONCE" }, 201);
		}
		const del = /^runners\/([^/]+)$/.exec(p);
		if (del && m === "DELETE") {
			const i = this.runners.findIndex((r) => r.id === del[1]);
			const runner = this.runners[i];
			if (!runner) return json({ code: "not_found", message: "runner" }, 404);
			this.runners.splice(i, 1);
			const orb = this.orbs.get(runner.orbId);
			if (orb) {
				const next: Orb = {
					...orb,
					state: "deleted",
					stateChangedAt: Date.now(),
					deletedAt: Date.now(),
				};
				this.orbs.set(orb.id, next);
				this.broadcast({ type: "orb", orb: next });
			}
			// 线程保留转录，`orbId` 置空（只读）
			for (const t of [...this.threads.values()])
				if (t.orbId === runner.orbId)
					this.upsertThread({ ...t, orbId: undefined, updatedAt: Date.now() });
			return new Response(null, { status: 204 });
		}
		const wt = /^threads\/([^/]+)\/worktree\/remove$/.exec(p);
		if (wt && m === "POST") {
			const t = this.threads.get(wt[1] ?? "");
			if (!t) return json({ code: "not_found", message: "thread" }, 404);
			if (!t.worktree)
				return json({ code: "conflict", message: "no worktree" }, 409);
			if (this.orbs.get(t.orbId ?? "")?.state !== "ready")
				return json({ code: "runner_offline", message: "runner" }, 409);
			this.upsertThread({ ...t, worktree: undefined, updatedAt: Date.now() });
			return new Response(null, { status: 204 });
		}
		return null;
	}

	/**
	 * 在 runner 上新建线程（同 internal/threads 的 runner 分支）：runner 须在线、`dir` 须在声明的目录之内
	 * （runner 上报 `any-dir` 时任意绝对路径都行）；
	 * 没要 worktree、没给 `shareDir` 而目录已被未归档线程占用 → 409 `dir_in_use`；要 worktree 时目录取 `<repo>-<name>`（重名加 `-2`…）。
	 */
	private createRunnerThread(b: Json, executor: Json): Response {
		const runner = this.runners.find((r) => r.id === executor.runnerId);
		if (!runner) return json({ code: "not_found", message: "runner" }, 404);
		const orb = this.orbs.get(runner.orbId);
		if (orb?.state !== "ready")
			return json({ code: "runner_offline", message: runner.name }, 409);
		const dir = String(executor.dir ?? "");
		const served = runner.dirs.find(
			(d) => dir === d.path || dir.startsWith(`${d.path}/`),
		);
		const anyDir = runner.features.includes("any-dir");
		if (
			!dir.startsWith("/") ||
			(!served && !anyDir) ||
			dir.split("/").includes("..")
		)
			return json({ code: "dir_not_served", message: dir }, 400);
		const open = [...this.threads.values()].filter(
			(t) => !t.archivedAt && t.orbId === orb.id,
		);
		let cwd = dir;
		let worktree: Thread["worktree"];
		const wt = executor.worktree as Json | undefined;
		if (wt) {
			const name = String(wt.name ?? "");
			if (!/^[A-Za-z0-9][A-Za-z0-9._-]{0,62}$/.test(name))
				return json(
					{
						code: "worktree_failed",
						message: `fatal: '${name}' is not a valid branch name`,
					},
					400,
				);
			if (!(served?.git && served.path === dir))
				return json(
					{
						code: "worktree_failed",
						message:
							"fatal: not a git repository (or any of the parent directories): .git",
					},
					400,
				);
			let n = 1;
			const taken = (d: string) => open.some((t) => t.cwd === d);
			while (taken(n === 1 ? `${dir}-${name}` : `${dir}-${name}-${n}`)) n++;
			const branch = n === 1 ? name : `${name}-${n}`;
			cwd = `${dir}-${branch}`;
			worktree = { repo: dir, dir: cwd, branch };
		} else if (executor.shareDir !== true) {
			const users = open.filter((t) => t.cwd === dir).map((t) => t.id);
			if (users.length > 0)
				return json(
					{
						code: "dir_in_use",
						message: `${dir} 已是其它线程的工作目录`,
						threadIds: users,
					},
					409,
				);
		}
		return json({ thread: this.attachThread(b, orb, { cwd, worktree }) }, 201);
	}

	/** 在已有的常驻 orb（runner、box）上建线程：不建 orb、不跑 setup，agent 直接启动。 */
	private attachThread(b: Json, orb: Orb, extra: Partial<Thread>): Thread {
		const id = `T-mock-${(this.idSeq++).toString(16)}`;
		const prompt =
			this.withAttachments(
				id,
				typeof b.prompt === "string" ? b.prompt : "",
				b.attachments,
			) ?? "";
		const t: Thread = {
			id,
			title:
				typeof b.title === "string" && b.title
					? b.title
					: prompt.slice(0, 40) || "新线程",
			titleSource: "auto",
			state: "provisioning",
			stateChangedAt: Date.now(),
			pinned: false,
			labels: [],
			unread: false,
			createdAt: Date.now(),
			updatedAt: Date.now(),
			orbId: orb.id,
			projectId: typeof b.projectId === "string" ? b.projectId : undefined,
			...extra,
		};
		this.entries.set(id, []);
		this.states.set(id, {
			...mainState(),
			preciseModeEnabled: b.startMode === "precise",
			todoPhases: [],
			contextUsage: { tokens: 0, contextWindow: 200_000, percent: 0 },
		});
		const next = { ...orb, threadIds: [...orb.threadIds, id] };
		this.orbs.set(orb.id, next);
		this.broadcast({ type: "orb", orb: next });
		this.upsertThread(t);
		void (async () => {
			await sleep(this.delay * 4);
			this.upsertThread({ ...t, state: "idle" });
			await this.startFirstTurn(id, b.startMode, prompt);
		})();
		return t;
	}

	private async startFirstTurn(id: string, mode: unknown, prompt: string) {
		if (mode === "precise") this.appendRaw(id, "mode_change", { mode });
		if (mode === "guided-goal")
			await this.runPrompt(id, prompt, { guided: true });
		else if (prompt) await this.runPrompt(id, prompt);
	}

	// ------------------------------------------------------------ WS

	connect(socket: MockSocket) {
		if (socket.url?.includes("/api/v1/public/shares/")) {
			this.connectPublic(socket, socket.url);
			return;
		}
		this.sockets.add(socket);
		this.subs.set(socket, new Set());
		socket.deliver({
			type: "index",
			// 同 orynd（`Service.Index`）：归档的也在索引里
			threads: [...this.threads.values()],
			rev: this.rev,
		});
	}

	/**
	 * 匿名分享 WS（同 orynd `ServePublic`）：只接受未撤销的实时分享；先发 `share.snapshot`，
	 * 再按 200 条一批补发 `after` 之后的公开条目，之后只转发白名单内的消息。
	 */
	private connectPublic(socket: MockSocket, raw: string) {
		const u = new URL(raw, this.origin());
		const slug = /^\/api\/v1\/public\/shares\/([0-9a-f]{32})\/ws$/.exec(
			u.pathname,
		)?.[1];
		const share = slug ? this.activeShareBySlug(slug) : undefined;
		const t = share && this.threads.get(share.threadId);
		if (!share || !t || share.mode !== "live") {
			setTimeout(() => socket.close?.(), 0);
			return;
		}
		this.publicSockets.set(socket, {
			shareId: share.id,
			threadId: t.id,
			state: t.state,
			title: t.title,
		});
		const scope = this.shareScope(share);
		socket.deliver({
			type: "share.snapshot",
			title: t.title,
			state: t.state,
			leafEntryId: scope.leaf,
			lastSeq: scope.until,
			transcriptRev: 0,
			fullReplay: false,
			live: (this.liveFrames.get(t.id) ?? []).filter(
				(f) => PUBLIC_FRAMES[String(f.type)],
			),
			subagents: [],
		});
		const after = Number(u.searchParams.get("after") ?? 0);
		const rest = scope.entries.filter((e) => e.seq > after);
		for (let i = 0; i < rest.length; i += 200) {
			const batch = rest.slice(i, i + 200);
			const end = i + 200 >= rest.length;
			socket.deliver({
				type: "entries",
				entries: batch.map((e) => this.publicEntry(share, e)),
				leafEntryId: scope.leaf,
				lastSeq: end ? scope.until : (batch[batch.length - 1]?.seq ?? 0),
			});
		}
	}

	/** 把线程消息转成匿名连接能收的形态（不带 threadId；帧只放白名单内的类型）。 */
	private toPublic(threadId: string, msg: Json) {
		for (const [s, sub] of this.publicSockets) {
			if (sub.threadId !== threadId) continue;
			const share = this.shares.get(sub.shareId);
			if (!share) continue;
			switch (msg.type) {
				case "entries":
					s.deliver({
						type: "entries",
						entries: (msg.entries as Entry[]).map((e) =>
							this.publicEntry(share, e),
						),
						leafEntryId: msg.leafEntryId,
						lastSeq: msg.lastSeq,
					});
					break;
				case "frame":
					if (PUBLIC_FRAMES[String((msg.frame as Json | undefined)?.type)])
						s.deliver({ type: "frame", frame: msg.frame });
					break;
				case "live.reset":
					s.deliver({ type: "live.reset" });
					break;
				case "transcript.reset":
					s.deliver({
						type: "transcript.reset",
						transcriptRev: msg.transcriptRev,
					});
					break;
			}
		}
	}

	disconnect(socket: MockSocket) {
		this.sockets.delete(socket);
		this.subs.delete(socket);
		this.termWatch.delete(socket);
		this.termWindow.delete(socket);
		this.publicSockets.delete(socket);
		this.artifacts.drop(socket);
	}

	/** 调试：断开全部连接（客户端会重连并补拉）。 */
	dropConnections() {
		for (const s of [...this.sockets]) s.close?.();
	}

	/** 调试：模拟 omp 进程重启——其终端全部销毁，线程收到 `live.reset`。 */
	restartAgent(threadId: string) {
		this.terms.delete(threadId);
		this.broadcast(
			{ type: "live.reset", threadId, processEnded: true },
			threadId,
		);
	}

	/** 调试：某线程的终端列表。 */
	terminalInfos(threadId: string): RpcTerminalInfo[] {
		return [...(this.terms.get(threadId)?.values() ?? [])].map((t) => t.info);
	}

	// ------------------------------------------------------------ 终端替身

	private termsOf(threadId: string): Map<string, MockTerm> {
		let m = this.terms.get(threadId);
		if (!m) {
			m = new Map();
			this.terms.set(threadId, m);
		}
		return m;
	}

	private openTerm(
		threadId: string,
		kind: RpcTerminalInfo["kind"],
		title: string,
		size: { cols?: unknown; rows?: unknown },
		reveal?: boolean,
	): MockTerm {
		const terminalId = `term-fake-${++this.termSeq}`;
		const term: MockTerm = {
			info: {
				terminalId,
				kind,
				title,
				cwd: "/home/user/workspace",
				running: true,
				pid: 4000 + this.termSeq,
				cols: typeof size.cols === "number" ? size.cols : 100,
				rows: typeof size.rows === "number" ? size.rows : 30,
			},
			data: "",
			seq: 0,
			line: "",
			aborted: false,
		};
		this.termsOf(threadId).set(terminalId, term);
		this.frame(threadId, {
			type: "terminal_opened",
			terminal: term.info,
			...(reveal ? { reveal: true } : {}),
		});
		return term;
	}

	private termOut(threadId: string, term: MockTerm, data: string) {
		if (!this.terms.get(threadId)?.has(term.info.terminalId)) return;
		term.seq += data.length;
		term.data = (term.data + data).slice(-SNAPSHOT_CHARS);
		const frame = {
			type: "terminal_output",
			terminalId: term.info.terminalId,
			data,
			seq: term.seq,
		};
		const now = Date.now();
		for (const s of this.sockets) {
			if (!this.subs.get(s)?.has(threadId)) continue;
			const watching = this.termWatch.get(s);
			if (!watching?.has(threadId)) continue;
			let w = this.termWindow.get(s);
			if (!w || now - w.start > 1000) {
				w = { start: now, chars: 0 };
				this.termWindow.set(s, w);
			}
			w.chars += data.length;
			if (w.chars > this.termLag) {
				watching.delete(threadId);
				s.deliver({ type: "term.lagged", threadId });
				continue;
			}
			s.deliver({ type: "frame", threadId, frame });
		}
	}

	private termExit(threadId: string, term: MockTerm, exitCode: number) {
		term.info = { ...term.info, running: false, exitCode };
		this.frame(threadId, {
			type: "terminal_exit",
			terminalId: term.info.terminalId,
			exitCode,
			cancelled: false,
			timedOut: false,
		});
	}

	private termInput(threadId: string, term: MockTerm, data: string) {
		if (!term.info.running) return;
		if (term.onInput) {
			term.onInput(data);
			return;
		}
		// 方向键等转义序列不回显
		const text = data.replace(ESCAPE_SEQ, "");
		for (const ch of text) {
			if (ch === "\r") {
				const line = term.line;
				term.line = "";
				this.termOut(
					threadId,
					term,
					line.trim() ? `\x1b]0;${line.trim()}\x07\r\n` : "\r\n",
				);
				void this.runLine(threadId, term, line.trim());
			} else if (ch === "\x7f") {
				if (term.line) {
					term.line = term.line.slice(0, -1);
					this.termOut(threadId, term, "\b \b");
				}
			} else if (ch === "\x03") {
				term.line = "";
				term.aborted = true;
				this.termOut(threadId, term, `^C\r\n${PROMPT}`);
			} else if (ch >= " ") {
				term.line += ch;
				this.termOut(threadId, term, ch);
			}
		}
	}

	private async runLine(threadId: string, term: MockTerm, line: string) {
		term.aborted = false;
		const flood = /^flood (\d+)$/.exec(line);
		const count = /^count (\d+)$/.exec(line);
		if (line === "exit") {
			this.termExit(threadId, term, 0);
			return;
		}
		if (flood) {
			let left = Number(flood[1]);
			let frames = 0;
			while (left > 0 && !term.aborted) {
				const n = Math.min(FLOOD_FRAME, left);
				this.termOut(threadId, term, "x".repeat(n));
				left -= n;
				if (++frames % 8 === 0) await sleep(0);
			}
			this.termOut(threadId, term, `\r\n${PROMPT}`);
			return;
		}
		if (count) {
			const n = Number(count[1]);
			for (let i = 1; i <= n && !term.aborted; i++) {
				this.termOut(threadId, term, `line-${i}\r\n`);
				await sleep(20);
			}
			if (!term.aborted) this.termOut(threadId, term, PROMPT);
			return;
		}
		if (/^(bun run dev|vitest)\b/.test(line)) {
			// 不返回提示符，直到 ^C
			this.termOut(
				threadId,
				term,
				line.startsWith("vitest")
					? "\r\n RERUN  src/main.ts x1\r\n\r\n ✓ src/util.test.ts (4 tests) 12ms\r\n\r\n Test Files  1 passed (1)\r\n PASS  Waiting for file changes...\r\n"
					: "$ vite\r\n\r\n  VITE v8.3.8  ready in 178 ms\r\n\r\n  ➜  Local:   http://localhost:5173/\r\n",
			);
			return;
		}
		if (line === "bun test") {
			// 一段较长的日志，报错在中间：往上翻、点路径、拿报错去搜项目
			const log = Array.from({ length: 60 }, (_, i) =>
				i === 30
					? 'error: greet("oryn") returned "hello, oryn"\r\n    at greet (src/util.ts:2:9)\r\n    at main (src/main.ts:4:14)'
					: `✓ case ${i + 1}`,
			);
			this.termOut(threadId, term, `${log.join("\r\n")}\r\n${PROMPT}`);
			return;
		}
		const echo = /^echo (.*)$/.exec(line);
		const out = echo
			? `${(echo[1] ?? "")
					.replace(/^(['"])(.*)\1$/, "$2")
					.replace(/\$TERM\b/g, "xterm-256color")
					.replace(/\$\(\((\d+)\*(\d+)\)\)/g, (_, a, b) =>
						String(Number(a) * Number(b)),
					)}\r\n`
			: "";
		this.termOut(threadId, term, `${out}${PROMPT}`);
	}

	/** 终端命令的替身；不是终端命令时返回 false。 */
	private termCmd(
		socket: MockSocket,
		threadId: string,
		id: string,
		type: string,
		frame: Json,
	): boolean {
		const terms = this.termsOf(threadId);
		const term =
			typeof frame.terminalId === "string"
				? terms.get(frame.terminalId)
				: undefined;
		const fail = () =>
			this.respond(
				socket,
				threadId,
				id,
				type,
				undefined,
				`unknown terminal ${String(frame.terminalId)}`,
			);
		switch (type) {
			case "terminal_configure":
				this.respond(socket, threadId, id, type, {
					interactiveCommands: frame.interactiveCommands === true,
					agentTools: frame.agentTools === true,
				});
				return true;
			case "terminal_open": {
				const t = this.openTerm(threadId, "shell", "bash", frame);
				this.respond(socket, threadId, id, type, t.info);
				this.termOut(threadId, t, PROMPT);
				return true;
			}
			case "terminal_input":
				if (!term) fail();
				else {
					this.respond(socket, threadId, id, type);
					this.termInput(threadId, term, String(frame.data ?? ""));
				}
				return true;
			case "terminal_resize":
				if (!term) {
					fail();
					return true;
				}
				term.info = {
					...term.info,
					cols: Number(frame.cols),
					rows: Number(frame.rows),
				};
				this.respond(socket, threadId, id, type);
				this.broadcast(
					{
						type: "term.resized",
						threadId,
						terminalId: term.info.terminalId,
						cols: term.info.cols,
						rows: term.info.rows,
					},
					threadId,
				);
				return true;
			case "terminal_close":
				if (!term) {
					fail();
					return true;
				}
				terms.delete(term.info.terminalId);
				term.aborted = true;
				this.frame(threadId, {
					type: "terminal_closed",
					terminalId: term.info.terminalId,
				});
				this.respond(socket, threadId, id, type);
				return true;
			case "terminal_list":
				this.respond(socket, threadId, id, type, {
					terminals: [...terms.values()].map((t) => t.info),
				});
				return true;
			case "terminal_snapshot":
				if (!term) fail();
				else
					this.respond(socket, threadId, id, type, {
						terminal: term.info,
						data: term.data,
						seq: term.seq,
					});
				return true;
			default:
				return false;
		}
	}

	setWaiting(threadId: string, waiting: Schemas["WaitingMessage"][]) {
		this.waiting.set(threadId, waiting);
		this.broadcast({ type: "agent.waiting", threadId, waiting }, threadId);
	}
	private broadcast(msg: Json, threadId?: string) {
		for (const s of this.sockets) {
			if (threadId && !this.subs.get(s)?.has(threadId)) continue;
			s.deliver(msg);
		}
		if (threadId && this.publicSockets.size > 0) this.toPublic(threadId, msg);
		// 构造期间（字段初始化先于 attention）也可能广播
		this.attention?.observe(msg);
	}

	private frame(threadId: string, raw: Json) {
		// 同 orynd：要走表的帧带上发生的时刻
		const ev = (raw.assistantMessageEvent as Json | undefined)?.type;
		const timed =
			raw.type === "tool_execution_start" ||
			raw.type === "extension_ui_request" ||
			ev === "thinking_start" ||
			ev === "thinking_end";
		const frame = timed ? { ...raw, orynAt: Date.now() } : raw;
		this.broadcast({ type: "frame", threadId, frame }, threadId);
		// 同 orynd：working 时最近一次工具调用的意图即线程活动，变化时推 index.patch
		const activity = frameActivity(frame);
		const t = this.threads.get(threadId);
		if (activity && t?.state === "working" && t.activity !== activity)
			this.upsertThread({ ...t, activity });
	}

	/** 追加一条主会话条目（任意类型）并推送；叶子移到它。返回条目 id。 */
	private appendRaw(
		threadId: string,
		type: string,
		body: Json,
		ts = Date.now(),
		embeds?: Entry["embeds"],
	): string {
		const list = this.entries.get(threadId) ?? [];
		const leaf = this.leafOf(threadId, list);
		const id = (this.idSeq++).toString(16).padStart(8, "0");
		const e: Entry = {
			seq: (list[list.length - 1]?.seq ?? 0) + 1,
			file: SESSION_FILE,
			entryId: id,
			parentId: leaf || undefined,
			type,
			ts,
			payload: {
				type,
				id,
				parentId: leaf || null,
				timestamp: new Date(ts).toISOString(),
				...body,
			},
			...(embeds ? { embeds } : {}),
		};
		list.push(e);
		this.entries.set(threadId, list);
		// 移过叶子的线程：摘要里的叶子跟着走（同 orynd），否则之后的 index.patch 会把客户端的叶子拉回旧位置
		if (this.leaves.has(threadId)) {
			this.leaves.set(threadId, id);
			const t = this.threads.get(threadId);
			if (t) this.threads.set(threadId, { ...t, leafEntryId: id });
		}
		this.broadcast(
			{
				type: "entries",
				threadId,
				entries: [e],
				leafEntryId: id,
				lastSeq: e.seq,
			},
			threadId,
		);
		return id;
	}

	/** 线程的活动叶子（同 orynd 的 `leafEntryId`）：`switch_leaf` 移动过就按它（"" = 空分支），否则是最后一条会话条目。 */
	private leafOf(threadId: string, list: readonly Entry[]): string | undefined {
		const moved = this.leaves.get(threadId);
		if (moved !== undefined) return moved;
		return [...list].reverse().find((e) => !e.entryId.startsWith("__"))
			?.entryId;
	}

	private appendEntry(
		threadId: string,
		message: Json,
		embeds?: Entry["embeds"],
	): string {
		return this.appendRaw(
			threadId,
			"message",
			{ message },
			typeof message.timestamp === "number" ? message.timestamp : Date.now(),
			embeds,
		);
	}

	/** 同 Core：在途消息落盘为条目后报提交帧，客户端据此让条目接替叠加层里的消息。 */
	private commit(threadId: string, messageId: string, entryId: string) {
		this.frame(threadId, { type: "oryn_entry_committed", messageId, entryId });
	}

	/** 回合里助手消息的模型字段：取线程当前的模型（切换后的新回合跑在新模型上）。 */
	private turnModel(threadId: string): Json {
		const m = this.states.get(threadId)?.model;
		return m ? { provider: m.provider, model: m.id } : {};
	}

	onClient(socket: MockSocket, msg: Json) {
		const threadId = typeof msg.threadId === "string" ? msg.threadId : "";
		switch (msg.type) {
			case "ping":
				socket.deliver({ type: "pong" });
				return;
			case "focus":
				return;
			// 房间观看（M46）：mock 不为房间推通知，观看与否不影响任何东西
			case "room.watch":
			case "room.unwatch":
				return;
			case "artifact.watch":
				this.artifacts.watch(socket, msg.id);
				return;
			case "artifact.unwatch":
				this.artifacts.unwatch(socket, msg.id);
				return;
			case "sub": {
				this.subs.get(socket)?.add(threadId);
				const t = this.threads.get(threadId);
				if (!t) {
					socket.deliver({
						type: "error",
						code: "not_found",
						message: "thread",
						threadId,
					});
					return;
				}
				const list = this.entries.get(threadId) ?? [];
				let after = typeof msg.afterSeq === "number" ? msg.afterSeq : 0;
				const tail =
					typeof msg.tail === "number"
						? Math.min(2000, Math.max(50, msg.tail))
						: 0;
				// M19 sub.tail：从 seq 0 补发时只补最近 tail 条（夹到 50–2000）；续传缺口超过 tail 条时同样改为尾窗并置 fullReplay
				let fullReplay = false;
				if (tail > 0 && after > 0) {
					const gap = list.filter((e) => e.seq > after).length;
					if (gap > tail) {
						fullReplay = true;
						after = 0;
					}
				}
				let windowStart = 0;
				if (after === 0 && tail > 0) {
					if (list.length >= tail)
						windowStart = (list[list.length - tail]?.seq ?? 1) - 1;
					after = windowStart;
				}
				const leafEntryId = this.leafOf(threadId, list);
				// 窗口之前活动分支上的来源轨迹条目（回合头 role 判定的轨迹初值）
				const windowTrail =
					windowStart > 0
						? activeBranch(list, leafEntryId)
								.flat()
								.filter(
									(e) =>
										e.seq <= windowStart &&
										(e.type === "model_change" || !!parseModelSource(e)),
								)
						: [];
				const orb = t.orbId ? this.orbs.get(t.orbId) : undefined;
				const last = list[list.length - 1];
				socket.deliver({
					type: "thread.snapshot",
					threadId,
					thread: t,
					orb,
					agent: {
						waiting: this.waiting.get(threadId),
						status: orb?.state === "ready" ? "ready" : "starting",
						turn: this.turnOf(t),
						state: this.states.get(threadId),
						pendingUi: this.pendingUi.get(threadId) ?? [],
						answeredUi: this.answeredUi.get(threadId),
						planProposal: this.planProposals.get(threadId),
						subagents: [],
						live: this.liveFrames.get(threadId) ?? [],
						composerPrediction: this.predictions.get(threadId),
					},
					leafEntryId,
					lastSeq: last?.seq ?? 0,
					asides: this.asides.get(threadId),
					transcriptRev: 0,
					fullReplay,
					...(windowStart > 0 ? { windowStart } : {}),
					...(windowTrail.length > 0 ? { windowTrail } : {}),
				});
				const rest = list.filter((e) => e.seq > after);
				// 重放帧只在首次订阅时投递，续传（afterSeq>0）不重复
				const frames =
					after === 0 ? (this.replayFrames.get(threadId) ?? []) : [];
				let fi = 0;
				let batch: Entry[] = [];
				const flush = () => {
					if (batch.length === 0) return;
					socket.deliver({
						type: "entries",
						threadId,
						entries: batch,
						leafEntryId: this.leafOf(threadId, list),
						// 本批覆盖到的最大 seq（可续传游标）
						lastSeq: batch[batch.length - 1]?.seq ?? 0,
					});
					batch = [];
				};
				const replayUpTo = (seq: number) => {
					for (
						;
						fi < frames.length && (frames[fi]?.afterSeq ?? 0) < seq;
						fi++
					) {
						flush();
						socket.deliver({
							type: "frame",
							threadId,
							frame: frames[fi]?.frame,
						});
					}
				};
				for (const e of rest) {
					replayUpTo(e.seq);
					batch.push(e);
					if (batch.length === 200) flush();
				}
				flush();
				replayUpTo(Number.POSITIVE_INFINITY);
				return;
			}
			case "unsub":
				this.subs.get(socket)?.delete(threadId);
				this.termWatch.get(socket)?.delete(threadId);
				return;
			case "stop.confirm": {
				const turn = this.turns.get(threadId);
				socket.deliver(
					turn?.id === msg.turn
						? {
								type: "stop.ticket",
								threadId,
								id: msg.id,
								ticket: `ticket-${turn?.id}`,
								expiresInMs: 5000,
							}
						: {
								type: "error",
								code: turn ? "turn_changed" : "turn_ended",
								message: "",
								threadId,
								id: msg.id,
							},
				);
				return;
			}
			case "waiting.return": {
				const keys = msg.keys as string[];
				const left = this.waiting.get(threadId) ?? [];
				const results = keys.map((key) => ({
					key,
					status: left.some((m) => m.key === key) ? "returned" : "handed_over",
				}));
				this.setWaiting(
					threadId,
					left.filter((m) => !keys.includes(m.key)),
				);
				socket.deliver({
					type: "res",
					threadId,
					id: msg.id,
					response: {
						type: "response",
						command: "waiting.return",
						success: true,
						data: { results },
					},
				});
				return;
			}
			case "ui.response": {
				const frame = msg.frame as Json;
				if (frame?.type !== "extension_ui_response") {
					socket.deliver({
						type: "error",
						code: "invalid_frame",
						message: "ui.response only accepts extension_ui_response",
						threadId,
					});
					return;
				}
				const reqId = String(frame.id ?? "");
				const list = this.pendingUi.get(threadId) ?? [];
				const key = typeof msg.key === "string" ? msg.key : undefined;
				const answered = this.answeredUi.get(threadId) ?? [];
				const reply = (ok: boolean, code = "ui_resolved") => {
					if (typeof msg.id !== "string") return;
					socket.deliver(
						ok
							? {
									type: "res",
									threadId,
									id: msg.id,
									response: {
										type: "response",
										command: "extension_ui_response",
										success: true,
									},
								}
							: {
									type: "error",
									code,
									message: "",
									threadId,
									id: msg.id,
								},
					);
				};
				if (!list.some((r) => r.id === reqId)) {
					reply(answered.some((a) => a.requestId === reqId && a.key === key));
					return;
				}
				if (msg.check) {
					reply(false, "answer_undelivered");
					return;
				}
				this.resolveUi(threadId, frame, key);
				reply(true);
				return;
			}
			case "term.watch": {
				if (!this.subs.get(socket)?.has(threadId)) {
					socket.deliver({
						type: "error",
						code: "not_subscribed",
						message: "term.watch before sub",
						threadId,
					});
					return;
				}
				let w = this.termWatch.get(socket);
				if (!w) {
					w = new Set();
					this.termWatch.set(socket, w);
				}
				if (msg.on === true) {
					w.add(threadId);
					this.termWindow.delete(socket);
				} else w.delete(threadId);
				return;
			}
			case "cmd": {
				const key = typeof msg.key === "string" ? msg.key : "";
				if (msg.check) {
					// 只核对这个键收到过没有，不下发
					socket.deliver(
						this.commandKeys.has(key)
							? {
									type: "res",
									threadId,
									id: msg.id,
									response: { type: "response", success: true },
								}
							: {
									type: "error",
									code: "send_not_received",
									message:
										"this message was never received; it can be sent again",
									threadId,
									id: msg.id,
								},
					);
					return;
				}
				this.commandKeys.add(key);
				const t = this.threads.get(threadId);
				const frame = msg.frame as Json;
				const withheld = this.withheldError(frame?.orynAttachments);
				if (withheld) {
					socket.deliver({
						type: "error",
						...withheld,
						threadId,
						id: String(msg.id),
					});
					return;
				}
				// 停着的 box 上的线程（M23）：消息不受理，同 orynd 的 boxStoppedLocked
				if (
					frame?.type === "prompt" &&
					this.boxes.isStopped(t?.orbId) &&
					this.orbs.get(t?.orbId ?? "")?.state !== "ready"
				) {
					socket.deliver({
						type: "error",
						code: "box_stopped",
						message: "this box is stopped; start it from the Boxes page",
						threadId,
						id: String(msg.id),
					});
					return;
				}
				// orb 搬迁中（M37）：消息类命令暂存，搬迁结束（完成 / 取消）后再下发，同 orynd 的 holdLocked
				if (
					["prompt", "follow_up", "abort_and_prompt"].includes(
						String(frame?.type),
					) &&
					swapRunning(this.orbs.get(t?.orbId ?? ""))
				) {
					void this.releaseWhenSwapped(threadId).then(() =>
						this.handleCmd(socket, threadId, String(msg.id), frame),
					);
					return;
				}
				// 工作区已保存（M39）：消息类命令暂存并触发恢复，恢复完成后再下发，同 orynd 的 restoreOrNoOrb
				if (
					["prompt", "follow_up", "abort_and_prompt"].includes(
						String(frame?.type),
					) &&
					t &&
					!t.orbId &&
					t.workspace
				) {
					this.startRestore(t);
					void this.releaseWhenRestored(threadId).then(() =>
						this.handleCmd(socket, threadId, String(msg.id), frame),
					);
					return;
				}
				void this.handleCmd(socket, threadId, String(msg.id), frame);
				return;
			}
		}
	}

	/** 等线程所在 orb 的搬迁结束（线程改绑后看新 orb）。 */
	private async releaseWhenSwapped(threadId: string) {
		for (;;) {
			const orb = this.orbs.get(this.threads.get(threadId)?.orbId ?? "");
			if (!swapRunning(orb)) return;
			await sleep(200);
		}
	}

	private refreshThreadState(threadId: string) {
		const t = this.threads.get(threadId);
		if (!t) return;
		const waiting =
			(this.pendingUi.get(threadId)?.length ?? 0) > 0 ||
			this.planProposals.has(threadId);
		if (waiting && t.state !== "awaiting_input")
			this.upsertThread({ ...t, state: "awaiting_input" });
		if (!waiting && t.state === "awaiting_input")
			this.upsertThread({
				...t,
				// 换人查的提问卡挂着时 agent 是停着的
				state:
					t.review?.state === "asking" && !this.turns.has(threadId)
						? "idle"
						: "working",
			});
	}

	/** 线程正在跑的回合；夹具里一开始就在工作的线程第一次被问到时补一个。 */
	turnOf(t: Thread): Schemas["RunningTurn"] | undefined {
		if (!this.turns.has(t.id) && t.state === "working")
			this.turns.set(t.id, this.newTurn(t.id, t.title ?? ""));
		return this.turns.get(t.id);
	}

	private newTurn(threadId: string, text: string): Schemas["RunningTurn"] {
		return {
			id: `mock-${++this.turnSeq}`,
			text: text.trim().slice(0, 120),
			verifiable: !this.legacyThreads.has(threadId),
		};
	}

	/** 换回合并推给订阅者；`text` 省略 = 没有回合在跑。 */
	setTurn(threadId: string, text?: string) {
		if (text === undefined) this.turns.delete(threadId);
		else this.turns.set(threadId, this.newTurn(threadId, text));
		this.broadcast(
			{ type: "agent.turn", threadId, turn: this.turns.get(threadId) },
			threadId,
		);
	}

	/** 中止命令被拒的错误码；没有问题时为空。 */
	private stopRefusal(threadId: string, frame: Json): string | undefined {
		const t = this.threads.get(threadId);
		const turn = t && this.turnOf(t);
		if (!frame.orynTurn) return "turn_required";
		if (!turn) return "turn_ended";
		if (frame.orynTurn !== turn.id) return "turn_changed";
		if (!turn.verifiable && frame.orynForce !== `ticket-${turn.id}`)
			return "stop_unverifiable";
	}

	private respond(
		socket: MockSocket,
		threadId: string,
		id: string,
		command: string,
		data?: unknown,
		error?: string,
	) {
		// 只有卡片 REST 选择能安排启动。普通命令复用控制面校对过的接管分类。
		if (
			!error &&
			(command === "abort_and_prompt" || recoveryPolicy[command] === "take")
		)
			this.stopRecovery(threadId, "owner_took_over");
		socket.deliver({
			type: "res",
			threadId,
			id,
			response: error
				? { type: "response", command, success: false, error }
				: { type: "response", command, success: true, data },
		});
	}

	/** 改 btw 记录最新一轮（有追问时是 followUps 末尾），存回并推 `btw_record`。 */
	private patchBtw(
		threadId: string,
		recordId: string,
		patch: Partial<Pick<RpcBtwHistoryRecord, "answer" | "status">>,
		push = true,
	): void {
		const list = this.btwRecords.get(threadId) ?? [];
		const i = list.findIndex((r) => r.id === recordId);
		const prev = list[i];
		if (!prev) return;
		const updatedAt = Date.now();
		const last = prev.followUps?.at(-1);
		const next: RpcBtwHistoryRecord =
			prev.followUps && last
				? {
						...prev,
						updatedAt,
						followUps: [
							...prev.followUps.slice(0, -1),
							{ ...last, ...patch, updatedAt },
						],
					}
				: { ...prev, ...patch, updatedAt };
		list[i] = next;
		if (push) this.frame(threadId, { type: "btw_record", record: next });
	}

	/** `btw`：同一线程同时只答一个；回答切成 4 段，每隔 `oryn.mock.btw-delay` 毫秒（缺省 120）推一段。 */
	private btwAsk(
		socket: MockSocket,
		threadId: string,
		id: string,
		frame: Json,
	) {
		if (this.btwTimers.has(threadId))
			return this.respond(
				socket,
				threadId,
				id,
				"btw",
				undefined,
				"A /btw question is still running; cancel it first",
			);
		const question = String(frame.question ?? "").trim();
		const list = this.btwRecords.get(threadId) ?? [];
		this.btwRecords.set(threadId, list);
		const now = Date.now();
		const turn = {
			question,
			answer: "",
			status: "running" as const,
			createdAt: now,
			updatedAt: now,
		};
		const prev =
			typeof frame.recordId === "string"
				? list.find((r) => r.id === frame.recordId)
				: undefined;
		let record: RpcBtwHistoryRecord;
		if (prev) {
			record = {
				...prev,
				updatedAt: now,
				followUps: [...(prev.followUps ?? []), turn],
			};
			list[list.indexOf(prev)] = record;
		} else {
			this.btwSeq += 1;
			record = { id: `mock-btw-${this.btwSeq}`, leafId: null, ...turn };
			list.push(record);
		}
		this.frame(threadId, { type: "btw_record", record });
		this.respond(socket, threadId, id, "btw", { record });
		const parsed = parseSideQuestion(question);
		const answer = parsed
			? `模拟回答（${parsed.action}）：${Array.from(parsed.selected).slice(0, 40).join("")}`
			: `模拟回答：${question}`;
		const chars = Array.from(answer);
		const size = Math.ceil(chars.length / 4);
		const chunks = [0, 1, 2, 3]
			.map((k) => chars.slice(k * size, (k + 1) * size).join(""))
			.filter(Boolean);
		const delay = Number(localStorage.getItem("oryn.mock.btw-delay") ?? 120);
		const recordId = record.id;
		let sent = "";
		const timer = setInterval(() => {
			const delta = chunks.shift();
			if (delta !== undefined) {
				sent += delta;
				this.patchBtw(threadId, recordId, { answer: sent }, false);
				this.frame(threadId, { type: "btw_delta", recordId, delta });
				return;
			}
			clearInterval(timer);
			this.btwTimers.delete(threadId);
			this.patchBtw(threadId, recordId, { status: "complete" });
		}, delay);
		this.btwTimers.set(threadId, { recordId, timer });
	}

	/** 第一次读快照时开始推 `bg_9` 的输出：每拍一行，跑满后以「完成」结束。 */
	private startZooJob() {
		const job = this.zooJob;
		if (job.status !== "running" || job.timer) return;
		const more = [
			"    replay_test.go:73: afterSeq=118 → 6 entries",
			"--- PASS: TestReconnectReplaysAfterSeq (0.42s)",
			"=== RUN   TestReconnectJitter",
			"    backoff_test.go:88: 1000 samples, p99 1.21",
			"--- PASS: TestReconnectJitter (0.08s)",
			"=== RUN   TestThreadsResubscribe",
			"    resubscribe_test.go:40: orb frozen → thawed, 2 queries re-sent",
			"--- PASS: TestThreadsResubscribe (1.10s)",
			"FAIL\toryn/internal/realtime\t2.931s",
			"ok  \toryn/internal/threads\t4.207s",
		];
		const delay = Number(localStorage.getItem("oryn.mock.job-delay") ?? 1500);
		job.timer = setInterval(() => {
			const line = more.shift();
			if (line === undefined) {
				this.finishZooJob("completed");
				return;
			}
			job.lines.push(line);
			this.frame(TOOL_ZOO_THREAD, zooJobFrame(job.lines));
		}, delay);
	}

	/**
	 * `bg_9` 结束：最后一帧带终态，随后像 Core 一样交付：先推 `async-result` 的实时 message_start / message_end，
	 * 再把同一条消息落盘为 custom_message 条目并报提交帧——客户端据此认出两者是同一条，不能渲染两遍。
	 */
	private finishZooJob(status: "completed" | "cancelled") {
		const job = this.zooJob;
		clearInterval(job.timer);
		job.timer = undefined;
		job.status = status;
		job.endTime = Date.now();
		this.frame(TOOL_ZOO_THREAD, zooJobFrame(job.lines, status));
		const body = zooJobDelivery(
			{
				...ZOO_RUNNING_JOB,
				result: job.lines.join("\n"),
				durationMs: job.endTime - job.startTime,
			},
			status,
		);
		const message = { role: "custom", ...body, timestamp: job.endTime };
		const messageId = `m${this.idSeq++}`;
		this.frame(TOOL_ZOO_THREAD, { type: "message_start", messageId, message });
		this.frame(TOOL_ZOO_THREAD, { type: "message_end", messageId, message });
		const entryId = this.appendRaw(
			TOOL_ZOO_THREAD,
			"custom_message",
			body,
			job.endTime,
		);
		this.commit(TOOL_ZOO_THREAD, messageId, entryId);
	}

	private setAside(
		threadId: string,
		id: string,
		change: Partial<Schemas["ThreadAside"]>,
	): void {
		const next = (this.asides.get(threadId) ?? []).map((a) =>
			a.id === id ? { ...a, ...change } : a,
		);
		this.asides.set(threadId, next);
		const aside = next.find((a) => a.id === id);
		if (aside) this.frame(threadId, { type: "oryn_aside", aside });
	}

	/** 旁问（同 orynd `internal/threads/asides.go`）：逐段回答；以「改」开头的当成要求，答完转给主任务。 */
	private askAside(threadId: string, question: string): void {
		const id = `asd_${Math.random().toString(36).slice(2)}`;
		const aside: Schemas["ThreadAside"] = {
			id,
			afterSeq: this.entries.get(threadId)?.at(-1)?.seq ?? 0,
			question,
			answer: "",
			request: "",
			status: "running",
			handling: "none",
			createdAt: Date.now(),
		};
		this.asides.set(threadId, [...(this.asides.get(threadId) ?? []), aside]);
		this.frame(threadId, { type: "oryn_aside", aside });
		const request = question.startsWith("改");
		const parts = request
			? ["好，", "我让主任务", "照这个改。"]
			: [
					"主任务正在改 `threads` 的列表查询。",
					"\n\n用游标分页是因为",
					"新线程随时插入，按页码翻会重复或漏掉几条。",
				];
		let i = 0;
		const timer = setInterval(() => {
			const delta = parts[i++];
			if (delta === undefined) {
				clearInterval(timer);
				this.setAside(threadId, id, {
					status: "done",
					...(request ? { handling: "sent", request: question } : {}),
				});
				return;
			}
			this.asides.set(
				threadId,
				(this.asides.get(threadId) ?? []).map((a) =>
					a.id === id ? { ...a, answer: a.answer + delta } : a,
				),
			);
			this.frame(threadId, { type: "oryn_aside_delta", id, delta });
		}, 500);
	}

	private btwCancel(socket: MockSocket, threadId: string, id: string) {
		const running = this.btwTimers.get(threadId);
		if (running) {
			clearInterval(running.timer);
			this.btwTimers.delete(threadId);
			this.patchBtw(threadId, running.recordId, { status: "cancelled" });
		}
		this.respond(socket, threadId, id, "btw_cancel", {
			cancelled: running !== undefined,
		});
	}

	/** 同 oryn_select_model：切换模型、套用思考级别，写模型变化和来源记录。 */
	private applyModelSelection(
		threadId: string,
		pick: MockRolePick,
		role?: string,
	) {
		const key = `${pick.model.provider}/${pick.model.id}`;
		const level = pick.level as SessionState["thinkingLevel"] | undefined;
		this.states.set(threadId, {
			...(this.states.get(threadId) ?? mainState()),
			model: { ...pick.model, api: "mock" } as unknown as SessionState["model"],
			...mockSpeedCaps(pick.model.provider),
			...mockThinkingCaps(pick.model.provider, pick.model.id),
			...(level
				? {
						thinkingLevel: level,
						thinkingConfigured: level as SessionState["thinkingConfigured"],
					}
				: {}),
		});
		const source = role ? "role" : "manual";
		const named = {
			...(role ? { role } : {}),
			...(pick.alias ? { alias: pick.alias } : {}),
		};
		this.appendRaw(threadId, "model_change", {
			model: key,
			role: role ?? "default",
		});
		this.appendRaw(threadId, "custom", {
			customType: MODEL_SOURCE_TYPE,
			data: { v: 1, source, model: key, ...named },
		});
		return {
			model: { ...pick.model, api: "mock" },
			thinkingLevel: this.states.get(threadId)?.thinkingLevel,
			source,
			...named,
		};
	}

	private async handleCmd(
		socket: MockSocket,
		threadId: string,
		id: string,
		frame: Json,
	) {
		const type = String(frame.type);
		if (this.termCmd(socket, threadId, id, type, frame)) return;
		if (type === "abort" || type.startsWith("abort_and_")) {
			const code = this.stopRefusal(threadId, frame);
			if (code) {
				socket.deliver({ type: "error", code, message: code, threadId, id });
				return;
			}
		}
		const state = this.states.get(threadId) ?? mainState();
		const list = this.entries.get(threadId) ?? [];
		// 旧 Core：不认识 Oryn 的命令（同 omp 的 `Unknown command: <type>`，没有 code）
		if (type.startsWith("oryn_") && this.legacyThreads.has(threadId))
			return this.respond(
				socket,
				threadId,
				id,
				type,
				undefined,
				`Unknown command: ${type}`,
			);
		switch (type) {
			case "get_state":
				return this.respond(socket, threadId, id, type, state);
			case "get_available_commands":
				return this.respond(socket, threadId, id, type, {
					commands: [
						{
							name: "compact",
							description: "Manually compact the session context",
							source: "builtin",
							allowArgs: true,
							subcommands: [
								{ name: "snap", description: "Snapshot compaction" },
								{ name: "remote", description: "Remote compaction" },
							],
						},
						{
							name: "review",
							description: "Review the current changes",
							source: "skill",
							allowArgs: true,
							hasDynamicArgCompletion: true,
						},
						{
							name: "settings",
							description: "Open settings",
							source: "builtin",
						},
					],
				});
			case "get_command_arg_completions":
				return this.respond(socket, threadId, id, type, {
					items: ["HEAD~1", "main", "origin/main"]
						.filter((v) => v.startsWith(String(frame.prefix ?? "")))
						.map((value) => ({ value, description: "git ref" })),
				});
			case "get_mention_candidates":
				return this.respond(socket, threadId, id, type, {
					items: mockMentionCandidates(
						String(frame.token ?? ""),
						typeof frame.lock === "string" ? frame.lock : undefined,
						this.threads
							.get(threadId)
							?.linkedRepos?.filter((r) => r.state === "ready")
							.map((r) => r.mountName),
					),
				});
			case "get_queue": {
				const q = this.queues.get(threadId) ?? { steering: [], followUp: [] };
				const items = (lane: string[], p: string) =>
					lane.map((text, i) => ({
						id: `${p}${i}`,
						text,
						editable: true,
						timestamp: Date.now(),
					}));
				return this.respond(socket, threadId, id, type, {
					steering: items(q.steering, "s"),
					followUp: items(q.followUp, "f"),
				});
			}
			case "steer":
			case "follow_up": {
				if (frame.orynAside === true) {
					this.askAside(threadId, String(frame.message ?? ""));
					return this.respond(socket, threadId, id, type);
				}
				if (
					type === "steer" &&
					this.interruptAsk(threadId, String(frame.message ?? ""))
				)
					return this.respond(socket, threadId, id, type);
				const q = this.queues.get(threadId) ?? { steering: [], followUp: [] };
				(type === "steer" ? q.steering : q.followUp).push(
					this.withDraftEdits(threadId, String(frame.message ?? "")),
				);
				this.queues.set(threadId, q);
				const toItems = (lane: string[], p: string) =>
					lane.map((text, i) => ({
						id: `${p}${i}`,
						text,
						editable: true,
						timestamp: Date.now(),
					}));
				this.frame(threadId, {
					type: "queue_update",
					steering: toItems(q.steering, "s"),
					followUp: toItems(q.followUp, "f"),
					liveSteered: 0,
				});
				return this.respond(socket, threadId, id, type);
			}
			case "queue_clear":
				this.queues.set(threadId, { steering: [], followUp: [] });
				this.frame(threadId, {
					type: "queue_update",
					steering: [],
					followUp: [],
					liveSteered: 0,
				});
				return this.respond(socket, threadId, id, type, { cleared: 0 });
			case "get_vibe_mode":
				return this.respond(socket, threadId, id, type, { enabled: false });
			case "get_loop_mode": {
				const loop = this.loopStarts.get(threadId);
				return this.respond(
					socket,
					threadId,
					id,
					type,
					loop === undefined
						? { enabled: false, state: "off" }
						: { enabled: true, state: "running", prompt: loop },
				);
			}
			case "get_active_tools":
				return this.respond(socket, threadId, id, type, ACTIVE_TOOLS);
			case "get_jobs":
				if (threadId !== TOOL_ZOO_THREAD)
					return this.respond(
						socket,
						threadId,
						id,
						type,
						this.subagents.jobs(threadId),
					);
				this.startZooJob();
				return this.respond(
					socket,
					threadId,
					id,
					type,
					zooJobsSnapshot(this.zooJob),
				);
			case "oryn_cancel_job": {
				const live =
					threadId === TOOL_ZOO_THREAD &&
					frame.jobId === ZOO_RUNNING_JOB.jobId &&
					this.zooJob.status === "running";
				if (live) this.finishZooJob("cancelled");
				return this.respond(socket, threadId, id, type, { cancelled: live });
			}
			case "get_subagents":
				return this.respond(socket, threadId, id, type, {
					subagents: this.subagents.list(threadId),
				});
			case "get_goal": {
				const g = this.states.get(threadId)?.goal;
				return this.respond(
					socket,
					threadId,
					id,
					type,
					g
						? {
								enabled: g.enabled,
								status: g.goal.status,
								objective: g.goal.objective,
								tokenBudget: g.goal.tokenBudget,
								tokensUsed: g.goal.tokensUsed,
								timeUsedSeconds: g.goal.timeUsedSeconds,
								mode: g.mode,
							}
						: { enabled: false },
				);
			}
			case "get_btw_history":
				return this.respond(socket, threadId, id, type, {
					records: [...(this.btwRecords.get(threadId) ?? [])].sort(
						(a, b) => b.createdAt - a.createdAt,
					),
				});
			case "btw":
				return this.btwAsk(socket, threadId, id, frame);
			case "btw_cancel":
				return this.btwCancel(socket, threadId, id);
			case "btw_inject":
				return this.respond(socket, threadId, id, type, {
					sent: false,
					reason: "mock",
				});
			case "btw_steer":
				return this.respond(socket, threadId, id, type, { sent: true });
			// 角色模型（Ctrl+P 轮换、模型对话框的角色列表）：照主人的真实配置，default 用 @ 引用 Cyrene，writer 是裸 id（无 selected）
			case "get_settings":
				return this.respond(socket, threadId, id, type, {
					values: {
						cycleOrder: MOCK_CYCLE,
					},
					advisorEnabled: false,
				});
			case "get_model_roles": {
				const role = (
					rid: string,
					name: string,
					model: string | undefined,
					extra: Json = {},
				) => {
					const m = model?.match(/^([^/]+)\/(.+?)(?::(\w+))?$/);
					return {
						id: rid,
						name,
						section: "chat",
						model,
						selected:
							m && !model?.startsWith("@")
								? { provider: m[1], id: m[2], thinkingLevel: m[3] }
								: undefined,
						source: model ? "global" : "default",
						candidates: MOCK_ROLE_MODELS,
						...extra,
					};
				};
				return this.respond(socket, threadId, id, type, {
					roles: [
						role("default", "Default", MOCK_ROLE_SELECTORS.default, {
							tag: "DEFAULT",
						}),
						role("smol", "Fast", MOCK_ROLE_SELECTORS.smol, { tag: "SMOL" }),
						role("slow", "Thinking", MOCK_ROLE_SELECTORS.slow, {
							tag: "SLOW",
						}),
						role("commit", "Commit", MOCK_ROLE_SELECTORS.commit, {
							tag: "COMMIT",
						}),
						role("web", "Web search", MOCK_ROLE_SELECTORS.web, {
							tag: "WEB",
							section: "kind",
						}),
						...MOCK_CYCLE.map((r) => role(r, r, MOCK_ROLE_SELECTORS[r])),
						// 裸 id 带级别：omp 不给 selected，由网页端照 resolveModelRoleValue 解析
						role("writer", "writer", MOCK_ROLE_SELECTORS.writer),
					],
				});
			}
			case "set_model": {
				const m = MOCK_ROLE_MODELS.find(
					(x) => x.provider === frame.provider && x.id === frame.modelId,
				);
				if (!m)
					return this.respond(
						socket,
						threadId,
						id,
						type,
						undefined,
						`Model not found: ${String(frame.provider)}/${String(frame.modelId)}`,
					);
				this.states.set(threadId, {
					...state,
					model: { ...m, api: "mock" } as unknown as SessionState["model"],
					...mockSpeedCaps(m.provider),
					...mockThinkingCaps(m.provider, m.id),
				});
				// 与真 Core 一致：RPC set_model 记成 default role，且没有来源记录
				this.appendRaw(threadId, "model_change", {
					model: `${m.provider}/${m.id}`,
					role: "default",
				});
				return this.respond(socket, threadId, id, type, m);
			}
			// 新 Core 的选择命令（M9.6）：切模型的同时写 model_change 与来源记录
			case "oryn_select_model": {
				const selection = resolveMockSelection(frame);
				if ("error" in selection)
					return this.respond(
						socket,
						threadId,
						id,
						type,
						undefined,
						selection.error,
					);
				return this.respond(
					socket,
					threadId,
					id,
					type,
					this.applyModelSelection(threadId, selection.pick, selection.role),
				);
			}
			// 只允许控制面自己发（同 orynd 的 managedCommands）
			case "oryn_mark_session_start":
				return this.respond(
					socket,
					threadId,
					id,
					type,
					undefined,
					"managed_by_oryn",
				);
			case "cancel_pending_cold_compaction":
				this.states.set(threadId, { ...state, pendingColdCompaction: null });
				return this.respond(socket, threadId, id, type, {
					cancelled: Boolean(state.pendingColdCompaction),
				});
			case "set_thinking_level": {
				const level = String(frame.level);
				// auto 时实际生效的级别不变（真实 omp 由模型自己挑），只改配置值
				this.states.set(threadId, {
					...state,
					...(level === "auto"
						? {}
						: { thinkingLevel: level as SessionState["thinkingLevel"] }),
					thinkingConfigured: level as SessionState["thinkingConfigured"],
				});
				return this.respond(socket, threadId, id, type, {
					thinkingLevel: level,
					thinkingConfigured: level,
				});
			}
			// 速度档位：与 omp 一致，fast / ultrafast 共用 fastModeEnabled，关 fast 同时清掉 ultrafast
			case "set_fast_mode":
			case "set_ultrafast_mode": {
				const on = frame.enabled === true;
				const ultra = type === "set_ultrafast_mode";
				if (on && !(ultra ? state.ultrafastSupported : state.fastModeSupported))
					return this.respond(
						socket,
						threadId,
						id,
						type,
						undefined,
						`${ultra ? "Ultrafast" : "Fast mode"} is unavailable for the current model.`,
					);
				const fast = ultra
					? on || (state.fastModeEnabled && !state.ultrafastEnabled)
					: on;
				const next = {
					...state,
					fastModeEnabled: fast,
					fastModeActive: fast,
					ultrafastEnabled: ultra ? on : false,
				};
				this.states.set(threadId, next);
				return this.respond(socket, threadId, id, type, {
					enabled: ultra ? next.ultrafastEnabled : next.fastModeEnabled,
					active: next.fastModeActive,
				});
			}
			case "set_slow_mode": {
				const on = frame.enabled === true;
				if (on && !state.slowModeSupported)
					return this.respond(
						socket,
						threadId,
						id,
						type,
						undefined,
						"Slow mode is unavailable for the current model.",
					);
				this.states.set(threadId, { ...state, slowModeEnabled: on });
				return this.respond(socket, threadId, id, type, { enabled: on });
			}
			case "get_session_tree": {
				const leaf = this.leafOf(threadId, list);
				const onBranch = new Set<string>();
				for (
					let at = list.find((e) => e.entryId === leaf);
					at;
					at = list.find((e) => e.entryId === at?.parentId)
				)
					onBranch.add(at.entryId);
				const tree = list
					.filter((e) => e.type === "message" && !e.entryId.startsWith("__"))
					.map((e) => {
						const m = (e.payload as Json).message as Json;
						return {
							entryId: e.entryId,
							parentId: e.parentId ?? null,
							role:
								m.role === "user"
									? "user"
									: m.role === "assistant"
										? "assistant"
										: "system",
							textPreview: mockMessageText(m)
								.replace(/\s+/g, " ")
								.slice(0, 200),
							timestamp: e.ts ?? 0,
							onActiveBranch: onBranch.has(e.entryId),
							isLeaf: !list.some((c) => c.parentId === e.entryId),
						};
					});
				return this.respond(socket, threadId, id, type, {
					tree,
					activeLeafId: leaf || null,
				});
			}
			// 同 Core 的 navigateTree：目标是用户消息时叶子移到它的父条目，原文与图片带回输入框；否则叶子移到目标
			case "switch_leaf": {
				const target = list.find((e) => e.entryId === frame.entryId);
				if (!target)
					return this.respond(
						socket,
						threadId,
						id,
						type,
						undefined,
						`Entry ${String(frame.entryId)} not found`,
					);
				const m = (target.payload as Json).message as Json | undefined;
				const user = target.type === "message" && m?.role === "user";
				// 根上的用户消息没有父条目：空分支（Core 此时省略 activeLeafId，orynd 记为 ""）
				const leaf = user ? (target.parentId ?? "") : target.entryId;
				this.leaves.set(threadId, leaf);
				const t = this.threads.get(threadId);
				if (t) this.upsertThread({ ...t, leafEntryId: leaf });
				const images =
					user && m && Array.isArray(m.content)
						? (m.content as Json[]).filter((b) => b?.type === "image")
						: [];
				return this.respond(socket, threadId, id, type, {
					cancelled: false,
					...(user && m ? { editorText: mockMessageText(m) } : {}),
					...(images.length > 0 ? { editorImages: images } : {}),
					...(leaf ? { activeLeafId: leaf } : {}),
				});
			}
			case "get_context_breakdown": {
				const state = this.states.get(threadId);
				const { tokens: usedTokens, contextWindow } = state?.contextUsage ?? {
					tokens: 0,
					contextWindow: 200_000,
				};
				const threshold = state?.compactionBoundaries?.thresholdPercent;
				const thresholdTokens =
					threshold === undefined
						? contextWindow
						: Math.round((contextWindow * threshold) / 100);
				const freeTokens = Math.max(0, thresholdTokens - usedTokens);
				const categories = [
					["system-prompt", 8400],
					["instruction-files", 1400],
					["skills", 900],
					["built-in-tools", 6100],
					["custom-tools", 3700],
					["user-messages", 3400],
					["assistant-messages", 5500],
					["assistant-thinking", 4200],
					["tool-calls", 2500],
					["tool-output", 12100],
				] as const;
				let allocated = 0;
				return this.respond(socket, threadId, id, type, {
					contextWindow,
					usedTokens,
					thresholdTokens,
					freeTokens,
					autoCompactBufferTokens: Math.max(
						0,
						contextWindow - usedTokens - freeTokens,
					),
					categories: categories.map(([id, weight], i) => {
						const tokens =
							i === categories.length - 1
								? usedTokens - allocated
								: Math.floor((usedTokens * weight) / 48_200);
						allocated += tokens;
						return { id, label: id, tokens };
					}),
				});
			}
			case "get_context_report":
				return this.respond(socket, threadId, id, type, {
					model: "claude-sonnet-5",
					contextWindow: 200_000,
					breakdown: {
						contextWindow: 200_000,
						anchored: true,
						usedTokens: 48_200,
						systemPromptTokens: 6_100,
						systemToolsTokens: 9_800,
						systemContextTokens: 2_300,
						instructionFilesTokens: 1_400,
						skillsTokens: 900,
						messagesTokens: 27_700,
					},
				});
			case "get_usage":
				return this.respond(socket, threadId, id, type, this.usage.report());
			case "list_reset_credits":
				return this.respond(socket, threadId, id, type, this.usage.credits());
			case "redeem_reset_credit":
				return this.respond(socket, threadId, id, type, this.usage.redeem());
			case "get_session_stats":
				return this.respond(socket, threadId, id, type, {
					sessionId: "s1",
					userMessages: 1,
					assistantMessages: 5,
					toolCalls: 3,
					toolResults: 3,
					totalMessages: 9,
					tokens: {
						input: 98_000,
						output: 4_200,
						reasoning: 800,
						cacheRead: 310_000,
						cacheWrite: 0,
						total: 413_000,
					},
					premiumRequests: 0,
					cost: 0.2381,
					promptCache: this.promptCacheStatus(threadId),
				});
			case "plan_approval":
				this.planProposals.delete(threadId);
				this.waiters.get(`plan:${threadId}`)?.(frame);
				this.waiters.delete(`plan:${threadId}`);
				this.broadcast({ type: "plan.resolved", threadId }, threadId);
				this.refreshThreadState(threadId);
				return this.respond(
					socket,
					threadId,
					id,
					type,
					frame.option === "save"
						? {
								approved: true,
								dispatched: false,
								reason: "saved",
								// 同 Core：相对路径按会话工作目录解析
								savedPath: String(frame.savePath).startsWith("/")
									? frame.savePath
									: `/home/user/workspace/repo/${frame.savePath}`,
								freshSessionStarted: true,
							}
						: { approved: frame.approved === true, dispatched: true },
				);
			case "get_precise_mode":
			case "set_precise_mode": {
				if (state.preciseModeEnabled === undefined)
					return this.respond(
						socket,
						threadId,
						id,
						type,
						undefined,
						`Unknown command: ${type}`,
					);
				const enabled =
					type === "get_precise_mode"
						? state.preciseModeEnabled
						: frame.enabled === true;
				if (enabled !== state.preciseModeEnabled) {
					if (
						enabled &&
						(state.planModeEnabled ||
							state.goal?.enabled ||
							state.goal?.goal.status === "paused")
					)
						return this.respond(
							socket,
							threadId,
							id,
							type,
							undefined,
							"Exit plan or goal mode first.",
						);
					this.states.set(threadId, { ...state, preciseModeEnabled: enabled });
					this.appendRaw(threadId, "mode_change", {
						mode: enabled ? "precise" : "none",
					});
					this.frame(threadId, { type: "config_update" });
				}
				return this.respond(socket, threadId, id, type, { enabled });
			}
			case "guided_goal":
				if (state.preciseModeEnabled)
					return this.respond(
						socket,
						threadId,
						id,
						type,
						undefined,
						"Exit precise mode first.",
					);
				this.respond(socket, threadId, id, type, { started: true });
				await this.runPrompt(threadId, String(frame.initial ?? ""), {
					guided: true,
				});
				return;
			case "set_plan_mode":
				if (frame.enabled && state.preciseModeEnabled)
					return this.respond(
						socket,
						threadId,
						id,
						type,
						undefined,
						"Exit precise mode first.",
					);
				this.states.set(threadId, {
					...state,
					planModeEnabled: frame.enabled === true,
				});
				return this.respond(socket, threadId, id, type, {
					enabled: frame.enabled === true,
				});
			case "set_agents_paused":
				this.states.set(threadId, {
					...state,
					agentsPaused: frame.enabled === true,
				});
				return this.respond(socket, threadId, id, type);
			case "set_todos":
				this.states.set(threadId, {
					...state,
					todoPhases: frame.phases as SessionState["todoPhases"],
				});
				return this.respond(socket, threadId, id, type, {
					todoPhases: frame.phases,
				});
			case "prompt":
			case "abort_and_prompt": {
				this.heldAnswers.flush(threadId);
				if (frame.orynAsideSteer !== undefined)
					this.setAside(threadId, String(frame.orynAsideSteer), {
						handling: "steered",
					});
				const files = this.library.deliver(threadId, frame.orynFiles);
				const message =
					files &&
					this.withAttachments(
						threadId,
						this.withDraftEdits(threadId, String(frame.message ?? "")),
						frame.orynAttachments,
						files,
					);
				if (message === null)
					return this.respond(
						socket,
						threadId,
						id,
						type,
						undefined,
						"attachment delivery failed: attachment not found",
					);
				this.respond(socket, threadId, id, type, { agentInvoked: true });
				this.composer.learn(threadId, String(frame.message ?? ""));
				// 同 orynd：主人接着聊，已归档的线程移出归档
				const at = this.threads.get(threadId);
				if (at?.archivedAt) this.upsertThread({ ...at, archivedAt: undefined });
				// 主人在 Bot 主线上发出消息：结束它的首轮（M49）
				this.bots.endFirstRun(threadId);
				await this.runPendingCompaction(threadId);
				await this.runPrompt(threadId, message);
				return;
			}
			case "abort_and_deliver_queue": {
				const q = this.queues.get(threadId);
				const queued = q ? [...q.steering, ...q.followUp] : [];
				if (queued.length === 0) {
					return this.respond(socket, threadId, id, type, { aborted: false });
				}
				this.queues.set(threadId, { steering: [], followUp: [] });
				this.frame(threadId, {
					type: "queue_update",
					steering: [],
					followUp: [],
					liveSteered: 0,
				});
				this.respond(socket, threadId, id, type, { aborted: true });
				for (const msg of queued) await this.runPrompt(threadId, msg);
				return;
			}
			case "abort_and_restore_queue": {
				const q = this.queues.get(threadId);
				const steering = (q?.steering ?? []).map((text) => ({ text }));
				const followUp = (q?.followUp ?? []).map((text) => ({ text }));
				this.queues.set(threadId, { steering: [], followUp: [] });
				this.frame(threadId, {
					type: "queue_update",
					steering: [],
					followUp: [],
					liveSteered: 0,
				});
				return this.respond(socket, threadId, id, type, { steering, followUp });
			}
			case "resume": {
				const q = this.queues.get(threadId);
				const queued = q ? [...q.steering, ...q.followUp] : [];
				if (queued.length > 0) {
					this.queues.set(threadId, { steering: [], followUp: [] });
					this.frame(threadId, {
						type: "queue_update",
						steering: [],
						followUp: [],
						liveSteered: 0,
					});
					this.respond(socket, threadId, id, type);
					for (const msg of queued) await this.runPrompt(threadId, msg);
					return;
				}
				const hist = this.entries.get(threadId) ?? [];
				if (hist.length === 0) {
					return this.respond(
						socket,
						threadId,
						id,
						type,
						undefined,
						"Nothing to resume",
					);
				}
				this.respond(socket, threadId, id, type);
				await this.runPrompt(threadId, "", { resume: true });
				return;
			}
			case "bash": {
				this.appendEntry(threadId, {
					role: "bashExecution",
					command: String(frame.command),
					output: "Linux orb-mock 6.12.0 #1 SMP x86_64 GNU/Linux\n",
					exitCode: 0,
					cancelled: false,
					truncated: false,
					excludeFromContext: frame.excludeFromContext === true,
					timestamp: Date.now(),
				});
				return this.respond(socket, threadId, id, type, { exitCode: 0 });
			}
			case "eval": {
				this.appendEntry(threadId, {
					role: "pythonExecution",
					code: String(frame.code ?? ""),
					output: "ok\n",
					exitCode: 0,
					cancelled: false,
					truncated: false,
					excludeFromContext: frame.excludeFromContext === true,
					timestamp: Date.now(),
				});
				return this.respond(socket, threadId, id, type, { exitCode: 0 });
			}
			case "fork":
			case "fork_from":
				return this.respond(
					socket,
					threadId,
					id,
					type,
					undefined,
					"use_oryn_fork",
				);
			// runner 那台机器自己的 SSH 主机（M18）；orb 线程的同名命令在真实控制面里被拦或直通，mock 不区分
			case "get_ssh_hosts":
			case "ssh_manage":
			case "ssh_test":
				try {
					return this.respond(
						socket,
						threadId,
						id,
						type,
						this.ssh.runnerCmd(type, frame),
					);
				} catch (e) {
					return this.respond(
						socket,
						threadId,
						id,
						type,
						undefined,
						e instanceof Error ? e.message : String(e),
					);
				}
			default:
				return this.respond(socket, threadId, id, type, {});
		}
	}

	/** 演示用提示缓存：Anthropic 5 分钟档，续期已排在触达后 4 分 30 秒，空闲 30 分钟后放弃。 */
	private promptCacheStatus(threadId: string): PromptCacheStatus {
		let touchedAt = this.cacheTouchedAt.get(threadId);
		if (touchedAt === undefined) {
			touchedAt = Date.now() - 28_000;
			this.cacheTouchedAt.set(threadId, touchedAt);
		}
		const ttlMs = 300_000;
		const expired = Date.now() >= touchedAt + ttlMs;
		return {
			state: expired ? "cold" : "warm",
			...(expired
				? { reason: { kind: "expired", at: touchedAt + ttlMs } }
				: {}),
			inferred: false,
			tier: "short",
			touchedAt,
			ttlMs,
			cachedTokens: 86_200,
			nextTokens: 88_400,
			warming: expired
				? { state: "inactive", reason: "agent run settled" }
				: {
						state: "scheduled",
						nextWarmAt: touchedAt + 270_000,
						stopsAt: touchedAt + 1_800_000,
					},
		};
	}

	private waitFor(key: string): Promise<Json> {
		return new Promise((resolve) => this.waiters.set(key, resolve));
	}

	/** fakeomp 风格的一轮：流式帧 + 条目复制。 */
	/** 发送前的那次压缩：与真 Core 一致，在 agent_start 之前执行。 */
	private async runPendingCompaction(threadId: string) {
		const state = this.states.get(threadId);
		const pending = state?.pendingColdCompaction;
		if (!state || !pending) return;
		this.frame(threadId, {
			type: "auto_compaction_start",
			reason: "idle",
			action: pending.method,
		});
		await sleep(this.delay * 8);
		const tokens = pending.targetTokens ?? 64_000;
		this.states.set(threadId, {
			...state,
			pendingColdCompaction: null,
			contextUsage: {
				tokens,
				contextWindow: 400_000,
				percent: (tokens / 400_000) * 100,
			},
		});
		this.frame(threadId, {
			type: "auto_compaction_end",
			action: pending.method,
			aborted: false,
			willRetry: false,
		});
	}

	async runPrompt(
		threadId: string,
		text: string,
		opts?: { resume?: boolean; guided?: boolean },
	) {
		const d = this.delay;
		const t = this.threads.get(threadId);
		if (!t) return;
		if (parseTurnShip(text)) this.reviews.delivering.add(threadId);
		this.upsertThread({ ...t, state: "working", lastMessageAt: Date.now() });
		this.setTurn(threadId, text);
		this.frame(threadId, { type: "agent_start" });
		// 同控制面：新一轮开始时作废缓存的输入框预测
		this.predictions.delete(threadId);
		this.desktop.turn(t.orbId, true);
		if (!opts?.resume) {
			const userMsg = opts?.guided
				? {
						role: "developer",
						synthetic: true,
						attribution: "agent",
						timestamp: Date.now(),
						content: [
							{
								type: "text",
								text: `\`/guided-goal\`: goal mode\n${text ? `<rough-goal>\n${text}\n</rough-goal>` : "No objective stated"}`,
							},
						],
					}
				: { role: "user", content: text, timestamp: Date.now() };
			const uid = `m${this.idSeq++}`;
			this.frame(threadId, {
				type: "message_start",
				messageId: uid,
				message: userMsg,
			});
			this.frame(threadId, {
				type: "message_end",
				messageId: uid,
				message: userMsg,
			});
			await sleep(d);
			this.commit(threadId, uid, this.appendEntry(threadId, userMsg));
		}
		if (opts?.guided) {
			await this.runTextReply(
				threadId,
				text
					? "怎样的结果才算达成这个目标？"
					: "你希望这个线程帮你达成什么目标？",
			);
			return;
		}
		if (t.kind === "assistant") {
			const notice = xdevMountNotice(Date.now());
			const nid = `m${this.idSeq++}`;
			this.frame(threadId, {
				type: "message_start",
				messageId: nid,
				message: notice,
			});
			this.frame(threadId, {
				type: "message_end",
				messageId: nid,
				message: notice,
			});
			await sleep(Math.max(d, 2500));
		}

		// 提示词含「写作块」或 draft：回一条带邮件写作块的消息（手测写作块）
		if (/写作块|draft/i.test(text)) {
			await this.runDraftReply(threadId);
			return;
		}
		// 提示词含「长回合」：多步工具调用（改多个文件、一步失败），手测整轮折叠（T01）与思考时长（T15）；
		// 再含「确认」时最后一步前停下等主人确认（折叠行的待确认标记）
		if (/长回合|long turn/i.test(text)) {
			await this.runLongTurn(threadId, text);
			return;
		}
		// 提示词含「审批」：工具审批卡（mock/approvals.ts）
		if (/审批/.test(text)) {
			await this.runApprovals(threadId, text);
			return;
		}
		// 提示词含「停在一半」：回复写到一半就被中断，手测「继续」
		if (/停在一半|cut short/i.test(text)) {
			await this.runTextReply(
				threadId,
				"先看重连逻辑，退避时间写在",
				"aborted",
			);
			return;
		}
		// 提示词含「选一个」：agent 用 ask 提问；再含「打断」时没等回答就被另一条自动消息打断，再含「很多」时给 8 个长选项，含「看图」时选项带图
		if (/选一个|pick one/i.test(text)) {
			await this.runAskTurn(
				threadId,
				/打断|cut off/i.test(text),
				/很多|long/i.test(text),
				/看图|picture/i.test(text),
			);
			return;
		}
		const ship = parseTurnShip(text);
		if (ship) {
			await this.runShipTurn(threadId, ship);
			return;
		}
		// 提示词含「子代理」：一次派出四个后台子 agent（一个失败、一个窗口未知），手测行上的工具、计时与占用条（T41）
		if (/子代理|subagents/i.test(text)) {
			await this.runSubagents(threadId);
			return;
		}
		// 提示词含「回看」：本轮改动回看（T02）的两轮场景——第一轮改 a.ts 两次、新建一个文件、一次改两个文件；
		// bash 新文件只见于完整对比；之后每轮再改一次 a.ts。加「超时」演示快照不可用；
		// 加「命令」演示只用 bash 改文件的一轮（没有改动芯片，从回合菜单打开完整对比）。
		// 加「很多」演示一次改几十个文件
		if (/回看很多/.test(text)) {
			await this.runLargeTurn(threadId);
			return;
		}
		if (/回看命令/.test(text)) {
			await this.runBashOnlyTurn(threadId);
			return;
		}
		if (/回看|run review/i.test(text)) {
			await this.runReviewTurn(threadId, /超时|timeout/i.test(text));
			return;
		}

		const ts1 = Date.now();
		const mid1 = `m${this.idSeq++}`;
		const thinking =
			"用户要我在 orb 里执行命令并汇报结果。先跑 uname -a 看看内核与架构。";
		const intro = "我先在 orb 里执行一下命令。";
		const pty = /\bpty\b/i.test(text);
		const ptyCommand = "read -p 'Continue? [y/N] ' a; echo $a";
		const callArgs = JSON.stringify(
			pty
				? { command: ptyCommand, pty: true, i: "Asking in terminal" }
				: { command: "uname -a", i: "Checking kernel" },
		);
		const toolCallId = `toolu_${this.idSeq++}`;
		this.frame(threadId, {
			type: "message_start",
			messageId: mid1,
			message: assistant([], ts1, {
				stopReason: undefined,
				...this.turnModel(threadId),
			}),
		});
		const upd = (ev: Json) =>
			this.frame(threadId, {
				type: "message_update",
				messageId: mid1,
				message: { role: "assistant" },
				assistantMessageEvent: ev,
			});
		upd({
			type: "thinking_start",
			contentIndex: 0,
			block: { type: "thinking", thinking: "" },
		});
		for (const chunk of thinking.match(/.{1,6}/gu) ?? []) {
			upd({ type: "thinking_delta", contentIndex: 0, delta: chunk });
			await sleep(d);
		}
		upd({ type: "thinking_end", contentIndex: 0, content: thinking });
		upd({
			type: "text_start",
			contentIndex: 1,
			block: { type: "text", text: "" },
		});
		for (const chunk of intro.match(/.{1,3}/gu) ?? []) {
			upd({ type: "text_delta", contentIndex: 1, delta: chunk });
			await sleep(d);
		}
		upd({ type: "text_end", contentIndex: 1, content: intro });
		upd({
			type: "toolcall_start",
			contentIndex: 2,
			block: { type: "toolCall", id: toolCallId, name: "bash", arguments: {} },
		});
		for (const chunk of callArgs.match(/.{1,8}/gu) ?? []) {
			upd({ type: "toolcall_delta", contentIndex: 2, delta: chunk });
			await sleep(d);
		}
		const call = {
			type: "toolCall",
			id: toolCallId,
			name: "bash",
			arguments: JSON.parse(callArgs) as Json,
		};
		upd({ type: "toolcall_end", contentIndex: 2, toolCall: call });
		const msg1 = assistant(
			[{ type: "thinking", thinking }, { type: "text", text: intro }, call],
			ts1,
			this.turnModel(threadId),
		);
		this.frame(threadId, {
			type: "message_end",
			messageId: mid1,
			message: msg1,
		});
		this.commit(threadId, mid1, this.appendEntry(threadId, msg1));

		this.frame(threadId, {
			type: "tool_execution_start",
			toolCallId,
			toolName: "bash",
			args: call.arguments,
			intent: "Checking kernel",
		});
		let out = "";
		if (pty) {
			// pty:true：在 orb 的终端里运行，等用户作答
			const term = this.openTerm(threadId, "command", ptyCommand, {}, true);
			const ask = "Continue? [y/N] ";
			this.termOut(threadId, term, ask);
			const answer = await new Promise<string>((resolve) => {
				let typed = "";
				term.onInput = (data) => {
					typed += data;
					this.termOut(threadId, term, data.replace(/\r/g, "\r\n"));
					if (/y/i.test(data)) resolve(typed.replace(/\r/g, ""));
				};
			});
			term.onInput = undefined;
			this.termOut(threadId, term, `\r\n${answer}\r\n`);
			this.termExit(threadId, term, 0);
			out = `${ask}${answer}\n${answer}`;
		}
		for (const line of pty
			? []
			: [
					"Linux orb-01jcz8m3 6.12.0-oryn #1 SMP PREEMPT_DYNAMIC",
					" x86_64 GNU/Linux",
				]) {
			await sleep(d * 4);
			out += line;
			this.frame(threadId, {
				type: "tool_execution_update",
				toolCallId,
				toolName: "bash",
				partialResult: { content: [{ type: "text", text: out }] },
			});
		}
		const result = {
			content: [{ type: "text", text: out }],
			details: { exitCode: 0, wallTimeMs: 210 },
		};
		this.frame(threadId, {
			type: "tool_execution_end",
			toolCallId,
			toolName: "bash",
			result,
			isError: false,
		});
		await sleep(d);
		this.appendEntry(threadId, {
			role: "toolResult",
			toolCallId,
			toolName: "bash",
			...result,
			isError: false,
			timestamp: Date.now(),
		});

		if (/ask/i.test(text)) {
			const reqId = `ui-${this.idSeq++}`;
			const req = {
				type: "extension_ui_request",
				id: reqId,
				method: "ask",
				questions: [
					{
						id: "q1",
						question: "输出要包含主机名吗？",
						options: [
							{ label: "包含", description: "原样输出 uname -a" },
							{ label: "去掉主机名" },
						],
						recommended: 0,
					},
					// 提示词另含「分步」：再加三题，走分步填写与汇总
					...(text.includes("分步")
						? [
								{
									id: "q2",
									question: "结果发到哪些地方？",
									options: [
										{ label: "对话里" },
										{ label: "收件箱" },
										{ label: "邮件", description: "发到主人的邮箱" },
									],
									multi: true,
								},
								{
									id: "q3",
									question: "多久跑一次？",
									options: [
										{ label: "每天" },
										{ label: "每周" },
										{ label: "只跑这一次" },
									],
								},
								{
									id: "q4",
									question: "报告叫什么名字？",
									options: [{ label: "系统信息" }],
								},
							]
						: []),
				],
				timeout: 120_000,
			};
			this.pendingUi.set(threadId, [
				...(this.pendingUi.get(threadId) ?? []),
				req,
			]);
			this.frame(threadId, req);
			this.refreshThreadState(threadId);
			await this.waitFor(reqId);
		}
		// 提示词含「桌面」：agent 先操作桌面几秒，再用 desktop_ask_user 请用户登录（同真实扩展的 select 形态）
		if (/桌面|desktop/i.test(text)) {
			await sleep(4000);
			const reqId = `ui-${this.idSeq++}`;
			const reason = "在桌面的浏览器里登录 GitHub 测试号（含二次验证）";
			const req = {
				type: "extension_ui_request",
				id: reqId,
				method: "select",
				title: desktopAskTitle("sign_in", reason),
				options: [DESKTOP_ASK_DONE, DESKTOP_ASK_SKIP],
			};
			this.pendingUi.set(threadId, [
				...(this.pendingUi.get(threadId) ?? []),
				req,
			]);
			this.frame(threadId, req);
			this.desktop.setAsk(t.orbId, {
				threadId,
				requestId: reqId,
				kind: "sign_in",
				reason,
			});
			this.refreshThreadState(threadId);
			await this.waitFor(reqId);
			this.desktop.setAsk(t.orbId, undefined);
			await sleep(2000);
		}
		if (/plan|计划/i.test(text)) {
			const proposal = {
				type: "plan_proposal",
				planFilePath: "/home/user/.omp/plans/reconnect.md",
				title: "重连改造",
				suggestedFileName: "reconnect-plan.md",
				planContent:
					"## 步骤\n\n1. 指数退避\n2. afterSeq 补拉\n3. 端到端测试\n",
				options: ["execute", "compact", "keep_context", "save", "refine"],
				tiers: [
					{
						role: "smol",
						provider: "anthropic",
						model: "claude-haiku-4-5",
						name: "Claude Haiku 4.5",
					},
					{
						role: "default",
						provider: "anthropic",
						model: "claude-sonnet-4-5",
						name: "Claude Sonnet 4.5",
					},
					{
						role: "slow",
						provider: "anthropic",
						model: "claude-opus-4-6",
						name: "Claude Opus 4.6",
						thinkingLevel: "high",
					},
				],
				defaultTier: "default",
			};
			this.planProposals.set(threadId, proposal);
			this.frame(threadId, proposal);
			this.refreshThreadState(threadId);
			await this.waitFor(`plan:${threadId}`);
		}

		const ts2 = Date.now();
		const mid2 = `m${this.idSeq++}`;
		const answer = `命令输出：\n\n\`\`\`text\n${out}\n\`\`\`\n\n内核是 **6.12**，架构 \`x86_64\`。`;
		this.frame(threadId, {
			type: "message_start",
			messageId: mid2,
			message: assistant([], ts2, {
				stopReason: undefined,
				...this.turnModel(threadId),
			}),
		});
		const upd2 = (ev: Json) =>
			this.frame(threadId, {
				type: "message_update",
				messageId: mid2,
				message: { role: "assistant" },
				assistantMessageEvent: ev,
			});
		upd2({
			type: "text_start",
			contentIndex: 0,
			block: { type: "text", text: "" },
		});
		for (const chunk of answer.match(/[\s\S]{1,4}/gu) ?? []) {
			upd2({ type: "text_delta", contentIndex: 0, delta: chunk });
			await sleep(d);
		}
		upd2({ type: "text_end", contentIndex: 0, content: answer });
		const msg2 = assistant([{ type: "text", text: answer }], ts2, {
			stopReason: "stop",
			...this.turnModel(threadId),
		});
		this.frame(threadId, {
			type: "message_end",
			messageId: mid2,
			message: msg2,
		});
		this.commit(threadId, mid2, this.appendEntry(threadId, msg2));
		await this.finishTurn(threadId, text);
	}

	/** 一轮的收尾：agent_end、prompt_result、线程回到空闲，再推一次输入框预测。 */
	private async finishTurn(threadId: string, text: string) {
		const d = this.delay;
		this.frame(threadId, {
			type: "agent_end",
			messages: [],
			isTerminal: true,
			yielded: true,
		});
		this.setTurn(threadId);
		this.desktop.turn(this.threads.get(threadId)?.orbId, false);
		this.frame(threadId, {
			type: "prompt_result",
			agentInvoked: true,
			status: "completed",
			sessionSettled: true,
		});
		this.frame(threadId, { type: "session_settled" });
		const cur = this.threads.get(threadId);
		if (cur)
			this.upsertThread({ ...cur, state: "idle", lastMessageAt: Date.now() });
		if (cur?.orbId && text.includes("oryn-setup"))
			this.recordManualSetup(cur.orbId);
		// 同 omp `composer.predictions`：一轮完成后再发一次请求预测下一条消息（这里固定给 4 个候选，
		// 首条是第二条的前缀，便于在开发模式下试前缀匹配与 Tab 轮换）
		await sleep(d * 4);
		if (this.threads.get(threadId)?.state !== "idle") return;
		const choices = [
			"再看一下磁盘占用",
			"再看一下磁盘占用和内存",
			"把结果整理成表格",
			"接着跑一遍测试",
		];
		this.predictions.set(threadId, choices);
		this.frame(threadId, { type: "oryn_composer_prediction", choices });
	}

	/**
	 * 交付一轮的改动。补充说明里带「多带」时带的文件和选的不一样，「推不上」时推送失败，「有冲突」时和基线冲突，「合并过」时查不出带了哪些。
	 */
	private async runShipTurn(threadId: string, ship: TurnShip) {
		const thread = this.threads.get(threadId);
		const orbId = thread?.orbId;
		const turn = this.leafOf(threadId, this.entries.get(threadId) ?? []);
		const note = ship.note ?? "";
		const conflict = note.includes("有冲突");
		const fails = note.includes("推不上");
		const run = (command: string, i: string): MockToolStep => ({
			thinking: i,
			name: "bash",
			args: { command, i },
			result: {
				content: [{ type: "text", text: "" }],
				details: { exitCode: 0 },
			},
		});
		await this.runToolSteps(
			threadId,
			[
				run("git add -- … && git commit -m '…'", "提交选中的文件"),
				run("git push origin HEAD", "推送"),
			],
			false,
		);
		if (orbId && turn)
			seedShipped(
				orbId,
				turn,
				ship.repos.map((r, i) => {
					const odd = i === 0 && note.includes("多带");
					return {
						mount: r.mount,
						known: true,
						moved: true,
						pushed:
							r.mode !== "commit" &&
							!fails &&
							!(conflict && r.mode === "direct"),
						landed: r.mode === "direct" && !fails && !conflict,
						...(conflict && i === 0 ? { conflicts: r.paths.slice(0, 1) } : {}),
						left: odd ? r.paths.slice(-1) : [],
						...(note.includes("合并过")
							? {}
							: {
									committed: odd
										? [...r.paths.slice(0, -1), "web/src/lib/online.ts"]
										: r.paths,
								}),
					};
				}),
			);
		const opens = ship.repos.some((r) => r.mode === "pr") && !fails;
		if (thread && opens)
			this.upsertThread({
				...(this.threads.get(threadId) ?? thread),
				pulls: [
					...(thread.pulls ?? []),
					{
						repo: "oryn-demo/webapp",
						number: 585,
						title: "交付这一轮的改动",
						state: "open",
						draft: false,
						url: "https://github.com/oryn-demo/webapp/pull/585",
						listening: true,
					},
				],
			});
		await this.runTextReply(
			threadId,
			fails
				? "已经提交，推送被拒绝了。"
				: conflict
					? "和基线有冲突，要怎么合请你定。"
					: opens
						? "PR #585 开好了。"
						: "推上去了。",
		);
	}

	/** 「回看」场景已跑的轮数（按线程）。 */
	private reviewRounds = new Map<string, number>();

	/** 本轮改动回看示例：第一轮含移动、部分成功、挂载和 Bash，之后每轮只改 a.ts 一次。 */
	private async runReviewTurn(threadId: string, timeout: boolean) {
		const orbId = this.threads.get(threadId)?.orbId;
		const turn = this.leafOf(threadId, this.entries.get(threadId) ?? []);
		const round = (this.reviewRounds.get(threadId) ?? 0) + 1;
		this.reviewRounds.set(threadId, round);
		const a = "web/src/review/a.ts";
		const b = "web/src/review/b.ts";
		const aDiff = (n: number) =>
			`@@ -1,3 +1,3 @@\n 1|export const name = "a";\n-2|export const version = ${n - 1};\n+2|export const version = ${n};\n 3|export default ${n > 2 ? "{ name }" : "name"};`;
		const ok = (details: Json): Json => ({
			content: [{ type: "text", text: "ok" }],
			details,
		});
		const steps: MockToolStep[] =
			round === 1
				? [
						{
							thinking: "先改 a.ts 的版本号。",
							name: "edit",
							args: { input: `[${a}]\nPUT 2.=2:\n+v1`, i: "改版本号" },
							result: ok({ path: a, diff: aDiff(1), firstChangedLine: 2 }),
						},
						{
							thinking: "补一份说明。",
							name: "write",
							args: {
								path: "web/src/review/NOTES.md",
								content: "# 说明\n\n回看示例。\n",
								i: "新建说明",
							},
							result: { content: [{ type: "text", text: "ok" }] },
						},
						{
							thinking: "a.ts 与 b.ts 一起改。",
							name: "edit",
							args: {
								input: `[${a}]\nPUT 2.=2:\n+v2\n[${b}]\nPUT 1.=1:\n+b`,
								i: "一起改 a 与 b",
							},
							result: ok({
								perFileResults: [
									{ path: a, diff: aDiff(2), firstChangedLine: 2 },
									{
										path: b,
										diff: ' 1|import a from "./a";\n+2|export const b = a;',
										firstChangedLine: 2,
									},
								],
							}),
						},
						{
							thinking: "用命令生成构建标记。",
							name: "bash",
							args: {
								command: "echo ready > web/src/review/build.txt",
								i: "生成构建标记",
							},
							result: ok({ exitCode: 0 }),
						},
						{
							// Core 的移动结果：path / move 都是目标，原路径在 sourcePath
							thinking: "把 b.ts 改名为 c.ts。",
							name: "edit",
							args: { input: `[${b}]\nMV web/src/review/c.ts`, i: "改名 b.ts" },
							result: ok({
								path: "/home/user/workspace/repo/web/src/review/c.ts",
								move: "/home/user/workspace/repo/web/src/review/c.ts",
								sourcePath: "/home/user/workspace/repo/web/src/review/b.ts",
								op: "update",
								diff: "",
							}),
						},
						{
							// 部分成功：一处操作被拒，其余已落地（Core 返回 isError）
							thinking: "a.ts 再改两处。",
							name: "edit",
							args: {
								input: `[${a}]\nPUT 3.=3:\n+x\nPUT 9.=9:\n+y`,
								i: "a.ts 再改两处",
							},
							result: ok({
								path: a,
								op: "update",
								diff: "-3|export default name;\n+3|export default { name };",
								firstChangedLine: 3,
								rejected: "Operation 2 makes no change to web/src/review/a.ts.",
							}),
							isError: true,
						},
						{
							thinking: "关联仓库 oryn-core 里同步一处。",
							name: "edit",
							args: {
								input:
									"[/home/user/workspace/linked/oryn-core/src/session.ts]\nPUT 2.=2:\n+seq",
								i: "改关联仓库",
							},
							result: ok({
								path: "/home/user/workspace/linked/oryn-core/src/session.ts",
								op: "update",
								diff: "-2|export const seq = 0;\n+2|export const seq = 1;",
								firstChangedLine: 2,
							}),
						},
					]
				: [
						{
							thinking: "再改一次 a.ts。",
							name: "edit",
							args: { input: `[${a}]\nPUT 2.=2:\n+again`, i: "再改 a.ts" },
							result: ok({
								path: a,
								diff: aDiff(round + 1),
								firstChangedLine: 2,
							}),
						},
					];
		await this.runToolSteps(threadId, steps, false);
		if (orbId && turn)
			seedReviewSnapshot(orbId, turn, timeout ? "timeout" : round);
		await this.runTextReply(
			threadId,
			round === 1
				? "修改了 a.ts，新建了 NOTES.md，把 b.ts 改名为 c.ts，同步了关联仓库，命令生成了 build.txt。"
				: `又改了一次 a.ts（第 ${round} 轮）。`,
		);
	}

	/** 改了几十个文件的一轮：两个用编辑工具，其余由命令批量替换。 */
	private async runLargeTurn(threadId: string) {
		const orbId = this.threads.get(threadId)?.orbId;
		const turn = this.leafOf(threadId, this.entries.get(threadId) ?? []);
		const ok = (details: Json): Json => ({
			content: [{ type: "text", text: "ok" }],
			details,
		});
		await this.runToolSteps(
			threadId,
			[
				{
					thinking: "先把圆角改成分档。",
					name: "edit",
					args: { input: "[web/src/theme/tokens.ts]", i: "圆角分三档" },
					result: ok({
						path: "web/src/theme/tokens.ts",
						diff: "-1|export const radius = 8;\n+1|export const radius = { sm: 9, md: 12, lg: 18 };",
						firstChangedLine: 1,
					}),
				},
				{
					thinking: "加一个取圆角的 hook。",
					name: "write",
					args: {
						path: "web/src/theme/useRadius.ts",
						content:
							'import { radius, type Radius } from "./tokens";\n\nexport function useRadius(size: Radius): number {\n\treturn radius[size];\n}\n',
						i: "新建 useRadius",
					},
					result: { content: [{ type: "text", text: "ok" }] },
				},
				{
					thinking: "其余组件用脚本替换。",
					name: "bash",
					args: { command: "bun scripts/codemod-radius.ts", i: "批量替换" },
					result: ok({ exitCode: 0 }),
				},
			],
			false,
		);
		if (orbId && turn) seedLargeSnapshot(orbId, turn);
		await this.runTextReply(
			threadId,
			"圆角改成三档，28 个组件都换成了 `useRadius`，检查和测试都过了。",
		);
	}

	/** 只用 bash 改文件的一轮。 */
	private async runBashOnlyTurn(threadId: string) {
		const orbId = this.threads.get(threadId)?.orbId;
		const turn = this.leafOf(threadId, this.entries.get(threadId) ?? []);
		await this.runToolSteps(
			threadId,
			[
				{
					thinking: "用 sed 批量改配置。",
					name: "bash",
					args: {
						command:
							"sed -i 's/limit: 3/limit: 5/; s/30_000/45_000/' web/src/review/options.ts",
						i: "调整重试参数",
					},
					result: {
						content: [{ type: "text", text: "" }],
						details: { exitCode: 0 },
					},
				},
			],
			false,
		);
		if (orbId && turn) seedBashSnapshot(orbId, turn);
		await this.runTextReply(threadId, "用命令调整了重试参数，没有用编辑工具。");
	}

	/** 长回合示例：五步工具调用（读、改两个文件、测试失败、改一个文件、检查），每步一条带思考的助手消息，最后是答复。 */
	private async runLongTurn(threadId: string, text: string) {
		const diff = (n: number) => `@@ -${n} +${n},2 @@\n-old\n+new\n+more`;
		const steps: MockToolStep[] = [
			{
				thinking: "先读一下重连逻辑。",
				name: "read",
				args: { path: "web/src/realtime/socket.ts", i: "读重连逻辑" },
				result: { content: [{ type: "text", text: "export class Socket {}" }] },
			},
			{
				thinking: "改退避与补拉两处。",
				name: "edit",
				args: {
					input:
						"[web/src/realtime/socket.ts]\nPUT 1.=1:\n+backoff\n[web/src/realtime/replay.ts]\nPUT 2.=2:\n+afterSeq",
					i: "改退避与补拉",
				},
				result: {
					content: [{ type: "text", text: "ok" }],
					details: {
						perFileResults: [
							{ path: "web/src/realtime/socket.ts", diff: diff(1) },
							{ path: "web/src/realtime/replay.ts", diff: diff(2) },
						],
					},
				},
			},
			{
				thinking: "跑一下测试。",
				name: "bash",
				args: { command: "bun test realtime", i: "跑测试" },
				result: {
					content: [{ type: "text", text: "1 fail" }],
					details: { exitCode: 1 },
				},
				isError: true,
			},
			{
				thinking: "测试缺了一个断言，补上。",
				name: "edit",
				args: {
					input: "[web/src/realtime/socket.test.ts]\nPUT 3.=3:\n+expect",
					i: "补测试断言",
				},
				result: {
					content: [{ type: "text", text: "ok" }],
					details: {
						perFileResults: [
							{ path: "web/src/realtime/socket.test.ts", diff: diff(3) },
						],
					},
				},
			},
			{
				thinking: "再跑一遍检查。",
				name: "bash",
				args: { command: "bun run check", i: "跑检查" },
				result: {
					content: [{ type: "text", text: "ok" }],
					details: { exitCode: 0 },
				},
			},
		];
		// 「长回合 18 步」：照这几步反复做到那么多，带几句说明，手测按段看（丙）；步数多时放快
		const total = Number(/(\d+)\s*(?:步|steps)/i.exec(text)?.[1] ?? 0);
		if (total > steps.length) {
			const says = [
				"先把重连这一块读清楚。",
				"退避写反了，**先改这里**再补测试。",
				"换一条路：把补拉挪到握手之后。",
				"检查一遍协议文档和手机端。",
			];
			const base = steps.length;
			for (let i = base; i < total; i++)
				steps.push({ ...(steps[i % base] as MockToolStep) });
			for (let k = 0; k * 7 < total; k++)
				(steps[k * 7] as MockToolStep).say = says[k % says.length];
		}
		await this.runToolSteps(
			threadId,
			steps,
			/确认|confirm/i.test(text),
			total > 30 ? this.delay / 10 : undefined,
		);
		await this.runTextReply(
			threadId,
			"改好了：退避与补拉两处都已调整，补了测试断言，检查通过。",
		);
	}

	/**
	 * agent 用 ask 提问（同真实 Core 的 html 表单）：选了、不回答、直接发消息三种结局都接得上；`cut` 时没等主人回答，另一条
	 * 自动消息先到；`long` 时选项又多又长。
	 */
	private async runAskTurn(
		threadId: string,
		cut: boolean,
		long: boolean,
		pictures: boolean,
	) {
		const longOptions = Array.from(
			{ length: 6 },
			(_, i) =>
				`<label><input type="radio" name="store" value="more${i}"> 备选 ${i + 1}：沿用现在的存法，只在登录过期前十分钟换一次，换的时候旧的还能用三十秒，免得正在发的请求被拒</label>`,
		).join("");
		const question = "登录态存在哪里？";
		const html = `<form><p>两种都在 <a href="oryn://thread/${M9_IDS.spaceNeedsYou}">折叠运行线程</a> 里试过，对比写在 <code>web/src/realtime/socket.ts:42</code> 和 pr://oryn-demo/webapp/12。</p><p><a href="oryn://artifact/art_01JDNAVARIANTS000000000000">导航的几个方案</a></p><p><img src="docs/chart.png" alt="两种存法的读写耗时"></p><fieldset><legend>${question}</legend><label><input type="radio" name="store" value="sqlite" checked> SQLite：一个文件，不用另起服务${pictures ? ' <img src="docs/chart.png" alt="单机读写">' : ""}</label><label><input type="radio" name="store" value="redis"> Redis：多个实例能共用${pictures ? ' <img src="docs/chart.png" alt="多实例读写">' : ""}</label>${long ? longOptions : ""}</fieldset></form>`;
		let after: string | undefined;
		const run = async () => {
			const id = `ui-${this.idSeq++}`;
			const req = { type: "extension_ui_request", id, method: "form", html };
			this.pendingUi.set(threadId, [
				...(this.pendingUi.get(threadId) ?? []),
				req,
			]);
			this.askWaits.set(threadId, id);
			this.frame(threadId, req);
			this.refreshThreadState(threadId);
			if (cut)
				setTimeout(
					() =>
						this.interruptAsk(
							threadId,
							'[Oryn message from thread "接口整理" (T-01a2ad1e-2dec-738e-be9e-140c07c8bedb) — sent by an agent, not typed by the owner]\n接口已经合并，字段名改成 sessionId 了。',
						),
					1500,
				);
			const res = await this.waitFor(id);
			this.askWaits.delete(threadId);
			if (typeof res.interrupted === "string") {
				after = res.interrupted;
				return {
					result: {
						content: [{ type: "text", text: "Ask interrupted by message" }],
						details: {},
					},
					isError: true,
				};
			}
			const value = (res.data as Json | undefined)?.store ?? "sqlite";
			const answer =
				value === "redis"
					? "Redis：多个实例能共用"
					: value === "sqlite"
						? "SQLite：一个文件，不用另起服务"
						: `Other: ${value}`;
			return {
				result: {
					content: [{ type: "text", text: JSON.stringify({ store: value }) }],
					details: {
						answers: [{ name: "store", question, answer }],
						...(res.timedOut ? { timedOut: true } : {}),
					},
				},
				isError: false,
			};
		};
		await this.runToolSteps(
			threadId,
			[
				{
					thinking: "存哪里要主人定。",
					name: "ask",
					args: { html },
					result: {},
					run,
					embeds: [
						{
							target: "docs/chart.png",
							sha256: CHART_SHA,
							size: 1257,
							mime: "image/png",
						},
					],
				},
			],
			false,
		);
		if (after !== undefined)
			this.appendEntry(threadId, {
				role: "user",
				content: after,
				timestamp: Date.now(),
			});
		await this.runTextReply(
			threadId,
			after === undefined ? "好，按这个来，我接着改。" : "收到，按你说的继续。",
		);
	}

	/** 插话结束正在等的提问（同 Core）；没有在等的返回 false。 */
	private interruptAsk(threadId: string, text: string): boolean {
		const id = this.askWaits.get(threadId);
		if (id === undefined) return false;
		this.pendingUi.set(
			threadId,
			(this.pendingUi.get(threadId) ?? []).filter((r) => r.id !== id),
		);
		this.broadcast({ type: "ui.resolved", threadId, requestId: id }, threadId);
		this.waiters.get(id)?.({ interrupted: text });
		this.waiters.delete(id);
		this.refreshThreadState(threadId);
		return true;
	}

	private async runSubagents(threadId: string) {
		const toolCallId = `toolu_${this.idSeq++}`;
		await this.runToolSteps(
			threadId,
			[
				{
					thinking: "四件事互不相干，分头做。",
					toolCallId,
					name: "task",
					args: this.subagents.args(),
					result: this.subagents.spawn(threadId, toolCallId),
				},
			],
			false,
		);
		void this.subagents.run(threadId, toolCallId);
		await sleep(12_000);
		await this.runTextReply(threadId, "已经派出四个子 agent，做完再汇总。");
	}

	/** 逐步跑工具调用：每步一条带思考的助手消息 + 工具执行；`confirmLast` 时最后一步前等主人确认。 */
	private async runToolSteps(
		threadId: string,
		steps: MockToolStep[],
		confirmLast: boolean,
		d = this.delay,
	) {
		for (const [k, step] of steps.entries()) {
			if (k === steps.length - 1 && confirmLast) {
				const reqId = `ui-${this.idSeq++}`;
				const req = {
					type: "extension_ui_request",
					id: reqId,
					method: "confirm",
					title: "要跑全量检查吗？",
					message: "全量检查大约需要 1 分钟。",
				};
				this.pendingUi.set(threadId, [
					...(this.pendingUi.get(threadId) ?? []),
					req,
				]);
				this.frame(threadId, req);
				this.refreshThreadState(threadId);
				await this.waitFor(reqId);
			}
			const ts = Date.now();
			const mid = `m${this.idSeq++}`;
			const toolCallId = step.toolCallId ?? `toolu_${this.idSeq++}`;
			const call = {
				type: "toolCall",
				id: toolCallId,
				name: step.name,
				arguments: step.args,
			};
			this.frame(threadId, {
				type: "message_start",
				messageId: mid,
				message: assistant([], ts, {
					stopReason: undefined,
					...this.turnModel(threadId),
				}),
			});
			const upd = (ev: Json) =>
				this.frame(threadId, {
					type: "message_update",
					messageId: mid,
					message: { role: "assistant" },
					assistantMessageEvent: ev,
				});
			upd({
				type: "thinking_start",
				contentIndex: 0,
				block: { type: "thinking", thinking: "" },
			});
			for (const chunk of step.thinking.match(/.{1,2}/gu) ?? []) {
				upd({ type: "thinking_delta", contentIndex: 0, delta: chunk });
				await sleep(d * 3);
			}
			upd({ type: "thinking_end", contentIndex: 0, content: step.thinking });
			upd({ type: "toolcall_start", contentIndex: 1, block: { ...call } });
			upd({ type: "toolcall_end", contentIndex: 1, toolCall: call });
			const msg = assistant(
				[
					{ type: "thinking", thinking: step.thinking },
					...(step.say ? [{ type: "text", text: step.say }] : []),
					call,
				],
				ts,
				{ stopReason: "toolUse", ...this.turnModel(threadId) },
			);
			this.frame(threadId, {
				type: "message_end",
				messageId: mid,
				message: msg,
			});
			this.commit(threadId, mid, this.appendEntry(threadId, msg, step.embeds));
			this.frame(threadId, {
				type: "tool_execution_start",
				toolCallId,
				toolName: step.name,
				args: step.args,
			});
			if (!step.run) await sleep(d * 20);
			const { result, isError } = (await step.run?.()) ?? {
				result: step.result,
				isError: step.isError === true,
			};
			this.frame(threadId, {
				type: "tool_execution_end",
				toolCallId,
				toolName: step.name,
				result,
				isError,
			});
			this.appendEntry(threadId, {
				role: "toolResult",
				toolCallId,
				toolName: step.name,
				...result,
				isError,
				timestamp: Date.now(),
			});
			await sleep(d * 4);
		}
	}

	/** 工具审批：一条助手消息里并行几次调用，同时挂出几张卡，各等各的答复。 */
	private async runApprovals(threadId: string, text: string) {
		const asks = mockApprovals(text);
		const ids = asks.map(() => `toolu_${this.idSeq++}`);
		const shown = asks.flatMap((a, i) =>
			a.detached
				? []
				: [{ type: "toolCall", id: ids[i], name: a.name, arguments: a.args }],
		);
		const msg = assistant(
			[{ type: "text", text: "先看重连逻辑，再动手。" }, ...shown],
			Date.now(),
			{ stopReason: "toolUse", ...this.turnModel(threadId) },
		);
		const mid = `m${this.idSeq++}`;
		this.frame(threadId, {
			type: "message_start",
			messageId: mid,
			message: assistant([], Date.now(), {
				stopReason: undefined,
				...this.turnModel(threadId),
			}),
		});
		this.frame(threadId, { type: "message_end", messageId: mid, message: msg });
		this.commit(threadId, mid, this.appendEntry(threadId, msg));
		await Promise.all(
			asks.map(async (a, i) => {
				const toolCallId = ids[i];
				if (!a.detached)
					this.frame(threadId, {
						type: "tool_execution_start",
						toolCallId,
						toolName: a.name,
						args: a.args,
					});
				const id = `ui-${this.idSeq++}`;
				const req = {
					type: "extension_ui_request",
					id,
					method: "select",
					title: a.title,
					options: a.options,
					approval: true,
					toolCallId,
				};
				this.pendingUi.set(threadId, [
					...(this.pendingUi.get(threadId) ?? []),
					req,
				]);
				this.frame(threadId, req);
				this.refreshThreadState(threadId);
				const res = await this.waitFor(id);
				const ok = typeof res.value === "string" && res.value !== "Deny";
				if (a.detached) return;
				const result = {
					content: [
						{
							type: "text",
							text: ok ? "完成" : `Tool call denied by user: ${a.name}`,
						},
					],
				};
				this.frame(threadId, {
					type: "tool_execution_end",
					toolCallId,
					toolName: a.name,
					result,
					isError: !ok,
				});
				this.appendEntry(threadId, {
					role: "toolResult",
					toolCallId,
					toolName: a.name,
					...result,
					isError: !ok,
					timestamp: Date.now(),
				});
			}),
		);
		await this.runTextReply(threadId, "知道了，按你的决定继续。");
	}

	/** 写作块示例。 */
	private async runDraftReply(threadId: string) {
		const answer = [
			"好的，我起草了一封邮件，可以直接在下面修改：",
			"",
			'```draft-email subject="周五会议改期" to="sam@example.com"',
			"Hi Sam，",
			"",
			"周五的例会我这边临时有冲突，想改到下周一上午 10 点，不知道你是否方便？",
			"",
			"会议内容不变，仍然过一遍 **重连改造** 的进度和下一步计划。",
			"",
			"如果周一不合适，告诉我你方便的时间，我来调整日程。",
			"",
			"谢谢！",
			"Alex",
			"```",
			"",
			"需要更正式或更简短的版本，告诉我即可。",
		].join("\n");
		await this.runTextReply(threadId, answer);
	}

	private async runTextReply(
		threadId: string,
		answer: string,
		stopReason = "stop",
	) {
		const d = this.delay;
		const ts = Date.now();
		const mid = `m${this.idSeq++}`;
		this.frame(threadId, {
			type: "message_start",
			messageId: mid,
			message: assistant([], ts, {
				stopReason: undefined,
				...this.turnModel(threadId),
			}),
		});
		const upd = (ev: Json) =>
			this.frame(threadId, {
				type: "message_update",
				messageId: mid,
				message: { role: "assistant" },
				assistantMessageEvent: ev,
			});
		upd({
			type: "text_start",
			contentIndex: 0,
			block: { type: "text", text: "" },
		});
		for (const chunk of answer.match(/[\s\S]{1,4}/gu) ?? []) {
			upd({ type: "text_delta", contentIndex: 0, delta: chunk });
			await sleep(d);
		}
		upd({ type: "text_end", contentIndex: 0, content: answer });
		const msg = assistant([{ type: "text", text: answer }], ts, {
			stopReason,
			...this.turnModel(threadId),
		});
		this.frame(threadId, { type: "message_end", messageId: mid, message: msg });
		this.commit(threadId, mid, this.appendEntry(threadId, msg));
		await this.finishTurn(threadId, "");
	}
}
