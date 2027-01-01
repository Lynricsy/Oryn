/** 从结果里挑一两行给收起的行用。只截取，不归纳。 */
import type { ToolResultLike } from "./types";
import { isRecord, resultTextOf, stripAnsi } from "./util";

const NOISE =
	/^(\[(exit code|cut:|took|next call|background|shell busy|\d+ lines).*|Command exited.*|\(\d+ omp frames.*|\d+$|ok$|---.*|===.*|[\s…=_\-~`{}()[\];,.^|]*)$/i;

function usable(result: ToolResultLike | undefined): string[] {
	const raw = resultTextOf(result);
	if (!raw) return [];
	return stripAnsi(raw.slice(-6000))
		.split("\n")
		.map((l) => l.replace(/\t/g, "  ").trimEnd())
		.filter((l) => !NOISE.test(l.trim()));
}

/** 报错的写法：行首（可带「路径:行号:」）就是错误字样，或整句说的是找不到、被拒绝。 */
const ERR_HEAD =
	/^\s*(?:\S+?(?::\d+(?::\d+)?:?|\(\d+,\d+\):)\s+(?:-\s+)?)?(?:\w*(?:Error|Exception)(?:\s*\[\w+\])?:|error(?:\[\w+\]|\s+TS\d+)?:|fatal:|panic:|\(fail\)|--- FAIL|FAIL\s|CONFLICT\b|[✗×✘]\s|错误[：:]|失败[：:])/i;
const ERR_SAYS =
	/\b(?:not found|no such file|permission denied|did not match|connection refused|timed out|cannot find)\b|没写进去|不存在/i;
/** 像源码的行：多半是搜索结果里碰巧带了这些字。 */
export const CODE =
	/[;{}]\s*$|=>|^\s*(?:\/\/|\*|const |let |return |if |func )|^\S*\d+[:-]\s*(?:\/\/|const |if |return |func )/;

export const isErrorLine = (l: string): boolean =>
	ERR_HEAD.test(l) || (ERR_SAYS.test(l) && !CODE.test(l));

/** 失败的关键几行：只取认得出是报错的；没有就不露，免得把别的输出当成原因。 */
export function errorLines(
	result: ToolResultLike | undefined,
	max = 2,
): string[] {
	return usable(result)
		.filter(isErrorLine)
		.slice(-max)
		.map((l) => l.trim().slice(0, 220));
}

export function wallTime(
	result: ToolResultLike | undefined,
): number | undefined {
	const d = result?.details;
	return isRecord(d) && typeof d.wallTimeMs === "number"
		? d.wallTimeMs
		: undefined;
}
