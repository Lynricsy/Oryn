/**
 * Core 注入转录的 `custom_message` / `custom` 负载解析（对齐 oryn-core `modes/interactive/messages.tsx`）。
 * 所有字段都按「可能残缺」处理——条目与流式帧来自外部 JSON。
 */
import type { JsonRecord } from "../state/message-builder";
import { isRecord } from "../tool-render/util";

export const ADVISOR_MESSAGE_TYPE = "advisor";
export const SKILL_PROMPT_MESSAGE_TYPE = "skill-prompt";
/** 旁问里要主任务照做的那一段：Core 以主人的名义放进主会话。 */
export const BTW_INJECT_MESSAGE_TYPE = "btw-inject";
export const LSP_LATE_DIAGNOSTIC_MESSAGE_TYPE = "lsp-late-diagnostic";
export const HANDOFF_MESSAGE_TYPE = "handoff";
export const BACKGROUND_TAN_DISPATCH_MESSAGE_TYPE = "background-tan-dispatch";
/** Core 规则（TTSR）打断 / 提醒时写下的只给模型看的注入消息。 */
export const TTSR_INJECTION_MESSAGE_TYPE = "ttsr-injection";
/** orbd 在 agent 回合中途崩溃后追加的提示（issue #9，`internal/orbdrt/crashmark.go`）。 */
export const AGENT_CRASH_MESSAGE_TYPE = "oryn-agent-crash";

/** Core 在预期内部中止（如计划模式切执行压缩）上打的哨兵标记：渲染层静默跳过。 */
export const SILENT_ABORT_MARKER = "__omp.silent_abort__";

export function isSilentAbortMessage(message: JsonRecord): boolean {
	return message.errorMessage === SILENT_ABORT_MARKER;
}

export function isSkillPromptCustomMessage(message: JsonRecord): boolean {
	return message.customType === SKILL_PROMPT_MESSAGE_TYPE;
}

/** Core 的 guided_goal 以合成指令开启访谈，首个文本块以命令名开头。 */
export function isGuidedGoalKickoff(message: JsonRecord): boolean {
	return (
		message.role === "developer" &&
		message.synthetic === true &&
		customMessageText(message.content).startsWith("`/guided-goal`:")
	);
}

/**
 * 不进转录的消息：
 * - `display: false` 的 custom / hook 消息（如 `xdev-mount-notice`）；
 * - developer 消息：Core 发给模型的控制指令（续跑、`.` 继续、重试纠偏、待办 / 进程提醒、工具后附带的规则上下文……），
 *   Core 自己的 TUI 也不显示。引导式目标的开场除外，它有专门的卡片。
 */
export function isHiddenMessage(message: JsonRecord): boolean {
	if (message.role === "developer") return !isGuidedGoalKickoff(message);
	return (
		(message.role === "custom" || message.role === "hookMessage") &&
		message.display === false
	);
}

/** Core 规则模板（`ttsr-*.md`）的一块：`<system-reminder|interrupt reason="rule_violation" rule="名字" …>正文</…>`。 */
const RULE_BLOCK_RE =
	/<system-(reminder|interrupt) reason="rule_violation" rule="([^"]*)"[^>]*>([\s\S]*?)<\/system-\1>/g;

/**
 * 规则注入给模型的正文，按规则名分块（去掉外层标签），挂到同名的「注入规则」行上展开看。
 * 来源：`ttsr-injection` 自定义消息（打断 / 文字命中），或工具调用后附带规则提醒的 developer 消息——
 * 后者可能是同批多个工具的上下文拼成的一条，规则块之外的内容不取。没有规则块时为空表。
 */
export function ruleInjectionBlocks(message: JsonRecord): Map<string, string> {
	const out = new Map<string, string>();
	if (
		message.customType !== TTSR_INJECTION_MESSAGE_TYPE &&
		message.role !== "developer"
	)
		return out;
	for (const m of customMessageText(message.content).matchAll(RULE_BLOCK_RE)) {
		const name = unescapeXml(m[2] ?? "");
		const body = (m[3] ?? "").trim();
		if (!name || !body) continue;
		const prev = out.get(name);
		out.set(name, prev ? `${prev}\n\n${body}` : body);
	}
	return out;
}

/** 从字符串或 `[{ type: "text", text }]` 内容块提取纯文本。 */
export function customMessageText(content: unknown): string {
	if (typeof content === "string") return content;
	if (!Array.isArray(content)) return "";
	return content
		.map((b) =>
			isRecord(b) && b.type === "text" && typeof b.text === "string"
				? b.text
				: "",
		)
		.filter(Boolean)
		.join("\n\n");
}

/** 反转义 Core XML 模板中用到的实体（`&amp;` 放最后避免二次反转义）。 */
export function unescapeXml(s: string): string {
	return s
		.replaceAll("&lt;", "<")
		.replaceAll("&gt;", ">")
		.replaceAll("&quot;", '"')
		.replaceAll("&apos;", "'")
		.replaceAll("&#39;", "'")
		.replaceAll("&amp;", "&");
}

function nonEmptyStr(v: unknown): string | undefined {
	return typeof v === "string" && v.trim() ? v.trim() : undefined;
}

function positiveInt(v: unknown): number | undefined {
	return typeof v === "number" && Number.isFinite(v) && v > 0
		? Math.floor(v)
		: undefined;
}

// ─── Advisor ──────────────────────────────────────────────────────────────────

export type AdvisorSeverity = "nit" | "concern" | "blocker";
export type AdvisorRank = AdvisorSeverity | "note";

/** 严重度由高到低排序：卡片色调与计数顺序以此为准。 */
export const ADVISOR_RANKS: readonly AdvisorRank[] = [
	"blocker",
	"concern",
	"nit",
	"note",
];

export interface ParsedAdvisorNote {
	note: string;
	severity?: AdvisorSeverity;
	rank: AdvisorRank;
	/** 具名顾问来源；默认顾问（或 `"default"`）为 undefined。 */
	source?: string;
	/** 合并投递时距离发出已过去的回合数（仅 > 0 时存在）。 */
	turnsAgo?: number;
}

export interface ParsedAdvisorMessage {
	notes: ParsedAdvisorNote[];
	worstRank: AdvisorRank;
	/** 非默认顾问来源的去重列表（按出现顺序）。 */
	sources: string[];
	/** 所有建议都来自同一个具名顾问时为该顾问名，否则 undefined。 */
	soleSource?: string;
	/** 存在两个及以上不同来源（含默认顾问与具名顾问混排）时为真。 */
	mixedSources: boolean;
	/** 各严重度计数（按 blocker → concern → nit → note 顺序，只保留 > 0 项）。 */
	counts: Array<{ rank: AdvisorRank; count: number }>;
}

function parseSeverity(v: unknown): AdvisorSeverity | undefined {
	return v === "blocker" || v === "concern" || v === "nit" ? v : undefined;
}

function normalizeAdvisorSource(v: unknown): string | undefined {
	const s = nonEmptyStr(v);
	return s && s !== "default" ? s : undefined;
}

const ADVISORY_TAG_RE = /<advisory(\s[^>]*)?>([\s\S]*?)<\/advisory>/g;
const XML_ATTR_RE = /([\w-]+)="([^"]*)"/g;

function parseAdvisoryXml(text: string): ParsedAdvisorNote[] {
	const out: ParsedAdvisorNote[] = [];
	for (const match of text.matchAll(ADVISORY_TAG_RE)) {
		const attrsText = match[1] ?? "";
		const body = unescapeXml((match[2] ?? "").trim());
		if (!body) continue;
		const attrs: Record<string, string> = {};
		for (const a of attrsText.matchAll(XML_ATTR_RE)) {
			const k = a[1];
			const v = a[2];
			if (k && v !== undefined) attrs[k] = unescapeXml(v);
		}
		const severity = parseSeverity(attrs.severity);
		const turnsNum = attrs.turns_ago ? Number(attrs.turns_ago) : undefined;
		out.push({
			note: body,
			severity,
			rank: severity ?? "note",
			source: normalizeAdvisorSource(attrs.advisor),
			turnsAgo: positiveInt(turnsNum),
		});
	}
	return out;
}

/**
 * 解析 `customType === "advisor"` 消息。
 * 优先取 `details.notes`；缺失时从 `<advisory ...>...</advisory>` XML 恢复；再退回非空纯文本。
 */
export function parseAdvisorMessage(
	message: JsonRecord,
): ParsedAdvisorMessage | null {
	if (message.customType !== ADVISOR_MESSAGE_TYPE) return null;
	const notes: ParsedAdvisorNote[] = [];
	const details = isRecord(message.details) ? message.details : null;
	if (details && Array.isArray(details.notes)) {
		for (const raw of details.notes) {
			if (!isRecord(raw) || typeof raw.note !== "string") continue;
			const body = raw.note.trim();
			if (!body) continue;
			const severity = parseSeverity(raw.severity);
			notes.push({
				note: body,
				severity,
				rank: severity ?? "note",
				source: normalizeAdvisorSource(raw.advisor),
				turnsAgo: positiveInt(raw.turnsAgo),
			});
		}
	}
	if (notes.length === 0) {
		const text = customMessageText(message.content).trim();
		if (text) {
			const xmlNotes = parseAdvisoryXml(text);
			if (xmlNotes.length > 0) {
				notes.push(...xmlNotes);
			} else {
				notes.push({ note: text, rank: "note" });
			}
		}
	}
	if (notes.length === 0) return null;

	const worstRank =
		ADVISOR_RANKS.find((r) => notes.some((n) => n.rank === r)) ?? "note";
	const rawSources = new Set<string | undefined>(notes.map((n) => n.source));
	const sources = [...rawSources].filter((s): s is string => s !== undefined);
	const soleSource =
		rawSources.size === 1 && sources.length === 1 ? sources[0] : undefined;
	const mixedSources = rawSources.size > 1;
	const counts: Array<{ rank: AdvisorRank; count: number }> = [];
	for (const rank of ADVISOR_RANKS) {
		const count = notes.filter((n) => n.rank === rank).length;
		if (count > 0) counts.push({ rank, count });
	}
	return { notes, worstRank, sources, soleSource, mixedSources, counts };
}

// ─── Late LSP Diagnostics ─────────────────────────────────────────────────────

export interface ParsedDiagnosticFile {
	path: string;
	summary: string;
	errored: boolean;
	messages: string[];
}

export interface ParsedLateDiagnostics {
	files: ParsedDiagnosticFile[];
	errored: boolean;
	totalMessages: number;
	summary: string;
	/** 无结构化 `details.files` 时的纯文本兜底（已剥离 `<system-notice>`）。 */
	fallbackText?: string;
}

function stripOuterTag(text: string, tag: string): string {
	const trimmed = text.trim();
	const openRe = new RegExp(`^<${tag}(?:\\s[^>]*)?>\\s*`);
	const closeRe = new RegExp(`\\s*</${tag}>$`);
	if (!openRe.test(trimmed)) return trimmed;
	return trimmed.replace(openRe, "").replace(closeRe, "").trim();
}

export function parseLateDiagnostics(
	message: JsonRecord,
): ParsedLateDiagnostics | null {
	if (message.customType !== LSP_LATE_DIAGNOSTIC_MESSAGE_TYPE) return null;
	const details = isRecord(message.details) ? message.details : null;
	const files: ParsedDiagnosticFile[] = [];
	if (details && Array.isArray(details.files)) {
		for (const raw of details.files) {
			if (!isRecord(raw)) continue;
			const messages = Array.isArray(raw.messages)
				? raw.messages.filter((m): m is string => typeof m === "string" && !!m)
				: [];
			const path = typeof raw.path === "string" ? raw.path : "";
			const summary = typeof raw.summary === "string" ? raw.summary : "";
			const errored = raw.errored === true;
			if (messages.length > 0 || path || summary) {
				files.push({ path, summary, errored, messages });
			}
		}
	}
	if (files.length > 0) {
		const errored = files.some((f) => f.errored);
		const totalMessages = files.reduce((acc, f) => acc + f.messages.length, 0);
		const summary = files
			.map((f) => f.summary)
			.filter(Boolean)
			.join(" · ");
		return { files, errored, totalMessages, summary };
	}
	const fallback = stripOuterTag(
		customMessageText(message.content),
		"system-notice",
	);
	if (!fallback) return null;
	return {
		files: [],
		errored: false,
		totalMessages: 0,
		summary: "",
		fallbackText: fallback,
	};
}

// ─── Skill Prompt ─────────────────────────────────────────────────────────────

export interface ParsedSkillPrompt {
	name: string;
	path?: string;
	lineCount?: number;
	/** 用户附带的指令正文（已去掉开头的 `/skill:<name>` 标记）；无附加指令时为空串。 */
	draft: string;
	/** 完整的加载后技能提示词文本（折叠展示）。 */
	promptText: string;
}

export function parseSkillPrompt(
	message: JsonRecord,
): ParsedSkillPrompt | null {
	if (message.customType !== SKILL_PROMPT_MESSAGE_TYPE) return null;
	const details = isRecord(message.details) ? message.details : null;
	const name = nonEmptyStr(details?.name);
	const promptText = customMessageText(message.content).trim();
	if (!name && !promptText) return null;
	const skillName = name ?? "unknown";
	const token = `/skill:${skillName}`;
	const rawPrompt =
		typeof details?.prompt === "string"
			? details.prompt.trim()
			: typeof details?.args === "string" && details.args.trim()
				? `${token} ${details.args.trim()}`
				: "";
	let draft = rawPrompt;
	if (draft === token) {
		draft = "";
	} else if (
		draft.startsWith(token) &&
		/^\s/.test(draft.charAt(token.length))
	) {
		draft = draft.slice(token.length).trim();
	}
	return {
		name: skillName,
		path: nonEmptyStr(details?.path),
		lineCount: positiveInt(details?.lineCount),
		draft,
		promptText,
	};
}

// ─── Handoff ──────────────────────────────────────────────────────────────────

/** 提取 `customType === "handoff"` 的交接正文（剥离 `<handoff-context>` 标签，与 Core 一致）。 */
export function parseHandoffMessage(message: JsonRecord): string | null {
	if (message.customType !== HANDOFF_MESSAGE_TYPE) return null;
	const text = customMessageText(message.content);
	const open = "<handoff-context>";
	const at = text.indexOf(open);
	if (at === -1) return text.trim();
	const start = at + open.length;
	const end = text.indexOf("</handoff-context>", start);
	return (end === -1 ? text.slice(start) : text.slice(start, end)).trim();
}

// ─── IRC Custom Messages ──────────────────────────────────────────────────────

export type IrcMessageKind = "incoming" | "autoreply" | "relay" | "workpool";

export const IRC_CUSTOM_TYPES: Readonly<Record<string, IrcMessageKind>> = {
	"irc:incoming": "incoming",
	"irc:autoreply": "autoreply",
	"irc:relay": "relay",
	"irc:workpool": "workpool",
};

export interface ParsedIrcMessage {
	kind: IrcMessageKind;
	from?: string;
	to?: string;
	body: string;
	replyTo?: string;
	pool?: string;
	mode?: string;
	progress: boolean;
	broadcast: boolean;
}

/** omp 转发给主会话的卡片正文：`[IRC \`from\` → \`to\`]`、空行、原文（`irc/bus.ts` 的 `#relayToMainUi`）。 */
const IRC_RELAY_HEADER_RE = /^\[IRC `([^`]+)` → `([^`]+)`\]\s*/;
/** 署名后的冒号（全角 / 半角）与其后的空白。 */
const SENDER_COLON_RE = /^[ \t]*[:：]\s*/;

/**
 * agent 常在正文开头再署一次名（「M37SwapS6：……」），卡片头已写明发送方，去掉这层重复。
 * 只认与发送方完全一致的名字加冒号，且去掉后仍有正文。
 */
function stripSenderPrefix(
	body: string,
	names: readonly (string | undefined)[],
): string {
	for (const name of names) {
		if (!name || !body.startsWith(name)) continue;
		const rest = body.slice(name.length);
		const colon = SENDER_COLON_RE.exec(rest);
		if (colon && rest.length > colon[0].length)
			return rest.slice(colon[0].length);
	}
	return body;
}

export function parseIrcCustomMessage(
	message: JsonRecord,
): ParsedIrcMessage | null {
	const customType =
		typeof message.customType === "string" ? message.customType : "";
	const kind = IRC_CUSTOM_TYPES[customType];
	if (!kind) return null;
	const details = isRecord(message.details) ? message.details : null;
	const text = customMessageText(message.content).trim();
	const header = IRC_RELAY_HEADER_RE.exec(text);
	const rawFrom = nonEmptyStr(details?.from) ?? header?.[1];
	const label = nonEmptyStr(details?.fromLabel);
	const from = label ?? rawFrom;
	const to = nonEmptyStr(details?.to) ?? header?.[2];
	const rawBody = kind === "incoming" ? details?.message : details?.body;
	const body = stripSenderPrefix(
		typeof rawBody === "string" && rawBody.trim()
			? rawBody.trim()
			: header
				? text.slice(header[0].length).trim()
				: stripOuterTag(text, "irc"),
		[label, rawFrom],
	);
	if (!body && !from && !to) return null;
	return {
		kind,
		from,
		to,
		body,
		replyTo: nonEmptyStr(details?.replyTo),
		pool: nonEmptyStr(details?.pool),
		mode: nonEmptyStr(details?.mode),
		progress: details?.progress === true,
		broadcast: details?.broadcast === true,
	};
}

/**
 * 一条 IRC 记录的身份（`customType` + 消息 id，没有 id 时用时间戳）：同一条记录先以 `irc_message` 事件到达、
 * 随后又作为消息落盘时据此去重（omp 自己的界面同样按 customType + 时间戳只画一次）。
 */
export function ircMessageKey(message: JsonRecord): string | null {
	const customType =
		typeof message.customType === "string" ? message.customType : "";
	if (!IRC_CUSTOM_TYPES[customType]) return null;
	const details = isRecord(message.details) ? message.details : null;
	const id =
		nonEmptyStr(details?.id) ??
		(typeof message.timestamp === "number"
			? String(message.timestamp)
			: undefined);
	return id ? `${customType}:${id}` : null;
}

/** `irc_message` 内联提示里携带的那条 IRC 记录（提示的 `detail` 是整帧 `{ type, message }`）。 */
export function ircNoticeMessage(detail: unknown): JsonRecord | null {
	return isRecord(detail) && isRecord(detail.message) ? detail.message : null;
}

// ─── Background Tan Dispatch ──────────────────────────────────────────────────

export interface ParsedTanDispatch {
	jobId?: string;
	work: string;
	sessionFile?: string;
}

export function parseTanDispatch(
	message: JsonRecord,
): ParsedTanDispatch | null {
	if (message.customType !== BACKGROUND_TAN_DISPATCH_MESSAGE_TYPE) return null;
	const details = isRecord(message.details) ? message.details : null;
	const work =
		nonEmptyStr(details?.work) ?? customMessageText(message.content).trim();
	const jobId = nonEmptyStr(details?.jobId);
	if (!work && !jobId) return null;
	return {
		jobId,
		work,
		sessionFile: nonEmptyStr(details?.sessionFile),
	};
}

// ─── Agent Crash ──────────────────────────────────────────────────────────────

/** 崩溃时悬挂、被 orbd 补了出错结果的一次工具调用。 */
export interface InterruptedTool {
	toolCallId: string;
	toolName: string;
}

export interface ParsedAgentCrash {
	/** agent 进程的退出码；缺失、非整数或负数（-1 = 未知）时省略，文案不写退出码。 */
	exitCode?: number;
	/** stderr 尾部（去掉首尾空行；可能为空串）。 */
	stderrTail: string;
	interruptedTools: InterruptedTool[];
}

/**
 * 解析 `customType === "oryn-agent-crash"`：`details` 为 `{ exitCode, stderrTail, interruptedTools: [{ toolCallId, toolName }] }`。
 * 字段残缺时照样认出（提示本身比细节重要），残缺的项丢弃。
 */
export function parseAgentCrash(message: JsonRecord): ParsedAgentCrash | null {
	if (message.customType !== AGENT_CRASH_MESSAGE_TYPE) return null;
	const details = isRecord(message.details) ? message.details : {};
	const code = details.exitCode;
	const tools: InterruptedTool[] = [];
	if (Array.isArray(details.interruptedTools))
		for (const it of details.interruptedTools) {
			if (!isRecord(it) || typeof it.toolCallId !== "string" || !it.toolCallId)
				continue;
			tools.push({
				toolCallId: it.toolCallId,
				toolName: typeof it.toolName === "string" ? it.toolName : "",
			});
		}
	return {
		...(typeof code === "number" && Number.isInteger(code) && code >= 0
			? { exitCode: code }
			: {}),
		stderrTail:
			typeof details.stderrTail === "string"
				? details.stderrTail.replace(/^(?:[ \t]*\n)+/, "").trimEnd()
				: "",
		interruptedTools: tools,
	};
}

// ─── Coordinator Stop ─────────────────────────────────────────────────────────

/** Space 协调者中止本回合的记录（`internal/orbdrt/assets/oryn-orb.ts` 的 `STOP_NOTICE_TYPE`）。 */
/** 原来的环境找不到、换到新环境继续时 orbd 写进会话的说明（`orbdrt/sessionrestore.go`）。 */
export const ENVIRONMENT_RENEWED_MESSAGE_TYPE = "oryn-environment-renewed";

export const COORDINATOR_STOP_MESSAGE_TYPE = "oryn-coordinator-stop";

export interface ParsedCoordinatorStop {
	/** Space 名与原因；公开分享里没有，为空串。 */
	space: string;
	reason: string;
}

export function parseCoordinatorStop(
	message: JsonRecord,
): ParsedCoordinatorStop | null {
	if (message.customType !== COORDINATOR_STOP_MESSAGE_TYPE) return null;
	const d = isRecord(message.details) ? message.details : {};
	return {
		space: typeof d.space === "string" ? d.space : "",
		reason: typeof d.reason === "string" ? d.reason : "",
	};
}

// ─── Generic Custom Message Preview ───────────────────────────────────────────

/** 匹配独占一行的 XML 开/闭/自闭合包裹标签（含属性，如 `<system-notice id="foo">`）。 */
const XML_WRAPPER_LINE_RE = /^<\/?[\w-]+(?:\s[^>]*)?\/?>$/;

/** 通用自定义消息折叠时取第一行有意义的正文（跳过空行与 XML 包裹标签行）。 */
export function firstCustomMessagePreview(text: string): string {
	return (
		text
			.split("\n")
			.map((l) => l.trim())
			.find((l) => l && !XML_WRAPPER_LINE_RE.test(l)) ?? ""
	);
}
