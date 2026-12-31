/** 一个订阅账号的额度卡，直接登录的和反代读来的同一个样子。推算规则见 quota.ts。 */
import type { TFunction } from "i18next";
import type { ReactNode } from "react";
import { useTranslation } from "react-i18next";
import { Link } from "react-router";
import { formatRelative } from "../../../lib/format";
import { Badge } from "../../ui/data";
import { InfoTip } from "../../ui/InfoTip";
import { Icon } from "../../ui/icons";
import { ModelLogo } from "../../ui/ModelLogo";
import { EmptyLine } from "../../ui/QueryState";
import {
	elapsedOf,
	LEVEL_BAR,
	LEVEL_TEXT,
	levelOf,
	spanText,
	windowTitle,
} from "./quota";
import { relayErrorName } from "./relay-error";
import type { QuotaRow, QuotaView } from "./useQuota";

export type Show = "used" | "left";

export const quotaPercent = (v: number): string =>
	`${Math.round(Math.min(1, Math.max(0, v)) * 100)}%`;

/** 账号的品牌标志；反代没说是哪家的用中性的电池。 */
export function QuotaLogo({
	logo,
	size,
}: {
	logo: string;
	size: number;
}): ReactNode {
	return logo ? (
		<ModelLogo provider={logo} size={size} />
	) : (
		<Icon name="battery" size={size} aria-hidden className="shrink-0" />
	);
}

/** 窗口名、条、百分比三列；条至少留 5rem，名字再长也看得出多少 */
export const QUOTA_COLUMNS =
	"grid grid-cols-[fit-content(9.5rem)_minmax(5rem,1fr)_38px] gap-x-3";

/** 读不到新数、登录失效时的标签。 */
export function StateBadge({ a }: { a: QuotaView }): ReactNode {
	const { t } = useTranslation();
	if (a.disabled) return <Badge tone="err">{t("stats.quota.relogin")}</Badge>;
	return a.stale ? <Badge tone="warn">{t("stats.quota.stale")}</Badge> : null;
}

/** 什么时候读到的；登录失效、密钥不能用的给下一步。 */
export function ReadAt({ a, now }: { a: QuotaView; now: number }): ReactNode {
	const { t } = useTranslation();
	if (a.disabled || a.lost)
		return a.settings === "" ? null : (
			<Link
				to={a.settings}
				className="tap font-medium text-accent text-xs hover:underline"
			>
				{t(a.relay ? "stats.quota.openSettings" : "stats.quota.login")}
			</Link>
		);
	if (a.at === undefined) return null;
	const fresh = now - a.at < 60_000;
	if (a.stale)
		return fresh
			? null
			: t("stats.quota.lastRead", { at: formatRelative(a.at, now) });
	return fresh
		? t("stats.quota.fetchedNow")
		: t("stats.quota.fetched", { at: formatRelative(a.at, now) });
}

/** 一个账号的额度：每个窗口用了多少、撑不撑得到重置。额度页与设置里的额度弹窗共用。 */
export function AccountCard({
	a,
	now,
	show,
	twin,
	note,
	aligned = false,
}: {
	a: QuotaView;
	now: number;
	show: Show;
	/** 同一家有几个账号：要写清是哪个 */
	twin: boolean;
	/** 标题下面的一句话 */
	note?: string;
	/** 几个账号的条左边对齐成一条线：放在 `QUOTA_COLUMNS` 的栅格里，不自带底色 */
	aligned?: boolean;
}): ReactNode {
	const { t } = useTranslation();
	// 算所有模型的在前，只算某个模型的在后
	const windows = a.windows.toSorted(
		(x, y) => Number(x.scope !== "") - Number(y.scope !== ""),
	);
	return (
		<section
			data-testid="quota-account"
			data-account={a.key}
			className={
				aligned
					? "col-span-full grid min-w-0 grid-cols-subgrid *:col-span-full"
					: "@container flex min-w-0 flex-col rounded-2xl bg-[var(--stats-card)] px-4 pt-3.5 pb-4"
			}
		>
			<div className="mb-2 flex min-w-0 items-center gap-x-2 gap-y-0.5 text-sm @max-sm:flex-wrap">
				<QuotaLogo logo={a.logo} size={16} />
				{/* 对方自己起的名字可能很长 */}
				<h2
					className={`font-semibold ${a.logo ? "shrink-0" : "min-w-0 truncate"}`}
				>
					{a.name}
				</h2>
				{a.plan && (
					<span className="min-w-0 truncate rounded-md bg-hover px-1.5 py-px font-medium text-[11px] text-muted">
						{a.plan}
					</span>
				)}
				<StateBadge a={a} />
				{twin && a.who && (
					<span className="min-w-0 truncate text-faint text-xs @max-sm:order-last @max-sm:basis-full @max-sm:pl-6">
						{a.who}
					</span>
				)}
				<span className="ml-auto shrink-0 text-faint text-xs">
					<ReadAt a={a} now={now} />
				</span>
			</div>
			{note && <p className="-mt-1.5 mb-1.5 text-faint text-xs">{note}</p>}
			{a.disabled ? null : a.lost ? (
				<p className="text-muted text-xs">{relayErrorName(a.lost, t)}</p>
			) : a.windows.length === 0 ? (
				<EmptyLine>{t("stats.quota.failed")}</EmptyLine>
			) : (
				<div
					className={`${a.stale ? "opacity-60" : ""} ${
						aligned
							? "grid grid-cols-subgrid"
							: `${QUOTA_COLUMNS} @min-[25rem]:grid-cols-[fit-content(9.5rem)_minmax(5rem,1fr)_38px_auto]`
					}`}
				>
					{windows.map((w) => (
						<WindowRow
							key={w.key}
							w={w}
							at={a.at}
							now={now}
							show={show}
							stacked={aligned}
						/>
					))}
				</div>
			)}
			{a.error && (
				<p className="mt-2 break-words text-err text-xs">{a.error}</p>
			)}
		</section>
	);
}

export function statusText(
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
export function amountText({ amount: a }: QuotaRow, show: Show): string {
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
	stacked,
}: {
	w: QuotaRow;
	at: number | undefined;
	now: number;
	show: Show;
	/** 重置时间总写在条下面；否则卡片够宽时写在同一行 */
	stacked: boolean;
}): ReactNode {
	const { t, i18n } = useTranslation();
	const past = w.outlook.kind === "reset";
	const used = past ? undefined : w.used;
	const elapsed = past ? undefined : elapsedOf(w, at);
	const flip = (v: number) => (show === "left" ? 1 - v : v);
	const value = used === undefined ? undefined : flip(Math.min(1, used));
	const amount = past ? "" : amountText(w, show);
	const level = levelOf(w);
	const title = windowTitle(w, i18n.language);
	const said =
		value === undefined
			? t("stats.quota.noReading")
			: t(show === "left" ? "stats.quota.barLeft" : "stats.quota.barUsed", {
					v: quotaPercent(value),
				});
	return (
		<div
			data-quota-window
			data-outlook={w.outlook.kind}
			className={`col-span-full grid min-h-7 grid-cols-subgrid items-center gap-y-0.5 text-xs ${stacked ? "py-1.5" : "@max-[25rem]:py-1.5"}`}
		>
			<span className="truncate text-muted" title={title}>
				{title}
			</span>
			<InfoTip
				label={`${title} ${said}${level === "low" ? `，${t("stats.quota.low")}` : ""}`}
				className="w-full"
				trigger={
					<span className="relative block h-1.5 w-full rounded-full bg-[var(--stats-track)]">
						{elapsed !== undefined && (
							<i
								className="absolute inset-y-0 left-0 rounded-full bg-[var(--stats-bar-on)] opacity-60 transition-[width] duration-300"
								style={{ width: quotaPercent(flip(elapsed)) }}
							/>
						)}
						{value !== undefined && (
							<i
								className="absolute inset-y-0 left-0 rounded-full transition-[width,background-color] duration-300"
								style={{
									width: quotaPercent(value),
									background: LEVEL_BAR[level],
								}}
							/>
						)}
						{elapsed !== undefined && (
							<i
								className="absolute -inset-y-[3px] w-[3px] rounded-full bg-fg shadow-[0_0_0_1.5px_var(--stats-card)] transition-[left] duration-300"
								style={{ left: `calc(${quotaPercent(flip(elapsed))} - 1.5px)` }}
							/>
						)}
					</span>
				}
			>
				<p>
					{said}
					{amount && ` · ${amount}`}
				</p>
				{w.outlook.kind === "unsure" && <p>{t("stats.quota.unsure")}</p>}
				{elapsed !== undefined && (
					<>
						<p>{t("stats.quota.barTime", { v: quotaPercent(elapsed) })}</p>
						<p className="mt-1.5 text-faint">{t("stats.quota.barHint")}</p>
					</>
				)}
			</InfoTip>
			<span className="text-right font-medium text-fg">
				{value === undefined ? "–" : quotaPercent(value)}
			</span>
			<span
				className={`truncate ${stacked ? "col-span-2 col-start-2" : "@max-[25rem]:col-span-2 @max-[25rem]:col-start-2"} ${LEVEL_TEXT[level]}`}
			>
				{value === undefined && amount
					? amount
					: statusText(w, now, i18n.language, t)}
			</span>
		</div>
	);
}
