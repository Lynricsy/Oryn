import type { RpcTerminalInfo } from "../../omp/types";
import type { ThreadTerminalsState } from "../../state/terminals";

/** 终端自己的名字：shell 的程序名、agent 那条命令的首行，或会话的名字。 */
export function terminalTitle(info: RpcTerminalInfo): string {
	return info.title || info.kind;
}

const folder = (path: string): string =>
	path === "/" ? "/" : (path.replace(/\/+$/, "").split("/").pop() ?? path);

/**
 * 标签上的名字（按 `order`）。用户开的 shell 都叫 bash，写它正在跑的命令，没在跑时写所在文件夹；
 * 两者都来自窗口标题（`images/orb/bashrc`：提示符出现时是目录，命令开始时是命令行）。重名的从第二个起加数字。
 */
export function terminalLabels({
	order,
	terminals,
	titles,
}: Pick<ThreadTerminalsState, "order" | "terminals" | "titles">): Record<
	string,
	string
> {
	const seen = new Map<string, number>();
	const out: Record<string, string> = {};
	for (const id of order) {
		const e = terminals[id];
		if (!e) continue;
		let name = terminalTitle(e.info);
		if (e.info.kind === "shell") {
			// 已经结束的不再写命令：留在标题里的多半是 `exit`
			const title = (e.status === "live" && titles[id]?.trim()) || e.info.cwd;
			name = (/^[~/]/.test(title) ? folder(title) : title) || name;
		}
		const n = (seen.get(name) ?? 0) + 1;
		seen.set(name, n);
		out[id] = n > 1 ? `${name} ${n}` : name;
	}
	return out;
}
