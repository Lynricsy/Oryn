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

/** 加上推算；`lastUsed` 给出某个范围的模型最近一次用量，拿不准时不给。 */
export function viewQuota(
	a: QuotaAccount,
	now: number,
	lastUsed?: (scope: string) => number | undefined,
): QuotaView {
	const windows = a.windows.map((w) => ({
		...w,
		// 读不到新数时上次的速度不作数，不推算哪天用完
		outlook: outlookOf(w, a.stale ? undefined : a.at, now, lastUsed?.(w.scope)),
	}));
	return {
		...a,
		windows,
		urgency: Math.max(0, ...windows.map((w) => urgency(w.outlook, w.used))),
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
	/** 只算某个模型的额度只看名字对得上的模型；对不上时当作没用，不给日期 */
	const lastUsed = (provider: string, scope: string): number | undefined => {
		if (!recent) return undefined;
		const last = recent.series?.findLast((p) =>
			p.groups.some(
				(g) =>
					g.requests > 0 &&
					g.key.startsWith(`${provider}/`) &&
					covers(scope, g.key),
			),
		);
		return last ? last.start + HOUR : recent.from;
	};
	// 没读到不等于没有账号
	if (!logins.data || agy.isPending || relays.isPending)
		return { accounts: undefined, now, logins, agy, relays };
	const signedIn =
		agy.data?.enabled && agy.data.account.state === "ok"
			? agy.data.account.email
			: undefined;
	const accounts = [
		...quotaAccounts(logins.data, agy.data),
		...(relays.data?.providers ?? []).flatMap((p) =>
			relayAccounts(p.provider, p.reading).filter((_, i) => {
				const a = p.reading.accounts[i];
				return a && !alsoSignedIn(a, logins.data, signedIn);
			}),
		),
	].map((a) =>
		viewQuota(
			a,
			now,
			a.sole ? (scope) => lastUsed(a.provider, scope) : undefined,
		),
	);
	return { accounts, now, logins, agy, relays };
}
