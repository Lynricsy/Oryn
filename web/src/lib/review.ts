/**
 * 「做完换人查」的展示逻辑（同 orynd `internal/crosscheck/review.go`）：一件事 = 一串步骤，流程行、展开的流程、对话里的
 * 卡片、过程面板与左侧栏都从这里推导。
 */
import type { TFunction } from "i18next";
import type { Schemas } from "../api/client";

export type Review = Schemas["ThreadReview"];
export type ReviewStep = Schemas["ThreadReviewStep"];
export type ReviewCheck = Schemas["ThreadCheck"];
export type ReviewItem = Schemas["ThreadCheckItem"];
export type ReviewDetail = Schemas["ThreadReviewDetail"];

/** 谁：派线程时指定的 agent、模型 role（及它的别名），或直接选的模型。显示规则见 `components/review/who.tsx`。 */
export interface Who {
	agent?: string;
	role?: string;
	alias?: string;
	/** provider/id */
	model?: string;
}

/** 退回去的话的开头（`crosscheck.CheckMessagePrefix`）。 */
const BACK_PREFIX = "[Oryn check ";

/** 退回去的话来自哪一遍检查；不是退回去的话时为空。 */
export function backCheckId(text: string): string | undefined {
	return text.startsWith(BACK_PREFIX)
		? /^\[Oryn check (\S+) /.exec(text)?.[1]
		: undefined;
}

/** 这件事还在走（不用等主人）。 */
export const reviewActive = (r: Review | undefined): boolean =>
	r?.state === "working" || r?.state === "checking" || r?.state === "fixing";

/** 在等主人定。 */
export const reviewWaits = (r: Review | undefined): boolean =>
	r?.state === "asking";

/**
 * 线程停着、换人查还没走完时该显示的状态：在查算在跑，断了算出错，等主人定算等你；不能打勾。出错的标志只在控制面内存里，
 * 重启后线程回到空闲，也靠这里。
 */
export function shownState(
	state: Schemas["ThreadState"],
	r: Review | undefined,
): Schemas["ThreadState"] {
	if (state !== "idle") return state;
	switch (r?.state) {
		case "checking":
		case "fixing":
			return "working";
		case "asking":
			return r.reason === "broke" ? "error" : "awaiting_input";
	}
	return state;
}

/** 换人查没走完时的状态文案；不归它说时为空。 */
export function reviewStateLabel(
	t: TFunction,
	state: Schemas["ThreadState"],
	r: Review | undefined,
): string | undefined {
	if (r?.state === "checking" && state === "idle")
		return t("crosscheck.checking");
	if (
		r?.state === "asking" &&
		r.reason === "broke" &&
		(state === "idle" || state === "error")
	)
		return t("crosscheck.broke");
}

/** 交付前检查还差什么：还没出结果、意见没改完、没查过。 */
export type Unchecked = "running" | "left" | "none";

/** 查过、主人收下或跳过了，或没开换人查时为空。 */
export function uncheckedBy(r: Review | undefined): Unchecked | undefined {
	switch (r?.state) {
		case "working":
		case "fixing":
		case "checking":
			return "running";
		case "asking":
			return r.reason === "rounds" ? "left" : "none";
		case "idle":
		case "stopped":
			return r.enabled ? "none" : undefined;
	}
}

/** 查的那边是谁。 */
export const checkerOf = (r: Review | ReviewCheck): Who => ({
	role: r.role,
	alias: r.roleAlias,
	model: r.model,
});

export const checkLive = (c: ReviewCheck): boolean =>
	c.state === "preparing" || c.state === "running";

export type Tone = "ok" | "warn" | "you" | "err" | "live" | "ghost" | "plain";

/** 流程里的一站。 */
export interface Stop {
	key: string;
	who?: Who;
	/** 没有人的站（等你、完成、停了）画图标 */
	icon?: "message" | "check" | "minus" | "user";
	label: string;
	tone: Tone;
	/** 起止时刻；没有结束就是还在走 */
	at?: number;
	end?: number;
	cost?: number;
	/** 走到这一站是被退回来的 */
	back?: boolean;
	/** 没查成 */
	bad?: boolean;
	check?: ReviewCheck;
	/** 不写用时，写这句（断了、停了） */
	note?: string;
}

const endStop = (t: TFunction, r: Review): Omit<Stop, "key"> | undefined => {
	switch (r.state) {
		case "asking":
			return { icon: "message", label: t("crosscheck.you"), tone: "you" };
		case "accepted":
			return { icon: "user", label: t("crosscheck.accepted"), tone: "plain" };
		case "skipped":
			return { icon: "minus", label: t("crosscheck.skipped"), tone: "plain" };
		case "stopped":
			return { icon: "minus", label: t("crosscheck.stopped"), tone: "plain" };
	}
};

function checkStop(t: TFunction, c: ReviewCheck, last: boolean, r: Review) {
	const count = c.verdict?.items.length ?? 0;
	switch (c.state) {
		case "preparing":
		case "running":
			return { label: t("crosscheck.check"), tone: "live" as const };
		case "passed":
			return { label: t("crosscheck.pass"), tone: "ok" as const };
		case "changes":
			return {
				label: t(
					last && r.state === "asking" ? "crosscheck.left" : "crosscheck.toFix",
					{
						count,
					},
				),
				tone: "warn" as const,
			};
		case "failed":
			return {
				label: t("crosscheck.failed"),
				tone: "warn" as const,
				bad: true,
			};
		default:
			return { label: t("crosscheck.unfinished"), tone: "plain" as const };
	}
}

/** 走过的、正在走的、接下来的，排成一排站。`doer` 是线程现在由谁做：派线程时指定了 agent 的一直是它，其余只用于还没记下是谁的那一步。 */
export function stopsOf(
	t: TFunction,
	{ review: r, steps }: ReviewDetail,
	doer: Who,
): Stop[] {
	if (!r) return [];
	const out: Stop[] = [];
	let back = false;
	let round = 0;
	steps.forEach((s, i) => {
		const last = i === steps.length - 1;
		const base = { key: `s${i}`, at: s.at, end: s.end, cost: s.costUsd };
		if (s.check) {
			out.push({
				...base,
				...checkStop(t, s.check, last, r),
				who: checkerOf(s.check),
				check: s.check,
			});
			back = s.check.state === "changes";
			return;
		}
		if (back) round++;
		out.push({
			...base,
			who:
				doer.agent || !(s.role || s.model)
					? doer
					: { role: s.role, alias: s.roleAlias, model: s.model },
			label: back ? t("crosscheck.fix", { n: round }) : t("crosscheck.work"),
			back,
			tone: !s.end
				? "live"
				: s.how === "broke"
					? "err"
					: s.how === "stopped"
						? "plain"
						: "ok",
			note:
				s.how === "broke"
					? t("crosscheck.broke")
					: s.how === "stopped"
						? t("crosscheck.halted")
						: undefined,
		});
		back = false;
	});
	const end = endStop(t, r);
	if (end) out.push({ key: "end", ...end });
	else if (r.state === "checking")
		out.push({
			key: "next",
			icon: "check",
			label: t("crosscheck.done"),
			tone: "ghost",
		});
	else if (r.enabled && (r.state === "working" || r.state === "fixing"))
		out.push({
			key: "next",
			who: checkerOf(r),
			label: t("crosscheck.check"),
			tone: "ghost",
		});
	return out;
}

/** 收起那一行里，当前这一步怎么说。 */
export function nowText(t: TFunction, r: Review): string {
	switch (r.state) {
		case "checking":
			return r.backs > 0
				? t("crosscheck.checkNth", { n: r.backs + 1 })
				: t("crosscheck.checking");
		case "fixing":
			return t("crosscheck.fix", { n: r.backs });
		case "working":
			return t("crosscheck.working");
		case "asking":
			return t("crosscheck.yourCall");
		case "passed":
			return t("crosscheck.checked");
		case "accepted":
			return t("crosscheck.accepted");
		case "skipped":
			return t("crosscheck.skipped");
		case "stopped":
			return t("crosscheck.stopped");
		default:
			return "";
	}
}

/** 没查成的原因，一句话。 */
export function whyText(t: TFunction, reason: string | undefined): string {
	switch (reason) {
		case "quota":
		case "timeout":
		case "silent":
		case "same":
		case "env":
		case "unsupported":
			return t(`crosscheck.why.${reason}`);
		default:
			return t("crosscheck.why.agent");
	}
}

/** 一条意见后来怎样了。 */
export type Fate =
	| "open"
	| "doing"
	| "rechecking"
	| "changed"
	| "fixed"
	| "still";

/** 第 `i` 步那遍检查里第 `k` 条意见（从 0 起）后来怎样了：以下一遍查出来的为准，没再查过就看改了没有。 */
export function fateOf(
	steps: readonly ReviewStep[],
	i: number,
	k: number,
): Fate {
	const after = steps.slice(i + 1);
	const next = after.find(
		(s) => s.check?.state === "passed" || s.check?.state === "changes",
	);
	if (next?.check)
		return next.check.verdict?.items.some((it) => it.again === k + 1)
			? "still"
			: "fixed";
	const last = after.at(-1);
	if (!last) return "open";
	if (last.check) return checkLive(last.check) ? "rechecking" : "changed";
	return !last.end ? "doing" : last.how === "done" ? "changed" : "open";
}

/** 合计用时（毫秒）与花费；还在走的一步算到 `now`。 */
export function totalsOf(steps: readonly ReviewStep[], now: number) {
	let ms = 0;
	let cost = 0;
	for (const s of steps) {
		ms += Math.max(0, (s.end ?? now) - s.at);
		cost += s.costUsd;
	}
	return { ms, cost };
}
