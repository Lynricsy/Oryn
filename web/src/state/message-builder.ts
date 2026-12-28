/**
 * 流式消息重建：把 `message_start` / `message_update`（`messageUpdates:"delta"` 增量投影或完整形态）/
 * `message_end` 还原成一条完整的 AgentMessage，供叠加层渲染。纯函数，便于测试；唯一的副作用是思考块结束时
 * 把时长记进本机缓存（见 thinking-duration.ts），这一刻之后在途消息可能随即被入库条目替换、来不及渲染。
 */

import { isRecord } from "../tool-render/util";
import {
	recordThinkingDuration,
	thinkingDurationKey,
} from "./thinking-duration";

export type JsonRecord = Record<string, unknown>;

/** 叠加层里的在途消息。 */
export interface LiveMessage {
	messageId?: string;
	role: string;
	timestamp?: number;
	/** 提交帧（`oryn_entry_committed`）报的条目 id：该条目入库即接替本消息；未报时为 undefined。 */
	entryId?: string;
	/**
	 * 转录行键：线程状态为每次 `message_start` 分配的唯一身份（`ThreadViewState.liveSerial`）。不由 messageId / 时间戳推出——
	 * 同一毫秒相继开始的助手消息与注入消息可能都没有 messageId；条目接替时经 `ThreadViewState.rowKeys` 沿用。
	 */
	rowKey: string;
	/** 当前重建出的消息对象（结构与 AgentMessage 相同，但字段可能残缺）。 */
	message: JsonRecord;
	/** 每个 toolCall 块累计的参数 JSON 文本（按 contentIndex）。 */
	partialJson: Record<number, string>;
	/**
	 * 已收到 `*_end` 的内容块（按 contentIndex）：块自己的流式结束了，即使下一块迟迟不来
	 * （思考结束后模型还在准备正文），渲染也不再把它当作「进行中」。
	 */
	endedBlocks?: readonly number[];
	/**
	 * 思考块的起止时刻（按 contentIndex，epoch ms），取自 `thinking_start` / `thinking_end` 帧上的 `orynAt`，重放时不变。
	 * 思考块入库前没有时长，「思考了 N 秒」据此推算；没看到两端、或帧上没有时刻的块没有记录。
	 */
	thinkingClock?: Readonly<Record<number, ThinkingSpan>>;
	ended: boolean;
}

/** 一个思考块的起止时刻（服务端时钟，epoch ms）；`end` 未到时还在思考。 */
export interface ThinkingSpan {
	start: number;
	end?: number;
}

/** 控制面记在帧上的时刻（`orynAt`，服务端时钟）；没有时为 undefined。 */
export function frameAt(frame: JsonRecord): number | undefined {
	return typeof frame.orynAt === "number" ? frame.orynAt : undefined;
}

/**
 * 按事件更新思考块计时：只认先看到起点、再看到终点的块；终点到达时记下时长。没有变化时返回原对象。
 */
function tickThinkingClock(
	clock: LiveMessage["thinkingClock"],
	type: unknown,
	idx: number,
	at: number | undefined,
	message: JsonRecord,
): LiveMessage["thinkingClock"] {
	if (idx < 0 || at === undefined) return clock;
	if (type === "thinking_start") return { ...clock, [idx]: { start: at } };
	const span = clock?.[idx];
	if (type !== "thinking_end" || !span || span.end !== undefined) return clock;
	const key = thinkingDurationKey(message, idx);
	if (key) recordThinkingDuration(key, at - span.start);
	return { ...clock, [idx]: { start: span.start, end: at } };
}

function cloneMessage(m: unknown): JsonRecord {
	if (!isRecord(m)) return { content: [] };
	const content = Array.isArray(m.content)
		? m.content.map((b) => (isRecord(b) ? { ...b } : b))
		: m.content;
	return { ...m, content };
}

export function startLiveMessage(
	frame: JsonRecord,
	rowKey: string,
): LiveMessage {
	const message = cloneMessage(frame.message);
	return {
		messageId:
			typeof frame.messageId === "string" ? frame.messageId : undefined,
		role: typeof message.role === "string" ? message.role : "assistant",
		timestamp:
			typeof message.timestamp === "number" ? message.timestamp : undefined,
		rowKey,
		message,
		partialJson: {},
		ended: false,
	};
}

/**
 * 尽力解析残缺的 JSON（流式 toolcall 参数）：补齐未闭合的字符串与括号后再解析，失败返回 undefined。
 */
export function parsePartialJson(text: string): unknown {
	const trimmed = text.trim();
	if (!trimmed) return undefined;
	try {
		return JSON.parse(trimmed);
	} catch {
		// 继续尝试补齐
	}
	const stack: string[] = [];
	let inString = false;
	let escaped = false;
	for (const ch of trimmed) {
		if (inString) {
			if (escaped) escaped = false;
			else if (ch === "\\") escaped = true;
			else if (ch === '"') inString = false;
			continue;
		}
		if (ch === '"') inString = true;
		else if (ch === "{") stack.push("}");
		else if (ch === "[") stack.push("]");
		else if (ch === "}" || ch === "]") stack.pop();
	}
	let fixed = trimmed;
	if (escaped) fixed = fixed.slice(0, -1);
	if (inString) fixed += '"';
	const closers = [...stack].reverse().join("");
	// 依次尝试：直接补括号；去掉悬空的逗号 / 冒号；再去掉尚无值的键
	const candidates = [
		fixed,
		fixed.replace(/[,:]\s*$/, ""),
		fixed.replace(/,?\s*"(?:[^"\\]|\\.)*"\s*:?\s*$/, ""),
	];
	for (const c of candidates) {
		try {
			return JSON.parse(c + closers);
		} catch {
			// 换下一个候选
		}
	}
	return undefined;
}

/** 标志一个内容块流式结束的事件。 */
const BLOCK_END: Record<string, true> = {
	text_end: true,
	thinking_end: true,
	toolcall_end: true,
	image_end: true,
};

/** 超过此长度的流式 toolcall_delta 限制部分 JSON 重解析频率，避免 O(L²) 卡顿。 */
const LARGE_PARTIAL_JSON_LEN = 8192;
const LARGE_PARTIAL_PARSE_MS = 120;
const lastLargeParseAt = new Map<string, number>();

/** 批量应用多条 `message_update`：整批只浅拷贝一次 message 与 content，且每个 toolCall 块批末仅解析一次残缺 JSON。 */
export function applyMessageUpdateBatch(
	live: LiveMessage,
	frames: readonly JsonRecord[],
	start = 0,
	end = frames.length,
): LiveMessage {
	if (start === end) return live;
	const first = frames[start];
	if (end === start + 1 && first) return applyMessageUpdate(live, first);
	let cur = live;
	let draft: {
		content: unknown[];
		partialJson: Record<number, string>;
	} | null = null;
	let endedBlocks: number[] | null = null;
	let thinkingClock = live.thinkingClock;
	let dirtyToolIndices: Set<number> | null = null;
	const clonedBlocks = new Set<number>();

	const commitDraft = () => {
		if (!draft) return;
		const { content, partialJson } = draft;
		if (dirtyToolIndices) {
			const now = Date.now();
			for (const idx of dirtyToolIndices) {
				const text = partialJson[idx];
				if (text === undefined) continue;
				if (text.length > LARGE_PARTIAL_JSON_LEN) {
					const key = `${cur.rowKey}:${idx}`;
					const prevAt = lastLargeParseAt.get(key) ?? 0;
					if (now - prevAt < LARGE_PARTIAL_PARSE_MS) continue;
					lastLargeParseAt.set(key, now);
				}
				const parsed = parsePartialJson(text);
				const block = isRecord(content[idx])
					? (content[idx] as JsonRecord)
					: { type: "toolCall", id: "", name: "", arguments: {} };
				content[idx] = isRecord(parsed)
					? { ...block, arguments: parsed }
					: block;
			}
			dirtyToolIndices = null;
		}
		cur = {
			...cur,
			message: { ...cur.message, content },
			partialJson,
			endedBlocks: endedBlocks ?? cur.endedBlocks,
			thinkingClock,
		};
		draft = null;
		endedBlocks = null;
		clonedBlocks.clear();
	};

	for (let i = start; i < end; i++) {
		const frame = frames[i];
		if (!frame) continue;
		const ev = isRecord(frame.assistantMessageEvent)
			? frame.assistantMessageEvent
			: null;
		const frameMsg = isRecord(frame.message) ? frame.message : null;
		const idx =
			ev && typeof ev.contentIndex === "number" ? ev.contentIndex : -1;
		const marksEnd = Boolean(
			ev &&
				idx >= 0 &&
				typeof ev.type === "string" &&
				BLOCK_END[ev.type] === true,
		);

		// 完整形态或整条替换事件：先落盘前序草稿再按单帧处理
		if (
			(frameMsg &&
				Array.isArray(frameMsg.content) &&
				(!ev || "partial" in ev)) ||
			!ev ||
			ev.type === "start" ||
			ev.type === "done" ||
			ev.type === "error"
		) {
			commitDraft();
			cur = applyMessageUpdate(cur, frame);
			thinkingClock = cur.thinkingClock;
			continue;
		}

		draft ??= {
			content: Array.isArray(cur.message.content)
				? [...cur.message.content]
				: [],
			partialJson: { ...cur.partialJson },
		};
		thinkingClock = tickThinkingClock(
			thinkingClock,
			ev.type,
			idx,
			frameAt(frame),
			cur.message,
		);
		if (marksEnd) {
			const list: number[] = endedBlocks ?? [...(cur.endedBlocks ?? [])];
			if (!list.includes(idx)) list.push(idx);
			endedBlocks = list;
		}
		const c = draft.content;
		const pj = draft.partialJson;
		const block = idx >= 0 && isRecord(c[idx]) ? (c[idx] as JsonRecord) : null;

		switch (ev.type) {
			case "text_start":
				c[idx] = isRecord(ev.block)
					? { ...ev.block, text: "" }
					: { type: "text", text: "" };
				clonedBlocks.add(idx);
				break;
			case "thinking_start":
				c[idx] = isRecord(ev.block)
					? { ...ev.block, thinking: "" }
					: { type: "thinking", thinking: "" };
				clonedBlocks.add(idx);
				break;
			case "toolcall_start":
				c[idx] = isRecord(ev.block)
					? { ...ev.block, arguments: {} }
					: { type: "toolCall", id: "", name: "", arguments: {} };
				pj[idx] = "";
				clonedBlocks.add(idx);
				break;
			case "text_delta":
				if (typeof ev.delta === "string") {
					if (block && clonedBlocks.has(idx)) {
						block.text = `${typeof block.text === "string" ? block.text : ""}${ev.delta}`;
					} else {
						const base = block ?? { type: "text", text: "" };
						c[idx] = {
							...base,
							text: `${typeof base.text === "string" ? base.text : ""}${ev.delta}`,
						};
						clonedBlocks.add(idx);
					}
				}
				break;
			case "thinking_delta":
				if (typeof ev.delta === "string") {
					if (block && clonedBlocks.has(idx)) {
						block.thinking = `${typeof block.thinking === "string" ? block.thinking : ""}${ev.delta}`;
					} else {
						const base = block ?? { type: "thinking", thinking: "" };
						c[idx] = {
							...base,
							thinking: `${typeof base.thinking === "string" ? base.thinking : ""}${ev.delta}`,
						};
						clonedBlocks.add(idx);
					}
				}
				break;
			case "toolcall_delta":
				if (typeof ev.delta === "string") {
					pj[idx] = (pj[idx] ?? "") + ev.delta;
					dirtyToolIndices ??= new Set();
					dirtyToolIndices.add(idx);
				}
				break;
			case "text_end":
				c[idx] = {
					...(block ?? { type: "text" }),
					...(isRecord(ev.block) ? ev.block : {}),
					text:
						typeof ev.content === "string" ? ev.content : (block?.text ?? ""),
				};
				clonedBlocks.add(idx);
				break;
			case "thinking_end":
				c[idx] = {
					...(block ?? { type: "thinking" }),
					...(isRecord(ev.block) ? ev.block : {}),
					thinking:
						typeof ev.content === "string"
							? ev.content
							: (block?.thinking ?? ""),
				};
				clonedBlocks.add(idx);
				break;
			case "image_end":
				if (isRecord(ev.content)) {
					c[idx] = { ...ev.content };
					clonedBlocks.add(idx);
				}
				break;
			case "toolcall_end":
				if (isRecord(ev.toolCall)) {
					c[idx] = { ...ev.toolCall };
					clonedBlocks.add(idx);
				}
				delete pj[idx];
				dirtyToolIndices?.delete(idx);
				lastLargeParseAt.delete(`${cur.rowKey}:${idx}`);
				break;
			default:
				break;
		}
	}
	commitDraft();
	return cur;
}

/** 应用一条 `message_update`，返回新的 LiveMessage（不修改入参）。 */
export function applyMessageUpdate(
	live: LiveMessage,
	frame: JsonRecord,
): LiveMessage {
	const ev = isRecord(frame.assistantMessageEvent)
		? frame.assistantMessageEvent
		: null;
	const frameMsg = isRecord(frame.message) ? frame.message : null;
	const idx = ev && typeof ev.contentIndex === "number" ? ev.contentIndex : -1;
	const endedBlocks =
		ev &&
		idx >= 0 &&
		typeof ev.type === "string" &&
		BLOCK_END[ev.type] === true &&
		!live.endedBlocks?.includes(idx)
			? [...(live.endedBlocks ?? []), idx]
			: live.endedBlocks;
	const thinkingClock = tickThinkingClock(
		live.thinkingClock,
		ev?.type,
		idx,
		frameAt(frame),
		live.message,
	);
	// 完整形态：帧里直接带了整条消息
	if (frameMsg && Array.isArray(frameMsg.content) && (!ev || "partial" in ev)) {
		const message = cloneMessage(frameMsg);
		return {
			...live,
			message,
			role: (message.role as string) ?? live.role,
			endedBlocks,
			thinkingClock,
		};
	}
	if (!ev) return live;
	// 仅拷贝外层 message 与 content 数组，保留未修改的历史内容块引用不变，利于子块 React.memo 命中
	const prevContent = Array.isArray(live.message.content)
		? [...live.message.content]
		: [];
	const message: JsonRecord = { ...live.message, content: prevContent };
	const content = prevContent;
	const partialJson = { ...live.partialJson };
	const block =
		idx >= 0 && isRecord(content[idx]) ? (content[idx] as JsonRecord) : null;
	switch (ev.type) {
		case "start":
			if (isRecord(ev.message))
				return {
					...live,
					message: cloneMessage(ev.message),
					partialJson: {},
					endedBlocks: undefined,
					thinkingClock: undefined,
				};
			return live;
		case "text_start":
			content[idx] = isRecord(ev.block)
				? { ...ev.block, text: "" }
				: { type: "text", text: "" };
			break;
		case "thinking_start":
			content[idx] = isRecord(ev.block)
				? { ...ev.block, thinking: "" }
				: { type: "thinking", thinking: "" };
			break;
		case "toolcall_start":
			content[idx] = isRecord(ev.block)
				? { ...ev.block, arguments: {} }
				: { type: "toolCall", id: "", name: "", arguments: {} };
			partialJson[idx] = "";
			break;
		case "text_delta":
			if (typeof ev.delta === "string") {
				const base = block ?? { type: "text", text: "" };
				content[idx] = {
					...base,
					text: `${typeof base.text === "string" ? base.text : ""}${ev.delta}`,
				};
			}
			break;
		case "thinking_delta":
			if (typeof ev.delta === "string") {
				const base = block ?? { type: "thinking", thinking: "" };
				content[idx] = {
					...base,
					thinking: `${typeof base.thinking === "string" ? base.thinking : ""}${ev.delta}`,
				};
			}
			break;
		case "toolcall_delta":
			if (typeof ev.delta === "string") {
				const text = (partialJson[idx] ?? "") + ev.delta;
				partialJson[idx] = text;
				const base = block ?? {
					type: "toolCall",
					id: "",
					name: "",
					arguments: {},
				};
				let shouldParse = true;
				if (text.length > LARGE_PARTIAL_JSON_LEN) {
					const key = `${live.rowKey}:${idx}`;
					const now = Date.now();
					const prevAt = lastLargeParseAt.get(key) ?? 0;
					if (now - prevAt < LARGE_PARTIAL_PARSE_MS) shouldParse = false;
					else lastLargeParseAt.set(key, now);
				}
				const parsed = shouldParse ? parsePartialJson(text) : undefined;
				content[idx] = isRecord(parsed) ? { ...base, arguments: parsed } : base;
			}
			break;
		case "text_end":
			content[idx] = {
				...(block ?? { type: "text" }),
				...(isRecord(ev.block) ? ev.block : {}),
				text: typeof ev.content === "string" ? ev.content : (block?.text ?? ""),
			};
			break;
		case "thinking_end":
			content[idx] = {
				...(block ?? { type: "thinking" }),
				...(isRecord(ev.block) ? ev.block : {}),
				thinking:
					typeof ev.content === "string" ? ev.content : (block?.thinking ?? ""),
			};
			break;
		case "image_end":
			if (isRecord(ev.content)) content[idx] = { ...ev.content };
			break;
		case "toolcall_end":
			if (isRecord(ev.toolCall)) content[idx] = { ...ev.toolCall };
			delete partialJson[idx];
			lastLargeParseAt.delete(`${live.rowKey}:${idx}`);
			break;
		case "done":
			if (isRecord(ev.message))
				return { ...live, message: cloneMessage(ev.message), partialJson: {} };
			return live;
		case "error":
			if (isRecord(ev.error))
				return { ...live, message: cloneMessage(ev.error), partialJson: {} };
			return live;
		default:
			return live;
	}
	return { ...live, message, partialJson, endedBlocks, thinkingClock };
}

export function endLiveMessage(
	live: LiveMessage,
	frame: JsonRecord,
): LiveMessage {
	const message = isRecord(frame.message)
		? cloneMessage(frame.message)
		: live.message;
	return {
		...live,
		message,
		role: typeof message.role === "string" ? message.role : live.role,
		timestamp:
			typeof message.timestamp === "number"
				? message.timestamp
				: live.timestamp,
		partialJson: {},
		ended: true,
	};
}
