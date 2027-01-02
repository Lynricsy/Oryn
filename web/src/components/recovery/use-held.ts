/** 转录里等额度的那张卡：现在按哪份状态画、挂在哪条失败下面。 */
import { useMemo, useState } from "react";
import { type Recovery, turnHeld } from "../../lib/recovery";
import { useIndex } from "../../state/stores";
import type { BubbleRow } from "../transcript/bubble-rows";

/**
 * 卡照哪份状态画。开始接着做以后，控制面不再给登记，而模型还没写出第一个字：这一会儿卡留着，写「马上接着做」，
 * 等新内容来了再换下（见 {@link heldRow}），中间不空一下。
 */
export function useHeldRecovery(
	threadId: string,
	working: boolean,
	/** 主人自己又发了一条：不是接着做，卡当场撤 */
	sending: boolean,
): Recovery | undefined {
	const now = useIndex((s) => s.threads[threadId]?.recovery);
	const [last, setLast] = useState(now);
	if (now ? now !== last : last !== undefined && (!working || sending))
		setLast(now);
	const going =
		!now && working && !sending && turnHeld(last) ? last : undefined;
	return useMemo(
		() => (going ? { ...going, phase: "resuming", actions: [] } : now),
		[going, now],
	);
}

/** 卡挂在哪一行：最后那条失败，而且后面还没有新内容。 */
export function heldRow(rows: readonly BubbleRow[]): number | undefined {
	for (let i = rows.length - 1; i >= 0; i--) {
		const row = rows[i];
		if (row?.kind === "tool") return undefined;
		if (row?.kind !== "message") continue;
		if (row.message.role === "assistant")
			return !row.live && row.message.stopReason === "error" ? i : undefined;
		if (row.message.role === "user") return undefined;
	}
	return undefined;
}
