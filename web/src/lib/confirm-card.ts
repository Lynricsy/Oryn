/**
 * 全局助手确认卡的结构化卡面（帧 `oryn.card`，`internal/coord/confirm_card.go` 的 `confirmCard`）：动作种类、对象名、
 * 涉及的时刻（UTC 毫秒）、出卡原因码、键值、参数全文、批准截止与改文件的前后对比。客户端按语言包把它写成一句说明 +
 * 一句原因 + 可折叠的详情，时间按本机（主人）的时区显示。只做防御式解析：字段缺失或类型不对时置空，没有卡面
 * （旧控制面、MCP 授权卡）时返回 null，卡片退回帧的 title / message。
 */

import type { TFunction } from "i18next";
import type { ExtensionUiRequest } from "../omp/types";
import { browserZone, describeRepeat } from "./schedule";

export interface ConfirmCardFact {
	key: string;
	value: string;
	/** 值的代码：语言包 `assistant.card.value.<key>.<code>` 有译文时显示译文（`value` 是英文原文或占位） */
	code?: string;
	/** 译文里要填的数 */
	nums?: Record<string, number>;
}

export interface ConfirmCardDiff {
	path: string;
	/** 统一 diff（带 `@@` 分段头）；没有改动或省略时为空串 */
	unified: string;
	created: boolean;
	deleted: boolean;
	/** 文件太大或不是文本：只有字节数 */
	omitted: boolean;
	beforeBytes: number;
	afterBytes: number;
}

export interface ConfirmCard {
	kind: string;
	object?: string;
	/** 接口的 `operationId`；不是接口操作、旧控制面的卡没有 */
	op?: string;
	/** 对谁做：查得到名字才有 `name` */
	target?: { kind: string; id?: string; name?: string };
	/** 出卡时数到的影响；没有就是没数，不等于 0 */
	effect?: { count: number; unit: string; samples: string[] };
	/** `none` 找不回来；`30d` 30 天内能恢复；`restore` 能从设置恢复；没有就是不知道 */
	recover?: string;
	/** Bot 填的金额，不是支付宝核实过的 */
	amount?: { value: string; currency: string };
	/** 对话里也没有全文 */
	fullTextUnavailable: boolean;
	/** 涉及的时刻（UTC 毫秒），如一次性定时的触发时间 */
	at?: number;
	/** 重复定时的规则（cron 或间隔） */
	repeat?: string;
	tz?: string;
	reason?: string;
	facts: ConfirmCardFact[];
	params?: string;
	/** 参数太长，`params` 不是全文 */
	paramsTruncated: boolean;
	/** 批准截止（UTC 毫秒）：到点仍未批准的卡过期、不执行 */
	deadline?: number;
	diff?: ConfirmCardDiff;
}

type Obj = Record<string, unknown>;

const isObj = (v: unknown): v is Obj =>
	typeof v === "object" && v !== null && !Array.isArray(v);
const str = (v: unknown): string | undefined =>
	typeof v === "string" && v !== "" ? v : undefined;
const ms = (v: unknown): number | undefined =>
	typeof v === "number" && Number.isFinite(v) && v > 0 ? v : undefined;

function parseEffect(v: unknown): ConfirmCard["effect"] {
	if (!isObj(v) || typeof v.count !== "number") return undefined;
	const unit = str(v.unit);
	return unit
		? {
				count: v.count,
				unit,
				samples: Array.isArray(v.samples)
					? v.samples.filter((s) => typeof s === "string")
					: [],
			}
		: undefined;
}

function parseTarget(v: unknown): ConfirmCard["target"] {
	const kind = isObj(v) ? str(v.kind) : undefined;
	return isObj(v) && kind
		? { kind, id: str(v.id), name: str(v.name) }
		: undefined;
}

function parseAmount(v: unknown): ConfirmCard["amount"] {
	const value = isObj(v) ? str(v.value) : undefined;
	const currency = isObj(v) ? str(v.currency) : undefined;
	return value && currency ? { value, currency } : undefined;
}

function parseDiff(v: unknown): ConfirmCardDiff | undefined {
	if (!isObj(v)) return undefined;
	const path = str(v.path);
	if (!path) return undefined;
	return {
		path,
		unified: typeof v.unified === "string" ? v.unified : "",
		created: v.created === true,
		deleted: v.deleted === true,
		omitted: v.omitted === true,
		beforeBytes: typeof v.beforeBytes === "number" ? v.beforeBytes : 0,
		afterBytes: typeof v.afterBytes === "number" ? v.afterBytes : 0,
	};
}

/** 帧带结构化卡面时返回它，否则 null。 */
export function parseConfirmCard(req: ExtensionUiRequest): ConfirmCard | null {
	if (req.method !== "confirm" || !("oryn" in req)) return null;
	const o: unknown = req.oryn;
	if (!isObj(o) || !isObj(o.card)) return null;
	const c = o.card;
	const kind = str(c.kind);
	if (!kind) return null;
	const facts = Array.isArray(c.facts)
		? c.facts.flatMap((f): ConfirmCardFact[] => {
				if (!isObj(f)) return [];
				const key = str(f.key);
				const value = str(f.value);
				const code = str(f.code);
				const nums = isObj(f.nums)
					? Object.fromEntries(
							Object.entries(f.nums).filter(
								(e): e is [string, number] => typeof e[1] === "number",
							),
						)
					: undefined;
				return key && value
					? [
							{
								key,
								value,
								...(code ? { code } : {}),
								...(nums ? { nums } : {}),
							},
						]
					: [];
			})
		: [];
	return {
		kind,
		object: str(c.object),
		op: str(c.op),
		target: parseTarget(c.target),
		effect: parseEffect(c.effect),
		recover: str(c.recover),
		amount: parseAmount(c.amount),
		fullTextUnavailable: c.fullTextUnavailable === true,
		at: ms(c.at),
		repeat: str(c.repeat),
		tz: str(c.tz),
		reason: str(c.reason),
		facts,
		params: str(c.params),
		paramsTruncated: c.paramsTruncated === true,
		deadline: ms(c.deadline),
		diff: parseDiff(c.diff),
	};
}

/** 接口操作打码后的全部参数（JSON，「详情」里地址后面那段）；没有参数、旧控制面的卡为 undefined。 */
export function requestArgs(card: ConfirmCard): string | undefined {
	const raw = card.facts.find((f) => f.key === "request")?.value;
	const at = raw?.indexOf("\n\n") ?? -1;
	return at < 0 ? undefined : raw?.slice(at + 2);
}

/** 键值的值要按语言包翻译的键：值是枚举（事项状态、定时模式、建立者）。 */
const VALUE_KEYS: Record<string, string> = {
	status: "workItems.status",
	newStatus: "workItems.status",
	mode: "assistant.card.value.mode",
	createdBy: "assistant.card.value.createdBy",
};

/** 一项键值的显示：键名取 `assistant.card.fact.<key>`；带代码的值取 `assistant.card.value.<key>.<code>`，枚举值取语言包，其余原样。 */
export function describeFact(
	f: ConfirmCardFact,
	t: TFunction,
): { label: string; value: string } {
	const base = VALUE_KEYS[f.key];
	const value = f.code
		? t(`assistant.card.value.${f.key}.${f.code}`, {
				...f.nums,
				defaultValue: f.value,
			})
		: base
			? t(`${base}.${f.value}`, { defaultValue: f.value })
			: f.value;
	return {
		label: t(`assistant.card.fact.${f.key}`, { defaultValue: f.key }),
		value,
	};
}

/** 卡面的标题：`assistant.card.title.<kind>`（参数 object）；没有对应文案时为 null。 */
export function cardTitle(
	card: ConfirmCard,
	t: TFunction,
	exists: (key: string) => boolean,
): string | null {
	const key = `assistant.card.title.${card.kind}`;
	return exists(key)
		? t(key as "assistant.card.title.api_call", { object: card.object ?? "" })
		: null;
}

/**
 * 卡面的一句中文说明：`assistant.card.kind.<kind>`（参数 object），带时刻时接「<时间> 运行一次」、带重复规则时接
 * 「<规则> 运行」。认不出的种类返回 null（卡片用帧的 message）。`when` 把毫秒格式化成本地时间。
 */
export function describeCard(
	card: ConfirmCard,
	t: TFunction,
	when: (ms: number) => string,
	exists: (key: string) => boolean,
): string | null {
	const key = `assistant.card.kind.${card.kind}`;
	if (!exists(key)) return null;
	const object = card.object ?? "";
	let line = t(key as "assistant.card.kind.api_call", { object });
	if (card.at !== undefined)
		line += t("assistant.card.when.once", { time: when(card.at) });
	else if (card.repeat) {
		const rule = describeRepeat(card.repeat, t);
		// 接在句子中间，英文短语的首字母小写；翻不了的规则照抄原文
		const repeat =
			rule === card.repeat
				? t("assistant.card.when.rule", { rule })
				: rule.charAt(0).toLowerCase() + rule.slice(1);
		line +=
			card.tz && card.tz !== browserZone()
				? t("assistant.card.when.repeatTz", { repeat, tz: card.tz })
				: t("assistant.card.when.repeat", { repeat });
	}
	return line;
}

/** 卡面给的不是全文，对话里也没有。 */
export const cutShort = (card: ConfirmCard): boolean =>
	card.fullTextUnavailable ||
	card.paramsTruncated ||
	card.diff?.omitted === true;

/** 出卡原因里要格外当心的（`internal/coord/confirm_card.go` 的 `reason*`）：删除、付款、对外公开与凭据、全局 Agent 配置。 */
const HIGH_REASONS: ReadonlySet<string> = new Set([
	"deletion",
	"api_condition",
	"payment",
	"api_sensitive",
	"agent_config",
]);

/** 动作本身就是删除的；出卡原因可能是别的（如「不是你发起的」）。 */
const DELETES: ReadonlySet<string> = new Set([
	"schedule_delete",
	"config_delete",
	"delete_skill",
]);

export function confirmLevel(card: ConfirmCard): "high" | "mid" {
	return DELETES.has(card.kind) ||
		(card.reason !== undefined && HIGH_REASONS.has(card.reason))
		? "high"
		: "mid";
}

/** 按钮上的动词；说不准做什么的写「允许」。 */
export function confirmVerb(card: ConfirmCard): "delete" | "pay" | "allow" {
	if (card.reason === "deletion" || DELETES.has(card.kind)) return "delete";
	return card.reason === "payment" ? "pay" : "allow";
}
