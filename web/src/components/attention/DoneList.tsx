/**
 * 收件箱「做完了」：按谁派的分成几块，块头是那个 Space 或 Bot 自己的头像；一条一行看结论，点开就地看全文、回一句，看完收起。
 */
import {
	type CSSProperties,
	type ReactNode,
	useEffect,
	useLayoutEffect,
	useRef,
	useState,
} from "react";
import { useTranslation } from "react-i18next";
import { Link, useNavigate } from "react-router";
import type { Project, Thread } from "../../api/client";
import { useSpaces } from "../../api/space-queries";
import type { ThreadResult } from "../../api/thread-result-queries";
import { botPath, PRIMARY_BOT_ID, workThreadPath } from "../../lib/bots";
import { useContextTarget } from "../../lib/context-menu/registry";
import {
	briefDone,
	DONE_LONG,
	type DoneFrom,
	doneDay,
	doneFrom,
	groupDone,
	leftOpen,
	pullFailing,
} from "../../lib/done-work";
import {
	formatClock,
	formatRelative,
	formatShortDateTime,
} from "../../lib/format";
import { activityOf, type InboxItem } from "../../lib/inbox";
import { parseTitleCard } from "../../lib/title";
import { patchThread } from "../../state/actions";
import { showToast } from "../../state/toasts";
import { useBotName } from "../assistant/bot-name";
import { prIcon, prStatusText } from "../github/PrChip";
import { ThreadFace, useThreadFace } from "../rail/thread-face";
import { threadRowGroups } from "../thread/thread-row-menu";
import { Badge, ProjectBadge } from "../ui/data";
import { AssistantAvatar } from "../ui/IdentityAvatar";
import { Icon } from "../ui/icons";
import { describeError } from "../ui/primitives";
import { UserAvatar } from "../ui/UserAvatar";
import { DoneBody, filesText, Lines } from "./DoneBody";
import "./done.css";

export type DoneItem = InboxItem & { leaving?: boolean };
type Motion = { className: string; style?: CSSProperties };

/** 圆角裁切用 clip 而不是 hidden：点开的那条行头要能贴住页面顶边（负的 top 抵掉 `PAGE_PAD` 的上边距，多 1 像素盖住小数位的缝）。 */
export const DONE_PANEL =
	"m-0 flex list-none flex-col divide-y divide-border overflow-clip rounded-lg border border-border bg-panel p-0";

const QUIET =
	"tap shrink-0 rounded-md px-2 font-medium text-faint text-xs transition-colors duration-150 min-h-8 pointer-coarse:min-h-11 hover:bg-hover hover:text-fg";

/** 标完（或没标上）才算完，按钮据此保持按下的样子。 */
export type MarkSeen = (threads: readonly Thread[]) => Promise<void>;

/** 看完：标为已读并能放回去。一次几条时有几条没标上就说原因，已经标上的照样能放回。 */
export function useMarkSeen(): MarkSeen {
	const { t } = useTranslation();
	return async (threads) => {
		const done = await Promise.allSettled(
			threads.map((x) => patchThread(x.id, { unread: false })),
		);
		const ids = threads
			.filter((_, i) => done[i]?.status === "fulfilled")
			.map((x) => x.id);
		const failed = done.find((r) => r.status === "rejected");
		if (failed)
			showToast({ text: describeError(failed.reason, t), tone: "err" });
		if (ids.length === 0) return;
		showToast({
			id: "inbox-seen",
			text: t("inbox.done.seenMany", { count: ids.length }),
			action: {
				label: t("inbox.done.putBack"),
				run: () => {
					for (const id of ids)
						patchThread(id, { unread: true }).catch((e: unknown) =>
							showToast({ text: describeError(e, t), tone: "err" }),
						);
				},
			},
		});
	};
}

/** 块头：谁派的，用各自的头像。 */
function FromHead({ from }: { from: DoneFrom }): ReactNode {
	const { t } = useTranslation();
	const spaces = useSpaces().data?.spaces;
	const bot = from.kind === "bot" ? from.id : null;
	const botName = useBotName(bot ?? PRIMARY_BOT_ID, bot !== null);
	if (from.kind === "own")
		return (
			<span className="flex min-w-0 items-center gap-2.5 font-semibold text-fg text-sm">
				<UserAvatar size={24} />
				<span className="min-w-0 truncate">{t("inbox.done.own")}</span>
			</span>
		);
	const space =
		from.kind === "space" ? spaces?.find((s) => s.id === from.id) : undefined;
	const name = bot ? botName : (space?.name ?? "Space");
	return (
		<Link
			to={bot ? botPath(bot) : `/space/${from.id}`}
			className="tap flex min-w-0 items-center gap-2.5 font-semibold text-fg text-sm hover:underline"
		>
			{bot ? (
				<AssistantAvatar botId={bot} size={24} shape="circle" />
			) : (
				<ProjectBadge name={name} icon={space?.icon} size={24} />
			)}
			<span className="min-w-0 truncate">{name}</span>
		</Link>
	);
}

/** 「看完了」：一圈细边的小圆钮，按下填实，到这一行收起为止。 */
function SeenKey({
	small = false,
	sealed,
	onPress,
}: {
	small?: boolean;
	/** 已经按下或正在收起 */
	sealed: boolean;
	onPress: () => void;
}): ReactNode {
	const { t } = useTranslation();
	return (
		<button
			type="button"
			data-done-check=""
			aria-label={t("inbox.done.seen")}
			title={t("inbox.done.seen")}
			onClick={onPress}
			className={`group/seen relative z-10 grid shrink-0 place-items-center self-center rounded-full outline-none pointer-coarse:h-11 pointer-coarse:w-11 ${small ? "h-8 w-9" : "h-9 w-9"}`}
		>
			<span
				className={`grid place-items-center rounded-full border transition-[background-color,border-color,color,scale] duration-150 group-focus-visible/seen:outline-2 group-focus-visible/seen:outline-[var(--ring)] group-focus-visible/seen:outline-offset-2 group-active/seen:scale-90 ${small ? "h-[22px] w-[22px]" : "h-7 w-7"} ${
					sealed
						? "done-seal border-ok bg-ok text-raised"
						: "border-fg/20 bg-panel text-muted group-hover/seen:border-ok group-hover/seen:bg-ok/12 group-hover/seen:text-ok group-active/seen:border-ok group-active/seen:bg-ok group-active/seen:text-raised"
				}`}
			>
				<Icon name="check" size={small ? 11 : 14} weight="bold" aria-hidden />
			</span>
		</button>
	);
}

/** 按谁派的分块列出；只有自己开的那几件时不写块头。 */
export function DoneGroups({
	items,
	row,
	onSeen,
	open,
	now,
}: {
	items: readonly DoneItem[];
	row: (item: DoneItem, brief: boolean, when?: string) => ReactNode;
	onSeen: MarkSeen;
	open: string | null;
	now: number;
}): ReactNode {
	const { t, i18n } = useTranslation();
	const groups = groupDone(items);
	return (
		<div className="flex flex-col gap-4">
			{groups.map((g) => {
				const here = g.items.filter((i) => !i.leaving);
				const brief = briefDone(g.items);
				const long = here.length > DONE_LONG;
				const full = g.items.filter((i) => !brief.has(i.thread.id));
				const rest = g.items.filter((i) => brief.has(i.thread.id));
				const days = long
					? DAYS.map((day) => ({
							day,
							items: rest.filter(
								(i) => doneDay(activityOf(i.thread), now) === day,
							),
						})).filter((d) => d.items.length > 0)
					: [];
				const head = groups.length > 1 || g.from.kind !== "own";
				const all = (threads: readonly DoneItem[], label: string) => {
					const live = threads.filter((i) => !i.leaving).map((i) => i.thread);
					return (
						live.length > 1 && (
							<button
								type="button"
								data-done-all={label}
								className={QUIET}
								onClick={() => void onSeen(live)}
							>
								{t("inbox.done.groupAll")}
							</button>
						)
					);
				};
				return (
					<div key={g.key} data-done-group={g.key} className={DONE_PANEL}>
						{head && (
							<div
								className={`flex min-h-11 items-center gap-2 py-1 pr-2 pl-3.5 ${
									// 往下翻时块头贴顶，知道在看谁的；里面点开了一条时让给那条的行头
									here.some((i) => i.thread.id === open)
										? ""
										: "sticky -top-[calc(var(--spacing)*4+1px)] z-20 bg-panel sm:-top-[calc(var(--spacing)*6+1px)]"
								}`}
							>
								<FromHead from={g.from} />
								<span className="mr-auto shrink-0 font-medium text-faint text-xs tabular-nums">
									{here.length}
								</span>
								{all(g.items, "group")}
							</div>
						)}
						<ul className="m-0 flex list-none flex-col divide-y divide-border p-0">
							{full.map((i) => row(i, false))}
							{!long && rest.map((i) => row(i, true))}
							{days.flatMap((d) => [
								<li
									key={d.day}
									data-done-day={d.day}
									className="flex min-h-9 items-center gap-2 bg-inset/60 pr-2 pl-3.5 font-medium text-muted text-xs"
								>
									{t(`inbox.done.days.${d.day}`)}
									<span className="mr-auto text-faint tabular-nums">
										{d.items.filter((i) => !i.leaving).length}
									</span>
									{all(d.items, d.day)}
								</li>,
								// 天已经写在上面了，行里写钟点；「几小时前」会和日历上的哪天对不上
								...d.items.map((i) => {
									const at = activityOf(i.thread);
									return row(
										i,
										true,
										d.day === "earlier"
											? formatShortDateTime(at)
											: formatClock(at, i18n.language),
									);
								}),
							])}
						</ul>
					</div>
				);
			})}
		</div>
	);
}

const DAYS = ["today", "yesterday", "earlier"] as const;

/** 结论和「谁做的、改了多少」；刚从一行变成完整时长出来，别的时候直接在。 */
function Grow({
	grow,
	children,
}: {
	grow: boolean;
	children: ReactNode;
}): ReactNode {
	return (
		<div className={grow ? "done-grow" : undefined}>
			<div>{children}</div>
		</div>
	);
}

export function DoneRow({
	item,
	brief,
	when,
	motion,
	result,
	preview,
	project,
	showFrom,
	now,
	open,
	onOpen,
	onSeen,
	onArchive,
}: {
	item: DoneItem;
	/** 缩成一行 */
	brief: boolean;
	/** 代替「几分钟前」的时间 */
	when?: string | undefined;
	motion: Motion;
	result: ThreadResult | undefined;
	/** 没有记录时用完成通知的正文 */
	preview: string | undefined;
	/** 行里要写的项目；块里都是同一个项目时不写 */
	project: Project | undefined;
	/** 按项目分组时在行里写谁派的 */
	showFrom: boolean;
	now: number;
	open: boolean;
	onOpen: (open: boolean) => void;
	onSeen: MarkSeen;
	onArchive: (thread: Thread) => void;
}): ReactNode {
	const { t } = useTranslation();
	const navigate = useNavigate();
	const { thread } = item;
	const face = useThreadFace(thread);
	const li = useRef<HTMLLIElement>(null);
	const on = open && !item.leaving;
	const small = brief && !on;
	// 上一次画的时候是一行，这次要长成三行
	const wasSmall = useRef(small);
	const grow = wasSmall.current && !small && !on;
	useEffect(() => {
		// 长完之前重画不能断掉动画
		const timer = setTimeout(
			() => {
				wasSmall.current = small;
			},
			small ? 0 : 400,
		);
		return () => clearTimeout(timer);
	}, [small]);
	const [pressed, setPressed] = useState(false);
	const press = () => {
		setPressed(true);
		void onSeen([thread]).finally(() => setPressed(false));
	};
	const ctxRef = useContextTarget<HTMLDivElement>({
		items: () =>
			threadRowGroups(thread, { to: workThreadPath(thread), navigate, t }),
	});
	const title = parseTitleCard(thread.title).text || t("thread.untitled");
	const say = result?.excerpt || preview;
	const changes = result?.changes;
	const unresolved = leftOpen(thread);
	const pull = thread.pulls?.[0];
	// 点开前这一行在屏幕上的高度；点开后按它对齐，别的那条同时收起也不挪动
	const clickedAt = useRef<number | null>(null);
	const toggle = () => {
		clickedAt.current = on
			? null
			: (li.current?.getBoundingClientRect().top ?? null);
		onOpen(!on);
	};
	// 收起、看完、换一条点开，都回到点开前的滚动位置。放在清理里：先于新点开那条的对齐
	useLayoutEffect(() => {
		const row = li.current;
		const pane = row?.closest<HTMLElement>("[data-inbox-scroll]");
		if (!on || !row || !pane) return;
		if (clickedAt.current !== null)
			pane.scrollTop += row.getBoundingClientRect().top - clickedAt.current;
		const before = pane.scrollTop;
		return () => {
			pane.scrollTop = before;
		};
	}, [on]);
	const time = (
		<time className="shrink-0 text-2xs text-faint tabular-nums">
			{when ?? formatRelative(result?.finishedAt ?? activityOf(thread), now)}
		</time>
	);
	const titleClass =
		"text-left text-fg text-sm leading-5 outline-none after:absolute after:inset-0 focus-visible:after:outline-2 focus-visible:after:outline-[var(--ring)] focus-visible:after:-outline-offset-2";
	return (
		<li
			ref={li}
			data-done-row={thread.id}
			data-brief={small || undefined}
			data-open={on || undefined}
			className={motion.className}
			style={motion.style}
			inert={item.leaving}
			aria-hidden={item.leaving}
		>
			<div
				className={`transition-colors duration-150 ${on ? "bg-raised" : ""}`}
			>
				<div
					ref={ctxRef}
					data-ctx-touch=""
					data-inbox-row={thread.id}
					data-inbox-state="ready"
					className={`relative flex pr-2 pl-3.5 transition-colors duration-150 ${small ? "min-h-9 items-center gap-3 pointer-coarse:min-h-11" : "items-start gap-3 pt-3"} ${on ? "done-stick sticky -top-[calc(var(--spacing)*4+1px)] z-20 bg-raised pb-1 sm:-top-[calc(var(--spacing)*6+1px)]" : `hover:bg-hover active:bg-active/70 ${small ? "" : "pb-3"}`}`}
				>
					<span
						className={`grid w-[34px] shrink-0 place-items-center ${small ? "" : "mt-0.5"}`}
					>
						<ThreadFace thread={thread} size={small ? 22 : 34} />
					</span>
					{small ? (
						<>
							<span className="flex min-w-0 flex-1 items-baseline gap-2.5">
								<button
									type="button"
									aria-expanded={false}
									onClick={toggle}
									className={`min-w-0 truncate font-medium sm:max-w-[60%] sm:shrink-0 ${titleClass}`}
								>
									{title}
								</button>
								{/* 宽屏一行里还放得下结论的开头 */}
								<span className="hidden min-w-0 flex-1 truncate text-faint text-xs sm:block">
									{say}
								</span>
							</span>
							{time}
						</>
					) : (
						<div className="min-w-0 flex-1">
							<div className="flex items-baseline gap-3">
								<button
									type="button"
									aria-expanded={on}
									onClick={toggle}
									className={`min-w-0 flex-1 font-semibold ${titleClass} ${on ? "" : "truncate"}`}
								>
									{title}
								</button>
								{time}
							</div>
							<Grow grow={grow}>
								{!on && say && (
									<p
										data-inbox-preview=""
										className="m-0 mt-0.5 line-clamp-2 break-words text-muted text-sm leading-[1.45]"
									>
										{say}
									</p>
								)}
								<div
									className={`flex min-w-0 flex-wrap items-center gap-x-2.5 gap-y-1 text-faint text-xs ${on ? "mt-0.5" : "mt-1.5"}`}
								>
									<span className="max-w-full truncate font-medium text-muted">
										{face.name}
									</span>
									{showFrom ? (
										<RowFrom thread={thread} />
									) : (
										project && (
											<span className="inline-flex min-w-0 items-center gap-1.5">
												<ProjectBadge
													name={project.name}
													icon={project.icon}
													size={14}
												/>
												<span className="min-w-0 truncate">{project.name}</span>
											</span>
										)
									)}
									{/* 点开后这几样在下面各有一块，行头不再写 */}
									{!on && changes && changes.files > 0 && (
										<span
											data-done-changes=""
											className="inline-flex shrink-0 items-center gap-1.5 tabular-nums"
										>
											{filesText(changes, t)}
											<Lines add={changes.additions} del={changes.deletions} />
										</span>
									)}
									{!on && pull && (
										<span
											title={prStatusText(pull, t)}
											className="inline-flex shrink-0 items-center gap-1 tabular-nums"
										>
											<Icon
												name={prIcon(pull)}
												size={12}
												aria-label={prStatusText(pull, t)}
												className={
													pull.state === "merged"
														? "text-accent-ink"
														: pull.state === "open"
															? "text-ok"
															: ""
												}
											/>
											#{pull.number}
										</span>
									)}
									{!on && unresolved > 0 && (
										<Badge tone="warn">
											{t("inbox.done.open", { count: unresolved })}
										</Badge>
									)}
									{!on && pullFailing(thread) && (
										<Badge tone="err">{t("inbox.done.checksFailed")}</Badge>
									)}
									{result?.outcome === "stopped" && (
										<Badge>{t("inbox.done.stopped")}</Badge>
									)}
								</div>
							</Grow>
						</div>
					)}
					{/* 点开后底下有「看完了」，这里换成收起 */}
					{on ? (
						<span
							aria-hidden
							className="grid h-9 w-9 shrink-0 place-items-center text-faint pointer-coarse:w-11"
						>
							<Icon name="chevronUp" size={14} />
						</span>
					) : (
						<SeenKey
							small={small}
							sealed={pressed || item.leaving === true}
							onPress={press}
						/>
					)}
				</div>
				{on && (
					<div className="px-3.5 pt-3 pb-3.5 sm:pr-4 sm:pl-[60px]">
						<DoneBody
							thread={thread}
							onSeen={press}
							onArchive={() => onArchive(thread)}
							onReplied={() =>
								showToast({
									text: t("inbox.done.replied", { name: face.name }),
								})
							}
						/>
					</div>
				)}
			</div>
		</li>
	);
}

/** 按项目分组时行里的来处：派它的 Space 或 Bot，头像加名字。 */
function RowFrom({ thread }: { thread: Thread }): ReactNode {
	const from = doneFrom(thread);
	const spaces = useSpaces().data?.spaces;
	const bot = from.kind === "bot" ? from.id : null;
	const botName = useBotName(bot ?? PRIMARY_BOT_ID, bot !== null);
	if (from.kind === "own") return null;
	const space =
		from.kind === "space" ? spaces?.find((s) => s.id === from.id) : undefined;
	const name = bot ? botName : (space?.name ?? "Space");
	return (
		<span className="inline-flex min-w-0 items-center gap-1.5">
			{bot ? (
				<AssistantAvatar botId={bot} size={14} shape="circle" />
			) : (
				<ProjectBadge name={name} icon={space?.icon} size={14} />
			)}
			<span className="min-w-0 truncate">{name}</span>
		</span>
	);
}
