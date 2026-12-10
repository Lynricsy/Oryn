/**
 * 当前这一批工具调用：线程工作中时，最后一条带工具调用的助手消息里的全部调用（并行调用同属一批）。
 * 这一批的工具卡默认展开；模型开始下一批调用，或回合结束（线程不再 working、等待用户输入）时自动收起。
 * 自动收起过的卡片不再自动展开（见 `trackActiveToolCalls`）。
 */
import { createContext, useContext } from "react";
import { isRecord } from "../../tool-render/util";
import type { MainlineRow } from "./mainline";

export const NO_ACTIVE_TOOL_CALLS: ReadonlySet<string> = new Set();

/**
 * 从转录末尾往前找本回合最近一批工具调用的 id；碰到用户消息（回合边界）就停，
 * 上一回合的调用不会在新回合开始、模型还没调用工具时重新展开。运行中插入的 steer
 * （`steering` / `liveSteered`）属于同一回合，不算边界。没有时为空集。
 */
export function activeToolCallIds(
	rows: readonly MainlineRow[],
): ReadonlySet<string> {
	for (let i = rows.length - 1; i >= 0; i--) {
		const row = rows[i];
		if (!row) continue;
		// 还没并入助手消息的在途工具行：连同紧挨着的同类行算一批
		if (row.kind === "tool") {
			const ids = new Set<string>();
			for (let j = i; j >= 0; j--) {
				const r = rows[j];
				if (r?.kind !== "tool") break;
				ids.add(r.toolCallId);
			}
			return ids;
		}
		if (
			row.kind === "message" &&
			row.message.role === "user" &&
			row.message.steering !== true &&
			row.message.liveSteered !== true
		)
			return NO_ACTIVE_TOOL_CALLS;
		if (row.kind !== "message" || row.message.role !== "assistant") continue;
		const content = row.message.content;
		if (!Array.isArray(content)) continue;
		const ids = new Set<string>();
		for (const b of content) {
			if (isRecord(b) && b.type === "toolCall" && typeof b.id === "string")
				ids.add(b.id);
		}
		if (ids.size > 0) return ids;
	}
	return NO_ACTIVE_TOOL_CALLS;
}

function setsEqual(a: ReadonlySet<string>, b: ReadonlySet<string>): boolean {
	if (a === b) return true;
	if (a.size !== b.size) return false;
	for (const id of a) if (!b.has(id)) return false;
	return true;
}

/** `candidate` 去掉已自动收起过的调用；没有收起过的时返回原引用。 */
function withoutRetired(
	candidate: ReadonlySet<string>,
	retired: ReadonlySet<string>,
): ReadonlySet<string> {
	for (const id of candidate) {
		if (!retired.has(id)) continue;
		const kept = new Set<string>();
		for (const c of candidate) if (!retired.has(c)) kept.add(c);
		return kept.size > 0 ? kept : NO_ACTIVE_TOOL_CALLS;
	}
	return candidate;
}

/**
 * 由上一次的当前一批 `prev` 与这次倒查出的 `candidate` 得出真正展开的一批。
 * 上一批里不在这次的调用视为已自动收起，记入 `retired`，之后不再自动展开：
 * 顾问建议、后台任务通知等不经用户消息让线程重新 working 时，倒查会再次命中上一批，
 * 已收起的卡片若跟着重新展开，页面会跳动。手动开合由卡片自己的状态管，不受影响。
 * 集合内容不变时返回 `prev` 原引用，避免穿透所有工具卡。
 * `candidate` 必须来自真实的转录；预览行（Rewind 搜索过滤、分支预览）用 `peekActiveToolCalls`。
 */
export function trackActiveToolCalls(
	prev: ReadonlySet<string>,
	candidate: ReadonlySet<string>,
	retired: Set<string>,
): ReadonlySet<string> {
	for (const id of prev) if (!candidate.has(id)) retired.add(id);
	const next = withoutRetired(candidate, retired);
	return setsEqual(prev, next) ? prev : next;
}

/**
 * 只读版 `trackActiveToolCalls`：不把消失的调用记为已收起。用于预览行（Rewind 搜索过滤掉当前一批、
 * 预览兄弟分支）：倒查结果不代表真实的当前一批，据此记账会把仍在运行的调用永久收起。
 * 集合内容与 `shown` 相同时返回 `shown` 原引用。
 */
export function peekActiveToolCalls(
	shown: ReadonlySet<string>,
	candidate: ReadonlySet<string>,
	retired: ReadonlySet<string>,
): ReadonlySet<string> {
	const next = withoutRetired(candidate, retired);
	return setsEqual(shown, next) ? shown : next;
}

export const ActiveToolCallsContext =
	createContext<ReadonlySet<string>>(NO_ACTIVE_TOOL_CALLS);

/** 这次工具调用是否属于当前一批（卡片据此默认展开）。 */
export function useToolCallActive(toolCallId: string): boolean {
	return useContext(ActiveToolCallsContext).has(toolCallId);
}

/** 批量展开/收起工具卡与思考块（Rewind 模式 Ctrl+O）：epoch 递增时重置各卡片的手动展开态。 */
export interface ToolsExpandState {
	expanded: boolean;
	epoch: number;
}

export const DEFAULT_TOOLS_EXPAND: ToolsExpandState = {
	expanded: false,
	epoch: 0,
};

export const ToolsExpandContext =
	createContext<ToolsExpandState>(DEFAULT_TOOLS_EXPAND);

export function useToolsExpand(): ToolsExpandState {
	return useContext(ToolsExpandContext);
}
