/**
 * 内嵌引用（M51）的环境与本地文件定位。
 *
 * `EmbedEnv` 由助手正文（`MessageView` 的 `AssistantText`）按条目给出：线程、会话工作目录、该条目的快照、
 * 用户消息原子与只读标志（分享页）。本地文件的活读地址经线程 orb 的 `fs/file`（`lib/thread-orb`）：
 * orb 已删返回 null，已停机走停机预览（不唤醒）。相对路径以会话工作目录为基准；不知道时（旧会话没有 session 条目、
 * 也没有线程 cwd）取 orb 的工作目录（`fs/roots`，同一 orb / 线程只问一次）。
 */
import { useQuery } from "@tanstack/react-query";
import { ApiError, type Schemas } from "../../api/client";
import { useAssistantFiles } from "../../api/library-queries";
import { FILE_ID_RE } from "../../lib/attachments";
import { fileNameOf, resolveLocalPath } from "../../lib/embed-target";
import { orbFileSource } from "../../lib/file-source";
import { threadOrb, threadOrbFileUrl } from "../../lib/thread-orb";
import { uiStore } from "../../state/ui";
import type { AtomTable } from "./atoms";

export type EntryEmbed = Schemas["EntryEmbed"];

export interface EmbedEnv {
	threadId: string;
	/** Core 会话的工作目录（session 条目），没有时取线程 cwd；都没有时 undefined */
	cwd?: string;
	/** 只读（匿名分享页）：快照媒体照常，活读与控制面对象只显示文字，不发请求 */
	readOnly: boolean;
	/** 主线发言没有可供活读的文件系统。 */
	snapshotOnly?: boolean;
	/**
	 * Space 协调者的回复：只有本对话附件与共享文件的快照（控制面按归属判断），不活读。没有快照的媒体一律显示同一句说明，
	 * 不区分原因（不存在、不允许），也不写路径。
	 */
	libraryOnly?: boolean;
	/** 文件库文件的读取地址：没有快照的地方（房间、白板）直接读文件库；认不出文件时为 undefined */
	libraryUrl?(target: string): string | undefined;
	/** 地方小（提问卡）：artifact 卡片收成一行，不放缩略图 */
	compact?: boolean;
	/** 该条目的快照（`Entry.embeds`） */
	snapshots: readonly EntryEmbed[];
	/** 该条目之前用户消息里的原子 */
	atoms: AtomTable;
	/** 打开 artifact（线程页右面板）；不给时 artifact 卡片走站内路由 */
	openArtifact?(id: string): void;
	/** 在文件面板打开；不给时打开所在线程页的文件面板 */
	openFile?(path: string, line?: number): void;
	/** 不为了读文件叫醒环境：环境没醒时当作读不到 */
	passive?: boolean;
}

export function openEnvFile(env: EmbedEnv, path: string, line?: number): void {
	const at: [path: string, line?: number] =
		line === undefined ? [path] : [path, line];
	if (env.openFile) env.openFile(...at);
	else uiStore.getState().openFile(env.threadId, ...at);
}

/** 环境还在、只是没醒，而这里又不叫醒它。 */
export function keptAsleep(env: EmbedEnv): boolean {
	return env.passive === true && threadOrb(env.threadId)?.canPreview === false;
}

/** 快照：`target` 与 agent 写的原始目标精确相等。 */
export function snapshotOf(
	env: EmbedEnv,
	target: string,
): EntryEmbed | undefined {
	return env.snapshots.find((e) => e.target === target);
}

export interface LocalFile {
	/** 解析后的路径（绝对或 `~/…`）；还不知道基准时为 null */
	path: string | null;
	/** `path` 对应的写法（`paths` 里的一个，未解析） */
	written: string;
	/** 活读地址；只读页、没有 orb、orb 已删时为 null */
	url: string | null;
	/** 还在问 orb 的工作目录 */
	pending: boolean;
}

/**
 * 文件库文件在 `paths` 里的真实写法：链接对得上两个名字时（`a%20b` 可能是 `a b`，也可能名字里就有 `%20`），按 id 查文件库里
 * 登记的名字。只有一种写法、不是文件库的、查不到时为 undefined。`enabled` 为假时不查，也不用已经查到的。
 */
function useLibraryPath(
	paths: readonly string[],
	enabled: boolean,
): string | undefined {
	const raw = enabled && paths.length > 1 ? paths.at(-1) : undefined;
	const id = raw?.startsWith("~/library/")
		? FILE_ID_RE.exec(raw)?.[1]
		: undefined;
	const files = useAssistantFiles(undefined, !!id);
	const name = id && files.data?.find((f) => f.id === id)?.name;
	return name ? paths.find((p) => fileNameOf(p) === name) : undefined;
}

/**
 * 本地文件的路径与活读地址。`paths` 是目标可能指的路径（`localPaths`）：不止一个时逐个 stat，取第一个存在的，都不存在时用第一个；
 * 问到之前 `path` 是第一个、`url` 为 null。`enabled` 为假（只读页、流式中的段、已有快照）时不发任何请求，`url` 为 null。
 * `snapName` 是快照记下的文件名，`paths` 里取叫这个名字的。`named`：这处能给出文件库的文件（有快照或读取地址），名字要按文件库登记的来。
 */
export function useLocalFile(
	env: EmbedEnv,
	paths: readonly string[],
	enabled: boolean,
	named = false,
	snapName?: string,
	video = false,
): LocalFile {
	const library = useLibraryPath(paths, named && !env.readOnly);
	const known =
		(snapName && paths.find((p) => fileNameOf(p) === snapName)) || library;
	const direct = resolveLocalPath(paths[0] ?? "", env.cwd);
	const orb =
		enabled && !env.readOnly && !keptAsleep(env)
			? threadOrb(env.threadId)
			: null;
	// 视频后台预览前的路径解析也不能唤醒环境。冻结时用能直接解析的第一种写法。
	const canProbe = orb !== null && (!video || orb.canPreview);
	const needRoot = canProbe && direct === null;
	const root = useQuery({
		queryKey: ["orb-workdir", orb?.orbId, env.threadId, orb?.offline],
		queryFn: async () => {
			if (!orb) return null;
			const roots = await orbFileSource(orb.orbId, env.threadId, {
				offline: orb.offline,
				bg: video || undefined,
			}).roots();
			return roots[0]?.path ?? null;
		},
		enabled: needRoot,
		staleTime: Number.POSITIVE_INFINITY,
	});
	const base = direct === null ? (root.data ?? undefined) : env.cwd;
	const candidates = paths
		.map((p) => resolveLocalPath(p, base))
		.filter((p) => p !== null);
	const probing = canProbe && candidates.length > 1;
	const found = useQuery({
		queryKey: [
			"embed-path",
			orb?.orbId,
			env.threadId,
			orb?.offline,
			candidates,
		],
		queryFn: async () => {
			if (!orb) return null;
			const source = orbFileSource(orb.orbId, env.threadId, {
				offline: orb.offline,
				bg: video || undefined,
			});
			for (const p of candidates)
				try {
					await source.stat(p);
					return p;
				} catch (e) {
					// 只有明确没有这个文件才试下一个；断网、停机预览暂时读不到时由查询重试
					if (!(e instanceof ApiError && e.status < 500)) throw e;
				}
			return null;
		},
		enabled: probing,
		staleTime: 30_000,
	});
	const settling = probing && found.isPending;
	const path =
		(known && resolveLocalPath(known, base)) ??
		found.data ??
		candidates[0] ??
		null;
	return {
		path,
		written: known ?? paths[path === null ? 0 : candidates.indexOf(path)] ?? "",
		url: orb && path && !settling ? threadOrbFileUrl(env.threadId, path) : null,
		pending: (needRoot && root.isPending) || settling,
	};
}
