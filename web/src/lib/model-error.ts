import type { TFunction } from "i18next";

/** 模型请求失败的大类，用来给一句说明；认不出时返回 undefined。 */
export type ModelErrorKind =
	| "quota"
	| "rateLimit"
	| "auth"
	| "network"
	| "server";

/** 先到先得。额度用完排在最前：各家用 402、403、429 都有，得先于限流和鉴权认出来（与 `internal/crosscheck/verdict.go` 一致）。 */
const KINDS: readonly [ModelErrorKind, RegExp][] = [
	[
		"quota",
		/^\D{0,20}402\b|insufficient[_ ](?:quota|balance|credits?|funds)|payment required|credit balance|usage[_ ]limit/i,
	],
	[
		"rateLimit",
		/^\D{0,20}(?:429|529)\b|rate.?limit|too many requests|overloaded/i,
	],
	[
		"auth",
		/^\D{0,20}40[13]\b|unauthori[sz]ed|invalid.{0,10}api.?key|authentication/i,
	],
	[
		"network",
		/\bE(?:CONN|TIMEDOUT|NOTFOUND|PIPE|AI_AGAIN)|socket|network|fetch failed|timed? ?out|connection (?:closed|reset|error)/i,
	],
	[
		"server",
		/^\D{0,20}5\d\d\b|internal server error|bad gateway|service unavailable/i,
	],
];

export function modelErrorKind(message: string): ModelErrorKind | undefined {
	return KINDS.find(([, re]) => re.test(message))?.[0];
}

/** 能直接当一句话显示的长度 */
const SHORT = 120;

/**
 * 一段出错原文写成给人看的样子：认得出原因的说人话，认不出但本来就短的照原文，长的、多行的、JSON 或网页只写「出错了」。
 * `detail` 是没有显示出来的原文，收在详情里；没有藏任何东西时省略。
 */
export function plainError(
	t: TFunction,
	raw: string,
): { text: string; detail?: string } {
	const message = raw.trim();
	if (message === "agent_crashed")
		return { text: t("threadState.agentCrashed") };
	const kind = modelErrorKind(message);
	if (kind)
		return { text: t(`transcript.modelError.${kind}`), detail: message };
	if (!message) return { text: t("transcript.modelError.unknown") };
	if (message.length <= SHORT && !/\n|[{[]\s*"|<[a-z!/]/i.test(message))
		return { text: message };
	return { text: t("transcript.modelError.unknown"), detail: message };
}
