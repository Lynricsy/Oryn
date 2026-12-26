import { useAntigravity } from "../../../api/antigravity-queries";
import { useProviderLogins } from "../../../api/provider-login-queries";
import { useUsageStats } from "../../../api/stats-queries";
import { useSharedClock } from "../../../lib/clock";
import { browserTimeZone } from "../statsParams";
import {
	type Outlook,
	outlookOf,
	type QuotaAccount,
	type QuotaWindow,
	quotaAccounts,
	urgency,
} from "./quota";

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

/** 所有订阅账号的额度与推算；`undefined` 表示还没读到。 */
export function useQuota(): {
	accounts: QuotaView[] | undefined;
	now: number;
	logins: ReturnType<typeof useProviderLogins>;
} {
	const now = useSharedClock(60_000);
	const logins = useProviderLogins(POLL_MS);
	const agy = useAntigravity();
	// 各家最近两天里最后一次用量落在哪个小时，用来认出「最近没用」
	const to = Math.ceil((now + 1) / HOUR) * HOUR;
	const from = to - 48 * HOUR;
	const recent = useUsageStats(
		{
			from,
			to,
			tz: browserTimeZone(),
			groupBy: "provider",
			series: "hour",
			tools: false,
		},
		true,
		{ keep: true, pollMs: POLL_MS },
	).data;
	const lastUsed = (provider: string): number | undefined => {
		if (!recent) return undefined;
		const last = recent.series?.findLast((p) =>
			p.groups.some((g) => g.key === provider && g.requests > 0),
		);
		return last ? last.start + HOUR : recent.from;
	};
	if (!logins.data && !logins.error)
		return { accounts: undefined, now, logins };
	const accounts = quotaAccounts(logins.data, agy.data).map((a) => {
		const seen = a.sole ? lastUsed(a.provider) : undefined;
		const windows = a.windows.map((w) => ({
			...w,
			outlook: outlookOf(w, a.at ?? now, now, seen),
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
	});
	return { accounts, now, logins };
}
