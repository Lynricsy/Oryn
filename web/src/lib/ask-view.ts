/**
 * 等主人的一件事 → 收件箱、手机首页、快速作答共用的那张卡写什么：谁要做什么、点了会怎样、按钮上写哪个动作。
 * 纯函数，界面在 `components/attention/AskCard.tsx`。规矩：
 * - 要批的内容都在正面（`exhibits`）；接口地址、规则原文只进「详情」。
 * - 后果（`note`）只写按规则算得出来的；别人说的写明是谁说的；算不出来就说不清楚，不替它编。
 * - 高风险点两次（`act.twice`），轻重沿用 `confirmLevel`、`gateLevel` 与工具审批的判断；只管这三处，Bot 侧栏、通知、
 *   Telegram 仍是一点就批。
 */
import type { TFunction } from "i18next";
import type { Schemas } from "../api/client";
import type { OwnerQuestionReply } from "../api/owner-question-queries";
import { baseName, toolLabel } from "../components/thread/approval-title";
import { wipeNote } from "../components/thread/WorkspaceDeletionNote";
import i18n from "../i18n";
import type {
	AskQuestion,
	ExtensionUiRequest,
	ExtensionUiRequestOf,
	ExtensionUiResponse,
} from "../omp/types";
import {
	askFormTitle,
	normalizeRpcFormSections,
	parseAskHtml,
} from "./ask-form";
import { type AttentionQuickAnswer, waitingAnswerOf } from "./attention";
import {
	type ConfirmCard,
	type ConfirmCardDiff,
	confirmLevel,
	cutShort,
	describeFact,
	parseConfirmCard,
	requestArgs,
} from "./confirm-card";
import {
	DESKTOP_ASK_SKIP,
	type DesktopAskKind,
	isDesktopAsk,
	parseDesktopAsk,
} from "./desktop-ask";
import { formatDateTime, formatShortDateTime } from "./format";
import {
	type GateCard,
	gateLevel,
	gateOptionKind,
	gateOptions,
	gateTitleLine,
} from "./gate-card";
import { localizeGateReason } from "./gate-reason";
import type { WaitingEntry } from "./inbox";
import { describeRepeat } from "./schedule";
import {
	grantOf,
	isApprovalText,
	parseToolApproval,
	sessionSubject,
	type ToolApproval,
} from "./tool-approval";
import type { WorkspaceDeletion } from "./workspace-deletion";

/** 一次作答交给谁。 */
export type Reply =
	| { via: "ui"; response: ExtensionUiResponse }
	| { via: "option"; id: string; option: number }
	| { via: "written"; id: string; text: string }
	| { via: "question"; reply: OwnerQuestionReply }
	| {
			via: "resize";
			decision: Schemas["OrbResizeDecisionRequest"]["decision"];
	  };

export interface Fact {
	label: string;
	value: string;
}

/** 卡中间摆出来的东西。 */
export type Exhibit =
	| { is: "items"; items: string[] }
	| { is: "when"; time?: string; rule: string; prompt?: string }
	| { is: "money"; value: string; currency: string }
	| { is: "command"; text: string }
	/** 要整个删掉的目录，和在哪台机器 */
	| { is: "wipe"; wipe: WorkspaceDeletion }
	| { is: "code"; text: string; lang: string | null }
	| { is: "edit"; approval: ToolApproval }
	| { is: "diff"; diff: ConfirmCardDiff }
	| { is: "paths"; paths: readonly string[] }
	| { is: "targets"; card: GateCard }
	| { is: "size"; resize: Schemas["OrbResize"] }
	| { is: "facts"; facts: Fact[] }
	/** 要公开的那件作品：缩略图和要公开什么 */
	| { is: "page"; id: string; version: number; facts: Fact[] }
	/** 要删的那条线程 */
	| { is: "thread"; id: string; name: string }
	/** 要连的服务 */
	| { is: "link"; name: string; url: string }
	/** 要在电脑上办的那一步 */
	| { is: "desk"; kind: DesktopAskKind }
	| { is: "text"; text: string };

/** 要拿主意的：两个按钮。 */
export interface Act {
	is: "act";
	yes: string;
	no: string;
	/** 办完写哪句 */
	done: string;
	denied: string;
	/** 要点两次：红的会丢东西、花钱、发到外面；琥珀的是其余高风险 */
	twice?: "red" | "amber";
	/** 为空：内容看不全，只能拒绝 */
	approve?: Reply;
	deny: Reply;
	/** 范围更大的批准（以后都不问） */
	more: { key: string; label: string; scope: string; reply: Reply }[];
}

/** 要回答的几题；`reply` 把各题的答案拼成应答。 */
export interface Questions {
	is: "questions";
	/** 草稿的编号 */
	reqId: string;
	questions: readonly AskQuestion[];
	reply: (answers: readonly Answered[]) => Reply;
	/** 不答了 */
	dismiss?: Reply;
	/** 只能从选项里挑，不能写别的 */
	closed?: boolean;
}
export interface Answered {
	selected: string[];
	text: string;
}

export type AskBody =
	| Act
	| Questions
	| {
			is: "text";
			req: ExtensionUiRequestOf<"input"> | ExtensionUiRequestOf<"editor">;
	  }
	| { is: "form"; req: ExtensionUiRequestOf<"form"> }
	/** 这里办不了，要去别处 */
	| {
			is: "go";
			label: string;
			no?: { label: string; denied: string; reply: Reply };
	  };

/** 头像角上的小标：这件事是哪一类；普通提问没有。 */
export type AskMark =
	| "delete"
	| "pay"
	| "publish"
	| "command"
	| "edit"
	| "schedule"
	| "settings"
	| "send"
	| "connect"
	| "desk"
	| "size";

export interface AskView {
	mark?: AskMark;
	title: string;
	/** 提问的题目，按排版显示 */
	prose?: boolean;
	/** 提问的人自己说的，没核实过 */
	says?: string;
	exhibits: Exhibit[];
	note?: { text: string; tone: "err" | "warn" };
	/** 小字，各占一行：批准的截止、等着的时候变了多少 */
	footnotes?: { text: string; expired?: boolean }[];
	/** 内容不完整：`thread` 打开对话能看到；`none` 对话里也没有；`deny` 看不全，只能拒绝 */
	incomplete?: "thread" | "none" | "deny";
	detail?: { facts: Fact[]; code?: string };
	body: AskBody;
}

/** `attention.ask.act` 下的一组按钮文字。 */
type ActWords =
	| "allow"
	| "once"
	| "delete"
	| "pay"
	| "publish"
	| "change"
	| "schedule";

function words(t: TFunction, key: ActWords) {
	return {
		yes: t(`attention.ask.act.${key}.yes`),
		no: t(`attention.ask.act.${key}.no`),
		done: t(`attention.ask.act.${key}.done`),
		denied: t(`attention.ask.act.${key}.denied`),
	};
}

/** 把内容放到 Oryn 外面、别人能看到的操作。 */
const PUBLISHES: ReadonlySet<string> = new Set([
	"createThreadShare",
	"publishOrbFile",
	"publishAttachment",
	"publishArtifact",
	"setOrbPortalShare",
]);

function publishes(card: ConfirmCard): boolean {
	if (!card.op) return false;
	if (PUBLISHES.has(card.op)) return true;
	if (card.op !== "updateBoxApp") return false;
	try {
		const args: unknown = JSON.parse(requestArgs(card) ?? "null");
		return (
			typeof args === "object" &&
			args !== null &&
			"public" in args &&
			args.public === true
		);
	} catch {
		return false;
	}
}

const DELETES: ReadonlySet<string> = new Set([
	"schedule_delete",
	"config_delete",
	"delete_skill",
]);

const code = (card: ConfirmCard, key: string) =>
	card.facts.find((f) => f.key === key)?.code;

/** 确认卡点了会怎样；算不出来的高风险写明不清楚。 */
function confirmNote(card: ConfirmCard, t: TFunction): AskView["note"] {
	const err = (text: string) => ({ text, tone: "err" as const });
	const warn = (text: string) => ({ text, tone: "warn" as const });
	if (card.kind === "schedule_delete")
		return err(t("attention.ask.note.schedule_delete"));
	if (card.recover === "none") return err(t("attention.ask.note.gone"));
	if (card.recover === "30d") return err(t("attention.ask.note.days30"));
	if (card.recover === "restore") return warn(t("attention.ask.note.restore"));
	if (card.reason === "payment" || card.kind === "alipay_pay")
		return err(
			t(card.amount ? "attention.ask.note.pay" : "attention.ask.note.payPlain"),
		);
	if (publishes(card)) {
		// 公开哪一版、以后跟不跟着公开，卡上另有一行
		return err(
			t(
				code(card, "access") === "code"
					? "attention.ask.note.publishCode"
					: "attention.ask.note.publish",
			),
		);
	}
	if (card.reason === "agent_config")
		return warn(t("attention.ask.note.everywhere"));
	if (card.kind === "schedule_create") {
		const mode = card.facts.find((f) => f.key === "mode")?.value;
		const where = mode === "thread" ? "scheduleThread" : "scheduleNew";
		return warn(t(`attention.ask.note.${where}${card.repeat ? "" : "Once"}`));
	}
	return confirmLevel(card) === "high"
		? warn(t("attention.ask.note.unclear"))
		: undefined;
}

/** 点一次、两次，红的还是琥珀的。 */
function confirmTwice(card: ConfirmCard): Act["twice"] {
	if (
		card.recover === "none" ||
		card.recover === "30d" ||
		card.reason === "deletion" ||
		card.reason === "payment" ||
		card.kind === "alipay_pay" ||
		DELETES.has(card.kind) ||
		publishes(card)
	)
		return "red";
	return confirmLevel(card) === "high" ? "amber" : undefined;
}

function confirmMark(card: ConfirmCard): AskMark {
	if (card.reason === "payment" || card.kind === "alipay_pay") return "pay";
	if (publishes(card)) return "publish";
	if (card.recover || card.reason === "deletion" || DELETES.has(card.kind))
		return "delete";
	return card.kind.startsWith("schedule_") ? "schedule" : "settings";
}

function confirmWords(card: ConfirmCard, t: TFunction, left?: number) {
	const n = left ?? card.effect?.count;
	if (card.op === "clearDoneProjectTodos" && n !== undefined)
		return {
			yes: t("attention.ask.act.clear.yes", { count: n }),
			no: t("attention.ask.act.clear.no"),
			done: t("attention.ask.act.clear.done", { count: n }),
			denied: t("attention.ask.act.clear.denied"),
		};
	if (card.kind === "alipay_pay") return words(t, "pay");
	if (publishes(card)) return words(t, "publish");
	if (
		DELETES.has(card.kind) ||
		card.reason === "deletion" ||
		(card.recover !== undefined && card.op?.startsWith("delete"))
	)
		return words(t, "delete");
	if (card.kind === "schedule_create") return words(t, "schedule");
	if (card.kind === "config_put" || card.kind === "schedule_update")
		return words(t, "change");
	return words(t, "allow");
}

function goneThread(card: ConfirmCard): { id: string; name: string } | null {
	const { id, name } = card.target ?? {};
	return card.op === "deleteThread" && id && name ? { id, name } : null;
}

/** 卡面的一句话：对什么做什么，不带「允许 Bot……？」。认不出的种类为 null。 */
function confirmTitle(card: ConfirmCard, t: TFunction): string | null {
	const name = card.target?.name;
	// 是哪条线程，标题下面摆着
	if (goneThread(card)) return t("attention.ask.title.deleteThread");
	if (card.op === "clearDoneProjectTodos" && name)
		return t("attention.ask.title.clearTodos", { name });
	if (card.op === "publishArtifact" && name)
		return t("attention.ask.title.publish", { name });
	if (card.kind === "api_call" && card.object)
		// 旧卡的对象末尾带目标编号：标题里只留名字
		return card.object.replace(/\s*\([A-Za-z]{1,4}[-_][\w-]{6,}\)$/, "");
	const key = `assistant.card.kind.${card.kind}`;
	return i18n.exists(key)
		? t(key as "assistant.card.kind.api_call", { object: card.object ?? "" })
		: null;
}

/** 时刻或重复规则 → 大字的钟点与后面那句；拆不出钟点的整句放后面。 */
function whenOf(card: ConfirmCard, t: TFunction) {
	const line =
		card.at !== undefined
			? formatDateTime(card.at)
			: card.repeat
				? describeRepeat(card.repeat, t)
				: null;
	if (line === null) return null;
	const time = /\b\d{1,2}:\d{2}\b/.exec(line)?.[0];
	const rule = time
		? line
				.replace(time, "")
				.replace(/\s+at\s*$/i, "")
				.trim()
		: line;
	return { ...(time ? { time } : {}), rule };
}

function confirmView(
	req: ExtensionUiRequestOf<"confirm">,
	t: TFunction,
	now: number,
	left: number | undefined,
): AskView {
	const card = parseConfirmCard(req);
	const reply = (confirmed: boolean): Reply => ({
		via: "ui",
		response: { type: "extension_ui_response", id: req.id, confirmed },
	});
	if (!card)
		return {
			title: req.title,
			exhibits: req.message ? [{ is: "text", text: req.message }] : [],
			body: {
				is: "act",
				...words(t, "allow"),
				approve: reply(true),
				deny: reply(false),
				more: [],
			},
		};
	const title = confirmTitle(card, t);
	const when = whenOf(card, t);
	const scheduled = card.kind.startsWith("schedule_");
	const exhibits: Exhibit[] = [];
	if (title === null && req.message)
		exhibits.push({ is: "text", text: req.message });
	const gone = goneThread(card);
	if (gone) exhibits.push({ is: "thread", ...gone });
	if (card.amount) exhibits.push({ is: "money", ...card.amount });
	if (when)
		exhibits.push({
			is: "when",
			...when,
			...(scheduled && card.params ? { prompt: card.params } : {}),
		});
	if (card.effect?.samples.length)
		exhibits.push({ is: "items", items: card.effect.samples });
	if (card.diff) exhibits.push({ is: "diff", diff: card.diff });
	const facts: Fact[] = [];
	const aside: Fact[] = [];
	let says: string | undefined;
	for (const f of card.facts) {
		if (f.key === "request") continue;
		// Bot 自己写的理由：写明是它说的
		if (f.key === "why") says = f.value;
		// 定时怎么跑、谁能打开已经写进后果；付款链接、建立者只用来核对
		else if (
			(scheduled && f.key === "mode") ||
			(f.key === "access" && publishes(card)) ||
			f.key === "paymentLink" ||
			f.key === "createdBy"
		)
			aside.push(describeFact(f, t));
		else facts.push(describeFact(f, t));
	}
	const shown = card.facts.find((f) => f.key === "publish")?.nums?.version;
	if (card.op === "publishArtifact" && card.target?.id && shown)
		exhibits.push({
			is: "page",
			id: card.target.id,
			version: Number(shown),
			facts,
		});
	else if (facts.length > 0) exhibits.push({ is: "facts", facts });
	if (card.params && !card.diff && !(scheduled && when))
		exhibits.push({ is: "text", text: card.params });
	if (card.reason && i18n.exists(`assistant.card.reason.${card.reason}`))
		aside.push({
			label: t("attention.ask.why"),
			value: t(
				`assistant.card.reason.${card.reason}` as "assistant.card.reason.deletion",
			),
		});
	if (card.op) aside.push({ label: t("attention.ask.op"), value: card.op });
	if (card.repeat)
		aside.push({ label: t("attention.ask.rule"), value: card.repeat });
	if (card.tz) aside.push({ label: t("attention.ask.tz"), value: card.tz });
	const raw = card.facts.find((f) => f.key === "request")?.value;
	const expired = card.deadline !== undefined && now >= card.deadline;
	const count = card.effect?.count;
	// 两句各说各的：截止（过了就不能批了）和等着的时候别处动过（按钮上已经是现在的数）
	const footnotes: NonNullable<AskView["footnotes"]> = [];
	if (card.deadline !== undefined)
		footnotes.push({
			text: t(
				expired ? "assistant.card.deadlinePassed" : "assistant.card.deadline",
				{ time: formatShortDateTime(card.deadline) },
			),
			expired,
		});
	if (count !== undefined && left !== undefined && left < count)
		footnotes.push({
			text: t("attention.ask.changed", { gone: count - left, left }),
		});
	return {
		title: title ?? req.title,
		...(says ? { says } : {}),
		mark: confirmMark(card),
		exhibits,
		note: confirmNote(card, t),
		...(footnotes.length > 0 ? { footnotes } : {}),
		...(cutShort(card) ? { incomplete: "none" as const } : {}),
		...(aside.length > 0 || raw
			? { detail: { facts: aside, ...(raw ? { code: raw } : {}) } }
			: {}),
		body: {
			is: "act",
			...confirmWords(card, t, left),
			twice: confirmTwice(card),
			...(expired ? {} : { approve: reply(true) }),
			deny: reply(false),
			more: [],
		},
	};
}

function gateView(
	req: ExtensionUiRequestOf<"select">,
	card: GateCard,
	t: TFunction,
): AskView {
	const options = gateOptions(card, req.options);
	const reply = (value: string): Reply => ({
		via: "ui",
		response: { type: "extension_ui_response", id: req.id, value },
	});
	const approve = options.find((o) => gateOptionKind(card, o) === "approve");
	const deny =
		options.find((o) => gateOptionKind(card, o) === "deny") ?? "Deny";
	const reason = localizeGateReason(t, card, { argsNote: false });
	const trigger = card.trigger;
	const aside: Fact[] = [];
	if (card.target)
		aside.push({ label: t("attention.ask.tool"), value: card.target });
	if (reason) aside.push({ label: t("attention.ask.why"), value: reason });
	if (trigger)
		aside.push({
			label: t("ui.gate.triggerLabel"),
			value:
				trigger.kind === "owner"
					? t("ui.gate.trigger.owner")
					: trigger.kind === "schedule"
						? t("ui.gate.trigger.schedule", {
								name: trigger.scheduleName ?? trigger.scheduleId ?? "?",
							})
						: trigger.label
							? t("ui.gate.trigger.automaticLabel", { label: trigger.label })
							: t("ui.gate.trigger.automatic"),
		});
	if (card.reviewError)
		aside.push({
			label: t("attention.ask.reviewer"),
			value: t("ui.gate.reviewError", { error: card.reviewError }),
		});
	const warnings = card.warnings
		.filter((w) => w !== "irreversible")
		.map((w) =>
			w === "over_quota" && card.quota
				? t("ui.gate.warning.over_quota_kind", {
						quota: t(`ui.gate.quota.${card.quota}`),
					})
				: t(`ui.gate.warning.${w}`),
		);
	// 收不回来是审查模型的判断，不是算出来的：写明是谁说的
	const note = [
		card.warnings.includes("irreversible")
			? t("attention.ask.note.gate")
			: undefined,
		...warnings,
	].filter(Boolean);
	const high = gateLevel(card) === "high";
	return {
		title:
			card.actionDescription ??
			(card.target
				? t("attention.ask.title.tool", { tool: card.target })
				: t("ui.gate.head")),
		mark: "send",
		exhibits: [
			...(card.targets.length > 0 ? [{ is: "targets" as const, card }] : []),
			...(card.whoSeesIt
				? [
						{
							is: "facts" as const,
							facts: [{ label: t("ui.gate.whoSeesIt"), value: card.whoSeesIt }],
						},
					]
				: []),
			...(card.args ? [{ is: "code" as const, ...prettyArgs(card.args) }] : []),
		],
		...(note.length > 0
			? {
					note: {
						text: note.join(t("attention.ask.and")),
						tone: high ? ("err" as const) : ("warn" as const),
					},
				}
			: {}),
		...(card.argsTruncated ? { incomplete: "deny" as const } : {}),
		...(aside.length > 0 ? { detail: { facts: aside } } : {}),
		body: {
			is: "act",
			...words(t, "once"),
			...(high ? { twice: "red" as const } : {}),
			...(approve ? { approve: reply(approve) } : {}),
			deny: reply(deny),
			more: options
				.filter((o) => o !== approve && o !== deny)
				.map((o) => {
					const remember = gateOptionKind(card, o) === "remember";
					return {
						key: o,
						label: remember ? t("ui.gate.option.remember") : o,
						scope: remember ? t("ui.gate.rememberQuote", { text: o }) : "",
						reply: reply(o),
					};
				}),
		},
	};
}

function prettyArgs(args: string): { text: string; lang: string | null } {
	try {
		return { text: JSON.stringify(JSON.parse(args), null, 2), lang: "json" };
	} catch {
		return { text: args, lang: null };
	}
}

/** 工具审批要做什么；是谁在做写在头像旁边，这里不带名字。 */
export function approvalHeading(a: ToolApproval, t: TFunction): string {
	const [first] = a.paths;
	if (a.wipe)
		return a.wipe.dirs.length > 1
			? t("attention.ask.title.wipes", { count: a.wipe.dirs.length })
			: t("attention.ask.title.wipe");
	switch (a.kind) {
		case "command":
			return t("attention.ask.title.command");
		case "code":
			return t("attention.ask.title.code");
		case "edit":
			return a.paths.length === 1 && first
				? t("attention.ask.title.edit", { name: baseName(first) })
				: a.paths.length > 1
					? t("attention.ask.title.edits", { count: a.paths.length })
					: t("attention.ask.title.editUnknown");
		case "read":
			return first
				? t("attention.ask.title.read", { name: baseName(first) })
				: t("attention.ask.title.tool", { tool: a.tool });
		default:
			return t("attention.ask.title.tool", { tool: toolLabel(a.tool) });
	}
}

function approvalView(
	a: ToolApproval,
	t: TFunction,
	reply: (value: string) => Reply | undefined,
): AskView {
	const exhibits: Exhibit[] = [];
	if (a.wipe) exhibits.push({ is: "wipe", wipe: a.wipe });
	if (a.paths.length > 0 && !a.edit)
		exhibits.push({ is: "paths", paths: a.paths });
	if (a.source)
		exhibits.push(
			a.source.lang === "bash"
				? { is: "command", text: a.source.text }
				: { is: "code", text: a.source.text, lang: a.source.lang },
		);
	if (a.edit) exhibits.push({ is: "edit", approval: a });
	if (a.detail) exhibits.push({ is: "code", text: a.detail, lang: null });
	const why = a.why;
	return {
		mark: a.wipe
			? "delete"
			: a.edit
				? "edit"
				: a.source?.lang === "bash" || a.why?.code === "critical"
					? "command"
					: "settings",
		title: approvalHeading(a, t),
		...(a.intent ? { says: a.intent } : {}),
		exhibits,
		...(a.wipe?.dirs.length
			? { note: { text: wipeNote(a.wipe, t), tone: "err" as const } }
			: {}),
		...(why
			? {
					note: {
						text:
							why.code === "critical"
								? t("attention.ask.note.critical")
								: t(`ui.approval.why.${why.code}`, { text: why.text }),
						tone: a.level === "high" ? ("err" as const) : ("warn" as const),
					},
				}
			: {}),
		...(a.truncated ? { incomplete: "thread" as const } : {}),
		body: {
			is: "act",
			...words(t, "once"),
			...(a.level === "high" ? { twice: "red" as const } : {}),
			approve: reply(a.approve),
			deny: reply(a.deny) as Reply,
			more: a.more.flatMap((opt) => {
				const send = reply(opt);
				if (!send) return [];
				const subject = sessionSubject(opt);
				const name = subject && toolLabel(subject);
				const grant = name ? null : grantOf(opt);
				const span = grant?.always ? "always" : "session";
				return [
					{
						key: opt,
						label: name
							? t("ui.approval.session")
							: !grant
								? opt
								: grant.what === "folder"
									? t(`ui.approval.grant.${span}Folder`)
									: t(`ui.approval.grant.${span}`),
						scope: name
							? t("ui.approval.sessionScope", { name })
							: grant
								? t(`ui.approval.grant.${span}Scope`, {
										name:
											grant.name ??
											t(
												`ui.approval.grant.${grant.what === "file" ? "file" : "target"}`,
											),
									})
								: "",
						reply: send,
					},
				];
			}),
		},
	};
}

function askReply(
	req: ExtensionUiRequestOf<"ask"> | ExtensionUiRequestOf<"askDialog">,
	answers: readonly Answered[],
): Reply {
	const questions = req.questions as AskQuestion[];
	const at = (i: number) => answers[i] ?? { selected: [], text: "" };
	const custom = (text: string) => (text ? { customInput: text } : {});
	return {
		via: "ui",
		response:
			req.method === "ask"
				? {
						type: "extension_ui_response",
						id: req.id,
						answers: questions.map((q, i) => ({
							id: q.id,
							selectedOptions: at(i).selected,
							...custom(at(i).text),
						})),
					}
				: {
						type: "extension_ui_response",
						id: req.id,
						askDialog: {
							kind: "submit",
							results: questions.map((q, i) => ({
								id: q.id,
								question: q.question,
								options: q.options.map((o) => o.label),
								multi: q.multi === true,
								selectedOptions: at(i).selected,
								...custom(at(i).text),
							})),
						},
					},
	};
}

/** 选一个就答的几个选项。 */
function choice(
	id: string,
	question: string,
	options: readonly { label: string; description?: string }[],
	reply: (label: string, at: number) => Reply,
	written?: (text: string) => Reply,
): Questions {
	return {
		is: "questions",
		reqId: id,
		questions: [{ id, question, options: [...options] }],
		reply: ([a]) => {
			const label = a?.selected[0];
			if (a?.text && written) return written(a.text);
			return reply(
				label ?? "",
				options.findIndex((o) => o.label === label),
			);
		},
		...(written ? {} : { closed: true }),
	};
}

/** 提问原文（ask、填一段文字、表单）；别的请求为 null。 */
function questionView(req: ExtensionUiRequest): AskView | null {
	switch (req.method) {
		case "ask":
		case "askDialog": {
			const questions = req.questions as AskQuestion[];
			return {
				title: questions.length === 1 ? (questions[0]?.question ?? "") : "",
				prose: true,
				exhibits: [],
				body: {
					is: "questions",
					reqId: req.id,
					questions,
					reply: (answers) => askReply(req, answers),
				},
			};
		}
		case "input":
		case "editor":
			return { title: req.title, exhibits: [], body: { is: "text", req } };
		case "form":
			return {
				title: "",
				exhibits: [],
				body: { is: "form", req },
			};
		default:
			return null;
	}
}

/** 只有选项、没有原文的（旧控制面、问题太长）。 */
function quickView(
	id: string,
	quick: AttentionQuickAnswer,
	t: TFunction,
): AskView {
	const option = (i: number): Reply => ({ via: "option", id, option: i });
	const incomplete = quick.partial
		? {
				incomplete: quick.fullTextUnavailable
					? ("none" as const)
					: ("thread" as const),
			}
		: {};
	if (isApprovalText(quick.question)) {
		const a = parseToolApproval({
			type: "extension_ui_request",
			id: "",
			method: "select",
			title: quick.question,
			options: quick.options.map((o) => o.label),
		});
		if (a)
			return approvalView(a, t, (value) => {
				const at = quick.options.find((o) => o.label === value);
				return at && option(at.i);
			});
	}
	const yes = quick.options.find((o) => o.role === "yes");
	const no = quick.options.find((o) => o.role === "no");
	if (yes && no) {
		const [title = "", ...rest] = quick.question.split("\n");
		const text = rest.join("\n").trim();
		return {
			title,
			exhibits: text ? [{ is: "text", text }] : [],
			...(quick.high
				? { note: { text: t("attention.ask.note.unclear"), tone: "warn" } }
				: {}),
			...incomplete,
			body: {
				is: "act",
				...words(t, "allow"),
				...(quick.high ? { twice: "amber" as const } : {}),
				approve: option(yes.i),
				deny: option(no.i),
				more: [],
			},
		};
	}
	return {
		title: quick.question,
		prose: quick.markdown === true,
		exhibits: [],
		...incomplete,
		body: choice(
			id,
			quick.question,
			quick.options,
			(_, at) => option(quick.options[at]?.i ?? 0),
			quick.ask ? (text) => ({ via: "written", id, text }) : undefined,
		),
	};
}

/** 短到一眼看完、点选项就答的：只有一题，题目和选项都不长。手机首页只就地列这种，其余点开再答。 */
const SHORT_CHARS = 120;
export function fitsHome(view: AskView): boolean {
	const { body } = view;
	if (body.is === "go") return true;
	if (body.is !== "questions" || body.questions.length !== 1) return false;
	const q = body.questions[0];
	return (
		q !== undefined &&
		!q.multi &&
		q.options.length > 0 &&
		q.options.length <= 4 &&
		q.question.length <= SHORT_CHARS &&
		q.question.split("\n").length <= 3 &&
		q.options.every((o) => !o.preview && o.label.length <= 40)
	);
}

/**
 * agent 用表单提的单选题。`quick.ask` 说明服务端逐字核过：题目和选项一字不少（带图、链接、表格的不给）。短的点一下
 * 就答；长的仍用表单，排版才在。
 */
function tapView(
	id: string,
	quick: AttentionQuickAnswer | undefined,
	req: ExtensionUiRequest | undefined,
	t: TFunction,
): AskView | null {
	if (!quick?.ask || req?.method !== "form") return null;
	const view = quickView(id, quick, t);
	if (view.body.is !== "questions" || !fitsHome(view)) return null;
	return {
		...view,
		body: {
			...view.body,
			// 和表单上的「不回答」一样：让它自己定
			dismiss: {
				via: "ui",
				response: {
					type: "extension_ui_response",
					id: req.id,
					cancelled: true,
					...(req.declinable ? {} : { timedOut: true }),
				},
			},
		},
	};
}

const MCP_ACTION = "request_mcp_authorization";
const isMcp = (req: ExtensionUiRequest) =>
	"oryn" in req &&
	typeof req.oryn === "object" &&
	req.oryn !== null &&
	"action" in req.oryn &&
	req.oryn.action === MCP_ACTION;

/** 只能去别处办的：登录、验证码、批计划、认不出的。 */
function goView(
	title: string,
	label: string,
	text?: string,
	no?: Extract<AskBody, { is: "go" }>["no"],
): AskView {
	return {
		title,
		exhibits: text ? [{ is: "text", text }] : [],
		body: { is: "go", label, ...(no ? { no } : {}) },
	};
}

function desktopView(
	title: string,
	label: string,
	req: ExtensionUiRequest | undefined,
	t: TFunction,
): AskView {
	const ask =
		req?.method === "select" ? parseDesktopAsk(req.title, req.options) : null;
	const view = goView(
		ask?.reason ?? title,
		label,
		undefined,
		ask && req
			? {
					label: t("attention.ask.skipDesk"),
					denied: t("attention.ask.skippedDesk"),
					reply: {
						via: "ui",
						response: {
							type: "extension_ui_response",
							id: req.id,
							value: DESKTOP_ASK_SKIP,
						},
					},
				}
			: undefined,
	);
	return {
		...view,
		mark: "desk",
		exhibits: [{ is: "desk", kind: ask?.kind ?? "other" }],
	};
}

/** 连一个服务：名字只在控制面写的标题里，地址在卡上。 */
function connectView(
	req: ExtensionUiRequestOf<"confirm">,
	t: TFunction,
): AskView {
	const name = /[「"]([^」"]+)[」"]/.exec(req.title)?.[1];
	const oryn = (req as { oryn?: { serverUrl?: unknown } }).oryn;
	const url = typeof oryn?.serverUrl === "string" ? oryn.serverUrl : "";
	return {
		...goView(
			name ? t("attention.ask.title.connect", { name }) : req.title,
			t("attention.ask.connect"),
			undefined,
			{
				label: t("attention.ask.notConnect"),
				denied: t("attention.ask.notConnected"),
				reply: {
					via: "ui",
					response: {
						type: "extension_ui_response",
						id: req.id,
						confirmed: false,
					},
				},
			},
		),
		mark: "connect",
		exhibits: url ? [{ is: "link", name: name ?? "", url }] : [],
	};
}

export function askViewOf(e: WaitingEntry, t: TFunction, now: number): AskView {
	if (e.question) {
		const q = e.question;
		return {
			title: q.question,
			prose: true,
			exhibits: [],
			footnotes: [
				{
					text: t("space.questions.expires", {
						time: formatDateTime(q.expiresAt),
					}),
				},
			],
			body: {
				is: "questions",
				reqId: q.id,
				questions: [{ ...q }],
				reply: ([a]) => ({
					via: "question",
					reply: {
						// 选项文字在一张卡里不重复（服务端校验）
						selected: q.options.flatMap((o, i) =>
							a?.selected.includes(o.label) ? [i] : [],
						),
						text: a?.text ?? "",
					},
				}),
				dismiss: { via: "question", reply: "dismiss" },
			},
		};
	}
	if (e.resize) {
		const r = e.resize;
		return {
			mark: "size",
			title: t("attention.ask.title.resize"),
			says: r.reason,
			exhibits: [{ is: "size", resize: r }],
			...(r.mode === "swap"
				? { note: { text: t("attention.ask.note.swap"), tone: "warn" } }
				: {}),
			body: {
				is: "act",
				yes: t("attention.ask.act.resize.yes", { type: r.toType }),
				no: t("attention.ask.act.resize.no"),
				done: t("attention.ask.act.resize.done", { type: r.toType }),
				denied: t("attention.ask.act.resize.denied"),
				approve: { via: "resize", decision: "approve" },
				deny: { via: "resize", decision: "decline" },
				more: [],
			},
		};
	}
	const open = t("attention.ask.open");
	if (e.card) {
		const c = e.card;
		const req = c.request as unknown as ExtensionUiRequest | undefined;
		if (isDesktopAsk(c))
			return desktopView(c.title, t("attention.openComputer"), req, t);
		const mode = waitingAnswerOf(c);
		if (mode.kind === "confirm") {
			if (isMcp(mode.req)) return connectView(mode.req, t);
			return confirmView(mode.req, t, now, c.remaining);
		}
		if (mode.kind === "gate") return gateView(mode.req, mode.card, t);
		if (mode.kind === "select") {
			const { req: select } = mode;
			const send = (value: string): Reply => ({
				via: "ui",
				response: { type: "extension_ui_response", id: select.id, value },
			});
			const a = parseToolApproval(select);
			if (a) return approvalView(a, t, send);
			return {
				title: select.title,
				exhibits: [],
				body: choice(
					select.id,
					select.title,
					select.options.map((label, i) => {
						const description = select.optionDetails?.[i]?.description;
						return description ? { label, description } : { label };
					}),
					send,
				),
			};
		}
		const asked =
			!c.unclear &&
			req?.type === "extension_ui_request" &&
			typeof req.id === "string"
				? questionView(req)
				: null;
		const tap =
			asked &&
			mode.kind === "quick" &&
			tapView(mode.notificationId, mode.quick, req, t);
		if (tap) return tap;
		if (asked) return asked;
		if (mode.kind === "quick")
			return quickView(mode.notificationId, mode.quick, t);
		return goView(gateTitleLine(c.title, t) ?? c.title, open, c.summary);
	}
	const n = e.input;
	if (isDesktopAsk(n))
		return desktopView(
			n?.body ?? "",
			t("attention.ask.desk"),
			n?.request as unknown as ExtensionUiRequest | undefined,
			t,
		);
	const req = n?.request as unknown as ExtensionUiRequest | undefined;
	const tap = n && tapView(n.id, n.quickAnswer, req, t);
	if (tap) return tap;
	const asked = req && questionView(req);
	if (asked) return asked;
	if (n?.quickAnswer) return quickView(n.id, n.quickAnswer, t);
	return goView(n?.body?.split("\n", 1)[0] || t("attention.ask.stuck"), open);
}

/** 表单的题干在表单自己里面，卡上不另写标题；缩成一行、读屏时要说得出是哪个问题。 */
function formTitle(req: ExtensionUiRequestOf<"form">): string {
	const doc =
		"html" in req
			? parseAskHtml(req.html)
			: normalizeRpcFormSections(req.sections);
	return doc ? askFormTitle(doc) : "";
}

/** 列表里的一行：有几题的写第一题。 */
export function askLine(v: AskView): { text: string; count: number } {
	const questions = v.body.is === "questions" ? v.body.questions : [];
	return {
		text:
			v.title ||
			questions[0]?.question ||
			(v.body.is === "form" ? formTitle(v.body.req) : ""),
		count: questions.length,
	};
}

/** 侧栏里的一行：几题连着问的写第一题；没带原文的（审批、旧控制面）为 null。 */
export function askedLine(
	n: Pick<Schemas["Notification"], "request">,
): { text: string; count: number } | null {
	const view = n.request
		? questionView(n.request as unknown as ExtensionUiRequest)
		: null;
	if (view?.body.is !== "questions") return null;
	return askLine(view);
}
