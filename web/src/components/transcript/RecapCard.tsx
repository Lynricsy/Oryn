/**
 * 回顾卡（M54）：主线里 `post_recap` 调用的直出渲染，取代普通气泡。一份「日刊」：
 * - 刊头：强调色淡染的一条（`recap-card.css`），左边是日历块（月 + 大号日期，时间窗终点，按设置的时区与界面语言），中间是
 *   「每日回顾」+ 星期与覆盖起点，宽卡右侧三格数字（做成 / 在路上 / 建议）。
 * - 导语（`headline`）比正文大一档、左侧一道强调色竖线；还没流到时是两条占位。
 * - 主 Bot 的回顾在导语下先列主人自己开的线程，按项目各一段总体进展（项目徽标 + 项目名 + 正文 + 引用），不带段标题：这是
 *   回顾的主体。徽标按项目名取项目列表里的图标（与侧栏同一个 `ProjectBadge`）；对不上的（「其他」、已归档、分享页）用名字首字。
 * - 其后各段，空段不显示，段标题前是同色系的图标色块：「做成了」（完成色圆底的勾，超过 {@link DONE_FIRST} 条折叠其余）、
 *   「还在路上」（行首是带图标的状态标签，颜色不是唯一的信号）；主 Bot 的回顾另有「其他 Bot 的线程」
 *   （行首同样是状态标签，多一个「做完了」）；「今天建议」（每条一块浅底瓦片：实心序号、标题、淡色理由；带建议卡的给「开始」「不要了」，
 *   状态随建议卡实时变化：已开始 / 已不要 / 已过期；结果到之前按钮不可点；没有 `ask` 的只展示）。
 * - 引用是紧凑的胶囊：事项（状态点 + 编号 + 标题，取已缓存的事项列表）、线程（索引里的标题与状态，点进线程）、PR（`repo#34`，
 *   外链 GitHub）；认不出的原样小字显示。
 * - 流式：挂载时还在流式的卡，之后出现的段与条目轻微淡入（`recap-card.css`，减少动态时不动）；从历史里渲染的卡不动。
 * - 只读（分享页）不取建议与事项、不给按钮。
 * 建议的状态：「接下来」里还列着的是 open；否则取巡视的近期建议（任何状态）；本页刚处理过的先按本地记录显示。
 */
import {
	Fragment,
	type ReactNode,
	type RefObject,
	useCallback,
	useContext,
	useEffect,
	useId,
	useMemo,
	useRef,
	useState,
} from "react";
import { useTranslation } from "react-i18next";
import { Link, useLocation } from "react-router";
import { useAttention } from "../../api/attention-queries";
import {
	type BotSuggestionStatus,
	useBotPatrol,
} from "../../api/patrol-queries";
import { useProjects } from "../../api/queries";
import {
	useWorkItems,
	type WorkItem,
	type WorkItemStatus,
} from "../../api/workitem-queries";
import { threadBotId } from "../../lib/bots";
import {
	dateParts,
	formatInZone,
	normalizeRecap,
	parseRecapRef,
	type RecapNextView,
	type RecapThreadState,
	type RecapThreadView,
	type RecapView,
	recapWindow,
} from "../../lib/recap";
import { useIndex } from "../../state/stores";
import type { ToolInlineProps } from "../../tool-render/types";
import { detailsRecord } from "../../tool-render/util";
import { useSuggestionResolve } from "../attention/SuggestionList";
import { ProjectBadge } from "../ui/data";
import { Icon, type IconName } from "../ui/icons";
import { Button } from "../ui/primitives";
import { useWorkItemLink } from "../workitems/item-link";
import { STATUS_TONE } from "../workitems/work-item-view";
import { ThreadChip } from "./ActivityLine";
import { TranscriptContext } from "./context";
import "./recap-card.css";

/** 「做成了」先显示的条数。 */
const DONE_FIRST = 3;

/** 引用胶囊：比活动行的 chip 更安静（无描边、极淡底、次要色），悬停才提亮；高 24px。 */
const REF_CHIP =
	"inline-flex h-6 max-w-[15rem] items-center gap-1.5 rounded-full bg-fg/[0.045] px-2 text-muted text-xs transition-colors duration-150 hover:bg-fg/[0.08] hover:text-fg";

/** 带状态的行（「还在路上」与两段线程）行首的状态标签：同色系的淡底加文字，颜色不是唯一的信号。 */
const STATE_TAG: Record<RecapThreadState, string> = {
	done: "bg-ok/12 text-ok-ink",
	running: "bg-fg/[0.06] text-muted",
	waiting_owner: "bg-accent/12 text-accent-ink",
	blocked: "bg-warn/15 text-warn-ink",
	error: "bg-err/10 text-err",
};

/** 状态标签里的小图标。 */
const STATE_ICON: Record<RecapThreadState, IconName> = {
	done: "check",
	running: "circleHalf",
	waiting_owner: "hand",
	blocked: "hourglass",
	error: "alert",
};

/** 段落标题前的色块：做成了用完成色，还在路上用强调色，其他 Bot 的线程用中性色，今天建议用提示色。 */
type SectionTone = "done" | "open" | "bots" | "next";

const SECTION_BADGE: Record<SectionTone, string> = {
	done: "bg-ok/12 text-ok-ink",
	open: "bg-accent/12 text-accent-ink",
	bots: "bg-fg/[0.06] text-muted",
	next: "bg-warn/15 text-warn-ink",
};

const SECTION_ICON: Record<SectionTone, IconName> = {
	done: "checkCircle",
	open: "circleHalf",
	bots: "robot",
	next: "lightbulb",
};

const ITEM_DOT: Record<string, string> = {
	ok: "bg-ok",
	warn: "bg-warn",
	neutral: "bg-ghost",
};

/** 建议在卡上的状态：`pending` 结果还没到或状态还在取；`null` 不知道（不显示按钮也不显示标签）。 */
type NextState = BotSuggestionStatus | "pending" | null;

export function RecapCard(p: ToolInlineProps): ReactNode {
	return <RecapFull p={p} />;
}

function RecapFull({ p }: { p: ToolInlineProps }): ReactNode {
	const { t, i18n } = useTranslation();
	const lang = i18n.language;
	const ctx = useContext(TranscriptContext);
	const readOnly = ctx?.readOnly === true;
	const botId = useIndex((s) => {
		const th = ctx ? s.threads[ctx.threadId] : undefined;
		return th ? threadBotId(th) : undefined;
	});
	const details = detailsRecord(p.result);
	const ended = p.result !== undefined;
	// 结果里的内容带建议 id；结果到之前用参数（流式中残缺）
	const recap = useMemo(
		() =>
			normalizeRecap(
				details && "content" in details
					? details.content
					: (p.liveArgs ?? p.args),
			),
		[details, p.liveArgs, p.args],
	);
	const win = recapWindow(details);
	const runId =
		details && typeof details.runId === "string" ? details.runId : undefined;
	// 挂载时还在流式：之后出现的段与条目淡入；历史里的卡不动
	const enter = useRef(p.streaming === true || !ended).current;
	const titleId = useId();
	const date = dateParts(win?.end ?? Date.now(), lang, win?.tz ?? "");
	const live = !readOnly && botId !== undefined;
	const ids = recap.next.flatMap((n) =>
		n.suggestionId ? [n.suggestionId] : [],
	);
	const states = useSuggestionStates(live ? botId : undefined, ids);
	const items = useItemIndex(live && hasItemRef(recap) ? botId : undefined);
	const projectList = useProjects(live && recap.projects.length > 0).data
		?.projects;
	const self = useRef<HTMLElement | null>(null);
	const rootRef = p.rootRef;
	const setRef = useCallback(
		(el: HTMLElement | null) => {
			self.current = el;
			rootRef?.(el as HTMLDivElement | null);
		},
		[rootRef],
	);
	useRevealOnArrival(runId, self);
	const [allDone, setAllDone] = useState(false);
	const done = allDone ? recap.done : recap.done.slice(0, DONE_FIRST);
	const hiddenDone = recap.done.length - DONE_FIRST;
	const fade = enter ? "recap-enter" : "";
	return (
		<article
			ref={setRef}
			data-testid="recap-card"
			data-view-call={p.toolCallId}
			{...(runId ? { "data-recap-run": runId } : {})}
			aria-labelledby={titleId}
			className="@container w-full min-w-0 max-w-[42rem] overflow-hidden rounded-[14px] border border-border bg-panel shadow-xs"
		>
			<header className="recap-masthead flex min-w-0 items-center gap-3.5 px-4 py-3.5 @md:px-5">
				<div
					aria-hidden
					className="flex h-[52px] w-12 shrink-0 flex-col items-center justify-center rounded-[10px] bg-panel shadow-xs ring-1 ring-border"
				>
					<span className="font-semibold text-[10px] text-accent-ink leading-none">
						{date.month}
					</span>
					<span className="mt-1 font-semibold text-[22px] text-fg tabular-nums leading-none">
						{date.day}
					</span>
				</div>
				<div className="flex min-w-0 flex-1 flex-col gap-0.5">
					<h3
						id={titleId}
						className="m-0 flex min-w-0 items-baseline gap-2 font-semibold text-[15px] text-fg"
					>
						<span className="shrink-0">{t("proactive.recap.eyebrow")}</span>
						<span className="min-w-0 truncate font-normal text-[13px] text-muted">
							{date.weekday}
						</span>
					</h3>
					{win && (
						<span className="truncate text-faint text-xs tabular-nums">
							{t("proactive.recap.since", {
								when: formatInZone(win.start, lang, win.tz, {
									month: "short",
									day: "numeric",
									hour: "2-digit",
									minute: "2-digit",
								}),
							})}
						</span>
					)}
				</div>
				{recap.headline && (
					<dl className="m-0 hidden shrink-0 items-stretch @md:flex">
						<Stat
							value={recap.done.length}
							label={t("proactive.recap.statDone")}
							tone="done"
						/>
						<Stat
							value={recap.open.length}
							label={t("proactive.recap.statOpen")}
							tone="open"
						/>
						<Stat
							value={recap.next.length}
							label={t("proactive.recap.statNext")}
							tone="next"
						/>
					</dl>
				)}
			</header>
			<div className="px-4 pt-3.5 pb-4 @md:px-5">
				{recap.headline ? (
					<p
						className={`recap-lede m-0 text-pretty break-words text-[15.5px] text-fg leading-7 ${fade}`}
					>
						{recap.headline}
					</p>
				) : (
					<div className="flex flex-col gap-2 py-1.5">
						<span className="sr-only" role="status">
							{t("proactive.recap.writing")}
						</span>
						<span aria-hidden className="recap-skel h-3.5 w-4/5" />
						<span aria-hidden className="recap-skel h-3.5 w-3/5" />
					</div>
				)}
				{recap.projects.length > 0 && (
					<section
						aria-label={t("proactive.recap.projects")}
						data-testid="recap-projects"
						className={`mt-4 ${fade}`}
					>
						<ul className="m-0 flex list-none flex-col gap-3 p-0">
							{recap.projects.map((p, i) => (
								<li
									// biome-ignore lint/suspicious/noArrayIndexKey: 条目没有 id，流式中只在末尾追加
									key={i}
									data-recap-project={p.project}
									className={`grid grid-cols-[18px_minmax(0,1fr)] gap-x-2.5 ${fade}`}
								>
									<span className="mt-[5px] flex">
										<ProjectBadge
											name={p.project}
											icon={
												projectList?.find((x) => x.name === p.project)?.icon
											}
											size={18}
										/>
									</span>
									<div className="min-w-0">
										<p className="m-0 break-words font-semibold text-fg text-sm leading-7">
											{p.project}
										</p>
										<p className="m-0 break-words text-fg text-sm leading-6">
											{p.text}
											<InlineRefs refs={p.refs} items={items} />
										</p>
									</div>
								</li>
							))}
						</ul>
					</section>
				)}
				{recap.done.length > 0 && (
					<Section
						label={t("proactive.recap.done")}
						count={recap.done.length}
						tone="done"
						fade={fade}
					>
						<ul className="m-0 flex list-none flex-col gap-1.5 p-0">
							{done.map((line, i) => (
								<li
									// biome-ignore lint/suspicious/noArrayIndexKey: 条目没有 id，流式中只在末尾追加
									key={i}
									className={`grid grid-cols-[18px_minmax(0,1fr)] gap-x-2.5 ${fade}`}
								>
									<span
										aria-hidden
										className="mt-[5px] flex h-[18px] w-[18px] items-center justify-center rounded-full bg-ok/12 text-ok-ink"
									>
										<Icon name="check" size={11} />
									</span>
									<p className="m-0 min-w-0 break-words text-fg text-sm leading-7">
										{line.text}
										<InlineRefs refs={line.refs} items={items} />
									</p>
								</li>
							))}
						</ul>
						{hiddenDone > 0 && (
							<button
								type="button"
								aria-expanded={allDone}
								data-testid="recap-done-more"
								onClick={() => setAllDone(!allDone)}
								className="mt-1.5 ml-[28px] inline-flex h-6 items-center gap-1 rounded-md px-1.5 text-faint text-xs transition-colors duration-150 hover:bg-hover hover:text-fg"
							>
								<Icon
									name={allDone ? "chevronUp" : "chevronDown"}
									size={12}
									aria-hidden
								/>
								{allDone
									? t("proactive.recap.showFewer")
									: t("proactive.recap.showMore", { count: hiddenDone })}
							</button>
						)}
					</Section>
				)}
				{(
					[
						["open", recap.open],
						["bots", recap.otherBots],
					] as const
				).map(
					([tone, lines]) =>
						lines.length > 0 && (
							<Section
								key={tone}
								label={t(`proactive.recap.${tone}`)}
								count={lines.length}
								tone={tone}
								fade={fade}
							>
								<StateLines lines={lines} items={items} fade={fade} />
							</Section>
						),
				)}
				{recap.next.length > 0 && (
					<Section label={t("proactive.recap.next")} tone="next" fade={fade}>
						<ol className="m-0 flex list-none flex-col gap-2 p-0">
							{recap.next.map((n, i) => (
								<NextLine
									// biome-ignore lint/suspicious/noArrayIndexKey: 同上
									key={i}
									index={i}
									next={n}
									botId={live ? botId : undefined}
									state={
										n.suggestionId
											? (states.get(n.suggestionId) ?? null)
											: n.asks && !ended && live
												? "pending"
												: null
									}
									items={items}
									fade={fade}
								/>
							))}
						</ol>
					</Section>
				)}
			</div>
		</article>
	);
}

/** 刊头右侧的一格数字。 */
function Stat({
	value,
	label,
	tone,
}: {
	value: number;
	label: string;
	tone: keyof typeof STAT_TEXT;
}): ReactNode {
	return (
		<div className="flex min-w-[56px] flex-col items-center border-border/70 border-l px-3 first:border-l-0">
			<dd
				className={`m-0 flex items-center gap-1 font-semibold text-[18px] tabular-nums leading-6 ${STAT_TEXT[tone]}`}
			>
				<Icon name={SECTION_ICON[tone]} size={13} aria-hidden />
				{value}
			</dd>
			<dt className="text-[11px] text-faint">{label}</dt>
		</div>
	);
}

const STAT_TEXT: Record<"done" | "open" | "next", string> = {
	done: "text-ok-ink",
	open: "text-accent-ink",
	next: "text-warn-ink",
};

/** 带状态的行：行首是状态标签（图标 + 文字），其后正文与引用。 */
function StateLines({
	lines,
	items,
	fade,
}: {
	lines: readonly RecapThreadView[];
	items: ItemIndex;
	fade: string;
}): ReactNode {
	const { t } = useTranslation();
	return (
		<ul className="m-0 flex list-none flex-col gap-1.5 p-0">
			{lines.map((line, i) => (
				<li
					// biome-ignore lint/suspicious/noArrayIndexKey: 条目没有 id，流式中只在末尾追加
					key={i}
					data-recap-state={line.state}
					className={fade}
				>
					<p className="m-0 min-w-0 break-words text-fg text-sm leading-7">
						<span
							className={`mr-2 inline-flex h-5 items-center gap-1 rounded-full px-1.5 align-[1px] font-medium text-[11px] ${STATE_TAG[line.state]}`}
						>
							<Icon name={STATE_ICON[line.state]} size={11} aria-hidden />
							{t(`proactive.recap.state.${line.state}`)}
							<span className="sr-only">：</span>
						</span>
						{line.text}
						<InlineRefs refs={line.refs} items={items} />
					</p>
				</li>
			))}
		</ul>
	);
}

function Section({
	label,
	count,
	tone,
	fade,
	children,
}: {
	label: string;
	count?: number;
	tone: SectionTone;
	fade: string;
	children: ReactNode;
}): ReactNode {
	const id = useId();
	return (
		<section aria-labelledby={id} className={`mt-5 ${fade}`}>
			<h4
				id={id}
				className="m-0 mb-2 flex items-center gap-2 font-semibold text-[13px] text-fg"
			>
				<span
					aria-hidden
					className={`flex h-5 w-5 items-center justify-center rounded-md ${SECTION_BADGE[tone]}`}
				>
					<Icon name={SECTION_ICON[tone]} size={12} />
				</span>
				{label}
				{count !== undefined && count > 1 && (
					<span className="font-medium text-faint text-xs tabular-nums">
						{count}
					</span>
				)}
			</h4>
			{children}
		</section>
	);
}

/** 下一步标题前的小图标：按第一个引用的种类（PR、线程、事项），其余是灯泡。 */
function nextIcon(refs: readonly string[]): IconName {
	const first = refs[0];
	switch (first ? parseRecapRef(first).kind : "raw") {
		case "pr":
			return "pullRequest";
		case "thread":
			return "chats";
		case "item":
			return "target";
		default:
			return "lightbulb";
	}
}

function NextLine({
	index,
	next: n,
	botId,
	state,
	items,
	fade,
}: {
	index: number;
	next: RecapNextView;
	botId: string | undefined;
	state: NextState;
	items: ItemIndex;
	fade: string;
}): ReactNode {
	return (
		<li
			data-recap-next={n.suggestionId ?? ""}
			className={`grid grid-cols-[22px_minmax(0,1fr)] gap-x-3 rounded-[10px] bg-inset/70 px-3 py-2.5 ring-1 ring-border/60 ring-inset ${fade}`}
		>
			<span
				aria-hidden
				className="mt-px flex h-[22px] w-[22px] items-center justify-center rounded-full bg-accent font-semibold text-[12px] text-accent-fg tabular-nums"
			>
				{index + 1}
			</span>
			<div className="flex min-w-0 flex-col gap-1.5 @lg:flex-row @lg:items-start @lg:gap-4">
				<div className="min-w-0 flex-1">
					<p className="m-0 flex min-w-0 items-start gap-2 break-words font-medium text-fg text-sm leading-6">
						<span
							aria-hidden
							className="mt-[3px] flex h-[18px] w-[18px] shrink-0 items-center justify-center rounded-[5px] bg-panel text-accent-ink ring-1 ring-border"
						>
							<Icon name={nextIcon(n.refs)} size={11} />
						</span>
						<span className="min-w-0">{n.title}</span>
					</p>
					{n.why && (
						<p className="m-0 break-words text-[13px] text-muted leading-5">
							{n.why}
						</p>
					)}
					<Refs refs={n.refs} items={items} />
				</div>
				{botId && n.suggestionId && state !== null ? (
					<NextActions
						botId={botId}
						id={n.suggestionId}
						title={n.title}
						state={state}
					/>
				) : state === "pending" ? (
					<PendingActions title={n.title} />
				) : null}
			</div>
		</li>
	);
}

const ACTIONS = "flex shrink-0 items-center gap-1 @lg:pt-0.5";

/** 结果还没到：按钮先占位、不可点。 */
function PendingActions({ title }: { title: string }): ReactNode {
	const { t } = useTranslation();
	return (
		<div className={ACTIONS}>
			<Button
				size="sm"
				variant="accent"
				icon="play"
				disabled
				aria-label={t("proactive.recap.startLabel", { title })}
			>
				{t("proactive.suggestion.start")}
			</Button>
			<Button size="sm" variant="ghost" disabled>
				{t("proactive.suggestion.dismiss")}
			</Button>
		</div>
	);
}

function NextActions({
	botId,
	id,
	title,
	state,
}: {
	botId: string;
	id: string;
	title: string;
	state: Exclude<NextState, null>;
}): ReactNode {
	const { t } = useTranslation();
	const [handled, setHandled] = useState<"accepted" | "dismissed" | null>(null);
	// 成功回调在发出请求那次渲染里就绑好了：按的是哪个按钮记在 ref 里
	const last = useRef<"start" | "dismiss">("start");
	const { act, busy } = useSuggestionResolve({ botId, id }, false, () =>
		setHandled(last.current === "start" ? "accepted" : "dismissed"),
	);
	// 服务端已经给出结局时以它为准；还列着 open 时先按本地刚处理的显示（推送稍后到）
	const shown =
		state === "open" || state === "pending" ? (handled ?? state) : state;
	if (shown === "open" || shown === "pending")
		return (
			<div className={ACTIONS}>
				<Button
					size="sm"
					variant="accent"
					icon="play"
					disabled={busy || shown === "pending"}
					aria-label={t("proactive.recap.startLabel", { title })}
					onClick={() => {
						last.current = "start";
						act("start");
					}}
				>
					{t("proactive.suggestion.start")}
				</Button>
				<Button
					size="sm"
					variant="ghost"
					disabled={busy || shown === "pending"}
					aria-label={t("proactive.recap.dismissLabel", { title })}
					onClick={() => {
						last.current = "dismiss";
						act("dismiss");
					}}
				>
					{t("proactive.suggestion.dismiss")}
				</Button>
			</div>
		);
	return (
		<p
			data-recap-next-state={shown}
			className={`m-0 inline-flex h-7 shrink-0 items-center gap-1 text-xs @lg:pt-0.5 ${shown === "accepted" ? "font-medium text-ok-ink" : "text-faint"}`}
		>
			{shown === "accepted" && <Icon name="check" size={12} aria-hidden />}
			{t(`proactive.recap.status.${shown}`)}
		</p>
	);
}

/** 事项编号 → 已缓存的标题与状态。 */
type ItemIndex = ReadonlyMap<number, Pick<WorkItem, "title" | "status">>;

const NO_ITEMS: ItemIndex = new Map();

function hasItemRef(recap: RecapView): boolean {
	return [
		...recap.projects,
		...recap.done,
		...recap.open,
		...recap.otherBots,
		...recap.next,
	].some((l) => l.refs.some((r) => parseRecapRef(r).kind === "item"));
}

/** 这个 Bot 的事项（开着的与关了的，与右栏同一份查询）；`botId` 为空时不取。 */
function useItemIndex(botId: string | undefined): ItemIndex {
	const open = useWorkItems(botId ?? "", "open", botId !== undefined);
	const closed = useWorkItems(botId ?? "", "closed", botId !== undefined);
	return useMemo(() => {
		if (!open.data && !closed.data) return NO_ITEMS;
		const m = new Map<number, Pick<WorkItem, "title" | "status">>();
		for (const it of [
			...(closed.data?.items ?? []),
			...(open.data?.items ?? []),
		])
			m.set(it.number, it);
		return m;
	}, [open.data, closed.data]);
}

/** 建议 id → 状态（见文件头）；`botId` 为空时不取，全部为 `pending` 以外的未知。 */
function useSuggestionStates(
	botId: string | undefined,
	ids: readonly string[],
): ReadonlyMap<string, Exclude<NextState, null>> {
	const on = botId !== undefined && ids.length > 0;
	const attention = useAttention(botId, on);
	const patrol = useBotPatrol(botId ?? "", on);
	const key = ids.join(",");
	return useMemo(() => {
		const out = new Map<string, Exclude<NextState, null>>();
		if (!on) return out;
		const open = new Set(
			(attention.data?.upcoming ?? [])
				.filter((u) => u.kind === "suggestion")
				.map((u) => u.id),
		);
		for (const id of key.split(",")) {
			if (open.has(id)) {
				out.set(id, "open");
				continue;
			}
			const recent = patrol.data?.recent.find((s) => s.id === id);
			if (recent) out.set(id, recent.status);
			else if (!attention.data || !patrol.data) out.set(id, "pending");
		}
		return out;
	}, [on, key, attention.data, patrol.data]);
}

/** 设置卡「在主线里看」跳过来时（`location.state.recapRun`）：这张卡出现就滚到它（只滚一次）。 */
function useRevealOnArrival(
	runId: string | undefined,
	el: RefObject<HTMLElement | null>,
): void {
	const location = useLocation();
	const want =
		typeof location.state === "object" &&
		location.state !== null &&
		"recapRun" in location.state
			? location.state.recapRun
			: undefined;
	const hit = runId !== undefined && want === runId;
	useEffect(() => {
		if (hit) el.current?.scrollIntoView({ block: "center" });
	}, [hit, el]);
}

/** 跟在一句话后面的引用胶囊（随文字折行，每个胶囊自成一块）。 */
function InlineRefs({
	refs,
	items,
}: {
	refs: readonly string[];
	items: ItemIndex;
}): ReactNode {
	// 用空格而不是外边距隔开：折到行首时空格被吞掉，胶囊与文字左对齐
	return refs.map((r) => (
		<Fragment key={r}>
			{" "}
			<span className="inline-flex max-w-full align-middle">
				<RefChip raw={r} items={items} />
			</span>
		</Fragment>
	));
}

/** 一行引用胶囊（「今天建议」的理由下面）；没有时不渲染。 */
function Refs({
	refs,
	items,
}: {
	refs: readonly string[];
	items: ItemIndex;
}): ReactNode {
	if (refs.length === 0) return null;
	return (
		<div className="mt-1.5 flex min-w-0 flex-wrap items-center gap-1.5">
			{refs.map((r) => (
				<RefChip key={r} raw={r} items={items} />
			))}
		</div>
	);
}

function RefChip({ raw, items }: { raw: string; items: ItemIndex }): ReactNode {
	const ref = parseRecapRef(raw);
	switch (ref.kind) {
		case "item":
			return <ItemRef number={ref.number} item={items.get(ref.number)} />;
		case "thread":
			return <ThreadChip threadId={ref.threadId} className={REF_CHIP} />;
		case "pr":
			return (
				<a
					href={ref.url}
					target="_blank"
					rel="noreferrer noopener"
					data-recap-ref="pr"
					title={`${ref.repo}#${ref.number}`}
					className={REF_CHIP}
				>
					<Icon
						name="pullRequest"
						size={12}
						aria-hidden
						className="shrink-0 text-faint"
					/>
					<span className="min-w-0 truncate tabular-nums">
						{ref.repo.split("/")[1]}#{ref.number}
					</span>
					<Icon
						name="arrowUpRight"
						size={11}
						aria-hidden
						className="shrink-0 text-faint"
					/>
				</a>
			);
		case "raw":
			return (
				<span
					data-recap-ref="raw"
					className="break-all font-mono text-2xs text-faint"
				>
					{ref.text}
				</span>
			);
	}
}

/** 事项胶囊：状态点 + 编号 + 标题（已缓存时），点了打开事项。 */
function ItemRef({
	number,
	item,
}: {
	number: number;
	item: Pick<WorkItem, "title" | "status"> | undefined;
}): ReactNode {
	const { t } = useTranslation();
	const link = useWorkItemLink(number);
	const status: WorkItemStatus | undefined = item?.status;
	const statusText = status ? t(`workItems.status.${status}`) : "";
	return (
		<Link
			{...link}
			data-recap-ref="item"
			data-work-item-chip={number}
			title={[`#${number}`, item?.title, statusText]
				.filter(Boolean)
				.join(" · ")}
			className={REF_CHIP}
		>
			{status ? (
				<span
					aria-hidden
					className={`mx-[3px] h-1.5 w-1.5 shrink-0 rounded-full ${ITEM_DOT[STATUS_TONE[status]] ?? ITEM_DOT.neutral}`}
				/>
			) : (
				<Icon
					name="target"
					size={12}
					aria-hidden
					className="shrink-0 text-faint"
				/>
			)}
			<span className="shrink-0 tabular-nums">#{number}</span>
			{item?.title && <span className="min-w-0 truncate">{item.title}</span>}
			{statusText && <span className="sr-only">{statusText}</span>}
		</Link>
	);
}
