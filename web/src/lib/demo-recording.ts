/**
 * 演示模式（M47 C 入口二）：主人在 Bot 的电脑页点「录一段演示」，控制面代主人接管这个 Bot 的屏并开始录制
 * （`POST bots/{id}/computer/demo/start`）；录制状态随这块屏的 `control.demo` 推送（`recording` 带开始时间，
 * 交还 / 自动交还 / park / 10 分钟到点后变 `stopped`，等 stop 取走）。停下（`…/demo/stop`）后视频存进这个 Bot 主线的
 * 文件库，主人再选「让 X 学成技能」（在主线以主人身份发固定消息，视频作附件）或「丢弃」（删掉文件库里的视频）。
 */
import { ensureBotMain } from "../api/bot-queries";
import type { Orb, Schemas } from "../api/client";
import { realtime } from "../realtime/socket";
import { isThreadBusy, promptFrame } from "../state/actions";
import { getThreadStore } from "../state/stores";
import { screenDesktop } from "./desktop-screens";
import { learnFromDemoMessage } from "./learn-from-demo";

export type DemoState = Schemas["OrbDesktopDemo"];
export type DemoResult = Schemas["BotComputerDemoResult"];

/** 单次演示录制的时长上限（与 orbd 的 recordMaxDuration 一致）。 */
export const DEMO_MAX_MS = 10 * 60_000;

/** orb 上 `screen` 这块屏的演示录制状态；没有为 undefined。 */
export function demoOf(
	orb: Orb | undefined,
	screen: string,
): DemoState | undefined {
	return orb ? screenDesktop(orb, screen)?.control?.demo : undefined;
}

/** 已录时长 `m:ss`（负数按 0）。 */
export function formatDemoElapsed(ms: number): string {
	const s = Math.max(0, Math.floor(ms / 1000));
	return `${Math.floor(s / 60)}:${String(s % 60).padStart(2, "0")}`;
}

/**
 * 「让 X 学成技能」：在 Bot `botId` 的主线以主人身份发一条固定消息（与附件菜单「当作演示学成技能」同一句），
 * 视频 `fileId`（已在这条主线的文件库里）作附件；Bot 忙时排队，不打断。返回主线 id。
 */
export async function sendDemoToBot(
	botId: string,
	fileId: string,
): Promise<string> {
	const thread = await ensureBotMain(botId);
	const busy = isThreadBusy(getThreadStore(thread.id).getState());
	await realtime.cmd(
		thread.id,
		promptFrame(
			busy ? "follow_up" : "prompt",
			learnFromDemoMessage(),
			[],
			[],
			[fileId],
		),
	);
	return thread.id;
}
