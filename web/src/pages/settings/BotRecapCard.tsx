/**
 * 设置 → Bots → 某个 Bot：「每日回顾」（M54，`GET / PUT bots/{id}/recap`、`POST bots/{id}/recap/run`），紧跟巡视卡。
 * - 开关与下次到点；时间（本地 HH:MM）；哪几天：「工作日」「每天」快捷，另可逐天切换（至少留一天）；时区（IANA，默认这台
 *   设备的；第一次打开时用设备时区）。改动即保存，保存中先显示所选的。
 * - 「现在回顾一次」：不看开关、不改下次到点；没有活动时直接写明「没有新动静，没有调用模型」。
 * - 最近 10 次运行：状态、原因、时间窗（按设置的时区）、手动标记；送达的写导语并能「在主线里看」（跳到主线并滚到那张卡），
 *   看过素材却没写的写明「看过素材，没写回顾」。
 * - 地址带 `#recap`（右栏「预定任务」里的每日回顾一行跳过来）时，载入后滚到这张卡。
 */
import { type ReactNode, useEffect, useRef, useState } from "react";
import { useTranslation } from "react-i18next";
import { Link, useLocation } from "react-router";
import { ApiError } from "../../api/client";
import {
	type BotRecap,
	type BotRecapInput,
	type BotRecapRun,
	type BotRecapRunStatus,
	useBotRecap,
	usePutBotRecap,
	useRunBotRecap,
} from "../../api/recap-queries";
import {
	EmptyPanel,
	GroupNote,
} from "../../components/settings/agent-config-ui";
import { Badge, type Tone } from "../../components/ui/data";
import type { IconName } from "../../components/ui/icons";
import {
	Button,
	ErrorText,
	Spinner,
	TextInput,
	Toggle,
} from "../../components/ui/primitives";
import { LoadError, Skeleton } from "../../components/ui/QueryState";
import { Group, GroupList, GroupRow } from "../../components/ui/workbench";
import { formatUpcoming } from "../../lib/attention";
import { botPath } from "../../lib/bots";
import { formatRelative } from "../../lib/format";
import { isImeKeyEvent } from "../../lib/ime";
import {
	clockToMinute,
	formatInZone,
	minuteToClock,
	normalizeRecap,
	RECAP_ANCHOR,
	RECAP_EVERY_DAY,
	RECAP_WEEKDAYS,
} from "../../lib/recap";

const STATUS_TONE: Record<BotRecapRunStatus, Tone> = {
	queued: "accent",
	delivered: "ok",
	skipped: "neutral",
	silent: "neutral",
	failed: "warn",
};

const STATUS_ICON: Record<BotRecapRunStatus, IconName> = {
	queued: "hourglass",
	delivered: "newspaper",
	skipped: "minusCircle",
	silent: "eye",
	failed: "alert",
};

type KnownReason =
	| "no_activity"
	| "previous_queued"
	| "auto_paused"
	| "expired"
	| "lost"
	| "turn_error"
	| "aborted"
	| "interrupted"
	| "retry"
	| "retry_failed";

const KNOWN_REASONS: Record<KnownReason, true> = {
	no_activity: true,
	previous_queued: true,
	auto_paused: true,
	expired: true,
	lost: true,
	turn_error: true,
	aborted: true,
	interrupted: true,
	retry: true,
	retry_failed: true,
};

/** 2024-01-01 是周一：位图第 i 位（周一 = 0）对应那一周的第 i 天。 */
const MONDAY = Date.UTC(2024, 0, 1, 12);

function deviceTimezone(): string {
	return Intl.DateTimeFormat().resolvedOptions().timeZone;
}

/** 失败或跳过的原因。 */
function useReasonText(): (reason: string | undefined) => string {
	const { t } = useTranslation();
	return (reason) =>
		!reason
			? ""
			: Object.hasOwn(KNOWN_REASONS, reason)
				? t(`proactive.recap.reason.${reason as KnownReason}`)
				: t("proactive.recap.reason.other", { code: reason });
}

export function BotRecapCard({ botId }: { botId: string }): ReactNode {
	const { t } = useTranslation();
	const q = useBotRecap(botId);
	const put = usePutBotRecap(botId);
	const run = useRunBotRecap(botId);
	const location = useLocation();
	const anchor = useRef<HTMLDivElement | null>(null);
	const loaded = q.data !== undefined;
	useEffect(() => {
		if (loaded && location.hash === `#${RECAP_ANCHOR}`)
			anchor.current?.scrollIntoView({ block: "start" });
	}, [loaded, location.hash]);
	const r = q.data;
	// 保存中先显示所选的
	const shown: BotRecap | undefined =
		r && put.isPending && put.variables ? { ...r, ...put.variables } : r;
	const save = (patch: Partial<BotRecapInput>) => {
		if (!shown) return;
		put.mutate(patch);
	};
	const putCode = put.error instanceof ApiError ? put.error.code : undefined;
	// 关着且最近一次是自动暂停：写明原因
	const autoPaused =
		shown?.enabled === false && shown.runs[0]?.reason === "auto_paused";
	return (
		<div
			ref={anchor}
			id={RECAP_ANCHOR}
			data-testid="bot-recap"
			className="scroll-mt-4"
		>
			<Group
				title={t("proactive.recap.title")}
				action={(q.isFetching || put.isPending || run.isPending) && <Spinner />}
			>
				<LoadError query={q} />
				{q.isPending ? (
					<Skeleton count={5} />
				) : (
					shown && (
						<>
							<GroupList>
								<GroupRow
									icon="newspaper"
									title={t("proactive.recap.switch")}
									meta={
										<span data-testid="bot-recap-next">
											{shown.enabled
												? shown.nextAt !== undefined
													? t("proactive.recap.nextAt", {
															when: formatUpcoming(shown.nextAt),
														})
													: ""
												: autoPaused
													? t("proactive.recap.reason.auto_paused")
													: t("proactive.recap.off")}
										</span>
									}
									trailing={
										<Toggle
											checked={shown.enabled}
											hideLabel
											label={t("proactive.recap.switch")}
											disabled={put.isPending}
											onChange={(enabled) =>
												// 第一次打开（还没跑过）时用这台设备的时区
												save(
													enabled && !r?.enabled && r?.runs.length === 0
														? { enabled, timezone: deviceTimezone() }
														: { enabled },
												)
											}
										/>
									}
								/>
								<TimeRow
									key={`time-${shown.minute}`}
									minute={shown.minute}
									disabled={put.isPending}
									onSubmit={(minute) => save({ minute })}
								/>
								<DaysRow
									days={shown.days}
									disabled={put.isPending}
									onChange={(days) => save({ days })}
								/>
								<TimezoneRow
									key={`tz-${shown.timezone}`}
									timezone={shown.timezone}
									disabled={put.isPending}
									onSubmit={(timezone) => save({ timezone })}
								/>
								<RunRow
									pending={run.isPending}
									result={run.data}
									error={run.error}
									onRun={() => run.mutate()}
								/>
							</GroupList>
							<RecentRuns botId={botId} recap={shown} />
						</>
					)
				)}
				{putCode === "invalid_timezone" ? (
					<p role="alert" className="m-0 text-err text-xs">
						{t("proactive.recap.invalidTimezone")}
					</p>
				) : putCode === "invalid" ? (
					<p role="alert" className="m-0 text-err text-xs">
						{t("proactive.recap.invalid")}
					</p>
				) : putCode === "bot_archived" ? (
					<p role="alert" className="m-0 text-err text-xs">
						{t("proactive.recap.archived")}
					</p>
				) : (
					<ErrorText error={put.error} />
				)}
				<GroupNote>{t("proactive.recap.hint")}</GroupNote>
			</Group>
		</div>
	);
}

/** 时间：失焦或回车时提交，写法不对还原。 */
function TimeRow({
	minute,
	disabled,
	onSubmit,
}: {
	minute: number;
	disabled: boolean;
	onSubmit: (minute: number) => void;
}): ReactNode {
	const { t } = useTranslation();
	const [draft, setDraft] = useState(minuteToClock(minute));
	const commit = () => {
		const m = clockToMinute(draft);
		if (m === null) {
			setDraft(minuteToClock(minute));
			return;
		}
		if (m !== minute) onSubmit(m);
	};
	return (
		<GroupRow
			icon="clock"
			title={t("proactive.recap.time")}
			meta={t("proactive.recap.timeHint")}
			trailing={
				<TextInput
					type="time"
					aria-label={t("proactive.recap.time")}
					data-testid="bot-recap-time"
					className="w-28 tabular-nums"
					value={draft}
					disabled={disabled}
					onChange={(e) => setDraft(e.target.value)}
					onBlur={commit}
					onKeyDown={(e) => {
						if (e.key === "Enter") e.currentTarget.blur();
					}}
				/>
			}
		/>
	);
}

const DAY_BUTTON =
	"inline-flex h-7 min-w-9 items-center justify-center rounded-[10px] px-2 text-xs transition-colors duration-150 disabled:opacity-50";
const DAY_ON = "bg-accent-soft font-medium text-accent-ink";
const DAY_OFF = "text-muted hover:bg-hover hover:text-fg";

/** 哪几天：快捷两项 + 逐天切换（至少留一天）。 */
function DaysRow({
	days,
	disabled,
	onChange,
}: {
	days: number;
	disabled: boolean;
	onChange: (days: number) => void;
}): ReactNode {
	const { t, i18n } = useTranslation();
	const names = Array.from({ length: 7 }, (_, i) => {
		const at = MONDAY + i * 86_400_000;
		return {
			short: formatInZone(at, i18n.language, "UTC", { weekday: "short" }),
			long: formatInZone(at, i18n.language, "UTC", { weekday: "long" }),
		};
	});
	return (
		<GroupRow
			icon="calendar"
			title={t("proactive.recap.days")}
			meta={
				<fieldset className="m-0 mt-1 flex min-w-0 flex-wrap items-center gap-1 border-0 p-0">
					<legend className="sr-only">{t("proactive.recap.days")}</legend>
					{(
						[
							[RECAP_WEEKDAYS, "proactive.recap.weekdays"],
							[RECAP_EVERY_DAY, "proactive.recap.everyDay"],
						] as const
					).map(([bits, label]) => (
						<button
							key={bits}
							type="button"
							aria-pressed={days === bits}
							disabled={disabled}
							className={`${DAY_BUTTON} ${days === bits ? DAY_ON : DAY_OFF}`}
							onClick={() => days !== bits && onChange(bits)}
						>
							{t(label)}
						</button>
					))}
					<span aria-hidden className="mx-1 h-4 w-px bg-border" />
					{names.map((n, i) => {
						const bit = 1 << i;
						const on = (days & bit) !== 0;
						return (
							<button
								key={n.long}
								type="button"
								aria-pressed={on}
								aria-label={n.long}
								title={n.long}
								disabled={disabled || (on && days === bit)}
								data-recap-day={i}
								className={`${DAY_BUTTON} ${on ? DAY_ON : DAY_OFF}`}
								onClick={() => onChange(days ^ bit)}
							>
								{n.short}
							</button>
						);
					})}
				</fieldset>
			}
		/>
	);
}

/** 时区：失焦或回车时提交；与这台设备不同时给一键换成设备的。 */
function TimezoneRow({
	timezone,
	disabled,
	onSubmit,
}: {
	timezone: string;
	disabled: boolean;
	onSubmit: (timezone: string) => void;
}): ReactNode {
	const { t } = useTranslation();
	const [draft, setDraft] = useState(timezone);
	const device = deviceTimezone();
	const commit = () => {
		const v = draft.trim();
		if (!v) {
			setDraft(timezone);
			return;
		}
		if (v !== timezone) onSubmit(v);
	};
	return (
		<GroupRow
			icon="globe"
			title={t("proactive.recap.timezone")}
			trailing={
				<>
					{device && device !== timezone && (
						<Button
							size="sm"
							variant="ghost"
							disabled={disabled}
							onClick={() => onSubmit(device)}
						>
							{t("proactive.recap.useDevice", { tz: device })}
						</Button>
					)}
					<TextInput
						aria-label={t("proactive.recap.timezone")}
						data-testid="bot-recap-timezone"
						className="w-44"
						spellCheck={false}
						autoCapitalize="off"
						autoComplete="off"
						value={draft}
						disabled={disabled}
						onChange={(e) => setDraft(e.target.value)}
						onBlur={commit}
						onKeyDown={(e) => {
							if (e.key === "Enter" && !isImeKeyEvent(e.nativeEvent))
								e.currentTarget.blur();
						}}
					/>
				</>
			}
		/>
	);
}

/** 「现在回顾一次」与这次的结果。 */
function RunRow({
	pending,
	result,
	error,
	onRun,
}: {
	pending: boolean;
	result: BotRecapRun | undefined;
	error: unknown;
	onRun: () => void;
}): ReactNode {
	const { t } = useTranslation();
	const reason = useReasonText();
	const said = !result
		? ""
		: result.status === "skipped"
			? reason(result.reason)
			: result.status === "failed"
				? [t("proactive.recap.ran.failed"), reason(result.reason)]
						.filter(Boolean)
						.join(" ")
				: t(`proactive.recap.ran.${result.status}`);
	return (
		<GroupRow
			icon="play"
			title={t("proactive.recap.runNowTitle")}
			meta={t("proactive.recap.runNowHint")}
			trailing={
				<Button
					size="sm"
					icon="newspaper"
					pending={pending}
					data-testid="bot-recap-run"
					onClick={onRun}
				>
					{t("proactive.recap.runNow")}
				</Button>
			}
		>
			{said && (
				<p
					role="status"
					data-testid="bot-recap-ran"
					className="m-0 text-muted text-xs"
				>
					{said}
				</p>
			)}
			<ErrorText error={error} />
		</GroupRow>
	);
}

/** 最近 10 次运行（新的在前）。 */
function RecentRuns({
	botId,
	recap,
}: {
	botId: string;
	recap: BotRecap;
}): ReactNode {
	const { t, i18n } = useTranslation();
	const reason = useReasonText();
	const when = (at: number) =>
		formatInZone(at, i18n.language, recap.timezone, {
			month: "short",
			day: "numeric",
			hour: "2-digit",
			minute: "2-digit",
		});
	return (
		<section
			data-testid="bot-recap-runs"
			className="flex flex-col gap-1.5 pt-1"
		>
			<h4 className="m-0 px-1.5 font-semibold text-xs text-muted">
				{t("proactive.recap.runs")}
			</h4>
			{recap.runs.length === 0 ? (
				<EmptyPanel>{t("proactive.recap.runsEmpty")}</EmptyPanel>
			) : (
				<GroupList>
					{recap.runs.map((run) => {
						const headline =
							run.status === "delivered"
								? normalizeRecap(run.content).headline
								: "";
						const why =
							run.status === "silent"
								? t("proactive.recap.silentNote")
								: reason(run.reason);
						return (
							<GroupRow
								key={run.id}
								icon={STATUS_ICON[run.status]}
								title={
									<>
										<span
											data-recap-run-row={run.id}
											className="min-w-0 truncate"
										>
											{headline ||
												why ||
												t(`proactive.recap.runStatus.${run.status}`)}
										</span>
										<Badge tone={STATUS_TONE[run.status]}>
											{t(`proactive.recap.runStatus.${run.status}`)}
										</Badge>
									</>
								}
								meta={
									<>
										<span className="tabular-nums">
											{t("proactive.recap.window", {
												start: when(run.windowStart),
												end: when(run.windowEnd),
											})}
										</span>
										{run.trigger === "manual" && (
											<span className="text-faint">
												· {t("proactive.recap.manual")}
											</span>
										)}
										{headline && why && (
											<span className="text-faint">· {why}</span>
										)}
										{run.seenAt !== undefined && (
											<span className="text-faint">
												· {t("proactive.recap.seen")}
											</span>
										)}
										<span className="text-faint">
											· {formatRelative(run.deliveredAt ?? run.createdAt)}
										</span>
									</>
								}
								trailing={
									run.status === "delivered" ? (
										<Link
											to={botPath(botId)}
											state={{ recapRun: run.id }}
											data-testid="bot-recap-open-main"
											className="inline-flex h-7 items-center gap-1 rounded-[10px] px-2.5 font-medium text-muted text-xs transition-colors duration-150 hover:bg-hover hover:text-fg"
										>
											{t("proactive.recap.openInMain")}
										</Link>
									) : undefined
								}
							/>
						);
					})}
				</GroupList>
			)}
		</section>
	);
}
