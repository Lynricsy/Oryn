/**
 * 思考时长（T15「思考了 N 秒」）：入库的思考块带 `duration` 时直接用它；流式期间与旧 Core 没有，前端按帧上的时刻推算（见
 * `LiveMessage.thinkingClock`），收到 `thinking_end` 时由消息构建器记下，按「模型 + 消息时间戳 + 块下标」存进本机
 * localStorage，消息入库、刷新页面后仍能显示。键只用在途与入库两边都有的消息字段，不依赖条目 id（结束时还没有）。
 * 最多保留 `MAX_ENTRIES` 条，超出时淘汰最早记下的。没有记录（历史消息、中途加入的流式）时调用方退回原标签。
 */
import type { JsonRecord } from "./message-builder";

const STORAGE_KEY = "oryn.thinkingDur";
const MAX_ENTRIES = 2000;

/** 记下的顺序即淘汰顺序（Map 按插入顺序迭代）。 */
let cache: Map<string, number> | null = null;

function load(): Map<string, number> {
	if (cache) return cache;
	cache = new Map();
	try {
		const raw = localStorage.getItem(STORAGE_KEY);
		const list: unknown = raw ? JSON.parse(raw) : [];
		if (Array.isArray(list))
			for (const pair of list)
				if (
					Array.isArray(pair) &&
					typeof pair[0] === "string" &&
					typeof pair[1] === "number" &&
					Number.isFinite(pair[1]) &&
					pair[1] >= 0
				)
					cache.set(pair[0], pair[1]);
	} catch {
		// 存储不可用或内容损坏：当作没有记录
	}
	return cache;
}

/** 一个思考块的记录键；消息没有时间戳时无法稳定定位，返回 undefined。 */
export function thinkingDurationKey(
	message: JsonRecord,
	contentIndex: number,
): string | undefined {
	const at = message.timestamp;
	if (typeof at !== "number") return undefined;
	const model = typeof message.model === "string" ? message.model : "";
	return `${model}|${at}|${contentIndex}`;
}

export function readThinkingDuration(key: string): number | undefined {
	return load().get(key);
}

/** 记下一个块的思考时长（毫秒）；已记过的不覆盖。 */
export function recordThinkingDuration(key: string, ms: number): void {
	if (!Number.isFinite(ms) || ms < 0) return;
	const map = load();
	if (map.has(key)) return;
	map.set(key, Math.round(ms));
	for (const k of map.keys()) {
		if (map.size <= MAX_ENTRIES) break;
		map.delete(k);
	}
	try {
		localStorage.setItem(STORAGE_KEY, JSON.stringify([...map]));
	} catch {
		// 配额满或存储不可用：本次会话内仍可显示
	}
}

/** 测试用：丢掉内存缓存，下次从 localStorage 重新读。 */
export function resetThinkingDurationCache(): void {
	cache = null;
}
