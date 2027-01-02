/** 列表末尾的「还有 N 个」：点一下就在原处全列出来。 */
import type { ReactNode } from "react";
import { Icon } from "../../../components/ui/icons";

export function MoreRow({
	children,
	onClick,
	move,
}: {
	children: ReactNode;
	onClick: () => void;
	/** 排在会换位的行中间时给（见 `useSettle`） */
	move?: string;
}): ReactNode {
	return (
		<button
			type="button"
			data-move={move}
			onClick={onClick}
			className="ph-more flex min-h-10 w-full items-center gap-1.5 rounded-md px-2 text-left text-muted text-xs transition-colors duration-150 hover:bg-hover hover:text-fg active:bg-active"
		>
			<Icon name="chevronDown" size={12} aria-hidden className="text-faint" />
			{children}
		</button>
	);
}
