/**
 * 子 agent 整页（`pages/SubagentPage.tsx`）的站内路径：线程页地址（`workThreadPath`，`/t/<线程>` 或 Bot 线程的
 * `/assistant/b/<botId>/t/<线程>`）后接 `/agent/<子 agent id>`；
 * 打开较早主会话里的同名存档时带 `?file=<存档路径>`（同 `subagentFileOf` 的 `file`）。
 */
export function subagentPath(
	threadPath: string,
	id: string,
	file?: string,
): string {
	const path = `${threadPath}/agent/${encodeURIComponent(id)}`;
	return file ? `${path}?file=${encodeURIComponent(file)}` : path;
}
