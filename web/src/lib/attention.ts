/**
 * 跨 Bot「等你的 / 接下来」（M48，`GET assistant/attention`）的纯规则：收件箱、Bot 主线右栏与侧栏入口共用。
 * - 卡片的键：确认卡 / 守门人卡用 `confirmationId`，排队的守门人卡用 `reviewId`，其余待答请求用 `requestId`，worker 用线程 id。
 * - 「Bot 卡」= 除 worker 以外的等你项：worker 是工作线程，已经在收件箱「等你处理」节里，不重复列、不重复计数。
 * - 作答方式：帧原文是 confirm / select / 守门人卡时就地作答（复用输入坞卡片的 body），否则有一触作答用一触作答，
 *   再不然只给「去处理」深链（同一对话里看上去一模一样的几件、多问题 ask、表单、编辑器、没有原文的 ask、排队的守门人卡、电脑屏上的请求、worker）。
 * - 「接下来」的时间：一小时内写相对时间（「42 分钟后」），再远写「明天 9:00」「周三 9:00」「12/9 9:00」。
 */
import type { TFunction } from "i18next";
import type { Schemas, Thread } from "../api/client";
import i18n from "../i18n";
import type { ExtensionUiRequest, ExtensionUiRequestOf } from "../omp/types";
import { isOwnerQuestion } from "../state/ask-drafts";
import { assistantThreadPath, botAskPath } from "./bots";
import { type ConfirmCard, parseConfirmCard } from "./confirm-card";
import { isDesktopAsk, parseDesktopAsk } from "./desktop-ask";
import { formatBytes, formatRelative } from "./format";
import { type GateCard, parseGateCard } from "./gate-card";

export type AttentionWaiting = Schemas["AttentionWaiting"] & {
	/** 同一对话里还有一件看上去一模一样的：分不清批的是哪一件，只给「去处理」（见 `markUnclear`） */
	unclear?: boolean;
};
export type AttentionUpcoming = Schemas["AttentionUpcoming"];
export type AttentionQuickAnswer = Schemas["NotificationQuickAnswer"];

/** 「服务器磁盘只剩 20 GB（共 500 GB）」：收件箱与「设置 → 回收与存储」共用。 */
export function diskLowTitle(d: Schemas["DiskLow"], t: TFunction): string {
	return t("attention.disk.title", {
		free: formatBytes(d.freeBytes),
		total: formatBytes(d.totalBytes),
	});
}

/** 卡片在列表里的键（同一张卡跨刷新不变）。 */
export function waitingKey(w: AttentionWaiting): string {
	const id =
		w.confirmationId ??
		(w.kind === "gate_queued" ? w.reviewId : undefined) ??
		w.requestId ??
		w.reviewId ??
		w.threadId;
	return `${w.kind}:${id}`;
}

/** Bot 卡：除 worker 以外的等你项（worker 在收件箱「等你处理」节里，右栏也只给数量）。 */
export function botCards(
	waiting: readonly AttentionWaiting[],
): AttentionWaiting[] {
	return waiting.filter((w) => w.kind !== "worker");
}

/** 卡片的「去处理」地址：电脑屏上的请求到该 Bot 的电脑，worker 到线程页，其余到卡片所在的对话。 */
export function waitingHref(
	w: AttentionWaiting,
	thread: Thread | undefined,
): string {
	if (w.kind === "desktop_ask") return botAskPath(w.botId);
	if (w.kind === "worker") return `/t/${w.threadId}`;
	const path = thread
		? assistantThreadPath(thread)
		: `/assistant/${encodeURIComponent(w.threadId)}`;
	// 提问卡可能同时挂几张：停在点的那一张
	return w.requestId && isOwnerQuestion(w.requestId)
		? `${path}?question=${w.requestId}`
		: path;
}

/**
 * 这一件是不是（或可能是）等在桌面上的。电脑停着时屏上没有控制状态，同一件事改按对话里的请求列出；
 * 控制面刚重启时拿不到请求原文，说不准的也算，免得说成已经结束。
 */
export function mayBeDesktopAsk(w: AttentionWaiting): boolean {
	if (isDesktopAsk(w)) return true;
	if (w.kind !== "ask") return false;
	const req = requestOf(w);
	if (!req) return true;
	return (
		req.method === "select" && parseDesktopAsk(req.title, req.options) !== null
	);
}

/** 请求地址收在详情里，两张卡只差它时看着一样。 */
const visibleCard = (card: ConfirmCard | null) =>
	card && {
		...card,
		deadline: undefined,
		facts: card.facts.filter((f) => f.key !== "request"),
	};

/** 主人在卡上看得到的内容，只取会显示的字段；请求编号、挂出与截止时间分不出批的是哪一件，不算。只有「去处理」的为 null。 */
function visibleOf(w: AttentionWaiting): string | null {
	const mode = waitingAnswerOf(w);
	if (mode.kind === "link") return null;
	const seen =
		mode.kind === "quick"
			? mode.quick
			: mode.kind === "gate"
				? { ...mode.card, reviewId: undefined, createdAt: undefined }
				: mode.kind === "select"
					? [mode.req.title, mode.req.options]
					: visibleCard(parseConfirmCard(mode.req));
	// 确认卡带卡面时不显示正文（正文里写着截止时间）；没有卡面的显示正文
	const message =
		mode.kind === "confirm" && !parseConfirmCard(mode.req)
			? mode.req.message
			: undefined;
	return JSON.stringify([w.threadId, w.title, seen, message]);
}

/** 标出同一对话里看上去一模一样的几件：不在列表里就地作答，要打开对话。 */
export function markUnclear(
	waiting: readonly AttentionWaiting[],
): AttentionWaiting[] {
	const seen = waiting.map(visibleOf);
	return waiting.map((w, i) =>
		seen[i] !== null && seen.some((o, j) => j !== i && o === seen[i])
			? { ...w, unclear: true }
			: w,
	);
}

/** 卡片的作答方式（见文件头）。 */
export type WaitingAnswer =
	| { kind: "confirm"; req: ExtensionUiRequestOf<"confirm"> }
	| { kind: "select"; req: ExtensionUiRequestOf<"select"> }
	| { kind: "gate"; req: ExtensionUiRequestOf<"select">; card: GateCard }
	| { kind: "quick"; notificationId: string; quick: AttentionQuickAnswer }
	| { kind: "link" };

/** 帧原文 → 待答请求（不是 `extension_ui_request` 或缺 id / method 时为 null）。 */
function requestOf(w: AttentionWaiting): ExtensionUiRequest | null {
	const r = w.request;
	if (r?.type !== "extension_ui_request") return null;
	if (typeof r.id !== "string" || typeof r.method !== "string") return null;
	return r as unknown as ExtensionUiRequest;
}

export function waitingAnswerOf(w: AttentionWaiting): WaitingAnswer {
	if (w.unclear || isDesktopAsk(w)) return { kind: "link" };
	const req =
		w.kind === "confirm" || w.kind === "gate" || w.kind === "ask"
			? requestOf(w)
			: null;
	if (req?.method === "confirm") return { kind: "confirm", req };
	if (req?.method === "select" && Array.isArray(req.options)) {
		const card = parseGateCard(req);
		if (card) return { kind: "gate", req, card };
		// 电脑屏上的请求只能在它的电脑里答（要先在桌面上操作）
		if (parseDesktopAsk(req.title, req.options)) return { kind: "link" };
		return { kind: "select", req };
	}
	if (w.notificationId && w.quickAnswer)
		return {
			kind: "quick",
			notificationId: w.notificationId,
			quick: w.quickAnswer,
		};
	return { kind: "link" };
}

/** 本地日期的零点（毫秒）。 */
export function dayStart(ts: number): number {
	const d = new Date(ts);
	d.setHours(0, 0, 0, 0);
	return d.getTime();
}

/**
 * 「接下来」里的时间：已过或一小时内写相对时间；今天 / 明天写「今天 9:00」「明天 9:00」，
 * 一周内写星期几，再远写月 / 日。英文首字母大写（「Tomorrow 9:00 AM」）。
 */
export function formatUpcoming(
	ts: number,
	now = Date.now(),
	lang = i18n.language,
): string {
	if (ts - now < 3600_000) return formatRelative(ts, now);
	const days = Math.round((dayStart(ts) - dayStart(now)) / 86_400_000);
	const time = new Intl.DateTimeFormat(lang, {
		hour: "numeric",
		minute: "2-digit",
	}).format(ts);
	const date =
		days <= 1
			? new Intl.RelativeTimeFormat(lang, { numeric: "auto" }).format(
					days,
					"day",
				)
			: days < 7
				? new Intl.DateTimeFormat(lang, { weekday: "short" }).format(ts)
				: new Intl.DateTimeFormat(lang, {
						month: "numeric",
						day: "numeric",
					}).format(ts);
	const s = `${date} ${time}`;
	return s.charAt(0).toLocaleUpperCase(lang) + s.slice(1);
}

/** 「接下来」按种类分组的固定顺序：定时（按时间）→ 在等的事件 → 研究话题。 */
export const UPCOMING_ORDER: readonly AttentionUpcoming["kind"][] = [
	"schedule",
	"trigger",
	"topic",
];
