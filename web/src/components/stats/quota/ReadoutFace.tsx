/**
 * 一个模型的额度读数怎么写：输入框底部、选模型两处同一个样子。写哪个窗口、什么时候变色见 readout.ts 与 quota.ts。
 */
import type { TFunction } from "i18next";
import { type ReactNode, useLayoutEffect, useRef } from "react";
import { useTranslation } from "react-i18next";
import { formatRelative } from "../../../lib/format";
import { reducedMotion } from "../../../lib/motion";
import { getThreadStore } from "../../../state/stores";
import { lastCredential } from "../../../state/transcript";
import { amountText, quotaPercent, statusText } from "./AccountCard";
import { barTitle, LEVEL_BAR, type Level } from "./quota";
import { type Readout, readoutOf } from "./readout";
import { relayErrorName } from "./relay-error";
import { type QuotaView, useQuota } from "./useQuota";

export const INK: Record<Level, string> = {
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

/** 底部那行现在写的是哪个窗口（按账号和模型）。平时两个差不多时不来回换，别处写同一个模型时也跟着它。 */
const shown = new Map<string, string>();
const shownKey = (account: string, model: string) => `${account}\n${model}`;
export const noteShown = (account: string, model: string, window: string) =>
	shown.set(shownKey(account, model), window);

export interface ModelReadout {
	/** 管得到它的账号 */
	accounts: QuotaView[];
	/** 这条对话上一条回复用的账号 */
	lastKey?: string;
	readout?: Readout;
}

export interface ModelQuota {
	now: number;
	of: (provider: string, id: string) => ModelReadout;
}

/** 一个模型该写哪份额度、哪个窗口：底部那行、选模型都从这里取。`threadId` 是所在的对话，新对话没有。 */
export function useModelQuota(threadId?: string): ModelQuota {
	const { every, now, logins, relays } = useQuota();
	return {
		now,
		of: (provider, id) => {
			// models.yml 里写了同名的供应商时，请求走的是主人写的地址，不是登录的账号
			const shadowed =
				relays.data?.providers.some((p) => p.provider === provider) ||
				logins.data?.providers.find((p) => p.provider === provider)?.shadowed;
			const found = (every ?? []).filter((a) =>
				a.relay
					? a.relay.provider === provider && a.relay.models.includes(id)
					: !shadowed && a.provider === provider,
			);
			// 有一个读得到，其余没读到的也要算上：下一条可能就是它。从来没读到过的不写
			const accounts = found.some(
				(a) => a.windows.length > 0 || a.disabled || a.lost,
			)
				? found
				: [];
			const last =
				threadId === undefined || accounts.length === 0
					? undefined
					: lastCredential(
							getThreadStore(threadId).getState().entries,
							provider,
						);
			const lastKey = last === undefined ? undefined : `${provider}:${last}`;
			const known = accounts.length === 1 ? accounts[0]?.key : lastKey;
			return {
				accounts,
				lastKey,
				readout: readoutOf(
					accounts,
					id,
					lastKey,
					known === undefined ? undefined : shown.get(shownKey(known, id)),
				),
			};
		},
	};
}

/** 读屏念的：「7天额度已用 88%」「快用完」「约 21 分钟后用完」。颜色说的事这里都有字。 */
export function readoutLabel(
	r: Readout,
	now: number,
	lang: string,
	t: TFunction,
): string[] {
	if (r.kind === "expired") return [t("quotaBar.said.expired")];
	if (r.kind === "unread" && r.lost)
		return [t("quotaBar.said.lost"), relayErrorName(r.lost, t)];
	if (r.kind === "unread")
		return [
			t("quotaBar.said.unread"),
			...(r.at === undefined || now - r.at < 60_000
				? []
				: [t("quotaBar.said.lastRead", { at: formatRelative(r.at, now) })]),
		];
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

export function Face({
	r,
	short = false,
}: {
	r: Readout;
	short?: boolean;
}): ReactNode {
	const { t, i18n } = useTranslation();
	if (r.kind === "unread")
		return (
			<Swap id="unread">
				<span>{t("quotaBar.name")}</span> <span>{t("quotaBar.unread")}</span>
			</Swap>
		);
	if (r.kind === "expired")
		return (
			<Swap id="expired">
				<span className={INK.out}>
					{t("quotaBar.name")} {t("stats.quota.relogin")}
				</span>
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
