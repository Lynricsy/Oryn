/**
 * 设置 → Bots → 某个 Bot：「巡视」（M49，`GET / PUT bots/{id}/patrol`），紧跟电脑卡。
 * - 巡视每 30 分钟按规则看一眼这个 Bot 负责的那摊事（派出线程的 PR 与 CI、出错或卡住的线程、失败的定时、停滞的事项），
 *   有值得看的就在「接下来」里出一张建议卡。按规则看、不调模型、不花钱，与「后台研究」总开关无关。
 * - 开关写明这个 Bot 的默认值（专职 Bot 开、主 Bot 关）；改过之后给「恢复默认」（`on: null`）。
 * - 上次 / 下次时间；范围（N 个派出的线程、N 个定时、N 个事项），全为 0 时写明不会跑；「现在看一眼」立即跑一轮
 *   （关着时不可点；仍撞上 409 `patrol_off` 时就地说明）。
 * - 「主动提建议」（`PUT bots/{id}/patrol/suggest-limit`）：Bot 用 `suggest_action` 自己提建议卡每 24 小时的上限（0–20，
 *   0 = 不许提），失焦或回车时提交；与巡视开关无关，巡视关着也能改。改过之后给「恢复默认」（`daily: null`）。
 * - 近期建议（最近 20 条，任何状态）：标题、为什么、状态与时间；Bot 自己提的用星光图标并写明来源。
 */
import { type ReactNode, useState } from "react";
import { useTranslation } from "react-i18next";
import { ApiError } from "../../api/client";
import {
	type BotPatrol,
	type BotSuggestion,
	type BotSuggestionStatus,
	useBotPatrol,
	usePutBotPatrol,
	usePutBotSuggestLimit,
	useRunBotPatrol,
} from "../../api/patrol-queries";
import { suggestionSource } from "../../components/attention/SuggestionList";
import { GroupNote } from "../../components/settings/agent-config-ui";
import { Badge, type Tone } from "../../components/ui/data";
import {
	Button,
	ErrorText,
	Spinner,
	TextInput,
	Toggle,
} from "../../components/ui/primitives";
import { Group, GroupList, GroupRow } from "../../components/ui/workbench";
import { formatUpcoming } from "../../lib/attention";
import { formatRelative } from "../../lib/format";

const STATUS_TONE: Record<BotSuggestionStatus, Tone> = {
	open: "accent",
	accepted: "ok",
	dismissed: "neutral",
	expired: "neutral",
};

export function BotPatrolCard({ botId }: { botId: string }): ReactNode {
	const { t } = useTranslation();
	const q = useBotPatrol(botId);
	const put = usePutBotPatrol(botId);
	const run = useRunBotPatrol(botId);
	const limit = usePutBotSuggestLimit(botId);
	const p = q.data;
	// 保存中先显示所选的
	const on = put.isPending && put.variables !== null ? put.variables : p?.on;
	const scope = p?.scope;
	const hasScope = !!scope && scope.threads + scope.schedules + scope.items > 0;
	const runOff =
		run.error instanceof ApiError && run.error.code === "patrol_off";
	return (
		<Group
			title={t("proactive.patrol.title")}
			action={
				(q.isFetching || put.isPending || run.isPending || limit.isPending) && (
					<Spinner />
				)
			}
		>
			{q.data && <ErrorText error={q.error} />}
			{q.isPending ? (
				<Spinner />
			) : q.isLoadingError ? (
				<ErrorText error={q.error} />
			) : (
				p && (
					<div data-testid="bot-patrol" className="contents">
						<GroupList>
							<GroupRow
								icon="eye"
								title={t("proactive.patrol.switch")}
								meta={
									<span data-testid="bot-patrol-default">
										{t(
											p.default
												? "proactive.patrol.defaultOn"
												: "proactive.patrol.defaultOff",
										)}
										{p.custom && ` · ${t("proactive.patrol.custom")}`}
									</span>
								}
								trailing={
									<>
										{p.custom && (
											<Button
												size="sm"
												variant="ghost"
												pending={put.isPending}
												onClick={() => put.mutate(null)}
											>
												{t("proactive.patrol.reset")}
											</Button>
										)}
										<Toggle
											checked={on ?? false}
											hideLabel
											label={t("proactive.patrol.switch")}
											disabled={put.isPending}
											onChange={(v) => put.mutate(v)}
										/>
									</>
								}
							/>
							{/* 按生效值换 key：保存成功后输入框回到新值，不在 effect 里同步 */}
							<SuggestLimitRow
								key={p.suggestDaily}
								patrol={p}
								pending={limit.isPending}
								onSubmit={(daily) => limit.mutate({ daily })}
							/>
							<GroupRow
								icon="clock"
								title={
									<span data-testid="bot-patrol-times" className="truncate">
										{p.lastRunAt !== undefined
											? t("proactive.patrol.lastRun", {
													when: formatRelative(p.lastRunAt),
												})
											: t("proactive.patrol.neverRun")}
										{p.nextAt !== undefined &&
											` · ${t("proactive.patrol.nextRun", { when: formatUpcoming(p.nextAt) })}`}
									</span>
								}
								meta={
									<span data-testid="bot-patrol-scope">
										{!p.on
											? t("proactive.patrol.offHint")
											: hasScope && scope
												? t("proactive.patrol.scope", {
														threads: t("proactive.patrol.threads", {
															count: scope.threads,
														}),
														schedules: t("proactive.patrol.schedules", {
															count: scope.schedules,
														}),
														items: t("proactive.patrol.items", {
															count: scope.items,
														}),
													})
												: t("proactive.patrol.noScope")}
									</span>
								}
								trailing={
									<Button
										size="sm"
										icon="eye"
										pending={run.isPending}
										disabled={!p.on}
										onClick={() => run.mutate()}
									>
										{t("proactive.patrol.runNow")}
									</Button>
								}
							>
								{run.isSuccess && (
									<p className="m-0 text-muted text-xs">
										{t("proactive.patrol.ran")}
									</p>
								)}
								{runOff ? (
									<p role="alert" className="m-0 text-err text-xs">
										{t("proactive.patrol.offError")}
									</p>
								) : (
									<ErrorText error={run.error} />
								)}
							</GroupRow>
						</GroupList>
						<RecentSuggestions items={p.recent} />
					</div>
				)
			)}
			<ErrorText error={put.error} />
			<ErrorText error={limit.error} />
			<GroupNote>{t("proactive.patrol.hint")}</GroupNote>
		</Group>
	);
}

/** Bot 自己提建议每 24 小时的上限：解析成 0–20 的整数且与当前不同才提交，否则还原成当前值。 */
function SuggestLimitRow({
	patrol: p,
	pending,
	onSubmit,
}: {
	patrol: BotPatrol;
	pending: boolean;
	onSubmit: (daily: number | null) => void;
}): ReactNode {
	const { t } = useTranslation();
	const [draft, setDraft] = useState(String(p.suggestDaily));
	const commit = () => {
		const text = draft.trim();
		const n = Number(text);
		if (text === "" || !Number.isInteger(n) || n < 0 || n > 20) {
			setDraft(String(p.suggestDaily));
			return;
		}
		if (n !== p.suggestDaily) onSubmit(n);
	};
	return (
		<GroupRow
			icon="sparkle"
			title={t("proactive.patrol.suggestDaily")}
			meta={t("proactive.patrol.suggestDailyHint")}
			trailing={
				<>
					{p.suggestDaily !== p.suggestDailyDefault && (
						<Button
							size="sm"
							variant="ghost"
							pending={pending}
							onClick={() => onSubmit(null)}
						>
							{t("proactive.patrol.suggestDailyReset")}
						</Button>
					)}
					<TextInput
						type="number"
						min={0}
						max={20}
						step={1}
						inputMode="numeric"
						aria-label={t("proactive.patrol.suggestDaily")}
						data-testid="bot-suggest-daily"
						className="w-16 tabular-nums"
						value={draft}
						disabled={pending}
						onChange={(e) => setDraft(e.target.value)}
						onBlur={commit}
						onKeyDown={(e) => {
							if (e.key === "Enter") e.currentTarget.blur();
						}}
					/>
				</>
			}
		/>
	);
}

/** 近期建议：标题、为什么、状态与时间（最近 20 条，新的在前）。 */
function RecentSuggestions({
	items,
}: {
	items: readonly BotSuggestion[];
}): ReactNode {
	const { t } = useTranslation();
	return (
		<section
			data-testid="bot-patrol-recent"
			className="flex flex-col gap-1.5 pt-1"
		>
			<h4 className="m-0 px-1.5 font-semibold text-[12.5px] text-muted">
				{t("proactive.patrol.recent")}
			</h4>
			{items.length === 0 ? (
				<p className="m-0 px-1.5 text-faint text-xs">
					{t("proactive.patrol.recentEmpty")}
				</p>
			) : (
				<GroupList>
					{items.map((s) => {
						const source = suggestionSource(s.kind);
						return (
							<GroupRow
								key={s.id}
								icon={source.icon}
								title={
									<>
										<span data-suggestion-recent={s.id} className="truncate">
											{s.title}
										</span>
										<Badge tone={STATUS_TONE[s.status]}>
											{t(`proactive.patrol.status.${s.status}`)}
										</Badge>
									</>
								}
								meta={
									<>
										{source.label && (
											<span className="text-faint">{t(source.label)}</span>
										)}
										<span className="line-clamp-2 break-words">{s.why}</span>
										<span className="text-faint">
											{formatRelative(s.resolvedAt ?? s.createdAt)}
										</span>
									</>
								}
							/>
						);
					})}
				</GroupList>
			)}
		</section>
	);
}
