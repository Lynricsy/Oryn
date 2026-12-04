/**
 * 每 Bot 一块屏（M45）：屏幕 id 与 orb 上各屏桌面镜像的取法。
 * - `main` 是原有的那块屏，桌面镜像在顶层 `orb.desktop`；其余屏在 `orb.screens[]`
 *   （只在共享的助手电脑上出现过非 main 屏后才有，`main` 在前）。
 * - 请求只在非 main 屏时带 `screen` 查询参数：线程 orb 与独立电脑的请求与单屏时完全相同。
 * - 共享电脑上主 Bot 的屏是 `main`，专职 Bot 的屏 id 是它的 `shortId`。
 */
import type { Orb, Schemas } from "../api/client";

export const MAIN_SCREEN = "main";

export type OrbScreen = Schemas["OrbScreen"];
export type OrbScreenState = Schemas["OrbScreenState"];

/** openapi-fetch 的 `params` 片段：main 屏不带查询参数。 */
export function screenQuery(screen: string): { query?: { screen: string } } {
	return screen === MAIN_SCREEN ? {} : { query: { screen } };
}

/** 屏在 `orb.screens[]` 里的那一项；orb 没有上报多屏或没有这块屏时为 undefined。 */
export function screenOf(orb: Orb, screen: string): OrbScreen | undefined {
	return orb.screens?.find((s) => s.id === screen);
}

/** 屏的桌面镜像：main 取顶层 `orb.desktop`，其余取 `screens[]` 里那一项的 `desktop`。 */
export function screenDesktop(
	orb: Orb,
	screen: string,
): Orb["desktop"] | undefined {
	return screen === MAIN_SCREEN ? orb.desktop : screenOf(orb, screen)?.desktop;
}
