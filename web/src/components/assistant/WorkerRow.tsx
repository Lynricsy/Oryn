/** 右侧栏里一条派出的线程：谁在做的头像（带状态角标）、标题、在做什么、什么时候。点了在侧栏里打开它。 */
import type { TFunction } from "i18next";
import type { ReactNode } from "react";
import { useTranslation } from "react-i18next";
import type { Thread } from "../../api/client";
import { formatRelative } from "../../lib/format";
import { activityOf } from "../../lib/inbox";
import { threadFailureText } from "../../lib/thread-failure";
import { parseTitleCard } from "../../lib/title";
import { RailRow, type RailTone, railStateOf } from "../rail/parts";
import { ThreadFace, useThreadFace } from "../rail/thread-face";

export function workerTitle(thread: Thread, t: TFunction): string {
	return parseTitleCard(thread.title).text || t("thread.untitled");
}

/** 正在做什么、为什么停下；做完的没有。 */
export function workerLive(thread: Thread, t: TFunction): string {
	switch (thread.state) {
		case "awaiting_input":
			return t("rail.worker.waiting");
		case "error":
			return threadFailureText(t, thread.error) || t("rail.worker.failed");
		case "provisioning":
			return t("rail.worker.starting");
		case "working":
			return thread.activity || t("rail.worker.running");
		default:
			return t("rail.worker.done");
	}
}

export function workerTone(thread: Thread): RailTone {
	return thread.state === "awaiting_input"
		? "accent"
		: thread.state === "error"
			? "err"
			: "neutral";
}

/** 「谁 · 在做什么」。 */
export function WorkerLine({
	thread,
	face = false,
}: {
	thread: Thread;
	/** 前面带小头像（行首图不是它的时候） */
	face?: boolean;
}): ReactNode {
	const { t } = useTranslation();
	const { name } = useThreadFace(thread);
	return (
		<>
			{face && <ThreadFace thread={thread} size={16} />}
			<span className="truncate">
				<span className="text-muted">{name}</span> · {workerLive(thread, t)}
			</span>
		</>
	);
}

export function WorkerRow({
	thread,
	now,
	onOpen,
}: {
	thread: Thread;
	now: number;
	onOpen: () => void;
}): ReactNode {
	const { t } = useTranslation();
	return (
		<li>
			<RailRow
				data-worker={thread.id}
				data-state={thread.state}
				pic={
					<ThreadFace
						thread={thread}
						size={32}
						state={railStateOf(thread.state)}
					/>
				}
				title={workerTitle(thread, t)}
				sub={<WorkerLine thread={thread} />}
				when={formatRelative(
					thread.state === "working"
						? activityOf(thread)
						: thread.stateChangedAt,
					now,
				)}
				tone={workerTone(thread)}
				onClick={onOpen}
			/>
		</li>
	);
}
