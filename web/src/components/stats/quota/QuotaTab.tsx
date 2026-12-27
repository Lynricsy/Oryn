/**
 * 额度标签：每个订阅账号一张卡（每个额度用了多少、撑不撑得到重置），接下来 7 天的走向，花费提醒，以及各家这一期用在哪。
 * 推算规则见 quota.ts。
 */
import { type ReactNode, useEffect, useState } from "react";
import { useTranslation } from "react-i18next";
import { Link, useNavigate } from "react-router";
import { useRefreshAntigravityQuota } from "../../../api/antigravity-queries";
import { useRefreshProviderLogins } from "../../../api/provider-login-queries";
import { useRefreshRelayQuotas } from "../../../api/relay-quota-queries";
import { type BudgetStatus, useUsageStats } from "../../../api/stats-queries";
import { InfoTip } from "../../ui/InfoTip";
import { Button, ErrorText, IconButton, Menu } from "../../ui/primitives";
import { LoadError, Skeleton } from "../../ui/QueryState";
import { Segmented } from "../../ui/Segmented";
import { BudgetCard, hasBudget } from "../BudgetCard";
import { groupName, OTHER_KEY, statCount, tokensOf } from "../format";
import { StatsCard } from "../StatsCard";
import { browserTimeZone, localDate } from "../statsParams";
import { AccountCard, QuotaLogo, quotaPercent, type Show } from "./AccountCard";
import { LEVEL_BAR, LEVEL_TEXT, levelOf, spanText, windowTitle } from "./quota";
import { type QuotaRow, type QuotaView, useQuota } from "./useQuota";

const DAY = 86_400_000;
const WEEK = 7 * DAY;

const SORTS = ["risk", "reset", "name"] as const;
type Sort = (typeof SORTS)[number];
const SHOWS = ["used", "left"] as const satisfies readonly Show[];

export function QuotaTab({
	budget,
}: {
	budget: BudgetStatus | undefined;
}): ReactNode {
	const { t } = useTranslation();
	const { accounts, now, logins, agy, relays } = useQuota();
	const [show, setShow] = useState<Show>("used");
	const [sort, setSort] = useState<Sort>("risk");
	const refreshLogins = useRefreshProviderLogins();
	const refreshAgy = useRefreshAntigravityQuota();
	const refreshRelays = useRefreshRelayQuotas();
	const unread =
		agy.data?.enabled && agy.data.account.state === "ok" && !agy.data.quota;
	const readAgy = refreshAgy.mutate;
	useEffect(() => {
		if (unread) readAgy();
	}, [unread, readAgy]);
	const budgetCard = budget && hasBudget(budget);
	const list = accounts?.toSorted((a, b) =>
		sort === "risk"
			? b.urgency - a.urgency
			: sort === "reset"
				? a.nextReset - b.nextReset
				: a.name.localeCompare(b.name),
	);
	const long = (list ?? []).flatMap((a) =>
		a.windows
			.filter((w) => w.ms && w.ms > DAY && w.resetsAt && w.resetsAt > now)
			.map((w) => ({ account: a, w })),
	);
	const spend = (list ?? []).filter(
		(a) => a.sole && longest(a, now) !== undefined,
	);
	return (
		<div className="flex flex-col gap-3">
			{list && list.length > 0 && (
				<div className="flex min-h-8 items-center gap-2">
					<Segmented
						label={t("stats.quota.show")}
						value={show}
						options={SHOWS}
						attr="data-quota-show"
						text={(v) => t(`stats.quota.${v}`)}
						onChange={setShow}
					/>
					<Menu
						align="left"
						trigger={(p) => (
							<Button size="sm" variant="ghost" {...p}>
								{t(`stats.quota.sort.${sort}`)}
							</Button>
						)}
						items={SORTS.map((k) => ({
							key: k,
							label: t(`stats.quota.sort.${k}`),
							checked: sort === k,
							onSelect: () => setSort(k),
						}))}
					/>
					<span className="flex-1" />
					<IconButton
						icon="refresh"
						label={t("stats.quota.refresh")}
						busy={
							refreshLogins.isPending ||
							refreshAgy.isPending ||
							refreshRelays.isPending
						}
						onClick={() => {
							refreshLogins.mutate();
							if (relays.data?.providers.length) refreshRelays.mutate();
							if (list.some((a) => a.provider === "antigravity"))
								refreshAgy.mutate();
						}}
					/>
				</div>
			)}
			<LoadError query={logins} />
			<LoadError query={agy} />
			<LoadError query={relays} />
			<ErrorText
				error={refreshLogins.error ?? refreshAgy.error ?? refreshRelays.error}
			/>
			{!list && logins.error ? null : !list ? (
				<div className="grid gap-3 @3xl:grid-cols-2">
					<Skeleton variant="block" height={150} />
					<Skeleton variant="block" height={150} />
				</div>
			) : list.length > 0 ? (
				<div className="grid gap-3 @3xl:grid-cols-2">
					{list.map((a) => (
						<AccountCard
							key={a.key}
							a={a}
							now={now}
							show={show}
							twin={list.some((b) => b !== a && b.name === a.name)}
						/>
					))}
				</div>
			) : (
				!logins.error && (
					<div
						data-testid="quota-empty"
						className="flex flex-col items-center gap-3 rounded-2xl bg-[var(--stats-card)] px-4 py-10 text-center"
					>
						<div>
							<p className="font-medium text-fg text-sm">
								{t("stats.quota.empty")}
							</p>
							<p className="mt-1 text-faint text-xs">
								{t("stats.quota.emptyHint")}
							</p>
						</div>
						<Link
							to="/settings/provider-logins"
							className="inline-flex h-8 items-center rounded-[10px] bg-ink px-3 font-medium text-ink-fg text-xs"
						>
							{t("stats.quota.signIn")}
						</Link>
					</div>
				)
			)}
			{(long.length > 0 || budgetCard) && (
				<div className="grid gap-3 @4xl:grid-cols-3">
					{long.length > 0 && (
						<WeekAhead
							rows={long}
							now={now}
							className={budgetCard ? "@4xl:col-span-2" : "@4xl:col-span-3"}
						/>
					)}
					{budgetCard && (
						<BudgetCard
							status={budget}
							stacked={long.length > 0}
							className={long.length > 0 ? "" : "@4xl:col-span-3"}
						/>
					)}
				</div>
			)}
			{spend.length > 0 && (
				<div className="grid gap-3 @3xl:grid-cols-2">
					{spend.map((a) => (
						<Spend key={a.key} a={a} now={now} />
					))}
				</div>
			)}
		</div>
	);
}

/** 时长超过一天的额度，接下来 7 天各走到哪：实心段是够用的时间，斜纹是用完到重置之间。 */
function WeekAhead({
	rows,
	now,
	className,
}: {
	rows: { account: QuotaView; w: QuotaRow }[];
	now: number;
	className: string;
}): ReactNode {
	const { t, i18n } = useTranslation();
	const lang = i18n.language;
	const x = (ts: number) =>
		`${Math.min(100, Math.max(0, ((ts - now) / WEEK) * 100)).toFixed(2)}%`;
	const midnights = Array.from({ length: 7 }, (_, i) => {
		const d = new Date(now);
		d.setHours(0, 0, 0, 0);
		d.setDate(d.getDate() + i + 1);
		return d.getTime();
	}).filter((ts) => ts < now + WEEK);
	const weekday = new Intl.DateTimeFormat(lang, { weekday: "short" });
	const hour = new Intl.DateTimeFormat(lang, {
		weekday: "short",
		hour: "numeric",
		hourCycle: "h23",
	});
	return (
		<StatsCard
			testId="quota-week"
			className={className}
			title={t("stats.quota.week")}
			sub={
				<InfoTip label={t("stats.quota.weekTip")}>
					{t("stats.quota.weekHint")}
				</InfoTip>
			}
		>
			<div className="relative grid grid-cols-[minmax(0,1fr)] pb-1 @xl:grid-cols-[116px_minmax(0,1fr)_132px]">
				<div
					aria-hidden
					className="relative col-start-1 h-5 text-[11px] text-faint @xl:col-start-2"
				>
					{midnights.map((ts, i) => (
						<span
							key={ts}
							className={`absolute top-0 whitespace-nowrap pl-1.5 ${i % 2 ? "@max-xl:hidden" : ""} ${i === 6 ? "hidden" : ""}`}
							style={{ left: x(ts) }}
						>
							{weekday.format(ts)}
						</span>
					))}
				</div>
				<ul className="col-span-full grid grid-cols-subgrid">
					{rows.map(({ account, w }) => {
						const o = w.outlook;
						const reset = w.resetsAt ?? now;
						const end =
							o.kind === "early" ? o.at : o.kind === "out" ? now : reset;
						const cut = o.kind === "early" || o.kind === "out";
						const said =
							o.kind === "early"
								? t("stats.quota.runsOut", { at: hour.format(o.at) })
								: o.kind === "unsure"
									? t("stats.quota.weekUnsure")
									: t("stats.quota.resetAt", { at: hour.format(reset) });
						const level = levelOf(w);
						const tone = LEVEL_TEXT[level];
						return (
							<li
								key={`${account.key}:${w.key}`}
								className="col-span-full grid min-h-9 grid-cols-subgrid items-center gap-y-1 text-xs @max-xl:py-1.5"
							>
								<span className="min-w-0 leading-tight @max-xl:flex @max-xl:gap-1.5">
									<span className="block truncate text-fg">{account.name}</span>
									<span
										className="block truncate text-[11px] text-faint @max-xl:text-xs"
										title={account.who}
									>
										{[
											windowTitle(w, lang),
											rows.some(
												(r) =>
													r.account !== account &&
													r.account.name === account.name,
											) && account.who,
										]
											.filter(Boolean)
											.join(" · ")}
									</span>
									<span
										className={`ml-auto whitespace-nowrap pl-2 @xl:hidden ${tone}`}
									>
										{said}
									</span>
								</span>
								<span aria-hidden className="relative block h-9 @max-xl:h-4">
									{midnights.map((ts) => (
										<i
											key={ts}
											className="absolute inset-y-0 w-px bg-border"
											style={{ left: x(ts) }}
										/>
									))}
									<i className="absolute inset-y-0 left-0 w-px bg-border-strong" />
									<i
										className="stats-grow absolute top-1/2 h-3.5 min-w-0.5 -translate-y-1/2 rounded-[4px]"
										style={{
											left: 0,
											width: x(end),
											background:
												level === "ok" && o.kind === "unsure"
													? "var(--stats-bar-on)"
													: // 已经用完的没有实心段，露出的一点和斜纹同色
														LEVEL_BAR[level === "out" ? "low" : level],
										}}
									/>
									{cut && (
										<i
											className="stats-hatch absolute top-1/2 h-3.5 -translate-y-1/2 rounded-[4px]"
											style={{
												left: x(end),
												width: `calc(${x(reset)} - ${x(end)})`,
											}}
										/>
									)}
									{reset <= now + WEEK && (
										<i
											className="absolute top-1/2 size-2 -translate-x-1/2 -translate-y-1/2 rounded-full border-[1.5px] border-fg bg-[var(--stats-card)]"
											style={{ left: x(reset) }}
										/>
									)}
								</span>
								<span className={`truncate pl-3 @max-xl:hidden ${tone}`}>
									{said}
								</span>
							</li>
						);
					})}
				</ul>
			</div>
		</StatsCard>
	);
}

/** 算所有模型、还没重置的额度里最长的那个。 */
function longest(a: QuotaView, now: number): QuotaRow | undefined {
	return a.windows
		.filter((w) => w.ms && w.resetsAt && w.resetsAt > now && !w.scope)
		.toSorted((x, y) => (y.ms ?? 0) - (x.ms ?? 0))[0];
}

/** 从窗口开始到现在用在哪几条线程上。 */
function Spend({ a, now }: { a: QuotaView; now: number }): ReactNode {
	const { t, i18n } = useTranslation();
	const navigate = useNavigate();
	const w = longest(a, now);
	const from = (w?.resetsAt ?? 0) - (w?.ms ?? 0);
	const { data, isPending } = useUsageStats(
		{
			from,
			to: Math.ceil((now + 1) / 300_000) * 300_000,
			tz: browserTimeZone(),
			provider: a.provider,
			groupBy: "thread",
			tools: false,
		},
		true,
		{ keep: true, pollMs: 300_000 },
	);
	const total = data ? tokensOf(data.total) : 0;
	if (data && total === 0) return null;
	const top = (data?.groups ?? [])
		.filter((g) => g.key !== OTHER_KEY && tokensOf(g) > 0)
		.toSorted((x, y) => tokensOf(y) - tokensOf(x))
		.slice(0, 4);
	const day = new Intl.DateTimeFormat(i18n.language, {
		month: "numeric",
		day: "numeric",
	});
	return (
		<StatsCard
			testId="quota-spend"
			className="@3xl:only:col-span-2"
			title={
				<span className="flex items-center gap-1.5">
					<QuotaLogo logo={a.logo} size={14} />
					{t("stats.quota.spend", {
						name: a.name,
						v: spanText(w?.ms ?? 0, i18n.language),
					})}
				</span>
			}
			sub={
				<InfoTip label={t("stats.quota.spendTip")}>
					{t("stats.quota.spendHint")}
				</InfoTip>
			}
			action={
				total > 0 && (
					<span className="text-faint text-xs">
						{t("stats.quota.spendSince", {
							at: day.format(from),
							n: statCount(total),
						})}
					</span>
				)
			}
		>
			{isPending && <Skeleton variant="block" height={96} />}
			{top.map((g) => {
				const share = tokensOf(g) / total;
				const body = (
					<>
						<span className="truncate">{groupName("thread", g, t).name}</span>
						<span
							aria-hidden
							className="h-1 overflow-hidden rounded-full bg-[var(--stats-track)]"
						>
							<i
								className="block h-full rounded-full bg-[var(--viz-1)]"
								style={{ width: quotaPercent(share) }}
							/>
						</span>
						<span className="text-right font-medium">
							{quotaPercent(share)}
						</span>
					</>
				);
				const cls =
					"-mx-2 grid min-h-8 grid-cols-[minmax(0,1fr)_72px_38px] items-center gap-3 rounded-md px-2 text-left text-xs";
				return g.key ? (
					<button
						key={g.key}
						type="button"
						className={`${cls} hover:bg-hover`}
						onClick={() =>
							navigate(
								`/stats/usage?range=custom&from=${localDate(from)}&to=${localDate(now)}&metric=tokens&thread=${encodeURIComponent(g.key)}`,
							)
						}
					>
						{body}
					</button>
				) : (
					<div key="" className={cls}>
						{body}
					</div>
				);
			})}
		</StatsCard>
	);
}
