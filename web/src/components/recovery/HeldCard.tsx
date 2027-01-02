/** 失败那条消息末尾放卡的位置。卡撤下时先向转录要留白：新内容先填它空出来的地方，填满了才往上滚。 */
import { type ReactNode, useLayoutEffect, useRef } from "react";
import type { Recovery } from "../../lib/recovery";
import { keepRoom } from "../../lib/use-expand";
import { RecoveryCard } from "./RecoveryCard";

export interface Held {
	recovery: Recovery;
	/** 滚到上一步并标出来 */
	onPrevious?: () => void;
}

export function HeldCard({
	threadId,
	held,
}: {
	threadId: string;
	held: Held | undefined;
}): ReactNode {
	const box = useRef<HTMLDivElement>(null);
	const height = useRef(0);
	useLayoutEffect(() => {
		const el = box.current;
		if (!el) return;
		const was = height.current;
		height.current = el.offsetHeight;
		if (!held && was > 0) keepRoom(el, was);
	}, [held]);
	return (
		<div ref={box}>
			{held && (
				<div className="pt-3">
					<RecoveryCard threadId={threadId} {...held} />
				</div>
			)}
		</div>
	);
}
