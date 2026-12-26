/**
 * 自动化页的一张卡：来源、名字加状态、下次几点（大字）、最近的运行。所有状态同样高：失败时大字那一行换成原因和按钮，
 * 时间退到第一行。整张卡点开是编辑，按钮、开关、菜单各管各的。
 */
import { memo, type ReactNode } from "react";
import { useTranslation } from "react-i18next";
import { useNavigate } from "react-router";
import {
	type Schedule,
	type ScheduleRun,
	useScheduleRuns,
} from "../../api/schedule-queries";
import { useSharedClock } from "../../lib/clock";
import { formatDateTime } from "../../lib/format";
import {
	cronClock,
	describeRhythm,
	describeSchedule,
} from "../../lib/schedule";
import {
	clockOf,
	currentRun,
	dayOf,
	formatRunTime,
	formatUntil,
	runMs,
	runReason,
	type ScheduleState,
	scheduleState,
} from "../../lib/schedule-state";
import { showToast } from "../../state/toasts";
import { useScheduleActions, useScheduleTitle } from "../schedule/ScheduleRow";
import { Icon, type IconName } from "../ui/icons";
import {
	Button,
	describeError,
	IconButton,
	Menu,
	Spinner,
	Toggle,
} from "../ui/primitives";
import { RunBars } from "./RunBars";
import { ScheduleSource } from "./ScheduleSource";

const TAG_ICON: Partial<Record<ScheduleState, IconName>> = {
	ok: "check",
	failed: "close",
	queued: "clock",
	off: "pause",
};

function useTagText(
	s: Schedule,
	state: ScheduleState,
	last: ScheduleRun | undefined,
	now: number,
): string {
	const { t } = useTranslation();
	if (state === "running" && last)
		return t("automation.state.runningFor", {
			d: formatRunTime(runMs(last, now), t),
		});
	if (state === "ok" && last)
		return t("automation.state.doneIn", {
			d: formatRunTime(runMs(last, now), t),
		});
	if (state === "failed") {
		if (s.pausedReason === "failures")
			return t("automation.state.failedStopped", { n: s.failures });
		return s.failures > 1
			? t("automation.state.failedTimes", { n: s.failures })
			: t("schedule.runStatus.failed");
	}
	if (state === "off")
		// 被停掉后又手动跑成了：不再提失败，只说停着
		return s.pausedReason && s.pausedReason !== "failures"
			? t(`schedule.pausedReason.${s.pausedReason}`)
			: t("schedule.paused");
	if (state === "never") return t("automation.state.never");
	return last ? t(`schedule.runStatus.${last.status}`) : "";
}

/** 大字：下次几点；停着的写原来的钟点；没有钟点的写怎么触发。 */
function useWhen(
	s: Schedule,
	now: number,
): { big: string; clock: boolean; rhythm?: string; next?: string } {
	const { t, i18n } = useTranslation();
	if (s.kind === "manual")
		return {
			big: s.webhook ? t("automation.onRequest") : t("automation.byHand"),
			clock: false,
		};
	const rhythm = describeRhythm(s, t);
	const full = s.webhook ? t("automation.orOnRequest", { rhythm }) : rhythm;
	if (s.nextRunAt !== undefined)
		return {
			big: clockOf(s.nextRunAt),
			clock: true,
			rhythm: full,
			next: `${dayOf(s.nextRunAt, now, i18n.language, t)}${t("automation.comma")}${formatUntil(s.nextRunAt - now, t)}`,
		};
	const clock =
		s.kind === "cron"
			? cronClock(s.cron)
			: s.kind === "once" && s.at !== undefined
				? clockOf(s.at)
				: null;
	return clock
		? {
				big: clock,
				clock: true,
				rhythm: full,
				// 一次性的不写日子就分不清是哪天
				next:
					s.kind === "once" && s.at !== undefined
						? dayOf(s.at, now, i18n.language, t)
						: undefined,
			}
		: { big: full, clock: false };
}

export const ScheduleCard = memo(function ScheduleCard({
	schedule: s,
	onOpen,
}: {
	schedule: Schedule;
	/** `runs`：直接停在运行记录 */
	onOpen: (s: Schedule, runs?: boolean) => void;
}): ReactNode {
	const { t } = useTranslation();
	const navigate = useNavigate();
	const now = useSharedClock(30_000);
	const title = useScheduleTitle(s);
	const runs = useScheduleRuns(s.id);
	const open = () => onOpen(s);
	const openRuns = () => onOpen(s, true);
	const { items, runNow, starting, toggle, switching } = useScheduleActions(
		s,
		title,
		open,
		{
			onRuns: openRuns,
			onError: (e) => showToast({ text: describeError(e, t), tone: "err" }),
		},
	);
	const last = currentRun(s, runs.data?.runs);
	const state = scheduleState(s, last);
	const tag = useTagText(s, state, last, now);
	const when = useWhen(s, now);
	const reason = runReason(last, t);
	const threadId = s.threadId ?? last?.threadId;
	const alert = state === "failed" || state === "need";
	const why =
		state === "need"
			? t("automation.waiting")
			: (reason ?? t("automation.unknownReason"));
	// 点按区盖住了整张卡，悬停提示都写在它身上：名字全文，加上失败原文或完整时间
	const hint = [
		title,
		state === "failed" || state === "skipped"
			? (last?.error ?? "")
			: s.nextRunAt === undefined
				? ""
				: formatDateTime(s.nextRunAt),
	]
		.filter(Boolean)
		.join("\n");
	const menu = [
		...items.slice(0, -1),
		...(threadId
			? [
					{
						key: "thread",
						icon: "message" as const,
						label: t("automation.openThread"),
						onSelect: () => void navigate(`/t/${threadId}`),
					},
				]
			: []),
		...(s.createdBy === "agent" && !s.selfInitiated
			? [
					{
						key: "byAgent",
						icon: "robot" as const,
						label: t("automation.byAgent"),
						disabled: true,
					},
				]
			: []),
		...items.slice(-1),
	];
	return (
		<article
			data-schedule={s.id}
			data-state={state}
			className="group/card relative flex flex-col rounded-lg border border-border bg-panel px-3.5 pt-3 transition-shadow duration-150 hover:shadow-md"
		>
			<div className="flex min-h-[22px] items-center gap-2 font-medium text-muted text-xs">
				<ScheduleSource s={s} />
				<span className="flex-1" />
				<span className="relative z-10 flex shrink-0 items-center gap-1.5">
					<Menu
						items={menu}
						trigger={(p) => (
							<IconButton
								icon="more"
								box="sm"
								label={t("automation.menu", { name: title })}
								className="-my-1 transition-opacity duration-150 focus-visible:opacity-100 aria-expanded:opacity-100 group-focus-within/card:opacity-100 group-hover/card:opacity-100 [@media(hover:hover)]:opacity-0"
								{...p}
							/>
						)}
					/>
					{alert && (
						<span className="whitespace-nowrap font-normal">
							{describeSchedule(s, t)}
						</span>
					)}
					<Toggle
						hideLabel
						checked={s.enabled}
						busy={switching}
						onChange={toggle}
						label={t("automation.toggle", { name: title })}
					/>
				</span>
			</div>
			<div className="mt-1.5 flex min-h-[22px] items-center gap-2">
				<h3 className="min-w-0 flex-1 truncate font-semibold text-[15px]/normal">
					{/* 点按区铺满整张卡 */}
					<button
						type="button"
						onClick={open}
						title={hint}
						className="max-w-full truncate text-left after:absolute after:inset-0 after:rounded-lg focus-visible:outline-none focus-visible:after:outline-2 focus-visible:after:outline-[var(--ring)]"
					>
						{title}
					</button>
				</h3>
				<span
					data-testid="run-tag"
					data-state={state}
					className="run-tag flex max-w-[58%] shrink-0 items-center gap-1 rounded-sm px-[7px] py-[3px] font-semibold text-xs/tight"
				>
					{state === "running" ? (
						<Spinner size={11} />
					) : (
						TAG_ICON[state] && (
							<Icon
								name={TAG_ICON[state]}
								size={11}
								aria-hidden
								className="shrink-0"
							/>
						)
					)}
					<span className="truncate">{tag}</span>
				</span>
			</div>
			<div className="mt-2 flex min-h-[34px] min-w-0 items-center gap-2.5">
				{alert ? (
					<>
						<Icon
							name={state === "need" ? "chats" : "alert"}
							weight="fill"
							size={16}
							aria-hidden
							className={`-mr-1 shrink-0 ${state === "need" ? "text-accent" : "text-err"}`}
						/>
						<span className="min-w-0 flex-1 truncate font-semibold text-sm">
							{why}
						</span>
						<span className="relative z-10 flex shrink-0 gap-2">
							{state === "need" ? (
								threadId && (
									<Button
										size="sm"
										variant="primary"
										onClick={() => navigate(`/t/${threadId}`)}
									>
										{t("automation.openThread")}
									</Button>
								)
							) : (
								<>
									<Button size="sm" onClick={openRuns}>
										{t("automation.records")}
									</Button>
									<Button
										size="sm"
										variant="primary"
										busy={starting}
										onClick={runNow}
									>
										{/* 手动触发不带原来那个请求，不能说成「再跑一次」 */}
										{last?.trigger === "webhook"
											? t("schedule.runNow")
											: t("automation.again")}
									</Button>
								</>
							)}
						</span>
					</>
				) : (
					<>
						<b
							className={`font-semibold tracking-tight ${when.clock ? "shrink-0 text-[28px]/[1.15]" : "min-w-0 truncate text-[22px]/[1.3]"} ${s.enabled ? "" : "text-faint"}`}
						>
							{when.big}
						</b>
						{when.rhythm && (
							<span className="flex min-w-0 flex-col text-muted text-xs/[1.3]">
								<span className="truncate text-fg">{when.rhythm}</span>
								{when.next && (
									<span className="truncate tabular-nums">{when.next}</span>
								)}
							</span>
						)}
					</>
				)}
			</div>
			<RunBars
				runs={runs.data?.runs ?? (s.lastRun ? [s.lastRun] : [])}
				off={state === "off"}
				now={now}
				onOpen={open}
			/>
			{state === "never" && s.enabled && (
				<Button
					size="sm"
					className="!absolute bottom-3.5 left-1/2 z-10 -translate-x-1/2"
					busy={starting}
					onClick={runNow}
				>
					{t("schedule.runNow")}
				</Button>
			)}
		</article>
	);
});
