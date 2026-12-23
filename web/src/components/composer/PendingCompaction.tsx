/**
 * 发送前压缩的标记：上下文较大、提示缓存已冷（或刚换了模型）时，omp 会在下一条消息发给模型之前先压缩一次。
 * 标记紧跟上下文圆环，写明用哪种方法、压到多少；详情卡里说明原因，并可取消这一次。
 *
 * 状态取自 `get_state` 的 `pendingColdCompaction`（Core 的实时判定，与 omp 终端 / Tern 的标记同源）。
 * Core 不推送它的变化，`usePendingCompactionSync` 负责在可能变化时重取。
 */
import { memo, type ReactNode, useEffect, useState } from "react";
import { useTranslation } from "react-i18next";
import { formatTokens } from "../../lib/format";
import type { PendingColdCompaction, PromptCacheStatus } from "../../omp/types";
import { refreshThreadState } from "../../state/actions";
import { agentQueryable, useThread } from "../../state/stores";
import { runTrayCommand } from "../thread/ModeBar";
import { Badge } from "../ui/data";
import { Icon } from "../ui/icons";
import { Button } from "../ui/primitives";
import { HoverReadout } from "./HoverReadout";

/** 合并缓存变冷、开始写草稿等同时到来的变化 */
const SYNC_DELAY_MS = 250;
/** Core 第一次被问到时才去查 Spotlight 权限，结果不推送：等它查完再问一次 */
const SPOTLIGHT_RECHECK_MS = 5_000;

/**
 * 下一条消息之前会执行的压缩。正在压缩时不算；回合进行中只认换模型：这一轮的请求发出前缓存仍是冷的，
 * Core 会照旧报缓存类原因，但排队的消息送出时缓存已热，不会再为它压缩。
 */
export function usePendingCompaction(
	threadId: string,
): PendingColdCompaction | null {
	return useThread(threadId, (s) => {
		const pending = s.state?.pendingColdCompaction;
		if (!pending || s.compaction) return null;
		return s.running && pending.reason !== "model-switch" ? null : pending;
	});
}

/** 取消下一条消息之前的那次压缩；失败时由托盘的模式状态行显示。 */
export function cancelPendingCompaction(threadId: string): Promise<boolean> {
	return runTrayCommand(threadId, { type: "cancel_pending_cold_compaction" });
}

/**
 * 让 `state.pendingColdCompaction` 跟上 Core：缓存变冷、orb 恢复、开始写草稿时重取一次
 * （没有缓存存活时长的模型按空闲时长判定，只有后两个时机）。换模型与回合结束已由帧触发重取。
 */
export function usePendingCompactionSync(
	threadId: string,
	cache: PromptCacheStatus | undefined,
	drafting: boolean,
): void {
	const queryable = useThread(threadId, agentQueryable);
	const orbResumeRev = useThread(threadId, (s) => s.orbResumeRev);
	const coldSince = cache?.state === "cold" ? cache.touchedAt : null;
	useEffect(() => {
		if (queryable && (coldSince !== null || orbResumeRev > 0))
			return refreshLater(threadId, SYNC_DELAY_MS);
	}, [threadId, queryable, orbResumeRev, coldSince]);
	// 单独一个 effect：发出消息、草稿清空时不重取
	useEffect(() => {
		if (queryable && drafting) return refreshLater(threadId, SYNC_DELAY_MS);
	}, [threadId, queryable, drafting]);

	const method = usePendingCompaction(threadId)?.method;
	useEffect(() => {
		if (queryable && method !== undefined && method !== "spotlight")
			return refreshLater(threadId, SPOTLIGHT_RECHECK_MS);
	}, [threadId, queryable, method]);
}

/** 过一会儿重取会话状态，返回撤销函数；agent 不可用时忽略，下次变化会再取。 */
function refreshLater(threadId: string, delayMs: number): () => void {
	const timer = setTimeout(
		() => void refreshThreadState(threadId).catch(() => undefined),
		delayMs,
	);
	return () => clearTimeout(timer);
}

export const PendingCompactionReadout = memo(function PendingCompactionReadout({
	threadId,
}: {
	threadId: string;
}): ReactNode {
	const { t } = useTranslation();
	const pending = usePendingCompaction(threadId);
	const [cancelling, setCancelling] = useState(false);
	if (!pending) return null;

	const method = t(`pendingCompaction.method.${pending.method}`);
	const target =
		pending.targetTokens === undefined
			? null
			: `<${formatTokens(pending.targetTokens)}`;
	const fallbacks = pending.methods.filter((m) => m !== pending.method);
	const rows: [string, string][] = [
		[
			t("pendingCompaction.rows.context"),
			target
				? `${formatTokens(pending.contextTokens)} → ${target}`
				: formatTokens(pending.contextTokens),
		],
		[
			t("pendingCompaction.rows.threshold"),
			formatTokens(pending.thresholdTokens),
		],
	];
	if (fallbacks.length > 0)
		rows.push([
			t("pendingCompaction.rows.fallback"),
			fallbacks.map((m) => t(`pendingCompaction.method.${m}`)).join(" → "),
		]);
	const cancel = async () => {
		setCancelling(true);
		await cancelPendingCompaction(threadId);
		setCancelling(false);
	};

	return (
		<HoverReadout
			testId="pending-compaction"
			label={
				target
					? t("pendingCompaction.labelTarget", { method, target })
					: t("pendingCompaction.label", { method })
			}
			className="text-accent-ink"
			card={
				<div className="text-muted text-xs">
					<div className="mb-2 flex items-center gap-2">
						<Icon name="compress" size={14} aria-hidden className="shrink-0" />
						<span className="font-medium text-fg">
							{t("pendingCompaction.title")}
						</span>
						<span className="ml-auto">
							<Badge tone="accent">{method}</Badge>
						</span>
					</div>
					<p className="mb-2.5 leading-5">
						{t(`pendingCompaction.reason.${pending.reason}`)}
					</p>
					<dl className="grid grid-cols-[auto_1fr] gap-x-3 gap-y-1">
						{rows.map(([k, v]) => (
							<div key={k} className="contents">
								<dt className="text-faint">{k}</dt>
								<dd className="text-right text-fg tabular-nums">{v}</dd>
							</div>
						))}
					</dl>
					<div className="mt-3 flex items-center gap-2">
						<span className="min-w-0 flex-1 text-2xs text-faint leading-4">
							{t("pendingCompaction.hint")}
						</span>
						<Button
							size="sm"
							disabled={cancelling}
							// 不抢焦点：按钮失焦会先把详情卡关掉
							onMouseDown={(e) => e.preventDefault()}
							onClick={() => void cancel()}
						>
							{t("pendingCompaction.cancel")}
						</Button>
					</div>
				</div>
			}
		>
			<Icon name="compress" size={12} aria-hidden />
			<span>{method}</span>
			{target && <span className="text-faint max-sm:hidden">{target}</span>}
		</HoverReadout>
	);
});
