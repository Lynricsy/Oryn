/**
 * 右侧栏「现在」最上面的「等你」：一条都没有时整段不显示。
 * - 派出的线程在问你时，等得最久的那条直接把提问卡放出来就地回答（`WorkerAsk`）；其余一件一行，两件以上先收着。
 * - Bot 自己的待答卡：能就地作答的（确认 / 选择 / 守门人 / 一触作答）点行展开成收件箱同款的紧凑卡（`WaitingCard`），只能去别处
 *   处理的整行是链接。作答发出后先行离场，服务端过一会儿仍列着（没生效）就重新显示。行带 `data-attention-card`，事项行的
 *   「在等你」据此找到它。并排时挂在左边输入框上的卡不在这里重复（调用方已去掉）。
 */
import { type ReactNode, useEffect, useMemo, useState } from "react";
import { useTranslation } from "react-i18next";
import { Link } from "react-router";
import type { Thread } from "../../api/client";
import {
	type AttentionWaiting,
	waitingAnswerOf,
	waitingHref,
	waitingKey,
} from "../../lib/attention";
import { formatRelative } from "../../lib/format";
import { useIndex } from "../../state/stores";
import { Waited } from "../attention/Waited";
import {
	WaitingCard,
	waitingActionKey,
	waitingObject,
} from "../attention/WaitingCard";
import {
	RAIL_LINK,
	RAIL_ROW,
	RailChevron,
	RailRowText,
	RailSection,
	RailTile,
} from "../rail/parts";
import { ThreadFace, useThreadFace } from "../rail/thread-face";
import type { IconName } from "../ui/icons";
import { WorkerAsk } from "./WorkerAsk";
import { WorkerRow, workerTitle } from "./WorkerRow";

/** 本地「已处理」的记录保留多久：服务端过了这么久还列着（推送丢了、作答没生效）就重新显示。 */
const HANDLED_HIDE_MS = 15_000;

/**
 * 本地先行离场：`handled` 里的键不显示；服务端不再列出的清掉记录，过了有效期仍列着的重新显示。`listed` 须稳定（useMemo）。
 */
export function useHandled(
	listed: readonly string[],
): [ReadonlyMap<string, number>, (key: string) => void] {
	const [handled, setHandled] = useState<ReadonlyMap<string, number>>(
		() => new Map(),
	);
	useEffect(() => {
		setHandled((m) => {
			if (m.size === 0) return m;
			const keys = new Set(listed);
			const at = Date.now();
			const next = new Map(
				[...m].filter(([k, ts]) => keys.has(k) && at - ts < HANDLED_HIDE_MS),
			);
			return next.size === m.size ? m : next;
		});
	}, [listed]);
	return [handled, (key) => setHandled((m) => new Map(m).set(key, Date.now()))];
}

const KIND_ICON: Partial<Record<AttentionWaiting["kind"], IconName>> = {
	confirm: "shield",
	gate: "gatekeeper",
	gate_queued: "gatekeeper",
	ask: "message",
	desktop_ask: "monitor",
};

function WaitingRow({
	item,
	now,
	onAnswered,
	onLeave,
}: {
	item: AttentionWaiting;
	now: number;
	onAnswered: () => void;
	onLeave: () => void;
}): ReactNode {
	const { t } = useTranslation();
	const thread = useIndex((s) => s.threads[item.threadId]);
	const mode = useMemo(() => waitingAnswerOf(item), [item]);
	const [open, setOpen] = useState(false);
	const title = waitingObject(item, mode, t) || t(waitingActionKey(item));
	const content = (
		<>
			<RailTile icon={KIND_ICON[item.kind] ?? "bell"} tone="accent" />
			<RailRowText
				title={title}
				sub={t(waitingActionKey(item))}
				when={formatRelative(item.createdAt, now)}
			/>
			<RailChevron open={open} />
		</>
	);
	return (
		<li
			data-attention-card={waitingKey(item)}
			data-attention-kind={item.kind}
			className="flex flex-col rounded-md"
		>
			{mode.kind === "link" ? (
				<Link
					to={waitingHref(item, thread)}
					data-attention-link=""
					onClick={onLeave}
					className={`${RAIL_ROW} hover:bg-hover`}
				>
					{content}
				</Link>
			) : (
				<button
					type="button"
					aria-expanded={open}
					className={`${RAIL_ROW} hover:bg-hover`}
					onClick={() => setOpen(!open)}
				>
					{content}
				</button>
			)}
			{open && (
				<div className="pt-1 pb-2">
					<WaitingCard
						item={item}
						now={now}
						showBot={false}
						onAnswered={onAnswered}
					/>
				</div>
			)}
		</li>
	);
}

/** 提问卡顶上那一行：谁在问、哪条线程、等了多久；点了在侧栏里打开它。 */
function AskHead({
	thread,
	since,
	now,
	onOpen,
}: {
	thread: Thread;
	since: number;
	now: number;
	onOpen: () => void;
}): ReactNode {
	const { t } = useTranslation();
	const { name } = useThreadFace(thread);
	return (
		<button
			type="button"
			data-ask-thread={thread.id}
			className="flex w-full min-w-0 items-center gap-2.5 px-3 py-2 text-left text-sm transition-colors duration-150 hover:bg-hover"
			onClick={onOpen}
		>
			<ThreadFace thread={thread} size={24} />
			<span className="min-w-0 flex-1 truncate">
				<span className="font-medium text-fg">{name}</span>
				<span className="text-muted"> · {workerTitle(thread, t)}</span>
			</span>
			<Waited since={since} now={now} className="shrink-0 text-2xs" />
			<RailChevron open={false} />
		</button>
	);
}

export function RailNeeds({
	now,
	waiting,
	all,
	onAll,
	onOpenThread,
	onChat,
}: {
	/** 去处理的地方就是盖住的那段对话时，地址不变，要先露出它 */
	onChat: () => void;
	now: number;
	/** 全部展开；收着时有提问卡就只写「还有 N 件」 */
	all: boolean;
	onAll: () => void;
	/** 要列的事（不含左边输入框上已经挂着的） */
	waiting: readonly AttentionWaiting[];
	onOpenThread: (threadId: string) => void;
}): ReactNode {
	const { t } = useTranslation();
	const threads = useIndex((s) => s.threads);
	const keys = useMemo(() => waiting.map(waitingKey), [waiting]);
	const [answered, markAnswered] = useHandled(keys);
	const shown = waiting.filter((w) => !answered.has(waitingKey(w)));
	if (shown.length === 0) return null;
	const asking = shown.find(
		(w) =>
			threads[w.threadId]?.state === "awaiting_input" && w.kind === "worker",
	);
	const thread = asking && threads[asking.threadId];
	const rest = shown.filter((w) => w !== asking);
	const row = (w: AttentionWaiting) => {
		const th = w.kind === "worker" ? threads[w.threadId] : undefined;
		return th ? (
			<WorkerRow
				key={waitingKey(w)}
				thread={th}
				now={now}
				onOpen={() => onOpenThread(th.id)}
			/>
		) : (
			<WaitingRow
				key={waitingKey(w)}
				item={w}
				now={now}
				onAnswered={() => markAnswered(waitingKey(w))}
				onLeave={onChat}
			/>
		);
	};
	return (
		<RailSection testId="bot-side-needs" label={t("botSide.needsYou")}>
			{asking && thread && (
				<WorkerAsk
					key={thread.id}
					threadId={thread.id}
					head={
						<AskHead
							thread={thread}
							since={asking.createdAt}
							now={now}
							onOpen={() => onOpenThread(thread.id)}
						/>
					}
					fallback={
						<ul className="m-0 list-none p-0">
							<WorkerRow
								thread={thread}
								now={now}
								onOpen={() => onOpenThread(thread.id)}
							/>
						</ul>
					}
				/>
			)}
			{(all || !thread || rest.length < 2) && rest.length > 0 && (
				<ul className="m-0 list-none p-0">{rest.map(row)}</ul>
			)}
			{!all && thread && rest.length > 1 && (
				<button
					type="button"
					data-testid="rail-needs-more"
					className={`${RAIL_LINK} mt-1 ml-1 h-8 text-muted`}
					onClick={onAll}
				>
					{t("rail.needsMore", { count: rest.length })}
					<RailChevron open={false} />
				</button>
			)}
		</RailSection>
	);
}
