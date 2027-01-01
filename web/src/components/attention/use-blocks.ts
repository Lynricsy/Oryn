/** 收件箱里分块的记忆：这次打开期间，块的先后不变，正在收起的保持原来的样子。按状态、按项目两种分组共用。 */
import { useLayoutEffect, useRef } from "react";
import { briefDone } from "../../lib/done-work";
import type { DoneItem } from "./DoneList";

interface Block {
	key: string;
	items: readonly DoneItem[];
}

/**
 * `make` 按已知的先后分块；`done` 挑出块里做完的那些。返回各块，和缩成一行的线程 id。
 * 看完的块也留着位置，放回去还在原处。
 */
export function useBlocks<G extends Block>(
	make: (seen: readonly string[]) => G[],
	done: (g: G) => readonly DoneItem[],
): { blocks: G[]; brief: ReadonlySet<string> } {
	const order = useRef<readonly string[]>([]);
	const was = useRef<ReadonlySet<string>>(new Set());
	const blocks = make(order.current);
	const brief = new Set(
		blocks.flatMap((g) => [...briefDone(done(g), was.current)]),
	);
	useLayoutEffect(() => {
		was.current = brief;
		const known = order.current;
		const fresh = blocks.map((g) => g.key).filter((k) => !known.includes(k));
		if (fresh.length > 0) order.current = [...fresh, ...known];
	});
	return { blocks, brief };
}
