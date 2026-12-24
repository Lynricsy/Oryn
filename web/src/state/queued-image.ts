/**
 * 标注着一条排队消息里的图时，那条消息去了哪（T28）。行不见了不等于送达：换成正式 id、从引导变成排队、在别处移除、断线重连
 * 都会让它消失。只有服务端推来的依据才下结论：排队区里有它、它作为用户消息进了会话、服务端说它被移走；都没有就是说不准。
 */
import { useMemo, useRef } from "react";
import { isRecord } from "../tool-render/util";
import { getThreadStore, useThread } from "./stores";
import type { ThreadViewState } from "./thread-reducer";

/** 打开标注时那条排队消息的样子。 */
export interface QueuedRef {
	id: string;
	text: string;
	/** 当时排着的其他条目 id，按正文认时不能认成它们 */
	others: readonly string[];
	/** 当时会话里最后一条的序号与下一条实时消息的序号：之后的才可能是它 */
	seq: number;
	live: number;
}

export type QueuedFate = "queued" | "delivered" | "removed" | "unknown";

type State = Pick<
	ThreadViewState,
	| "queueItems"
	| "queue"
	| "optimisticQueue"
	| "queueRemoved"
	| "entries"
	| "landing"
	| "liveMessage"
	| "liveSerial"
>;

function queuedIn(s: State): { id: string; text: string }[] {
	return [
		...(s.queueItems?.steering ?? []),
		...(s.queueItems?.followUp ?? []),
		...s.optimisticQueue,
	];
}

export function queuedRef(
	threadId: string,
	id: string,
	text: string,
): QueuedRef {
	const s = getThreadStore(threadId).getState();
	return {
		id,
		text,
		others: queuedIn(s)
			.map((i) => i.id)
			.filter((x) => x !== id),
		seq: s.entries.at(-1)?.seq ?? -1,
		live: s.liveSerial,
	};
}

function userText(content: unknown): string {
	if (typeof content === "string") return content;
	if (!Array.isArray(content)) return "";
	return content
		.flatMap((b) =>
			isRecord(b) && b.type === "text" && typeof b.text === "string"
				? [b.text]
				: [],
		)
		.join("\n\n");
}

const same = (a: string, b: string) => a.trim() === b.trim();

/** `id` 是目前认得的 id（刚发出的行会换成正式 id）；返回新的 id 与去向。 */
export function queuedFate(
	s: State,
	ref: QueuedRef,
	id: string,
): { id: string; fate: QueuedFate } {
	const items = queuedIn(s);
	if (items.some((i) => i.id === id)) return { id, fate: "queued" };
	const renamed = items.find(
		(i) => same(i.text, ref.text) && !ref.others.includes(i.id),
	);
	if (renamed) return { id: renamed.id, fate: "queued" };
	// 只有正文的旧版排队帧
	if (
		!s.queueItems &&
		[...(s.queue?.steering ?? []), ...(s.queue?.followUp ?? [])].some((x) =>
			same(x, ref.text),
		)
	)
		return { id, fate: "queued" };
	const isIt = (m: unknown): boolean =>
		isRecord(m) && m.role === "user" && same(userText(m.content), ref.text);
	const committed = s.entries.filter(
		(e) =>
			e.seq > ref.seq &&
			e.type === "message" &&
			isRecord(e.payload) &&
			isIt(e.payload.message),
	).length;
	const live = [...s.landing, ...(s.liveMessage ? [s.liveMessage] : [])].filter(
		(m) =>
			Number(m.rowKey.slice("live-".length)) >= ref.live && isIt(m.message),
	).length;
	// 当时还排着正文相同的别条：它们离开了排队区又不是被移走的，会话里的那几条先算它们的
	const twins = ref.others.filter(
		(o) => !items.some((i) => i.id === o) && !s.queueRemoved.includes(o),
	).length;
	if (Math.max(committed, live) > twins) return { id, fate: "delivered" };
	return { id, fate: s.queueRemoved.includes(id) ? "removed" : "unknown" };
}

/** 那条排队消息此刻的去向，随推送更新；不是从排队条打开的为 undefined。 */
export function useQueuedFate(
	threadId: string,
	ref: QueuedRef | undefined,
): QueuedFate | undefined {
	const queueItems = useThread(threadId, (s) => s.queueItems);
	const queue = useThread(threadId, (s) => s.queue);
	const optimisticQueue = useThread(threadId, (s) => s.optimisticQueue);
	const queueRemoved = useThread(threadId, (s) => s.queueRemoved);
	const entries = useThread(threadId, (s) => s.entries);
	const landing = useThread(threadId, (s) => s.landing);
	// 助手的流式增量不必每帧重算
	const liveMessage = useThread(threadId, (s) =>
		s.liveMessage?.role === "user" ? s.liveMessage : null,
	);
	const liveSerial = useThread(threadId, (s) => s.liveSerial);
	const id = useRef(ref?.id ?? "");
	return useMemo(() => {
		if (!ref) return undefined;
		const next = queuedFate(
			{
				queueItems,
				queue,
				optimisticQueue,
				queueRemoved,
				entries,
				landing,
				liveMessage,
				liveSerial,
			},
			ref,
			id.current,
		);
		id.current = next.id;
		return next.fate;
	}, [
		ref,
		queueItems,
		queue,
		optimisticQueue,
		queueRemoved,
		entries,
		landing,
		liveMessage,
		liveSerial,
	]);
}
