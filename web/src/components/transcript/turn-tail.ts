/**
 * 一轮的末尾：最后一段答复与用量脚注之间留给宿主的位置（本轮改动卡用）。
 *
 * 后台任务、顾问会在同一回合里再唤醒 agent，所以一轮可以有几段说完的答复，但只有一个末尾：
 * agent 又动起来时先留在上一段答复下面（`held`），再次停下才移到新的最后一段之后。
 */
import { type ComponentType, createContext } from "react";
import type { JsonRecord } from "../../state/message-builder";
import type { BubbleRow } from "./bubble-rows";
import type { TurnUsage } from "./MessageView";
import { isAgentRow, isCheckRow } from "./turn-fold";

/** `latest`：最新的一轮（后面只跟着换人查也算）；`old`：后面已经有别的消息；`held`：停下过，agent 又在同一轮里动了起来。 */
export type TailState = "latest" | "old" | "held";

export interface TurnTail {
	state: TailState;
	turn: TurnUsage;
}

export interface TurnTailProps {
	/** 挂在这条助手消息下面 */
	entryId: string;
	/** 回合到这里为止的助手消息；内容不变时引用不变 */
	messages: readonly JsonRecord[];
	state: TailState;
}

/** 不提供时末尾什么也没有（分享页、协调对话、子 agent 会话）。 */
export const TurnTailContext =
	createContext<ComponentType<TurnTailProps> | null>(null);

/**
 * 展开收起之前调用：带 `data-fold-key={key}` 的那一行停在原处，内容往下长；贴底跟随也先停下。
 * `auto`：开合的不是这一行自己（卡里的一段铺开、收短），不记成点开、收起了一张。
 * 没有转录宿主时什么也不做。
 */
export const HoldRowContext = createContext<
	(key: string, auto?: boolean) => void
>(() => {});

/** 内容没变就给回同一个对象，历史行的 memo 不被打破。 */
const cache = new WeakMap<TurnUsage, TurnTail>();
function tail(turn: TurnUsage, state: TailState): TurnTail {
	const hit = cache.get(turn);
	if (hit?.state === state) return hit;
	const out = { state, turn };
	cache.set(turn, out);
	return out;
}

/** 自己停下的一段答复；出错、中止的可能马上重试，不算。 */
function stopped(m: JsonRecord): boolean {
	return m.stopReason === "stop" || m.stopReason === "length";
}

/**
 * 各轮的末尾挂在哪一行。`openStart` 是正在进行的回合的首行；`usageOf` 须对相同的消息返回同一个对象。
 */
export function turnTails(
	rows: readonly BubbleRow[],
	footers: ReadonlyMap<number, TurnUsage>,
	openStart: number | undefined,
	isBoundary: (row: BubbleRow) => boolean,
	usageOf: (messages: readonly JsonRecord[]) => TurnUsage,
): Map<number, TurnTail> {
	const out = new Map<number, TurnTail>();
	// 换人查另起一个回合，但查的就是它前面那一轮：在查、查过、退回去改的时候那一轮仍是最新的，改完说了新的结论才让位
	const lastBoundary = rows.findLastIndex(
		(r) => isBoundary(r) && !isCheckRow(r),
	);
	const done = [...footers].filter(
		([i]) => openStart === undefined || i < openStart,
	);
	const newest = Math.max(...done.map(([i]) => i));
	for (const [i, turn] of done)
		out.set(i, tail(turn, i === newest && i > lastBoundary ? "latest" : "old"));
	if (openStart === undefined) return out;
	const messages: JsonRecord[] = [];
	let at = -1;
	let upTo = 0;
	for (let i = openStart; i < rows.length; i++) {
		const row = rows[i];
		if (row?.kind !== "message" || row.live || row.message.role !== "assistant")
			continue;
		messages.push(row.message);
		if (!stopped(row.message)) continue;
		at = i;
		upTo = messages.length;
	}
	if (at < 0) return out;
	const before = out.get(newest);
	if (before) out.set(newest, tail(before.turn, "old"));
	// 刚说完、状态还没变成停下时后面什么都没有，按平常的样子放
	const moved = rows
		.slice(at + 1)
		.some((r) => isAgentRow(r) || r.kind === "custom_message");
	out.set(
		at,
		tail(usageOf(messages.slice(0, upTo)), moved ? "held" : "latest"),
	);
	return out;
}
