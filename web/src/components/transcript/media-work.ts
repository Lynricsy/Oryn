/**
 * 作为成果留在对话里的工具结果：生成的媒体、录好的录屏。回合结束后仍直接显示，不随整轮折叠收起，也不收成一行。
 * 经 `bash` 里的工具命令或 `write xd://…` 调用的同样算（与 `ToolView` 换成真实工具卡同一判断）。脚本里除了录屏还有
 * 别的命令时，录像各自成为成果，脚本本身仍是一张收起的卡。
 */
import type { ComponentType } from "react";
import { ComputerRecordResult } from "../../tool-render/tools/computer-record";
import { DesktopRecordResult } from "../../tool-render/tools/desktop-record";
import {
	toolCommandsOf,
	unwrapXdevResult,
	xdevCardOf,
} from "../../tool-render/tools/xdev";
import type { ToolRenderProps, ToolResultLike } from "../../tool-render/types";
import {
	hasEvalMediaPaths,
	isRecord,
	isResultImage,
} from "../../tool-render/util";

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
	name: string;
	Result: ComponentType<ToolRenderProps>;
	args: Record<string, unknown>;
	result: ToolResultLike;
}

/** 生成的媒体留在工具卡里展开显示；录像代替工具卡，或跟在脚本的卡片后面（`script`）。 */
export type MediaWork =
	| { kind: "inline" }
	| { kind: "recording"; recordings: RecordingWork[]; script: boolean };

/** 停止录制的结果；开始录制、details 残缺时为 null。 */
function recordingOf(
	name: string,
	args: Record<string, unknown>,
	result: ToolResultLike,
): RecordingWork | null {
	const { details } = result;
	if (!isRecord(details)) return null;
	if (name === "desktop_record" && typeof details.path === "string")
		return { name, Result: DesktopRecordResult, args, result };
	if (name === "computer_record" && isRecord(details.recording))
		return { name, Result: ComputerRecordResult, args, result };
	return null;
}

/** 19.9 的内联图片不进 mediaPaths。只认生成或取回图片的成功事件，不猜代码、输出或普通截图。 */
function hasImageEvent(events: unknown): boolean {
	return (
		Array.isArray(events) &&
		events.some(
			(e) =>
				isRecord(e) &&
				e.op === "media" &&
				!e.error &&
				typeof e.detail === "string" &&
				/^media\.(?:image\.\w+|job\.(?:run|get))\(/.test(e.detail),
		)
	);
}

export function mediaWorkOf(
	name: string,
	args: unknown,
	outer: ToolResultLike | undefined,
): MediaWork | null {
	if (!outer) return null;
	if (name === "eval") {
		const { details, content } = outer;
		if (!isRecord(details)) return null;
		if (hasEvalMediaPaths(details)) return { kind: "inline" };
		if (!content.some(isResultImage)) return null;
		return hasImageEvent(details.statusEvents) ||
			(Array.isArray(details.cells) &&
				details.cells.some(
					(cell) => isRecord(cell) && hasImageEvent(cell.statusEvents),
				))
			? { kind: "inline" }
			: null;
	}
	if (!Object.hasOwn(MAYBE, name)) return null;
	const outerArgs = isRecord(args) ? args : {};
	const card = xdevCardOf({ name, args: outerArgs, result: outer });
	if (name === "bash" && !card) {
		// 各命令看自己的退出码：录像录好了，脚本后面的命令失败也不影响它
		const recordings = toolCommandsOf(outer.details).flatMap((c) => {
			const rec =
				c.exitCode === 0 &&
				recordingOf(c.tool, c.args ?? {}, {
					content: [],
					details: c.inner,
				});
			return rec ? [rec] : [];
		});
		return recordings.length > 0
			? { kind: "recording", recordings, script: true }
			: null;
	}
	if (outer.isError) return null;
	const tool = card?.tool ?? name;
	if (tool === "generate_image") return { kind: "inline" };
	const result = (card?.unwrap ? unwrapXdevResult(outer) : outer) ?? outer;
	const rec = recordingOf(tool, card?.args ?? outerArgs, result);
	return rec ? { kind: "recording", recordings: [rec], script: false } : null;
}

export function isMediaWork(
	name: string,
	args: unknown,
	result: ToolResultLike | undefined,
): boolean {
	return mediaWorkOf(name, args, result) !== null;
}
