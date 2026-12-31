/**
 * 订阅额度的归一与推算。各家报告里的「已用」是读取那一刻的数，所以推算以读取时刻为准：
 * 从窗口开始到读取时的平均速度，用到 100% 的时刻早于重置就是「会提前用完」。说不准的情况单独给出，不编日期。
 */

import type { AntigravityStatus } from "../../../api/antigravity-queries";
import type { Schemas } from "../../../api/client";
import type { RelayFailure } from "./relay-error";

const HOUR = 3_600_000;
const DAY = 24 * HOUR;

export interface QuotaWindow {
	key: string;
	/** 窗口时长；供应商没有给时省略 */
	ms?: number;
	/** 没有时长时的名字（供应商自己的叫法） */
	label: string;
	/** 供应商自己起的名字比时长更说明问题（不认识的厂家的「Tokens」「Credits」） */
	named?: boolean;
	/** 只算某个模型的额度（「Opus」）；空为所有模型 */
	scope: string;
	/** 只算某些模型的窗口管哪些模型 id */
	models?: string[];
	/** 0–1；没有读数时省略 */
	used?: number;
	resetsAt?: number;
	/** 供应商自己的判断；用到 100% 仍可用、没到 100% 已拒绝的都有，以它为准 */
	status?: string;
	/** 按点数、金额计的原始数；百分比的不带 */
	amount?: { used: number; limit?: number; unit: string };
}

export interface QuotaAccount {
	key: string;
	provider: string;
	name: string;
	/** 品牌标志用的供应商名 */
	logo: string;
	/** 同一家有几个账号时用来区分 */
	who: string;
	plan?: string;
	/** 读数的时刻 */
	at?: number;
	/** 登录已失效，要重新登录 */
	disabled: boolean;
	/** 最近一次读取失败的原因 */
	error?: string;
	/** Oryn 里这家的用量全部走这个账号，可以拿账本对上（同一家只有一个账号，且没有被 models.yml 里的同名配置顶掉） */
	sole: boolean;
	windows: QuotaWindow[];
	settings: string;
	/** 没读到新数，windows 是上次的：照样显示，但不再推算 */
	stale?: boolean;
	/** 令牌或密钥不能用了，只剩名字，windows 是空的：写原因，不能当成没用过 */
	lost?: RelayFailure;
	/** 从反代读到的：models.yml 里的供应商，和这份额度给它的哪些模型用 */
	relay?: { provider: string; models: string[] };
}

const NAMES: Record<string, [name: string, logo: string]> = {
	anthropic: ["Claude Code", "anthropic"],
	"openai-codex": ["Codex", "openai"],
	stencil: ["Stencil", "stencil"],
};

/** 「5h」「7d」→ 毫秒；认不出时 undefined */
export function spanOf(window: string | undefined): number | undefined {
	const m = /^(\d+)\s*([hd])/i.exec(window ?? "");
	return m
		? Number(m[1]) * (m[2]?.toLowerCase() === "d" ? DAY : HOUR)
		: undefined;
}

/** 窗口管不管某个模型。只算某些模型的，管哪些由控制面判断（internal/quota），这里只查。 */
export const covers = (
	w: Pick<QuotaWindow, "scope" | "models">,
	model: string,
): boolean => w.scope === "" || Boolean(w.models?.includes(model));

export function quotaAccounts(
	logins: Schemas["ProviderLoginList"] | undefined,
	agy: AntigravityStatus | undefined,
): QuotaAccount[] {
	const out: QuotaAccount[] = [];
	for (const p of logins?.providers ?? []) {
		const [name, logo] = NAMES[p.provider] ?? [p.provider, p.provider];
		const live = p.accounts.filter((a) => !a.disabled);
		for (const a of p.accounts) {
			// 用 API key 登录的没有套餐额度
			if (a.type !== "oauth" && !a.quota) continue;
			out.push({
				key: `${p.provider}:${a.id}`,
				provider: p.provider,
				name,
				logo,
				who: a.email ?? a.accountId ?? `#${a.id}`,
				plan: a.quota?.plan,
				at: a.quota?.fetchedAt,
				disabled: Boolean(a.disabled),
				stale: Boolean(a.quota?.stale),
				sole: live.length === 1 && !a.disabled && !p.shadowed,
				settings: "/settings/provider-logins",
				windows: (a.quota?.limits ?? []).map((l, i) => ({
					key: `${i}`,
					ms: l.windowMs ?? spanOf(l.window),
					label: l.window ?? l.label,
					scope: l.scope ?? "",
					models: l.models,
					used:
						l.usedFraction ??
						(l.used !== undefined && l.limit ? l.used / l.limit : undefined),
					resetsAt: l.resetsAt,
					status: l.status,
					amount:
						l.used !== undefined && l.unit !== "percent"
							? { used: l.used, limit: l.limit, unit: l.unit ?? "" }
							: undefined,
				})),
			});
		}
	}
	// 读数只在控制面内存里，重启后要先刷新一次才有
	if (agy?.enabled && agy.account.state !== "signed_out")
		out.push({
			key: "antigravity",
			provider: "antigravity",
			name: "Antigravity",
			logo: "google",
			who: agy.account.email ?? "",
			// 读取失败时数是上一次的，时刻却是这一次的：不知道读数的时刻
			at: agy.quota?.error ? undefined : agy.quota?.fetchedAt,
			disabled: agy.account.state !== "ok",
			error: agy.quota?.error,
			stale: Boolean(agy.quota?.error),
			sole: true,
			settings: "/settings/antigravity",
			windows: (agy.quota?.groups ?? []).flatMap((g) =>
				g.buckets
					.filter((b) => !b.disabled)
					.map((b) => ({
						key: b.id,
						ms: spanOf(b.window) ?? spanOf(b.name),
						label: b.name,
						scope: agy.quota && agy.quota.groups.length > 1 ? g.name : "",
						models: g.models,
						used: 1 - b.remainingFraction,
						resetsAt: b.resetTime,
					})),
			),
		});
	return out;
}

/** 窗口刚过这么一点时平均速度不可靠，不推算 */
const MIN_ELAPSED = 0.05;
/** 只早这么一点不算提前用完 */
const MARGIN = 0.02;

export type Outlook =
	/** 撑得到重置，或还没开始用 */
	| { kind: "ok" }
	| { kind: "early"; at: number }
	| { kind: "out" }
	/** 刚重置，或最近没在用：平均速度说明不了接下来 */
	| { kind: "unsure" }
	/** 读数之后已经重置过 */
	| { kind: "reset" }
	/** 没有读数、重置时间或窗口时长 */
	| { kind: "unknown" };

/** 窗口过了多少（以读数时刻计）；缺数据时 undefined */
export function elapsedOf(
	w: QuotaWindow,
	at: number | undefined,
): number | undefined {
	if (!w.resetsAt || !w.ms || at === undefined) return undefined;
	return Math.min(1, Math.max(0, (at - (w.resetsAt - w.ms)) / w.ms));
}

/**
 * @param at 读数的时刻；不知道时不推算
 * @param lastUsed Oryn 账本里这家最近一次用量；知道最近没用时不推算（不知道传 undefined）
 */
export function outlookOf(
	w: QuotaWindow,
	at: number | undefined,
	now: number,
	lastUsed?: number,
): Outlook {
	if (w.resetsAt !== undefined && w.resetsAt <= now) return { kind: "reset" };
	if (w.status === "exhausted") return { kind: "out" };
	if (w.used === undefined) return { kind: "unknown" };
	if (w.used >= 1)
		return w.status === "ok" || w.status === "warning"
			? { kind: "ok" }
			: { kind: "out" };
	const elapsed = elapsedOf(w, at);
	if (elapsed === undefined || !w.resetsAt || !w.ms) return { kind: "unknown" };
	if (w.used <= 0) return { kind: "ok" };
	if (elapsed < MIN_ELAPSED) return { kind: "unsure" };
	const full = w.resetsAt - w.ms + (elapsed * w.ms) / w.used;
	if (full > w.resetsAt - MARGIN * w.ms) return { kind: "ok" };
	// 五小时额度停了四十多分钟、七天额度停了一天，前面的速度就不作数了
	if (lastUsed !== undefined && now - lastUsed > w.ms / 7)
		return { kind: "unsure" };
	// 推算的时刻已经过了，却还没有新读数
	return full <= now ? { kind: "unsure" } : { kind: "early", at: full };
}

/** 已用到这么多就算快用完 */
const LOW = 0.8;

export type Level = "ok" | "low" | "out";

/**
 * 变黄、变红全站只看这一处：用完了是 `out`；用到 80%，或照现在的速度重置前会用完，是 `low`。
 * 输入框底部、点开的面板、额度页、统计页入口卡与设置都用它。
 */
export function levelOf(w: { used?: number; outlook: Outlook }): Level {
	const { kind } = w.outlook;
	if (kind === "out") return "out";
	if (kind === "reset") return "ok";
	return kind === "early" || (w.used ?? 0) >= LOW ? "low" : "ok";
}

export const LEVEL_BAR: Record<Level, string> = {
	ok: "var(--viz-1)",
	low: "var(--caution)",
	out: "var(--bad)",
};

/** 写字用的颜色；平时是淡色 */
export const LEVEL_TEXT: Record<Level, string> = {
	ok: "text-faint",
	low: "text-warn-ink",
	out: "text-err",
};

/** 越大越急：用完的最前，再是重置前会用完的、谁先用完谁在前，其余按用得多少。 */
export function urgency(o: Outlook, used: number | undefined): number {
	if (o.kind === "out") return 30;
	// 毫秒时刻约 1.8e12，换成 10 到 20 之间、越早越大的数
	if (o.kind === "early") return 20 - o.at / 1e12;
	return o.kind === "reset" ? 0 : (used ?? 0);
}

/** 「1 天 13 小时」「2 小时 6 分钟」：最多两级单位；`levels` 给 1 时只写大的那一级。 */
export function spanText(ms: number, lang: string, levels = 2): string {
	const min = Math.max(1, Math.round(ms / 60_000));
	const unit = (n: number, u: string) =>
		new Intl.NumberFormat(lang, {
			style: "unit",
			unit: u,
			unitDisplay: lang.startsWith("zh") ? "long" : "narrow",
		}).format(n);
	const d = Math.floor(min / 1440);
	const h = Math.floor((min % 1440) / 60);
	const m = min % 60;
	return (
		d > 0
			? [d && unit(d, "day"), h && unit(h, "hour")]
			: [h && unit(h, "hour"), m && unit(m, "minute")]
	)
		.filter(Boolean)
		.slice(0, levels)
		.join(" ");
}

/** 一轮额度的名字，「5小时」「7天」；没有时长、或对方自己起了名字时用对方的叫法。 */
export function windowName(w: QuotaWindow, lang: string): string {
	return w.ms && !(w.named && w.label) ? spanText(w.ms, lang) : w.label;
}

/** 只算某个模型的把模型名写在前面：「Opus 7天」。各处都用这个顺序。 */
export function windowTitle(w: QuotaWindow, lang: string): string {
	return [w.scope.replace(/\s*\bmodels?$/i, ""), windowName(w, lang)]
		.filter(Boolean)
		.join(" ");
}

/**
 * 输入框底部与点开的面板里的名字。对方起的「Tokens」「Credits」说的是单位，看不出是哪一轮，知道时长就写时长；
 * 两个窗口一样长时才用对方的名字。`full` 是读屏和面板用的，两样都写。
 */
export function barTitle(
	w: QuotaWindow,
	siblings: readonly QuotaWindow[],
	lang: string,
	full = false,
): string {
	const alone =
		siblings.filter((x) => x.ms === w.ms && x.scope === w.scope).length < 2;
	if (!w.named || !w.ms || !(alone || full)) return windowTitle(w, lang);
	return [w.scope, spanText(w.ms, lang), full && w.label]
		.filter(Boolean)
		.join(" ");
}
