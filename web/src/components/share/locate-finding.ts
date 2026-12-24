import type { ShareFinding } from "../../api/share-queries";
import { peekThreadStore } from "../../state/stores";
import { revealEntry, revealWhenReady } from "../transcript/reveal";

/**
 * 定位扫描命中所在的消息，找到后调 `onFound`（关闭对话框）。早于已加载窗口（尾部订阅）的条目先向前补页，
 * 定位函数每次重试驱动翻页。
 */
export function locateFinding(
	threadId: string,
	f: Pick<ShareFinding, "entryId" | "seq">,
	onFound: () => void,
): boolean | Promise<boolean> {
	const target = { entryId: f.entryId, seq: f.seq };
	const windowStart = peekThreadStore(threadId)?.getState().windowStart ?? 0;
	if (f.seq > windowStart) {
		const found = revealEntry(threadId, target);
		if (found) onFound();
		return found;
	}
	return revealWhenReady(threadId, target).then((found) => {
		if (found) onFound();
		return found;
	});
}
