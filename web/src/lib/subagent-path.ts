/**
 * 子 agent 整页（`pages/SubagentPage.tsx`）的站内路径：`/t/<线程>/agent/<子 agent id>`；
 * 打开较早主会话里的同名存档时带 `?file=<存档路径>`（同 `subagentFileOf` 的 `file`）。
 */
export function subagentPath(
	threadId: string,
	id: string,
	file?: string,
): string {
	const path = `/t/${threadId}/agent/${encodeURIComponent(id)}`;
	return file ? `${path}?file=${encodeURIComponent(file)}` : path;
}
