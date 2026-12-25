/**
 * 作为成果留在对话里的工具结果：生成的图片、录好的录屏。回合结束后仍直接显示，不随整轮折叠收起，也不收成一行。
 * 经 `bash` 里的工具命令或 `write xd://…` 调用的同样算（与 `ToolView` 换成真实工具卡同一判断）。
 */
import { unwrapXdevResult, xdevCardOf } from "../../tool-render/tools/xdev";
import type { ToolResultLike } from "../../tool-render/types";
import { isRecord } from "../../tool-render/util";

/** 可能产出成果的工具：直接调用，或包在这两种派发工具里。 */
const MAYBE: Readonly<Record<string, true>> = {
	generate_image: true,
	desktop_record: true,
	computer_record: true,
	bash: true,
	write: true,
};

export function isMediaWork(
	name: string,
	args: unknown,
	result: ToolResultLike | undefined,
): boolean {
	if (!result || result.isError || !Object.hasOwn(MAYBE, name)) return false;
	const card = xdevCardOf({ name, args: isRecord(args) ? args : {}, result });
	const details = (card?.unwrap ? unwrapXdevResult(result) : result)?.details;
	switch (card?.tool ?? name) {
		case "generate_image":
			return true;
		case "desktop_record":
			// 只有 stop 的结果带录像路径
			return isRecord(details) && typeof details.path === "string";
		case "computer_record":
			return isRecord(details) && isRecord(details.recording);
		default:
			return false;
	}
}
