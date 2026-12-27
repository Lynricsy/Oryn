/**
 * 额度标签：每个订阅账号一张卡（每个额度用了多少、撑不撑得到重置），接下来 7 天的走向，花费提醒，以及各家这一期用在哪。
 * 推算规则见 quota.ts。
 */
import type { TFunction } from "i18next";
import { type ReactNode, useEffect, useState } from "react";
import { useTranslation } from "react-i18next";
import { Link, useNavigate } from "react-router";
import { useRefreshAntigravityQuota } from "../../../api/antigravity-queries";
import { useRefreshProviderLogins } from "../../../api/provider-login-queries";
import { type BudgetStatus, useUsageStats } from "../../../api/stats-queries";
import { formatRelative } from "../../../lib/format";
import { InfoTip } from "../../ui/InfoTip";
import { ModelLogo } from "../../ui/ModelLogo";
import { Button, ErrorText, IconButton, Menu } from "../../ui/primitives";
import { EmptyLine, LoadError, Skeleton } from "../../ui/QueryState";
import { Segmented } from "../../ui/Segmented";
import { BudgetCard, hasBudget } from "../BudgetCard";
import { groupName, OTHER_KEY, statCount, tokensOf } from "../format";
import { StatsCard } from "../StatsCard";
import { browserTimeZone, localDate } from "../statsParams";
import { elapsedOf, spanText, windowName } from "./quota";
import { type QuotaRow, type QuotaView, useQuota } from "./useQuota";

const DAY = 86_400_000;
const WEEK = 7 * DAY;

const SORTS = ["risk", "reset", "name"] as const;
type Sort = (typeof SORTS)[number];
const SHOWS = ["used", "left"] as const;
type Show = (typeof SHOWS)[number];

const pct = (v: number) => `${Math.round(Math.min(1, Math.max(0, v)) * 100)}%`;
const tight = (r: QuotaRow) =>
	r.outlook.kind === "early" || r.outlook.kind === "out";

export function QuotaTab({
	budget,
}: {
	budget: BudgetStatus | undefined;
}): ReactNode {
	const { t } = useTranslation();
	const { accounts, now, logins, agy } = useQuota();
	const [show, setShow] = useState<Show>("used");
	const [sort, setSort] = useState<Sort>("risk");
	const refreshLogins = useRefreshProviderLogins();
	const refreshAgy = useRefreshAntigravityQuota();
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
						busy={refreshLogins.isPending || refreshAgy.isPending}
						onClick={() => {
							refreshLogins.mutate();
							if (list.some((a) => a.provider === "antigravity"))
								refreshAgy.mutate();
						}}
					/>
				</div>
			)}
			<LoadError query={logins} />
			<LoadError query={agy} />
			<ErrorText error={refreshLogins.error ?? refreshAgy.error} />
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
							twin={list.some((b) => b !== a && b.provider === a.provider)}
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

function AccountCard({
	a,
	now,
	show,
	twin,
}: {
	a: QuotaView;
	now: number;
	show: Show;
	/** 同一家有几个账号：要写清是哪个 */
	twin: boolean;
}): ReactNode {
	const { t } = useTranslation();
	const scopes = [...new Set(a.windows.map((w) => w.scope))].sort((x, y) =>
		x === "" ? -1 : y === "" ? 1 : 0,
	);
	return (
		<section
			data-testid="quota-account"
			data-account={a.key}
			className="flex min-w-0 flex-col rounded-2xl bg-[var(--stats-card)] px-4 pt-3.5 pb-4"
		>
			<div className="mb-2 flex min-w-0 items-center gap-2 text-sm">
				<ModelLogo provider={a.logo} size={16} />
				<h2 className="shrink-0 font-semibold">{a.name}</h2>
				{a.plan && (
					<span className="min-w-0 truncate rounded-md bg-hover px-1.5 py-px font-medium text-[11px] text-muted">
						{a.plan}
					</span>
				)}
				{twin && (
					<span className="min-w-0 truncate text-faint text-xs">{a.who}</span>
				)}
				<span className="ml-auto shrink-0 text-faint text-xs">
					{a.at !== undefined &&
						(now - a.at < 60_000
							? t("stats.quota.fetchedNow")
							: t("stats.quota.fetched", { at: formatRelative(a.at, now) }))}
				</span>
			</div>
			{a.disabled ? (
				<p className="flex items-center gap-2 py-1 text-err text-xs">
					{t("stats.quota.relogin")}
					<Link
						to={a.settings}
						className="font-medium text-accent hover:underline"
					>
						{t("stats.quota.login")}
					</Link>
				</p>
			) : a.windows.length === 0 ? (
				<EmptyLine>{t("stats.quota.failed")}</EmptyLine>
			) : (
				scopes.map((scope) => (
					<div key={scope}>
						{(scopes.length > 1 || scope) && (
							<p className="mt-1.5 text-faint text-xs first:mt-0">
								{scope
									? t("stats.quota.only", { name: scope })
									: t("stats.quota.allModels")}
							</p>
						)}
						{a.windows
							.filter((w) => w.scope === scope)
							.map((w) => (
								<WindowRow key={w.key} w={w} at={a.at} now={now} show={show} />
							))}
					</div>
				))
			)}
			{a.error && (
				<p className="mt-2 break-words text-err text-xs">{a.error}</p>
			)}
		</section>
	);
}

function statusText(
	w: QuotaRow,
	now: number,
	lang: string,
	t: TFunction,
): string {
	const o = w.outlook;
	const left = w.resetsAt ? spanText(w.resetsAt - now, lang) : "";
	switch (o.kind) {
		case "early":
			return t("stats.quota.early", { v: spanText(o.at - now, lang) });
		case "out":
			return left
				? t("stats.quota.out", { v: left })
				: t("stats.quota.outNoReset");
		case "unsure":
			return t("stats.quota.unsure", { v: left });
		case "reset":
			return t("stats.quota.reset");
		default:
			return left
				? t("stats.quota.resets", { v: left })
				: t(
						w.used === undefined
							? "stats.quota.noReading"
							: "stats.quota.noReset",
					);
	}
}

/** 「450,000 / 500,000 credits」；看剩余时写剩下的。没有上限的只写已用。 */
function amountText({ amount: a }: QuotaRow, show: Show): string {
	if (!a) return "";
	const n = (v: number) =>
		v.toLocaleString(undefined, { maximumFractionDigits: 2 });
	const first =
		show === "left" && a.limit !== undefined
			? Math.max(0, a.limit - a.used)
			: a.used;
	return `${n(first)}${a.limit === undefined ? "" : ` / ${n(a.limit)}`} ${a.unit}`.trim();
}

function WindowRow({
	w,
	at,
	now,
	show,
}: {
	w: QuotaRow;
	at: number | undefined;
	now: number;
	show: Show;
}): ReactNode {
	const { t, i18n } = useTranslation();
	const past = w.outlook.kind === "reset";
	const used = past ? undefined : w.used;
	const elapsed = past ? undefined : elapsedOf(w, at);
	const flip = (v: number) => (show === "left" ? 1 - v : v);
	const value = used === undefined ? undefined : flip(Math.min(1, used));
	const amount = past ? "" : amountText(w, show);
	const bar =
		w.outlook.kind === "out"
			? "var(--bad)"
			: w.outlook.kind === "early"
				? "var(--caution)"
				: "var(--viz-1)";
	const said =
		value === undefined
			? t("stats.quota.noReading")
			: t(show === "left" ? "stats.quota.barLeft" : "stats.quota.barUsed", {
					v: pct(value),
				});
	return (
		<div
			data-quota-window
			data-outlook={w.outlook.kind}
			className="grid min-h-7 grid-cols-[64px_minmax(0,1fr)_38px] items-center gap-x-3 gap-y-0.5 text-xs @max-xl:py-1.5 @xl:grid-cols-[68px_minmax(0,1fr)_38px_172px]"
		>
			<span className="truncate text-muted">
				{windowName(w, i18n.language)}
			</span>
			<InfoTip
				label={`${windowName(w, i18n.language)} ${said}`}
				className="w-full"
				trigger={
					<span className="relative block h-1.5 w-full rounded-full bg-[var(--stats-track)]">
						{elapsed !== undefined && (
							<i
								className="absolute inset-y-0 left-0 rounded-full bg-[var(--stats-bar-on)] opacity-60 transition-[width] duration-300"
								style={{ width: pct(flip(elapsed)) }}
							/>
						)}
						{value !== undefined && (
							<i
								className="absolute inset-y-0 left-0 rounded-full transition-[width] duration-300"
								style={{ width: pct(value), background: bar }}
							/>
						)}
						{elapsed !== undefined && (
							<i
								className="absolute -inset-y-[3px] w-[3px] rounded-full bg-fg shadow-[0_0_0_1.5px_var(--stats-card)] transition-[left] duration-300"
								style={{ left: `calc(${pct(flip(elapsed))} - 1.5px)` }}
							/>
						)}
					</span>
				}
			>
				<p>
					{said}
					{amount && ` · ${amount}`}
				</p>
				{elapsed !== undefined && (
					<>
						<p>{t("stats.quota.barTime", { v: pct(elapsed) })}</p>
						<p className="mt-1.5 text-faint">{t("stats.quota.barHint")}</p>
					</>
				)}
			</InfoTip>
			<span className="text-right font-medium text-fg">
				{value === undefined ? "–" : pct(value)}
			</span>
			<span
				className={`truncate @max-xl:col-span-2 @max-xl:col-start-2 ${w.outlook.kind === "out" ? "text-err" : tight(w) ? "text-warn-ink" : "text-faint"}`}
			>
				{value === undefined && amount
					? amount
					: statusText(w, now, i18n.language, t)}
			</span>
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
						const tone =
							o.kind === "out"
								? "text-err"
								: o.kind === "early"
									? "text-warn-ink"
									: "text-faint";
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
											windowName(w, lang),
											w.scope,
											rows.some(
												(r) =>
													r.account !== account &&
													r.account.provider === account.provider,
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
											background: cut
												? "var(--caution)"
												: o.kind === "unsure"
													? "var(--stats-bar-on)"
													: "var(--viz-1)",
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
					<ModelLogo provider={a.logo} size={14} />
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
								style={{ width: pct(share) }}
							/>
						</span>
						<span className="text-right font-medium">{pct(share)}</span>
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
