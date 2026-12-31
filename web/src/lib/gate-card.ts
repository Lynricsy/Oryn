/**
 * 守门人确认卡（M42 `gate_review`）：控制面把待批动作作为 select 请求挂到对话上，`oryn` 字段是卡面
 * （`internal/coord/gate.go` 的 `gateCardFrame`）。作答仍是 select 的标准应答，值是所选选项的原文。
 * 这里只做防御式解析：字段缺失或类型不对时置空，由卡片优雅降级。
 */
import type { TFunction } from "i18next";
import type { ExtensionUiRequest } from "../omp/types";

export const GATE_ACTION = "gate_review";
/** 控制面固定的英文选项（`gateOptApprove` / `gateOptDeny`）；「批准并记住」的选项文字是要保存的那句说明。 */
export const GATE_OPT_APPROVE = "Approve once";
export const GATE_OPT_DENY = "Deny";

export const GATE_WARNINGS = [
	"irreversible",
	"account_security",
	"shares_outside",
	"over_quota",
] as const;
export type GateWarning = (typeof GATE_WARNINGS)[number];

export const GATE_FLOORS = [
	"financial",
	"account_security",
	"deletion",
	"tool_rule",
] as const;
export type GateFloor = (typeof GATE_FLOORS)[number];

export const GATE_QUOTAS = [
	"hourly",
	"new_recipients_daily",
	"per_message",
	// M44：所有 Bot 合计的总上限
	"total_hourly",
	"total_new_recipients_daily",
] as const;
export type GateQuota = (typeof GATE_QUOTAS)[number];

export const GATE_SOURCES = [
	"owner_identity",
	"owner_mentioned",
	"seen_in_tool_results",
	"unseen",
] as const;
export type GateSource = (typeof GATE_SOURCES)[number];

/** 触发来源：owner 主人亲发；schedule 定时；automatic 其它自动消息（回报、触发规则，label 是头行）。 */
export interface GateTrigger {
	kind: "owner" | "schedule" | "automatic";
	scheduleId?: string;
	scheduleName?: string;
	label?: string;
}

export interface GateAudience {
	recipients: number;
	internal: number;
	external: number;
	new: number;
}

export interface GateTarget {
	kind: string;
	value: string;
	source?: GateSource;
	internal: boolean;
	new: boolean;
}

export interface GateCard {
	reviewId?: string;
	/** 卡创建时间（毫秒），用来算等待时长。 */
	createdAt?: number;
	choices?: string;
	remember?: string;
	rememberSchedule?: string;
	surface?: string;
	target?: string;
	actionDescription?: string;
	/** 控制面写的理由；确定性路径是英文，显示前经 `localizeGateReason` 本地化。 */
	reason?: string;
	/** 判定路径（`floor` / `quota` / `tool_ask` / `ask_mode` / `insisted` / `review_failed` …） */
	path?: string;
	floor?: GateFloor;
	quota?: GateQuota;
	prominent: boolean;
	whoSeesIt?: string;
	audience?: GateAudience;
	targets: GateTarget[];
	/** 来源标签摘要：按固定顺序排好的 [标签, 目标数]。 */
	sources: [GateSource, number][];
	args?: string;
	argsTruncated: boolean;
	trigger?: GateTrigger;
	warnings: GateWarning[];
	reviewError?: string;
}

export type GateOptionKind = "approve" | "remember" | "deny" | "other";

type Obj = Record<string, unknown>;

const isObj = (v: unknown): v is Obj =>
	typeof v === "object" && v !== null && !Array.isArray(v);
const str = (v: unknown): string | undefined =>
	typeof v === "string" && v !== "" ? v : undefined;
const num = (v: unknown): number =>
	typeof v === "number" && Number.isFinite(v) ? v : 0;
function oneOf<T extends string>(
	list: readonly T[],
	v: unknown,
): T | undefined {
	return list.find((x) => x === v);
}

function parseTrigger(v: unknown): GateTrigger | undefined {
	if (!isObj(v)) return undefined;
	const kind = oneOf(["owner", "schedule", "automatic"] as const, v.kind);
	if (!kind) return undefined;
	return {
		kind,
		scheduleId: str(v.scheduleId),
		scheduleName: str(v.scheduleName),
		label: str(v.label),
	};
}

function parseAudience(v: unknown): GateAudience | undefined {
	if (!isObj(v)) return undefined;
	return {
		recipients: num(v.recipients),
		internal: num(v.internal),
		external: num(v.external),
		new: num(v.new),
	};
}

function parseTargets(v: unknown): GateTarget[] {
	if (!Array.isArray(v)) return [];
	return v.flatMap((t) => {
		const value = isObj(t) ? str(t.value) : undefined;
		if (!isObj(t) || !value) return [];
		return [
			{
				kind: str(t.kind) ?? "",
				value,
				source: oneOf(GATE_SOURCES, t.source),
				internal: t.internal === true,
				new: t.new === true,
			},
		];
	});
}

function parseSources(v: unknown): [GateSource, number][] {
	if (!isObj(v)) return [];
	return GATE_SOURCES.flatMap((s): [GateSource, number][] => {
		const n = num(v[s]);
		return n > 0 ? [[s, n]] : [];
	});
}

/** 帧是守门人卡时返回卡面，否则 null（不认识的 action 走原有的 select 卡）。 */
export function parseGateCard(req: ExtensionUiRequest): GateCard | null {
	if (req.method !== "select" || !("oryn" in req)) return null;
	const o: unknown = req.oryn;
	if (!isObj(o) || o.action !== GATE_ACTION) return null;
	const warnings = Array.isArray(o.warnings)
		? GATE_WARNINGS.filter((w) => (o.warnings as unknown[]).includes(w))
		: [];
	return {
		reviewId: str(o.reviewId),
		createdAt: num(o.createdAt) || undefined,
		choices: str(o.choices),
		remember: str(o.remember),
		rememberSchedule: str(o.rememberSchedule),
		surface: str(o.surface),
		target: str(o.target),
		actionDescription: str(o.actionDescription),
		reason: str(o.reason),
		path: str(o.path),
		floor: oneOf(GATE_FLOORS, o.floor),
		quota: oneOf(GATE_QUOTAS, o.quota),
		prominent: o.prominent === true,
		whoSeesIt: str(o.whoSeesIt),
		audience: parseAudience(o.audience),
		targets: parseTargets(o.targets),
		sources: parseSources(o.sources),
		args: typeof o.args === "string" ? o.args : undefined,
		argsTruncated: o.argsTruncated === true,
		trigger: parseTrigger(o.trigger),
		warnings,
		reviewError: str(o.reviewError),
	};
}

export function gateOptionKind(card: GateCard, opt: string): GateOptionKind {
	if (opt === GATE_OPT_APPROVE) return "approve";
	if (opt === GATE_OPT_DENY) return "deny";
	if (card.remember && opt === card.remember) return "remember";
	return "other";
}

/** 卡上给出的选项：按帧的顺序；参数看不全时只留「拒绝」（看不全不让批）。 */
export function gateOptions(card: GateCard, options: string[]): string[] {
	return card.argsTruncated
		? options.filter((o) => gateOptionKind(card, o) === "deny")
		: options;
}

/** 参数全文按 JSON 缩进；解析不了（截断或不是 JSON）时原样。 */
export function formatGateArgs(args: string): { text: string; json: boolean } {
	try {
		return { text: JSON.stringify(JSON.parse(args), null, 2), json: true };
	} catch {
		return { text: args, json: false };
	}
}

const HIGH_WARNINGS: ReadonlySet<GateWarning> = new Set([
	"irreversible",
	"account_security",
	"shares_outside",
]);
const HIGH_FLOORS: ReadonlySet<GateFloor> = new Set([
	"financial",
	"account_security",
	"deletion",
]);

/** 轻重只看控制面标的底线、警示与醒目标记；超限额、主人设为每次都问的工具算一般。 */
export function gateLevel(card: GateCard): "high" | "mid" {
	return card.prominent ||
		(card.floor !== undefined && HIGH_FLOORS.has(card.floor)) ||
		card.warnings.some((w) => HIGH_WARNINGS.has(w))
		? "high"
		: "mid";
}

/** 守门人卡的一句话标题，按界面语言写，不用帧里的英文 `title`。 */
export function gateHeading(card: GateCard, t: TFunction): string {
	const what = card.actionDescription ?? card.target;
	return what ? t("ui.gate.wants", { what }) : t("ui.gate.head");
}

/** 只有文字、没有卡面的地方（通知正文、排队的卡）：同 `internal/uiprompt` 的 `GateTitle`；不是守门人请求时为 null。 */
const GATE_TITLE = "The bot wants to act outside Oryn: ";
export function gateLine(
	text: string | undefined,
	t: TFunction,
): string | null {
	return text?.startsWith(GATE_TITLE)
		? t("ui.gate.wants", { what: text.slice(GATE_TITLE.length) })
		: null;
}

/** 只要标题那一行：排队的卡把理由接在标题后面，列表里另有一行写理由。 */
export const gateTitleLine = (text: string, t: TFunction): string | null =>
	gateLine(text.split("\n", 1)[0], t);
