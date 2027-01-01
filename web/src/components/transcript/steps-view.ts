/**
 * 显示前把只有步骤、没说话的助手消息并到前一条：一次读一个文件、一次想一下的模型，几条消息里的步骤才排得进同一块版面
 * （连着读的文件叠成一堆、连着想的并成一行）。只改显示用的行，条目不动；并走的行留在列表里、高度为 0，行号不变。
 */
import type { JsonRecord } from "../../state/message-builder";
import {
	readThinkingDuration,
	thinkingDurationKey,
} from "../../state/thinking-duration";
import { isRecord } from "../../tool-render/util";
import type { BubbleRow } from "./bubble-rows";
import { isAnswer } from "./turn-fold";

/** 一行最多并到这么多块；再长就另起一行，几百步的回合仍由虚拟列表只画看得见的部分 */
const MOST_BLOCKS = 24;

/**
 * 哪一刻发出的、想了多久都按「哪条消息的第几块」记着，并走就对不上了，先写到块上。
 * 有的模型不公开思考：块是空的，只有签名或用掉的 token。记成「没公开」，不当它没发生。
 */
function stamp(message: JsonRecord, content: readonly unknown[]): unknown[] {
	const usage = isRecord(message.usage) ? message.usage : undefined;
	const used = Number(usage?.reasoningTokens) || 0;
	// 用量是整条消息的：只有这条消息里的思考全没公开时，才能算到它头上
	let tokens = content.some(
		(b) => isRecord(b) && b.type === "thinking" && String(b.thinking).trim(),
	)
		? 0
		: used;
	return content.map((b, i) => {
		if (!isRecord(b)) return b;
		if (b.type === "toolCall") {
			return typeof message.completedAt === "number"
				? { ...b, calledAt: message.completedAt }
				: b;
		}
		if (b.type !== "thinking") return b;
		if (!String(b.thinking ?? "").trim()) {
			if (!b.thinkingSignature && used === 0) return b;
			const hidden = { type: "redactedThinking", tokens };
			tokens = 0;
			return hidden;
		}
		if (b.duration !== undefined) return b;
		const key = thinkingDurationKey(message, i);
		const duration = key ? readThinkingDuration(key) : undefined;
		return duration === undefined ? b : { ...b, duration };
	});
}

const said = (content: readonly unknown[]): boolean =>
	content.some(
		(b) => isRecord(b) && b.type === "text" && String(b.text ?? "").trim(),
	);

/** 读文件和思考：跨消息也要排在一起，到了上限也接着并 */
const clings = (b: unknown): boolean =>
	isRecord(b) &&
	(b.type === "thinking" ||
		b.type === "redactedThinking" ||
		(b.type === "toolCall" && b.name === "read"));

export interface MergedRows {
	rows: BubbleRow[];
	hidden: Set<number>;
	/** 并走的行 → 并到哪一行 */
	into: ReadonlyMap<number, number>;
}

/** 每个转录一份：原消息没变就沿用上次并好的那条，流式时前面的行不重画。 */
export function createStepMerge(): (
	rows: readonly BubbleRow[],
	hidden: ReadonlySet<number>,
	/** 回合首行、挂脚注的行：自己占一行 */
	apart: (i: number) => boolean,
) => MergedRows {
	/** 自己占一行的、并到别处的：后者多带编号，分开记 */
	const stamped = new WeakMap<JsonRecord, JsonRecord>();
	const moved = new WeakMap<JsonRecord, JsonRecord>();
	const merged = new WeakMap<
		JsonRecord,
		{ parts: JsonRecord[]; message: JsonRecord }
	>();
	/** `from`：并到别的消息里的，每块带上自己那条的编号，菜单才操作得到它 */
	const stampOf = (message: JsonRecord, from?: string): JsonRecord => {
		const kept = from ? moved : stamped;
		let out = kept.get(message);
		if (!out) {
			const content = stamp(message, message.content as unknown[]);
			out = {
				...message,
				content: from
					? content.map((b) => (isRecord(b) ? { ...b, from } : b))
					: content,
			};
			kept.set(message, out);
		}
		return out;
	};
	return (rows, hidden, apart) => {
		const next = [...rows];
		const gone = new Set(hidden);
		const into = new Map<number, number>();
		let head = -1;
		let size = 0;
		let parts: JsonRecord[] = [];
		let froms: (string | undefined)[] = [];
		const close = () => {
			const row = next[head];
			const [first] = parts;
			if (row?.kind === "message" && first) {
				const was = merged.get(first);
				if (
					was?.parts.length === parts.length &&
					parts.every((p, k) => p === was.parts[k])
				)
					next[head] = { ...row, message: was.message };
				else {
					const own = parts.map((m, k) => stampOf(m, froms[k]));
					const message =
						own.length === 1
							? (own[0] as JsonRecord)
							: {
									...own[0],
									content: own.flatMap((m) => m.content as unknown[]),
									stopReason: own.at(-1)?.stopReason,
								};
					merged.set(first, { parts, message });
					next[head] = { ...row, message };
				}
			}
			head = -1;
			size = 0;
			parts = [];
			froms = [];
		};
		for (let i = 0; i < rows.length; i++) {
			if (gone.has(i)) continue;
			const row = rows[i];
			const content = row?.kind === "message" ? row.message.content : null;
			if (
				row?.kind !== "message" ||
				row.message.role !== "assistant" ||
				!Array.isArray(content) ||
				row.live ||
				// 出错、停下的提示挂在它自己那一行
				row.message.stopReason === "error" ||
				row.message.stopReason === "aborted"
			) {
				close();
				continue;
			}
			const joins =
				head >= 0 &&
				!apart(i) &&
				!said(content) &&
				!isAnswer(row.message) &&
				(size < MOST_BLOCKS || clings(content[0]));
			if (joins) {
				parts.push(row.message);
				froms.push(row.entryId);
				gone.add(i);
				into.set(i, head);
			} else {
				close();
				head = i;
				parts = [row.message];
				froms = [undefined];
			}
			size += content.length;
			// 说完的答复后面不再接步骤
			if (isAnswer(row.message)) close();
		}
		close();
		return { rows: next, hidden: gone, into };
	};
}
