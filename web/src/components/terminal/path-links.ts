/**
 * 终端输出里的「路径:行」链接：从一行文字里认出候选（`findPathLinks`），再到 orb 上核对它确实是线程内的文件
 * （`createPathResolver`）。核对只用不唤醒 orb 的请求；对不上任何文件的文字（时间、`主机:端口`、别处的路径）不成为链接。
 */
import { api, type Schemas, unwrap } from "../../api/client";
import {
	absoluteInRoots,
	fetchThreadRoots,
	type ThreadRoots,
} from "../../lib/thread-files";
import { defaultReadiness } from "../../state/terminals";

export interface PathHit {
	path: string;
	line: number;
	/** 在原文里的范围（UTF-16 下标，`end` 不含），连同 `:行[:列]` */
	start: number;
	end: number;
}

// 路径不含空白、引号、括号与冒号；`:行` 之后可以再有 `:列`
const HIT_RE =
	/(?:file:\/\/)?([^\s:"'`()<>{}|,;*?“”‘’（）：，。；]+):(\d{1,7})(?::\d{1,7})?(?![\w.])/g;
/** 没有扩展名也没有目录、但确实是文件的常见名字 */
const BARE_FILE_RE = /^(?:Make|Docker|Just|Gem|Rake|Container)file$/;
/** 一行里最多认几个，避免压缩成一行的产物拖慢悬停 */
const MAX_HITS = 20;

function looksLikeFile(path: string): boolean {
	if (path.startsWith("//") || path.endsWith("/")) return false;
	if (/^[\d.]+$/.test(path)) return false;
	return (
		path.includes("/") || /[^.]\.\w+$/.test(path) || BARE_FILE_RE.test(path)
	);
}

export function findPathLinks(text: string): PathHit[] {
	const out: PathHit[] = [];
	for (const m of text.matchAll(HIT_RE)) {
		let path = m[1] ?? "";
		let start = m.index;
		// `[src/a.ts:3]` 的左括号不属于路径（`app/[id]/page.tsx` 的属于）
		if (path.startsWith("[") && !path.includes("]")) {
			path = path.slice(1);
			start += 1;
		}
		const line = Number(m[2]);
		if (line < 1 || !looksLikeFile(path)) continue;
		out.push({ path, line, start, end: m.index + m[0].length });
		if (out.length >= MAX_HITS) break;
	}
	return out;
}

const RESULT_TTL_MS = 15_000;
const CACHE_MAX = 500;

async function statFile(
	orbId: string,
	threadId: string,
	path: string,
): Promise<boolean> {
	try {
		const e: Schemas["FsEntry"] = await unwrap(
			api.GET("/api/v1/orbs/{id}/fs/stat", {
				params: {
					path: { id: orbId },
					query: { path, thread: threadId, bg: true },
				},
			}),
		);
		return (
			e.type === "file" || (e.type === "symlink" && e.targetType === "file")
		);
	} catch {
		return false;
	}
}

/**
 * 路径 → 线程内文件的绝对路径；不是文件时为 null。相对路径依次按终端的起始目录、主仓库、各关联仓库解析，取第一个存在的。
 * 结果短暂缓存，在途的同一路径不重复查。
 */
export function createPathResolver(
	threadId: string,
	cwd: () => string | undefined,
): (path: string) => Promise<string | null> {
	const cache = new Map<
		string,
		{ at: number; value: Promise<string | null> }
	>();
	let roots: { orbId: string; at: number; value: Promise<ThreadRoots> } | null =
		null;
	const rootsOf = (orbId: string): Promise<ThreadRoots> => {
		if (
			!roots ||
			roots.orbId !== orbId ||
			Date.now() - roots.at >= RESULT_TTL_MS
		)
			roots = {
				orbId,
				at: Date.now(),
				value: fetchThreadRoots(orbId, threadId),
			};
		return roots.value;
	};

	const lookup = async (path: string): Promise<string | null> => {
		const { ready, orb } = defaultReadiness(threadId);
		if (!ready || !orb) return null;
		const r = await rootsOf(orb.id).catch(() => null);
		if (!r) return null;
		const bases = [cwd(), r.workdir, ...(r.linked ?? []).map((l) => l.path)];
		const tried = new Set<string>();
		for (const base of bases) {
			const abs = base ? absoluteInRoots(path, base, r) : null;
			if (!abs || tried.has(abs)) continue;
			tried.add(abs);
			if (await statFile(orb.id, threadId, abs)) return abs;
		}
		return null;
	};

	return (path) => {
		const known = cache.get(path);
		if (known && Date.now() - known.at < RESULT_TTL_MS) return known.value;
		if (cache.size >= CACHE_MAX) cache.clear();
		const value = lookup(path);
		cache.set(path, { at: Date.now(), value });
		return value;
	};
}
