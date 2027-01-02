/** 开关打开后才用得上的几行：展开、收起时高度连着变；收起后不留在页面里。左右留白和卡片一样宽，焦点圈不被裁。 */
import { type ReactNode, useRef } from "react";
import { usePresence } from "../../lib/presence";

export function Reveal({
	open,
	children,
}: {
	open: boolean;
	children: ReactNode;
}): ReactNode {
	const ref = useRef<HTMLDivElement>(null);
	const { mounted, shown } = usePresence(open, ref);
	if (!mounted) return null;
	return (
		<div
			ref={ref}
			inert={!open}
			className={`-mx-3 grid transition-[grid-template-rows,opacity] duration-180 ease-out motion-reduce:transition-none ${shown ? "grid-rows-[1fr]" : "grid-rows-[0fr] opacity-0"}`}
		>
			<div className="min-h-0 overflow-hidden px-3">{children}</div>
		</div>
	);
}
