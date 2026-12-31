/**
 * 输入框底部那一行写哪份额度。规则只在这里：哪些账号管得到当前模型、几个窗口里写哪一个、说不准时怎么说。
 */
import { covers, type Level, levelOf } from "./quota";
import type { QuotaRow, QuotaView } from "./useQuota";

/** 平时换窗口要多用这么多才换，免得两个差不多的来回跳 */
const SWITCH = 10;

const percent = (w: QuotaRow) => Math.round((w.used ?? 0) * 100);

/**
 * 一个账号里该写的窗口：用完了的（几个都用完取最晚重置的）→ 照现在的速度最早用完的 → 用得最多的。只看管得到 `model` 的。
 * `shown` 是正在写的那个：平时差得不多就不换；快用完、用完时马上换。
 */
export function leadWindow(
	a: QuotaView,
	model: string,
	shown?: string,
): QuotaRow | undefined {
	const list = a.windows.filter((w) => covers(w.scope, model));
	const out = list.filter((w) => w.outlook.kind === "out");
	const top =
		out.toSorted(
			(x, y) => (y.resetsAt ?? Infinity) - (x.resetsAt ?? Infinity),
		)[0] ??
		list
			.filter((w) => w.outlook.kind === "early")
			.toSorted((x, y) => runsOut(x) - runsOut(y))[0] ??
		list
			.filter((w) => w.outlook.kind !== "reset")
			.toSorted((x, y) => (y.used ?? -1) - (x.used ?? -1))[0] ??
		list[0];
	const now = list.find((w) => w.key === shown && w.outlook.kind !== "reset");
	if (!top || !now || now === top || levelOf(top) !== "ok") return top;
	return percent(top) - percent(now) >= SWITCH ? top : now;
}

const runsOut = (w: QuotaRow) =>
	w.outlook.kind === "early" ? w.outlook.at : Infinity;

export type Readout =
	| { kind: "window"; account: QuotaView; window: QuotaRow; level: Level }
	/** 有账号，但不知道在用哪个：不给百分比；`level` 只在每个账号都成立时才不是 ok */
	| { kind: "accounts"; count: number; level: Level }
	| { kind: "unread" };

/** 账号里最该写的窗口处于什么状态；没有能说的读数时 undefined */
function accountLevel(a: QuotaView, model: string): Level | undefined {
	if (a.disabled || a.stale) return undefined;
	const w = leadWindow(a, model);
	return w && levelOf(w);
}

/**
 * @param accounts 管得到当前模型的账号；空表示没有额度可写
 * @param lastKey 上一条回复用的账号；不知道时省略
 */
export function readoutOf(
	accounts: readonly QuotaView[],
	model: string,
	lastKey?: string,
	shown?: string,
): Readout | undefined {
	if (accounts.length === 0) return undefined;
	const levels = accounts.map((a) => accountLevel(a, model));
	const at =
		accounts.length === 1 ? 0 : accounts.findIndex((a) => a.key === lastKey);
	// 上次用的那个已经用完或失效、别的还能用：下一条多半会换，不能再说是它
	const spent = levels[at] === "out" || accounts[at]?.disabled;
	const known =
		at >= 0 && !(spent && levels.some((l, i) => i !== at && l && l !== "out"))
			? accounts[at]
			: undefined;
	if (known) {
		const w = leadWindow(known, model, shown);
		if (known.disabled || known.stale || !w) return { kind: "unread" };
		return { kind: "window", account: known, window: w, level: levelOf(w) };
	}
	if (levels.every((l) => l === undefined)) return { kind: "unread" };
	return {
		kind: "accounts",
		count: accounts.length,
		level: levels.every((l) => l === "out")
			? "out"
			: levels.every((l) => l === "out" || l === "low")
				? "low"
				: "ok",
	};
}
