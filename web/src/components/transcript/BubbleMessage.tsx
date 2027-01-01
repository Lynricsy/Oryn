/**
 * 主线的消息气泡（`bubble-rows.ts` 的行）：Bot 文字气泡与单媒体消息、卡片消息、时间分隔、出错行与「正在输入」。
 * 气泡流里不放头像；悬停一条 Bot 消息显出时刻与「⋯」菜单（触屏长按出同样的菜单）。
 */

import { useQueries } from "@tanstack/react-query";
import type { TFunction } from "i18next";
import type { ReactNode } from "react";
import { useTranslation } from "react-i18next";
import { type NavigateFunction, useNavigate } from "react-router";
import { useShallow } from "zustand/react/shallow";
import { scheduleQuery } from "../../api/schedule-queries";
import { createAssistantConversation } from "../../api/space-queries";
import { dayStart } from "../../lib/attention";
import { PRIMARY_BOT_ID, threadBotId } from "../../lib/bots";
import { useContextTarget } from "../../lib/context-menu/registry";
import { copyWithToast } from "../../lib/context-menu/selection-groups";
import {
	formatClock,
	formatDateTime,
	formatShortDateTime,
} from "../../lib/format";
import { normalizeQuote } from "../../lib/quote";
import { parseTitleCard } from "../../lib/title";
import { patchComposerDraft } from "../../state/composer-drafts";
import { useIndex } from "../../state/stores";
import { showToast } from "../../state/toasts";
import { SiteMark } from "../../tool-render/parts";
import { crumbsOf, hostOf } from "../../tool-render/util";
import { dayLabel } from "../assistant/timeline";
import { Badge } from "../ui/data";
import { Icon, type IconName } from "../ui/icons";
import { describeError, Menu, type MenuItem } from "../ui/primitives";
import type { BubbleCard, BubbleFailed, BubbleSay } from "./bubble-rows";
import { useTranscriptContext } from "./context";
import { AssistantText, ToolCard, TypingDots } from "./MessageView";
import type { SayMeta } from "./mainline";
import { messagePanel } from "./message-panel";
import { MD_SIZE } from "./NoticeLine";
import { revealInProcess } from "./process-view";

/** 「⋯」按钮：悬停 / 聚焦时显现；触屏不画（长按出菜单）。 */
const MENU_TRIGGER =
	"inline-grid h-6 w-6 place-items-center rounded-md text-ghost opacity-0 transition-opacity duration-150 hover:bg-hover hover:text-fg group-focus-within/msg:opacity-100 group-hover/msg:opacity-100 pointer-coarse:hidden";

/** Bot 消息的菜单项（行内「⋯」与右键 / 长按共用）。 */
function useBubbleMenu(row: BubbleSay): MenuItem[] {
	const { t } = useTranslation();
	const navigate = useNavigate();
	const ctx = useTranscriptContext();
	const botId = useIndex((s) => {
		const th = s.threads[ctx.threadId];
		return th ? threadBotId(th) : PRIMARY_BOT_ID;
	});
	const items: MenuItem[] = [
		{
			key: "copy",
			icon: "copy",
			label: t("common.copy"),
			onSelect: () => void copyWithToast(row.text),
		},
	];
	if (!ctx.readOnly)
		items.push(
			{
				key: "quote",
				icon: "quote",
				label: t("contextMenu.quoteMessage"),
				onSelect: () =>
					patchComposerDraft(ctx.threadId, {
						quote: { text: normalizeQuote(row.text) },
					}),
			},
			{
				key: "continue",
				icon: "chats",
				label: t("mainline.continue"),
				// 在主线所属的 Bot 下新建助手对话，把这条消息作为引用带进它的输入区，再跳过去
				onSelect: () =>
					void createAssistantConversation({ botId }).then(
						(th) => {
							patchComposerDraft(th.id, { quote: { text: row.text } });
							navigate(`/assistant/${th.id}`);
						},
						(e: unknown) =>
							showToast({ text: describeError(e, t), tone: "err" }),
					),
			},
			{
				key: "process",
				icon: "list",
				label: t("mainline.process.open"),
				onSelect: () =>
					void revealInProcess(ctx.threadId, {
						entryId: row.entryId ?? "",
						seq: row.seq,
					}),
			},
		);
	// 依据只带 id：线程取索引里的标题，定时取它的名字（只查这条消息引用到的定时）
	const basis = row.say?.basis ?? NO_BASIS;
	const threadTitles = useIndex(
		useShallow((s) =>
			basis.map((b) =>
				b.kind === "thread" ? s.threads[b.ref]?.title : undefined,
			),
		),
	);
	const scheduleIds = basis.flatMap((b) =>
		b.kind === "schedule" ? [b.ref] : [],
	);
	const scheduleResults = useQueries({
		queries: scheduleIds.map((id) => ({ ...scheduleQuery(id), retry: false })),
	});
	const scheduleNames = new Map(
		scheduleIds.map((id, i) => [id, scheduleResults[i]?.data?.name]),
	);
	const labels = basis.map((b, i) => {
		if (b.kind === "thread") {
			const title = threadTitles[i];
			return title ? parseTitleCard(title).text : b.ref;
		}
		if (b.kind === "schedule")
			return scheduleNames.get(b.ref) || t("mainline.live.unnamed");
		if (b.kind === "item") return `#${b.ref}`;
		if (b.kind === "url") return b.title || hostOf(b.ref) || b.ref;
		return b.ref;
	});
	const note = sourceNote(row.say, t);
	const source = sourceItems(row.say, labels, t, navigate);
	if (note || source.length > 0)
		items.push({
			key: "source",
			icon: "info",
			label: t("mainline.say.menu"),
			note: note ?? undefined,
			hint: (
				<SiteStack
					urls={basis.flatMap((b) => (b.kind === "url" ? [b.ref] : []))}
				/>
			),
			children: source,
		});
	if (row.at !== undefined)
		items.push({
			key: "time",
			icon: "clock",
			label: formatDateTime(row.at),
			disabled: true,
		});
	return items;
}

const NO_BASIS: SayMeta["basis"] = [];

/** 「消息来源」行尾：前三个不同站点的图标叠在一起，后面是网页来源数；没有网页来源时什么都不画。 */
function SiteStack({ urls }: { urls: readonly string[] }): ReactNode {
	if (urls.length === 0) return null;
	const sites = new Map<string, string>();
	for (const url of urls) {
		const host = hostOf(url);
		if (!sites.has(host)) sites.set(host, url);
	}
	return (
		<span className="flex items-center gap-1.5 tabular-nums">
			<span className="src-site src-stack" aria-hidden="true">
				{[...sites].slice(0, 3).map(([host, url]) => (
					<SiteMark key={host} url={url} label={host} />
				))}
			</span>
			{urls.length}
		</span>
	);
}

/** 一条网页来源：站点图标，标题（至多两行），域名；没有标题的旧消息以域名为题、路径作副行。 */
function SourceRow({ url, title }: { url: string; title?: string }): ReactNode {
	const host = hostOf(url) || url;
	const sub = title ? host : crumbsOf(url);
	return (
		<span className="flex min-w-0 flex-1 items-center gap-2.5 py-0.5">
			<span className="src-site src-tile">
				<SiteMark url={url} label={host} />
			</span>
			<span className="flex min-w-0 flex-1 flex-col gap-0.5">
				<span className="line-clamp-2 font-medium text-fg text-sm leading-snug [overflow-wrap:anywhere]">
					{title || host}
				</span>
				{sub && (
					<span className="truncate text-muted text-xs leading-tight">
						{sub}
					</span>
				)}
			</span>
			<Icon
				name="arrowUpRight"
				size={13}
				aria-hidden
				className="shrink-0 text-ghost"
			/>
		</span>
	);
}

/** 依据的图标：线程、事项、定时各一种，认不出的不带图标。 */
const BASIS_ICON: Partial<Record<string, IconName>> = {
	thread: "chats",
	item: "target",
	schedule: "clock",
};

/**
 * 「消息来源」子菜单顶部的抬头（M55）：主动 / 紧急主动与是否推送两枚小标签、没推送的原因、由什么触发。
 * 都是说明、不可点，所以不做成置灰的菜单项。普通的约定消息（不是主动、也没有触发来源）没有抬头。
 */
function sourceNote(say: SayMeta | undefined, t: TFunction): ReactNode {
	if (!say) return null;
	const trigger =
		say.trigger?.kind === "schedule"
			? {
					icon: "clock" as const,
					text: t("mainline.say.fromSchedule", {
						name: say.trigger.name ?? "",
					}),
				}
			: say.trigger?.kind === "research"
				? { icon: "sparkle" as const, text: t("mainline.say.fromResearch") }
				: null;
	if (!say.proactive && !trigger) return null;
	// 推送状态只在服务端说清了（推了，或给出没推的原因）时才标
	const pushKnown = say.pushed || say.reason !== undefined;
	return (
		<>
			{say.proactive && (
				<div className="flex flex-wrap gap-1.5">
					<Badge tone={say.urgent ? "warn" : "accent"}>
						{say.urgent
							? t("mainline.say.urgentProactive")
							: t("mainline.say.proactive")}
					</Badge>
					{pushKnown && (
						<Badge tone={say.pushed ? "ok" : "warn"}>
							{say.pushed
								? t("mainline.say.pushed")
								: t("mainline.say.notPushed")}
						</Badge>
					)}
				</div>
			)}
			{say.proactive && !say.pushed && say.reason && (
				<p className="m-0 text-muted leading-normal">
					{t(`mainline.say.${say.reason}`)}
				</p>
			)}
			{trigger && (
				<p className="m-0 flex items-center gap-1.5 text-fg leading-normal">
					<Icon
						name={trigger.icon}
						size={13}
						aria-hidden
						className="shrink-0 text-faint"
					/>
					<span className="min-w-0">{trigger.text}</span>
				</p>
			)}
		</>
	);
}

/**
 * 「消息来源」子菜单里可点的行（M55）：「来源」一组（网页，`SourceRow`，点了在新窗口打开）、「盯守」一组（核验过的
 * 盯守，点了去它的定时）与「依据」一组（线程、事项、定时，点了就去）。说明部分在抬头（`sourceNote`）里。
 * `labels` 与 `say.basis` 一一对应：线程是标题、定时是名字、网址是网页标题或主机名。
 */
function sourceItems(
	say: SayMeta | undefined,
	labels: readonly string[],
	t: TFunction,
	navigate: NavigateFunction,
): MenuItem[] {
	if (!say) return [];
	const out: MenuItem[] = [];
	for (const [i, b] of say.basis.entries())
		if (b.kind === "url")
			out.push({
				key: `basis:url:${b.ref}`,
				section: t("mainline.say.sourcesGroup"),
				label: labels[i] ?? b.ref,
				card: <SourceRow url={b.ref} title={b.title} />,
				// 完整地址放进悬停提示
				title: b.ref,
				onSelect: () => void window.open(b.ref, "_blank", "noreferrer"),
			});
	const scheduleLink = (id: string) => () =>
		navigate(`/automations?schedule=${encodeURIComponent(id)}`);
	if (say.watch) {
		const until =
			say.watch.endsAt !== undefined
				? t("mainline.say.until", {
						when: formatShortDateTime(say.watch.endsAt),
					})
				: null;
		out.push({
			key: "watch",
			icon: "eye",
			section: t("mainline.say.watchGroup"),
			label: (
				<span className="flex min-w-0 flex-col leading-[1.35]">
					<span className="truncate">{say.watch.name}</span>
					{until && (
						<span className="truncate text-faint text-xs">{until}</span>
					)}
				</span>
			),
			onSelect: scheduleLink(say.watch.scheduleId),
		});
	}
	const basisGroup = t("mainline.say.basisGroup");
	for (const [i, b] of say.basis.entries()) {
		if (b.kind === "url") continue;
		const key = `basis:${b.kind}:${b.ref}`;
		const base = {
			key,
			icon: BASIS_ICON[b.kind],
			section: basisGroup,
			label: labels[i] ?? b.ref,
		};
		switch (b.kind) {
			case "thread":
				out.push({
					...base,
					onSelect: () => navigate(`/t/${encodeURIComponent(b.ref)}`),
				});
				break;
			case "item":
				out.push({
					...base,
					onSelect: () => navigate(`/items/${encodeURIComponent(b.ref)}`),
				});
				break;
			case "schedule":
				out.push({ ...base, onSelect: scheduleLink(b.ref) });
				break;
			default:
				out.push({ ...base, disabled: true });
		}
	}
	return out;
}

/** Bot 的一条消息：文字气泡，或只有一个媒体 / 文件引用时不套气泡、放大显示。 */
export function BotBubble({ row }: { row: BubbleSay }): ReactNode {
	const { t, i18n } = useTranslation();
	const items = useBubbleMenu(row);
	const { threadId } = useTranscriptContext();
	const panel = () =>
		messagePanel({ threadId, by: "agent", text: row.text, t });
	const ctxRef = useContextTarget<HTMLDivElement>({
		items: () => (row.live ? null : [{ key: "message", items }]),
		panel,
	});
	// 图片语法没写完之前不露出半截标记
	const pendingMedia =
		row.streaming &&
		row.media === null &&
		row.text.trimStart().startsWith("![");
	return (
		<div className="group/msg relative flex w-full items-center gap-1.5">
			<div
				ref={ctxRef}
				data-testid="bot-bubble"
				data-bubble={row.media ?? "text"}
				data-ctx-touch=""
				data-quote-scope=""
				className={
					row.media
						? "bubble-media"
						: `bubble-bot ${MD_SIZE}${row.streaming ? " stream-caret" : ""}`
				}
			>
				{pendingMedia ? (
					<TypingDots />
				) : (
					<AssistantText
						text={row.text}
						streaming={row.streaming}
						entryId={row.snapshotOnly ? undefined : row.entryId}
						embedEntryId={row.snapshotOnly ? row.entryId : undefined}
						contentIndex={0}
						at={row.at}
					/>
				)}
			</div>
			{row.at !== undefined && (
				<span
					title={formatDateTime(row.at)}
					className="shrink-0 text-2xs text-faint tabular-nums opacity-0 transition-opacity duration-150 group-hover/msg:opacity-100"
				>
					{formatClock(row.at, i18n.language)}
				</span>
			)}
			{!row.live && (
				<Menu
					align="left"
					side="top"
					items={items}
					sheet={panel}
					trigger={(p) => (
						<button
							type="button"
							className={MENU_TRIGGER}
							aria-label={t("transcript.messageActions")}
							{...p}
						>
							<Icon name="more" size={14} />
						</button>
					)}
				/>
			)}
		</div>
	);
}

/** 卡片消息：视图或每日回顾（渲染器是内联的，自带卡片外观）。 */
export function CardMessage({ row }: { row: BubbleCard }): ReactNode {
	const b = row.block;
	return (
		<div data-testid="card-message" className="w-full min-w-0">
			<ToolCard
				toolCallId={typeof b.id === "string" ? b.id : ""}
				name={typeof b.name === "string" ? b.name : "tool"}
				args={b.arguments}
				streamingArgs={row.streaming}
			/>
		</div>
	);
}

/** 居中的时间分隔：今天只写时刻，其余带上日子。 */
export function TimeRow({ at }: { at: number }): ReactNode {
	const { i18n } = useTranslation();
	const lang = i18n.language;
	const day = dayStart(at);
	const today = dayStart(Date.now());
	return (
		// biome-ignore lint/a11y/useSemanticElements: 分隔线里要显示时间文字，<hr> 不能有内容
		<div
			role="separator"
			data-testid="time-row"
			className="flex justify-center tabular-nums"
		>
			<span className="time-pill">
				{day === today
					? formatClock(at, lang)
					: `${dayLabel(day, today, lang)} ${formatClock(at, lang)}`}
			</span>
		</div>
	);
}

/** 回合以出错结束、没能回复。 */
export function FailedRow({ row }: { row: BubbleFailed }): ReactNode {
	const { t } = useTranslation();
	const ctx = useTranscriptContext();
	return (
		<div className="flex justify-center">
			<span
				data-testid="failed-row"
				title={row.text || undefined}
				className="failed-pill inline-flex items-center gap-1.5 rounded-full py-1 pr-1 pl-2.5 text-err text-xs"
			>
				<Icon name="alert" size={12} aria-hidden />
				{t("mainline.failed")}
				{!ctx.readOnly && (
					<button
						type="button"
						className="ml-1 transition-colors duration-150 hover:bg-hover"
						onClick={() =>
							void revealInProcess(ctx.threadId, {
								entryId: row.entryId ?? "",
								seq: row.seq,
							})
						}
					>
						{t("mainline.process.open")}
					</button>
				)}
			</span>
		</div>
	);
}

/** 工作中、还没有正在长的消息：三点气泡。 */
export function TypingBubble(): ReactNode {
	return (
		<div data-testid="typing-bubble" className="bubble-bot typing-bubble">
			<TypingDots />
		</div>
	);
}
