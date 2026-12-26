/**
 * 最近的运行，一次一根柱子，新的在右，不足的位置留短桩。成功的高低是用时，失败的整根红。
 * 指着看，触屏点一下看那一次的时间和用时；鼠标点它与点卡片一样。
 */
import { type ReactNode, useRef, useState } from "react";
import { useTranslation } from "react-i18next";
import type { ScheduleRun } from "../../api/schedule-queries";
import { formatDateTime } from "../../lib/format";
import { formatRunTime, runMs, runReason } from "../../lib/schedule-state";
import { ChartTooltip } from "../charts/ChartTooltip";

export const RUN_SLOTS = 24;

export function RunBars({
	runs,
	off,
	now,
	onOpen,
}: {
	/** 新的在前（接口的顺序） */
	runs: readonly ScheduleRun[];
	/** 停着：成功的柱子也变灰 */
	off: boolean;
	now: number;
	onOpen: () => void;
}): ReactNode {
	const { t } = useTranslation();
	const ref = useRef<HTMLDivElement>(null);
	const [at, setAt] = useState<{ id: string; x: number; w: number } | null>(
		null,
	);
	const list = runs.slice(0, RUN_SLOTS).reverse();
	const blank = RUN_SLOTS - list.length;
	const longest = Math.max(
		60_000,
		...list.filter((r) => r.status === "completed").map((r) => runMs(r, now)),
	);
	// 只跑过几次时不顶满，免得看着像一堵墙
	const top = list.length < 5 ? 62 : 100;
	const height = (r: ScheduleRun) =>
		r.status === "completed"
			? Math.max(8, Math.round((runMs(r, now) / longest) * top))
			: r.status === "failed"
				? top
				: r.status === "skipped"
					? 8
					: 46;
	/** 指针落在哪一次上：按整格算，不用对准柱子 */
	const point = (clientX: number) => {
		const box = ref.current?.getBoundingClientRect();
		if (!box?.width) return null;
		const slot = Math.floor(((clientX - box.left) / box.width) * RUN_SLOTS);
		const i = Math.min(RUN_SLOTS - 1, Math.max(0, slot)) - blank;
		const id = list[i]?.id;
		return id === undefined
			? null
			: { id, x: clientX - box.left, w: box.width };
	};
	const touch = useRef(false);
	// 记的是哪一次：新的一次进来，柱子整体左移，提示不跟着换人
	const run = at ? list.find((r) => r.id === at.id) : undefined;
	const reason = runReason(run, t);
	return (
		// biome-ignore lint/a11y/useKeyWithClickEvents: 鼠标的近路，键盘走卡片标题上的按钮
		<div
			ref={ref}
			role="img"
			aria-label={t("automation.bars", {
				count: list.length,
				failed: list.filter((r) => r.status === "failed").length,
			})}
			data-off={off ? "" : undefined}
			className="relative z-10 mt-3 flex h-[46px] cursor-pointer items-end justify-between sm:h-[54px]"
			onPointerDown={(e) => {
				touch.current = e.pointerType !== "mouse";
			}}
			onPointerMove={(e) => {
				if (e.pointerType === "mouse") setAt(point(e.clientX));
			}}
			onPointerLeave={(e) => {
				if (e.pointerType === "mouse") setAt(null);
			}}
			onClick={(e) => {
				if (!touch.current) return onOpen();
				const next = point(e.clientX);
				setAt((prev) => (prev && next?.id === prev.id ? null : next));
			}}
		>
			{Array.from({ length: blank }, (_, i) => (
				// biome-ignore lint/suspicious/noArrayIndexKey: 占位的短桩没有身份
				<span key={i} aria-hidden className="run-bar w-[8px] shrink-0" />
			))}
			{list.map((r) => (
				<span
					key={r.id}
					aria-hidden
					data-status={r.status}
					data-at={at?.id === r.id ? "" : undefined}
					className="run-bar w-[8px] shrink-0"
					style={{ "--v": `${height(r)}%` } as React.CSSProperties}
				/>
			))}
			{at && run && (
				<ChartTooltip
					above
					title={formatDateTime(run.scheduledFor)}
					rows={[
						{
							key: "status",
							label: t(`schedule.runStatus.${run.status}`),
							value:
								run.status === "skipped"
									? ""
									: formatRunTime(runMs(run, now), t),
						},
						...(reason ? [{ key: "why", label: reason, value: "" }] : []),
					]}
					x={at.x}
					width={at.w}
				/>
			)}
		</div>
	);
}
