/**
 * 输入框上方「进行中的事」：换人查的进度行，下面是运行状态行，各写各的。手机上还有提示或排队、或正往上翻时，进度缩成状态行最前面的
 * 头像加一句，不多占一行。
 */
import type { ReactNode, RefObject } from "react";
import { reviewActive } from "../../lib/review";
import { useThread } from "../../state/stores";
import { useDockNotes } from "../composer/DockPill";
import { ReviewChip, ReviewRail } from "./ReviewRail";

export function ReviewLines({
	threadId,
	bodyRef,
	phone,
	folded,
	off,
	working,
	children,
}: {
	threadId: string;
	/** 输入框上方各节所在的容器 */
	bodyRef: RefObject<HTMLElement | null>;
	phone: boolean;
	/** 手机上往上翻，各节收着 */
	folded: boolean;
	/** 协调对话没有换人查 */
	off: boolean;
	/** 状态行在，且写着正在做什么 */
	working: boolean;
	children: (lead: ReactNode) => ReactNode;
}): ReactNode {
	const notes = useDockNotes(bodyRef).count;
	const doing = useThread(
		threadId,
		(s) =>
			reviewActive(s.thread?.review) && s.thread?.review?.state !== "checking",
	);
	const squeezed = !off && phone && working && doing && (folded || notes > 0);
	return (
		<>
			{!off && !squeezed && <ReviewRail threadId={threadId} stay={!working} />}
			{children(squeezed ? <ReviewChip threadId={threadId} /> : undefined)}
		</>
	);
}
