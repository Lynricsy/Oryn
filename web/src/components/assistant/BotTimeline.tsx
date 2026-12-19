/**
 * Bot 主线右栏的时间线：它做过什么（主人交代的、到点醒来的、派出线程回报的……），从已经加载的主线转录派生（规则见
 * `timeline.ts`）；控制面为回合生成过标题与一句结果时优先用它（`useMainTurnTitles`；还有没标题的回合时请求一次补生成，
 * 新标题经 WS 就地并入）。按天分组（今天 / 昨天 / 日期），每组可折叠（默认只展开最近两天）；每条 = 来源图标 +
 * 标题 + 一行结果 + 时刻，自动回合没说话的整行淡色「看过，没有打扰你」。点一条跳到主线里那个回合的开头（`onJump`）。
 * 只覆盖已加载的部分：主线还有更早的条目没加载时，末尾一行说明更早的在对话里。没有任何回合时不渲染。
 */
import { type ReactNode, useMemo, useState } from "react";
import { useTranslation } from "react-i18next";
import { useMainSpeech } from "../../api/main-messages-queries";
import {
	useMainTurnTitles,
	useTurnTitleBackfill,
} from "../../api/turn-titles-queries";
import { formatClock } from "../../lib/format";
import { parseTitleCard } from "../../lib/title";
import { useIndex, useThread } from "../../state/stores";
import type { Notice } from "../../state/thread-reducer";
import { buildTranscriptHistory } from "../../state/transcript";
import type { MainlineTools } from "../transcript/mainline";
import type { RevealTarget } from "../transcript/reveal";
import {
	IconTile,
	SIDE_ROW,
	SIDE_TEXT_INDENT,
	SideHeading,
	SideText,
} from "./side-parts";
import {
	deriveTimeline,
	groupTimeline,
	TIMELINE_ICON,
	type TimelineEntry,
	timelineResult,
	timelineTitle,
	timelineTone,
} from "./timeline";

const NO_NOTICES: Notice[] = [];

/** 默认展开的天数（最近的几天）。 */
const OPEN_DAYS = 2;

/** 主线转录 → 时间线（旧的在前）与「还有更早的没加载」。 */
export function useBotTimeline(threadId: string): {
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
	// 发言口径与主线转录同一份缓存，刷新由转录负责
	const speech = useMainSpeech(threadId, true, undefined, false);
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
}: {
	entry: TimelineEntry;
	onJump: (target: RevealTarget) => void;
}): ReactNode {
	const { t, i18n } = useTranslation();
	const threads = useIndex((s) => s.threads);
	const names = (id: string) => {
		const th = threads[id];
		return th ? parseTitleCard(th.title).text || undefined : undefined;
	};
	const result = timelineResult(entry, t, i18n.language, names);
	const quiet = result.tone === "quiet";
	return (
		<li className={quiet ? "opacity-60" : undefined}>
			<button
				type="button"
				data-timeline-entry={entry.key}
				data-source={entry.source}
				data-tone={result.tone}
				className={SIDE_ROW}
				onClick={() => onJump(entry.target)}
			>
				<IconTile
					icon={TIMELINE_ICON[entry.source]}
					tone={quiet ? "faint" : timelineTone(entry)}
				/>
				<SideText
					title={timelineTitle(entry, t, i18n.language, names)}
					sub={result.text}
					when={formatClock(entry.at, i18n.language)}
					clamp
				/>
			</button>
		</li>
	);
}

export function BotTimeline({
	entries,
	earlier,
	now,
	onJump,
}: {
	entries: readonly TimelineEntry[];
	earlier: boolean;
	now: number;
	onJump: (target: RevealTarget) => void;
}): ReactNode {
	const { t, i18n } = useTranslation();
	const days = useMemo(
		() => groupTimeline(entries, now, i18n.language),
		[entries, now, i18n.language],
	);
	// 用户开合过的天（零点 → 是否展开）；没开合过的按默认
	const [toggled, setToggled] = useState<ReadonlyMap<number, boolean>>(
		() => new Map(),
	);
	if (days.length === 0) return null;
	return (
		<section data-testid="bot-side-timeline" className="flex flex-col gap-2">
			{days.map((d, i) => {
				const open = toggled.get(d.day) ?? i < OPEN_DAYS;
				return (
					<div key={d.day} data-timeline-day={d.day} className="flex flex-col">
						<SideHeading
							level={4}
							count={d.entries.length}
							open={open}
							onToggle={() => setToggled((m) => new Map(m).set(d.day, !open))}
						>
							{d.label}
						</SideHeading>
						{open && (
							<ul className="m-0 flex list-none flex-col p-0">
								{d.entries.map((e) => (
									<Entry key={e.key} entry={e} onJump={onJump} />
								))}
							</ul>
						)}
					</div>
				);
			})}
			{earlier && (
				<p
					data-testid="bot-side-timeline-earlier"
					className={`m-0 py-1 pr-2 ${SIDE_TEXT_INDENT} text-2xs text-faint`}
				>
					{t("botSide.timeline.earlier")}
				</p>
			)}
		</section>
	);
}
