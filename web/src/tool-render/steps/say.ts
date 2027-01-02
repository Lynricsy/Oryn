/** 步骤里的短句（`toolRender.step.*`）。读数和标题多在组件外拼，直接取当前界面语言。 */
import type { ParseKeys } from "i18next";
import i18n from "../../i18n";

type StepKey =
	Extract<
		ParseKeys,
		`toolRender.step.${string}`
	> extends `toolRender.step.${infer K}`
		? K
		: never;

export const say = (
	key: StepKey,
	vars?: Record<string, string | number>,
): string => i18n.t(`toolRender.step.${key}` as never, vars as never);

/** 按名字查的那几张表（工具、动作、参数……）；表里没有就是 undefined。 */
export function named(
	table:
		| "name"
		| "verb"
		| "inner"
		| "grouped"
		| "threadState"
		| "memory"
		| "arg",
	key: string,
): string | undefined {
	const at = `toolRender.step.${table}.${key}`;
	return key && i18n.exists(at) ? String(i18n.t(at as never)) : undefined;
}
