/**
 * 手机侧栏的「线程」：每个空间、项目一块。等你的、出错的在最上面各列一次，块里不再重复，只在块头写数；
 * 块里先列在跑的和没看过的，其余收成「其余 N 条」。没有动静的块默认收起，头上写着共几条。
 * 分组、排序和行里的内容与宽屏的 `ThreadsPane` 是同一份。
 */
import type { ParseKeys } from "i18next";
import {
	memo,
	type ReactNode,
	type RefObject,
	useCallback,
	useLayoutEffect,
	useMemo,
	useRef,
	useState,
} from "react";
import { useTranslation } from "react-i18next";
import { Link, useMatch, useNavigate } from "react-router";
import type { Schemas, Thread } from "../../../api/client";
import { useArchivedThreads } from "../../../api/queries";
import type { Space } from "../../../api/space-queries";
import { askLine, askViewOf } from "../../../lib/ask-view";
import { formatRelative, formatUptime } from "../../../lib/format";
import {
	activityOf,
	cardId,
	type WaitingEntry,
	waitingEntryHref,
} from "../../../lib/inbox";
import { motionAllowed } from "../../../lib/motion";
import { plainSnippet } from "../../../lib/plain-snippet";
import { parseTitleCard } from "../../../lib/title";
import { workAlert } from "../../../lib/work-state";
import { archiveThreads } from "../../../state/archive";
import { openShellDialog } from "../../../state/shell-dialog";
import { useIndex } from "../../../state/stores";
import { uiStore, useSidebarShown, useUi } from "../../../state/ui";
import { AskFace, useAskWho, useWhoKeys } from "../../attention/ask-who";
import { openQuickAnswer } from "../../attention/QuickAnswerOverlay";
import { useWaitingQueue } from "../../attention/waiting-queue";
import { useSpaceWaiting } from "../../space/space-waiting";
import { ProjectBadge } from "../../ui/data";
import { Icon, type IconName } from "../../ui/icons";
import { EmptyLine } from "../../ui/QueryState";
import {
	closeOnCompact,
	PaneLinks,
	PaneLoadError,
	useActiveThreads,
	useNow,
	usePaneLink,
} from "../pane-parts";
import {
	inThreadsPane,
	needsYou,
	rollupState,
	type ScheduleStackGroup,
	type SidebarGroups,
	stackState,
	ThreadRow,
	type ThreadSection,
	useThreadGroups,
} from "../ThreadsPane";
import {
	Corner,
	Fold,
	PhoneLook,
	Rest,
	simpleRow,
	ThreadPic,
} from "./PhoneLine";

type Project = Schemas["Project"];

/** 超过这么多件只列前 5 件，其余去收件箱看。 */
const ASKS_MAX = 6;

/** 收起来也要看得见的：在跑、准备中、没看过，和正打开着的那条。 */
const live = (th: Thread, state = th.state) =>
	state === "working" || state === "provisioning" || th.unread;

// ---------- 等你的 ----------

/** 不是工作线程在问（Bot、协调者、换配置）：问的人在左，点开到它问的那处。 */
const AskRow = memo(function AskRow({
	entry,
	now,
}: {
	entry: WaitingEntry;
	now: number;
}): ReactNode {
	const { t, i18n } = useTranslation();
	const who = useAskWho(entry);
	const href = useIndex((s) => waitingEntryHref(entry, s.threads));
	const say = askLine(askViewOf(entry, t, now)).text;
	const d = formatUptime(Math.max(0, now - entry.since), i18n.language);
	return (
		<div className="ps-row" data-row={entry.key}>
			<Link to={href} className="ps-line" onClick={closeOnCompact}>
				<span className="ps-pic">
					<AskFace entry={entry} size={40} />
					<Corner state="awaiting_input" />
				</span>
				<span className="ps-mid" data-st="awaiting_input">
					<span className="ps-l1">
						<span className="ps-ti">{who.name}</span>
						<span
							aria-hidden
							className="ps-time"
							data-time={t("sidebar.waited", { d })}
							title={t("attention.waited", { d })}
						/>
						<span className="sr-only">{t("attention.waited", { d })}</span>
					</span>
					<span className="ps-l2">
						<span className="ps-tx" data-waiting-for="">
							{plainSnippet(say).text}
						</span>
					</span>
				</span>
			</Link>
		</div>
	);
});

/** 「N 件等你」：左边点开就答，右边进收件箱；下面就是那几件。`bare` 只要这一行。 */
export function PhoneInbox({
	now,
	bare = false,
}: {
	now: number;
	bare?: boolean;
}): ReactNode {
	const { t } = useTranslation();
	const queue = useWaitingQueue();
	const keys = useWhoKeys(queue);
	const faces = queue
		.filter((_, i) => keys.indexOf(keys[i] ?? "") === i)
		.slice(0, 3);
	const n = queue.length;
	const shown = n > ASKS_MAX ? queue.slice(0, ASKS_MAX - 1) : queue;
	return (
		<section className="ps-bl" data-asks={n > 0 ? "" : undefined}>
			<div className="ps-inbox">
				{n > 0 && (
					<button
						type="button"
						data-testid="inbox-waiting"
						aria-haspopup="dialog"
						aria-label={t("attention.quick.open", { count: n })}
						onClick={() => {
							closeOnCompact();
							openQuickAnswer();
						}}
					>
						<span aria-hidden className="ps-stack">
							{faces.map((e) => (
								<span key={cardId(e)}>
									<AskFace entry={e} size={28} />
								</span>
							))}
						</span>
						<b>
							{n > 999 ? t("attention.many") : t("inbox.waiting", { count: n })}
						</b>
					</button>
				)}
				<Link to="/inbox" data-testid="inbox-entry" onClick={closeOnCompact}>
					{n === 0 && (
						<span aria-hidden className="ps-sic">
							<Icon name="tray" size={20} />
						</span>
					)}
					<span>{t("inbox.title")}</span>
					<Icon name="chevronRight" size={14} aria-hidden />
				</Link>
			</div>
			{!bare &&
				shown.map((e) =>
					e.thread ? (
						<div key={e.key} className="ps-row" data-row={e.thread.id}>
							<ThreadRow
								thread={e.thread}
								now={now}
								inbox
								{...(e.input
									? { ask: askLine(askViewOf(e, t, now)).text }
									: {})}
							/>
						</div>
					) : (
						<AskRow key={e.key} entry={e} now={now} />
					),
				)}
			{!bare && n > shown.length && (
				<Link to="/inbox" className="ps-rest" onClick={closeOnCompact}>
					<span aria-hidden className="ps-minis" />
					{t("sidebar.moreAsks", { count: n - shown.length })}
					<Icon name="chevronRight" size={14} aria-hidden />
				</Link>
			)}
		</section>
	);
}

// ---------- 块 ----------

interface Jump {
	key: "wait" | "err" | "run" | "new" | "push";
	label: string;
	ids: readonly string[];
}

/** 块头的数，各自能点。一行放得下就一行；放不下分两行，标签挨着，点按区往外伸。 */
function Jumps({
	list,
	total,
	onJump,
}: {
	list: readonly Jump[];
	total: number;
	onJump: (to: Jump) => void;
}): ReactNode {
	const { t } = useTranslation();
	const box = useRef<HTMLSpanElement>(null);
	const [two, setTwo] = useState(false);
	const text = list.map((j) => j.label).join("|");
	// biome-ignore lint/correctness/useExhaustiveDependencies: 字变了要重量
	useLayoutEffect(() => {
		const el = box.current;
		if (!el) return;
		const measure = () => {
			el.removeAttribute("data-two");
			const over = el.scrollWidth > el.clientWidth + 1;
			if (over) el.setAttribute("data-two", "");
			const first = el.firstElementChild as HTMLElement | null;
			for (const b of el.children)
				b.toggleAttribute(
					"data-low",
					over && (b as HTMLElement).offsetTop > (first?.offsetTop ?? 0) + 4,
				);
			setTwo(over);
		};
		measure();
		if (typeof ResizeObserver === "undefined") return;
		let size = `${el.clientWidth}x${el.clientHeight}`;
		const ro = new ResizeObserver(() => {
			// 宽度变了，或字号变了（高度跟着变）
			if (`${el.clientWidth}x${el.clientHeight}` === size) return;
			measure();
			size = `${el.clientWidth}x${el.clientHeight}`;
		});
		ro.observe(el);
		return () => ro.disconnect();
	}, [text]);
	if (list.length === 0)
		return (
			<span className="ps-jn">
				{total > 0
					? t("sidebar.threadCount", { count: total })
					: t("sidebar.noThreadsHere")}
			</span>
		);
	return (
		<span ref={box} className="ps-jumps" data-two={two ? "" : undefined}>
			{list.map((j) => (
				<button
					key={j.key}
					type="button"
					data-k={j.key}
					aria-label={t("sidebar.jumpTo", { label: j.label })}
					onClick={() => onJump(j)}
				>
					<s>{j.label}</s>
				</button>
			))}
		</span>
	);
}

/** 「每次新建线程」的定时：归成一行，写跑过几次，点开列各次。 */
function Stack({
	stack,
	name,
	childMap,
	now,
}: {
	stack: ScheduleStackGroup;
	name: string | undefined;
	childMap: SidebarGroups["children"];
	now: number;
}): ReactNode {
	const { t } = useTranslation();
	const open = useUi((s) => Boolean(s.expandedStacks[stack.scheduleId]));
	const unread = stack.threads.some((th) => th.unread);
	const newest = stack.threads[0];
	return (
		<div data-schedule-stack={stack.scheduleId}>
			<button
				type="button"
				className="ps-line"
				aria-expanded={open}
				onClick={() => uiStore.getState().toggleStack(stack.scheduleId)}
			>
				<span className="ps-pic">
					<span
						aria-hidden
						className="ps-tile"
						style={{ "--s": "40px" } as React.CSSProperties}
					>
						<Icon name="repeat" size={19} />
					</span>
					<Corner
						state={stackState(
							stack.threads.map((th) => ({
								state: rollupState(th, childMap),
							})),
						)}
					/>
				</span>
				<span className="ps-mid" data-new={unread ? "" : undefined}>
					<span className="ps-l1">
						<span className="ps-ti">{name || t("sidebar.scheduledRuns")}</span>
						{newest && (
							<span
								aria-hidden
								className="ps-time"
								data-time={formatRelative(activityOf(newest), now)}
							/>
						)}
					</span>
					<span className="ps-l2">
						<span className="ps-tx">
							{t("sidebar.ranTimes", { count: stack.threads.length })}
						</span>
						{unread && (
							<span
								role="img"
								aria-label={t("sidebar.unread")}
								className="ps-dot"
							/>
						)}
						<Icon
							name={open ? "chevronUp" : "chevronDown"}
							size={13}
							aria-hidden
							className="shrink-0 text-faint"
						/>
					</span>
				</span>
			</button>
			<Fold open={open}>
				{() => (
					<div className="ps-runs">
						{stack.threads.map((th) => (
							<ThreadRow
								key={th.id}
								thread={th}
								childMap={childMap.has(th.id) ? childMap : undefined}
								depth={PHONE_RUN_DEPTH}
								now={now}
							/>
						))}
						<Link
							to={`/automations?schedule=${stack.scheduleId}`}
							className="ps-all"
							onClick={closeOnCompact}
						>
							{t("sidebar.allRuns")}
							<Icon name="chevronRight" size={12} aria-hidden />
						</Link>
					</div>
				)}
			</Fold>
		</div>
	);
}
const PHONE_RUN_DEPTH = 3.5;

type JumpTo = (ids: readonly string[], block?: string) => void;

/** 空闲了，有提交还没推送。 */
const unpushed = (th: Thread) => workAlert(th.state, th) === "push";

/**
 * 侧栏开着时，已经露出来的行不收回、不换位置，开着的块也不自己合上：主人正在翻，手底下的行不能没了。下次打开时重排。
 */
function useSteady() {
	const shown = useSidebarShown();
	const kept = useRef({
		/** 露出来过的 */
		rows: new Set<string>(),
		/** 块里全部线程，按打开时的先后 */
		order: new Set<string>(),
		open: false,
		shown,
		/** 第几次打开 */
		visit: 0,
	});
	if (shown && !kept.current.shown)
		kept.current = {
			rows: new Set(),
			order: new Set(),
			open: false,
			shown,
			visit: kept.current.visit + 1,
		};
	kept.current.shown = shown;
	return { kept: kept.current, shown };
}

/** 一块：头上是图标、名字、几件事的数和展开的箭头，下面是线程。有协调者的，点名字进空间；没有的点名字也是展开、收起。 */
function Block({
	id,
	name,
	badge,
	space,
	dot,
	section,
	waiting,
	errors,
	stackNames,
	childMap,
	now,
	projectOf,
	onJump,
}: {
	id: string;
	name: string;
	badge: ReactNode;
	space?: Space;
	/** 协调聊天有没看的回复 */
	dot?: boolean;
	section: ThreadSection | undefined;
	waiting: { count: number; ids: readonly string[] };
	errors: readonly string[];
	stackNames: ReadonlyMap<string, string>;
	childMap: SidebarGroups["children"];
	now: number;
	projectOf?: (th: Thread) => Project | undefined;
	onJump: JumpTo;
}): ReactNode {
	const { t } = useTranslation();
	const openId = useMatch({ path: "/t/:id", end: false })?.params.id;
	const link = usePaneLink(space ? `/space/${space.id}` : "/");
	const set = useUi((s) => s.openBlocks[id]);
	const threads = section?.threads ?? [];
	const stacks = section?.stacks ?? [];
	const { kept, shown } = useSteady();
	// 「其余」点开只管这一次打开：下次回来先看在跑的
	const [moreAt, setMoreAt] = useState(-1);
	const more = moreAt === kept.visit;
	// 等你的和出错的已经列在最上面
	const listed = threads.filter(
		(th) => !needsYou(th.state) || kept.rows.has(th.id),
	);
	const byId = new Map(listed.map((th) => [th.id, th]));
	const own = [
		...[...kept.order].flatMap((key) => byId.get(key) ?? []),
		...listed.filter((th) => !kept.order.has(th.id)),
	];
	const first = own.filter(
		(th) =>
			kept.rows.has(th.id) ||
			// 「其余」已经点开：新开始跑的留在原处，不往上搬
			(!more && live(th, rollupState(th, childMap))) ||
			th.id === openId,
	);
	const rest = own.filter((th) => !first.includes(th));
	const held = rest.filter(unpushed);
	const later = [...held, ...rest.filter((th) => !held.includes(th))];
	const flat = first.length === 0 || later.length <= 1;
	const busyStacks = stacks.some((s) => s.threads.some((th) => live(th)));
	const open = set ?? (first.length > 0 || busyStacks || kept.open);
	if (shown && open) {
		kept.open = true;
		for (const th of own) kept.order.add(th.id);
		for (const th of flat ? own : first) kept.rows.add(th.id);
	}
	const some = own.length + stacks.length > 0;
	const running = own.filter((th) => th.state === "working");
	const unseen = own.filter((th) => th.unread && th.state === "idle");
	const jumps: Jump[] = [];
	const add = (
		key: Jump["key"],
		text: ParseKeys,
		n: number,
		ids: Jump["ids"],
	) => n > 0 && jumps.push({ key, label: t(text, { count: n }), ids });
	add("wait", "sidebar.n.wait", waiting.count, waiting.ids);
	add("err", "sidebar.n.err", errors.length, errors);
	add(
		"run",
		"sidebar.n.run",
		running.length,
		running.map((th) => th.id),
	);
	add(
		"new",
		"sidebar.n.new",
		unseen.length,
		unseen.map((th) => th.id),
	);
	// 开着时写在「其余 N 条」那行
	const away = open ? [] : own.filter(unpushed);
	add(
		"push",
		"sidebar.n.push",
		away.length,
		away.map((th) => th.id),
	);
	const toggle = () => uiStore.getState().setBlock(id, !open);
	const row = (th: Thread) => (
		<div key={th.id} className="ps-row" data-row={th.id}>
			<ThreadRow
				thread={th}
				childMap={childMap.has(th.id) ? childMap : undefined}
				now={now}
				project={projectOf?.(th)}
			/>
		</div>
	);
	const head = (
		<>
			<span className="ps-big">
				{badge}
				{dot && (
					<span
						role="img"
						aria-label={t("sidebar.unread")}
						className="ps-dot"
					/>
				)}
			</span>
			<b>
				<span>{name}</span>
				{space && <Icon name="chevronRight" size={14} aria-hidden />}
			</b>
		</>
	);
	return (
		<section
			className="ps-bl"
			data-block={id}
			{...(space ? { "data-space": space.id } : {})}
		>
			<header className="ps-hd">
				{space ? (
					<a
						href={link.anchor.href}
						aria-current={link.anchor["aria-current"]}
						onClick={link.anchor.onClick}
						className="ps-hm"
					>
						{head}
					</a>
				) : (
					<button
						type="button"
						className="ps-hm"
						aria-expanded={some ? open : undefined}
						onClick={some ? toggle : undefined}
					>
						{head}
					</button>
				)}
				<Jumps
					list={jumps}
					total={threads.length + stacks.length}
					onJump={({ key, ids }) => {
						// 没推送的平时收在「其余」里
						if (key === "push" && !flat) setMoreAt(kept.visit);
						onJump(ids, key === "wait" || key === "err" ? undefined : id);
					}}
				/>
				{some && (
					<button
						type="button"
						className="ps-ch"
						aria-expanded={open}
						aria-label={t("sidebar.spaceThreads", { name })}
						// 没有协调者的块整个头都能点，这个圆钮不再单占一个读屏停顿
						{...(space ? {} : { tabIndex: -1, "aria-hidden": true })}
						onClick={toggle}
					>
						<i>
							<Icon name="chevronDown" size={16} aria-hidden />
						</i>
					</button>
				)}
			</header>
			<Fold open={open && some}>
				{() => (
					<div className="ps-in">
						{stacks.map((s) => (
							<div key={s.scheduleId} className="ps-row">
								<Stack
									stack={s}
									name={stackNames.get(s.scheduleId)}
									childMap={childMap}
									now={now}
								/>
							</div>
						))}
						{first.map(row)}
						{flat ? (
							later.map(row)
						) : (
							<>
								{/* 换一次打开就换一个，不在滑进来时演收起 */}
								<Fold key={kept.visit} open={more}>
									{() => later.map(row)}
								</Fold>
								<Rest
									open={more}
									label={
										more
											? t("sidebar.showFewer")
											: t("sidebar.restCount", { count: later.length })
									}
									{...(held.length > 0 && !more
										? { push: t("sidebar.n.push", { count: held.length }) }
										: {})}
									minis={later.slice(0, 2).map((th) => {
										const { icon } = parseTitleCard(th.title);
										return (
											<ThreadPic
												key={th.id}
												thread={th}
												size={23}
												{...(icon ? { icon } : {})}
											/>
										);
									})}
									onToggle={() => setMoreAt(more ? -1 : kept.visit)}
								/>
							</>
						)}
					</div>
				)}
			</Fold>
		</section>
	);
}

function SpaceBlock(
	props: Omit<
		Parameters<typeof Block>[0],
		"id" | "name" | "badge" | "waiting" | "space"
	> & { space: Space },
): ReactNode {
	const { space } = props;
	const waiting = useSpaceWaiting(space.id);
	return (
		<Block
			{...props}
			id={`space:${space.id}`}
			name={space.name}
			badge={<ProjectBadge name={space.name} icon={space.icon} size={44} />}
			waiting={{
				count: waiting.count,
				ids: [
					...waiting.threads.map((th) => th.id),
					...waiting.questionIds.map((q) => `question:${q}`),
				],
			}}
		/>
	);
}

// ---------- 最下面一块 ----------

/** 平时收着的一组：点一行展开。 */
export function PhoneMore({
	icon,
	title,
	count,
	action,
	children,
	onOpenChange,
}: {
	icon: IconName;
	title: string;
	count?: number;
	action?: ReactNode;
	children: () => ReactNode;
	onOpenChange?: (open: boolean) => void;
}): ReactNode {
	const [open, setOpen] = useState(false);
	return (
		<div className="ps-more">
			<div className="ps-two">
				<button
					type="button"
					className="ps-simple"
					aria-expanded={open}
					onClick={() => {
						setOpen(!open);
						onOpenChange?.(!open);
					}}
				>
					{simpleRow(icon, title)}
					{count !== undefined && <em>{count}</em>}
					<Icon
						name={open ? "chevronUp" : "chevronDown"}
						size={14}
						aria-hidden
					/>
				</button>
				{action}
			</div>
			<Fold open={open}>{children}</Fold>
		</div>
	);
}

function Archived({ now }: { now: number }): ReactNode {
	const { t } = useTranslation();
	const [open, setOpen] = useState(false);
	const archived = useArchivedThreads(open);
	const threads = useIndex((s) => s.threads);
	// 列表取回之后又移出归档的（撤销、接着聊）不再列在这里
	const rows = archived.data?.threads.filter(
		(th) => (threads[th.id] ?? th).archivedAt,
	);
	return (
		<PhoneMore
			icon="archive"
			title={t("sidebar.archived")}
			onOpenChange={setOpen}
		>
			{() => (
				<>
					<PaneLoadError query={archived} />
					{rows?.map((th) => (
						<div key={th.id} className="ps-row">
							<ThreadRow thread={th} now={now} />
						</div>
					))}
					{rows?.length === 0 && (
						<div className="ps-none-line">
							<EmptyLine>{t("sidebar.empty")}</EmptyLine>
						</div>
					)}
				</>
			)}
		</PhoneMore>
	);
}

// ---------- 整个分区 ----------

/** 停在离滚动区顶部这么远的地方：上一块还露一点，知道自己在哪。 */
const LAND = 72;

/** 滚到这几条里最靠上的一条，几条一起亮一下。没列出来的（等你的超过 6 件）返回 false。 */
function reveal(
	box: HTMLElement,
	ids: readonly string[],
	flash: (els: readonly HTMLElement[]) => void,
): boolean {
	const els = ids.flatMap((id) => [
		...box.querySelectorAll<HTMLElement>(`[data-row="${CSS.escape(id)}"]`),
	]);
	const tops = els.map((el) => el.getBoundingClientRect().top);
	const at = tops.indexOf(Math.min(...tops));
	const first = els[at];
	if (!first) return false;
	// 底部内边距让出了底栏：滚到头时最后一条也在底栏上方
	box.scrollTo({
		top:
			box.scrollTop +
			(tops[at] as number) -
			box.getBoundingClientRect().top -
			LAND,
		behavior: motionAllowed() ? "smooth" : "instant",
	});
	flash(els);
	first.querySelector<HTMLElement>("a,button")?.focus({ preventScroll: true });
	return true;
}

function useJump(box: RefObject<HTMLDivElement | null>): JumpTo {
	const navigate = useNavigate();
	return useCallback(
		(ids, block) => {
			const wasOpen =
				!block ||
				box.current
					?.querySelector(`[data-block="${CSS.escape(block)}"] .ps-fold`)
					?.hasAttribute("data-open");
			if (block) uiStore.getState().setBlock(block, true);
			const flash = (els: readonly HTMLElement[]) => {
				for (const el of els) {
					el.dataset.flash = "";
					setTimeout(() => el.removeAttribute("data-flash"), 1400);
				}
			};
			// 收着的块等它展开完再量位置
			setTimeout(
				() => {
					if (box.current && reveal(box.current, ids, flash)) return;
					closeOnCompact();
					navigate("/inbox");
				},
				wasOpen || !motionAllowed() ? 20 : 300,
			);
		},
		[box, navigate],
	);
}

export const PhoneThreadsPane = memo(function PhoneThreadsPane({
	active = true,
}: {
	active?: boolean;
}): ReactNode {
	const threads = useActiveThreads(active, inThreadsPane);
	const now = useNow(active);
	return (
		<PaneLinks>
			<PhoneLook.Provider value={true}>
				<Blocks threads={threads} now={now} />
			</PhoneLook.Provider>
		</PaneLinks>
	);
});

const Blocks = memo(function Blocks({
	threads,
	now,
}: {
	threads: Record<string, Thread>;
	now: number;
}): ReactNode {
	const { t } = useTranslation();
	const box = useRef<HTMLDivElement>(null);
	const jump = useJump(box);
	const {
		projects,
		spacesQuery,
		spaces,
		groups,
		stackNames,
		projectsById,
		empty,
	} = useThreadGroups(threads, now);
	const failed = groups.needsYou.filter((th) => th.state === "error");
	const spaceIds = useMemo(() => new Set(spaces?.map((s) => s.id)), [spaces]);
	const home = (th: Thread) =>
		th.spaceId && spaceIds.has(th.spaceId)
			? `space:${th.spaceId}`
			: `project:${th.projectId ?? ""}`;
	const idsIn = (key: string, state: Thread["state"]) =>
		groups.needsYou
			.filter((th) => th.state === state && home(th) === key)
			.map((th) => th.id);
	const pinned = groups.pinned.filter((th) => !needsYou(th.state));
	const shared = {
		stackNames,
		childMap: groups.children,
		now,
		onJump: jump,
	};
	const row = (th: Thread, time?: string) => (
		<div key={th.id} className="ps-row" data-row={th.id}>
			<ThreadRow
				thread={th}
				childMap={groups.children.has(th.id) ? groups.children : undefined}
				now={now}
				{...(time ? { time } : {})}
			/>
		</div>
	);
	return (
		<div
			ref={box}
			data-testid="threads-scroll"
			data-ps-scroll=""
			className="ps-scroll"
		>
			<div className="ps-pane">
				<PhoneInbox now={now} />
				{failed.length > 0 && (
					<section className="ps-grp">
						<h3>{t("inbox.sections.stopped")}</h3>
						<div className="ps-bl">{failed.map((th) => row(th))}</div>
					</section>
				)}
				{empty && (spaces?.length ?? 0) === 0 && (
					<div className="ps-empty">
						<EmptyLine>{t("sidebar.noThreads")}</EmptyLine>
						<Link to="/" onClick={closeOnCompact}>
							{t("sidebar.newThread")}
						</Link>
					</div>
				)}
				<section className="ps-grp">
					<h3>
						{t("sidebar.spaces")}
						<button
							type="button"
							aria-label={t("space.new")}
							onClick={() => openShellDialog({ kind: "newSpace" })}
						>
							<Icon name="plus" size={17} aria-hidden />
						</button>
					</h3>
					<PaneLoadError query={spacesQuery} />
					{spaces?.map((s) => (
						<SpaceBlock
							key={s.id}
							{...shared}
							space={s}
							dot={Boolean(threads[s.threadId]?.unread)}
							section={groups.bySpace.get(s.id)}
							errors={idsIn(`space:${s.id}`, "error")}
							projectOf={(th) =>
								th.projectId && th.projectId !== s.projectId
									? projectsById.get(th.projectId)
									: undefined
							}
						/>
					))}
				</section>
				{pinned.length > 0 && (
					<section className="ps-grp">
						<h3>{t("sidebar.pinned")}</h3>
						<div className="ps-bl">{pinned.map((th) => row(th))}</div>
					</section>
				)}
				<PaneLoadError query={projects} />
				{groups.byProject.length > 0 && (
					<section className="ps-grp">
						<h3>{t("tabBar.projects")}</h3>
						{groups.byProject.map((g) => {
							const p = g.projectId ? projectsById.get(g.projectId) : undefined;
							const name = g.projectId
								? (p?.name ?? g.projectId)
								: t("sidebar.noProject");
							const id = `project:${g.projectId ?? ""}`;
							const wait = idsIn(id, "awaiting_input");
							return (
								<Block
									key={id}
									{...shared}
									id={id}
									name={name}
									badge={
										g.projectId ? (
											<ProjectBadge name={name} icon={p?.icon} size={44} />
										) : (
											<span aria-hidden className="ps-tile">
												<Icon name="folder" size={20} />
											</span>
										)
									}
									section={g}
									waiting={{ count: wait.length, ids: wait }}
									errors={idsIn(id, "error")}
								/>
							);
						})}
					</section>
				)}
				<section className="ps-bl ps-tail">
					{groups.inactive.length > 0 && (
						<PhoneMore
							icon="hourglass"
							title={t("sidebar.inactive")}
							count={groups.inactive.length}
							action={
								<button
									type="button"
									className="ps-txt"
									onClick={() =>
										void archiveThreads(
											t,
											groups.inactive.map((th) => th.id),
										)
									}
								>
									{t("sidebar.archiveAll")}
								</button>
							}
						>
							{() => groups.inactive.map((th) => row(th))}
						</PhoneMore>
					)}
					{groups.snoozed.length > 0 && (
						<PhoneMore
							icon="bell"
							title={t("sidebar.snoozed")}
							count={groups.snoozed.length}
						>
							{() =>
								groups.snoozed.map((th) =>
									row(th, formatRelative(th.snoozedUntil ?? now, now)),
								)
							}
						</PhoneMore>
					)}
					<Archived now={now} />
				</section>
			</div>
		</div>
	);
});
