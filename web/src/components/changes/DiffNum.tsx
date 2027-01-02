/** 增减行数：加的绿、减的红，代码字体、数字等宽；没有的那一边不写。`column` 时加和减各占一列，上下几行对得齐。 */
import type { ReactNode } from "react";

export function DiffNum({
	added = 0,
	removed = 0,
	column = false,
}: {
	added?: number | undefined;
	removed?: number | undefined;
	column?: boolean;
}): ReactNode {
	if (added + removed === 0) return null;
	return (
		<span className="df-num" data-column={column ? "" : undefined}>
			{(added > 0 || column) && (
				<b data-sign="+">{added > 0 ? `+${added}` : ""}</b>
			)}
			{(removed > 0 || column) && (
				<b data-sign="-">{removed > 0 ? `−${removed}` : ""}</b>
			)}
		</span>
	);
}
