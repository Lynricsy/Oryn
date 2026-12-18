/**
 * Bot 主线右栏的时间线（纯函数）：从已经加载的主线转录派生「它做过什么」。控制面为回合生成过标题（`GET threads/{id}/turn-titles`，
 * 回合结束后由 smol 角色写的动宾短语标题与一句结果）时优先用它，没有时用下面的派生规则。
 * 回合以 user 消息或会话分隔为界（同 `mainline.ts`）；只有以 user 消息开头的回合成一条（尾窗起点落在回合中间时那半截不算）。
 * - 来源：主人亲发的是 `owner`；自动消息按首行分（定时、运行结果、线程回报、后台研究、GitHub、从建议开始、确认结果、
 *   事项改动、agent 来信、自动续跑）；别的 agent 经 irc 转来的是 `message`；合成消息是 `other`。
 * - 标题：主人那句话的首行；自动来料写来源（定时名、线程标题与状态、运行的定时名……）。
 * - 结果：该回合说给主人的第一句（M41 之后是第一次 `tell_owner`（每日回顾是 `post_recap` 的 `headline`），或兜底送达的那条；
 *   之前是回合里最后一段助手正文）的首句；
 *   没说话时是幕后结构化事件的描述（派出了 3 个线程 · 建了事项 #21）；自动回合一句话没说、也没有事件时是「看过，没有打扰你」；
 *   最后一个回合还在跑时是「正在处理」。
 * - 模型标题：有标题的回合，标题换成模型写的；结果换成模型写的那句（还在跑的回合不换），淡色与否仍按上面的派生规则。
 * - 按天分组（今天 / 昨天 / 日期），组与组内都是新的在前。
 */
import type { TFunction } from "i18next";
import type { TurnTitles } from "../../api/turn-titles-queries";
import { dayStart } from "../../lib/attention";
import {
	confirmationWhat,
	describeOrynHeader,
	type OrynMessage,
	parseOrynMessage,
} from "../../lib/oryn-message";
import type { TranscriptItem } from "../../state/transcript";
import { isRecord } from "../../tool-render/util";
import { textOfContent } from "../transcript/MessageView";
import {
	activityEvents,
	hasAssistantText,
	isBoundary,
	type MainlineEvent,
	type MainlineSpeech,
	type MainlineTools,
	segmentSilence,
	segmentTime,
	spokenCalls,
} from "../transcript/mainline";
import type { RevealTarget } from "../transcript/reveal";
import type { IconName } from "../ui/icons";

export type TimelineSource =
	| "owner"
	| "schedule"
	| "automation"
	| "report"
	| "research"
	| "github"
	| "suggestion"
	| "confirmation"
	| "item"
	| "message"
	| "resume"
	| "recap"
	| "other";

/** 时间线上的一条（一个回合）。 */
export interface TimelineEntry {
	/** 回合开头那条消息的行键 */
	key: string;
	/** 回合的时间（毫秒） */
	at: number;
	source: TimelineSource;
	/** 主人（或 irc 来信、合成消息）那句话的首行；自动来料为空串 */
	line: string;
	/** irc 来信的发信方 */
	from?: string;
	/** 自动来料（解析后的首行与包裹） */
	auto: OrynMessage | null;
	/** 说给主人的第一句；没说话为空串 */
	said: string;
	/** 回合里（不含开头那条来料）的结构化事件 */
	events: MainlineEvent[];
	/** 最后一个回合，agent 还在跑 */
	live: boolean;
	/** 控制面生成的标题与一句结果（没有时为 undefined） */
	model?: { title: string; summary: string };
	/** 点了在主线里定位到的条目（回合开头那条） */
	target: RevealTarget;
}

/** 行首图标：按来源。 */
export const TIMELINE_ICON: Record<TimelineSource, IconName> = {
	owner: "chatText",
	schedule: "clock",
	automation: "repeat",
	report: "branch",
	research: "search",
	github: "github",
	suggestion: "lightbulb",
	confirmation: "shield",
	item: "checkSquare",
	message: "chats",
	resume: "refresh",
	recap: "newspaper",
	other: "bolt",
};

/** 图标的着色：线程回报出错、确认执行失败是 `err`，确认过期是 `warn`，其余中性。 */
export function timelineTone(e: TimelineEntry): "neutral" | "warn" | "err" {
	const h = e.auto?.header;
	if (h?.kind === "report" && h.state === "error") return "err";
	if (h?.kind === "confirmation")
		return h.outcome === "failed"
			? "err"
			: h.outcome === "expired"
				? "warn"
				: "neutral";
	return "neutral";
}

/** 自动来料的来源。 */
function autoSource(msg: OrynMessage): TimelineSource {
	switch (msg.header.kind) {
		case "schedule":
		case "automation":
		case "report":
		case "research":
		case "github":
		case "suggestion":
		case "confirmation":
		case "item":
		case "message":
		case "resume":
			return msg.header.kind;
		case "recap":
		case "recapPaused":
			return "recap";
		default:
			return "other";
	}
}

/** 去掉一行里的 Markdown 记号（标题、引用、列表、强调、行内代码、链接只留文字）。 */
function plain(line: string): string {
	return line
		.replace(/^\s{0,3}(?:#{1,6}\s+|>\s?|[-*+]\s+|\d+[.)]\s+)/, "")
		.replace(/!?\[([^\]]*)\]\([^)]*\)/g, "$1")
		.replace(/(\*\*|__|~~|`)/g, "")
		.replace(/\s+/g, " ")
		.trim();
}

/** 第一行有字的内容（去掉 Markdown 记号）。 */
export function firstLine(text: string): string {
	for (const l of text.split("\n")) {
		const p = plain(l);
		if (p) return p;
	}
	return "";
}

/** 首句：第一行有字的内容截到第一个句末标点（含标点）；没有句末标点时是整行。 */
export function firstSentence(text: string): string {
	const line = firstLine(text);
	const m = /^.*?(?:[。！？!?…]+|\.(?=\s|$))/.exec(line);
	return (m ? m[0] : line).trim();
}

/** 回合里说给主人的第一句的原文；没说话为空串。 */
function spoken(
	seg: readonly TranscriptItem[],
	speech: MainlineSpeech | undefined,
	at: number,
): string {
	if (speech && at >= speech.since) {
		for (const it of seg) {
			if (it.kind !== "message" || it.message.role !== "assistant") continue;
			if (it.entryId !== undefined && speech.anchors.has(it.entryId))
				return textOfContent(it.message.content);
			const call = spokenCalls(it.message)[0];
			if (call) return call.text;
		}
		return "";
	}
	// 旧回合：调用过 stay_silent 的是沉默；否则说出口的是最后一段助手正文
	if (segmentSilence(seg) !== undefined) return "";
	for (let i = seg.length - 1; i > 0; i--) {
		const it = seg[i] as TranscriptItem;
		if (hasAssistantText(it) && it.kind === "message")
			return textOfContent(it.message.content);
	}
	return "";
}

/**
 * 已加载的主线转录 → 时间线（旧的在前，同转录顺序）。`running`：agent 还在跑（最后一个回合标 `live`）。
 * `titles`：控制面生成的回合标题（按开启回合的条目 id）。
 */
export function deriveTimeline(
	items: readonly TranscriptItem[],
	speech: MainlineSpeech | undefined,
	tools: MainlineTools | undefined,
	running = false,
	titles?: TurnTitles,
): TimelineEntry[] {
	const out: TimelineEntry[] = [];
	let i = 0;
	let lastAt: number | undefined;
	while (i < items.length) {
		let end = i + 1;
		while (end < items.length && !isBoundary(items[end] as TranscriptItem))
			end++;
		const seg = items.slice(i, end);
		const head = seg[0] as TranscriptItem;
		i = end;
		if (head.kind !== "message" || head.message.role !== "user") continue;
		const at = segmentTime(seg) ?? lastAt;
		if (at === undefined) continue;
		lastAt = at;
		const text = textOfContent(head.message.content);
		const irc = isRecord(head.message.parentIrc)
			? head.message.parentIrc
			: null;
		const auto = irc ? null : parseOrynMessage(text);
		const source: TimelineSource = irc
			? "message"
			: auto
				? autoSource(auto)
				: head.message.synthetic === true
					? "other"
					: "owner";
		const model =
			head.entryId !== undefined ? titles?.get(head.entryId) : undefined;
		out.push({
			key: head.key,
			at,
			source,
			line: auto ? "" : firstLine(irc ? String(irc.body ?? text) : text),
			...(irc ? { from: String(irc.from ?? "") } : {}),
			auto,
			said: firstSentence(spoken(seg, speech, at)),
			events: activityEvents(seg.slice(1), tools),
			live: running && end >= items.length,
			...(model?.title
				? { model: { title: model.title, summary: model.summary } }
				: {}),
			target: { entryId: head.entryId ?? "", seq: head.seq },
		});
	}
	return out;
}

/** 时间线的一天。 */
export interface TimelineDay {
	/** 当天零点（毫秒） */
	day: number;
	/** 今天 / 昨天 / 日期 */
	label: string;
	/** 新的在前 */
	entries: TimelineEntry[];
}

/** 按天分组：新的一天在前，组内新的在前。 */
export function groupTimeline(
	entries: readonly TimelineEntry[],
	now: number,
	lang: string,
): TimelineDay[] {
	const days: TimelineDay[] = [];
	const today = dayStart(now);
	for (let k = entries.length - 1; k >= 0; k--) {
		const e = entries[k] as TimelineEntry;
		const day = dayStart(e.at);
		let group = days[days.length - 1];
		if (!group || group.day !== day) {
			group = { day, label: dayLabel(day, today, lang), entries: [] };
			days.push(group);
		}
		group.entries.push(e);
	}
	return days;
}

/** 某天的标签：今天 / 昨天写相对说法，其余写月日与星期（跨年带年份）。 */
export function dayLabel(day: number, today: number, lang: string): string {
	const diff = Math.round((day - today) / 86_400_000);
	const s =
		diff === 0 || diff === -1
			? new Intl.RelativeTimeFormat(lang, { numeric: "auto" }).format(
					diff,
					"day",
				)
			: new Intl.DateTimeFormat(lang, {
					month: "short",
					day: "numeric",
					weekday: "short",
					...(new Date(day).getFullYear() !== new Date(today).getFullYear()
						? { year: "numeric" }
						: {}),
				}).format(day);
	return s.charAt(0).toLocaleUpperCase(lang) + s.slice(1);
}

/** 行尾的时刻（时:分）。 */
export function timelineClock(at: number, lang: string): string {
	return new Intl.DateTimeFormat(lang, {
		hour: "numeric",
		minute: "2-digit",
	}).format(at);
}

/** 线程的显示名（索引里的当前标题）；不在索引里时为 undefined。 */
export type ThreadName = (threadId: string) => string | undefined;

/** 行的标题：模型标题；没有时是来源的显示名（主人那句话、定时名、线程标题与状态……认不出时是首行的本地化描述）。 */
export function timelineTitle(
	e: TimelineEntry,
	t: TFunction,
	lang: string,
	names: ThreadName,
): string {
	if (e.model) return e.model.title;
	if (e.source === "owner" || e.source === "other")
		return e.line || t("botSide.timeline.ownerUntitled");
	if (e.source === "message" && !e.auto)
		return t("botSide.timeline.from", { name: e.from || "" });
	const msg = e.auto;
	if (!msg) return e.line;
	const h = msg.header;
	switch (h.kind) {
		case "schedule":
			return h.name === "untitled" || !h.name ? t("oryn.untitled") : h.name;
		case "automation": {
			const set = [...new Set((msg.automation ?? []).map((it) => it.name))];
			return set.length > 0
				? listOf(set, lang)
				: describeOrynHeader(msg, t, lang, names);
		}
		case "report": {
			const name =
				names(h.threadId) ||
				msg.report?.title ||
				h.title ||
				t("thread.untitled");
			return reportWords(h.state, name, t);
		}
		case "research":
			return t("mainline.sourceResearch");
		case "suggestion":
			return h.title || t("oryn.suggestionUntitled");
		default:
			return describeOrynHeader(msg, t, lang, names);
	}
}

/** 「「X」完成了 / 在等你 / 出错了 / 现在<状态>」。 */
function reportWords(state: string, name: string, t: TFunction): string {
	const words =
		state === "idle"
			? t("mainline.activity.reportDone")
			: state === "error"
				? t("mainline.activity.reportError")
				: state === "awaiting_input"
					? t("mainline.activity.reportWaiting")
					: t("mainline.activity.reportState", {
							state: t(`threadState.${state}`, { defaultValue: state }),
						});
	return t("botSide.timeline.report", { name, words });
}

function listOf(parts: string[], lang: string): string {
	try {
		return new Intl.ListFormat(lang, {
			style: "short",
			type: "conjunction",
		}).format(parts);
	} catch {
		return parts.join(", ");
	}
}

/** 一组事件的一句话（chip 的内容写成文字）。 */
function eventText(
	e: MainlineEvent,
	t: TFunction,
	lang: string,
	names: ThreadName,
): string {
	switch (e.kind) {
		case "spawn":
			return e.threadIds.length > 0
				? t("mainline.activity.spawnMany", { count: e.threadIds.length })
				: t("mainline.activity.spawning");
		case "report":
			return reportWords(
				e.state,
				names(e.threadId) || e.title || t("thread.untitled"),
				t,
			);
		case "ask":
			return t("mainline.activity.asked", {
				actions: listOf(
					e.actions.map((a) =>
						t(`automation.action.${a.tool}`, {
							defaultValue: a.intent || a.tool,
						}),
					),
					lang,
				),
			});
		case "decision":
			return t(`mainline.activity.decision.${e.outcome}`, {
				action: confirmationWhat(e, t),
				error: e.error ?? "",
			});
		case "schedule":
			return e.changes
				.map((c) =>
					c.pending
						? t("mainline.activity.scheduling")
						: `${t(`mainline.activity.schedule.${c.op}`)}${c.name ? t("botSide.timeline.quoted", { name: c.name }) : ""}`,
				)
				.join(t("botSide.timeline.and"));
		case "suggestion":
			return e.title
				? t("proactive.activity.started", { title: e.title })
				: t("proactive.activity.startedUntitled");
		case "item":
			return e.changes
				.map((c) => {
					if (c.pending || c.number === null)
						return c.op === "add" || c.number === null
							? t("workItems.activity.adding")
							: t("workItems.activity.updating", { number: c.number });
					const words = t(`workItems.activity.${c.op}`, { note: c.note });
					return c.op === "wait" || c.op === "start" || c.op === "plan"
						? `#${c.number} ${words}`
						: `${words} #${c.number}`;
				})
				.join(t("botSide.timeline.and"));
		case "itemOwner":
			return `${t(
				e.created
					? "workItems.activity.ownerCreated"
					: "workItems.activity.ownerChanged",
			)} #${e.number}`;
	}
}

/**
 * 行的第二行：模型写的那句结果（还在跑时不用）→ 说出口的首句 → 事件描述 → 正在处理 → 自动回合的「看过，没有打扰你」。
 * 用模型结果时语气仍按派生规则（自动回合没说话也没事件时淡色）。
 */
export interface TimelineResult {
	text: string;
	/** `quiet`：没有打扰你（整行淡色）；`live`：正在处理 */
	tone: "said" | "events" | "quiet" | "live" | "none";
}

export function timelineResult(
	e: TimelineEntry,
	t: TFunction,
	lang: string,
	names: ThreadName,
): TimelineResult {
	const derived = derivedResult(e, t, lang, names);
	const summary = e.model?.summary;
	if (!summary || derived.tone === "live") return derived;
	return {
		text: summary,
		tone: derived.tone === "none" ? "said" : derived.tone,
	};
}

function derivedResult(
	e: TimelineEntry,
	t: TFunction,
	lang: string,
	names: ThreadName,
): TimelineResult {
	if (e.said) return { text: e.said, tone: "said" };
	if (e.events.length > 0)
		return {
			text: e.events.map((x) => eventText(x, t, lang, names)).join(" · "),
			tone: "events",
		};
	if (e.live) return { text: t("botSide.timeline.working"), tone: "live" };
	if (e.source !== "owner")
		return { text: t("botSide.timeline.quiet"), tone: "quiet" };
	return { text: "", tone: "none" };
}
