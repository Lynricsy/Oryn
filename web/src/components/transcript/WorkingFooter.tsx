/** 转录末尾的工作状态行：环境准备 / 启动 agent、agent 退出、工作中（跃动的三点 + 当前活动）。 */
import { type ReactNode, useContext } from "react";
import { useTranslation } from "react-i18next";
import { useSharedClock } from "../../lib/clock";
import { startFailed } from "../../lib/env-banner";
import { formatDuration } from "../../lib/format";
import { useShownOrb } from "../../lib/orb-status";
import { elapsedSince } from "../../lib/server-clock";
import { useThread } from "../../state/stores";
import type { ThreadViewState } from "../../state/thread-reducer";
import { useOrbOf } from "../thread/ThreadHeader";
import { Callout } from "../ui/data";
import { OrbBead } from "../ui/OrbBead";
import { Spinner } from "../ui/primitives";
import { AwaitingReplyContext } from "./context";
import { TypingDots } from "./MessageView";

/** 模型多久没有回应才说明在等什么：有些模型本来就要想很久，短的停顿不提。 */
const SILENT_AFTER = 30_000;

/**
 * 正在等模型开口时，从哪一刻等起；不是在等模型（有工具在跑、已经有输出、在重试或压缩、断着线）时为 null。
 * 起点取最后一条消息的时刻，重开页面也对得上。
 */
function modelWaitSince(s: ThreadViewState): number | null {
	if (!s.running || s.thread?.state !== "working" || s.agentStatus !== "ready")
		return null;
	if (s.retry || s.compaction) return null;
	const live = s.liveMessage;
	if (live && !live.ended) {
		const content = live.message.content;
		if (live.role !== "assistant" || (Array.isArray(content) && content.length))
			return null;
	}
	// 后台任务的进度也在 liveTools 里，只有真正在跑的调用才进次序表
	if (s.liveToolOrder.some((id) => !s.liveTools[id]?.ended)) return null;
	// 从活动分支的末端往回找：最新的条目可能是子 agent 的。刚压缩完就从压缩算起
	let id = s.leafEntryId;
	for (let i = s.entries.length - 1; id && i >= 0; i--) {
		const e = s.entries[i];
		if (e?.entryId !== id) continue;
		if (e.type === "compaction") return e.ts ?? null;
		if (e.type !== "message") {
			id = e.parentId;
			continue;
		}
		const m = e.payload.message as { role?: unknown } | undefined;
		// 停在助手消息上：它要的工具还没开始跑，或在等后台任务
		return m?.role === "assistant" ? null : (e.ts ?? null);
	}
	return null;
}

function ModelSilence({ threadId }: { threadId: string }): ReactNode {
	const { t } = useTranslation();
	const since = useThread(threadId, modelWaitSince);
	const now = useSharedClock(5000, since !== null);
	if (since === null) return null;
	const elapsed = elapsedSince(since, now);
	if (elapsed < SILENT_AFTER) return null;
	return (
		<p role="status" className="pb-3 text-muted text-xs">
			{t("thread.modelSilent", { elapsed: formatDuration(elapsed) })}
		</p>
	);
}

export function WorkingFooter({ threadId }: { threadId: string }): ReactNode {
	const { t } = useTranslation();
	const running = useThread(threadId, (s) => s.running);
	const live = useThread(
		threadId,
		(s) => s.liveMessage && !s.liveMessage.ended,
	);
	const state = useThread(threadId, (s) => s.thread?.state);
	const failed = useThread(threadId, (s) => startFailed(s.thread));
	const activity = useThread(threadId, (s) => s.thread?.activity);
	const agentStatus = useThread(threadId, (s) => s.agentStatus);
	const startSlow = useThread(threadId, (s) => s.startSlow);
	const waiting = useThread(threadId, (s) => s.waiting.length > 0);
	const orb = useShownOrb(useOrbOf(threadId));
	// 转录已在末尾画了回合头 + 三点占位（回合开始、agent 尚无输出）：不再重复画「工作中」
	const awaiting = useContext(AwaitingReplyContext);
	if (state === "provisioning") {
		return (
			<div className="flex items-center gap-2 py-3 text-muted text-sm">
				{orb ? <OrbBead state={orb.state} size={16} /> : <Spinner />}
				{/* orb 已就绪但线程仍在准备：剩下的是拉起 agent */}
				{startSlow
					? t("thread.startSlow")
					: orb?.state === "ready"
						? t("thread.startingAgent")
						: t("thread.provisioning", {
								state: orb ? t(`orbState.${orb.state}`) : "…",
							})}
			</div>
		);
	}
	// orb 停机时 agent 也已退出：状态与唤醒入口在信息面板的 orb 卡里，这里不再提示
	if (!running && (orb?.state === "stopped" || orb?.state === "stopping")) {
		return <div className="h-4" />;
	}
	// 没能启动、不会再自动重启：原因与「重试」在输入框上方的提示条里
	if (agentStatus === "exited" && (failed || orb?.missing))
		return <div className="h-4" />;
	// 有消息等着它起来；主人停止（取回消息）之后不再重试，也就不提
	if (startSlow && waiting && !failed) {
		return (
			<div
				role="status"
				className="flex items-center gap-2 py-3 text-muted text-sm"
			>
				<Spinner />
				{t("thread.startSlow")}
			</div>
		);
	}
	if (agentStatus === "exited") {
		const stopped = state === "error" || (state === "idle" && !waiting);
		return (
			<div className="py-3">
				<Callout tone="warn">
					{t(stopped ? "thread.agentStopped" : "thread.agentExited")}
				</Callout>
			</div>
		);
	}
	// 与回合开始时的占位同一种跃动三点（自带 role=status 与「工作中」的无障碍名）
	const dots = running && !live && !awaiting;
	return (
		<>
			{dots ? (
				<div className="flex min-w-0 items-center gap-2.5 py-3">
					<TypingDots />
					{state === "working" && activity && (
						<span className="min-w-0 truncate text-faint text-xs">
							{activity}
						</span>
					)}
				</div>
			) : (
				<div className="h-4" />
			)}
			<ModelSilence threadId={threadId} />
		</>
	);
}
