/**
 * 等额度的卡、失败那一行、顶栏小标各写什么。三处各说各的：标题 = 接下来怎样或要主人定什么；标签 = 因为什么；
 * 补充 = 前两处没有的事，没有就不写。只看控制面给的阶段、原因和动作。
 */
import type { TFunction } from "i18next";
import { dayStart } from "../../lib/attention";
import { providerLabel } from "../../lib/model-picker";
import { OWNER_STOPPED, type Recovery } from "../../lib/recovery";

export type Group = "wait" | "queue" | "wake" | "stop";
/** 界面会做的动作。控制面还给 `wait`，目前没有对应的操作，不显示。 */
export type Action = Exclude<Recovery["actions"][number], "wait">;

export interface RecoveryView {
	group: Group;
	tag: string;
	title: string;
	sub?: string;
	/** 补充里写的是还要等多久：每秒自己更新，不带着卡重画 */
	until?: number;
	/** 圈从什么时候走到什么时候；没有准时间就不画 */
	span?: { from: number; to: number };
	left?: Action;
	right?: Action;
	/** 左边那格先占着，点不了：按钮不因为换了一步就挪位置 */
	leftHeld?: boolean;
	rightHeld?: boolean;
	/** 顶栏里跟在标签后面的一句；手机上用短的。停下的只写标签 */
	line?: string;
	short?: string;
	/** 主人自己停的：灰色，头像上不带「?」 */
	own?: boolean;
	/** 登录好了 */
	ready?: boolean;
}

/** 登录时看到的名字，比供应商的名字好认 */
const SIGN_IN_NAMES: Record<string, string> = {
	anthropic: "Claude",
	"openai-codex": "Codex",
};
export function signInName(provider: string): string {
	return SIGN_IN_NAMES[provider] ?? providerLabel(provider);
}

/** 几点：今天只写钟点，明天写「明天 03:00」，一周内写星期几，再远写日期。 */
export function clockText(
	at: number,
	now: number,
	lang: string,
	t: TFunction,
	/** 手机页头用的短写法：英文的明天不带钟点 */
	short = false,
): string {
	const time = new Intl.DateTimeFormat(lang, {
		// 中文按 24 小时写两位（「03:00」），英文不补零
		hour: lang.startsWith("zh") ? "2-digit" : "numeric",
		minute: "2-digit",
	}).format(at);
	const days = Math.round((dayStart(at) - dayStart(now)) / 86_400_000);
	if (days <= 0) return time;
	if (days === 1)
		return t(short ? "recovery.short.tomorrow" : "recovery.tomorrow", { time });
	const day = new Intl.DateTimeFormat(
		lang,
		days < 7
			? { weekday: lang.startsWith("zh") ? "short" : "long" }
			: { month: "short", day: "numeric" },
	).format(at);
	return t("recovery.day", { day, time });
}

/** 还要等多久，往上取整到分钟；到点了返回 undefined。 */
export function leftText(
	until: number,
	now: number,
	t: TFunction,
): string | undefined {
	const minutes = Math.ceil((until - now) / 60_000);
	if (minutes <= 0) return undefined;
	const h = Math.floor(minutes / 60);
	const m = minutes % 60;
	if (h === 0) return t("recovery.leftMinutes", { count: m });
	return m === 0
		? t("recovery.leftHours", { count: h })
		: t("recovery.leftHoursMinutes", { h, m });
}

/** 两格按钮：左边固定放「换角色」，别的在右。只有「先看看再重试」时重试在左。 */
function cells(r: Recovery): Pick<RecoveryView, "left" | "right"> {
	const known = r.actions.filter((a): a is Action => a !== "wait");
	if (known.includes("view_previous"))
		return {
			left: known.includes("retry") ? "retry" : undefined,
			right: "view_previous",
		};
	return {
		left: known.includes("change_role") ? "change_role" : undefined,
		right: known.find((a) => a !== "change_role"),
	};
}

/** `since` 是活儿停在失败上的时刻。中途又试过几次、或主人后来才停的，这个时间说明不了什么，不写。 */
const STOPPED_AT_ONCE: Record<string, true> = {
	no_reset: true,
	quota_unknown: true,
	balance: true,
};

/** 主人让它马上接着做的几种，还没发给模型时也不说「还要等」 */
const BY_OWNER: Record<string, true> = {
	model_waking: true,
	model_switching: true,
	model_selected: true,
	manual_retry: true,
	manual_continue: true,
};

function waiting(
	r: Recovery,
	now: number,
	lang: string,
	t: TFunction,
): RecoveryView {
	const at = r.resumeAt;
	const when = at !== undefined ? clockText(at, now, lang, t) : undefined;
	// 中文里钟点前后要留空，「明天」「周四」前不用
	const named = { when, pad: when && /^\d/.test(when) ? " " : "" };
	const base = { group: "wait" as const, tag: t("recovery.tag.waiting") };
	const held = { left: "change_role" as const, leftHeld: true };
	// 换了角色、手动重试、主动继续：不等额度，马上开工
	const started = BY_OWNER[r.reason] === true;
	// 换角色时环境还睡着：没醒、角色也没换成，不说「马上」
	const asleep = r.reason === "model_waking";
	if (r.phase === "resuming" || started)
		return {
			...base,
			group: "wake",
			tag: t(
				r.reason === "model_switching"
					? "recovery.tag.switching"
					: "recovery.tag.waking",
			),
			title: t(asleep ? "recovery.title.asleep" : "recovery.title.resuming"),
			sub: started ? undefined : t("recovery.sub.back"),
			...held,
			right: "stop_waiting",
			// 已经发给模型的停不掉等待，要停用输入框上的停止
			rightHeld: !r.actions.includes("stop_waiting"),
			line: asleep ? undefined : t("recovery.line.resuming"),
			short: asleep ? undefined : t("recovery.short.resuming"),
		};
	if (r.phase === "queued")
		return {
			...base,
			group: "queue",
			tag: t("recovery.tag.queued"),
			title: t("recovery.title.queued"),
			sub: t("recovery.sub.back"),
			...cells(r),
			line: t("recovery.line.queued"),
			short: t("recovery.short.queued"),
		};
	if (r.reason === "wake_failed") {
		const retryAt = r.checkAt ?? r.resumeAt;
		const at = retryAt !== undefined ? clockText(retryAt, now, lang, t) : "";
		const params = { when: at, pad: /^\d/.test(at) ? " " : "" };
		return {
			...base,
			tag: t("recovery.tag.offline"),
			title: at
				? t("recovery.title.retryAbout", params)
				: t("recovery.title.noTime"),
			...held,
			right: "stop_waiting",
			line: at
				? t("recovery.line.retryAbout", params)
				: t("recovery.title.noTime"),
			short:
				retryAt !== undefined
					? clockText(retryAt, now, lang, t, true)
					: t("recovery.short.noTime"),
		};
	}
	const swapped =
		r.reason === "credential_changed" || r.reason === "credential_unknown"
			? t("recovery.sub.account")
			: r.reason === "key_changed" || r.reason === "key_unknown"
				? t("recovery.sub.key")
				: undefined;
	// 知道几点、也没换过账号：倒计时；别的都还在查
	if (at === undefined || !when)
		return {
			...base,
			title: t("recovery.title.noTime"),
			sub: swapped ?? t("recovery.sub.checking"),
			...cells(r),
			line: t("recovery.title.noTime"),
			short: t("recovery.short.noTime"),
		};
	return {
		...base,
		title: t(
			swapped ? "recovery.title.retryAt" : "recovery.title.waiting",
			named,
		),
		...(swapped ? { sub: swapped } : { until: at }),
		span: swapped ? undefined : { from: r.since, to: at },
		...cells(r),
		line: t(swapped ? "recovery.line.retryAt" : "recovery.line.waiting", named),
		short: clockText(at, now, lang, t, true),
	};
}

function stopped(
	r: Recovery,
	now: number,
	lang: string,
	t: TFunction,
): RecoveryView {
	const name = signInName(r.provider);
	const base = {
		group: "stop" as const,
		tag: t("recovery.tag.out"),
		...cells(r),
		sub: STOPPED_AT_ONCE[r.reason]
			? t("recovery.sub.stoppedAt", { when: clockText(r.since, now, lang, t) })
			: undefined,
	};
	switch (r.reason) {
		case OWNER_STOPPED:
			return { ...base, title: t("recovery.title.ownerStopped"), own: true };
		case "signed_out":
			return {
				...base,
				title: t("recovery.title.signedOut", { name }),
				tag: t("recovery.tag.signIn"),
				sub: t("recovery.sub.signIn"),
			};
		case "login_ready":
		case "login_dismissed":
			return {
				...base,
				title: t("recovery.title.signedIn"),
				tag: t("recovery.tag.signedIn", { name }),
				ready: true,
			};
		// 主人关掉了自动接着做：不会自己开工，点「继续」才做
		case "disabled":
			return {
				...base,
				title: t("recovery.title.signedIn"),
				tag: t("recovery.tag.disabled"),
			};
		// 环境已释放，到点不自己还原；点「继续」才恢复并接着做
		case "workspace_saved":
			return {
				...base,
				title: t("recovery.title.signedIn"),
				tag: t("recovery.tag.workspaceSaved"),
			};
		case "model_unavailable":
			return {
				...base,
				title: t("recovery.title.noModel"),
				tag: t("recovery.tag.notSwitched"),
			};
		case "model_switch_failed":
			return {
				...base,
				title: t("recovery.title.switchFailed"),
				tag: t("recovery.tag.notSwitched"),
			};
		case "model_start_failed":
			return {
				...base,
				title: t("recovery.title.startFailed"),
				tag: t("recovery.tag.switched"),
			};
		case "weekly":
		case "too_late":
			return r.resumeAt === undefined
				? { ...base, title: t("recovery.title.unknown") }
				: {
						...base,
						title: t("recovery.title.later", {
							when: clockText(r.resumeAt, now, lang, t),
						}),
						sub: t("recovery.sub.later"),
					};
		case "attempt_limit":
			return { ...base, title: t("recovery.title.tried") };
		case "timeout":
			return { ...base, title: t("recovery.title.timeout") };
		case "balance":
			return {
				...base,
				title: t("recovery.title.balance"),
				tag: t("recovery.tag.balance"),
			};
		case "budget":
			return {
				...base,
				title: t("recovery.title.budget"),
				tag: t("recovery.tag.budget"),
			};
		case "unreadable":
			return {
				...base,
				title: t("recovery.title.unknown"),
				tag: t("recovery.tag.unreadable"),
				sub: t("recovery.sub.unreadable"),
			};
		case "unsafe_retry":
			return {
				...base,
				title: t("recovery.title.unsafe"),
				tag: t("recovery.tag.unsafe"),
			};
		case "delivery_unknown":
			return {
				...base,
				title: t("recovery.title.unsent"),
				tag: t("recovery.tag.unsafe"),
				sub: t("recovery.sub.unsent"),
			};
		case "wake_failed":
		case "workspace_changed":
		case "manual_stop":
			return {
				...base,
				title: t("recovery.title.environment"),
				tag: t("recovery.tag.environment"),
			};
		default:
			return { ...base, title: t("recovery.title.unknown") };
	}
}

export function recoveryView(
	r: Recovery,
	now: number,
	lang: string,
	t: TFunction,
): RecoveryView {
	return r.phase === "stopped"
		? stopped(r, now, lang, t)
		: waiting(r, now, lang, t);
}

/** 失败那一行写什么。只有登录、余额、花费另有说法，其余都是额度。 */
export function failText(r: Recovery, t: TFunction): string {
	switch (r.reason) {
		case "signed_out":
		case "login_ready":
		case "login_dismissed":
		case "login_continue":
			return t("recovery.fail.signedOut", { name: signInName(r.provider) });
		case "balance":
			return t("recovery.fail.balance");
		case "budget":
			return t("recovery.fail.budget");
		default:
			return t("recovery.fail.quota");
	}
}

/** 换角色时，和现在用的同一份的那几个为什么也用不了；换谁都行时 undefined。 */
export function blockedText(r: Recovery, t: TFunction): string | undefined {
	switch (r.reason) {
		case "login_ready":
		case "login_dismissed":
		// 关着开关、环境收起来时不知道额度还在不在、没换成时毛病不在额度：不拦着选
		case "disabled":
		case "workspace_saved":
		case "model_unavailable":
		case "model_switch_failed":
		case "model_start_failed":
			return undefined;
		case "signed_out":
			return t("recovery.fail.signedOut", { name: signInName(r.provider) });
		case "balance":
			return t("recovery.fail.balance");
		default:
			return r.phase === "stopped"
				? t("recovery.tag.out")
				: t("recovery.tag.waiting");
	}
}
