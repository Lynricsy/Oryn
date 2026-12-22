/**
 * 线程内文件的路径换算：快速打开、内容搜索与终端路径链接共用。
 * 根来自 `GET /orbs/{id}/fs/roots`（`bg`，不唤醒 orb）：工作目录是主仓库，`linked` 是挂载的关联仓库。
 */
import { queryOptions } from "@tanstack/react-query";
import { api, type Schemas, unwrap } from "../api/client";
import { normalizePath, resolveLocalPath } from "./embed-target";
import { isWithin } from "./file-source";

export type ThreadRoots = Schemas["FsRoots"];

export function fetchThreadRoots(
	orbId: string,
	threadId: string,
	signal?: AbortSignal,
): Promise<ThreadRoots> {
	return unwrap(
		api.GET("/api/v1/orbs/{id}/fs/roots", {
			params: { path: { id: orbId }, query: { thread: threadId, bg: true } },
			signal,
		}),
	);
}

export function threadRootsQuery(orbId: string, threadId: string) {
	return queryOptions({
		queryKey: ["orb-fs-roots", orbId, threadId],
		retry: false,
		// 关联仓库可以在线程中途挂上
		staleTime: 30_000,
		queryFn: ({ signal }) => fetchThreadRoots(orbId, threadId, signal),
	});
}

/** 文件属于哪个根：主仓库（工作目录）、某个关联仓库，或只在主目录之下。 */
export type FileOwner =
	| { kind: "main" }
	| { kind: "linked"; name: string }
	| { kind: "home" };

/** 绝对路径所在的最深的根与根内相对路径；不在任何根之下时为 null。 */
export function locateFile(
	path: string,
	roots: ThreadRoots,
): { owner: FileOwner; rel: string } | null {
	const all: { owner: FileOwner; dir: string }[] = [
		{ owner: { kind: "main" }, dir: roots.workdir },
		...(roots.linked ?? []).map((l) => ({
			owner: { kind: "linked" as const, name: l.mountName },
			dir: l.path,
		})),
		{ owner: { kind: "home" }, dir: roots.home },
	];
	let best: (typeof all)[number] | undefined;
	for (const r of all)
		if (isWithin(path, r.dir) && (!best || r.dir.length > best.dir.length))
			best = r;
	if (!best) return null;
	return {
		owner: best.owner,
		rel: path === best.dir ? "" : path.slice(best.dir.length + 1),
	};
}

/** 任意写法（绝对、`~/…`、相对 `base`）→ 规整的绝对路径；不在线程的任何根之下时为 null。 */
export function absoluteInRoots(
	path: string,
	base: string,
	roots: ThreadRoots,
): string | null {
	const p = resolveLocalPath(path, base);
	if (p === null) return null;
	const abs = p.startsWith("~/")
		? normalizePath(`${roots.home}/${p.slice(2)}`)
		: p;
	return locateFile(abs, roots) ? abs : null;
}

/** 末尾的 `:行` / `:行:列` / `:行-行`：分出路径与行号（从 1 起）。 */
export function splitLineSuffix(text: string): { path: string; line?: number } {
	const m = /^(.*?[^:]):(\d{1,7})(?:[:-]\d*)?:?$/.exec(text);
	const line = Number(m?.[2]);
	return m && line > 0 ? { path: m[1] ?? "", line } : { path: text };
}
