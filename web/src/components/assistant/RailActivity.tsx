/**
 * 右侧栏的「动态」：Bot 做过什么（主人交代的、到点醒来的、派出线程回报的……），从已加载的主线转录派生（规则见 `timeline.ts`）；
 * 控制面为回合生成过标题与一句结果时优先用它（`useMainTurnTitles`；还有没标题的回合时请求一次补生成，新标题经 WS 就地并入）。
 * 最上面是正在做的线程；顶上可以只看某一类；按天分组。点一条：线程回报在侧栏里打开那条线程，其余跳到主线里那个回合（`onJump`）。
 * 主线没在左边打开时（旁支对话）由这里订阅主线的最近一段。
 */
import { type ReactNode, useEffect, useMemo, useState } from "react";
import { useTranslation } from "react-i18next";
import type { Thread } from "../../api/client";
import { useMainSpeech } from "../../api/main-messages-queries";
import {
	useMainTurnTitles,
	useTurnTitleBackfill,
} from "../../api/turn-titles-queries";
import { formatClock } from "../../lib/format";
import { parseTitleCard } from "../../lib/title";
import { realtime } from "../../realtime/socket";
import { loadEarlierEntries, useIndex, useThread } from "../../state/stores";
import type { Notice } from "../../state/thread-reducer";
import { buildTranscriptHistory } from "../../state/transcript";
import {
	RAIL_LINK,
	RailEmpty,
	RailRow,
	RailSection,
	RailTile,
} from "../rail/parts";
import { ThreadFace } from "../rail/thread-face";
import type { MainlineTools } from "../transcript/mainline";
import type { RevealTarget } from "../transcript/reveal";
import { describeError } from "../ui/primitives";
import { Skeleton } from "../ui/QueryState";
import {
	deriveTimeline,
	groupTimeline,
	TIMELINE_ICON,
	type TimelineEntry,
	timelineResult,
	timelineTitle,
	timelineTone,
} from "./timeline";
import { WorkerRow } from "./WorkerRow";

const NO_NOTICES: Notice[] = [];

/** 旁支对话里只为动态订阅主线时补发的条数。 */
const TAIL = 200;

type Kind = "all" | "done" | "failed" | "owner" | "check";

/** 顶上筛选用的分类；一条可以不属于任何一类（只在「全部」里）。 */
export function activityKind(
	e: TimelineEntry,
	quiet: boolean,
): Exclude<Kind, "all"> | null {
	const h = e.auto?.header;
	if (h?.kind === "report") return h.state === "error" ? "failed" : "done";
	if (timelineTone(e) === "err") return "failed";
	if (e.source === "owner") return "owner";
	if (quiet) return "check";
	return null;
}
const KINDS: readonly Kind[] = ["all", "done", "failed", "owner", "check"];

/** 主线转录 → 时间线（旧的在前）与「还有更早的没加载」。 */
export function useBotTimeline(
	threadId: string,
	/** 主线没在左边显示：主线消息由这里跟着刷新 */
	follow: boolean,
): {
	entries: TimelineEntry[];
	earlier: boolean;
} {
	const entries = useThread(threadId, (s) => s.entries);
	const leafEntryId = useThread(threadId, (s) => s.leafEntryId);
	const running = useThread(threadId, (s) => s.running);
	const earlier = useThread(threadId, (s) => s.windowStart > 0);
	// 只要活动分支上的行与工具结果；内联提示不进时间线
	const history = useMemo(
		() => buildTranscriptHistory({ entries, leafEntryId, notices: NO_NOTICES }),
		[entries, leafEntryId],
	);
	// 发言口径与主线转录同一份缓存；主线就在左边时由它刷新，不在时这里自己跟
	const oldestTs = useMemo(() => {
		for (const it of history.items)
			if (it.kind === "message" && typeof it.message.timestamp === "number")
				return it.message.timestamp;
		return undefined;
	}, [history]);
	const speech = useMainSpeech(threadId, true, oldestTs, follow);
	const titles = useMainTurnTitles(threadId, true);
	const tools = useMemo<MainlineTools>(
		() => ({
			result: (id) => history.toolResults.get(id),
			interrupted: (id) => !running || history.interruptedTools.has(id),
		}),
		[history, running],
	);
	const timeline = useMemo(
		() => deriveTimeline(history.items, speech, tools, running, titles),
		[history, speech, tools, running, titles],
	);
	// 标题取到之后还有没标题的已结束回合：请求一次补生成
	useTurnTitleBackfill(
		threadId,
		titles !== undefined && timeline.some((e) => !e.model && !e.live),
	);
	return { entries: timeline, earlier };
}

function Entry({
	entry,
	onJump,
	onOpenThread,
}: {
	entry: TimelineEntry;
	onJump: (target: RevealTarget) => void;
	onOpenThread: (threadId: string) => void;
}): ReactNode {
	const { t, i18n } = useTranslation();
	const threads = useIndex((s) => s.threads);
	const names = (id: string) => {
		const th = threads[id];
		return th ? parseTitleCard(th.title).text || undefined : undefined;
	};
	const result = timelineResult(entry, t, i18n.language, names);
	const quiet = result.tone === "quiet";
	const tone = timelineTone(entry);
	const h = entry.auto?.header;
	const reported = h?.kind === "report" ? threads[h.threadId] : undefined;
	return (
		<li>
			<RailRow
				data-timeline-entry={entry.key}
				data-source={entry.source}
				data-tone={result.tone}
				pic={
					reported ? (
						<ThreadFace
							thread={reported}
							size={32}
							state={tone === "err" ? "err" : "done"}
						/>
					) : (
						<RailTile
							icon={TIMELINE_ICON[entry.source]}
							tone={quiet ? "faint" : tone}
						/>
					)
				}
				title={timelineTitle(entry, t, i18n.language, names)}
				sub={result.text}
				when={formatClock(entry.at, i18n.language)}
				tone={quiet ? "faint" : tone === "err" ? "err" : "neutral"}
				clamp
				onClick={() =>
					reported ? onOpenThread(reported.id) : onJump(entry.target)
				}
			/>
		</li>
	);
}

export function RailActivity({
	mainId,
	subscribe,
	workers,
	now,
	onJump,
	onOpenThread,
	onMessage,
}: {
	/** 这个 Bot 的主线；还没有时为 null */
	mainId: string | null;
	/** 主线不在左边：由这里订阅 */
	subscribe: boolean;
	/** 正在做的线程 */
	workers: readonly Thread[];
	now: number;
	onJump: (target: RevealTarget) => void;
	onOpenThread: (threadId: string) => void;
	onMessage: () => void;
}): ReactNode {
	const { t, i18n } = useTranslation();
	const id = mainId ?? "";
	useEffect(
		() =>
			subscribe && id ? realtime.subscribe(id, { tail: TAIL }) : undefined,
		[subscribe, id],
	);
	const { entries, earlier } = useBotTimeline(id, subscribe);
	const ready = useThread(id, (s) => s.snapshotReceived);
	const [kind, setKind] = useState<Kind>("all");
	const [more, setMore] = useState<{ busy: boolean; error: unknown }>({
		busy: false,
		error: null,
	});
	const kinds = useMemo(() => {
		const out = new Map<Kind, TimelineEntry[]>([["all", [...entries]]]);
		for (const e of entries) {
			const quiet = timelineResult(e, t, i18n.language, () => undefined);
			const k = activityKind(e, quiet.tone === "quiet");
			if (k) out.set(k, [...(out.get(k) ?? []), e]);
		}
		return out;
	}, [entries, t, i18n.language]);
	const picked = kinds.has(kind) ? kind : "all";
	const days = useMemo(
		() => groupTimeline(kinds.get(picked) ?? [], now, i18n.language),
		[kinds, picked, now, i18n.language],
	);
	const loadMore = async () => {
		setMore({ busy: true, error: null });
		try {
			await loadEarlierEntries(id);
			setMore({ busy: false, error: null });
		} catch (error) {
			setMore({ busy: false, error });
		}
	};
	if (entries.length === 0 && workers.length === 0)
		return id && !ready ? (
			<div className="px-3 pt-2">
				<Skeleton variant="rows" count={4} />
			</div>
		) : (
			<RailEmpty
				testId="bot-side-activity-empty"
				action={t("rail.message")}
				onAction={onMessage}
			>
				{t("rail.activity.empty")}
			</RailEmpty>
		);
	return (
		<div data-testid="bot-side-timeline">
			{kinds.size > 2 && (
				<fieldset
					aria-label={t("rail.activity.filter")}
					className="m-0 mb-3 flex min-w-0 flex-wrap gap-1.5 border-0 px-3 py-0"
				>
					{KINDS.filter((k) => kinds.has(k)).map((k) => (
						<button
							key={k}
							type="button"
							aria-pressed={k === picked}
							data-activity-kind={k}
							className={`tap inline-flex h-7 items-center gap-1 rounded-full px-2.5 text-xs transition-colors duration-150 ${k === picked ? "bg-fg/10 font-medium text-fg" : "text-muted hover:bg-hover hover:text-fg"}`}
							onClick={() => setKind(k)}
						>
							{t(`rail.activity.kind.${k}`)}
							{k !== "all" && (
								<span className="text-faint tabular-nums">
									{kinds.get(k)?.length}
								</span>
							)}
						</button>
					))}
				</fieldset>
			)}
			{workers.length > 0 && picked === "all" && (
				<RailSection label={t("botSide.inProgress")}>
					<ul className="m-0 list-none p-0">
						{workers.map((w) => (
							<WorkerRow
								key={w.id}
								thread={w}
								now={now}
								onOpen={() => onOpenThread(w.id)}
							/>
						))}
					</ul>
				</RailSection>
			)}
			{days.map((d) => (
				<RailSection key={d.day} title={d.label}>
					<ul data-timeline-day={d.day} className="m-0 list-none p-0">
						{d.entries.map((e) => (
							<Entry
								key={e.key}
								entry={e}
								onJump={onJump}
								onOpenThread={onOpenThread}
							/>
						))}
					</ul>
				</RailSection>
			))}
			{earlier && (
				<div className="flex flex-col items-center gap-1 pt-4">
					<button
						type="button"
						data-testid="bot-side-timeline-earlier"
						disabled={more.busy}
						className={RAIL_LINK}
						onClick={() => void loadMore()}
					>
						{t("rail.activity.earlier")}
					</button>
					{more.error ? (
						<span role="alert" className="text-err text-xs">
							{describeError(more.error, t)}
						</span>
					) : null}
				</div>
			)}
		</div>
	);
}
