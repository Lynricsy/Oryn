/**
 * 由条目 + 叠加层推导出转录的渲染项（活动分支）。
 *
 * - 主会话文件 = `file` 不含 `/` 的 JSONL；子 agent 转录在子目录里，不进主转录。
 * - 一个线程可先后拥有多个主会话文件，按首次出现顺序拼接，文件之间插入「新会话」分隔。
 *   不是最后一个、且只有启动元数据（会话头、模型 / 思考级别、来源记录）的文件是进程在第一条回复前重启留下的，不渲染。
 * - 含叶子指针的文件沿 `parentId` 从叶子回溯到根得到活动分支；其它文件以其最后一条为叶子。
 * - 叠加层只渲染尚未被条目接替的在途消息（提交帧报的条目 id 已入库即接替）与运行中工具（`toolCallId`）。
 * - 助手消息项带「走到它之前」的模型来源轨迹（`lib/turn-role.ts`），在途消息带分支末端的轨迹；回合头据此定身份。
 * - 表情回应（`lib/reaction.ts`）：可回应的用户消息之后的第一条助手消息是它的回复，回复项标 `reacts`，
 *   回复开头的 Emoji 记在用户消息项的 `reaction` 上；在途回复回应历史里的用户消息时，换掉那一项的副本。
 */

import type { Entry } from "../api/client";
import { jobResultOf, withJobFrame } from "../lib/async-jobs";
import {
	ircMessageKey,
	ircNoticeMessage,
	isHiddenMessage,
	parseAgentCrash,
	ruleInjectionBlocks,
} from "../lib/custom-messages";
import type { SessionFiles } from "../lib/local-url";
import { parseOrynMessage } from "../lib/oryn-message";
import { openingText, splitReaction } from "../lib/reaction";
import { indexSpotlight, type SpotlightRecord } from "../lib/spotlight";
import {
	advanceTrail,
	EMPTY_TRAIL,
	parseModelSource,
	type SourceTrail,
	trailOf,
} from "../lib/turn-role";
import {
	parseViewReceipt,
	readViewAnswer,
	type ViewAnswer,
} from "../lib/view/answer";
import { isRecord } from "../tool-render/util";
import type { JsonRecord, ThinkingSpan } from "./message-builder";
import type {
	AsideRow,
	LiveTool,
	Notice,
	ThreadViewState,
} from "./thread-reducer";
import { toolResultIdOf } from "./thread-reducer";

export type TranscriptItem =
	| { kind: "session_divider"; key: string; file: string; seq: number }
	| {
			kind: "message";
			key: string;
			seq: number;
			entryId?: string;
			message: JsonRecord;
			live: boolean;
			/** 接替在途消息的条目：沿用在途时的行键（见 `ThreadViewState.rowKeys`），虚拟列表据此原地交接。 */
			rowKey?: string;
			/** 在途消息里已收到 `*_end` 的内容块（按 contentIndex）。 */
			endedBlocks?: readonly number[];
			/** 在途消息里思考块的本机起止时刻（见 `LiveMessage.thinkingClock`）。 */
			thinkingClock?: Readonly<Record<number, ThinkingSpan>>;
			/** 助手消息：走到它之前的模型来源轨迹（在途消息为分支末端的）。 */
			trail?: SourceTrail;
			/** 用户消息：紧随其后的回复开头的回应 Emoji。 */
			reaction?: string;
			/** 助手消息：它是一条可回应的用户消息的回复，第一个正文块开头的 Emoji 是回应、不进正文。 */
			reacts?: boolean;
	  }
	| {
			kind: "tool";
			key: string;
			seq: number;
			toolCallId: string;
			toolName: string;
	  }
	| { kind: "compaction"; key: string; seq: number; entry: JsonRecord }
	| { kind: "branch_summary"; key: string; seq: number; entry: JsonRecord }
	| {
			kind: "custom_message";
			key: string;
			seq: number;
			entryId?: string;
			entry: JsonRecord;
			rowKey?: string;
	  }
	| {
			kind: "meta";
			key: string;
			seq: number;
			entry: JsonRecord;
			/** mode_change 专用：同一条会话轨迹上前一条 mode_change 的内容（没有则缺省），用来说清这次变了什么 */
			prevMode?: JsonRecord;
			/** ttsr_injection 专用：同处注入给模型的规则正文（来自不进转录的注入消息），行可展开看 */
			detail?: string;
	  }
	| { kind: "notice"; key: string; seq: number; notice: Notice }
	| { kind: "aside"; key: string; seq: number; asideId: string };

type MessageItem = Extract<TranscriptItem, { kind: "message" }>;

const SYNTHETIC_IDS: Record<string, true> = {
	__title__: true,
	__session__: true,
};

/** 渲染时不显示的条目类型（标题槽、会话头、标签、用量等）。 */
const HIDDEN_ENTRY_TYPES: Record<string, true> = {
	title: true,
	session: true,
	label: true,
	model_usage: true,
	credential_pin: true,
	session_init: true,
	custom: true,
	service_tier_change: true,
	sampling_change: true,
	// 会话所在模型预设的记账条目；预设切换带来的模型与思考级别变化另有 model_change / thinking_level_change
	model_preset: true,
};

/** 以元信息行显示的条目类型。未归入任何一组的类型也以元信息行显示（标为未知条目）。 */
const META_ENTRY_TYPES: Record<string, true> = {
	model_change: true,
	thinking_level_change: true,
	mode_change: true,
	ttsr_injection: true,
	title_change: true,
	reset_boundary: true,
};

/** 有专门渲染项的条目类型（见 `entryItem`）。 */
const RENDERED_ENTRY_TYPES = [
	"message",
	"compaction",
	"branch_summary",
	"custom_message",
] as const;

/** 已归类的条目类型：隐藏、元信息、专门渲染三组之并。omp 新增条目类型时由覆盖测试提醒归类。 */
export const KNOWN_ENTRY_TYPES: readonly string[] = [
	...Object.keys(HIDDEN_ENTRY_TYPES),
	...Object.keys(META_ENTRY_TYPES),
	...RENDERED_ENTRY_TYPES,
];

export function isMainFile(file: string): boolean {
	return !file.includes("/");
}

/** 按主会话文件分组（保持首次出现顺序）。 */
export function groupMainFiles(
	entries: readonly Entry[],
): Map<string, Entry[]> {
	const files = new Map<string, Entry[]>();
	for (const e of entries) {
		if (!isMainFile(e.file)) continue;
		let list = files.get(e.file);
		if (!list) {
			list = [];
			files.set(e.file, list);
		}
		list.push(e);
	}
	return files;
}

/** 沿 parentId 从 leaf 回溯，得到根 → 叶子的路径。 */
export function branchPath(
	list: readonly Entry[],
	leafId: string | undefined,
): Entry[] {
	const byId = new Map<string, Entry>();
	let last: Entry | undefined;
	for (const e of list) {
		if (e.entryId in SYNTHETIC_IDS) continue;
		byId.set(e.entryId, e);
		last = e;
	}
	let leaf = leafId ? byId.get(leafId) : undefined;
	if (!leaf && last) {
		// 与 omp 加载器一致：叶子 = 最后一条；写在活动分支之外的条目（带 `activeLeafId`，如迟到的
		// model_usage）不移动叶子，而是指回它写入时的活动叶子
		const p = last.payload;
		leaf =
			isRecord(p) && "activeLeafId" in p
				? typeof p.activeLeafId === "string"
					? byId.get(p.activeLeafId)
					: undefined
				: last;
	}
	const path: Entry[] = [];
	let cur = leaf;
	// 索引只用这一次，走过就移除：遇到环时与断链一样停止，不另建 seen。
	while (cur) {
		byId.delete(cur.entryId);
		path.push(cur);
		cur = cur.parentId ? byId.get(cur.parentId) : undefined;
	}
	return path.reverse();
}

/**
 * 活动分支上的主会话条目（跨文件按顺序拼接）。`leafEntryId` 为 undefined 表示叶子未知（各文件从最后一条回溯）；
 * 为 "" 表示明确的空分支（回退到了会话第一条消息之前）：当前会话文件（最后一个）的分支为空，更早的文件照常。
 */
export function activeBranch(
	entries: readonly Entry[],
	leafEntryId: string | undefined,
): Entry[][] {
	const files = groupMainFiles(entries);
	const branches: Entry[][] = [];
	for (const list of files.values()) {
		// 找不到指定叶子时 branchPath 自身就会回退到该文件的末条。
		branches.push(
			leafEntryId === "" && branches.length === files.size - 1
				? []
				: branchPath(list, leafEntryId),
		);
	}
	return branches;
}

// 只有线程 store 的消费者可按不可变快照引用取缓存；普通 activeBranch 和历史构造
// 始终读取当前内容（mock 服务端会原位改写数组）。每份快照最多保留一个叶子。
interface BranchSnapshot {
	leaf: string | undefined;
	branches: readonly (readonly Entry[])[];
	start?: SourceTrail;
	trail?: SourceTrail;
}

const snapshots = new WeakMap<readonly Entry[], BranchSnapshot>();

function branchSnapshot(entries: readonly Entry[], leaf: string | undefined) {
	const cached = snapshots.get(entries);
	if (cached && cached.leaf === leaf) return cached;
	const next: BranchSnapshot = { leaf, branches: activeBranch(entries, leaf) };
	snapshots.set(entries, next);
	return next;
}

/** 只读线程快照的活动分支，与转录共用路径。 */
export function snapshotBranch(
	entries: readonly Entry[],
	leaf: string | undefined,
): readonly (readonly Entry[])[] {
	return branchSnapshot(entries, leaf).branches;
}

/** 只读线程快照的末端轨迹。向前翻页后必须用新的窗口初值。 */
export function snapshotTrail(
	entries: readonly Entry[],
	leaf: string | undefined,
	start: SourceTrail,
): SourceTrail {
	const snapshot = branchSnapshot(entries, leaf);
	if (snapshot.start !== start || !snapshot.trail) {
		snapshot.start = start;
		snapshot.trail = trailOf(snapshot.branches, start);
	}
	return snapshot.trail;
}

/** 启动文件里允许出现的条目类型（另加来源记录）：包含空启动时自动追加的 reset_boundary 与不渲染的隐藏元数据。 */
const STARTUP_ENTRY_TYPES: Record<string, true> = {
	session: true,
	title: true,
	model_change: true,
	thinking_level_change: true,
	service_tier_change: true,
	reset_boundary: true,
	model_usage: true,
	session_init: true,
	credential_pin: true,
	label: true,
};

/** 分支上只有启动元数据：进程在第一条回复之前重启时留下的会话文件。 */
function startupOnly(branch: readonly Entry[]): boolean {
	return branch.every(
		(e) => STARTUP_ENTRY_TYPES[e.type] || parseModelSource(e) !== undefined,
	);
}

function messageItem(e: Entry, message: JsonRecord): TranscriptItem | null {
	const role = message.role;
	if (role === "toolResult") return null; // 在对应 assistant 的工具卡片里渲染
	// 只给模型看的注入消息与 developer 控制指令：落盘后与在途时都不进转录
	if (isHiddenMessage(message)) return null;
	return {
		kind: "message",
		key: `e${e.seq}`,
		seq: e.seq,
		entryId: e.entryId,
		message,
		live: false,
	};
}

/** Core 也把用量记作 mode_change。只忽略记账字段，新增或移除的其它字段仍算真实变更。 */
function sameGoal(a: JsonRecord, b: JsonRecord): boolean {
	if (a.mode !== b.mode || (a.mode !== "goal" && a.mode !== "goal_paused"))
		return false;
	const current = isRecord(a.data) && a.data.goal;
	const previous = isRecord(b.data) && b.data.goal;
	if (!isRecord(current) || !isRecord(previous)) return false;
	return sameGoalFields(current, previous) && sameGoalFields(previous, current);
}

function sameGoalFields(a: JsonRecord, b: JsonRecord): boolean {
	for (const key in a) {
		if (
			key === "tokensUsed" ||
			key === "timeUsedSeconds" ||
			key === "updatedAt"
		)
			continue;
		if (a[key] !== b[key]) return false;
	}
	return true;
}

function entryItem(
	e: Entry,
	prevMode: JsonRecord | undefined,
): TranscriptItem | null {
	const p = isRecord(e.payload) ? e.payload : {};
	if (HIDDEN_ENTRY_TYPES[e.type]) return null;
	if (e.type === "mode_change" && prevMode) {
		if (sameGoal(p, prevMode)) return null;
		return { kind: "meta", key: `e${e.seq}`, seq: e.seq, entry: p, prevMode };
	}
	if (e.type === "message")
		return isRecord(p.message) ? messageItem(e, p.message) : null;
	if (e.type === "compaction")
		return { kind: "compaction", key: `e${e.seq}`, seq: e.seq, entry: p };
	if (e.type === "branch_summary")
		return { kind: "branch_summary", key: `e${e.seq}`, seq: e.seq, entry: p };
	if (e.type === "custom_message") {
		return p.display === false
			? null
			: {
					kind: "custom_message",
					key: `e${e.seq}`,
					seq: e.seq,
					entryId: e.entryId,
					entry: p,
				};
	}
	// 已知元信息类型与未归类的新类型都以元信息行显示（后者由 MetaLine 标为未知条目）
	return { kind: "meta", key: `e${e.seq}`, seq: e.seq, entry: p };
}

type MetaItem = Extract<TranscriptItem, { kind: "meta" }>;

/**
 * 规则注入的配对：注入正文（不进转录的 developer / `ttsr-injection` 消息）与 `ttsr_injection` 记账条目相邻但先后不定
 * （打断时正文在前，工具后提醒时记账在前），同一批并行工具的多条记账还会共用一条拼起来的正文。
 * 按规则名配对，正文挂到记有该规则的「注入规则」行上（一行多条规则时按记账顺序拼接），不单独成行。
 */
class RulePairing {
	/** 先到的正文：规则名 → 正文 */
	#bodies = new Map<string, string>();
	/** 先到的记账行：规则名 → 等它正文的行 */
	#metas = new Map<string, MetaItem>();
	/** 记账行已配到的正文（按规则名） */
	#found = new Map<MetaItem, Map<string, string>>();

	clear() {
		this.#bodies.clear();
		this.#metas.clear();
	}

	addBodies(blocks: ReadonlyMap<string, string>) {
		for (const [name, body] of blocks) {
			const meta = this.#metas.get(name);
			if (!meta) {
				this.#bodies.set(name, body);
				continue;
			}
			this.#metas.delete(name);
			this.#attach(meta, name, body);
		}
	}

	addMeta(meta: MetaItem) {
		const names = meta.entry.injectedRules;
		if (!Array.isArray(names)) return;
		for (const n of names) {
			if (typeof n !== "string" || !n) continue;
			const body = this.#bodies.get(n);
			if (body === undefined) {
				this.#metas.set(n, meta);
				continue;
			}
			this.#bodies.delete(n);
			this.#attach(meta, n, body);
		}
	}

	#attach(meta: MetaItem, name: string, body: string) {
		let found = this.#found.get(meta);
		if (!found) {
			found = new Map();
			this.#found.set(meta, found);
		}
		found.set(name, body);
		// 按记账顺序（插入顺序可能是正文先到的顺序）
		const order = meta.entry.injectedRules;
		const parts: [string, string][] = [];
		if (Array.isArray(order))
			for (const n of order) {
				const b = typeof n === "string" ? found.get(n) : undefined;
				if (b !== undefined) parts.push([n, b]);
			}
		meta.detail =
			parts.length === 1
				? body
				: parts.map(([n, b]) => `**${n}**\n\n${b}`).join("\n\n");
	}
}

/** 助手消息里有没有正文、思考或工具调用。 */
function hasOutput(message: JsonRecord): boolean {
	return (
		Array.isArray(message.content) &&
		message.content.some(
			(b) =>
				isRecord(b) &&
				(b.type === "toolCall" ||
					[b.text, b.thinking].some(
						(v) => typeof v === "string" && v.trim() !== "",
					)),
		)
	);
}

/**
 * 这一批工具执行时主人按了中断：Core 在结果之后补一条空的 `aborted` 助手消息。已经打印过内容的命令这时只把
 * 输出当错误正文返回，没有任何标记；阻塞的 `task` 只把没跑完的子 agent 记成 `aborted`。补上 `orynStopped`，
 * 卡片与折叠行按「已中断」显示。中断前自己失败的命令带退出码或超时标记，不受影响。
 */
function markStoppedResults(
	results: Map<string, JsonRecord>,
	ids: readonly string[],
) {
	for (const id of ids) {
		const result = results.get(id);
		if (!result) continue;
		const details = isRecord(result.details) ? result.details : {};
		const stopped =
			result.toolName === "task"
				? Array.isArray(details.results) &&
					details.results.some((r) => isRecord(r) && r.aborted === true)
				: (result.toolName === "bash" || result.toolName === "eval") &&
					result.isError === true &&
					details.exitCode === undefined &&
					details.timedOut !== true;
		if (stopped)
			results.set(id, {
				...result,
				details: { ...details, orynStopped: true },
			});
	}
}

/** 提问被消息打断时补上是谁的消息：`message` 是自动消息（卡片说明原因、让主人补答），`owner` 是主人改用消息回答。 */
function markAskEnded(
	results: Map<string, JsonRecord>,
	ids: readonly string[],
	message: JsonRecord,
) {
	for (const id of ids) {
		const result = results.get(id);
		if (result?.toolName !== "ask" || result.isError !== true) continue;
		const details = isRecord(result.details) ? result.details : {};
		if (details.orynAskEnded !== undefined) continue;
		const text = userText(message);
		// 「[Oryn] …」是系统通知（换配置、浏览器授权等），没有来源头行
		const by =
			text.startsWith("[Oryn] ") || parseOrynMessage(text)
				? "message"
				: "owner";
		results.set(id, { ...result, details: { ...details, orynAskEnded: by } });
	}
}

function toolCallIdsOf(message: JsonRecord, into: Set<string>) {
	if (!Array.isArray(message.content)) return;
	for (const b of message.content) {
		if (isRecord(b) && b.type === "toolCall" && typeof b.id === "string")
			into.add(b.id);
	}
}

/** 视图作答：toolCallId → 块路径 → 作答。 */
export type ViewAnswers = Map<string, Map<string, ViewAnswer>>;

export interface TranscriptModel {
	items: TranscriptItem[];
	toolResults: Map<string, JsonRecord>;
	/** 工具结果条目带的文件快照（`Entry.embeds`，录屏的录像）：调用 id → 快照。 */
	toolEmbeds: ReadonlyMap<string, NonNullable<Entry["embeds"]>>;
	liveTools: Record<string, LiveTool>;
	/** 视图（M33）已有的作答（C10）：来自主人消息里的回执与工具结果的 `details.view.answer`。 */
	viewAnswers: ViewAnswers;
	/** 被 agent 崩溃打断的工具调用（见 `TranscriptHistory.interruptedTools`）。 */
	interruptedTools: ReadonlySet<string>;
	/** 工具结果所属的会话文件（解析 `local://` 用）。 */
	sessionFiles: SessionFiles;
}

const NO_IDS: ReadonlySet<string> = new Set();

/** 用户消息的正文（文本块按段落拼接）。 */
function userText(message: JsonRecord): string {
	const c = message.content;
	if (typeof c === "string") return c;
	if (!Array.isArray(c)) return "";
	let text = "";
	for (const b of c) {
		if (!isRecord(b) || b.type !== "text") continue;
		const part = String(b.text ?? "");
		if (part) text = text ? `${text}\n\n${part}` : part;
	}
	return text;
}

/** 助手回复开头的回应 Emoji。 */
function reactionOf(message: JsonRecord): string | undefined {
	const text = openingText(message.content);
	return text === undefined ? undefined : splitReaction(text).emoji;
}

/** 工具结果里阻塞作答带回的 `details.view.answer`。 */
function resultAnswerOf(result: unknown): ViewAnswer | null {
	if (!isRecord(result) || !isRecord(result.details)) return null;
	const view = result.details.view;
	return isRecord(view) ? readViewAnswer(view.answer) : null;
}

type AnswerSeen = Map<string, Map<string, { seq: number; answer: ViewAnswer }>>;

/** 记下一条作答：同一块有多条时取最早的一条（按条目序号；两台设备同时提交时以先到者为准）。 */
function addAnswer(
	seen: AnswerSeen,
	toolCallId: string,
	answer: ViewAnswer,
	seq: number,
) {
	let blocks = seen.get(toolCallId);
	if (!blocks) {
		blocks = new Map();
		seen.set(toolCallId, blocks);
	}
	const prev = blocks.get(answer.block);
	if (!prev || seq < prev.seq) blocks.set(answer.block, { seq, answer });
}

/** 回应目标和视图回执共用正文；合成用户消息可回应，但不算主人作答。 */
function collectUserMessage(seen: AnswerSeen, it: MessageItem): boolean {
	const m = it.message;
	if (m.role !== "user" || isRecord(m.parentIrc)) return false;
	const text = userText(m);
	if (!text) return false;
	if (m.synthetic !== true) {
		const receipt = parseViewReceipt(text);
		if (receipt) addAnswer(seen, receipt.toolCallId, receipt.answer, it.seq);
	}
	return true;
}

/**
 * 同一条 IRC 记录（`irc:incoming` 唤醒 / 插话）先以 `irc_message` 提示到达，随后作为消息落盘：
 * 落盘的那一行在，就不再画提示，免得同一封信出现两张卡片。没有 IRC 提示时原样返回，不新建数组。
 */
function withoutLandedIrc(
	notices: readonly Notice[],
	items: readonly TranscriptItem[],
): readonly Notice[] {
	if (!notices.some((n) => n.kind === "irc_message")) return notices;
	const landed = new Set<string>();
	for (const it of items) {
		const m =
			it.kind === "message"
				? it.message
				: it.kind === "custom_message"
					? it.entry
					: null;
		const key = m && ircMessageKey(m);
		if (key) landed.add(key);
	}
	if (landed.size === 0) return notices;
	return notices.filter((n) => {
		if (n.kind !== "irc_message") return true;
		const m = ircNoticeMessage(n.detail);
		const key = m && ircMessageKey(m);
		return !key || !landed.has(key);
	});
}

/**
 * 转录的历史段：只由条目、叶子、行键与内联提示决定。流式批次只换叠加层（在途消息、运行中工具），
 * 调用方按这些输入单独缓存本段，`buildTranscript` 每批只构建叠加行，历史行、工具结果与作答的引用保持不变。
 */
export interface TranscriptHistory {
	/** 活动分支的行与插在其间的内联提示；从 `overlayAt` 起是排在在途项之后的提示。 */
	items: TranscriptItem[];
	overlayAt: number;
	toolResults: Map<string, JsonRecord>;
	/** 工具结果条目带的文件快照（`Entry.embeds`，录屏的录像）：调用 id → 快照。 */
	toolEmbeds: ReadonlyMap<string, NonNullable<Entry["embeds"]>>;
	/** 历史行里的消息调用过的工具。 */
	calledIds: ReadonlySet<string>;
	/** 视图（M33）作答：活动分支上主人消息里的回执与工具结果条目的 `details.view.answer`。 */
	viewAnswers: ViewAnswers;
	/**
	 * 被 agent 崩溃打断的工具调用（issue #9）：活动分支上 `oryn-agent-crash` 提示之前发起的调用，以及提示里列出的调用。
	 * 卡片只在没有结果、也不在跑时据此显示「已中断」（orbd 正常会补出错的结果，这里兜住结果没落盘的情况）。
	 */
	interruptedTools: ReadonlySet<string>;
	/** 末条条目的序号。 */
	lastSeq: number;
	/** 分支末端的来源轨迹（在途助手消息沿用）。 */
	trail: SourceTrail;
	/** 主会话文件里条目的 id：在途消息的提交帧报出的条目已在其中即被接替，不再渲染。 */
	mainEntryIds: Set<string>;
	/** 工具结果条目所属的会话文件与最后一个主会话文件。 */
	sessionFiles: SessionFiles;
	/** 还没等到回复的可回应用户消息在 `items` 里的下标：在途回复的回应记到它上面。 */
	reactAt?: number;
}

/** 该画出来的旁问：发出时的位置已加载，而且还在眼下这条分支上（回退掉的那段连同它的旁问一起不显示）。 */
function asidesOnBranch(
	s: Pick<ThreadViewState, "entries"> &
		Partial<Pick<ThreadViewState, "asideRows" | "windowStart">>,
	branches: readonly (readonly Entry[])[],
): readonly AsideRow[] {
	const rows = s.asideRows ?? [];
	if (rows.length === 0) return rows;
	const shown = new Set(branches.flatMap((b) => b.map((e) => e.seq)));
	// 写在活动分支之外的记账条目（带 `activeLeafId`）与文件头不说明旁问在哪条分支上
	const main = s.entries.filter(
		(e) =>
			isMainFile(e.file) &&
			!(e.entryId in SYNTHETIC_IDS) &&
			!(isRecord(e.payload) && "activeLeafId" in e.payload),
	);
	return rows.filter((a) => {
		if (a.afterSeq < (s.windowStart ?? 0)) return false;
		const anchor = main.findLast((e) => e.seq <= a.afterSeq);
		return !anchor || shown.has(anchor.seq);
	});
}

export function buildTranscriptHistory(
	s: Pick<ThreadViewState, "entries" | "leafEntryId" | "notices"> &
		Partial<
			Pick<
				ThreadViewState,
				"rowKeys" | "startTrail" | "asideRows" | "windowStart"
			>
		>,
): TranscriptHistory {
	const items: TranscriptItem[] = [];
	const branches = activeBranch(s.entries, s.leafEntryId);
	const lastBranch = branches.findLastIndex((b) => b.length > 0);
	// 只加载了尾部窗口时从窗口起点的轨迹起步：来源记录常在很早的位置（M19 尾部订阅）
	let trail = s.startTrail ?? EMPTY_TRAIL;
	let lastMode: JsonRecord | undefined;
	let shown = 0;
	let hasContent = false;
	let lastWasReset = false;
	const calledIds = new Set<string>();
	let interruptedTools: Set<string> | undefined;
	const seen: AnswerSeen = new Map();
	let reactAt: number | undefined;
	const rules = new RulePairing();
	branches.forEach((branch, i) => {
		if (!branch.length) return;
		rules.clear();
		// 启动文件（不是最后一个、只有启动元数据）不渲染、不出分隔线，但照常参与轨迹
		const render = i === lastBranch || !startupOnly(branch);
		const first = branch[0];
		if (render && shown > 0 && first) {
			items.push({
				kind: "session_divider",
				key: `d${first.seq}`,
				file: first.file,
				seq: first.seq - 0.5,
			});
		}
		if (render) shown++;
		for (const e of branch) {
			if (render) {
				const p = isRecord(e.payload) ? e.payload : undefined;
				const injected =
					e.type === "message" && p && isRecord(p.message)
						? p.message
						: e.type === "custom_message"
							? p
							: undefined;
				if (injected) rules.addBodies(ruleInjectionBlocks(injected));
				const item = entryItem(e, lastMode);
				// 两者之间只隔着工具结果；出现可见消息说明已不是同一次注入
				if (item?.kind === "message") rules.clear();
				if (item?.kind === "meta" && e.type === "ttsr_injection")
					rules.addMeta(item);
				const rowKey = s.rowKeys?.[e.seq];
				if (
					rowKey &&
					(item?.kind === "message" || item?.kind === "custom_message")
				)
					item.rowKey = rowKey;
				if (item?.kind === "message" && item.message.role === "assistant")
					item.trail = trail;
				if (item) {
					if (item.kind === "meta" && e.type === "reset_boundary") {
						// 尚无任何对话内容时或紧接另一条 reset_boundary 后不重复渲染「上下文已清空」
						if (!hasContent || lastWasReset) {
							trail = advanceTrail(trail, e);
							continue;
						}
						lastWasReset = true;
					} else if (
						item.kind === "message" ||
						item.kind === "compaction" ||
						item.kind === "branch_summary" ||
						item.kind === "custom_message" ||
						item.kind === "tool"
					) {
						hasContent = true;
						lastWasReset = false;
					}
					if (item.kind === "message") {
						toolCallIdsOf(item.message, calledIds);
						if (collectUserMessage(seen, item)) reactAt = items.length;
						if (item.message.role === "assistant" && reactAt !== undefined) {
							const target = items[reactAt];
							item.reacts = true;
							const emoji = reactionOf(item.message);
							if (emoji && target?.kind === "message") target.reaction = emoji;
							reactAt = undefined;
						}
					} else if (item.kind === "custom_message") {
						const crash = parseAgentCrash(item.entry);
						if (crash) {
							interruptedTools ??= new Set();
							for (const id of calledIds) interruptedTools.add(id);
							for (const tool of crash.interruptedTools)
								interruptedTools.add(tool.toolCallId);
						}
					}
					items.push(item);
				}
			}
			// 模式轨迹跨会话文件延续（含不渲染的启动文件）
			if (e.type === "mode_change" && isRecord(e.payload)) lastMode = e.payload;
			trail = advanceTrail(trail, e);
		}
	});

	snapshots.set(s.entries, {
		leaf: s.leafEntryId,
		branches,
		start: s.startTrail ?? EMPTY_TRAIL,
		trail,
	});
	const toolResults = new Map<string, JsonRecord>();
	const toolEmbeds = new Map<string, NonNullable<Entry["embeds"]>>();
	const resultFiles = new Map<string, string>();
	let byMention: Map<string, string> | undefined;
	let spotlight: Map<string, SpotlightRecord> | undefined;
	let mainFile: string | undefined;
	const mainEntryIds = new Set<string>();
	// 上一条助手消息之后到达的工具结果
	let batch: string[] = [];
	for (const e of s.entries) {
		// 子 agent 会话里的调用编号可能与主会话相同（模型服务每次都从 `call_0` 编起）：只认主会话的结果
		if (!isMainFile(e.file)) continue;
		const id = toolResultIdOf(e);
		if (id || e.type === "custom") spotlight = indexSpotlight(spotlight, e, id);
		// 调用返回后才结束的后台任务：卡片用它的最后一帧收尾（条目在调用结果之后落盘）
		const job = e.type === "custom" ? jobResultOf(e) : null;
		const base = job && toolResults.get(job.toolCallId);
		if (job && base)
			toolResults.set(
				job.toolCallId,
				withJobFrame(job.toolName, base, job.result),
			);
		if (id && isRecord(e.payload) && isRecord(e.payload.message)) {
			toolResults.set(id, e.payload.message);
			if (e.embeds) toolEmbeds.set(id, e.embeds);
			batch.push(id);
			resultFiles.set(id, e.file);
			const answer = resultAnswerOf(e.payload.message);
			if (answer) addAnswer(seen, id, answer, e.seq);
		}
		const message =
			e.type === "message" && isRecord(e.payload) && e.payload.message;
		if (isRecord(message) && message.role === "assistant") {
			if (message.stopReason === "aborted" && !hasOutput(message))
				markStoppedResults(toolResults, batch);
			batch = [];
		} else if (isRecord(message) && message.role === "user")
			markAskEnded(toolResults, batch, message);
		else if (isRecord(message) && message.role === "fileMention") {
			byMention ??= new Map();
			byMention.set(e.entryId, e.file);
		}
		mainEntryIds.add(e.entryId);
		mainFile = e.file;
	}
	const viewAnswers: ViewAnswers = new Map();
	for (const [id, blocks] of seen) {
		const answers = new Map<string, ViewAnswer>();
		for (const [block, v] of blocks) answers.set(block, v.answer);
		viewAnswers.set(id, answers);
	}

	const lastSeq =
		s.entries.length > 0 ? (s.entries[s.entries.length - 1]?.seq ?? 0) : 0;
	// 内联提示按到达时的 lastSeq 插在历史行之间；排不进去的（到达时已在分支末尾之后）排在在途项之后
	const notices = withoutLandedIrc(s.notices, items);
	const inserts = [
		...notices.map(
			(n): TranscriptItem => ({
				kind: "notice",
				key: n.key,
				seq: n.afterSeq + 0.1,
				notice: n,
			}),
		),
		...asidesOnBranch(s, branches).map(
			(a): TranscriptItem => ({
				kind: "aside",
				key: a.id,
				seq: a.afterSeq + 0.2,
				asideId: a.id,
			}),
		),
	].sort((a, b) => Math.floor(a.seq) - Math.floor(b.seq));
	const out: TranscriptItem[] = inserts.length === 0 ? items : [];
	let ni = 0;
	if (inserts.length > 0) {
		const pending = reactAt === undefined ? undefined : items[reactAt];
		for (const it of items) {
			while (
				ni < inserts.length &&
				Math.floor(inserts[ni]?.seq ?? 0) < it.seq &&
				it.seq <= lastSeq
			) {
				out.push(inserts[ni] as TranscriptItem);
				ni++;
			}
			if (it === pending) reactAt = out.length;
			out.push(it);
		}
	}
	const overlayAt = out.length;
	for (; ni < inserts.length; ni++) out.push(inserts[ni] as TranscriptItem);
	return {
		items: out,
		overlayAt,
		toolResults,
		toolEmbeds,
		calledIds,
		viewAnswers,
		interruptedTools: interruptedTools ?? NO_IDS,
		lastSeq,
		trail,
		mainEntryIds,
		sessionFiles: { byTool: resultFiles, byMention, main: mainFile, spotlight },
		reactAt,
	};
}

/**
 * 历史段 + 叠加层（在途消息、运行中工具）。`history` 须由同一份条目、叶子、行键与提示得到；
 * 流式时调用方缓存历史段并传入；有叠加行时只复制一次历史行数组，不重算历史。
 */
export function buildTranscript(
	s: Pick<
		ThreadViewState,
		| "entries"
		| "leafEntryId"
		| "liveMessage"
		| "liveTools"
		| "liveToolOrder"
		| "notices"
	> &
		Partial<Pick<ThreadViewState, "landing" | "rowKeys">>,
	history: TranscriptHistory = buildTranscriptHistory(s),
): TranscriptModel {
	const { lastSeq, toolResults } = history;
	const overlay: TranscriptItem[] = [];
	const calledIds = s.liveToolOrder.length > 0 ? new Set<string>() : null;
	const extra: AnswerSeen = new Map();
	// 在途消息：等条目接替的已结束消息（landing）在前，正在进行的一条在后；行键与在途时相同，交接不重挂载
	const landingCount = s.landing?.length ?? 0;
	// 表情回应接着历史段配对：在途的用户消息直接记；回应历史里的用户消息时换掉那一行的副本（历史行不改）
	let reactAt = history.reactAt;
	let reactLive: MessageItem | undefined;
	let reacted: { at: number; emoji: string } | undefined;
	for (let i = 0; i <= landingCount; i++) {
		const live = i < landingCount ? s.landing?.[i] : s.liveMessage;
		if (
			!live ||
			isHiddenMessage(live.message) ||
			(live.entryId !== undefined && history.mainEntryIds.has(live.entryId))
		)
			continue;
		const item: MessageItem = {
			kind: "message",
			key: live.rowKey,
			seq: lastSeq + 0.6,
			message: live.message,
			live: !live.ended,
			endedBlocks: live.endedBlocks,
			thinkingClock: live.thinkingClock,
			...(live.message.role === "assistant" ? { trail: history.trail } : {}),
		};
		overlay.push(item);
		if (collectUserMessage(extra, item)) {
			reactLive = item;
			reactAt = undefined;
		} else if (item.message.role === "assistant") {
			if (reactLive) {
				item.reacts = true;
				const emoji = reactionOf(item.message);
				if (emoji) reactLive.reaction = emoji;
			} else if (reactAt !== undefined) {
				item.reacts = true;
				const emoji = reactionOf(item.message);
				if (emoji) reacted = { at: reactAt, emoji };
			}
			reactLive = undefined;
			reactAt = undefined;
		}
		if (calledIds) toolCallIdsOf(live.message, calledIds);
	}
	for (const id of s.liveToolOrder) {
		const tool = s.liveTools[id];
		if (
			!tool ||
			toolResults.has(id) ||
			history.calledIds.has(id) ||
			calledIds?.has(id)
		)
			continue;
		overlay.push({
			kind: "tool",
			key: `lt-${id}`,
			seq: lastSeq + 0.7,
			toolCallId: id,
			toolName: tool.toolName,
		});
	}
	for (const [id, tool] of Object.entries(s.liveTools)) {
		const answer = tool.ended ? resultAnswerOf(tool.result) : null;
		if (answer) addAnswer(extra, id, answer, lastSeq + 0.7);
	}

	let items = history.items;
	if (overlay.length > 0) {
		const at = history.overlayAt;
		items = history.items.concat(overlay);
		// 尾部提示必须排在在途项之后；只挪这一小段，不切出整个历史前缀。
		if (at < history.items.length) {
			items.copyWithin(at + overlay.length, at, history.items.length);
			let i = at;
			for (const item of overlay) items[i++] = item;
		}
		const target = reacted ? items[reacted.at] : undefined;
		if (reacted && target?.kind === "message")
			items[reacted.at] = { ...target, reaction: reacted.emoji };
	}
	return {
		items,
		toolResults,
		toolEmbeds: history.toolEmbeds,
		liveTools: s.liveTools,
		viewAnswers: mergeAnswers(history.viewAnswers, extra),
		interruptedTools: history.interruptedTools,
		sessionFiles: history.sessionFiles,
	};
}

/** 叠加层的作答并入历史作答：叠加层的序号都在历史之后，同一块已有历史作答时以历史为准；没有新作答时沿用历史的引用。 */
function mergeAnswers(history: ViewAnswers, extra: AnswerSeen): ViewAnswers {
	if (extra.size === 0) return history;
	const out: ViewAnswers = new Map(history);
	for (const [id, blocks] of extra) {
		const merged = new Map(history.get(id));
		for (const [b, v] of blocks) if (!merged.has(b)) merged.set(b, v.answer);
		out.set(id, merged);
	}
	return out;
}

/** 上一条 assistant 回复；还没有时 undefined。 */
export const lastReply = (entries: readonly Entry[]): Entry | undefined =>
	entries.findLast(
		(e) =>
			e.type === "message" &&
			isRecord(e.payload) &&
			isRecord(e.payload.message) &&
			e.payload.message.role === "assistant",
	);

/**
 * 上一条 assistant 回复用的登录账号编号；它不是 `provider` 的、或没带编号时 undefined。
 * 只说明上一条：账号用完或登录失效时网关会换别的。
 */
export function lastCredential(
	entries: readonly Entry[],
	provider: string,
): number | undefined {
	const last = lastReply(entries);
	const m = last && isRecord(last.payload) ? last.payload.message : undefined;
	return isRecord(m) &&
		m.provider === provider &&
		typeof m.credentialId === "number"
		? m.credentialId
		: undefined;
}

/** 本线程全部 assistant 消息的成本合计（美元）。 */
export function threadCost(entries: readonly Entry[]): number {
	let total = 0;
	for (const e of entries) {
		if (
			e.type !== "message" ||
			!isRecord(e.payload) ||
			!isRecord(e.payload.message)
		)
			continue;
		const usage = e.payload.message.usage;
		if (
			isRecord(usage) &&
			isRecord(usage.cost) &&
			typeof usage.cost.total === "number"
		)
			total += usage.cost.total;
	}
	return total;
}
