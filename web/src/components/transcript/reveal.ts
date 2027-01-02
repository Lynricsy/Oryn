/**
 * 在转录里定位某条条目（分享前的密钥扫描命中 →「定位」、命令面板的对话内容命中）。线程页的 Transcript 按线程登记定位函数；
 * 调用方同步拿到是否找到：条目不在活动分支上、早于已加载的窗口，或该线程没有挂载转录时为 false。
 * 工具输出（`toolResult` 条目）不是独立的转录行，定位到承载对应工具卡的助手消息，并标出那张卡。
 * 主线气泡模式下定位到由该条目出的第一条消息；聊天里没有它时由线程页切到「查看过程」再定位。
 */
import type { Entry } from "../../api/client";
import type { JsonRecord } from "../../state/message-builder";
import { peekThreadStore } from "../../state/stores";
import { toolResultIdOf } from "../../state/thread-reducer";
import type { TranscriptItem } from "../../state/transcript";
import { isRecord } from "../../tool-render/util";

export interface RevealTarget {
	entryId: string;
	seq: number;
}

export interface RevealHit {
	/** 转录行下标 */
	index: number;
	/** 命中在工具输出里：对应工具卡的 toolCallId */
	toolCallId?: string;
}

function hasToolCall(message: JsonRecord, id: string): boolean {
	return (
		Array.isArray(message.content) &&
		message.content.some(
			(b) => isRecord(b) && b.type === "toolCall" && b.id === id,
		)
	);
}

/** 目标条目在当前转录行里的位置；找不到为 null。 */
export function findRevealHit(
	items: readonly TranscriptItem[],
	entries: readonly Entry[],
	target: RevealTarget,
): RevealHit | null {
	const entry =
		entries.find((e) => e.entryId === target.entryId) ??
		entries.find((e) => e.seq === target.seq);
	if (!entry) return null;
	const toolCallId = toolResultIdOf(entry);
	if (toolCallId) {
		const index = items.findIndex((it) =>
			it.kind === "tool"
				? it.toolCallId === toolCallId
				: it.kind === "message" && hasToolCall(it.message, toolCallId),
		);
		return index < 0 ? null : { index, toolCallId };
	}
	const index = items.findIndex((it) => it.seq === entry.seq);
	return index < 0 ? null : { index };
}

type Revealer = (target: RevealTarget) => boolean;

const revealers = new Map<string, Revealer>();

/** Transcript 挂载时登记；返回注销函数（只注销自己，不误删后来者）。 */
export function registerRevealer(threadId: string, fn: Revealer): () => void {
	revealers.set(threadId, fn);
	return () => {
		if (revealers.get(threadId) === fn) revealers.delete(threadId);
	};
}

/** 滚动到目标条目并短暂标出；返回是否找到。 */
export function revealEntry(threadId: string, target: RevealTarget): boolean {
	return revealers.get(threadId)?.(target) ?? false;
}

const enders = new Map<string, () => void>();

/** Transcript 挂载时登记「回到最新」；返回注销函数。 */
export function registerEnder(threadId: string, fn: () => void): () => void {
	enders.set(threadId, fn);
	return () => {
		if (enders.get(threadId) === fn) enders.delete(threadId);
	};
}

/** 滑到最新一条（页头的等额度小标点了看卡）。 */
export function revealEnd(threadId: string): void {
	enders.get(threadId)?.();
}

/** revealWhenReady 的重试间隔与默认时限 */
const RETRY_MS = 120;
const RETRY_LIMIT_MS = 10_000;

/** 正在等待的定位（同一时间只等一个：新的请求取代旧的，旧的以 false 结束） */
let cancelPending: (() => void) | undefined;

/** 新的显式导航已取代之前的搜索定位；旧页稍后到达也不能再把视口拉回去。 */
export function cancelPendingReveal(): void {
	cancelPending?.();
}

/**
 * 跳到线程后再定位（命令面板的对话内容命中、分享前密钥扫描命中的「定位」）：转录挂载、条目经 WS 到齐之前，
 * 翻页后立刻排队重试；未挂载、找不到或翻页失败时每 120ms 重试一次，直到找到或超过时限。
 * 目标早于尾部窗口时，定位函数每次重试驱动向前翻页，每并入一页（窗口起点前移）时限重新计起，
 * 长线程逐页补齐不会半途超时。结果：是否定位到（被新请求取代、被 `signal` 取消为 false）。
 */
export function revealWhenReady(
	threadId: string,
	target: RevealTarget,
	limitMs = RETRY_LIMIT_MS,
	signal?: AbortSignal,
): Promise<boolean> {
	cancelPendingReveal();
	let deadline = Date.now() + limitMs;
	let store = peekThreadStore(threadId);
	let windowStart = store?.getState().windowStart;
	return new Promise((resolve) => {
		let timer: ReturnType<typeof setTimeout> | undefined;
		let unsubscribe: (() => void) | undefined;
		const finish = (found: boolean) => {
			clearTimeout(timer);
			unsubscribe?.();
			signal?.removeEventListener("abort", cancel);
			if (cancelPending === cancel) cancelPending = undefined;
			resolve(found);
		};
		const cancel = () => finish(false);
		const attempt = () => {
			const current = peekThreadStore(threadId);
			if (!unsubscribe || current !== store) {
				unsubscribe?.();
				store = current;
				unsubscribe = store?.subscribe((next, prev) => {
					if (next.windowStart >= prev.windowStart) return;
					// 等本次提交和请求的 finally 释放翻页锁，不在 store 通知里递归拉页。
					clearTimeout(timer);
					timer = setTimeout(attempt, 0);
				});
			}
			const now = current?.getState().windowStart;
			if (now !== windowStart) {
				windowStart = now;
				deadline = Date.now() + limitMs;
			}
			// 先安排兜底，再触发定位：同步并入的页面也能替换此定时器。
			timer = setTimeout(attempt, RETRY_MS);
			if (revealEntry(threadId, target)) finish(true);
			else if (Date.now() >= deadline) finish(false);
		};
		cancelPending = cancel;
		signal?.addEventListener("abort", cancel);
		timer = setTimeout(attempt, 0);
	});
}
