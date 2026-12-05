/**
 * Bot 主线右栏「它的电脑」那一行的状态（M48 S5）：只读 `GET bots/{id}/computer` 与实时 orb，不唤醒。
 * 判定顺序：不用电脑 → 还没有 / 已不在 → 录演示中 → 等你操作 / 你接管着 → 正在用 → 空闲 → 休眠 → 启动中 / 失败。
 * 看的是这个 Bot 自己的屏（`computer.screen`，缺省 main）：orb 没有上报 `screens[]` 时就地合成 main 项（桌面取顶层
 * `orb.desktop`）；共享电脑上它的屏还没上报过时按休眠算（同电脑页的屏幕切换器）。屏的状态复用 `screenStatus`。
 */
import { type BotComputer, bindingChoice } from "../../api/bot-queries";
import type { Orb, OrbState } from "../../api/client";
import {
	MAIN_SCREEN,
	type OrbScreen,
	screenDesktop,
	screenOf,
} from "../../lib/desktop-screens";
import { screenStatus } from "../desktop/ScreenSwitcher";

export type ComputerLine =
	| "unused"
	| "none"
	| "gone"
	| "recording"
	| "ask"
	| "user"
	| "busy"
	| "idle"
	| "asleep"
	| "starting"
	| "failed";

/** 冻结 / 停机（含过渡中）都算休眠：电脑没在运行，用到时才唤醒。 */
const ASLEEP: Partial<Record<OrbState, true>> = {
	freezing: true,
	frozen: true,
	stopping: true,
	stopped: true,
};

/** 这个 Bot 的屏：orb 上报了就用上报的；没有 `screens[]` 时 main 按 orb 本身算，非 main 屏按休眠算。 */
function ownScreen(orb: Orb, id: string): OrbScreen {
	return (
		screenOf(orb, id) ??
		(id === MAIN_SCREEN
			? { id, state: "ready", desktop: orb.desktop }
			: { id, state: "parked" })
	);
}

export function computerLine(
	computer: BotComputer,
	orb: Orb | undefined,
): ComputerLine {
	const binding = computer.binding ? bindingChoice(computer.binding) : "shared";
	if (binding === "none") return "unused";
	// 实时 orb 的推送先于状态接口
	const state = orb?.state ?? computer.state;
	if (!computer.orbId || state === "deleting" || state === "deleted")
		return binding === "own" ? "gone" : "none";
	if (state === "failed") return "failed";
	if (state === undefined || ASLEEP[state]) return "asleep";
	if (state !== "ready") return "starting";
	// 就绪但实时列表里还没有这台 orb：读不到屏与控制状态
	if (!orb) return "idle";
	const id = computer.screen ?? MAIN_SCREEN;
	const screen = ownScreen(orb, id);
	const status = screenStatus(orb, screen);
	if (status === "parked") return "asleep";
	// 屏失败时控制面会重启它
	if (status === "starting" || status === "restarting") return "starting";
	const control = (screenDesktop(orb, id) ?? screen.desktop)?.control;
	if (control?.demo?.state === "recording") return "recording";
	if (control?.state === "ask") return "ask";
	if (control?.userHeld) return "user";
	if (control?.state === "agent") return "busy";
	return "idle";
}
