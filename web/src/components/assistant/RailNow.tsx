/**
 * 右侧栏的「现在」：等你（`RailNeeds`）、进行中（在做的事项与没挂事项的线程）、计划中、已完成、建议，末尾是它的电脑、文件库和备忘。
 *
 * - 事项恰好有一条线程在干活时，那一行写谁在做什么，点了在侧栏里打开那条线程；线程不再单独成行。
 * - 进行中先显示 6 件，其余点一下展开；计划中、已完成收着，读到几件写几件。
 * - 巡视对某件在做事项的建议挂在那一行上（`byItem`），其余在「建议」里。
 */
import { type ReactNode, useMemo, useState } from "react";
import { flushSync } from "react-dom";
import { useTranslation } from "react-i18next";
import { useBotComputer, useBotNotes } from "../../api/bot-queries";
import type { Thread } from "../../api/client";
import { useAssistantFiles } from "../../api/library-queries";
import { useLiveOrbs } from "../../api/queries";
import { useWorkItems } from "../../api/workitem-queries";
import type { AttentionUpcoming, AttentionWaiting } from "../../lib/attention";
import { isLiveWorker } from "../../lib/bot-workers";
import { formatRelative } from "../../lib/format";
import {
	suggestionSource,
	useSuggestionResolve,
} from "../attention/SuggestionList";
import {
	RAIL_LINK,
	RAIL_ROW,
	RailChevron,
	RailEmpty,
	RailFold,
	RailLoadError,
	RailRow,
	RailRowText,
	RailSection,
	RailTile,
	type RailTone,
} from "../rail/parts";
import { type ReadQuery, Skeleton } from "../ui/QueryState";
import { WorkItemRow } from "../workitems/WorkItemRow";
import { groupWorkItems } from "../workitems/work-item-view";
import { type ComputerLine, computerLine } from "./computer-line";
import { RailNeeds } from "./RailNeeds";
import { WorkerRow } from "./WorkerRow";

/** 进行中、已完成先列的件数。 */
const PREVIEW = 6;
const DONE_PREVIEW = 20;

function SuggestionRow({
	item,
	onOpen,
	onHandled,
}: {
	item: AttentionUpcoming;
	onOpen: () => void;
	onHandled: () => void;
}): ReactNode {
	const { t } = useTranslation();
	const { act, busy } = useSuggestionResolve(item, false, onHandled);
	const source = suggestionSource(item.kindDetail);
	return (
		<li
			data-suggestion={item.id}
			data-suggestion-kind={item.kindDetail}
			className="flex items-center pr-1"
		>
			<button
				type="button"
				className={`${RAIL_ROW} flex-1 hover:bg-hover`}
				title={source.label ? t(source.label) : undefined}
				onClick={onOpen}
			>
				<RailTile icon={source.icon} />
				<RailRowText title={item.title || item.name} sub={item.why} />
			</button>
			<button
				type="button"
				disabled={busy}
				className={`${RAIL_LINK} h-8`}
				onClick={() => act("start")}
			>
				{t("proactive.suggestion.start")}
			</button>
		</li>
	);
}

const COMPUTER_TONE: Partial<Record<ComputerLine, RailTone>> = {
	recording: "err",
	failed: "err",
	ask: "accent",
};

/** 它的电脑：只读状态，不唤醒；点开是侧栏里的一层。 */
function ComputerRow({
	botId,
	onOpen,
}: {
	botId: string;
	onOpen: () => void;
}): ReactNode {
	const { t } = useTranslation();
	const status = useBotComputer(botId);
	const orbs = useLiveOrbs();
	const computer = status.data;
	const orb = computer?.orbId
		? orbs.find((o) => o.id === computer.orbId)
		: undefined;
	const line = computer ? computerLine(computer, orb) : null;
	const state = line
		? t(`botSide.computerState.${line}`) +
			(computer?.shared && line !== "unused" ? ` · ${t("botSide.shared")}` : "")
		: status.isError
			? t("botSide.computerError")
			: "";
	return (
		<RailRow
			data-testid="bot-side-computer"
			data-line={line ?? undefined}
			pic={<RailTile icon="laptop" />}
			title={t("botSide.computer")}
			sub={state}
			tone={(line && COMPUTER_TONE[line]) || "neutral"}
			more
			onClick={onOpen}
		/>
	);
}

export function RailNow({
	botId,
	threadId,
	now,
	attention,
	waiting,
	needs,
	workers,
	suggestions,
	byItem,
	onSuggestion,
	onSuggestionHandled,
	onOpenThread,
	onComputer,
	onLibrary,
	onNotes,
	onChat,
	onMessage,
}: {
	botId: string;
	/** 左边的对话：文件库按它数 */
	threadId: string;
	now: number;
	/** 等你的清单：没读到时在这一页报 */
	attention: Omit<ReadQuery<unknown>, "data"> & { data?: unknown };
	/** 这个 Bot 全部等你的事（事项「在等你」找卡用） */
	waiting: readonly AttentionWaiting[];
	/** 其中要列在最上面的 */
	needs: readonly AttentionWaiting[];
	/** 派出的线程，活的在前 */
	workers: readonly Thread[];
	suggestions: readonly AttentionUpcoming[];
	byItem: ReadonlyMap<number, () => void>;
	onSuggestion: (s: AttentionUpcoming) => void;
	onSuggestionHandled: (id: string) => void;
	onOpenThread: (threadId: string) => void;
	onComputer: () => void;
	onLibrary: () => void;
	onNotes: () => void;
	/** 露出左边的对话 */
	onChat: () => void;
	/** 去输入框里打字 */
	onMessage: () => void;
}): ReactNode {
	const { t } = useTranslation();
	const open = useWorkItems(botId, "open");
	const closed = useWorkItems(botId, "closed");
	const files = useAssistantFiles(threadId);
	const notes = useBotNotes(botId);
	const [all, setAll] = useState(false);
	const [allNeeds, setAllNeeds] = useState(false);
	const [allDone, setAllDone] = useState(false);
	const groups = useMemo(
		() => groupWorkItems(open.data?.items ?? [], closed.data?.items ?? []),
		[open.data, closed.data],
	);
	const { active, loose, done } = useMemo(() => {
		const live = new Map(
			workers.filter(isLiveWorker).map((w) => [w.id, w] as const),
		);
		const active = groups.active
			.toSorted(
				(a, b) =>
					Number(b.needsYou) - Number(a.needsYou) ||
					Number(byItem.has(b.number)) - Number(byItem.has(a.number)),
			)
			.map((item) => {
				const own = item.links.flatMap((l) =>
					l.kind === "thread" ? (live.get(l.ref) ?? []) : [],
				);
				const worker = own.length === 1 ? own[0] : undefined;
				if (worker) live.delete(worker.id);
				return { item, worker };
			});
		return {
			active,
			loose: [...live.values()],
			done: workers.filter((w) => !isLiveWorker(w)),
		};
	}, [groups.active, workers, byItem]);
	const failed = open.isError || closed.isError;
	const loading = !failed && (open.isPending || closed.isPending);
	const count = active.length + loose.length;
	const shownItems = all ? active : active.slice(0, PREVIEW);
	const shownLoose = all
		? loose
		: loose.slice(0, Math.max(0, PREVIEW - shownItems.length));
	const rest = count - shownItems.length - shownLoose.length;
	const doneCount = done.length + groups.closed.length;
	const plus = (n: number, more: boolean) => (more ? `${n}+` : n);
	const item = (it: (typeof groups.active)[number]) => (
		<WorkItemRow key={it.id} item={it} now={now} waiting={waiting} />
	);
	return (
		<div data-testid="bot-side-now">
			<RailLoadError queries={[attention, open, closed]} />
			<RailNeeds
				now={now}
				waiting={needs}
				all={allNeeds}
				onAll={() => setAllNeeds(true)}
				onOpenThread={onOpenThread}
				onChat={onChat}
			/>
			{loading && count === 0 ? (
				<div className="px-3 pt-2">
					<Skeleton variant="rows" count={3} />
				</div>
			) : count > 0 ? (
				<RailSection
					testId="bot-side-items"
					title={t("botSide.inProgress")}
					count={count}
				>
					<ul className="m-0 list-none p-0">
						{shownItems.map(({ item: it, worker }) => (
							<WorkItemRow
								key={it.id}
								item={it}
								now={now}
								waiting={waiting}
								onSuggestion={byItem.get(it.number)}
								onBeforeReveal={() => flushSync(() => setAllNeeds(true))}
								onOpenThread={onOpenThread}
								{...(worker ? { worker } : {})}
							/>
						))}
						{shownLoose.map((w) => (
							<WorkerRow
								key={w.id}
								thread={w}
								now={now}
								onOpen={() => onOpenThread(w.id)}
							/>
						))}
					</ul>
					{rest > 0 && (
						<button
							type="button"
							className={`${RAIL_LINK} mt-1 ml-1 h-8 text-muted`}
							onClick={() => setAll(true)}
						>
							{t("rail.showMore", { count: rest })}
							<RailChevron open={false} />
						</button>
					)}
				</RailSection>
			) : (
				!failed &&
				needs.length === 0 && (
					<RailEmpty
						testId="bot-side-empty"
						action={t("rail.message")}
						onAction={onMessage}
					>
						{t("rail.now.empty")}
					</RailEmpty>
				)
			)}
			{groups.planned.length > 0 && (
				<RailFold
					testId="bot-side-planned"
					title={t("workItems.group.planned")}
					count={plus(
						groups.planned.length,
						open.data?.nextCursor !== undefined,
					)}
				>
					<ul className="m-0 list-none p-0">{groups.planned.map(item)}</ul>
				</RailFold>
			)}
			{doneCount > 0 && (
				<RailFold
					testId="bot-side-done"
					title={t("rail.now.done")}
					count={plus(doneCount, closed.data?.nextCursor !== undefined)}
				>
					<ul className="m-0 list-none p-0">
						{done.slice(0, allDone ? undefined : DONE_PREVIEW).map((w) => (
							<WorkerRow
								key={w.id}
								thread={w}
								now={now}
								onOpen={() => onOpenThread(w.id)}
							/>
						))}
						{groups.closed.map(item)}
					</ul>
					{!allDone && done.length > DONE_PREVIEW && (
						<button
							type="button"
							className={`${RAIL_LINK} mt-1 ml-1 h-8 text-muted`}
							onClick={() => setAllDone(true)}
						>
							{t("rail.showMore", { count: done.length - DONE_PREVIEW })}
							<RailChevron open={false} />
						</button>
					)}
				</RailFold>
			)}
			{suggestions.length > 0 && (
				<RailFold
					testId="bot-side-suggestions"
					title={t("rail.now.suggestions")}
					count={suggestions.length}
					initial
				>
					<ul className="m-0 list-none p-0">
						{suggestions.map((s) => (
							<SuggestionRow
								key={s.id}
								item={s}
								onOpen={() => onSuggestion(s)}
								onHandled={() => onSuggestionHandled(s.id)}
							/>
						))}
					</ul>
				</RailFold>
			)}
			<RailSection testId="bot-side-things" label={t("rail.now.things")}>
				<ComputerRow botId={botId} onOpen={onComputer} />
				<RailRow
					data-testid="bot-side-library"
					pic={<RailTile icon="folder" />}
					title={t("library.title")}
					sub={
						files.data
							? t("rail.now.files", { count: files.data.length })
							: undefined
					}
					more
					onClick={onLibrary}
				/>
				<RailRow
					data-testid="rail-notes"
					pic={<RailTile icon="note" />}
					title={t("mainline.notes.title")}
					sub={
						notes.data
							? notes.data.text.trim()
								? notes.data.updatedAt
									? t("rail.now.updated", {
											when: formatRelative(notes.data.updatedAt, now),
										})
									: undefined
								: t("rail.now.blank")
							: undefined
					}
					more
					onClick={onNotes}
				/>
			</RailSection>
		</div>
	);
}
