/**
 * 收件箱「做完了」：按谁派的分成几块，块头是那个 Space 或 Bot 自己的头像；一条一行看结论，点开就地看全文、回一句，看完收起。
 */
import {
	type CSSProperties,
	type ReactNode,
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
	DONE_ALL,
	DONE_PEEK,
	type DoneFrom,
	doneFrom,
	groupDone,
	leftOpen,
	peekDone,
	pullFailing,
} from "../../lib/done-work";
import { formatRelative } from "../../lib/format";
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
import { DoneBody, Lines } from "./DoneBody";
import "./done.css";

export type DoneItem = InboxItem & { leaving?: boolean };
type Motion = { className: string; style?: CSSProperties };

/** 圆角裁切用 clip 而不是 hidden：点开的那条行头要能贴住页面顶边（负的 top 抵掉 `PAGE_PAD` 的上边距，多 1 像素盖住小数位的缝）。 */
export const DONE_PANEL =
	"m-0 flex list-none flex-col divide-y divide-border overflow-clip rounded-lg border border-border bg-panel p-0";

const QUIET =
	"tap shrink-0 rounded-md px-2 font-medium text-faint text-xs transition-colors duration-150 min-h-8 pointer-coarse:min-h-11 hover:bg-hover hover:text-fg";

/** 看完：标为已读并能放回去。一次几条时有几条没标上就说原因，已经标上的照样能放回。 */
export function useMarkSeen(): (threads: readonly Thread[]) => void {
	const { t } = useTranslation();
	return (threads) =>
		void (async () => {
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
		})();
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

/** 按谁派的分块列出；只有自己开的那几件时不写块头。 */
export function DoneGroups({
	items,
	row,
	onSeen,
	open,
}: {
	items: readonly DoneItem[];
	row: (item: DoneItem) => ReactNode;
	onSeen: (threads: readonly Thread[]) => void;
	open: string | null;
}): ReactNode {
	const { t } = useTranslation();
	// 点开过「还有 N 件」的几块
	const [full, setFull] = useState<ReadonlySet<string>>(new Set());
	const groups = groupDone(items);
	const few = items.length <= DONE_ALL;
	return (
		<div className="flex flex-col gap-4">
			{groups.map((g) => {
				const here = g.items.filter((i) => !i.leaving);
				// 只多一件时直接列出来
				const all = few || full.has(g.key) || here.length <= DONE_PEEK + 1;
				const shown = all ? g.items : peekDone(g.items, open);
				const rest = g.items.length - shown.length;
				const head = groups.length > 1 || g.from.kind !== "own";
				return (
					<div key={g.key} data-done-group={g.key} className={DONE_PANEL}>
						{head && (
							<div className="flex min-h-11 items-center gap-2 py-1 pr-2 pl-3.5">
								<FromHead from={g.from} />
								<span className="mr-auto shrink-0 font-medium text-faint text-xs tabular-nums">
									{here.length}
								</span>
								{here.length > 1 && (
									<button
										type="button"
										data-done-all=""
										className={QUIET}
										onClick={() => onSeen(here.map((i) => i.thread))}
									>
										{t("inbox.done.groupAll")}
									</button>
								)}
							</div>
						)}
						<ul className="m-0 flex list-none flex-col divide-y divide-border p-0">
							{shown.map(row)}
						</ul>
						{rest > 0 && (
							<button
								type="button"
								data-done-more=""
								onClick={() => setFull((s) => new Set(s).add(g.key))}
								className="focus-inset flex min-h-10 items-center justify-center gap-1.5 font-medium text-muted text-xs transition-colors duration-150 pointer-coarse:min-h-11 hover:bg-hover hover:text-fg"
							>
								{t("inbox.done.more", { count: rest })}
								<Icon name="chevronDown" size={12} aria-hidden />
							</button>
						)}
					</div>
				);
			})}
		</div>
	);
}

export function DoneRow({
	item,
	motion,
	result,
	preview,
	project,
	showFrom,
	now,
	open,
	onOpen,
	onSeen,
}: {
	item: DoneItem;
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
	onSeen: (threads: readonly Thread[]) => void;
}): ReactNode {
	const { t } = useTranslation();
	const navigate = useNavigate();
	const { thread } = item;
	const face = useThreadFace(thread);
	const li = useRef<HTMLLIElement>(null);
	const on = open && !item.leaving;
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

	return (
		<li
			ref={li}
			data-done-row={thread.id}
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
					className={`relative flex items-start gap-3 py-3 pr-2 pl-3.5 transition-colors duration-150 ${on ? "done-stick sticky -top-[17px] z-20 bg-raised sm:-top-[25px]" : "hover:bg-hover active:bg-active/70"}`}
				>
					<span className="mt-0.5 shrink-0">
						<ThreadFace thread={thread} size={34} />
					</span>
					<div className="min-w-0 flex-1">
						<div className="flex items-baseline gap-3">
							<button
								type="button"
								aria-expanded={on}
								onClick={toggle}
								className={`min-w-0 flex-1 text-left font-semibold text-fg text-sm leading-5 outline-none after:absolute after:inset-0 focus-visible:after:outline-2 focus-visible:after:outline-[var(--ring)] focus-visible:after:-outline-offset-2 ${on ? "" : "truncate"}`}
							>
								{title}
							</button>
							<time className="shrink-0 text-2xs text-faint tabular-nums">
								{formatRelative(result?.finishedAt ?? activityOf(thread), now)}
							</time>
						</div>
						{!on && say && (
							<p
								data-inbox-preview=""
								className="m-0 mt-0.5 line-clamp-2 break-words text-muted text-sm leading-[1.45]"
							>
								{say}
							</p>
						)}
						<div className="mt-1.5 flex min-w-0 flex-wrap items-center gap-x-2.5 gap-y-1 text-faint text-xs">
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
							{changes && changes.files > 0 && (
								<span
									data-done-changes=""
									className="inline-flex shrink-0 items-center gap-1.5 tabular-nums"
								>
									{t(
										changes.atLeast
											? "inbox.done.filesAtLeast"
											: "inbox.done.files",
										{ count: changes.files },
									)}
									<Lines add={changes.additions} del={changes.deletions} />
								</span>
							)}
							{pull && !on && (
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
							{unresolved > 0 && !on && (
								<Badge tone="warn">
									{t("inbox.done.open", { count: unresolved })}
								</Badge>
							)}
							{pullFailing(thread) && !on && (
								<Badge tone="err">{t("inbox.done.checksFailed")}</Badge>
							)}
							{result?.outcome === "stopped" && (
								<Badge>{t("inbox.done.stopped")}</Badge>
							)}
						</div>
					</div>
					{/* 点开后底下有「看完了」，这里换成收起 */}
					{on ? (
						<span
							aria-hidden
							className="grid h-9 w-9 shrink-0 place-items-center text-faint"
						>
							<Icon name="chevronUp" size={14} />
						</span>
					) : (
						<button
							type="button"
							aria-label={t("inbox.done.seen")}
							title={t("inbox.done.seen")}
							onClick={() => onSeen([thread])}
							className="relative z-10 grid h-9 w-9 shrink-0 place-items-center self-center rounded-md text-faint transition-[background-color,color,scale] duration-150 pointer-coarse:h-11 pointer-coarse:w-11 hover:bg-active hover:text-fg active:scale-90"
						>
							<Icon name="check" size={16} aria-hidden />
						</button>
					)}
				</div>
				{on && (
					<div className="px-3.5 pb-3.5 sm:pr-4 sm:pl-[60px]">
						<DoneBody
							thread={thread}
							onSeen={() => onSeen([thread])}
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
