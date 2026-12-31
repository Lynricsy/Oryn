/**
 * omp 会话内部地址 `local://<相对路径>` 在线程 orb 上的位置。omp 把它解析到会话的产物目录（会话文件去掉 `.jsonl`）
 * 下的 `local/`（`internal-urls/local-root.ts` 的 `resolveLocalRoot`）；子 agent 接管父会话的产物目录
 * （`task/executor.ts` 的 `adoptArtifactManager`），嵌套逐层相同，所以根目录总是顶层主会话的。
 * 线程的会话目录是 orb 上的 `~/.oryn/threads/<线程 id>/`，条目的 `file` 是相对它的会话文件路径
 * （主会话 `<名>.jsonl`，子 agent `<名>/…jsonl`）。
 */

import type { SpotlightRecord } from "./spotlight";

/** 某个条目或在途结果所属的会话文件：工具调用 id → 结果条目的 `file`，外加分支末端的主会话文件（在途结果用它）。 */
export interface SessionFiles {
	byTool: ReadonlyMap<string, string>;
	byMention?: ReadonlyMap<string, string>;
	spotlight?: ReadonlyMap<string, SpotlightRecord>;
	main?: string;
}

const LOCAL_PREFIX = "local://";
const THREAD_ID = /^[A-Za-z0-9_-]+$/;

/**
 * `local://` 地址对应的 orb 路径（`~/…`，orb 文件接口接受这种写法）。`file` 是这条结果所属的会话文件
 * （相对会话目录）。不是 `local://`、缺会话文件、相对路径为空或想跳出根目录（`..`、绝对路径、反斜杠、
 * 控制字符、坏的百分号编码）时 null。
 */
export function localUrlPath(
	threadId: string,
	file: string | undefined,
	url: string,
): string | null {
	if (!url.startsWith(LOCAL_PREFIX) || !file || !THREAD_ID.test(threadId))
		return null;
	// 主会话 `<名>.jsonl` 的产物目录是 `<名>`；子 agent 的文件就在这个目录里（`<名>/…`），第一段即是它
	const slash = file.indexOf("/");
	const base =
		slash >= 0
			? file.slice(0, slash)
			: file.endsWith(".jsonl")
				? file.slice(0, -".jsonl".length)
				: "";
	if (!base || base === "." || base === "..") return null;
	let rel: string;
	try {
		rel = decodeURIComponent(url.slice(LOCAL_PREFIX.length));
	} catch {
		return null;
	}
	// biome-ignore lint/suspicious/noControlCharactersInRegex: 路径里的控制字符一律拒绝
	if (!rel || rel.startsWith("/") || /[\\\u0000-\u001f]/.test(rel)) return null;
	const parts = rel.split("/");
	if (parts.some((p) => p === "" || p === "." || p === "..")) return null;
	return `~/.oryn/threads/${threadId}/${base}/local/${rel}`;
}
