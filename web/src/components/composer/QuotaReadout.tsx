import { memo, type ReactNode, useLayoutEffect } from "react";
import { useTranslation } from "react-i18next";
import { Link } from "react-router";
import { useRelayQuotaAfterReply } from "../../api/relay-quota-queries";
import { useThread } from "../../state/stores";
import { lastCredential, lastReply } from "../../state/transcript";
import {
	amountText,
	QuotaLogo,
	quotaPercent,
	ReadAt,
	StateBadge,
	statusText,
} from "../stats/quota/AccountCard";
import {
	barTitle,
	covers,
	LEVEL_BAR,
	levelOf,
	spanText,
} from "../stats/quota/quota";
import {
	Face,
	INK,
	noteShown,
	readoutLabel,
	useModelQuota,
} from "../stats/quota/ReadoutFace";
import { leadWindow, type Readout } from "../stats/quota/readout";
import { relayErrorName } from "../stats/quota/relay-error";
import { byRisk, type QuotaRow, type QuotaView } from "../stats/quota/useQuota";
import { CardScroll } from "../ui/CardScroll";
import { Badge } from "../ui/data";
import { useModelName } from "./ComposerMeta";
import { HoverReadout } from "./HoverReadout";

export const QuotaReadout = memo(function QuotaReadout({
	threadId,
	onOpen,
}: {
	threadId: string;
	/** 输入框收成一行时给：快用完才出现，点它展开输入框 */
	onOpen?: () => void;
}): ReactNode {
	const { t, i18n } = useTranslation();
	const { model: ref } = useModelName(threadId);
	const provider = ref?.provider ?? "";
	const model = ref?.id ?? "";
	// 换了账号要跟着变
	useThread(threadId, (s) => lastCredential(s.entries, provider));
	useRelayQuotaAfterReply(
		provider,
		useThread(threadId, (s) => lastReply(s.entries)?.entryId),
	);
	const { now, of } = useModelQuota(threadId);
	const { accounts, lastKey, readout: r } = of(provider, model);
	useLayoutEffect(() => {
		if (r?.kind === "window") noteShown(r.account.key, model, r.window.key);
	});
	if (!r) return null;
	const level = "level" in r ? r.level : "ok";
	if (onOpen && level === "ok") return null;

	const lang = i18n.language;
	const said = readoutLabel(r, now, lang, t);
	const face = <Face r={r} short={onOpen !== undefined} />;
	return onOpen ? (
		<button
			type="button"
			data-testid="quota-line"
			data-level={level}
			aria-label={said.join("，")}
			className="tap inline-flex h-8 shrink-0 items-center gap-1.5 px-1.5 text-2xs text-muted tabular-nums"
			onClick={onOpen}
		>
			{face}
		</button>
	) : (
		<HoverReadout
			testId="quota-readout"
			align="end"
			// 数字密，底下的字透上来会看串：底做实
			cardClass="[--glass:var(--panel)] [[data-theme=dark]_&]:[--glass:var(--raised)] before:backdrop-filter-none"
			label={`${said.join("，")}，${t("quotaBar.more")}`}
			card={
				<Panel
					r={r}
					accounts={accounts}
					model={model}
					now={now}
					last={lastKey}
				/>
			}
		>
			{face}
		</HoverReadout>
	);
});

/** 点开看的：底部正在写的那个窗口用大字，其余窗口小一号排在后面，管不到当前模型的变淡。 */
function Panel({
	r,
	accounts,
	model,
	now,
	last,
}: {
	r: Readout;
	accounts: QuotaView[];
	model: string;
	now: number;
	last?: string;
}): ReactNode {
	const { t } = useTranslation();
	const many = accounts.length > 1;
	// 知道在用哪个的，那个排第一
	const using = r.kind === "window" ? r.account : undefined;
	const list = byRisk(accounts, model);
	return (
		<div className="stats-viz flex min-h-0 flex-col text-xs">
			{r.kind === "accounts" && (
				<p className="mb-2.5 font-medium text-fg">{t("quotaBar.unknown")}</p>
			)}
			{/* 账号多时只滚这一段 */}
			<CardScroll inset className="divide-y divide-border">
				{(using ? [using, ...list.filter((a) => a !== using)] : list).map(
					(a) => (
						<section key={a.key} className="py-3 first:pt-0">
							<div className="flex min-w-0 items-center gap-1.5">
								<QuotaLogo logo={a.logo} size={14} />
								{/* 对方自己起的名字可能很长 */}
								<span
									className={`font-medium text-fg ${a.logo ? "shrink-0" : "min-w-0 truncate"}`}
								>
									{a.name}
								</span>
								{a.plan && !a.stale && !a.disabled && <Badge>{a.plan}</Badge>}
								{many && a.key === last && <Badge>{t("quotaBar.last")}</Badge>}
								<StateBadge a={a} />
								<span className="ml-auto shrink-0 pl-1 text-2xs text-faint">
									<ReadAt a={a} now={now} />
								</span>
							</div>
							{many && a.who && (
								<p className="mt-0.5 truncate pl-5 text-2xs text-faint">
									{a.who}
								</p>
							)}
							{a.lost && (
								<p className="mt-1.5 text-muted">{relayErrorName(a.lost, t)}</p>
							)}
							{!a.disabled && !a.lost && (
								<Windows
									a={a}
									model={model}
									now={now}
									lead={
										r.kind === "window" && r.account.key === a.key
											? r.window
											: leadWindow(a, model)
									}
									big={!many}
								/>
							)}
						</section>
					),
				)}
			</CardScroll>
			<Link
				to="/stats/quota"
				className="tap block shrink-0 pt-2 text-center font-medium text-muted hover:text-fg"
			>
				{t("quotaBar.page")}
			</Link>
		</div>
	);
}

function Windows({
	a,
	model,
	now,
	lead,
	big,
}: {
	a: QuotaView;
	model: string;
	now: number;
	lead: QuotaRow | undefined;
	big: boolean;
}): ReactNode {
	const { t, i18n } = useTranslation();
	const lang = i18n.language;
	const title = (w: QuotaRow) => barTitle(w, a.windows, lang, true);
	const bar = (w: QuotaRow, thick: string) => (
		<span
			className={`${thick} overflow-hidden rounded-full bg-[var(--stats-track)]`}
		>
			<i
				className="block h-full rounded-full"
				style={{
					width: quotaPercent(w.outlook.kind === "reset" ? 0 : (w.used ?? 0)),
					background: LEVEL_BAR[levelOf(w)],
				}}
			/>
		</span>
	);
	/** 100% 和红色已经说了用完，这里只写几点恢复 */
	const status = (w: QuotaRow) =>
		w.outlook.kind === "out" && w.resetsAt
			? t("stats.quota.resets", { v: spanText(w.resetsAt - now, lang) })
			: statusText(w, now, lang, t);
	const value = (w: QuotaRow) =>
		w.outlook.kind === "reset" || w.used === undefined
			? "–"
			: quotaPercent(w.used);
	return (
		<div className={a.stale ? "opacity-60" : ""}>
			{lead && (
				<div className="mt-1.5">
					<p className="flex flex-wrap items-baseline gap-x-2">
						<span
							className={`shrink-0 font-semibold text-fg ${big ? "text-xl" : "text-sm"}`}
						>
							{lead.used === undefined
								? amountText(lead, "used") || "–"
								: t("quotaBar.used", { v: value(lead) })}
						</span>
						<span className="min-w-0 truncate text-muted">{title(lead)}</span>
						<span
							className={`ml-auto shrink-0 text-2xs ${INK[levelOf(lead)] || "text-faint"}`}
						>
							{status(lead)}
						</span>
					</p>
					{lead.used !== undefined && (
						<span className="mt-1.5 block">{bar(lead, "block h-1.5")}</span>
					)}
				</div>
			)}
			<div className="mt-2 grid grid-cols-[fit-content(8rem)_minmax(32px,1fr)_auto_auto] items-center gap-x-2.5 gap-y-1.5 empty:hidden">
				{a.windows
					.filter((w) => w !== lead)
					.map((w) => (
						<div
							key={w.key}
							className={`contents ${covers(w, model) ? "text-muted" : "text-ghost"}`}
						>
							<span className="truncate" title={title(w)}>
								{title(w)}
							</span>
							{bar(w, "h-1")}
							<span className="text-right">{value(w)}</span>
							<span className="text-2xs text-faint">{status(w)}</span>
						</div>
					))}
			</div>
		</div>
	);
}
