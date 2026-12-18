/**
 * 主线的实况卡：Bot 派出的线程（每个一行实时状态，点进线程）与它直接建成的定时（名字 + 下次运行，点开定时）。
 * 卡留在事件发生的位置；全部线程不再活跃、全部定时停用 / 到期 / 删除后就地收起。同一个定时只在最新提到它的那张卡里出现。
 */
import { useQueries } from "@tanstack/react-query";
import { createContext, type ReactNode, useContext, useState } from "react";
import { useTranslation } from "react-i18next";
import { Link } from "react-router";
import { useShallow } from "zustand/react/shallow";
import { scheduleQuery } from "../../api/schedule-queries";
import { formatUpcoming } from "../../lib/attention";
import { isLiveWorker } from "../../lib/bot-workers";
import { motionAllowed } from "../../lib/motion";
import { parseTitleCard } from "../../lib/title";
import { useIndex } from "../../state/stores";
import { ScheduleDialog } from "../schedule/ScheduleDialog";
import { AgentStatusRing } from "../ui/AgentStatusAvatar";
import { Icon } from "../ui/icons";
import { ThreadStateIcon } from "../ui/primitives";
import type { BubbleLive } from "./bubble-rows";

/** 定时 id → 最后一条提到它的实况卡行的 `key`。 */
export const LiveLatestContext = createContext<ReadonlyMap<string, string>>(
	new Map(),
);

const ROW =
	"flex h-8 w-full min-w-0 items-center gap-2 rounded-md px-1.5 text-left text-[13px] text-fg transition-colors duration-150 hover:bg-hover";

export function LiveCard({ row }: { row: BubbleLive }): ReactNode {
	const { t, i18n } = useTranslation();
	const threads = useIndex(
		useShallow((s) => row.threads.map((id) => s.threads[id])),
	).filter((th) => th !== undefined && !th.archivedAt);
	const anyLive = threads.some((th) => th && isLiveWorker(th));
	const latest = useContext(LiveLatestContext);
	const mine = row.schedules.filter((s) => latest.get(s.id) === row.key);
	const results = useQueries({
		queries: mine.map((s) => ({ ...scheduleQuery(s.id), retry: false })),
	});
	const schedules = mine.flatMap((s, i) => {
		const data = results[i]?.data;
		return data?.enabled && data.nextRunAt !== undefined
			? [{ ...s, data, nextRunAt: data.nextRunAt }]
			: [];
	});
	const visible =
		row.spawning > 0 || anyLive || row.scheduling > 0 || schedules.length > 0;
	const [phase, setPhase] = useState<"in" | "out" | "gone">(
		visible ? "in" : "gone",
	);
	const [open, setOpen] = useState<string | null>(null);
	// 渲染期间按可见性推进显隐：可见 → in；由可见变不可见 → 有动效时先 out、动画结束后 gone
	if (visible && phase !== "in") setPhase("in");
	else if (!visible && phase === "in")
		setPhase(motionAllowed() ? "out" : "gone");
	const dialog = open ? schedules.find((s) => s.id === open)?.data : undefined;
	if (phase === "gone") return null;
	const liveCount = threads.filter((th) => th && isLiveWorker(th)).length;
	return (
		<div
			data-testid="live-card"
			className={phase === "out" ? "live-leave" : undefined}
			onAnimationEnd={(e) => {
				if (e.target === e.currentTarget && phase === "out") setPhase("gone");
			}}
		>
			<div className="min-h-0 overflow-hidden pt-1.5">
				<section
					aria-label={t("mainline.live.label")}
					className="w-full max-w-[26rem] rounded-[14px] border border-border bg-panel px-3 py-2.5 shadow-xs"
				>
					{(anyLive || row.spawning > 0) && (
						<div>
							<div className="flex items-center gap-2 px-1.5 pb-1 text-muted text-xs">
								<AgentStatusRing state="running" size={12} />
								{t("mainline.live.threads", { count: liveCount })}
							</div>
							{threads.map(
								(th) =>
									th && (
										<Link
											key={th.id}
											to={`/t/${th.id}`}
											data-live-thread={th.id}
											className={ROW}
										>
											<ThreadStateIcon
												state={th.state}
												size={12}
												error={th.error}
											/>
											<span className="min-w-0 flex-1 truncate">
												{parseTitleCard(th.title).text || t("thread.untitled")}
											</span>
											<span className="shrink-0 text-faint text-xs">
												{t(`threadState.${th.state}`)}
											</span>
											<Icon
												name="chevronRight"
												size={12}
												aria-hidden
												className="shrink-0 text-ghost"
											/>
										</Link>
									),
							)}
							{row.spawning > 0 && (
								<div className="px-1.5 py-1 text-faint text-xs">
									{t("mainline.activity.spawning")}
								</div>
							)}
						</div>
					)}
					{(schedules.length > 0 || row.scheduling > 0) && (
						<div
							className={
								anyLive || row.spawning > 0
									? "mt-1.5 border-border border-t pt-1.5"
									: undefined
							}
						>
							<div className="px-1.5 pb-1 text-muted text-xs">
								{t("mainline.live.schedules")}
							</div>
							{schedules.map((s) => (
								<button
									key={s.id}
									type="button"
									data-live-schedule={s.id}
									className={ROW}
									onClick={() => setOpen(s.id)}
								>
									<Icon
										name="clock"
										size={12}
										aria-hidden
										className="shrink-0 text-faint"
									/>
									<span className="min-w-0 flex-1 truncate">
										{s.data.name || s.name || t("mainline.live.unnamed")}
									</span>
									<span className="shrink-0 text-faint text-xs tabular-nums">
										{formatUpcoming(s.nextRunAt, Date.now(), i18n.language)}
									</span>
								</button>
							))}
							{row.scheduling > 0 && (
								<div className="px-1.5 py-1 text-faint text-xs">
									{t("mainline.activity.scheduling")}
								</div>
							)}
						</div>
					)}
				</section>
			</div>
			{open && dialog && (
				<ScheduleDialog
					scheduleId={open}
					target={
						dialog.threadId
							? { mode: "thread", threadId: dialog.threadId }
							: { mode: "new_thread" }
					}
					onClose={() => setOpen(null)}
				/>
			)}
		</div>
	);
}
