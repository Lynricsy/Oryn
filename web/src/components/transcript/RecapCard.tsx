/**
 * 回顾卡（M54）：主线里 `post_recap` 调用的直出渲染，取代普通气泡。一份安静的「日刊」：
 * - 刊头：小号加宽字距的「每日回顾」+ 日期（时间窗终点，按设置的时区与界面语言），右侧淡色写覆盖起点；下面一粗一细两条发丝线。
 * - 导语（`headline`）比正文大一档、行高舒展；还没流到时是两条占位。
 * - 三段，空段不显示：「做成了」（完成色的勾，超过 {@link DONE_FIRST} 条折叠其余）、「还在路上」（行首状态点，在等你用强调色，
 *   卡住 / 出错另写一个小标签，颜色不是唯一的信号）、「今天建议」（序号、标题、淡色理由；带建议卡的给「开始」「不要了」，
 *   状态随建议卡实时变化：已开始 / 已不要 / 已过期；结果到之前按钮不可点；没有 `ask` 的只展示）。
 * - 引用是紧凑的胶囊：事项（状态点 + 编号 + 标题，取已缓存的事项列表）、线程（索引里的标题与状态，点进线程）、PR（`repo#34`，
 *   外链 GitHub）；认不出的原样小字显示。
 * - 流式：挂载时还在流式的卡，之后出现的段与条目轻微淡入（`recap-card.css`，减少动态时不动）；从历史里渲染的卡不动。
 * - 主线折叠行展开后的原始行里（`InFoldContext`）只留一行提要，整张卡已经作为发言显示在外面。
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
import {
	useWorkItems,
	type WorkItem,
	type WorkItemStatus,
} from "../../api/workitem-queries";
import { threadBotId } from "../../lib/bots";
import {
	formatInZone,
	normalizeRecap,
	parseRecapRef,
	type RecapNextView,
	type RecapOpenState,
	type RecapView,
	recapWindow,
} from "../../lib/recap";
import { useIndex } from "../../state/stores";
import type { ToolInlineProps } from "../../tool-render/types";
import { detailsRecord } from "../../tool-render/util";
import { useSuggestionResolve } from "../attention/SuggestionList";
import { Icon } from "../ui/icons";
import { Button } from "../ui/primitives";
import { useWorkItemLink } from "../workitems/item-link";
import { STATUS_TONE } from "../workitems/work-item-view";
import { ThreadChip } from "./ActivityLine";
import { InFoldContext, TranscriptContext } from "./context";
import "./recap-card.css";

/** 「做成了」先显示的条数。 */
const DONE_FIRST = 3;

/** 引用胶囊：比活动行的 chip 更安静（无描边、极淡底、次要色），悬停才提亮；高 24px。 */
const REF_CHIP =
	"inline-flex h-6 max-w-[15rem] items-center gap-1.5 rounded-full bg-fg/[0.045] px-2 text-muted text-xs transition-colors duration-150 hover:bg-fg/[0.08] hover:text-fg";

/** 「还在路上」的状态点。 */
const OPEN_DOT: Record<RecapOpenState, string> = {
	running: "bg-transparent ring-1 ring-muted ring-inset",
	waiting_owner: "bg-accent",
	blocked: "bg-warn",
	error: "bg-err",
};

/** 非 running 的状态另写一个小标签（与状态点同色系的文字色）。 */
const OPEN_TAG: Record<RecapOpenState, string> = {
	running: "text-muted",
	waiting_owner: "text-accent-ink",
	blocked: "text-warn-ink",
	error: "text-err",
};

const ITEM_DOT: Record<string, string> = {
	ok: "bg-ok",
	warn: "bg-warn",
	neutral: "bg-ghost",
};

/** 建议在卡上的状态：`pending` 结果还没到或状态还在取；`null` 不知道（不显示按钮也不显示标签）。 */
type NextState = BotSuggestionStatus | "pending" | null;

export function RecapCard(p: ToolInlineProps): ReactNode {
	const inFold = useContext(InFoldContext);
	return inFold ? <RecapLine p={p} /> : <RecapFull p={p} />;
}

/** 折叠行里的一行提要。 */
function RecapLine({ p }: { p: ToolInlineProps }): ReactNode {
	const { t } = useTranslation();
	const { headline } = normalizeRecap(p.liveArgs ?? p.args);
	return (
		<div
			ref={p.rootRef}
			data-testid="recap-line"
			className="flex min-w-0 items-center gap-2 text-muted text-xs"
		>
			<Icon name="newspaper" size={13} aria-hidden className="text-faint" />
			<span className="shrink-0 font-medium">
				{t("proactive.recap.eyebrow")}
			</span>
			{headline && <span className="min-w-0 truncate">{headline}</span>}
		</div>
	);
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
	const day = formatInZone(win?.end ?? Date.now(), lang, win?.tz ?? "", {
		month: "long",
		day: "numeric",
		weekday: "short",
	});
	const live = !readOnly && botId !== undefined;
	const ids = recap.next.flatMap((n) =>
		n.suggestionId ? [n.suggestionId] : [],
	);
	const states = useSuggestionStates(live ? botId : undefined, ids);
	const items = useItemIndex(live && hasItemRef(recap) ? botId : undefined);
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
			className="@container w-full min-w-0 max-w-[42rem] rounded-lg border border-border bg-panel px-4 pt-3.5 pb-4 @md:px-5"
		>
			<header className="flex min-w-0 flex-wrap items-baseline gap-x-3 gap-y-0.5">
				<h3
					id={titleId}
					className="m-0 flex min-w-0 items-baseline gap-2 font-normal"
				>
					<span className="shrink-0 font-semibold text-[11px] text-accent-ink uppercase tracking-[0.14em]">
						{t("proactive.recap.eyebrow")}
					</span>
					<span className="min-w-0 truncate font-medium text-[13px] text-fg tabular-nums">
						{day}
					</span>
				</h3>
				{win && (
					<span className="ml-auto shrink-0 text-2xs text-faint tabular-nums">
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
			</header>
			<div aria-hidden className="recap-rule" />
			{recap.headline ? (
				<p
					className={`m-0 text-pretty break-words text-[15px] text-fg leading-7 ${fade}`}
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
			{recap.done.length > 0 && (
				<Section
					label={t("proactive.recap.done")}
					count={recap.done.length}
					fade={fade}
				>
					<ul className="m-0 flex list-none flex-col gap-2 p-0">
						{done.map((line, i) => (
							<li
								// biome-ignore lint/suspicious/noArrayIndexKey: 条目没有 id，流式中只在末尾追加
								key={i}
								className={`grid grid-cols-[16px_minmax(0,1fr)] gap-x-2.5 ${fade}`}
							>
								<Icon
									name="check"
									size={14}
									aria-hidden
									className="mt-[7px] text-ok"
								/>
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
							className="mt-1.5 ml-[26px] inline-flex h-6 items-center gap-1 rounded-md px-1.5 text-faint text-xs transition-colors duration-150 hover:bg-hover hover:text-fg"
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
			{recap.open.length > 0 && (
				<Section
					label={t("proactive.recap.open")}
					count={recap.open.length}
					fade={fade}
				>
					<ul className="m-0 flex list-none flex-col gap-2 p-0">
						{recap.open.map((line, i) => (
							<li
								// biome-ignore lint/suspicious/noArrayIndexKey: 同上
								key={i}
								data-recap-state={line.state}
								className={`grid grid-cols-[16px_minmax(0,1fr)] gap-x-2.5 ${fade}`}
							>
								<span
									aria-hidden
									className={`mt-[11px] ml-[4px] h-[7px] w-[7px] rounded-full ${OPEN_DOT[line.state]}`}
								/>
								<p className="m-0 min-w-0 break-words text-fg text-sm leading-7">
									{line.state === "running" ? (
										<span className="sr-only">
											{t("proactive.recap.state.running")}：
										</span>
									) : (
										<span
											className={`mr-1.5 font-medium ${OPEN_TAG[line.state]}`}
										>
											{t(`proactive.recap.state.${line.state}`)}
											<span className="sr-only">：</span>
										</span>
									)}
									{line.text}
									<InlineRefs refs={line.refs} items={items} />
								</p>
							</li>
						))}
					</ul>
				</Section>
			)}
			{recap.next.length > 0 && (
				<Section label={t("proactive.recap.next")} fade={fade}>
					<ol className="m-0 flex list-none flex-col gap-3 p-0">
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
		</article>
	);
}

function Section({
	label,
	count,
	fade,
	children,
}: {
	label: string;
	count?: number;
	fade: string;
	children: ReactNode;
}): ReactNode {
	const id = useId();
	return (
		<section
			aria-labelledby={id}
			className={`mt-4 border-border border-t pt-3.5 ${fade}`}
		>
			<h4
				id={id}
				className="m-0 mb-2.5 flex items-baseline gap-1.5 font-semibold text-muted text-xs"
			>
				{label}
				{count !== undefined && count > 1 && (
					<span className="font-semibold text-faint tabular-nums">{count}</span>
				)}
			</h4>
			{children}
		</section>
	);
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
			className={`grid grid-cols-[16px_minmax(0,1fr)] gap-x-2.5 ${fade}`}
		>
			<span
				aria-hidden
				className="text-right font-semibold text-[13px] text-accent-ink tabular-nums leading-6"
			>
				{index + 1}
			</span>
			<div className="flex min-w-0 flex-col gap-1.5 @lg:flex-row @lg:items-start @lg:gap-4">
				<div className="min-w-0 flex-1">
					<p className="m-0 break-words font-medium text-fg text-sm leading-6">
						{n.title}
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
	return [...recap.done, ...recap.open, ...recap.next].some((l) =>
		l.refs.some((r) => parseRecapRef(r).kind === "item"),
	);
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
