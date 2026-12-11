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
): { orbId: string; offline: boolean } | null {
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
	return { orbId, offline: orb.state === "stopped" };
}

/**
 * 线程 orb 上文件的下载地址。线程没有 orb 或 orb 已删除时为 null；orb 停机时走停机预览（与文件面板一致），
 * 打开转录不会唤醒它。
 */
export function threadOrbFileUrl(
	threadId: string,
	path: string,
): string | null {
	const orb = threadOrb(threadId);
	if (!orb) return null;
	return orbFileSource(orb.orbId, threadId, {
		offline: orb.offline,
	}).downloadUrl(path);
}
