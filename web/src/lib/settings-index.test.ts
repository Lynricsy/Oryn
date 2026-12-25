/** 界面文案里「设置 → X」指到的名字都真有：改了设置页的名字，提示语要跟着改。 */
import { expect, it } from "vitest";
import en from "../i18n/locales/en.json";
import zhCN from "../i18n/locales/zh-CN.json";
import { SETTINGS_SECTIONS } from "../pages/settings/registry";

function sentences(node: unknown): string[] {
	if (typeof node === "string") return [node];
	return node && typeof node === "object"
		? Object.values(node).flatMap(sentences)
		: [];
}

it.each([
	["zh-CN", zhCN, /设置 → /g],
	["en", en, /Settings → /g],
] as const)("%s：提示语里的设置页名字与目录一致", (_, locale, arrow) => {
	const names = SETTINGS_SECTIONS.map((id) => locale.settings[id]);
	const wrong = sentences(locale).flatMap((text) =>
		[...text.matchAll(arrow)]
			.map((m) => text.slice(m.index + m[0].length))
			.filter((rest) => !names.some((n) => rest.startsWith(n))),
	);
	expect(wrong).toEqual([]);
	// 只用一种写法，漏网的旧写法也算错
	expect(
		sentences(locale).filter((s) => /(设置|Settings) ?[›>] /.test(s)),
	).toEqual([]);
});
