/**
 * 线程 orb 上文件的读取地址（`desktop_record` 卡片的录像、助手正文里内嵌与引用的本地文件，M51）。
 * 调用时读 store 快照，不给每张卡片 / 每个引用多加一个订阅：它们随转录重渲染时会重新取。
 * orb 的选取与 `useOrbOf` 相同（线程快照与索引里较新的一份）。
 */
import type { Orb } from "../api/client";
import { indexStore, peekThreadStore } from "../state/stores";
import { orbFileSource } from "./file-source";

/** 线程当前的 orb；线程没有 orb 或 orb 已删除时为 null。`offline`：orb 已停机，读文件走停机预览（不唤醒）。 */
export function threadOrb(
	threadId: string,
): { orbId: string; offline: boolean; canPreview: boolean } | null {
	const s = peekThreadStore(threadId)?.getState();
	const orbId = s?.thread?.orbId ?? s?.orb?.id;
	if (!orbId) return null;
	const fromIndex: Orb | undefined = indexStore.getState().orbs[orbId];
	const fromThread = s?.orb?.id === orbId ? s.orb : undefined;
	const orb =
		fromIndex && fromThread
			? fromIndex.stateChangedAt >= fromThread.stateChangedAt
				? fromIndex
				: fromThread
			: (fromIndex ?? fromThread);
	if (!orb || orb.state === "deleted") return null;
	const offline = orb.state === "stopped";
	return { orbId, offline, canPreview: offline || orb.state === "ready" };
}

/** 只接收 threadOrbFileUrl 返回的地址。会话留存件不依赖环境；环境文件即使状态随后改变也不能唤醒它。 */
export function threadVideoPreviewUrl(
	threadId: string,
	url: string,
): string | null {
	if (url.startsWith("/api/v1/threads/")) return url;
	return threadOrb(threadId)?.canPreview ? `${url}&bg=1` : null;
}

/**
 * 线程 orb 上文件的下载地址。orb 停机时走停机预览（与文件面板一致），打开转录不会唤醒它。线程没有 orb 或 orb 已删除时，
 * 会话附属文件（`local://` 等）读控制面留存的那一份，其它为 null。
 */
export function threadOrbFileUrl(
	threadId: string,
	path: string,
): string | null {
	const orb = threadOrb(threadId);
	if (!orb) {
		const dir = `~/.oryn/threads/${threadId}/`;
		return path.startsWith(dir)
			? `/api/v1/threads/${encodeURIComponent(threadId)}/session-files/content?path=${encodeURIComponent(path.slice(dir.length))}`
			: null;
	}
	return orbFileSource(orb.orbId, threadId, {
		offline: orb.offline,
	}).downloadUrl(path);
}
