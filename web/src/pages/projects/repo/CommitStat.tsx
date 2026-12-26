/** 改动大小：`+380 −8` 与一条按增删比例着色的短条（长度取对数，几行和几千行都看得出差别）。 */
import type { ReactNode } from "react";
import { formatShort } from "../../../lib/format";

export function Delta({
	additions,
	deletions,
}: {
	additions: number;
	deletions: number;
}): ReactNode {
	if (additions + deletions === 0) return null;
	return (
		<span className="inline-flex shrink-0 gap-1.5 font-medium font-mono text-2xs tabular-nums">
			{additions > 0 && (
				<span className="text-ok">+{formatShort(additions)}</span>
			)}
			{deletions > 0 && (
				<span className="text-err">−{formatShort(deletions)}</span>
			)}
		</span>
	);
}

export function SizeBar({
	additions,
	deletions,
	width = 32,
}: {
	additions: number;
	deletions: number;
	width?: number;
}): ReactNode {
	const all = additions + deletions;
	const len = all
		? Math.max(5, Math.min(1, Math.log10(all + 1) / 3.5) * width)
		: 0;
	return (
		<span aria-hidden className="inline-flex shrink-0" style={{ width }}>
			<span
				className="flex h-1.5 gap-px overflow-hidden rounded-full"
				style={{ width: len }}
			>
				{additions > 0 && (
					<span
						className="basis-0 bg-ok opacity-80"
						style={{ flexGrow: additions }}
					/>
				)}
				{deletions > 0 && (
					<span
						className="basis-0 bg-err opacity-75"
						style={{ flexGrow: deletions }}
					/>
				)}
			</span>
		</span>
	);
}
