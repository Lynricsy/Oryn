/**
 * 「我的提问」：一个线程里主人的每一次提问，按天分组，点一条跳过去（没加载的先加载）。
 * 改了文件、没做完的是主角，只是说话的往后退，「继续」这类更淡。
 * 内容来自对话目录接口，不论加载了多少都是全的；行数只数看得见的，后到，补在原位，行高不变。
 */
import {
	type ReactNode,
	type Ref,
	type RefObject,
	useEffect,
	useLayoutEffect,
	useMemo,
	useRef,
	useState,
} from "react";
import { useTranslation } from "react-i18next";
import { dayKey, formatClock, formatTook } from "../../lib/format";
import { useIndex } from "../../state/stores";
import { useTurnList } from "../changes/turn-undo";
import { Button, Dialog, ErrorText, Spinner } from "../ui/primitives";
import { Segmented } from "../ui/Segmented";
import { AskFiles, AskStopped, soloTurns, useAskOutline } from "./asks";
import type { OutlineTurn } from "./turn-rail";

const FILTERS = {
	all: () => true,
	stopped: (x: OutlineTurn) => x.stopped !== undefined,
	edited: (x: OutlineTurn) => x.edited,
} as const;
type Filter = keyof typeof FILTERS;
const FILTER_KEYS = ["all", "stopped", "edited"] as const;

/** 「继续」「再试一次」「continue」这类：不超过四个汉字，或八个字母 */
const isBrief = (text: string) =>
	[...text].reduce((n, c) => n + (c > "\u2e7f" ? 2 : 1), 0) <= 8;

interface Day {
	key: string;
	at: number | undefined;
	turns: OutlineTurn[];
}

function byDay(turns: readonly OutlineTurn[]): Day[] {
	const days: Day[] = [];
	for (const turn of turns) {
		const last = days.at(-1);
		const key = turn.at === undefined ? (last?.key ?? "") : dayKey(turn.at);
		if (last?.key === key) last.turns.push(turn);
		else days.push({ key, at: turn.at, turns: [turn] });
	}
	return days;
}

function DayTitle({ at }: { at: number }): ReactNode {
	const { t, i18n } = useTranslation();
	const now = new Date();
	const key = dayKey(at);
	if (key === dayKey(now.getTime())) return t("transcript.questions.today");
	now.setDate(now.getDate() - 1);
	if (key === dayKey(now.getTime())) return t("transcript.questions.yesterday");
	// 半年以内看月日就知道是哪年
	const far = Date.now() - at > 183 * 24 * 3600_000;
	return new Intl.DateTimeFormat(i18n.language, {
		...(far ? { year: "numeric" } : {}),
		month: "short",
		day: "numeric",
		weekday: "short",
	}).format(at);
}

export function QuestionList({
	threadId,
	version,
	current,
	onPick,
	onClose,
}: {
	threadId: string;
	/** 哪一份转录的哪条分支：换了就重取 */
	version: string;
	/** 打开时正看到哪一问（序号） */
	current: number | null;
	onPick: (turn: OutlineTurn) => void;
	onClose: () => void;
}): ReactNode {
	const { t } = useTranslation();
	const [filter, setFilter] = useState<Filter>("all");
	const query = useAskOutline({ threadId, version });
	const turns = query.data?.turns;
	const git = useTurnList(threadId, false).data?.turns;
	const solo = useMemo(
		() => (turns && git ? soloTurns(turns, git) : undefined),
		[turns, git],
	);
	// 最后一问还在做：用时没到头，先不写
	const working = useIndex((s) => s.threads[threadId]?.state === "working");
	const doing = working ? turns?.at(-1) : undefined;
	const shown = turns?.filter(FILTERS[filter]);
	const at =
		current === null ? undefined : turns?.findLast((x) => x.seq <= current);
	const here = useRef<HTMLButtonElement>(null);
	const ready = turns !== undefined;
	useLayoutEffect(() => {
		if (!ready || !here.current) return;
		here.current.scrollIntoView?.({ block: "center" });
		here.current.focus({ preventScroll: true });
	}, [ready]);

	return (
		<Dialog
			open
			onClose={onClose}
			title={t("transcript.questions.title")}
			unsaved={false}
		>
			<div className="flex min-h-40 flex-col">
				<div className="ask-filter sticky -top-2 z-10 -mt-2 bg-panel pt-2 pb-1.5">
					<Segmented
						label={t("transcript.questions.filter")}
						value={filter}
						options={FILTER_KEYS}
						attr="data-filter"
						text={(key) => (
							<>
								{t(`transcript.questions.${key}`)}
								{turns && (
									<span className="font-normal text-faint tabular-nums">
										{turns.filter(FILTERS[key]).length}
									</span>
								)}
							</>
						)}
						onChange={setFilter}
					/>
				</div>
				{query.isError ? (
					<div className="flex flex-col items-start gap-2 py-4">
						<ErrorText error={query.error} />
						<Button onClick={() => void query.refetch()}>
							{t("artifacts.viewer.retry")}
						</Button>
					</div>
				) : !shown ? (
					<div className="flex justify-center py-8 text-muted">
						<Spinner />
					</div>
				) : shown.length === 0 ? (
					<p className="py-8 text-center text-muted text-sm">
						{t(`transcript.questions.empty.${filter}`)}
					</p>
				) : (
					byDay(shown).map((day) => (
						<section key={day.key} className="flex flex-col">
							{day.at !== undefined && (
								<h3 className="sticky top-9 z-[5] flex items-baseline gap-1.5 bg-panel py-1.5 font-semibold text-xs">
									<DayTitle at={day.at} />
									<span className="font-normal text-faint tabular-nums">
										{t("transcript.questions.count", {
											count: day.turns.length,
										})}
									</span>
								</h3>
							)}
							<ol className="flex flex-col pb-2">
								{day.turns.map((turn) => (
									<AskRow
										key={turn.seq}
										turn={turn}
										threadId={threadId}
										solo={solo?.has(turn.entryId) === true}
										tookMs={turn === doing ? undefined : turn.tookMs}
										here={turn === at ? here : undefined}
										onPick={onPick}
									/>
								))}
							</ol>
						</section>
					))
				)}
			</div>
		</Dialog>
	);
}

/** 在眼前停够这么久才算看到：一路滑过去的不算 */
const DWELL = 150;

/** 看到过没有；看到之前不去数行数 */
function useSeen(ref: RefObject<HTMLElement | null>, wanted: boolean): boolean {
	const [seen, setSeen] = useState(false);
	useEffect(() => {
		const el = ref.current;
		if (!wanted || seen || !el) return;
		let timer = 0;
		const watch = new IntersectionObserver(([entry]) => {
			clearTimeout(timer);
			if (entry?.isIntersecting)
				timer = window.setTimeout(() => setSeen(true), DWELL);
		});
		watch.observe(el);
		return () => {
			clearTimeout(timer);
			watch.disconnect();
		};
	}, [ref, wanted, seen]);
	return seen;
}

function AskRow({
	threadId,
	turn,
	solo,
	tookMs,
	here,
	onPick,
}: {
	threadId: string;
	turn: OutlineTurn;
	/** 能写行数 */
	solo: boolean;
	tookMs: number | undefined;
	here: Ref<HTMLButtonElement> | undefined;
	onPick: (turn: OutlineTurn) => void;
}): ReactNode {
	const { t, i18n } = useTranslation();
	const row = useRef<HTMLLIElement>(null);
	const seen = useSeen(row, solo && turn.edited);
	const result = turn.edited || turn.stopped !== undefined;
	const text = turn.text || t("transcript.rail.noText");
	const brief = isBrief(turn.text);
	const tone = result ? "lead" : brief ? "brief" : "talk";
	const when = [
		turn.at === undefined ? "" : formatClock(turn.at, i18n.language),
		tookMs === undefined ? "" : formatTook(tookMs, i18n.language),
	]
		.filter(Boolean)
		.join(" · ");
	const time = (
		<span className="ml-auto shrink-0 whitespace-nowrap text-faint text-xs tabular-nums">
			{when}
		</span>
	);
	return (
		<li
			ref={row}
			className="ask-row relative pl-2.5"
			data-tone={tone}
			data-here={here ? "" : undefined}
			data-stopped={turn.stopped ? "" : undefined}
		>
			<button
				ref={here}
				type="button"
				aria-current={here ? "location" : undefined}
				className={`flex min-h-11 w-full flex-col justify-center gap-1.5 rounded-lg px-2 text-left ${result ? "py-2.5" : "py-2"} ${here ? "bg-accent-soft" : "hover:bg-hover"}`}
				onClick={() => onPick(turn)}
			>
				<span className="flex w-full items-baseline gap-3">
					<span
						className={`line-clamp-2 min-w-0 break-words leading-snug ${
							brief
								? `text-sm ${result || here ? "text-fg" : "text-faint"}`
								: result || here
									? "font-semibold text-base text-fg"
									: "text-muted text-sm"
						}`}
					>
						{text}
					</span>
					{!result && time}
				</span>
				{result && (
					<span className="flex w-full items-center gap-2">
						<span className="flex min-w-0 flex-col gap-1">
							{turn.stopped && <AskStopped why={turn.stopped} />}
							{turn.edited && (
								<AskFiles threadId={threadId} turn={turn} count={seen} />
							)}
						</span>
						{time}
					</span>
				)}
			</button>
		</li>
	);
}
