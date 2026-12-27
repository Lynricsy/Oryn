/** 点按钮弹出一小段说明（手机上没有悬停）。 */
import { type ReactNode, type Ref, useRef, useState } from "react";
import { Popover } from "../ui/PickerPopover";

export function PopNote({
	trigger,
	align,
	children,
}: {
	trigger(props: {
		ref: Ref<HTMLButtonElement>;
		"aria-expanded": boolean;
		onClick(): void;
	}): ReactNode;
	align?: "start" | "end";
	children: ReactNode;
}): ReactNode {
	const ref = useRef<HTMLButtonElement>(null);
	const [open, setOpen] = useState(false);
	return (
		<span className="relative inline-flex shrink-0">
			{trigger({
				ref,
				"aria-expanded": open,
				onClick: () => setOpen((v) => !v),
			})}
			{open && (
				<Popover
					side="bottom"
					align={align}
					className="w-64"
					anchor={ref}
					onClose={() => setOpen(false)}
				>
					<div className="flex flex-col items-start gap-2 px-2 py-1.5 text-fg text-sm">
						{children}
					</div>
				</Popover>
			)}
		</span>
	);
}
