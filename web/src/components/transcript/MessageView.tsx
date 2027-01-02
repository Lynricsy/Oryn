/**
 * 转录中的单条消息渲染：按 omp 的信息量全量展示（思考块、工具卡片、回合脚注、错误、bash 执行、自定义消息等）。
 * 所有字段都按「可能残缺」处理——条目与流式帧都是外部 JSON。
 */
import type { TFunction } from "i18next";
import {
	type ComponentProps,
	isValidElement,
	lazy,
	memo,
	type ReactNode,
	Suspense,
	useCallback,
	useContext,
	useEffect,
	useMemo,
	useRef,
	useState,
} from "react";
import { useTranslation } from "react-i18next";
import { Link } from "react-router";
import type { ThreadState } from "../../api/client";
import { assistantFileContentUrl } from "../../api/library-queries";
import { turnAnswers } from "../../lib/answers";
import { optionParts } from "../../lib/ask-refs";
import { useAssetUrls } from "../../lib/asset-urls";
import { asyncFrameOf, withJobFrame } from "../../lib/async-jobs";
import {
	type MessageAttachment,
	parseAttachmentBlock,
} from "../../lib/attachments";
import { chatImageOrigin } from "../../lib/chat-image-origin";
import { imageGroup } from "../../lib/context-menu/image-actions";
import { useContextTarget } from "../../lib/context-menu/registry";
import { copyWithToast } from "../../lib/context-menu/selection-groups";
import {
	firstCustomMessagePreview,
	isGuidedGoalKickoff,
	isSilentAbortMessage,
	parseHandoffMessage,
} from "../../lib/custom-messages";
import { splitDrafts } from "../../lib/draft-blocks";
import { parseDraftEditsBlock } from "../../lib/draft-edits";
import { resolveLocalPath } from "../../lib/embed-target";
import { joinPath } from "../../lib/file-source";
import {
	formatBytes,
	formatClock,
	formatCost,
	formatDateTime,
	formatDuration,
	formatTokens,
} from "../../lib/format";
import { rasterMime } from "../../lib/image-src";
import { localUrlPath } from "../../lib/local-url";
import { modelErrorKind } from "../../lib/model-error";
import {
	describeOrynHeader,
	type NoticeTopic,
	type OrynAutomationItem,
	type OrynGitHubEvent,
	type OrynHeader,
	type OrynMessage,
	type OrynQuestion,
	type OrynReportReview,
	type OrynResearchFinding,
	type OrynTone,
	orynOpen,
	orynSummary,
	orynTone,
	parseAutoMessage,
	startedByOwner,
} from "../../lib/oryn-message";
import {
	type AskedOption,
	askedOptions,
} from "../../lib/owner-question-source";
import { previewKind } from "../../lib/preview-kind";
import { conclusionText } from "../../lib/pull-detail";
import { normalizeQuote, splitLeadingQuote } from "../../lib/quote";
import { splitReaction } from "../../lib/reaction";
import type { Recovery } from "../../lib/recovery";
import { readSpotlightText } from "../../lib/spotlight";
import { imageRefOf, isSvg, useImageSources } from "../../lib/svg-image";
import { isCoordinatorThread } from "../../lib/thread-kind";
import { threadOrbFileUrl, threadVideoPreviewUrl } from "../../lib/thread-orb";
import { parseTitleCard } from "../../lib/title";
import { callIdOf } from "../../lib/tool-approval";
import { shipText } from "../../lib/turn-ship";
import { userSource } from "../../lib/user-tokens";
import { parseViewReceipt, type ViewAnswer } from "../../lib/view/answer";
import { VIEW_TOOL_HTML, VIEW_TOOL_UI } from "../../lib/view/spec";
import { realtime } from "../../realtime/socket";
import {
	getComposerDraft,
	patchComposerDraft,
} from "../../state/composer-drafts";
import type { JsonRecord, ThinkingSpan } from "../../state/message-builder";
import { locateEntry, runSideAsk, sideAskBusy } from "../../state/side-ask";
import { useIndex, useThread } from "../../state/stores";
import {
	readThinkingDuration,
	thinkingDurationKey,
} from "../../state/thinking-duration";
import { type ThreadViewState, viewAwaitOf } from "../../state/thread-reducer";
import { showToast } from "../../state/toasts";
import { uiStore } from "../../state/ui";
import {
	clearViewInFlight,
	partitionViewInFlight,
	useViewInFlight,
} from "../../state/view-inflight";
import { ResultMedia } from "../../tool-render/media";
import {
	CodeBlock,
	CommandLine,
	Output,
	ResultImages,
} from "../../tool-render/parts";
import { type ReadCall, ReadStack } from "../../tool-render/ReadStack";
import { OnSheet } from "../../tool-render/step-context";
import { looksOnly } from "../../tool-render/steps/info";
import { Thought, type ThoughtPart } from "../../tool-render/steps/Thought";
import { ToolView, type ToolViewProps } from "../../tool-render/ToolView";
import { AskMark, askOptionClass } from "../../tool-render/tools/ask";
import type {
	ToolRenderHost,
	ToolResultLike,
	ViewHost,
} from "../../tool-render/types";
import { isRecord, resultTextOf, toolSubject } from "../../tool-render/util";
import { useMarkdownEmbeds } from "../embeds";
import { EMPTY_ATOMS } from "../embeds/atoms";
import { FileRef } from "../embeds/FileRef";
import { Markdown } from "../markdown/Markdown";
import { type Held, HeldCard } from "../recovery/HeldCard";
import { failText } from "../recovery/view";
import { ReportReview } from "../review/ReportReview";
import { ReviewNow } from "../review/ReviewNow";
import { useOptionTiles } from "../thread/AskPicture";
import { AskRecord } from "../thread/AskRecord";
import {
	AskProse,
	AskScope,
	OptionMedia,
	RichContent,
	RichText,
} from "../thread/AskRich";
import { regenerateTurn, rewindTo, setComposerText } from "../thread/rewind";
import { siblingBranchesFor } from "../thread/rewind-model";
import { ChatImage } from "../ui/ChatImage";
import { CopyButton } from "../ui/CopyButton";
import { Badge, Callout, Stat, TitleGlyph } from "../ui/data";
import { FileTypeIcon } from "../ui/FileTypeIcon";
import { AssistantAvatar } from "../ui/IdentityAvatar";
import { ImageViewer, type LightboxImage } from "../ui/ImageViewer";
import { Icon, type IconName } from "../ui/icons";
import { PlainError } from "../ui/PlainError";
import {
	Button,
	describeError,
	Menu,
	type MenuItem,
	ThreadStateIcon,
	threadStateLabel,
} from "../ui/primitives";
import { UserAvatar } from "../ui/UserAvatar";
import { AgentAvatar } from "./AgentAvatar";
import { AgentElapsed } from "./AgentElapsed";
import { AutoCard } from "./AutoCard";
import { CompactionCard } from "./CompactionLine";
import { renderKnownCustomMessage } from "./CustomMessages";
import {
	BubbleModeContext,
	type TranscriptContextValue,
	TurnMenuContext,
	useTranscriptContext,
} from "./context";
import { EnterArmedContext } from "./entrance";
import { Foldable } from "./Foldable";
import { useFleetMentions } from "./fleet";
import { BackgroundToolView, JobEventMessage } from "./JobEvents";
import { mediaWorkOf } from "./media-work";
import { messagePanel } from "./message-panel";
import { MD_SIZE } from "./NoticeLine";
import { useOrynSender } from "./oryn-sender";
import type { ModelRetry } from "./retry-errors";
import { SubagentModelContext } from "./SubagentModelContext";
import { useSmoothText } from "./smooth-text";
import {
	isNarration,
	isProgressUpdate,
	presentNarrationAsAnswer,
} from "./thinking-presentation";
import { useToolsExpand } from "./tools-expand";
import type { LatestTurn } from "./turn-fold";
import { type TurnTail, TurnTailContext } from "./turn-tail";
import { UserText } from "./UserText";
import { DraftEditChips, WritingBlock } from "./WritingBlock";

const CHIP =
	"inline-flex items-center gap-1.5 rounded-md border border-border bg-panel px-2 py-1 text-xs";

/** 用户气泡外观（真实消息与「发送中」的待发任务共用）。 */
const USER_BUBBLE =
	"w-fit min-w-0 max-w-[85%] rounded-lg rounded-br-xs border border-border bg-raised px-3.5 py-2";

/** 主线气泡模式下的主人气泡：强调色淡底（样式见 index.css 的 `.bubble-owner`；Bot 气泡是中性浅底，两方一眼分开）。 */
const USER_BUBBLE_TINT = "bubble-owner";

/**
 * 用户气泡一行：气泡靠右；`avatar` 为真（用户回合起点）时在右侧头像列放用户头像，
 * 与助手回合顶部的头像同尺寸（28px）——外层须用 `pr-10` 让出这一列（头像与气泡间 12px）。头像只作装饰（aria-hidden）。
 * 这一行只含气泡本身与 `aside`（徽标在行外），头像贴底即与气泡底边对齐，正对右下角的小圆角。
 * `aside`：主线气泡模式下放在气泡左侧的悬停时刻与「⋯」，与 Bot 气泡右侧的对称，不另占一行。
 */
export function UserBubble({
	avatar,
	dim,
	aside,
	children,
}: {
	avatar: boolean;
	dim: boolean;
	aside?: ReactNode;
	children: ReactNode;
}): ReactNode {
	// 主线气泡模式：消息流里不放头像，主人气泡用强调色淡底
	const bubbles = useContext(BubbleModeContext);
	return (
		<div className="relative flex w-full items-center justify-end gap-1.5">
			{aside}
			{avatar && !bubbles && (
				<span aria-hidden className="absolute -right-10 bottom-0 flex">
					<UserAvatar size={28} />
				</span>
			)}
			<div
				className={`${bubbles ? USER_BUBBLE_TINT : USER_BUBBLE} ${dim ? "opacity-80" : ""}`}
			>
				{children}
			</div>
		</div>
	);
}

/** 用户消息开头的引用块（引用回复）：左侧竖线、弱色，与下面的回复正文分开。 */
export const USER_QUOTE =
	"whitespace-pre-wrap break-words border-border-strong border-l-2 pl-2.5 text-muted text-sm leading-5";

/** 回复开头的表情回应，挂在被回应的用户消息上（与 omp / Tern 的气泡徽标一致）。 */
function ReactionBadge({ emoji }: { emoji: string }): ReactNode {
	const { t } = useTranslation();
	const label = t("transcript.reaction", { emoji });
	return (
		<span
			role="img"
			aria-label={label}
			title={label}
			data-testid="reaction"
			className="inline-flex h-7 min-w-9 items-center justify-center rounded-full border border-border bg-panel px-2 text-[15px] leading-none"
		>
			{emoji}
		</span>
	);
}

export function textOfContent(content: unknown): string {
	if (typeof content === "string") return content;
	if (!Array.isArray(content)) return "";
	// narration 思考块是写给用户的正文，复制、引用与时间线摘要都算进去
	return presentNarrationAsAnswer(content)
		.map((b) =>
			isRecord(b) && b.type === "text" && typeof b.text === "string"
				? b.text
				: "",
		)
		.filter(Boolean)
		.join("\n\n");
}

function Images({
	content,
	attachments = [],
}: {
	content: unknown;
	/** 同一条消息的附件：据此认出内联图片是哪一个 */
	attachments?: readonly MessageAttachment[];
}): ReactNode {
	const { t } = useTranslation();
	const assets = useAssetUrls();
	const [viewingIndex, setViewingIndex] = useState<number | null>(null);
	const ctxRef = useContextTarget<HTMLDivElement>({
		items: (req) => {
			const img = req.target.closest("img");
			return img
				? [
						imageGroup(
							img.currentSrc || img.src,
							req.askThreadId,
							originOf(Number(img.dataset.image)),
						),
					]
				: null;
		},
	});
	const total = Array.isArray(content)
		? content.filter((b) => isRecord(b) && b.type === "image").length
		: 0;
	const originOf = (i: number) => chatImageOrigin(attachments, total, i);
	const imgs = (Array.isArray(content) ? content : []).filter(
		(b): b is { type: "image"; data: string; mimeType: string } =>
			isRecord(b) &&
			b.type === "image" &&
			typeof b.data === "string" &&
			typeof b.mimeType === "string",
	);
	const refs = imgs.map((img) => imageRefOf(img, assets.blob));
	const sources = useImageSources(refs);
	if (imgs.length === 0) return null;
	const gallery: LightboxImage[] = [];
	const galleryIndexByRaw = new Map<number, number>();
	sources.forEach((src, i) => {
		if (!src) return;
		galleryIndexByRaw.set(i, gallery.length);
		gallery.push({
			src,
			alt: t("image.alt", { n: i + 1 }),
			origin: originOf(i),
		});
	});
	return (
		<div ref={ctxRef} className="mt-2 flex flex-wrap gap-2">
			{imgs.map((img, i) =>
				refs[i] ? (
					<ChatImage
						// biome-ignore lint/suspicious/noArrayIndexKey: 图片块无稳定 id
						key={i}
						src={sources[i]}
						alt={t("image.alt", { n: i + 1 })}
						data-image={i}
						className="max-h-64 max-w-full rounded-md border border-border"
						onOpen={() => setViewingIndex(galleryIndexByRaw.get(i) ?? 0)}
						openLabel={t("image.open", { n: i + 1 })}
					/>
				) : (
					<span
						// biome-ignore lint/suspicious/noArrayIndexKey: 图片块无稳定 id
						key={i}
						className="rounded-md border border-border px-2 py-1 text-faint text-xs"
					>
						{t("image.unsupported", { type: img.mimeType })}
					</span>
				),
			)}
			{viewingIndex !== null && gallery.length > 0 && (
				<ImageViewer
					images={gallery}
					initialIndex={viewingIndex}
					onClose={() => setViewingIndex(null)}
				/>
			)}
		</div>
	);
}

const FilePreviewDialog = lazy(() => import("../embeds/FilePreviewDialog"));

/**
 * 用户消息附件块解析出的附件芯片（线程附件与助手文件库里的文件同样处理）：
 * - 图片有可访问地址时显示小预览缩略图，鼠标点击打开灯箱预览（同条消息多图支持画廊切换）；
 * - 音视频有可访问地址时点击在预览框里播放（另有下载）；
 * - 其余附件与缩略图取不到的显示文件类型图标，有下载地址时点击下载，否则是不可点的芯片。
 */
export function AttachmentChips({
	attachments,
}: {
	attachments: MessageAttachment[];
}): ReactNode {
	const { t } = useTranslation();
	const assets = useAssetUrls();
	const [previewIndex, setPreviewIndex] = useState<number | null>(null);
	const [playing, setPlaying] = useState<MessageAttachment | null>(null);
	const [broken, setBroken] = useState<ReadonlySet<string>>(() => new Set());
	const urlOf = (a: MessageAttachment, inline?: boolean) =>
		a.id
			? assets.attachment(a.id, inline)
			: a.fileId
				? assets.library(a.fileId, inline)
				: null;
	const sources = useImageSources(
		attachments.map((a) => {
			// 上传时按内容认类型，SVG 常被认成文本：再看扩展名
			const svg = isSvg(a.mime) || /\.svg$/i.test(a.name);
			const url = svg || rasterMime(a.mime) ? urlOf(a, !svg) : null;
			return url === null ? null : svg ? { svgUrl: url } : { src: url };
		}),
	);
	if (attachments.length === 0) return null;
	const playUrl = playing && urlOf(playing);
	const gallery: LightboxImage[] = [];
	const galleryIndexByPath = new Map<string, number>();
	attachments.forEach((a, i) => {
		const src = sources[i];
		if (!src || broken.has(a.path)) return;
		galleryIndexByPath.set(a.path, gallery.length);
		gallery.push({
			src,
			alt: a.name,
			caption: a.name,
			filename: a.name,
			// SVG 显示的是 data: 地址，认不出是哪个附件：明确给出（标注副本据此登记来源）
			origin: { id: a.id ?? a.fileId },
		});
	});
	return (
		<>
			<ul
				className="mt-2 flex flex-wrap gap-1.5"
				aria-label={t("attachments.inMessage")}
			>
				{attachments.map((a) => {
					const gIdx = galleryIndexByPath.get(a.path);
					const previewImg = gIdx !== undefined ? gallery[gIdx] : undefined;
					if (previewImg && gIdx !== undefined) {
						return (
							<li key={a.path}>
								<button
									type="button"
									onClick={() => setPreviewIndex(gIdx)}
									className={`${CHIP} cursor-zoom-in py-0.5 pl-1 hover:bg-hover focus-visible:outline-2 focus-visible:outline-[var(--ring)] focus-visible:outline-offset-2`}
									title={`${a.name} · ${t("image.lightbox.fullscreen")}`}
								>
									<img
										src={previewImg.src}
										alt={a.name}
										loading="lazy"
										onError={() =>
											setBroken((prev) => new Set(prev).add(a.path))
										}
										className="h-6 w-6 shrink-0 rounded-[4px] border border-border/70 bg-inset object-cover"
									/>
									<span className="max-w-56 truncate">{a.name}</span>
									<span className="text-faint tabular-nums">
										{formatBytes(a.size)}
									</span>
								</button>
							</li>
						);
					}
					const body = (
						<>
							<FileTypeIcon name={a.name} mime={a.mime} size={14} />
							<span className="max-w-56 truncate">{a.name}</span>
							<span className="text-faint tabular-nums">
								{formatBytes(a.size)}
							</span>
						</>
					);
					const url = urlOf(a);
					// 与预览框同一判断：按文件名认得出的音视频才能在里面播放
					const media =
						previewKind(a.name, undefined, undefined).kind === "media";
					return (
						<li key={a.path}>
							{url && media ? (
								<button
									type="button"
									onClick={() => setPlaying(a)}
									className={`${CHIP} hover:bg-hover focus-visible:outline-2 focus-visible:outline-[var(--ring)] focus-visible:outline-offset-2`}
									title={a.path}
								>
									{body}
								</button>
							) : url ? (
								<a
									href={url}
									download={a.name}
									className={`${CHIP} hover:bg-hover`}
									title={a.path}
								>
									{body}
								</a>
							) : (
								<span className={CHIP} title={a.path}>
									{body}
								</span>
							)}
						</li>
					);
				})}
			</ul>
			{previewIndex !== null && gallery.length > 0 && (
				<ImageViewer
					images={gallery}
					initialIndex={previewIndex}
					onClose={() => setPreviewIndex(null)}
				/>
			)}
			{playing && playUrl && (
				<Suspense>
					<FilePreviewDialog
						name={playing.name}
						size={playing.size}
						url={playUrl}
						onClose={() => setPlaying(null)}
					/>
				</Suspense>
			)}
		</>
	);
}

/** 菜单项高度（`py-1.5` + 20px 行高）与容器内边距 / 间距，用于估算展开所需空间。 */
const MENU_ITEM_H = 32;
const MENU_CHROME_H = 12;

/**
 * 选择菜单展开方向：可见区取转录滚动容器去掉 scroll-padding（页头 / 输入坞覆盖的高度）后的部分；
 * 上方放得下就向上（贴近输入坞的常见情形），否则取上下两侧空间更大的一侧。
 */
function pickMenuSide(el: HTMLElement | null, items: number): "top" | "bottom" {
	if (!el) return "top";
	const need = items * MENU_ITEM_H + MENU_CHROME_H;
	const r = el.getBoundingClientRect();
	let top = 0;
	let bottom = window.innerHeight;
	const scroller = el.closest<HTMLElement>('[data-testid="transcript"]');
	if (scroller) {
		const s = scroller.getBoundingClientRect();
		const cs = getComputedStyle(scroller);
		top = s.top + (Number.parseFloat(cs.scrollPaddingTop) || 0);
		bottom = s.bottom - (Number.parseFloat(cs.scrollPaddingBottom) || 0);
	}
	const above = r.top - top;
	const below = bottom - r.bottom;
	return above >= need || above >= below ? "top" : "bottom";
}

/**
 * 消息菜单项：行内「⋯」与右键菜单共用。只读（分享页）只有「复制」；回退 / fork / 标签 / 引用整条都要改动线程。
 */
function messageMenuItems(o: {
	entryId?: string;
	copyText: () => string;
	copyLabel: string;
	/** 给出时多一项「引用整条」（右键菜单的助手消息） */
	quoteText?: () => string;
	/** 用户自己发的消息：多一项「回到这里编辑」（回退到它之前，原文放回输入区） */
	rewindable?: boolean;
	ctx: TranscriptContextValue;
	t: TFunction;
}): MenuItem[] {
	const { entryId, ctx, t } = o;
	const editable = entryId !== undefined && !ctx.readOnly;
	const items: MenuItem[] = [
		{
			key: "copy",
			icon: "copy",
			label: o.copyLabel,
			onSelect: () => void copyWithToast(o.copyText()),
		},
	];
	const { quoteText } = o;
	if (quoteText && editable)
		items.push({
			key: "quote",
			icon: "quote",
			label: t("contextMenu.quoteMessage"),
			onSelect: () =>
				patchComposerDraft(ctx.threadId, {
					quote: { text: normalizeQuote(quoteText()) },
				}),
		});
	if (editable && entryId && o.rewindable)
		items.push({
			key: "rewind",
			icon: "undo",
			label: t("transcript.editFromHere"),
			onSelect: () => ctx.rewindTo(entryId),
		});
	else if (editable && entryId && ctx.openRewind)
		items.push({
			key: "rewindHere",
			icon: "undo",
			label: t("transcript.rewindFromHere"),
			onSelect: () => ctx.openRewind?.(entryId),
		});
	if (editable && entryId)
		items.push(
			{
				key: "fork",
				icon: "fork",
				label: t("transcript.forkHere"),
				onSelect: () => ctx.forkFrom(entryId),
			},
			{
				key: "label",
				icon: "edit",
				label: t("transcript.label"),
				onSelect: () => ctx.labelEntry(entryId),
			},
		);
	return items;
}

/**
 * 消息操作菜单：行内渲染，悬停 / 聚焦时显现。打开时按可见空间（去掉页头与输入坞盖住的部分）选择向上或向下展开；
 * 菜单在顶层按视口夹位、限高滚动，不再滚动转录去迁就它（滚动会把锚点连同菜单一起带走）。
 * 显隐的透明度只加在「⋯」按钮上：菜单是外包元素的 DOM 后代，外包元素做 opacity 过渡时菜单的玻璃模糊会被截断。
 */
function MessageMenu({
	entryId,
	copyText,
	rewindable,
	by = "agent",
	extra,
	className = "",
	chrome = "",
	touchVisible = true,
}: {
	entryId?: string;
	/** 「复制」的文本：点击时才生成（回合脚注要拼接整回合正文，不在每次渲染时做）。 */
	copyText: () => string;
	/** 见 `messageMenuItems` */
	rewindable?: boolean;
	/** 谁说的 */
	by?: "user" | "agent";
	/** 接在消息操作后面的项 */
	extra?: readonly MenuItem[];
	/** 追加到外包元素上的定位类（例如回合中间消息右上角的浮动槽位）。 */
	className?: string;
	/** 追加到按钮上的外观类（底色、描边、阴影）：随按钮一起显隐，按钮透明时不留空框 */
	chrome?: string;
	/**
	 * 粗指针下常显（弱化按钮）。浮在内容上的槽位关掉：改为点按消息后显现——
	 * 外层 `group/msg` 可被点按聚焦（tabIndex=-1），靠 `group-focus-within` 显示；
	 * 不能依赖 `group-hover`，Tailwind 4 把它包在 `@media (hover: hover)` 里，触屏不触发。
	 */
	touchVisible?: boolean;
}): ReactNode {
	const { t } = useTranslation();
	const ctx = useTranscriptContext();
	const wrapRef = useRef<HTMLDivElement>(null);
	const [side, setSide] = useState<"top" | "bottom">("top");
	const items = [
		...messageMenuItems({
			entryId,
			copyText,
			copyLabel: t("common.copy"),
			rewindable,
			ctx,
			t,
		}),
		...(extra ?? []),
	];
	const itemCount = items.length;
	return (
		<div ref={wrapRef} className={`group/mm ${className}`}>
			<Menu
				side={side}
				trigger={(p) => (
					<button
						type="button"
						data-more=""
						className={`tap inline-grid h-6 w-6 place-items-center rounded-md text-ghost opacity-0 transition-opacity duration-150 hover:bg-hover hover:text-fg group-focus-within/mm:opacity-100 group-hover/msg:opacity-100 ${touchVisible ? "pointer-coarse:opacity-100" : "group-focus-within/msg:opacity-100"} ${chrome}`}
						aria-label={t("transcript.messageActions")}
						{...p}
						onClick={() => {
							if (!p["aria-expanded"])
								setSide(pickMenuSide(wrapRef.current, itemCount));
							p.onClick();
						}}
					>
						<Icon name="more" size={14} />
					</button>
				)}
				items={items}
				sheet={() =>
					messagePanel({ threadId: ctx.threadId, by, text: copyText(), t })
				}
			/>
		</div>
	);
}

/** 首行小签的图标：定时用时钟，线程报告用列表，GitHub 回流 / 触发用 GitHub 标志，确认卡结果用对勾圈，交给助手的运行结果用铃铛，后台研究的发现用放大镜，崩溃后的自动续跑用重启箭头，从巡视建议开始的用灯泡，其余（agent 发来的消息）用机器人。 */
const NOTICE_ICON: Record<NoticeTopic, IconName> = {
	pressure: "gauge",
	deskTaken: "monitor",
	deskReleased: "monitor",
	deskAutoReleased: "monitor",
	relayApproved: "browser",
	relayDenied: "browser",
	resizeDone: "cpu",
	resizeSwapping: "cpu",
	resizeDeclined: "cpu",
	resizeFailed: "cpu",
	codeRestored: "code",
};

/** 按来源的图标；确认、提问、环境通知另按结局或事由选，见 `autoIcon`。 */
const ORYN_ICON: Record<
	Exclude<
		OrynHeader["kind"],
		"confirmation" | "question" | "gate" | "notice" | "message"
	>,
	IconName
> = {
	schedule: "clock",
	report: "list",
	messageStatus: "chats",
	github: "github",
	automation: "bell",
	research: "search",
	resume: "restart",
	suggestion: "lightbulb",
	item: "target",
	recap: "newspaper",
	recapPaused: "pause",
	gateStop: "shield",
	selfCheck: "checkSquare",
	character: "sparkle",
	recovery: "restart",
	watchdog: "timer",
	room: "chats",
	api: "globe",
	release: "tag",
	reminder: "github",
	researchTask: "search",
	notes: "note",
	agent: "chats",
	task: "robot",
	injected: "bolt",
	unknown: "bell",
};

/** 运行结果的结局 → 徽标色调；认不出的按中性。 */
const OUTCOME_TONE: Record<string, "ok" | "err" | "neutral" | "accent"> = {
	completed: "ok",
	failed: "err",
	error: "err",
	aborted: "neutral",
	needs_input: "accent",
};

/**
 * 交给助手的运行结果（M19）：逐项一张卡片——来源（定时 / 触发规则的名字）、线程胶囊（索引里的当前标题，
 * 否则用结果里的标题快照，链到该线程）、结局徽标、回复引用块（Markdown）与出错原因。
 */
function AutomationResults({ items }: { items: OrynAutomationItem[] }) {
	const { t } = useTranslation();
	const titles = useIndex((s) => s.threads);
	return (
		<ul
			data-testid="automation-results"
			className="flex min-w-0 flex-col gap-2"
		>
			{items.map((it, i) => {
				const thread = titles[it.threadId];
				const name =
					(thread && parseTitleCard(thread.title).text) ||
					it.title ||
					t("thread.untitled");
				return (
					<li
						// biome-ignore lint/suspicious/noArrayIndexKey: 同一线程可能出现多次，按位置区分
						key={i}
						data-testid="automation-item"
						className="flex min-w-0 flex-col gap-1.5 rounded-md border border-border bg-panel/60 px-2.5 py-2"
					>
						<span className="flex min-w-0 flex-wrap items-center gap-1.5 text-xs">
							{it.name && (
								<span className="inline-flex min-w-0 items-center gap-1 text-muted">
									<Icon
										name={it.kind === "trigger" ? "github" : "clock"}
										size={12}
										className="shrink-0 text-faint"
									/>
									<span className="truncate">{it.name}</span>
								</span>
							)}
							<Badge tone={OUTCOME_TONE[it.outcome] ?? "neutral"}>
								{t(`oryn.outcome.${it.outcome}`, { defaultValue: it.outcome })}
							</Badge>
						</span>
						<Link
							to={`/t/${it.threadId}`}
							className="inline-flex h-7 max-w-full items-center gap-1.5 self-start rounded-full border border-border bg-panel/70 pr-2.5 pl-2 font-medium text-fg text-xs transition-colors duration-150 hover:bg-hover"
						>
							{thread && (
								<ThreadStateIcon
									state={thread.state}
									size={13}
									error={thread.error}
								/>
							)}
							<span className="min-w-0 truncate">{name}</span>
						</Link>
						{it.reply?.trim() && (
							<blockquote className="min-w-0 border-border-strong border-l-2 pl-3 text-muted">
								<Markdown text={it.reply} />
							</blockquote>
						)}
						{it.error && (
							<p className="flex min-w-0 items-start gap-1.5 break-words text-err text-xs">
								<Icon name="alert" size={13} className="mt-px shrink-0" />
								<span className="min-w-0">{it.error}</span>
							</p>
						)}
					</li>
				);
			})}
		</ul>
	);
}

/** GitHub 回流：标题链到 GitHub，逐条写明作者与位置；作者没有写权限的带「外部内容」标签，评论按 Markdown 排。 */
function GitHubEvent({ event }: { event: OrynGitHubEvent }) {
	const { t } = useTranslation();
	return (
		<div data-testid="github-event" className="flex min-w-0 flex-col gap-2">
			{isWebUrl(event.url) ? (
				<a
					href={event.url}
					target="_blank"
					rel="noreferrer noopener"
					className="min-w-0 self-start break-words font-medium text-accent-ink text-sm hover:underline"
				>
					{event.title || event.url}
				</a>
			) : (
				<span className="min-w-0 break-words font-medium text-sm">
					{event.title || event.url}
				</span>
			)}
			<ul className="flex min-w-0 flex-col gap-2">
				{event.items.map((it, i) => (
					<li
						// biome-ignore lint/suspicious/noArrayIndexKey: 回流的各条没有 id，按位置区分
						key={i}
						data-testid="github-event-item"
						className="flex min-w-0 flex-col gap-1.5 rounded-md border border-border bg-panel/60 px-2.5 py-2"
					>
						<span className="flex min-w-0 flex-wrap items-center gap-1.5 text-xs">
							{it.kind === "ci" ? (
								<span className="font-medium text-fg">
									{t("oryn.github.ciFailed", { sha: it.sha ?? "" })}
								</span>
							) : (
								<span className="min-w-0 break-all font-medium text-fg">
									@{it.author}
								</span>
							)}
							{it.state === "approved" && (
								<Badge tone="ok">{t("oryn.github.review.approved")}</Badge>
							)}
							{it.state === "changes_requested" && (
								<Badge tone="warn">
									{t("oryn.github.review.changes_requested")}
								</Badge>
							)}
							{it.external && <Badge>{t("oryn.github.external")}</Badge>}
							{it.path && (
								<code className="min-w-0 break-all text-muted">
									{it.line ? `${it.path}:${it.line}` : it.path}
								</code>
							)}
						</span>
						{it.checks.map((c, k) => (
							<span
								// biome-ignore lint/suspicious/noArrayIndexKey: 检查可能同名，按位置区分
								key={k}
								className="flex min-w-0 items-center gap-1.5 text-xs"
							>
								<Badge tone="err">{conclusionText(c.conclusion)}</Badge>
								{isWebUrl(c.url) ? (
									<a
										href={c.url}
										target="_blank"
										rel="noreferrer noopener"
										className="min-w-0 truncate text-accent-ink hover:underline"
									>
										{c.name}
									</a>
								) : (
									<span className="min-w-0 truncate">{c.name}</span>
								)}
							</span>
						))}
						{it.more > 0 && (
							<span className="text-muted text-xs">
								{t("thread.pr.prompt.moreChecks", { count: it.more })}
							</span>
						)}
						{it.body && (
							<Foldable
								lines={it.body.split("\n").length}
								testId="oryn-body"
								toggleClassName="-ml-1.5 pt-1"
							>
								<div className={`text-fg ${MD_SIZE}`}>
									<Markdown text={it.body} html />
								</div>
							</Foldable>
						)}
					</li>
				))}
			</ul>
		</div>
	);
}

/** 来源链接只接受 http(s)；其余（`javascript:` 等）不显示。 */
function isWebUrl(url: string): boolean {
	try {
		const { protocol } = new URL(url);
		return protocol === "http:" || protocol === "https:";
	} catch {
		return false;
	}
}

/**
 * 后台研究的发现（M26）：逐项一张卡片——管线徽标、标题、纯文本摘要（来自网页 / 邮件，不按 Markdown 渲染）、
 * 来源链接（只有 http(s)，新标签页打开）与相关对话或线程的站内链接。
 */
function ResearchFindings({ items }: { items: OrynResearchFinding[] }) {
	const { t } = useTranslation();
	return (
		<ul data-testid="research-findings" className="flex min-w-0 flex-col gap-2">
			{items.map((it, i) => {
				const sources = it.sources.filter((s) => isWebUrl(s.url));
				return (
					<li
						// biome-ignore lint/suspicious/noArrayIndexKey: 发现没有稳定 id，按位置区分
						key={i}
						data-testid="research-finding"
						className="flex min-w-0 flex-col gap-1.5 rounded-md border border-border bg-panel/60 px-2.5 py-2"
					>
						<span className="flex min-w-0 flex-wrap items-center gap-1.5 text-xs">
							{it.pipeline && (
								<Badge>
									{t(`oryn.pipeline.${it.pipeline}`, {
										defaultValue: it.pipeline,
									})}
								</Badge>
							)}
							<span className="min-w-0 font-medium text-fg">{it.title}</span>
						</span>
						<p className="min-w-0 whitespace-pre-wrap break-words text-muted text-sm">
							{it.summary}
						</p>
						{sources.length > 0 && (
							<ul
								aria-label={t("oryn.researchSources")}
								className="flex min-w-0 flex-col gap-0.5 text-xs"
							>
								{sources.map((s, k) => (
									// biome-ignore lint/suspicious/noArrayIndexKey: 同一网址可能出现多次
									<li key={k} className="flex min-w-0 items-center gap-1.5">
										<Icon
											name="link"
											size={12}
											aria-hidden
											className="shrink-0 text-faint"
										/>
										<a
											href={s.url}
											target="_blank"
											rel="noreferrer noopener"
											className="min-w-0 truncate text-accent-ink hover:underline"
										>
											{s.title}
										</a>
										{s.date && (
											<span className="shrink-0 text-faint tabular-nums">
												{s.date}
											</span>
										)}
									</li>
								))}
							</ul>
						)}
						{it.threadId && (
							<Link
								to={`/t/${it.threadId}`}
								className="inline-flex min-w-0 items-center gap-1 self-start text-accent-ink text-xs hover:underline"
							>
								<Icon name="message" size={12} aria-hidden />
								<span className="truncate">{t("oryn.researchThread")}</span>
							</Link>
						)}
					</li>
				);
			})}
		</ul>
	);
}

/**
 * 线程报告（M9）：一枚可点的线程胶囊（索引里的当前标题 + 状态，链到该线程）+ 引用块里的回复正文（Markdown）
 * + 出错原因（有时）。不显示包裹标签与原始 id；索引里没有该线程时用报告里的标题快照（新格式在包裹的 JSON 里，
 * 旧格式在首行）与状态。
 */
function ThreadReport({
	threadId,
	title,
	state,
	content,
	error,
	review,
}: {
	threadId: string;
	title: string;
	state: string;
	content: string;
	error?: string;
	review?: OrynReportReview;
}) {
	const { t } = useTranslation();
	const thread = useIndex((s) => s.threads[threadId]);
	const name =
		(thread && parseTitleCard(thread.title).text) ||
		title ||
		t("thread.untitled");
	// 说的是这份回报本身（确认不了），不是线程现在怎样：照消息里的显示，不换成线程当前状态
	const aboutReport = state === "unknown" || state === "report_unconfirmed";
	const now = (aboutReport ? state : (thread?.state ?? state)) as ThreadState;
	const check = aboutReport ? undefined : thread?.review;
	const stateText =
		now in STATE_KNOWN
			? threadStateLabel(t, now, thread?.error, check)
			: t(`threadState.${now}`, { defaultValue: now });
	return (
		<div data-testid="thread-report" className="flex min-w-0 flex-col gap-2">
			<Link
				to={`/t/${threadId}`}
				aria-label={t("oryn.reportThread", { name, state: stateText })}
				className="inline-flex h-7 max-w-full items-center gap-1.5 self-start rounded-full border border-border bg-panel/70 pr-2.5 pl-2 font-medium text-fg text-xs transition-colors duration-150 hover:bg-hover"
			>
				{!aboutReport && (thread || now in STATE_KNOWN) ? (
					<ThreadStateIcon state={now} size={13} review={check} />
				) : null}
				<span className="min-w-0 truncate">{name}</span>
				<span aria-hidden className="shrink-0 font-normal text-faint">
					{stateText}
				</span>
			</Link>
			{review && <ReportReview review={review} />}
			{content.trim() && (
				<blockquote className="min-w-0 border-border-strong border-l-2 pl-3 text-muted">
					<Markdown text={content} />
				</blockquote>
			)}
			{error && (
				<div
					data-testid="thread-report-error"
					className="flex min-w-0 items-start gap-1.5 text-err text-xs"
				>
					<Icon name="alert" size={13} className="mt-px shrink-0" />
					<div className="min-w-0 flex-1">
						<PlainError message={error} />
					</div>
				</div>
			)}
		</div>
	);
}

const STATE_KNOWN: Record<ThreadState, true> = {
	provisioning: true,
	awaiting_input: true,
	working: true,
	error: true,
	idle: true,
};

function UserMessage({
	message,
	entryId,
	live,
	turnStart,
	reaction,
}: {
	message: JsonRecord;
	entryId?: string;
	live: boolean;
	/** 连续用户消息中的第一条：右侧放用户头像。 */
	turnStart: boolean;
	/** 紧随其后的回复开头的回应 Emoji。 */
	reaction?: string;
}) {
	const { t, i18n } = useTranslation();
	const ctx = useTranscriptContext();
	// Core 的 richText 为准还原原文（线程级密钥在 content 里是空串）；控制面追加的附件块不按原文显示，渲染成附件芯片
	const source = useMemo(
		() => userSource(message.richText, textOfContent(message.content)),
		[message.richText, message.content],
	);
	const { text: withDrafts, attachments } = parseAttachmentBlock(source.text);
	// orynd 追加的改稿块（用户改过的写作块全文，给 agent 读）不按原文显示，渲染成芯片
	const { text, drafts: draftEdits } = parseDraftEditsBlock(withDrafts);
	const steer = message.steering === true || message.liveSteered === true;
	const auto = useMemo(() => parseAutoMessage(message, text), [message, text]);
	// 视图作答的回执（M33，C4）：普通用户气泡加「来自视图」小标，正文去掉末尾给模型读的 JSON 围栏
	const receipt = auto ? null : parseViewReceipt(text);
	// 交付一轮改动的消息：气泡里只写动作与去向，发给 agent 的步骤不展开
	const ship = auto || receipt ? null : shipText(text, t);
	const started = auto || receipt || ship ? null : startedByOwner(text);
	const shown =
		receipt?.display ??
		ship ??
		(auto?.header.kind === "agent"
			? auto.body
			: started
				? started.body || started.title
				: text);
	// 用户自己写的消息才能「回到这里编辑」：自动消息与视图回执不算
	const rewindable = !auto && !receipt && !ship && !started;
	const ctxRef = useContextTarget<HTMLDivElement>({
		items: () => [
			{
				key: "message",
				items: messageMenuItems({
					entryId,
					copyText: () => shown,
					copyLabel: t("contextMenu.copyMessage"),
					rewindable,
					ctx,
					t,
				}),
			},
		],
	});
	const menu = (
		<MessageMenu
			by="user"
			entryId={entryId}
			copyText={() => shown}
			rewindable={rewindable}
		/>
	);
	// 主线气泡模式：时刻与「⋯」在气泡左侧、悬停时显现（同 Bot 气泡），不在气泡下方另占一行
	const bubbles = useContext(BubbleModeContext);
	const at =
		typeof message.timestamp === "number" ? message.timestamp : undefined;
	const aside = bubbles ? (
		<>
			{menu}
			{at !== undefined && (
				<span
					title={formatDateTime(at)}
					className="shrink-0 text-2xs text-faint tabular-nums opacity-0 transition-opacity duration-150 group-hover/msg:opacity-100"
				>
					{formatClock(at, i18n.language)}
				</span>
			)}
		</>
	) : undefined;
	if (auto)
		return (
			<div
				ref={ctxRef}
				className="group/msg flex flex-col items-start gap-1"
				data-ask-scope="user"
			>
				<AutoMessage
					msg={auto}
					id={at !== undefined ? `at:${at}` : entryId}
					dim={live}
					trailing={
						auto.exchange || reaction ? (
							<>
								{auto.exchange && <ExchangeBadge exchange={auto.exchange} />}
								{reaction && <ReactionBadge emoji={reaction} />}
							</>
						) : null
					}
					extra={
						attachments.length > 0 ||
						draftEdits.length > 0 ||
						hasImage(message.content) ? (
							<>
								<Images content={message.content} attachments={attachments} />
								<DraftEditChips drafts={draftEdits} />
								<AttachmentChips attachments={attachments} />
							</>
						) : null
					}
				/>
				{menu}
			</div>
		);
	const quoted = splitLeadingQuote(shown);
	return (
		<div
			ref={ctxRef}
			className="group/msg flex flex-col items-end gap-1"
			data-ask-scope="user"
		>
			{(steer || receipt || started) && (
				<div className="flex max-w-full flex-wrap justify-end gap-1">
					{started && (
						<Badge icon="lightbulb">
							{started.body && started.title
								? t("oryn.suggestion", { title: started.title })
								: t("oryn.suggestionUntitled")}
						</Badge>
					)}
					{receipt && <Badge icon="views">{t("view.receipt.badge")}</Badge>}
					{steer && <Badge icon="send">{t("transcript.steer")}</Badge>}
				</div>
			)}
			<span className="sr-only">{t("transcript.you")}</span>
			<UserBubble avatar={turnStart} dim={live} aside={aside}>
				{quoted ? (
					<>
						<blockquote
							data-testid="user-quote"
							className={`${USER_QUOTE} ${quoted.rest ? "mb-1.5" : ""}`}
						>
							{quoted.quote}
						</blockquote>
						{quoted.rest && (
							<UserText text={quoted.rest} hints={source.hints} />
						)}
					</>
				) : (
					shown && <UserText text={shown} hints={source.hints} />
				)}
				<Images content={message.content} attachments={attachments} />
				<DraftEditChips drafts={draftEdits} />
				<AttachmentChips attachments={attachments} />
				{reaction && (
					<div className="mt-1.5 flex justify-end">
						<ReactionBadge emoji={reaction} />
					</div>
				)}
			</UserBubble>
			{!bubbles && menu}
		</div>
	);
}

function hasImage(content: unknown): boolean {
	return (
		Array.isArray(content) &&
		content.some((b) => isRecord(b) && b.type === "image")
	);
}

/** 确认与提问的结果按结局换图标，其余按来源。 */
const OUTCOME_ICON: Record<OrynTone, IconName> = {
	ok: "checkCircle",
	err: "xCircle",
	warn: "timer",
	neutral: "xCircle",
};

function autoIcon(msg: OrynMessage): IconName {
	const h = msg.header;
	switch (h.kind) {
		case "confirmation":
		case "question":
		case "gate":
			return OUTCOME_ICON[orynTone(msg)];
		case "message":
			return h.from === "thread" ? "chats" : "robot";
		case "notice":
			return NOTICE_ICON[h.topic];
		default:
			return ORYN_ICON[h.kind];
	}
}

/**
 * 不是主人说的消息（GitHub 事件、定时运行、线程报告、环境通知、子 agent 的任务等）：不用靠右的用户气泡与头像，
 * 一律是 `AutoCard`。需要留意的结果（CI 失败、线程出错……，见 `orynTone`）上色；例行的默认收起（`orynOpen`）。
 * 正文按 Markdown 排（GitHub 评审、定时任务的提示词本来就是 Markdown，链接可点），字号与内联提示同档，过长折叠。
 * agent 发来的消息：头像是发起方（Bot 头像，或线程标题卡的图标），头像与来源标签合成一个链接，点开发起方的线程 / Bot 对话。
 */
function AutoMessage({
	msg,
	id,
	dim,
	trailing,
	extra,
}: {
	msg: OrynMessage;
	id?: string;
	dim: boolean;
	trailing?: ReactNode;
	/** 正文之后的图片与附件；没有时为 null */
	extra: ReactNode;
}): ReactNode {
	const { t, i18n } = useTranslation();
	const h = msg.header;
	// agent 发来的消息：发起方的名字取索引里的当前条目（Bot 的主线显示 Bot 名）
	const sender = useOrynSender(h);
	const label = describeOrynHeader(msg, t, i18n.language, () => sender.name);
	const body = msg.body.trim();
	const report = msg.report;
	const reportThread = useIndex((s) =>
		report ? s.threads[report.threadId] : undefined,
	);
	let summary = orynSummary(msg);
	if (h.kind === "messageStatus")
		summary = t(`oryn.messageStatusHint.${h.status}`);
	if (report && h.kind === "report")
		summary = [
			(reportThread && parseTitleCard(reportThread.title).text) ||
				report.title ||
				h.title,
			t(`threadState.${h.state}`, { defaultValue: h.state }),
		]
			.filter(Boolean)
			.join(" · ");
	const filled =
		report ||
		msg.automation ||
		msg.research ||
		msg.github ||
		msg.question ||
		h.kind === "messageStatus" ||
		body ||
		extra;
	return (
		<AutoCard
			id={id}
			kind={h.kind}
			icon={autoIcon(msg)}
			avatar={
				sender.botId ? (
					<AssistantAvatar botId={sender.botId} size={24} shape="circle" />
				) : sender.glyph ? (
					<span data-testid="oryn-source-glyph" className="inline-flex">
						<TitleGlyph icon={sender.glyph} size={24} />
					</span>
				) : undefined
			}
			href={sender.href}
			label={label}
			summary={summary}
			tone={orynTone(msg)}
			defaultOpen={orynOpen(msg)}
			dim={dim}
			trailing={trailing}
		>
			{filled ? (
				<>
					{report && h.kind === "report" && (
						<ThreadReport
							threadId={report.threadId}
							title={report.title ?? h.title}
							state={h.state}
							content={report.content}
							error={report.error}
							review={report.review}
						/>
					)}
					{msg.automation && <AutomationResults items={msg.automation} />}
					{msg.research && <ResearchFindings items={msg.research} />}
					{msg.github && <GitHubEvent event={msg.github} />}
					{msg.question && h.kind === "question" && (
						<QuestionResult id={h.id} q={msg.question} />
					)}
					{h.kind === "messageStatus" && (
						<p className={`text-muted ${MD_SIZE}`}>
							{t(`oryn.messageStatusHint.${h.status}`)}
						</p>
					)}
					{body && FROM_AGENT[h.kind] && <UserText text={body} />}
					{body && !FROM_AGENT[h.kind] && (
						<Foldable
							lines={body.split("\n").length}
							testId="oryn-body"
							toggleClassName="-ml-1.5 pt-1"
						>
							{h.kind === "question" ? (
								<div className="whitespace-pre-wrap break-words text-muted text-xs">
									{body}
								</div>
							) : (
								<div className={`text-fg ${MD_SIZE}`}>
									{/* GitHub 的评论用内嵌 HTML 贴图、折叠；其余来源的尖括号是文字 */}
									<Markdown text={body} html={h.kind === "github"} />
								</div>
							)}
						</Foldable>
					)}
					{extra}
				</>
			) : null}
		</AutoCard>
	);
}

/** 别的 agent 写给这个 agent 的几种：写法同主人的消息（`pr://`、`issue://` 等引用能点，附件块成卡片）。 */
const FROM_AGENT: Partial<Record<OrynHeader["kind"], true>> = {
	agent: true,
	task: true,
	injected: true,
};

/** Space 协调者之间的消息要不要答复：只放最要紧的一枚。 */
function ExchangeBadge({
	exchange,
}: {
	exchange: NonNullable<OrynMessage["exchange"]>;
}): ReactNode {
	const { t } = useTranslation();
	if (exchange.needsReply)
		return <Badge tone="accent">{t("oryn.exchange.needsReply")}</Badge>;
	return (
		<Badge>
			{t(exchange.isReply ? "oryn.exchange.reply" : "oryn.exchange.notice")}
		</Badge>
	);
}

/** 当时的全部选项，选中的标出来；排法同作答时。 */
function AskedOptions({
	options,
	q,
}: {
	options: readonly AskedOption[];
	q: OrynQuestion;
}): ReactNode {
	const parts = options.map((o) =>
		optionParts([{ kind: "text", text: o.label }], o.description),
	);
	const tiles = useOptionTiles(parts, "tv-ask-opts");
	return (
		<ul {...tiles} className={`tv-vars m-0 list-none p-0 ${tiles.className}`}>
			{options.map((o, i) => {
				const on = q.selected.includes(o.label);
				const { text, media } = parts[i] as (typeof parts)[number];
				return (
					<li
						key={o.label}
						data-selected={on || undefined}
						className={askOptionClass(on)}
					>
						<AskMark
							kind={q.selected.length > 1 ? "multi" : "single"}
							on={on}
						/>
						<span className="tv-ask-opt-text">
							<span>
								<RichContent nodes={text} option />
								{o.description && (
									<span className="tv-ask-hint">
										<RichText text={o.description} option />
									</span>
								)}
							</span>
							<OptionMedia media={media} className="py-1" />
						</span>
					</li>
				);
			})}
		</ul>
	);
}

/** 提问卡的原问题、当时的全部选项与主人的回答；选项取自对话里的 `ask_owner` 调用，记录没加载到时只列选中的。 */
function QuestionResult({ id, q }: { id: string; q: OrynQuestion }): ReactNode {
	const ctx = useTranscriptContext();
	const entries = useThread(ctx.threadId, (s) => s.entries);
	const options = useMemo(
		() => askedOptions(entries, id) ?? q.selected.map((label) => ({ label })),
		[entries, id, q.selected],
	);
	return (
		<AskScope
			threadId={ctx.threadId}
			text={JSON.stringify([q.question, options])}
			libraryOnly
			readOnly={ctx.readOnly}
			openArtifact={ctx.openArtifact}
		>
			<div
				data-testid="question-result"
				className="flex min-w-0 flex-col gap-1.5 break-words text-sm"
			>
				<AskProse text={q.question} />
				{options.length > 0 && <AskedOptions options={options} q={q} />}
				{q.text && (
					<div className="whitespace-pre-wrap font-medium text-fg">
						{q.text}
					</div>
				)}
			</div>
		</AskScope>
	);
}

/** 想了多久：块上记的最准；没有时在途消息用起止时刻，入库的读回构建器记下的时长。 */
function thoughtMsOf(
	block: JsonRecord,
	message: JsonRecord,
	at: number,
	span: ThinkingSpan | undefined,
): number | undefined {
	if (typeof block.duration === "number") return block.duration;
	if (span?.end !== undefined) return span.end - span.start;
	const key = thinkingDurationKey(message, at);
	return key ? readThinkingDuration(key) : undefined;
}

/**
 * 进度更新（Anthropic `thinking.display: "updates"`）：模型在工具调用之间写给用户的进展，
 * 不是推理，所以常显为一行进度、不折叠；与思考块同为过程行，字号与颜色同级。
 */
const ProgressUpdate = memo(function ProgressUpdate({
	text,
	streaming,
}: {
	text: string;
	streaming: boolean;
}) {
	const { t } = useTranslation();
	const shown = useSmoothText(text, streaming);
	return (
		<div
			className="flex min-w-0 items-start gap-2 text-[12.5px] text-muted"
			data-progress-update=""
		>
			<Icon
				name="footprints"
				size={14}
				className="mt-[5px] shrink-0 text-faint"
			/>
			<span className="sr-only">{t("transcript.progressUpdate")}</span>
			<div className="min-w-0 flex-1 break-words py-0.5 [&_.md]:text-[12.5px]! [&_.md]:leading-relaxed!">
				<Markdown text={shown} streaming={streaming} />
			</div>
		</div>
	);
});

export function toolResultLike(raw: unknown): ToolResultLike | undefined {
	if (!isRecord(raw)) return undefined;
	return {
		content: Array.isArray(raw.content)
			? (raw.content as ToolResultLike["content"])
			: [],
		details: raw.details,
		isError: raw.isError === true,
		providerMetadata: raw.providerMetadata,
	};
}

const NO_VIEW_ANSWERS: ReadonlyMap<string, ViewAnswer> = new Map();

/**
 * 视图调用（M33）的 `ViewHost`：转录推导出的作答叠加仍有效的在途作答、挂起状态、提交与帧。转录接管了的、
 * 以及阻塞作答没送到（调用已结束、结果里没有它）的在途记录在这里清掉（规则见 view-inflight.ts）。
 * 非视图调用为 undefined（钩子照常调用，选择器对它们恒为假）。
 */
function useViewHost(
	ctx: TranscriptContextValue,
	toolCallId: string,
	isView: boolean,
	ended: boolean,
): ViewHost | undefined {
	const inFlight = useViewInFlight(ctx.threadId, toolCallId);
	const awaiting = useThread(
		ctx.threadId,
		(s) => isView && viewAwaitOf(s, toolCallId) !== undefined,
	);
	const known = ctx.view?.answers.get(toolCallId);
	const submit = ctx.view?.submit;
	const openFrame = ctx.view?.openFrame;
	const compose = ctx.view?.compose;
	const { live, stale } = useMemo(
		() => partitionViewInFlight(inFlight, known, ended),
		[inFlight, known, ended],
	);
	useEffect(() => {
		for (const block of stale)
			clearViewInFlight(ctx.threadId, toolCallId, block);
	}, [stale, ctx.threadId, toolCallId]);
	return useMemo(() => {
		if (!isView) return undefined;
		const answers: ReadonlyMap<string, ViewAnswer> =
			live.length > 0
				? new Map([...live, ...(known ?? [])])
				: (known ?? NO_VIEW_ANSWERS);
		return {
			answers: () => answers,
			awaiting: () => awaiting,
			submit,
			openFrame,
			compose,
		};
	}, [isView, live, known, awaiting, submit, openFrame, compose]);
}

/**
 * 帧上没有开始时刻（Oryn 重启期间开始、恢复后才补来）时，退回对话里那条消息的时刻：消息写完就开始执行。
 * 一条消息里有几个调用时后面的可能在排队，说不准从哪一刻算起，不给。
 */
function soleCallAt(
	s: ThreadViewState,
	toolCallId: string,
): number | undefined {
	for (let i = s.entries.length - 1; i >= 0; i--) {
		const e = s.entries[i];
		const message = e?.type === "message" ? e.payload.message : undefined;
		if (!isRecord(message) || !Array.isArray(message.content)) continue;
		const calls = message.content.filter(
			(b) => isRecord(b) && b.type === "toolCall",
		);
		if (calls.some((b) => b.id === toolCallId))
			return calls.length === 1 ? (e?.ts ?? undefined) : undefined;
	}
	return undefined;
}

/** 结果落盘的时刻减去调用发出的时刻。 */
function tookOf(result: unknown, from: number | undefined): number | undefined {
	const at = isRecord(result) ? result.timestamp : undefined;
	return typeof at === "number" && from !== undefined && at > from
		? at - from
		: undefined;
}

/** 这次调用正停着等主人：批准，或回答。 */
function useWaitingOn(
	threadId: string,
	callId: string,
	running: boolean,
): "approval" | "answer" | null {
	return useThread(threadId, (s) => {
		const req = running && s.pendingUi.find((r) => callIdOf(r) === callId);
		if (!req) return null;
		return req.method === "ask" ||
			req.method === "askDialog" ||
			req.method === "form"
			? "answer"
			: "approval";
	});
}

/** 工具卡片：调用参数来自 toolCall 块（或实时帧），结果来自 toolResult 条目（或 tool_execution_end）。 */
export const ToolCard = memo(function ToolCard({
	toolCallId,
	name,
	args,
	intent,
	streamingArgs,
	calledAt,
}: {
	/** 这批调用发出的时刻 */
	calledAt?: number;
	toolCallId: string;
	name: string;
	args?: unknown;
	intent?: string;
	streamingArgs?: boolean;
}): ReactNode {
	const { t } = useTranslation();
	const ctx = useTranscriptContext();
	const cwd = useThread(ctx.threadId, (s) => s.thread?.cwd);
	const inCoordinator = useThread(ctx.threadId, (s) =>
		s.thread ? isCoordinatorThread(s.thread) : false,
	);
	const liveFromStore = useThread(ctx.threadId, (s) =>
		ctx.readOnly || ctx.subSession ? undefined : s.liveTools[toolCallId],
	);
	// Rewind 模式 Ctrl+O 可批量展开
	const expand = useToolsExpand();
	const live = liveFromStore ?? ctx.liveTools?.[toolCallId];
	const sheet = useContext(OnSheet);
	const entryResult = ctx.toolResults.get(toolCallId);
	const toolName = live?.toolName ?? name;
	// 转入后台的调用：结果是转入那一刻的快照，跟着任务返回后推来的帧走（只限卡片跟帧的工具，见 withJobFrame）
	const result = useMemo(() => {
		const base = entryResult ?? (live?.ended ? live.result : undefined);
		return toolResultLike(
			isRecord(base) ? withJobFrame(toolName, base, live?.jobFrame) : base,
		);
	}, [entryResult, live?.ended, live?.result, live?.jobFrame, toolName]);
	const running =
		!result && (Boolean(live && !live.ended) || streamingArgs === true);
	const waiting = useWaitingOn(
		ctx.threadId,
		toolCallId,
		running && !ctx.subSession && !ctx.readOnly,
	);
	const startedAt = useThread(
		ctx.threadId,
		(s) =>
			live?.startedAt ??
			(live && running && !ctx.readOnly && !ctx.subSession
				? soleCallAt(s, toolCallId)
				: undefined),
	);
	const partialResult = useMemo(
		() =>
			live && !live.ended ? toolResultLike(live.partialResult) : undefined,
		[live],
	);
	const partial = resultTextOf(partialResult);
	const toolArgs = args ?? live?.args;
	const view = useViewHost(
		ctx,
		toolCallId,
		toolName === VIEW_TOOL_UI || toolName === VIEW_TOOL_HTML,
		result !== undefined,
	);
	const cardRef = useRef<HTMLDivElement | null>(null);
	const ctxRef = useContextTarget<HTMLDivElement>({
		items: (req) => {
			const subject = toolSubject(toolName, toolArgs);
			const output = sheet?.output ?? resultTextOf(result);
			const items: MenuItem[] = [];
			if (subject)
				items.push({
					key: "copySubject",
					icon: "copy",
					label:
						subject.kind === "command"
							? t("contextMenu.copyCommand")
							: t("contextMenu.copyPath"),
					onSelect: () => void copyWithToast(subject.text),
				});
			if (output)
				items.push({
					key: "copyOutput",
					icon: "copy",
					label: t("contextMenu.copyOutput"),
					onSelect: () => void copyWithToast(output),
				});
			const abs =
				subject?.kind !== "path"
					? null
					: subject.text.startsWith("/")
						? subject.text
						: cwd
							? joinPath(cwd, subject.text)
							: null;
			// 协调对话没有文件面板
			if (abs && req.askThreadId && !inCoordinator)
				items.push({
					key: "openFile",
					icon: "folderOpen",
					label: t("contextMenu.openInFiles"),
					onSelect: () => uiStore.getState().openFile(ctx.threadId, abs),
				});
			const threadId = req.askThreadId;
			const el = cardRef.current;
			if (threadId && el) {
				const busy = sideAskBusy(threadId);
				// 纸片外面那层不占位置，量里面那张
				const box = el.getBoundingClientRect();
				const r =
					box.width > 0
						? box
						: (el.firstElementChild?.getBoundingClientRect() ?? box);
				const entryId =
					el.closest<HTMLElement>("[data-from]")?.dataset.from ||
					el.closest("[data-index]")?.getAttribute("data-entry-id") ||
					undefined;
				items.push({
					key: "explain",
					icon: "sparkle",
					label: t("contextMenu.explainTool"),
					disabled: busy,
					title: busy ? t("sideAsk.busy") : undefined,
					onSelect: () =>
						void runSideAsk(
							{ kind: "tool" },
							{
								threadId,
								text: subject
									? `${toolName}: ${subject.text}`
									: `${toolName}: ${JSON.stringify(toolArgs ?? {}).slice(0, 300)}`,
								before: "",
								after: "",
								source: {
									kind: "tool",
									toolName,
									...locateEntry(ctx.threadId, entryId),
									spans: false,
								},
								anchor: {
									left: r.left,
									top: r.top,
									right: r.right,
									bottom: r.bottom,
								},
							},
						),
				});
			}
			return items.length ? [{ key: "tool", items }] : null;
		},
	});
	const setRootRef = useCallback(
		(el: HTMLDivElement | null) => {
			cardRef.current = el;
			ctxRef(el);
		},
		[ctxRef],
	);
	const mergedResult = useMemo(
		() =>
			result
				? result.isError === (result.isError || live?.isError)
					? result
					: { ...result, isError: result.isError || live?.isError }
				: undefined,
		[result, live?.isError],
	);
	const traceInfo = ctx.sessionFiles?.spotlight?.get(toolCallId);
	const file =
		ctx.sessionFiles?.byTool.get(toolCallId) ?? ctx.sessionFiles?.main;
	// 新条目持续到达时 sessionFiles 会变，但打开的详情不应反复下载原文。
	const readSpotlight = useCallback(
		(url: string, signal: AbortSignal, commandIndex?: number) =>
			readSpotlightText(
				ctx.threadId,
				traceInfo?.seq,
				file,
				result?.details,
				url,
				signal,
				toolName,
				commandIndex,
			),
		[ctx.threadId, traceInfo?.seq, file, result?.details, toolName],
	);
	const assets = useAssetUrls();
	const embeds = ctx.toolEmbeds?.get(toolCallId);
	const snapshotUrl = useCallback(
		(path: string) => {
			const e = embeds?.find((x) => x.target === path);
			return e ? assets.blob(e.sha256) : null;
		},
		[embeds, assets],
	);
	const askRecord = useCallback<NonNullable<ToolRenderHost["askRecord"]>>(
		(html, answered) => (
			<AskRecord
				threadId={ctx.threadId}
				toolCallId={toolCallId}
				html={html}
				answered={answered}
				openArtifact={ctx.openArtifact}
			/>
		),
		[ctx.threadId, toolCallId, ctx.openArtifact],
	);
	const host = useMemo(
		() =>
			// 只读（分享页）不提供子 agent 转录查看；头像在分享页只用公开身份（见 AgentAvatar）
			ctx.readOnly
				? { AgentAvatar, view, snapshotUrl }
				: {
						// 完整的提问会加载里面的图片；分享页仍只列题目与选项
						askRecord,
						snapshotUrl,
						hasAgent: () => true,
						openAgent: (id: string) => ctx.openSubagent(id),
						// artifact 卡片（线程页开右面板，协调对话开整页）；只读的分享页不给，卡片不可点
						openArtifact: ctx.openArtifact,
						// desktop_record 没有存档的录像：线程 orb 上的文件；只读的分享页不给
						orbFileUrl: (path: string) => threadOrbFileUrl(ctx.threadId, path),
						orbVideoPreviewUrl: (url: string) =>
							threadVideoPreviewUrl(ctx.threadId, url),
						readSpotlight,
						// read 交给模型的音视频留在会话的 local:// 里：按这条结果所属的会话文件解析（在途结果用最新的主会话文件）
						localPath: (url: string) => localUrlPath(ctx.threadId, file, url),
						openOrbFile: (path: string) =>
							uiStore.getState().openFile(ctx.threadId, path),
						draftReply: (text: string) => {
							const draft = getComposerDraft(ctx.threadId).text;
							setComposerText(
								ctx.threadId,
								draft.trim() ? `${draft}\n${text}` : text,
							);
						},
						// computer_record 的录像：存进助手文件库的那份；只读的分享页不给，卡片只显示电脑上的路径
						libraryFileUrl: (id: string) => assistantFileContentUrl(id),
						AgentAvatar,
						AgentElapsed,
						AgentContext: SubagentModelContext,
						view,
					},
		[
			ctx.readOnly,
			ctx.openSubagent,
			ctx.openArtifact,
			ctx.threadId,
			file,
			readSpotlight,
			snapshotUrl,
			askRecord,
			view,
		],
	);
	const work = useMemo(
		() => mediaWorkOf(toolName, toolArgs, mergedResult),
		[toolName, toolArgs, mergedResult],
	);
	// 录好的录屏是回复的一部分：直接放录像卡片，不套工具卡
	const recordings =
		work?.kind === "recording"
			? work.recordings.map(({ Result, ...props }, i) => (
					// biome-ignore lint/suspicious/noArrayIndexKey: 结果定稿后脚本里的命令不增减、不换位
					<Result key={i} {...props} host={host} />
				))
			: null;
	if (work?.kind === "recording" && !work.script) return recordings;
	const cardView: ToolViewProps = {
		rootRef: setRootRef,
		name: toolName,
		args: toolArgs,
		// 视图（直出）另要这几项：规格来源与调用状态（C10）
		toolCallId,
		streaming: streamingArgs === true,
		started: live !== undefined,
		liveArgs: live?.args,
		result: mergedResult,
		running,
		// 没有结果、也不在跑，后面已有 agent 崩溃提示：调用被崩溃打断（orbd 没补上结果时的兜底）
		interrupted:
			!result && !running && ctx.interruptedTools?.has(toolCallId) === true,
		// 生成的媒体是成果，回合结束后也直接显示
		defaultOpen: expand.expanded || work?.kind === "inline",
		tookMs: tookOf(entryResult, calledAt),
		waiting,
		expandEpoch: expand.epoch,
		intent: intent ?? live?.intent,
		partial,
		partialResult,
		startedAt,
		host,
	};
	// 转入后台的调用：卡片跟着任务的实时状态走（头部标记、最近输出、任务入口）
	const toolCard =
		!ctx.subSession && asyncFrameOf(result?.details) ? (
			<BackgroundToolView
				threadId={ctx.threadId}
				toolCallId={toolCallId}
				openable={!ctx.readOnly}
				view={cardView}
			/>
		) : (
			<ToolView {...cardView} />
		);
	// 脚本里录的屏：脚本仍是收起的工具卡，录像卡片跟在后面
	const card = recordings ? (
		<>
			{toolCard}
			{recordings}
		</>
	) : (
		toolCard
	);
	const record = !ctx.readOnly && result ? traceInfo : undefined;
	const usage = record?.shape;
	const find = record?.find;
	if (!usage?.failures && !find) return card;
	return (
		<>
			{card}
			<div className="ml-7 break-words text-muted text-xs">
				{find && (
					<span>
						{t("notice.spotlightFind", {
							method: find.ranked
								? "Spotlight"
								: find.failed
									? t("notice.spotlightFallback")
									: "Judge",
							read: find.read,
							candidates: find.candidates,
						})}
					</span>
				)}
				{usage && usage.failures > 0 && (
					<div className="text-warn">
						{t("notice.spotlightFailures", {
							failed: usage.failures,
							total: usage.calls,
						})}
						{usage.causes.length > 0 && ` (${usage.causes.join(", ")})`}
					</div>
				)}
			</div>
		</>
	);
});

/** 一个回合（两条用户消息之间）的累计用量：各条助手消息的读数相加。模型名在回合顶部的头像行里。 */
export interface TurnUsage {
	hasUsage: boolean;
	input: number;
	output: number;
	cacheRead: number;
	cost: number;
	/** 各条消息 `duration` 之和；没有任何一条带耗时时为 null。 */
	duration: number | null;
	/** 回合内的助手消息；「复制」时才从中拼出正文。 */
	messages: readonly JsonRecord[];
}

export function summarizeTurn(messages: readonly JsonRecord[]): TurnUsage {
	const n = (v: unknown) => (typeof v === "number" ? v : 0);
	const sum: TurnUsage = {
		hasUsage: false,
		input: 0,
		output: 0,
		cacheRead: 0,
		cost: 0,
		duration: null,
		messages,
	};
	for (const m of messages) {
		if (isRecord(m.usage)) {
			sum.hasUsage = true;
			sum.input += n(m.usage.input);
			sum.output += n(m.usage.output);
			sum.cacheRead += n(m.usage.cacheRead);
			if (isRecord(m.usage.cost)) sum.cost += n(m.usage.cost.total);
		}
		if (typeof m.duration === "number")
			sum.duration = (sum.duration ?? 0) + m.duration;
	}
	return sum;
}

/** 回合里每段说完的答复（段间空一行），供回合脚注的「复制」；途中的说明不带。 */
function turnText({ messages }: TurnUsage): string {
	return turnAnswers(messages)
		.map(({ index }) => textOfContent(messages[index]?.content))
		.join("\n\n");
}

/** 回合脚注里的单个读数胶囊。 */
const META_CHIP =
	"inline-flex h-6 shrink-0 items-center gap-1 whitespace-nowrap rounded-md border border-border px-1.5 tabular-nums [&_svg]:text-faint";

/** 最新回复下常显的操作按钮（复制 / 重新生成）：窄屏只留图标。 */
const LATEST_ACTION =
	"inline-flex h-6 shrink-0 items-center gap-1 whitespace-nowrap rounded-md px-1.5 text-muted hover:bg-inset hover:text-fg disabled:opacity-50 [&_svg]:text-faint";

/**
 * 回合脚注：整回合的累计用量（每项一个细描边胶囊）+ 消息操作；只挂在回合最后一条助手消息下。
 * 始终单行：按自身宽度（容器查询）先藏缓存、再藏耗时。模型名不在这里重复（见回合顶部的头像行）。
 * 线程里最新的已结束回合（`latest`）另常显「复制 / 重新生成」：出错的回合重试，其余回到该回合的用户消息之前重发。
 */
function TurnMeta({
	turn,
	entryId,
	latest,
}: {
	turn: TurnUsage;
	entryId?: string;
	latest?: LatestTurn;
}) {
	const { t } = useTranslation();
	const ctx = useTranscriptContext();
	const turnMenu = useContext(TurnMenuContext);
	const extra =
		turnMenu && entryId && !ctx.readOnly
			? turnMenu({
					entryId,
					messages: turn.messages,
					toolResults: ctx.toolResults,
				})
			: undefined;
	const [regenerating, setRegenerating] = useState(false);
	const canRegenerate =
		latest !== undefined && (latest.failed || latest.userEntryId !== undefined);
	const regenerate = () => {
		if (!latest || regenerating) return;
		setRegenerating(true);
		regenerateTurn(ctx.threadId, latest)
			.catch((e: unknown) =>
				showToast({ tone: "err", text: describeError(e, t) }),
			)
			.finally(() => setRegenerating(false));
	};
	return (
		<div className="@container mt-2">
			<div className="flex min-w-0 flex-nowrap items-center gap-1.5 text-2xs text-muted">
				{turn.hasUsage && (
					<>
						<span className={META_CHIP}>
							<Stat icon="send" label={t("stat.input")}>
								{formatTokens(turn.input)}
							</Stat>
						</span>
						<span className={META_CHIP}>
							<Stat icon="arrowDown" label={t("stat.output")}>
								{formatTokens(turn.output)}
							</Stat>
						</span>
						{turn.cacheRead > 0 && (
							<span className={`${META_CHIP} @max-md:hidden`}>
								<Stat icon="database" label={t("stat.cache")}>
									{formatTokens(turn.cacheRead)}
								</Stat>
							</span>
						)}
						{turn.cost > 0 && (
							// 成本不配图标：formatCost 自带 $（与输入坞页脚同一写法），再加货币图标会读成「$ $0.18」
							<span className={META_CHIP} title={t("stat.cost")}>
								<span className="sr-only">{t("stat.cost")}</span>
								{formatCost(turn.cost)}
							</span>
						)}
					</>
				)}
				{turn.duration !== null && (
					<span className={`${META_CHIP} @max-sm:hidden`}>
						{/* 只是模型生成的时间；整轮用了多久（含工具）看回合顶上的「已工作」 */}
						<Stat icon="timer" label={t("stat.modelTimeHint")}>
							{t("stat.modelTime", { d: formatDuration(turn.duration) })}
						</Stat>
					</span>
				)}
				<span className="flex-1" />
				{latest && (
					<button
						type="button"
						className={LATEST_ACTION}
						onClick={() => void copyWithToast(turnText(turn))}
						title={t("transcript.copyReply")}
						data-testid="latest-copy"
					>
						<Icon name="copy" size={13} />
						<span className="@max-md:sr-only">{t("transcript.copyReply")}</span>
					</button>
				)}
				{latest?.userEntryId && !ctx.readOnly && (
					<AnswerVersions
						threadId={ctx.threadId}
						userEntryId={latest.userEntryId}
					/>
				)}
				{latest && !ctx.readOnly && (
					<ReviewNow threadId={ctx.threadId} className={LATEST_ACTION} />
				)}
				{canRegenerate && (
					<button
						type="button"
						className={LATEST_ACTION}
						onClick={regenerate}
						disabled={regenerating}
						title={
							latest?.failed
								? t("transcript.regenerateRetryHint")
								: t("transcript.regenerateHint")
						}
						data-testid="latest-regenerate"
					>
						<Icon
							name="refresh"
							size={13}
							className={regenerating ? "motion-safe:animate-spin" : undefined}
						/>
						<span className="@max-md:sr-only">
							{t("transcript.regenerate")}
						</span>
					</button>
				)}
				<MessageMenu
					entryId={entryId}
					copyText={() => turnText(turn)}
					extra={extra}
				/>
			</div>
		</div>
	);
}

/**
 * 转录的纵向节奏：连着的步骤之间没有空，靠连线接成一组；正文与步骤之间、以及正文段与正文段之间 `GAP_FLOW`。
 * 消息内的块与虚拟列表的相邻行（Transcript 按行首行尾的块类型给行加上边距）用同一套规则。
 */
export const GAP_PROC = 0;
export const GAP_FLOW = 10;

/** 块在节奏里的类别：过程行或正文。 */
export type FlowKind = "proc" | "prose";

export function flowGap(prev: FlowKind, next: FlowKind): number {
	return prev === "proc" && next === "proc" ? GAP_PROC : GAP_FLOW;
}

/** 助手消息内容块的节奏类别；不渲染的块返回 null（与 AssistantMessage 的渲染条件一致）。 */
function blockKind(b: unknown): FlowKind | null {
	if (!isRecord(b)) return null;
	switch (b.type) {
		case "text":
			return typeof b.text === "string" && b.text ? "prose" : null;
		case "thinking":
			if (typeof b.thinking !== "string" || !b.thinking) return null;
			// narration 按正文渲染（见 presentNarrationAsAnswer），同时是进度更新的仍是过程行
			return isNarration(b) ? "prose" : "proc";
		case "redactedThinking":
		case "toolCall":
			return "proc";
		case "image":
			return "prose";
		default:
			return null;
	}
}

/** 助手消息首尾两块的节奏类别（Transcript 用来定相邻行的间距）。 */
export function assistantEdges(
	message: JsonRecord,
	live: boolean,
	hasFooter: boolean,
): [FlowKind, FlowKind] {
	const content = Array.isArray(message.content) ? message.content : [];
	// 只从两端找第一个会渲染的块：流式时每个增量都要重算全部行的间距，不能逐块遍历
	let head: FlowKind | null = null;
	for (let i = 0; i < content.length && head === null; i++)
		head = blockKind(content[i]);
	let tail: FlowKind | null = null;
	for (let i = content.length - 1; i >= 0 && tail === null; i--)
		tail = blockKind(content[i]);
	const stop = message.stopReason;
	const silentAbort = stop === "aborted" && isSilentAbortMessage(message);
	// 停止提示与回合脚注都是正文层的块；Core 静默中止不渲染提示
	const tailProse =
		hasFooter || stop === "error" || (stop === "aborted" && !silentAbort);
	const last = tailProse ? "prose" : (tail ?? "prose");
	return [head ?? "prose", live && head === null ? "prose" : last];
}

/**
 * 助手正文：显示长度平滑追上到达的文字（见 smooth-text.ts），结束后整段。
 * 正文里的 ```draft-email / draft-message / draft-doc 围栏切出来渲染成写作块；没有写作块时与普通 Markdown 完全相同。
 * 内嵌与引用（M51，`components/embeds`）：给 Markdown 注入本线程的能力——该条目的快照（`Entry.embeds`）、
 * 之前用户消息的原子、会话工作目录、只读标志（分享页不活读、不解析控制面对象）。流式中还在长的段不挂卡片与媒体。
 */
export const AssistantText = memo(function AssistantText({
	text,
	streaming,
	entryId,
	embedEntryId,
	contentIndex,
	at,
}: {
	text: string;
	streaming: boolean;
	entryId?: string;
	embedEntryId?: string;
	/** 正文块在助手消息 `content[]` 里的下标（写作块键的前半段） */
	contentIndex: number;
	/** 所在回复的时间（毫秒）：正文里的任务提及按它定到那时已启动的那次运行 */
	at?: number;
}): ReactNode {
	const ctx = useTranscriptContext();
	const entries = useThread(ctx.threadId, (s) => s.entries);
	const threadCwd = useThread(ctx.threadId, (s) => s.thread?.cwd);
	const shown = useSmoothText(text, streaming);
	const mentions = useFleetMentions(shown, streaming, at);
	const embeds = useMarkdownEmbeds({
		entries,
		entryId: embedEntryId ?? entryId,
		snapshotOnly: embedEntryId !== undefined,
		libraryOnly: ctx.spaceReply === true,
		text,
		threadId: ctx.threadId,
		threadCwd,
		readOnly: ctx.readOnly === true,
		passive: ctx.passive,
		openArtifact: ctx.openArtifact,
		openFile: ctx.openFile,
	});
	const segs = useMemo(() => splitDrafts(shown), [shown]);
	if (!segs.some((s) => s.type === "draft"))
		return (
			<Markdown
				text={shown}
				streaming={streaming}
				mentions={mentions}
				embeds={embeds}
			/>
		);
	return (
		<>
			{segs.map((s, k) =>
				s.type === "markdown" ? (
					<Markdown
						// biome-ignore lint/suspicious/noArrayIndexKey: 段落按正文顺序切分，流式中只在末尾追加
						key={`m${k}`}
						text={s.text}
						streaming={streaming && k === segs.length - 1}
						mentions={mentions}
						embeds={embeds}
					/>
				) : (
					<div key={`d${s.ordinal}`} className="my-3 first:mt-0 last:mb-0">
						<WritingBlock
							entryId={entryId}
							blockKey={`${contentIndex}.${s.ordinal}`}
							kind={s.kind}
							attrs={s.attrs}
							body={s.body}
							composing={streaming && !s.closed}
						/>
					</div>
				),
			)}
		</>
	);
});

type NoteKind = "say" | "think" | "step";
interface NoteMeta {
	kind: NoteKind;
	/** 一段思考 */
	thought?: ThoughtPart;
	/** 读文件的调用：连着的叠成一堆 */
	read?: Omit<ReadCall, "full">;
}

/** 读的是哪个文件，不管要了哪几行 */
const fileOf = (args: unknown): string =>
	isRecord(args) ? String(args.path ?? "").replace(/:[\d,+:raw-]+$/, "") : "";

/**
 * 话单独放；连着的步骤一组，思考单独占一行。
 * 一叠文件之间想过的不拆开这一叠：按先后并成一行，放在它上面。
 * 没公开的没有内容可看，同一段步骤里的并成一行，放在第一次想的地方；说话前想的算到后面那一段。
 */
function layNote(
	blocks: ReactNode[],
	kinds: NoteMeta[],
	/** 批量展开时不叠：每次读取各是一张开着的卡 */
	piles: boolean,
): ReactNode[] {
	const out: ReactNode[] = [];
	let group: (ReactNode | ThoughtPart[])[] = [];
	/** 这一段里没公开的 */
	let hidden: ThoughtPart[] | null = null;
	const thought = (at: number, parts: readonly ThoughtPart[]) => (
		<Thought key={`t${at}`} parts={parts} />
	);
	const flush = () => {
		const only = group.length === 1 && group[0] === hidden;
		if (group.length === 0 || only) return;
		const nodes = group.map((g, i) =>
			Array.isArray(g) ? thought(-1 - i, g) : g,
		);
		out.push(
			<div
				key={`g${out.length}`}
				className="nt-group"
				data-lead={out.length === 0 ? "" : undefined}
			>
				{nodes}
			</div>,
		);
		group = [];
		hidden = null;
	};
	const think = (at: number, parts: ThoughtPart[]) => {
		const seen = parts.filter((p) => !p.hidden);
		const gone = parts.filter((p) => p.hidden);
		if (gone.length > 0) {
			if (!hidden) {
				hidden = [];
				group.push(hidden);
			}
			hidden.push(...gone);
		}
		if (seen.length > 0) group.push(thought(at, seen));
	};
	for (let i = 0; i < blocks.length; i++) {
		const kind = kinds[i]?.kind;
		if (kind === "say") {
			flush();
			out.push(blocks[i]);
			continue;
		}
		const reads: ReadCall[] = [];
		const between: ThoughtPart[] = [];
		let waiting: ThoughtPart[] = [];
		let end = i;
		for (let at = i; at < blocks.length; at++) {
			const m = kinds[at];
			if (m?.thought) {
				waiting.push(m.thought);
				continue;
			}
			if (!m?.read) break;
			reads.push({ ...m.read, full: blocks[at] });
			between.push(...waiting);
			waiting = [];
			end = at;
		}
		// 一两条查看命令就是一两句话，三条起才成堆；夹着读文件的照样成堆
		// 只读了一个文件：和别的步骤一样占一行，不摆纸
		const one = reads.every(
			(r) => !r.run && fileOf(r.args) === fileOf(reads[0]?.args),
		);
		if (piles && !one && (reads.length > 2 || reads.some((r) => !r.run))) {
			think(i, between);
			group.push(<ReadStack key={`r${reads[0]?.id}`} calls={reads} />);
			i = end;
			continue;
		}
		if (kind === "think") {
			const parts: ThoughtPart[] = [];
			const from = i;
			for (; kinds[i]?.thought; i++)
				parts.push(kinds[i]?.thought as ThoughtPart);
			i--;
			think(from, parts);
			continue;
		}
		const block = blocks[i];
		group.push(
			<div key={isValidElement(block) ? block.key : i} className="nt-item">
				{block}
			</div>,
		);
	}
	flush();
	// 说完就结束了，后面没有步骤可并：放在话的前面
	if (hidden)
		out.unshift(
			<div key="gh" className="nt-group" data-lead="">
				{thought(-1, hidden)}
			</div>,
		);
	return out;
}

/**
 * 助手消息的一个内容块。流式中新出现的块（思考、正文、工具卡）挂载时淡入上移（`.tx-enter`）；
 * 是否入场在挂载时定下，之后的重渲染不会重播或打断它。
 */
function FlowBlock({
	enter,
	className,
	...rest
}: ComponentProps<"div"> & { enter: boolean }): ReactNode {
	const armed = useContext(EnterArmedContext);
	const [entering] = useState(enter && armed);
	const cls = [className, entering ? "tx-enter" : ""].filter(Boolean).join(" ");
	return <div {...rest} className={cls || undefined} />;
}

/** 等待 agent 首个可见输出时的占位：三个依次跃动的点（待回复的回合头下、空的流式助手消息里）。 */
export function TypingDots(): ReactNode {
	const { t } = useTranslation();
	return (
		<div
			role="status"
			aria-label={t("thread.working")}
			data-testid="typing-dots"
			className="flex h-6 items-center gap-1 text-faint"
		>
			{[0, 1, 2].map((i) => (
				<span
					key={i}
					aria-hidden
					className="typing-dot h-1.5 w-1.5 rounded-full bg-current"
					style={{ animationDelay: `${i * 160}ms` }}
				/>
			))}
		</div>
	);
}

/**
 * 回合中间的助手消息自己的操作菜单：带底色描边，只在悬停 / 聚焦时显现——左侧不再留头像列，菜单不占正文宽度。
 * 指着哪一步就放进哪一步，在读数左边，不压住字；指着说的话时浮在右上角。槽位只管定位，底色描边画在按钮上随它显隐。
 */
const STEP_SLOT =
	"absolute z-10 top-[var(--float-y,-12px)] right-[var(--float-x,0px)]";
/** 指着的那一步是从哪条消息并过来的；这一行自己的没有标，纸堆里标成空的 */
const fromOf = (at: Element): string | undefined =>
	(
		at.closest<HTMLElement>("[data-from]") ??
		at.closest(".nt-item")?.querySelector<HTMLElement>("[data-from]")
	)?.dataset.from || undefined;
const followStep = (box: HTMLElement, at: Element) => {
	if (at.closest(".group\\/mm")) return;
	const item = at.closest<HTMLElement>(".nt-item");
	for (const x of box.querySelectorAll("[data-hot]"))
		if (x !== item) x.removeAttribute("data-hot");
	const row = item?.querySelector<HTMLElement>(".sp-head");
	if (!item || !row) {
		box.style.removeProperty("--float-y");
		box.style.removeProperty("--float-x");
		return;
	}
	const from = box.getBoundingClientRect();
	const y = row.getBoundingClientRect().top - from.top;
	const read = row.querySelector<HTMLElement>(".sp-read");
	const edge =
		read && read.offsetWidth > 0
			? read.getBoundingClientRect().left
			: from.right - 20;
	box.style.setProperty("--float-y", `${y + row.offsetHeight / 2 - 12}px`);
	box.style.setProperty("--float-x", `${from.right - edge + 8}px`);
	item.dataset.hot = "";
};
const leaveStep = (e: React.PointerEvent<HTMLDivElement>) => {
	for (const x of e.currentTarget.querySelectorAll("[data-hot]"))
		x.removeAttribute("data-hot");
};
const FLOAT_CHROME = "border border-border bg-panel shadow-xs";

function AssistantMessage({
	message,
	entryId,
	live,
	turn,
	endedBlocks,
	thinkingClock,
	reacts,
	latest,
	retry,
	held,
	dropped,
	tail,
}: {
	message: JsonRecord;
	entryId?: string;
	live: boolean;
	turn?: TurnUsage;
	endedBlocks?: readonly number[];
	thinkingClock?: Readonly<Record<number, ThinkingSpan>>;
	/** 线程里最新的已结束回合：脚注常显「复制 / 重新生成」。 */
	latest?: LatestTurn;
	/** 回应一条用户消息的回复：第一个正文块开头的 Emoji 已挂到那条消息上，不进正文。 */
	reacts?: boolean;
	retry?: ModelRetry;
	held?: Held;
	dropped?: Recovery;
	tail?: TurnTail;
}) {
	const { t } = useTranslation();
	const ctx = useTranscriptContext();
	const content = presentNarrationAsAnswer(
		Array.isArray(message.content) ? message.content : [],
	);
	const lastIdx = content.length - 1;
	const stop =
		typeof message.stopReason === "string" ? message.stopReason : undefined;
	const error =
		typeof message.errorMessage === "string" ? message.errorMessage : undefined;
	const at =
		typeof message.timestamp === "number" ? message.timestamp : undefined;
	// 回合末尾的消息由脚注承载整回合菜单；其余已结束的消息各自带一个菜单
	const ownMenu = !live && !turn;
	const expand = useToolsExpand();
	/** 菜单跟着指的那一步：并过来的步骤操作它自己那条消息 */
	const [aimed, setAimed] = useState<string>();
	const TailSlot = useContext(TurnTailContext);
	const ctxRef = useContextTarget<HTMLDivElement>({
		items: (req) => [
			{
				key: "message",
				items: messageMenuItems({
					entryId: fromOf(req.target) ?? entryId,
					copyText: () => textOfContent(content),
					copyLabel: t("contextMenu.copyMessage"),
					quoteText: () => textOfContent(content),
					ctx,
					t,
				}),
			},
		],
	});
	let prev: FlowKind | null = null;
	const blocks: ReactNode[] = [];
	/** 每块是说话、思考还是步骤：连着的步骤放进同一组 */
	const kinds: NoteMeta[] = [];
	let opening = reacts === true;
	content.forEach((raw, i) => {
		let b = raw;
		if (opening && isRecord(raw) && raw.type === "text") {
			// 回应只看第一个正文块；流式中还可能长成 Emoji 的开头先不显示
			opening = false;
			const split = splitReaction(String(raw.text ?? ""));
			if (split.emoji !== undefined) b = { ...raw, text: split.body };
			else if (split.pending && live) b = { ...raw, text: "" };
		}
		const kind = blockKind(b);
		if (kind === null || !isRecord(b)) return;
		const key = `${i}-${String(b.type)}`;
		const from = typeof b.from === "string" ? b.from : undefined;
		// 在途消息的最后一块，且还没收到它的 `*_end`：思考块据此展开 / 合上，正文据此显示光标
		const streaming = live && i === lastIdx && !endedBlocks?.includes(i);
		// 步骤进了同一组，组的上下由样式给；这里只管正文段之间
		const marginTop = prev === "prose" && kind === "prose" ? GAP_FLOW : 0;
		prev = kind;
		let node: ReactNode;
		switch (b.type) {
			case "text":
				node = (
					<AssistantText
						text={String(b.text)}
						streaming={streaming}
						entryId={entryId}
						contentIndex={i}
						at={at}
					/>
				);
				break;
			case "thinking":
				// 思考由 layNote 排：几条并成一行、挂在连线上
				node = isProgressUpdate(b) ? (
					<ProgressUpdate text={String(b.thinking)} streaming={streaming} />
				) : null;
				break;
			case "redactedThinking":
				node = null;
				break;
			case "toolCall":
				node = (
					<ToolCard
						toolCallId={typeof b.id === "string" ? b.id : ""}
						name={typeof b.name === "string" ? b.name : "tool"}
						args={b.arguments}
						intent={typeof b.intent === "string" ? b.intent : undefined}
						streamingArgs={streaming}
						calledAt={
							// 从别的消息并进来的，按它自己那条消息的时间算
							typeof b.calledAt === "number"
								? b.calledAt
								: typeof message.completedAt === "number"
									? message.completedAt
									: undefined
						}
					/>
				);
				break;
			default:
				node = <Images content={[b]} />;
		}
		kinds.push(
			b.type === "toolCall"
				? {
						kind: "step",
						...((b.name === "read" ||
							(b.name === "bash" && looksOnly(b.arguments))) &&
							typeof b.id === "string" && {
								read: {
									id: b.id,
									from,
									run: b.name === "bash",
									args: b.arguments,
									intent:
										isRecord(b.arguments) && typeof b.arguments.i === "string"
											? b.arguments.i
											: undefined,
								},
							}),
					}
				: b.type === "redactedThinking"
					? {
							kind: "think",
							thought: {
								text: "",
								hidden: true,
								tokens: Number(b.tokens) || 0,
								from,
							},
						}
					: b.type === "thinking" && !isProgressUpdate(b) && !isNarration(b)
						? {
								kind: "think",
								thought: {
									text: String(b.thinking ?? ""),
									from,
									streaming,
									ms: thoughtMsOf(b, message, i, thinkingClock?.[i]),
									since: thinkingClock?.[i]?.start,
								},
							}
						: { kind: "say" },
		);
		blocks.push(
			<FlowBlock
				enter={live}
				key={
					b.type === "toolCall" && typeof b.id === "string" && b.id ? b.id : key
				}
				// 助手正文里的表格可伸出正文列（宽度按转录行，见 .md-wide）
				data-block={kind}
				data-from={from}
				data-first={blocks.length === 0 ? "" : undefined}
				className={
					b.type === "text"
						? `md-wide${streaming ? " stream-caret" : ""}`
						: undefined
				}
				data-tool-call-id={
					b.type === "toolCall" && typeof b.id === "string" ? b.id : undefined
				}
				data-tool-name={
					b.type === "toolCall" && typeof b.name === "string"
						? b.name
						: undefined
				}
				style={marginTop ? { marginTop } : undefined}
			>
				{node}
			</FlowBlock>,
		);
	});
	return (
		// 有浮动菜单时，外层可被点按聚焦（不进 Tab 顺序），触屏点正文即显出菜单，点别处收起。
		// data-quote-scope：选区完整落在这一条消息里时可以「引用回复」（见 quote-selection）
		<div
			ref={ctxRef}
			className="group/msg relative outline-none"
			tabIndex={ownMenu ? -1 : undefined}
			data-quote-scope=""
			{...(ownMenu && {
				onPointerOver: (e: React.PointerEvent<HTMLDivElement>) => {
					const at = e.target as Element;
					followStep(e.currentTarget, at);
					// 移到菜单上时还是刚才那一步
					if (!at.closest(".group\\/mm")) setAimed(fromOf(at));
				},
				// 点开、收起会换读数：菜单跟着让开
				onClick: (e: React.MouseEvent<HTMLDivElement>) => {
					const box = e.currentTarget;
					const at = e.target as Element;
					requestAnimationFrame(() => at.isConnected && followStep(box, at));
				},
				onPointerLeave: leaveStep,
			})}
		>
			{ownMenu && (
				<MessageMenu
					entryId={aimed ?? entryId}
					copyText={() => textOfContent(content)}
					touchVisible={false}
					className={STEP_SLOT}
					chrome={FLOAT_CHROME}
				/>
			)}
			{layNote(blocks, kinds, !expand.expanded)}
			{/* 流式中还没有可见块（空 content，或只有空的 text / thinking 块）：接力回合开始时的三点，直到首个可见块 */}
			{live && blocks.length === 0 && <TypingDots />}
			{(stop === "error" ||
				(stop === "aborted" && !isSilentAbortMessage(message))) && (
				<div style={blocks.length > 0 ? { marginTop: GAP_FLOW } : undefined}>
					{stop === "aborted" ? (
						<Callout
							tone="neutral"
							icon="stop"
							actions={
								latest &&
								!ctx.readOnly && <ResumeTurn threadId={ctx.threadId} />
							}
						>
							{t(
								blocks.length > 0
									? "transcript.aborted"
									: "transcript.abortedUnread",
							)}
						</Callout>
					) : retry?.recovered ? (
						<RecoveredErrors errors={retry.errors} />
					) : held || dropped ? (
						<QuietErrors
							icon="alert"
							text={
								held
									? failText(held.recovery, t)
									: t("recovery.fail.tookOver", {
											reason: t("recovery.fail.quota"),
										})
							}
							errors={retry?.errors ?? [error ?? ""]}
						/>
					) : (
						<ModelError
							message={error ?? ""}
							attempts={retry?.errors.length ?? 1}
						/>
					)}
				</div>
			)}
			{!live && tail && entryId && TailSlot && (
				<TailSlot
					entryId={entryId}
					messages={tail.turn.messages}
					state={tail.state}
				/>
			)}
			{/* 在等额度、停下等主人定：这一轮还没收场，不写用量 */}
			{!live && turn && !held && (
				<TurnMeta turn={turn} entryId={entryId} latest={latest} />
			)}
			{!live && stop === "error" && (
				<HeldCard threadId={ctx.threadId} held={held} />
			)}
		</div>
	);
}

/** 中断之后接着做：同在输入框里发一个「.」，由 Core 从停下的地方继续。 */
function ResumeTurn({ threadId }: { threadId: string }): ReactNode {
	const { t } = useTranslation();
	const [busy, setBusy] = useState(false);
	return (
		<Button
			size="sm"
			icon="play"
			busy={busy}
			title={t("transcript.resumeHint")}
			onClick={() => {
				setBusy(true);
				realtime
					.cmd(threadId, { type: "resume" })
					.catch((e: unknown) =>
						showToast({ tone: "err", text: describeError(e, t) }),
					)
					.finally(() => setBusy(false));
			}}
		>
			{t("transcript.resume")}
		</Button>
	);
}

/** 同一条消息的几版回答（重新生成、回到这里改写留下的分支）：「‹ 1/2 ›」在它们之间切换；只有一版时不出现。 */
function AnswerVersions({
	threadId,
	userEntryId,
}: {
	threadId: string;
	userEntryId: string;
}): ReactNode {
	const { t } = useTranslation();
	const entries = useThread(threadId, (s) => s.entries);
	const leaf = useThread(threadId, (s) => s.leafEntryId);
	const [busy, setBusy] = useState(false);
	const versions = useMemo(() => {
		const seq = new Map(entries.map((e) => [e.entryId, e.seq]));
		return siblingBranchesFor(entries, userEntryId, leaf).sort(
			(a, b) => (seq.get(a.rootEntryId) ?? 0) - (seq.get(b.rootEntryId) ?? 0),
		);
	}, [entries, userEntryId, leaf]);
	const at = versions.findIndex((v) => v.isCurrent);
	if (at < 0) return null;
	const step = (delta: -1 | 1) => {
		const to = versions[at + delta];
		return (
			<button
				type="button"
				className={LATEST_ACTION}
				disabled={busy || !to}
				aria-label={t(
					delta < 0 ? "transcript.answerPrev" : "transcript.answerNext",
				)}
				title={t(delta < 0 ? "transcript.answerPrev" : "transcript.answerNext")}
				onClick={() => {
					if (!to) return;
					setBusy(true);
					rewindTo(threadId, to.leafEntryId, { rewindsBefore: false })
						.catch((e: unknown) =>
							showToast({ tone: "err", text: describeError(e, t) }),
						)
						.finally(() => setBusy(false));
				}}
			>
				<Icon name={delta < 0 ? "chevronLeft" : "chevronRight"} size={13} />
			</button>
		);
	};
	return (
		<span
			className="inline-flex shrink-0 items-center"
			data-testid="answer-versions"
		>
			{step(-1)}
			<span className="text-muted tabular-nums">
				{t("transcript.answerVersion", {
					index: at + 1,
					count: versions.length,
				})}
			</span>
			{step(1)}
		</span>
	);
}

/** 没恢复的模型错误。 */
function ModelError({
	message,
	attempts,
}: {
	message: string;
	/** 连续失败的次数（自动重试） */
	attempts: number;
}): ReactNode {
	const { t } = useTranslation();
	return (
		<Callout tone="err" icon="alert">
			<PlainError
				message={message}
				note={
					attempts > 1 &&
					t("transcript.modelError.attempts", { count: attempts })
				}
			/>
		</Callout>
	);
}

/** 自动重试后已经恢复的模型错误。 */
function RecoveredErrors({ errors }: { errors: readonly string[] }): ReactNode {
	const { t } = useTranslation();
	const kind = modelErrorKind(errors.at(-1) ?? "") ?? "other";
	const reason = t(`transcript.modelError.${kind}`);
	return (
		<QuietErrors
			icon="restart"
			testId="recovered-errors"
			text={
				errors.length === 1
					? t("transcript.modelError.recoveredOnce", { reason })
					: t("transcript.modelError.recovered", {
							reason,
							count: errors.length,
						})
			}
			errors={errors}
		/>
	);
}

/** 不算出错的失败：一行淡色说明，点开看原文。 */
function QuietErrors({
	icon,
	text,
	errors,
	testId = "quiet-errors",
}: {
	icon: IconName;
	text: string;
	errors: readonly string[];
	testId?: string;
}): ReactNode {
	const [open, setOpen] = useState(false);
	return (
		<div data-testid={testId}>
			<button
				type="button"
				aria-expanded={open}
				onClick={() => setOpen((v) => !v)}
				className="flex min-h-7 max-w-full items-center gap-2 rounded-md text-left text-[12.5px] text-faint hover:text-fg"
			>
				<Icon name={icon} size={14} className="shrink-0" />
				<span>{text}</span>
				<Icon
					name="chevronRight"
					size={12}
					className={`shrink-0 text-ghost transition-transform duration-150 ${open ? "rotate-90" : ""}`}
				/>
			</button>
			{open && (
				<ul className="mt-1 ml-[22px] flex flex-col gap-1 break-words text-muted text-xs">
					{[...new Set(errors)].map((e) => (
						<li key={e}>{e}</li>
					))}
				</ul>
			)}
		</div>
	);
}

/** 主人自己运行的命令（`!`、`$` 开头）：与 agent 的命令卡片同样的形状，命令全文、输出、画出的图都在，默认展开。 */
function ExecutionMessage({ message }: { message: JsonRecord }) {
	const { t } = useTranslation();
	const isBash = message.role === "bashExecution";
	const code = String((isBash ? message.command : message.code) ?? "");
	const output = String(message.output ?? "");
	const exit =
		typeof message.exitCode === "number" ? message.exitCode : undefined;
	const failed = exit !== undefined && exit !== 0;
	return (
		<div className="tv-card">
			<div className="flex min-w-0 flex-wrap items-center gap-2 px-3 py-1.5">
				<Icon
					name={isBash ? "terminal" : "code"}
					size={13}
					className="shrink-0 text-faint"
				/>
				<span className="font-sans text-muted">
					{t(isBash ? "transcript.ranCommand" : "transcript.ranPython")}
				</span>
				{message.excludeFromContext === true && (
					<Badge>{t("transcript.excluded")}</Badge>
				)}
				{isBash && message.movedCwd === true && (
					<Badge tone="warn" title={t("transcript.movedCwdHint")}>
						{t("transcript.movedCwd")}
					</Badge>
				)}
				{isBash && message.errexit === true && (
					<Badge tone="warn" title={t("transcript.errexitHint")}>
						set -e
					</Badge>
				)}
				{message.cancelled === true && (
					<Badge tone="warn">{t("transcript.cancelled")}</Badge>
				)}
				{exit !== undefined && (
					<Badge tone={failed ? "err" : "ok"}>
						{t("toolRender.meta.exit", { code: exit })}
					</Badge>
				)}
				{message.truncated === true && (
					<Badge tone="warn">{t("transcript.outputTruncated")}</Badge>
				)}
				<span className="ml-auto flex shrink-0 gap-1 font-sans">
					<CopyButton text={code} ariaLabel={t("contextMenu.copyCommand")} />
					{output && (
						<CopyButton text={output} label={t("contextMenu.copyOutput")} />
					)}
				</span>
			</div>
			{/* 长脚本与一整行的长输出按换行数折不住：在框内滚动，不把后面的对话推远 */}
			<div className="tv-body [&_:is(.tv-cmd,.tv-pre)]:max-h-[60vh] [&_:is(.tv-cmd,.tv-pre)]:overflow-y-auto">
				<section className="tv-sec tv-sec--in">
					<div className="tv-sec-body">
						{isBash ? (
							<CommandLine command={code} />
						) : (
							<CodeBlock code={code} lang="python" maxLines={40} />
						)}
					</div>
				</section>
				<section className="tv-sec tv-sec--out">
					<div className="tv-sec-body">
						{output && (
							<Output
								text={output}
								maxLines={failed ? 12 : 20}
								error={failed}
							/>
						)}
						<ResultImages
							result={{
								content: Array.isArray(message.images)
									? (message.images as ToolResultLike["content"])
									: [],
							}}
						/>
					</div>
				</section>
			</div>
		</div>
	);
}

/** 超过这个行数或字数的扩展注入消息默认收成一行摘要（如把整份清单列给模型的启动提示），点开看全文。 */
const CUSTOM_FOLD_LINES = 6;
const CUSTOM_FOLD_CHARS = 480;

function CustomMessage({ message }: { message: JsonRecord }) {
	const text = textOfContent(message.content);
	const lines = text.split("\n");
	const long =
		lines.length > CUSTOM_FOLD_LINES || text.length > CUSTOM_FOLD_CHARS;
	const [open, setOpen] = useState(!long);
	const label = String(message.customType ?? message.role ?? "");
	if (!long)
		return (
			<div className="rounded-lg border border-border-strong border-dashed px-3 py-2">
				<div className="mb-1.5">
					<Badge icon="message">{label}</Badge>
				</div>
				<Markdown text={text} />
				<Images content={message.content} />
			</div>
		);
	// 摘要取第一行正文：跳过 `<system-notice>` / `<advisory ...>` 这类包裹标签行
	const first = firstCustomMessagePreview(text);
	return (
		<div className="overflow-hidden rounded-lg border border-border-strong border-dashed">
			<button
				type="button"
				aria-expanded={open}
				onClick={() => setOpen((v) => !v)}
				className="flex h-9 w-full min-w-0 items-center gap-2 px-3 text-left text-muted text-xs hover:bg-hover/60"
			>
				<Badge icon="message">{label}</Badge>
				<span className="min-w-0 flex-1 truncate">{open ? "" : first}</span>
				<Icon
					name="chevronRight"
					size={12}
					className={`shrink-0 text-ghost transition-transform duration-150 ${open ? "rotate-90" : ""}`}
				/>
			</button>
			{open && (
				<div className="border-border border-t border-dashed px-3 py-2">
					<Markdown text={text} />
					<Images content={message.content} />
				</div>
			)}
		</div>
	);
}

const isMediaBlock = (b: unknown): b is ToolResultLike["content"][number] =>
	isRecord(b) && (b.type === "audio" || b.type === "video");

/** 主人用 `@` 引用的文件：点开在文件面板打开；图片与音视频直接显示；没读给 agent 的写明原因。 */
function FileMentions({
	files,
	entryId,
}: {
	files: unknown;
	entryId?: string;
}): ReactNode {
	const { t } = useTranslation();
	const ctx = useTranscriptContext();
	const cwd = useThread(ctx.threadId, (s) => s.thread?.cwd);
	const env = useMemo(
		() => ({
			threadId: ctx.threadId,
			cwd,
			readOnly: ctx.readOnly === true,
			snapshots: [],
			atoms: EMPTY_ATOMS,
		}),
		[ctx.threadId, ctx.readOnly, cwd],
	);
	const list = Array.isArray(files) ? files.filter(isRecord) : [];
	const session = entryId
		? ctx.sessionFiles?.byMention?.get(entryId)
		: ctx.sessionFiles?.main;
	const host: ToolRenderHost | undefined = ctx.readOnly
		? undefined
		: {
				orbFileUrl: (path) => threadOrbFileUrl(ctx.threadId, path),
				orbVideoPreviewUrl: (url) => threadVideoPreviewUrl(ctx.threadId, url),
				localPath: (url) => localUrlPath(ctx.threadId, session, url),
			};
	return (
		<div>
			<ul className="flex flex-wrap items-center gap-x-3 gap-y-1.5 text-sm">
				{list.map((f, i) => {
					const path = String(f.path ?? "");
					const skipped =
						f.skippedReason === "tooLarge"
							? t("transcript.fileMention.tooLarge")
							: f.skippedReason === "binary"
								? t("transcript.fileMention.binary")
								: null;
					return (
						<li
							// biome-ignore lint/suspicious/noArrayIndexKey: 文件列表无稳定 id
							key={i}
							className="min-w-0 break-all"
						>
							<FileRef
								env={env}
								paths={[path]}
								text={path}
								solo={false}
								live={false}
							/>
							{skipped && (
								<span className="ml-1.5 text-faint text-xs">{skipped}</span>
							)}
						</li>
					);
				})}
			</ul>
			<Images
				content={list
					.filter((f) => !isRecord(f.video) || !f.video.preview)
					.map((f) => f.image)}
			/>
			<div className="tv-vars">
				{list.map((f, i) => (
					<ResultMedia
						// biome-ignore lint/suspicious/noArrayIndexKey: 文件列表无稳定 id
						key={i}
						result={{ content: [f.audio, f.video].filter(isMediaBlock) }}
						path={resolveLocalPath(String(f.path ?? ""), cwd)}
						host={host}
					/>
				))}
			</div>
		</div>
	);
}

function SummaryCard({
	icon,
	label,
	summary,
}: {
	icon: IconName;
	label: string;
	summary: string;
}) {
	const [open, setOpen] = useState(false);
	return (
		<section className="my-1 overflow-hidden rounded-lg border border-border bg-panel">
			<button
				type="button"
				className="flex h-9 w-full min-w-0 items-center gap-2 px-3 text-left text-muted text-xs hover:bg-hover/60"
				onClick={() => setOpen((v) => !v)}
				aria-expanded={open}
			>
				<Icon name={icon} size={13} className="shrink-0 text-faint" />
				<span className="truncate font-medium">{label}</span>
				<span className="flex-1" />
				<Icon
					name="chevronRight"
					size={12}
					className={`shrink-0 text-ghost transition-transform duration-150 ${open ? "rotate-90" : ""}`}
				/>
			</button>
			{open && (
				<div className="flex max-h-[60vh] flex-col gap-2 overflow-y-auto border-border border-t px-3 py-2">
					<Markdown text={summary} />
				</div>
			)}
		</section>
	);
}

export function BranchSummaryCard({ entry }: { entry: JsonRecord }) {
	const { t } = useTranslation();
	return (
		<SummaryCard
			icon="fork"
			label={t("transcript.branchSummary")}
			summary={String(entry.summary ?? "")}
		/>
	);
}

export function MessageView({
	message,
	entryId,
	live,
	turn,
	turnStart,
	endedBlocks,
	thinkingClock,
	reaction,
	reacts,
	latest,
	retry,
	held,
	dropped,
	tail,
}: {
	message: JsonRecord;
	entryId?: string;
	live: boolean;
	/** 只在回合最后一条助手消息上传入：整回合的累计用量脚注。 */
	turn?: TurnUsage;
	/** 在途消息里思考块的本机起止时刻（按 contentIndex）。 */
	thinkingClock?: Readonly<Record<number, ThinkingSpan>>;
	/** 线程里最新的已结束回合（只给它的脚注那一行）：脚注常显「复制 / 重新生成」。 */
	latest?: LatestTurn;
	/** 这条消息是回合起点（用户：右侧放用户头像；助手的头像行由 Transcript 放在行首）。 */
	turnStart?: boolean;
	/** 在途消息里已收到 `*_end` 的内容块（按 contentIndex）：这些块不再算流式中。 */
	endedBlocks?: readonly number[];
	/** 用户消息：回复开头的回应 Emoji（见 `TranscriptItem`）。 */
	reaction?: string;
	/** 助手消息：开头的 Emoji 是回应，不进正文。 */
	reacts?: boolean;
	/** 助手消息：挂在它上面的连续失败与是否已恢复（见 `retry-errors.ts`）。 */
	retry?: ModelRetry;
	/** 助手消息：最后那条失败还在等额度、或停下等主人定，下面挂一张卡。 */
	held?: Held;
	/** 助手消息：主人接手了、不再等的那次失败。 */
	dropped?: Recovery;
	/** 助手消息：它是某一轮的末尾（见 `turn-tail.ts`）。 */
	tail?: TurnTail;
}): ReactNode {
	const { t } = useTranslation();
	switch (message.role) {
		case "user":
			return (
				<UserMessage
					message={message}
					entryId={entryId}
					live={live}
					turnStart={turnStart === true}
					reaction={reaction}
				/>
			);
		case "assistant":
			return (
				<AssistantMessage
					message={message}
					entryId={entryId}
					live={live}
					turn={turn}
					endedBlocks={endedBlocks}
					thinkingClock={thinkingClock}
					reacts={reacts}
					latest={latest}
					retry={retry}
					held={held}
					dropped={dropped}
					tail={tail}
				/>
			);
		case "bashExecution":
		case "pythonExecution":
			return <ExecutionMessage message={message} />;
		case "custom":
		case "hookMessage": {
			const handoff = parseHandoffMessage(message);
			if (handoff !== null) {
				return (
					<SummaryCard
						icon="handoff"
						label={t("transcript.handoff")}
						summary={handoff || t("transcript.handoffEmpty")}
					/>
				);
			}
			const images = <Images content={message.content} />;
			const known = renderKnownCustomMessage(message, images, entryId);
			if (known) return known;
			// 后台任务的交付 / 提醒 / 常驻进程退出：解析成事件行；认不出时退回通用卡片
			return (
				<JobEventMessage
					message={message}
					entryId={entryId}
					images={images}
					fallback={<CustomMessage message={message} />}
				/>
			);
		}
		case "branchSummary":
			return <BranchSummaryCard entry={message} />;
		case "compactionSummary":
			return <CompactionCard entry={message} />;
		case "fileMention":
			return <FileMentions files={message.files} entryId={entryId} />;
		case "developer":
			// 其它 developer 消息是发给模型的控制指令，不显示（见 `isHiddenMessage`）
			return isGuidedGoalKickoff(message) ? (
				<SummaryCard
					icon="compass"
					label={t("goal.guided")}
					summary={textOfContent(message.content)}
				/>
			) : null;
		default:
			return null;
	}
}

export const MemoMessageView = memo(MessageView);
