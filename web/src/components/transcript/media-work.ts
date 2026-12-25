/**
 * 作为成果留在对话里的工具结果：生成的图片、录好的录屏。回合结束后仍直接显示，不随整轮折叠收起，也不收成一行。
 * 经 `bash` 里的工具命令或 `write xd://…` 调用的同样算（与 `ToolView` 换成真实工具卡同一判断）。
 */
import type { ComponentType } from "react";
import { ComputerRecordResult } from "../../tool-render/tools/computer-record";
import { DesktopRecordResult } from "../../tool-render/tools/desktop-record";
import { unwrapXdevResult, xdevCardOf } from "../../tool-render/tools/xdev";
import type { ToolRenderProps, ToolResultLike } from "../../tool-render/types";
import { isRecord } from "../../tool-render/util";

/** 可能产出成果的工具：直接调用，或包在这两种派发工具里。 */
const MAYBE: Readonly<Record<string, true>> = {
	generate_image: true,
	desktop_record: true,
	computer_record: true,
	bash: true,
	write: true,
};

/** 录好的录屏：不套工具卡，直接以 `Result` 渲染真实工具的参数与结果。 */
export interface RecordingWork {
	kind: "recording";
	name: string;
	Result: ComponentType<ToolRenderProps>;
	args: Record<string, unknown>;
	result: ToolResultLike;
}

export type MediaWork = { kind: "image" } | RecordingWork;

export function mediaWorkOf(
	name: string,
	args: unknown,
	outer: ToolResultLike | undefined,
): MediaWork | null {
	if (!outer || outer.isError || !Object.hasOwn(MAYBE, name)) return null;
	const outerArgs = isRecord(args) ? args : {};
	const card = xdevCardOf({ name, args: outerArgs, result: outer });
	const result = (card?.unwrap ? unwrapXdevResult(outer) : outer) ?? outer;
	const { details } = result;
	const tool = card?.tool ?? name;
	const recording = (Result: RecordingWork["Result"]): RecordingWork => ({
		kind: "recording",
		name: tool,
		Result,
		args: card?.args ?? outerArgs,
		result,
	});
	switch (tool) {
		case "generate_image":
			return { kind: "image" };
		case "desktop_record":
			// 只有 stop 的结果带录像路径
			return isRecord(details) && typeof details.path === "string"
				? recording(DesktopRecordResult)
				: null;
		case "computer_record":
			return isRecord(details) && isRecord(details.recording)
				? recording(ComputerRecordResult)
				: null;
		default:
			return null;
	}
}

export function isMediaWork(
	name: string,
	args: unknown,
	result: ToolResultLike | undefined,
): boolean {
	return mediaWorkOf(name, args, result) !== null;
}
