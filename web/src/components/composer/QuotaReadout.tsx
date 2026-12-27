/**
 * 页脚的额度：窗口名、一小段横条、已用多少。快用完、用完了还是同一个版式，只有颜色变；不知道在用哪个账号时没有一个准数，
 * 写「额度 2 个账号」。写哪个窗口、什么时候变色见 stats/quota 的 readout.ts 与 quota.ts。
 */
import type { TFunction } from "i18next";
import { memo, type ReactNode, useLayoutEffect, useMemo, useRef } from "react";
import { useTranslation } from "react-i18next";
import { Link } from "react-router";
import { useModelCatalog } from "../../api/model-catalog-queries";
import { useRelayQuotaAfterReply } from "../../api/relay-quota-queries";
import { formatRelative } from "../../lib/format";
import { reducedMotion } from "../../lib/motion";
import { useThread } from "../../state/stores";
import { lastCredential, lastReply } from "../../state/transcript";
import {
	amountText,
	QuotaLogo,
	quotaPercent,
	statusText,
} from "../stats/quota/AccountCard";
import {
	barTitle,
	covers,
	LEVEL_BAR,
	type Level,
	levelOf,
	spanText,
} from "../stats/quota/quota";
import { leadWindow, type Readout, readoutOf } from "../stats/quota/readout";
import { bindingCovers, bindingOf, providerModels } from "../stats/quota/relay";
import {
	type QuotaRow,
	type QuotaView,
	useQuota,
} from "../stats/quota/useQuota";
import { Badge } from "../ui/data";
import { useModelName } from "./ComposerMeta";
import { HoverReadout } from "./HoverReadout";

const INK: Record<Level, string> = {
	ok: "",
	low: "text-warn-ink",
	out: "text-err",
};
/** 平时是灰的，不抢眼 */
const BAR: Record<Level, string> = { ...LEVEL_BAR, ok: "var(--text-faint)" };

/** 名字最宽约几个汉字；放不下时用短的那个 */
const LONG = 7;
const SHORT = 4.6;

/** 按大致宽度截短：省略号紧跟着字，不留半个字的空 */
export function clip(name: string, max: number): string {
	const width = (c: string) => (/[\u2e80-\uffff]/.test(c) ? 1 : 0.56);
	const chars = [...name];
	let used = 0;
	for (let i = 0; i < chars.length; i++) {
		used += width(chars[i] ?? "");
		if (used > max)
			return `${chars
				.slice(0, Math.max(1, i - 1))
				.join("")
				.trimEnd()}…`;
	}
	return name;
}

/** 管得到当前模型的账号，和上一条回复用的是哪个。 */
function useModelQuota(threadId: string) {
	const { model } = useModelName(threadId);
	const provider = model?.provider ?? "";
	const id = model?.id ?? "";
	const { every, now, logins, relays } = useQuota();
	const catalog = useModelCatalog();
	const last = useThread(threadId, (s) => lastCredential(s.entries, provider));
	useRelayQuotaAfterReply(
		provider,
		useThread(threadId, (s) => lastReply(s.entries)?.entryId),
	);
	const relay = relays.data?.providers.find((p) => p.provider === provider);
	const bound = useMemo(() => {
		if (!relay) return undefined;
		const models = providerModels(catalog.data?.models ?? [], provider);
		return new Set(
			relay.reading.accounts
				.filter((a) => bindingCovers(bindingOf(relay, a, models).list, id))
				.map((a) => a.key),
		);
	}, [relay, catalog.data, provider, id]);
	// models.yml 里写了同名的供应商时，请求走的是主人写的地址，不是登录的账号
	const shadowed =
		relay !== undefined ||
		logins.data?.providers.find((p) => p.provider === provider)?.shadowed;
	const accounts = (every ?? []).filter((a) =>
		a.relay
			? a.relay.provider === provider && bound?.has(a.relay.key)
			: !shadowed && a.provider === provider,
	);
	return {
		now,
		model: id,
		// 有一个读得到，其余没读到的也要算上：下一条可能就是它。都没有额度的不写
		accounts: accounts.some((a) => a.windows.length > 0) ? accounts : [],
		lastKey: last === undefined ? undefined : `${provider}:${last}`,
	};
}

export const QuotaReadout = memo(function QuotaReadout({
	threadId,
	onOpen,
}: {
	threadId: string;
	/** 输入框收成一行时给：快用完才出现，点它展开输入框 */
	onOpen?: () => void;
}): ReactNode {
	const { t, i18n } = useTranslation();
	const { accounts, model, now, lastKey } = useModelQuota(threadId);
	// 正在写的是哪个窗口：平时两个差不多时不来回换。只影响显示，渲染时读写同一个值也收敛
	const shown = useRef<{ account: string; window: string } | null>(null);
	const single = accounts.length === 1 ? accounts[0]?.key : lastKey;
	const r = readoutOf(
		accounts,
		model,
		lastKey,
		shown.current?.account === single ? shown.current?.window : undefined,
	);
	const next =
		r?.kind === "window"
			? { account: r.account.key, window: r.window.key }
			: null;
	useLayoutEffect(() => {
		shown.current = next;
	});
	if (!r) return null;
	const level = r.kind === "unread" ? "ok" : r.level;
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

/** 读屏念的：「7天额度已用 88%」「快用完」「约 21 分钟后用完」。颜色说的事这里都有字。 */
function readoutLabel(
	r: Readout,
	now: number,
	lang: string,
	t: TFunction,
): string[] {
	if (r.kind === "unread") return [t("quotaBar.said.unread")];
	if (r.kind === "accounts")
		return [
			t("quotaBar.said.accounts", { n: r.count }),
			...(r.level === "low" ? [t("quotaBar.allLow")] : []),
			...(r.level === "out" ? [t("quotaBar.allOut")] : []),
		];
	const { window: w } = r;
	const name = barTitle(w, r.account.windows, lang, true);
	if (w.outlook.kind === "reset") return [t("quotaBar.said.reset", { name })];
	const head =
		w.used === undefined
			? t("quotaBar.said.amount", { name, v: amountText(w, "used") })
			: t("quotaBar.said.used", {
					name,
					v: r.level === "out" ? "100%" : quotaPercent(w.used),
				});
	const status = statusText(w, now, lang, t);
	return [
		head,
		...(r.level === "low" ? [t("quotaBar.low")] : []),
		...(r.level === "out" && !status.startsWith(t("quotaBar.out"))
			? [t("quotaBar.out")]
			: []),
		status,
	];
}

function Face({ r, short }: { r: Readout; short: boolean }): ReactNode {
	const { t, i18n } = useTranslation();
	if (r.kind === "unread")
		return (
			<Swap id="unread">
				<span>{t("quotaBar.name")}</span> <span>{t("quotaBar.unread")}</span>
			</Swap>
		);
	if (r.kind === "accounts")
		return (
			<Swap id="accounts">
				<span className={`transition-colors duration-300 ${INK[r.level]}`}>
					{t("quotaBar.name")} {t("quotaBar.accounts", { n: r.count })}
				</span>
			</Swap>
		);
	const { window: w, level } = r;
	if (w.outlook.kind === "reset")
		return (
			<Swap id="reset">
				{t("quotaBar.name")} {t("quotaBar.reset")}
			</Swap>
		);
	const full =
		barTitle(w, r.account.windows, i18n.language) || t("quotaBar.name");
	const long = clip(full, short ? SHORT : LONG);
	const tight = clip(full, SHORT);
	const used = level === "out" ? 1 : w.used;
	return (
		<>
			<Swap id={`${r.account.key}/${w.key}`}>
				{long === tight ? (
					long
				) : (
					<>
						<span data-yield="name">{long}</span>
						<span data-yield="short-name">{tight}</span>
					</>
				)}
			</Swap>
			{used === undefined ? (
				<span>{amountText(w, "used")}</span>
			) : (
				<>
					<span
						data-testid="quota-bar"
						data-yield="bar"
						className="h-1 w-7 shrink-0 overflow-hidden rounded-full bg-border-strong"
					>
						<i
							className="block h-full rounded-full transition-[width,background-color] duration-300 ease-out"
							style={{
								width: `${Math.min(100, Math.max(8, used * 100))}%`,
								background: BAR[level],
							}}
						/>
					</span>
					<span className={`transition-colors duration-300 ${INK[level]}`}>
						{quotaPercent(used)}
					</span>
				</>
			)}
		</>
	);
}

/** 内容换了（`id` 变）时旧的淡出、新的同时淡入，右边对齐，宽度平滑过去；内容没换只是数变了就直接变。 */
function Swap({
	id,
	children,
}: {
	id: string;
	children: ReactNode;
}): ReactNode {
	const box = useRef<HTMLSpanElement>(null);
	const last = useRef<{ id: string; copy: HTMLElement; width: number } | null>(
		null,
	);
	useLayoutEffect(() => {
		const el = box.current;
		const now = el?.firstElementChild;
		if (!el || !(now instanceof HTMLElement)) return;
		const was = last.current;
		const width = now.getBoundingClientRect().width;
		if (was && was.id !== id && !reducedMotion() && "animate" in el) {
			const timing = { duration: 200, easing: "ease-out" };
			const old = was.copy;
			old.className = "absolute inset-y-0 right-0 whitespace-nowrap";
			old.ariaHidden = "true";
			el.append(old);
			const gone = old.animate([{ opacity: 1 }, { opacity: 0 }], timing);
			gone.onfinish = gone.oncancel = () => old.remove();
			now.animate([{ opacity: 0 }, { opacity: 1 }], timing);
			el.animate(
				[{ width: `${was.width}px` }, { width: `${width}px` }],
				timing,
			);
		}
		last.current = { id, copy: now.cloneNode(true) as HTMLElement, width };
	});
	return (
		<span
			ref={box}
			data-swap={id}
			className="relative inline-flex shrink-0 justify-end"
		>
			<span className="shrink-0 whitespace-nowrap">{children}</span>
		</span>
	);
}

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
	return (
		<div className="stats-viz flex min-h-0 flex-col text-xs">
			{r.kind === "accounts" && (
				<p className="mb-2.5 font-medium text-fg">{t("quotaBar.unknown")}</p>
			)}
			{/* 账号多时只滚这一段 */}
			<div
				data-testid="quota-accounts"
				className="-mr-3 min-h-0 divide-y divide-border overflow-y-auto overscroll-contain pr-3"
			>
				{accounts.map((a) => (
					<section key={a.key} className="py-3 first:pt-0">
						<div className="flex min-w-0 items-center gap-1.5">
							<QuotaLogo logo={a.logo} size={14} />
							<span className="min-w-0 truncate font-medium text-fg">
								{a.name}
							</span>
							{a.plan && <Badge>{a.plan}</Badge>}
							{many && a.key === last && <Badge>{t("quotaBar.last")}</Badge>}
							{a.stale && !a.disabled && (
								<Badge tone="warn">{t("stats.quota.stale")}</Badge>
							)}
							{a.at !== undefined && (
								<span className="ml-auto shrink-0 pl-1 text-2xs text-faint">
									{now - a.at < 60_000
										? t("stats.quota.fetchedNow")
										: t("stats.quota.fetched", {
												at: formatRelative(a.at, now),
											})}
								</span>
							)}
						</div>
						{many && a.who && (
							<p className="mt-0.5 truncate pl-5 text-2xs text-faint">
								{a.who}
							</p>
						)}
						{a.disabled ? (
							<p className="mt-1.5 flex gap-2 text-err">
								{t("stats.quota.relogin")}
								<Link
									to={a.settings}
									className="font-medium text-accent hover:underline"
								>
									{t(
										a.relay ? "stats.quota.openSettings" : "stats.quota.login",
									)}
								</Link>
							</p>
						) : (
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
				))}
			</div>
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
							{/* 100% 和红色已经说了用完，这里只写几点恢复 */}
							{lead.outlook.kind === "out" && lead.resetsAt
								? t("stats.quota.resets", {
										v: spanText(lead.resetsAt - now, lang),
									})
								: statusText(lead, now, lang, t)}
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
							className={`contents ${covers(w.scope, model) ? "text-muted" : "text-ghost"}`}
						>
							<span className="truncate" title={title(w)}>
								{title(w)}
							</span>
							{bar(w, "h-1")}
							<span className="text-right">{value(w)}</span>
							<span className="text-2xs text-faint">
								{statusText(w, now, lang, t)}
							</span>
						</div>
					))}
			</div>
		</div>
	);
}
