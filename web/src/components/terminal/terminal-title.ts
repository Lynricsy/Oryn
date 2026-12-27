import type { RpcTerminalInfo } from "../../omp/types";

/** 终端在标签和提示里的名字。 */
export function terminalTitle(info: RpcTerminalInfo): string {
	return info.title || info.kind;
}
