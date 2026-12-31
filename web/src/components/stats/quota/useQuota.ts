import { useAntigravity } from "../../../api/antigravity-queries";
import { useProviderLogins } from "../../../api/provider-login-queries";
import { useRelayQuotas } from "../../../api/relay-quota-queries";
import { useUsageStats } from "../../../api/stats-queries";
import { useSharedClock } from "../../../lib/clock";
import { browserTimeZone } from "../statsParams";
import {
	covers,
	type Outlook,
	outlookOf,
	type QuotaAccount,
	type QuotaWindow,
	quotaAccounts,
	urgency,
} from "./quota";
import { alsoSignedIn, relayAccounts } from "./relay";

/** 控制面自己也缓存各家的读数，五分钟问一次够了 */
const POLL_MS = 5 * 60_000;
const HOUR = 3_600_000;

export interface QuotaRow extends QuotaWindow {
	outlook: Outlook;
}

export interface QuotaView extends Omit<QuotaAccount, "windows"> {
	windows: QuotaRow[];
	/** 越大越急 */
	urgency: number;
	/** 最早的重置时刻；没有时 Infinity */
	nextReset: number;
}

const mostUrgent = (windows: QuotaRow[]) =>
	Math.max(0, ...windows.map((w) => urgency(w.outlook, w.used)));

/** 快用完的在前，和额度页默认的排序一样；给 `model` 时只看管得到它的窗口。一样急的保持原来的顺序。 */
export function byRisk(accounts: QuotaView[], model?: string): QuotaView[] {
	const of = (a: QuotaView) =>
		model === undefined || a.lost
			? a.urgency
			: mostUrgent(a.windows.filter((w) => covers(w, model)));
	return accounts.toSorted((a, b) => of(b) - of(a));
}

/** 加上推算；`lastUsed` 给出某个窗口管的模型最近一次用量，拿不准时不给。 */
export function viewQuota(
	a: QuotaAccount,
	now: number,
	lastUsed?: (w: QuotaWindow) => number | undefined,
): QuotaView {
	const windows = a.windows.map((w) => ({
		...w,
		// 读不到新数时上次的速度不作数，不推算哪天用完
		outlook: outlookOf(w, a.stale ? undefined : a.at, now, lastUsed?.(w)),
	}));
	return {
		...a,
		windows,
		// 不知道用了多少的排在「没用过」后面
		urgency: a.lost ? -1 : mostUrgent(windows),
		nextReset: Math.min(
			...windows.map((w) =>
				w.resetsAt && w.resetsAt > now ? w.resetsAt : Infinity,
			),
		),
	};
}

/** 所有订阅账号的额度与推算，直接登录的和反代读来的一样对待；`undefined` 表示还没读到。 */
export function useQuota(): {
	accounts: QuotaView[] | undefined;
	/** 不去掉重复的：同一个账号直接登录了又从反代读到，两份都在。对当前模型用的是哪份额度时用它 */
	every: QuotaView[] | undefined;
	now: number;
	logins: ReturnType<typeof useProviderLogins>;
	agy: ReturnType<typeof useAntigravity>;
	relays: ReturnType<typeof useRelayQuotas>;
} {
	const now = useSharedClock(60_000);
	const logins = useProviderLogins(POLL_MS);
	const agy = useAntigravity();
	const relays = useRelayQuotas(POLL_MS);
	// 各模型最近两天里最后一次用量落在哪个小时，用来认出「最近没用」
	const to = Math.ceil((now + 1) / HOUR) * HOUR;
	const from = to - 48 * HOUR;
	const recent = useUsageStats(
		{
			from,
			to,
			tz: browserTimeZone(),
			groupBy: "model",
			series: "hour",
			limit: 200,
			tools: false,
		},
		true,
		{ keep: true, pollMs: POLL_MS },
	).data;
	/** 只算某些模型的额度只看它管的模型；一个都没用过就是没用，不给日期 */
	const lastUsed = (provider: string, w: QuotaWindow): number | undefined => {
		if (!recent) return undefined;
		const last = recent.series?.findLast((p) =>
			p.groups.some(
				(g) =>
					g.requests > 0 &&
					g.key.startsWith(`${provider}/`) &&
					covers(w, g.key.slice(provider.length + 1)),
			),
		);
		return last ? last.start + HOUR : recent.from;
	};
	// 没读到不等于没有账号
	const none = { accounts: undefined, every: undefined };
	if (logins.isPending || agy.isPending || relays.isPending)
		return { ...none, now, logins, agy, relays };
	const signedIn =
		agy.data?.enabled && agy.data.account.state === "ok"
			? agy.data.account.email
			: undefined;
	const twins = new Set<string>();
	const every = [
		...quotaAccounts(logins.data ?? { providers: [] }, agy.data),
		...(relays.data?.providers ?? []).flatMap((p) => {
			const list = relayAccounts(p.provider, p.reading);
			p.reading.accounts.forEach((a, i) => {
				const key = list[i]?.key;
				if (key && alsoSignedIn(a, logins.data, signedIn)) twins.add(key);
			});
			return list;
		}),
	].map((a) =>
		viewQuota(a, now, a.sole ? (w) => lastUsed(a.provider, w) : undefined),
	);
	// 直接登录的没读到、别处也没有：说不准有没有账号
	if (!logins.data && every.length === 0)
		return { ...none, now, logins, agy, relays };
	return {
		accounts: every.filter((a) => !twins.has(a.key)),
		every,
		now,
		logins,
		agy,
		relays,
	};
}
