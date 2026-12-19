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
import { Icon } from "../ui/icons";
import { ThreadStateIcon } from "../ui/primitives";
import type { BubbleLive } from "./bubble-rows";

/** 定时 id → 最后一条提到它的实况卡行的 `key`。 */
export const LiveLatestContext = createContext<ReadonlyMap<string, string>>(
	new Map(),
);

/** 行的外观见 index.css 的 `.live-row`（托盘里的行，悬停浮起成瓷片）。 */
const ROW = "live-row";
/** 分组标题：图标章（线程 / 定时）+ 一行小字，同视图卡片的页眉。 */
const HEAD =
	"flex items-center gap-2 px-1.5 pt-0.5 pb-1 font-medium text-muted text-xs";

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
			{/* 上边距（同 bubble-rows.ts 的 GAP_BLOCK）留在收起包装里，随卡一起收起 */}
			<div className="min-h-0 overflow-hidden pt-2.5">
				<section
					aria-label={t("mainline.live.label")}
					className="live-tray w-full max-w-[26rem]"
				>
					{(anyLive || row.spawning > 0) && (
						<div>
							<div className={HEAD}>
								<span className="live-head-ic">
									<Icon name="chats" size={13} aria-hidden />
								</span>
								{t("mainline.live.threads", { count: liveCount })}
							</div>
							{threads.map(
								(th) =>
									th && (
										<Link
											key={th.id}
											to={`/t/${th.id}`}
											data-live-thread={th.id}
											data-state={th.state}
											className={ROW}
										>
											<span className="live-st">
												{th.state === "idle" ? (
													// 结束的线程：实心淡墨章上的反白粗对钩（状态文字在右侧胶囊里）
													<Icon
														name="check"
														size={11}
														weight="bold"
														aria-hidden
													/>
												) : (
													<ThreadStateIcon
														state={th.state}
														size={12}
														error={th.error}
													/>
												)}
											</span>
											<span className="min-w-0 flex-1 truncate">
												{parseTitleCard(th.title).text || t("thread.untitled")}
											</span>
											<span
												className="live-pill"
												data-tone={
													th.state === "awaiting_input" ? "accent" : undefined
												}
											>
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
								<div className="px-2 py-1 text-faint text-xs">
									{t("mainline.activity.spawning")}
								</div>
							)}
						</div>
					)}
					{(schedules.length > 0 || row.scheduling > 0) && (
						<div className={anyLive || row.spawning > 0 ? "mt-1.5" : undefined}>
							<div className={HEAD}>
								<span className="live-head-ic">
									<Icon name="clock" size={13} aria-hidden />
								</span>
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
									<span className="live-st">
										<Icon name="clock" size={12} aria-hidden />
									</span>
									<span className="min-w-0 flex-1 truncate">
										{s.data.name || s.name || t("mainline.live.unnamed")}
									</span>
									<span className="live-pill">
										{formatUpcoming(s.nextRunAt, Date.now(), i18n.language)}
									</span>
								</button>
							))}
							{row.scheduling > 0 && (
								<div className="px-2 py-1 text-faint text-xs">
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
