/**
 * 排队条：停靠在输入坞输入框上方，显示 steering（引导）与 follow-up（排队）队列。
 * - 支持乐观项：用户在忙时发送引导/排队消息后立即可见，待权威 `queue_update` 到达无缝接管。
 * - 解析 `<oryn-attachments>` 附件块、前导引用、Oryn 自动消息头与 artifact 选区块，渲染为正文 + 文件芯片；
 *   编辑时只修改纯正文，保存时无损拼回附件块与引用前缀。
 * - 支持编辑、删除、拖动排序（跨队列）、提前发送、清空。
 * - 编辑中的文字按线程和消息留着（`state/queue-edits.ts`），切走再回来接着写；那条消息已发出或已删除时说明情况，
 *   文字可以放回输入框或复制。
 */

import { type ReactNode, useContext, useEffect, useState } from "react";
import { useTranslation } from "react-i18next";
import { assistantFileContentUrl } from "../../api/library-queries";
import i18n from "../../i18n";
import { type AssetUrls, useAssetUrls } from "../../lib/asset-urls";
import { parseAttachmentBlock } from "../../lib/attachments";
import { chatImageOrigin } from "../../lib/chat-image-origin";
import { GLYPH } from "../../lib/composer-glyphs";
import { formatBytes } from "../../lib/format";
import { imageSrc, rasterMime } from "../../lib/image-src";
import { isImeKeyEvent } from "../../lib/ime";
import { describeOrynHeader } from "../../lib/oryn-message";
import {
	filterUnmatchedOptimistic,
	type OptimisticAttachmentMeta,
	parseQueueMessage,
} from "../../lib/queue-message";
import { splitAttBlocks, userPieces } from "../../lib/user-tokens";
import type {
	OmpCommand,
	RpcGetQueueResult,
	RpcQueuedMessage,
} from "../../omp/types";
import { neverSent, OmpCommandError, realtime } from "../../realtime/socket";
import { isThreadBusy, promptFrame } from "../../state/actions";
import { insertIntoComposer } from "../../state/composer-drafts";
import {
	currentQueueEdit,
	dropQueueEdit,
	editedMessage,
	putQueueEdit,
	type QueueEdit,
	useQueueEdits,
} from "../../state/queue-edits";
import { type QueuedRef, queuedRef } from "../../state/queued-image";
import {
	getThreadStore,
	useConnection,
	useIndex,
	useThread,
} from "../../state/stores";
import type {
	HeldReason,
	OptimisticQueuedMessage,
	QueueLane,
} from "../../state/thread-reducer";
import { showToast } from "../../state/toasts";
import { isReturning } from "../../state/waiting";
import { useOrynSender } from "../transcript/oryn-sender";
import { TokenEnvContext, useTokenEnv } from "../transcript/token-env";
import { UserTokenPill } from "../transcript/UserText";
import { FileTypeIcon } from "../ui/FileTypeIcon";
import { ImageViewer, type LightboxImage } from "../ui/ImageViewer";
import { Icon } from "../ui/icons";
import {
	Button,
	describeError,
	IconButton,
	Menu,
	TextArea,
} from "../ui/primitives";
import { TokenPill } from "../ui/TokenPill";
import { LostText } from "./LostText";
import { QueueCard, QueueSection } from "./QueueCard";
import { addRestoredAttachments, splitRestoredDrafts } from "./rewind";

type DisplayItem = RpcQueuedMessage & {
	pending?: boolean;
	/** 暂存及其原因：orb 搬迁（M37）搬完才下发，工作区恢复（M39）恢复后才下发，断网时恢复连接后才发出 */
	held?: HeldReason;
	/** 断网时暂存的：发出之前放回输入框 */
	cancel?: () => void;
	optimisticAttachments?: OptimisticAttachmentMeta[];
};

const AFL_ID_RE = /\/(afl_[^/]+)\/[^/]+$/;

/** 按附件 id 解析安全栅格图的内联缩略图地址（支持线程附件 att_ 与助手库文件 afl_）。 */
function attachmentThumbById(
	id: string | null | undefined,
	assets: AssetUrls,
): string | undefined {
	if (!id) return undefined;
	if (id.startsWith("afl_")) return assistantFileContentUrl(id, true);
	return assets.attachment(id, true) ?? undefined;
}

/** 改动排队的消息；没做成的说明没有改动，重连后也不补做：那时排着的可能已经不是这些。 */
async function run(threadId: string, frame: OmpCommand): Promise<boolean> {
	let done = false;
	try {
		await realtime.cmd(threadId, frame);
		done = true;
	} catch (e) {
		showToast({
			tone: "err",
			text: neverSent(e)
				? i18n.t("queue.notConnected")
				: i18n.t("queue.failed", { reason: describeError(e, i18n.t) }),
		});
	}
	await refreshQueue(threadId).catch(() => undefined);
	return done;
}

async function refreshQueue(threadId: string): Promise<RpcGetQueueResult> {
	const data = await realtime.cmd(threadId, { type: "get_queue" });
	getThreadStore(threadId).getState().patchLocal({ queueItems: data });
	return data;
}

/** 删除一条排队消息，提示里可以撤销。别的 agent 发来的不给撤销：重新排队就成了主人发的。 */
async function removeQueued(
	threadId: string,
	item: RpcQueuedMessage,
	lane: QueueLane,
	fromAgent: boolean,
) {
	const list = getThreadStore(threadId).getState().queueItems?.[lane] ?? [];
	const ahead = list
		.slice(
			0,
			list.findIndex((i) => i.id === item.id),
		)
		.map((i) => i.id);
	const removed = await run(threadId, {
		type: "queue_remove",
		queueId: item.id,
	});
	if (!removed || fromAgent) return;
	showToast({
		text: i18n.t("queue.removed"),
		action: {
			label: i18n.t("queue.undo"),
			run: () => void requeue(threadId, item, lane, ahead),
		},
	});
}

/** 撤销后重新排队的消息换了 id：`<线程>:<旧 id>` → 新 id。连删几条再逐条撤销时，靠它认出已经回来的那几条。 */
const requeued = new Map<string, string>();

function currentQueueId(threadId: string, id: string): string {
	let cur = id;
	for (;;) {
		const next = requeued.get(`${threadId}:${cur}`);
		if (!next) return cur;
		cur = next;
	}
}

/** 同一条排队消息的内容标识：正文加附件 id。 */
function queueContent(item: RpcQueuedMessage): string {
	const { text, attachments } = parseAttachmentBlock(item.text);
	return JSON.stringify([
		text.trim(),
		attachments.map((a) => a.fileId ?? a.id),
	]);
}

/**
 * 撤销删除：按原样重新排队（正文、写作块改稿、内联图片、附件 id），再挪回原来排在它前面的那几条（`ahead`）之后。那一轮
 * 已经结束时照平常发送；没发成时放回输入框，不丢内容。
 */
async function requeue(
	threadId: string,
	item: RpcQueuedMessage,
	lane: QueueLane,
	ahead: readonly string[],
) {
	// 改稿块留在正文里：控制面在首次发送时已把改稿记为交给 agent，不会再附一次
	const { text, attachments } = parseAttachmentBlock(item.text);
	const state = getThreadStore(threadId).getState();
	const known = new Set(state.queueItems?.[lane].map((i) => i.id));
	const busy = isThreadBusy(state);
	try {
		await realtime.cmd(
			threadId,
			promptFrame(
				!busy ? "prompt" : lane === "steering" ? "steer" : "follow_up",
				text,
				item.images ?? [],
				attachments.flatMap((a) => a.id ?? []),
				attachments.flatMap((a) => a.fileId ?? []),
			),
		);
	} catch (e) {
		const returned = e instanceof OmpCommandError && e.code === "send_returned";
		if (!returned || !isReturning(threadId))
			showToast({ tone: "err", text: describeError(e, i18n.t) });
		// 控制面已把这条放在输入框上方，不再放一份
		if (returned) return;
		const { items } = await splitRestoredDrafts(threadId, [
			{ editorText: item.text, editorImages: item.images },
		]);
		// 同上：正文连改稿块一起放回，再发时 agent 才收得到
		if (text) insertIntoComposer(threadId, text, { own: true });
		addRestoredAttachments(threadId, items);
		return;
	}
	if (!busy) return;
	const list = (await refreshQueue(threadId).catch(() => null))?.[lane] ?? [];
	// 等待期间别的消息也可能刚排进来：按内容认出这一条，认不出就不挪
	const content = queueContent(item);
	const at = list.findLastIndex(
		(i) => !known.has(i.id) && queueContent(i) === content,
	);
	const back = list[at];
	if (!back) return;
	requeued.set(`${threadId}:${item.id}`, back.id);
	const before = new Set(ahead.map((id) => currentQueueId(threadId, id)));
	const to = list.filter((i) => before.has(i.id)).length;
	if (at > to)
		await run(threadId, {
			type: "queue_move",
			queueId: back.id,
			toIndex: to,
			toLane: lane,
		});
}

async function saveEdit(
	threadId: string,
	queueId: string,
	edit: QueueEdit,
	text: string,
) {
	putQueueEdit(threadId, { ...edit, saving: true });
	try {
		await realtime.cmd(threadId, {
			type: "queue_edit",
			queueId,
			text,
		});
	} catch (e) {
		// 消息可能刚被发出：草稿留着，队列更新后由 LostEdit 说明
		showToast({ text: describeError(e, i18n.t), tone: "err" });
		const now = currentQueueEdit(threadId, edit);
		if (now) putQueueEdit(threadId, { ...now, saving: false });
		return;
	}
	// 刷新失败也已经存下：等下一次 `queue_update`
	await refreshQueue(threadId).catch(() => undefined);
	const now = currentQueueEdit(threadId, edit);
	dropQueueEdit(threadId, edit);
	// 保存往返期间又改了：接着编辑，以刚存下的为原文
	if (now && now.text !== edit.text)
		putQueueEdit(threadId, {
			...now,
			queueId,
			base: text,
			from: edit.text,
			saving: false,
		});
}

/** 编辑途中原消息已发出、已删除或被别处改过：说明情况，没存上的文字可以取回。 */
function LostEdit({
	threadId,
	edit,
}: {
	threadId: string;
	edit: QueueEdit;
}): ReactNode {
	const { t } = useTranslation();
	return (
		<LostText
			testId="queue-lost-edit"
			threadId={threadId}
			message={t("queue.lost")}
			text={edit.text}
			onDone={() => dropQueueEdit(threadId, edit)}
		/>
	);
}

function mergeLane(
	lane: QueueLane,
	authoritative: RpcQueuedMessage[] | undefined,
	texts: readonly string[] | undefined,
	optimistic: readonly OptimisticQueuedMessage[],
): DisplayItem[] {
	const base: DisplayItem[] =
		authoritative ??
		(texts ?? []).map((text, i) => ({
			id: `${lane === "steering" ? "s" : "f"}${i}`,
			text,
			editable: false,
			timestamp: 0,
		}));
	const mine = optimistic.filter((o) => o.lane === lane);
	if (mine.length === 0) return base;
	const unmatched = filterUnmatchedOptimistic(
		mine,
		authoritative ?? null,
		texts ?? null,
	);
	if (unmatched.length === 0) return base;
	const extra: DisplayItem[] = unmatched.map((o) => ({
		id: o.id,
		text: o.text,
		images: o.images,
		optimisticAttachments: o.attachments,
		editable: false,
		timestamp: o.timestamp,
		pending: true,
		...(o.held ? { held: o.held } : {}),
		...(o.cancel ? { cancel: o.cancel } : {}),
	}));
	return [...base, ...extra];
}

/**
 * 紧凑单行行内格式：复用 `userPieces` 给行内代码/粗体/斜体/删除线着色、把占位展开出来的原子画成与输入框同款的药丸，
 * 换行折叠为空格；`<ATT>` 块整块缩成一个粘贴占位（`#N`，行数淡色跟在后面）。
 */
function QueueInlineText({ text }: { text: string }): ReactNode {
	const { t } = useTranslation();
	const env = useContext(TokenEnvContext);
	const nodes: ReactNode[] = [];
	// 片段由原文按顺序切出，顺序即身份
	let key = 0;
	for (const b of splitAttBlocks(text.trim())) {
		if (b.kind === "att") {
			nodes.push(
				<TokenPill
					key={key++}
					kind="paste"
					glyph={GLYPH.paste}
					label={`#${b.id}`}
				/>,
				<span key={key++} className="text-faint">
					{` ${t("transcript.chip.lines", { count: b.body.split("\n").length })}`}
				</span>,
			);
			continue;
		}
		const singleLine = b.text.replace(/\s*\n+\s*/g, " ");
		for (const p of userPieces(singleLine, undefined, env)) {
			if ("token" in p) {
				nodes.push(<UserTokenPill key={key++} token={p.token} />);
				continue;
			}
			const s = p.seg.style;
			const cls = s.marker
				? "text-faint"
				: [
						s.strong ? "font-semibold" : "",
						s.em ? "italic" : "",
						s.del ? "line-through text-muted" : "",
						s.link ? "text-accent-ink underline decoration-accent/40" : "",
					]
						.filter(Boolean)
						.join(" ");
			nodes.push(
				s.code && !s.marker ? (
					<code
						key={key++}
						className="rounded bg-inset/90 px-1 py-0.5 font-mono text-[11px] text-fg"
					>
						{p.text}
					</code>
				) : (
					<span key={key++} className={cls || undefined}>
						{p.text}
					</span>
				),
			);
		}
	}
	return <>{nodes}</>;
}

/** 打开一条排队消息里的第 `index` 张图。 */
type OnView = (
	item: DisplayItem,
	images: readonly LightboxImage[],
	index: number,
) => void;

function Item({
	threadId,
	item,
	lane,
	index,
	last,
	edit,
	onView,
}: {
	threadId: string;
	onView: OnView;
	item: DisplayItem;
	/** 这条消息正在编辑的草稿 */
	edit: QueueEdit | undefined;
	lane: QueueLane;
	index: number;
	/** 后面没有能换位置的了 */
	last: boolean;
}) {
	const { t, i18n } = useTranslation();
	const assets = useAssetUrls();
	const editing = edit?.text ?? null;
	const online = useConnection((s) => s.status === "open");
	// 只在主人点「编辑」时聚焦：切回线程时挂上的不抢输入框的焦点
	const [started, setStarted] = useState(false);
	const isSteer = lane === "steering";
	const parsed = parseQueueMessage(item.text);
	const sender = useOrynSender(parsed.oryn?.header);
	const orynLabel = parsed.oryn
		? describeOrynHeader(parsed.oryn, t, i18n.language, () => sender.name)
		: null;

	const inlineImages = (item.images ?? [])
		.map((img, i) => ({
			src: imageSrc(img.data, img.mimeType, assets.blob),
			alt: t("image.alt", { n: i + 1 }),
			i,
		}))
		.filter(
			(x): x is { src: string; alt: string; i: number } => x.src !== null,
		);

	const rawAttachments: Array<{
		key: string;
		id?: string;
		name: string;
		mime?: string;
		size?: number;
		title?: string;
	}> =
		parsed.attachments.length > 0
			? parsed.attachments.map((a, i) => ({
					key: `${a.path}-${i}`,
					id: a.id ?? AFL_ID_RE.exec(a.path)?.[1],
					name: a.name,
					mime: a.mime,
					size: a.size,
					title: `${a.name} (${formatBytes(a.size)})`,
				}))
			: (item.optimisticAttachments ?? []).map((a, i) => ({
					key: `${a.id ?? a.name}-${i}`,
					id: a.id,
					name: a.name,
					mime: a.mime,
					size: a.size,
					title:
						a.size !== undefined
							? `${a.name} (${formatBytes(a.size)})`
							: a.name,
				}));

	const rawImageCount = item.images?.length ?? 0;
	const imageAttachmentList = rawAttachments.filter((a) =>
		a.mime?.startsWith("image/"),
	);
	const imageAttachmentCount = imageAttachmentList.length;
	// 仅在全部图片附件都无 id 且与内联图数量严格 1:1 时按序配对（与 rewind.ts 一致）；
	// 数量不等（如混有仅文件图片）或有 id 混杂时绝不盲目按序消耗 inlineImages，防止 A 错配成 B。
	const canPairInline =
		imageAttachmentCount > 0 &&
		imageAttachmentCount === rawImageCount &&
		rawImageCount === inlineImages.length &&
		imageAttachmentList.every((a) => !a.id);

	let nextInlineImg = 0;
	let coveredAttRasterCount = 0;
	let allImageAttsAreResolvedThreadAtts = imageAttachmentCount > 0;
	const gallery: LightboxImage[] = [];
	const attachments = rawAttachments.map((a) => {
		const isImageAtt = a.mime?.startsWith("image/") === true;
		const isRaster = a.mime ? rasterMime(a.mime) !== null : false;
		const idThumb = isRaster ? attachmentThumbById(a.id, assets) : undefined;
		if (isImageAtt) {
			if (idThumb && a.id && !a.id.startsWith("afl_")) {
				coveredAttRasterCount++;
			} else {
				allImageAttsAreResolvedThreadAtts = false;
			}
		}
		const thumb =
			idThumb ??
			(canPairInline && isRaster
				? inlineImages[nextInlineImg++]?.src
				: undefined);
		let galleryIndex: number | undefined;
		if (thumb) {
			galleryIndex = gallery.length;
			gallery.push({
				src: thumb,
				alt: a.name,
				caption: a.name,
				filename: a.name,
			});
		}
		return {
			key: a.key,
			name: a.name,
			mime: a.mime,
			size: a.size,
			title: a.title,
			thumb,
			galleryIndex,
		};
	});

	// 若内联图未 1:1 配对到芯片，且未全部被线程附件 id 芯片覆盖（例如无 id 混合、或助手模式内联图未上传），
	// 则把内联图单独展示为独立小预览，既不丢失也不张冠李戴。
	const inlineCovered =
		canPairInline ||
		(allImageAttsAreResolvedThreadAtts &&
			coveredAttRasterCount >= inlineImages.length);
	const extraGalleryItems: Array<{ src: string; alt: string; index: number }> =
		[];
	if (!inlineCovered) {
		for (const img of inlineImages) {
			const idx = gallery.length;
			gallery.push({
				src: img.src,
				alt: img.alt,
				origin: chatImageOrigin(rawAttachments, rawImageCount, img.i),
			});
			extraGalleryItems.push({ src: img.src, alt: img.alt, index: idx });
		}
	}

	const extraImages = Math.max(0, rawImageCount - inlineImages.length);
	const hasChips =
		parsed.draftEdits.length > 0 ||
		attachments.length > 0 ||
		parsed.artifactTitle !== null ||
		extraGalleryItems.length > 0 ||
		extraImages > 0;
	const displayBody = parsed.body.trim();
	const moveTo = (toIndex: number) =>
		void run(threadId, {
			type: "queue_move",
			queueId: item.id,
			toIndex,
			toLane: lane,
		});
	return (
		<QueueCard
			steer={isSteer}
			dim={item.pending === true}
			draggable={item.editable}
			data-queue-lane={lane}
			data-queue-pending={item.pending ? "true" : undefined}
			data-queue-held={item.held}
			onDragStart={(e) =>
				e.dataTransfer.setData(
					"text/x-oryn-queue",
					JSON.stringify({ id: item.id }),
				)
			}
			onDragOver={(e) => e.preventDefault()}
			onDrop={(e) => {
				e.preventDefault();
				if (item.pending) return;
				const raw = e.dataTransfer.getData("text/x-oryn-queue");
				if (!raw) return;
				const { id } = JSON.parse(raw) as { id: string };
				if (id !== item.id)
					void run(threadId, {
						type: "queue_move",
						queueId: id,
						toIndex: index,
						toLane: lane,
					});
			}}
			lead={
				item.editable && (
					// 拖动排序在触屏和键盘上用不了：点开它可以上移、下移
					<Menu
						align="left"
						trigger={(p) => (
							<button
								type="button"
								{...p}
								aria-label={t("queue.reorder")}
								title={t("queue.reorder")}
								className="tap mt-0.5 cursor-grab select-none rounded-xs text-faint hover:text-fg active:cursor-grabbing"
							>
								⋮⋮
							</button>
						)}
						items={[
							{
								key: "up",
								label: t("queue.moveUp"),
								disabled: index === 0,
								onSelect: () => moveTo(index - 1),
							},
							{
								key: "down",
								label: t("queue.moveDown"),
								disabled: last,
								onSelect: () => moveTo(index + 1),
							},
						]}
					/>
				)
			}
		>
			{editing !== null ? (
				<form
					className="flex min-w-0 flex-1 flex-col gap-1"
					onSubmit={(e) => {
						e.preventDefault();
						if (edit)
							void saveEdit(threadId, item.id, edit, parsed.rebuild(editing));
					}}
				>
					{/* 多行正文（段落、代码块）：单行 input 会把换行净化掉，必须用 textarea；Enter 换行，⌘/Ctrl+Enter 保存，Esc 取消 */}
					<div className="flex min-w-0 items-start gap-1">
						<TextArea
							autoFocus={started}
							data-draft-kept=""
							mono={false}
							rows={Math.min(editing.split("\n").length, 8)}
							className="min-h-6 resize-y py-0.5 text-xs leading-5"
							value={editing}
							onKeyDown={(e) => {
								// 输入法组字中的 Esc 是取消候选，不能当成放弃编辑
								if (isImeKeyEvent(e.nativeEvent)) return;
								if (e.key === "Escape") {
									e.preventDefault();
									if (edit) dropQueueEdit(threadId, edit);
								} else if (e.key === "Enter" && (e.metaKey || e.ctrlKey)) {
									e.preventDefault();
									e.currentTarget.form?.requestSubmit();
								}
							}}
							onChange={(e) => {
								if (edit)
									putQueueEdit(threadId, { ...edit, text: e.target.value });
							}}
						/>
						<Button size="sm" type="submit">
							{t("common.save")}
						</Button>
					</div>
					{attachments.length > 0 && (
						<div className="flex flex-wrap items-center gap-1 opacity-80">
							{attachments.map((a) => (
								<span
									key={a.key}
									className="inline-flex max-w-44 items-center gap-1 rounded border border-border/70 bg-panel/70 px-1.5 py-0.5 text-2xs text-muted"
								>
									{a.thumb ? (
										<img
											src={a.thumb}
											alt={a.name}
											className="h-4 w-4 shrink-0 rounded-[3px] object-cover"
										/>
									) : (
										<FileTypeIcon name={a.name} mime={a.mime} size={12} />
									)}
									<span className="truncate">{a.name}</span>
								</span>
							))}
						</div>
					)}
				</form>
			) : (
				<div className="flex min-w-0 flex-1 flex-col gap-1">
					{orynLabel && (
						<span className="inline-flex w-fit max-w-full items-center gap-1 truncate rounded bg-inset px-1.5 py-0.5 font-medium text-2xs text-muted">
							{orynLabel}
						</span>
					)}
					{parsed.quote && (
						<div
							className="flex min-w-0 items-center gap-1 border-border-strong border-l-2 pl-1.5 text-2xs text-muted"
							title={parsed.quote}
						>
							<Icon name="quote" size={10} className="shrink-0 opacity-70" />
							<span className="min-w-0 truncate">
								{parsed.quote.replace(/\s*\n+\s*/g, " ")}
							</span>
						</div>
					)}
					{displayBody && (
						<span
							className="min-w-0 truncate text-fg leading-4"
							title={displayBody}
						>
							<QueueInlineText text={displayBody} />
						</span>
					)}
					{hasChips && (
						<div
							data-testid="queue-attachments"
							className="flex flex-wrap items-center gap-1"
						>
							{parsed.draftEdits.map((d, i) => (
								<span
									// biome-ignore lint/suspicious/noArrayIndexKey: 按块内顺序固定，标题可能重复
									key={`draft-${i}`}
									className="inline-flex max-w-48 items-center gap-1 rounded-md border border-border/80 bg-panel/85 px-1.5 py-0.5 text-2xs text-fg"
								>
									<Icon name="edit" size={11} className="shrink-0" />
									<span className="truncate">
										{t("writingBlock.editedChip", {
											title: d.title || t(`writingBlock.kind.${d.kind}`),
										})}
									</span>
								</span>
							))}
							{attachments.map((a) =>
								a.thumb && a.galleryIndex !== undefined ? (
									<button
										key={a.key}
										type="button"
										onClick={() => onView(item, gallery, a.galleryIndex ?? 0)}
										title={`${a.title ?? a.name} · ${t("image.lightbox.fullscreen")}`}
										className="inline-flex max-w-48 cursor-zoom-in items-center gap-1.5 rounded-md border border-border/80 bg-panel/85 py-0.5 pr-1.5 pl-0.5 text-2xs text-fg hover:bg-hover focus-visible:outline-2 focus-visible:outline-[var(--ring)]"
									>
										<img
											src={a.thumb}
											alt={a.name}
											loading="lazy"
											className="h-5 w-5 shrink-0 rounded-[4px] border border-border/60 bg-inset object-cover"
										/>
										<span className="min-w-0 truncate">{a.name}</span>
										{a.size !== undefined && (
											<span className="shrink-0 text-faint tabular-nums">
												{formatBytes(a.size)}
											</span>
										)}
									</button>
								) : (
									<span
										key={a.key}
										title={a.title}
										className="inline-flex max-w-48 items-center gap-1 rounded-md border border-border/80 bg-panel/85 px-1.5 py-0.5 text-2xs text-fg"
									>
										<FileTypeIcon name={a.name} mime={a.mime} size={13} />
										<span className="min-w-0 truncate">{a.name}</span>
										{a.size !== undefined && (
											<span className="shrink-0 text-faint tabular-nums">
												{formatBytes(a.size)}
											</span>
										)}
									</span>
								),
							)}
							{parsed.artifactTitle && (
								<span className="inline-flex max-w-44 items-center gap-1 rounded-md border border-border/80 bg-panel/85 px-1.5 py-0.5 text-2xs text-muted">
									<Icon name="cursor" size={11} className="shrink-0" />
									<span className="min-w-0 truncate">
										{parsed.artifactTitle}
									</span>
								</span>
							)}
							{extraGalleryItems.map((img) => (
								<button
									key={img.index}
									type="button"
									onClick={() => onView(item, gallery, img.index)}
									aria-label={t("image.open", { n: img.index + 1 })}
									title={t("image.lightbox.fullscreen")}
									className="h-5 w-5 shrink-0 cursor-zoom-in overflow-hidden rounded border border-border/80 bg-inset focus-visible:outline-2 focus-visible:outline-[var(--ring)]"
								>
									<img
										src={img.src}
										alt={img.alt}
										className="h-full w-full object-cover"
									/>
								</button>
							))}
							{extraImages > 0 && (
								<span className="inline-flex shrink-0 items-center gap-1 rounded-md border border-border/80 bg-panel/85 px-1.5 py-0.5 text-2xs text-muted">
									<Icon name="image" size={11} />
									{t("queue.imagesCount", { count: extraImages })}
								</span>
							)}
						</div>
					)}
				</div>
			)}
			{item.pending && (
				<span className="mt-0.5 shrink-0 pr-1 text-2xs text-faint">
					{item.held === "restore"
						? t("workspace.held")
						: item.held === "swap"
							? t("orbSwap.held")
							: item.held && !online
								? t("queue.offline")
								: t("queue.sending")}
				</span>
			)}
			{item.cancel && !online && (
				<IconButton
					icon="close"
					size={13}
					box="xs"
					label={t("queue.cancelOffline")}
					onClick={item.cancel}
				/>
			)}
			{item.editable && editing === null && (
				<div className="flex shrink-0 items-center gap-0.5 pointer-coarse:gap-2">
					{lane === "followUp" && (
						<IconButton
							icon="bolt"
							box="xs"
							label={t("queue.promote")}
							onClick={() =>
								void run(threadId, {
									type: "promote_queued_message",
									message: item.text,
								})
							}
						/>
					)}
					<IconButton
						icon="edit"
						box="xs"
						label={t("queue.edit")}
						onClick={() => {
							setStarted(true);
							putQueueEdit(threadId, {
								queueId: item.id,
								base: item.text,
								from: parsed.body,
								text: parsed.body,
								saving: false,
							});
						}}
					/>
					<IconButton
						icon="close"
						box="xs"
						label={t("queue.remove")}
						onClick={() =>
							void removeQueued(threadId, item, lane, parsed.oryn !== null)
						}
					/>
				</div>
			)}
		</QueueCard>
	);
}

export function QueueBar({ threadId }: { threadId: string }): ReactNode {
	const [viewing, setViewing] = useState<{
		queued: QueuedRef;
		images: readonly LightboxImage[];
		index: number;
	} | null>(null);
	return (
		<>
			<QueueList
				threadId={threadId}
				onView={(item, images, index) =>
					setViewing({
						queued: queuedRef(threadId, item.id, item.text),
						images,
						index,
					})
				}
			/>
			{/* 不放在条目里：正看着时那条被读走、移除或换了 id，大图不能跟着消失 */}
			{viewing && (
				<ImageViewer
					images={viewing.images}
					queued={viewing.queued}
					initialIndex={viewing.index}
					onClose={() => setViewing(null)}
				/>
			)}
		</>
	);
}

function QueueList({
	threadId,
	onView,
}: {
	threadId: string;
	onView: OnView;
}): ReactNode {
	const { t } = useTranslation();
	const queue = useThread(threadId, (s) => s.queue);
	const items = useThread(threadId, (s) => s.queueItems);
	const optimistic = useThread(threadId, (s) => s.optimisticQueue);
	// 消息药丸的渲染环境（当前仓库、模型显示名），同转录
	const tokenEnv = useTokenEnv(
		useIndex((s) => s.threads[threadId]?.projectId),
		true,
	);
	const [open, setOpen] = useState(true);
	const steering = mergeLane(
		"steering",
		items?.steering,
		queue?.steering,
		optimistic,
	);
	const followUp = mergeLane(
		"followUp",
		items?.followUp,
		queue?.followUp,
		optimistic,
	);
	const total = steering.length + followUp.length;
	const edits = useQueueEdits(threadId);
	// 队列内容还不知道（刚切回来还没收到快照、只有文字还没取到 id）时不下结论；收到快照而没有队列即是空的
	const synced = useThread(threadId, (s) => s.snapshotReceived);
	const known =
		items !== null ||
		(synced && !queue?.steering.length && !queue?.followUp.length);
	const all = [...steering, ...followUp];
	const editOf = new Map(edits.map((e) => [editedMessage(e, all), e]));
	const gone = known
		? edits.filter((e) => !e.saving && !editedMessage(e, all))
		: [];
	const lost = gone.filter((e) => e.text !== e.from && e.text.trim() !== "");
	const untouched = gone.find((e) => !lost.includes(e));
	useEffect(() => {
		if (untouched) dropQueueEdit(threadId, untouched);
	}, [threadId, untouched]);
	const lostEdits = lost.map((e) => (
		<LostEdit key={`${e.queueId}:${e.base}`} threadId={threadId} edit={e} />
	));
	if (total === 0)
		return lost.length > 0 ? (
			<div data-testid="queue-bar" className="px-3.5 pt-2.5">
				{lostEdits}
			</div>
		) : null;
	const hasAuthoritative =
		(queue?.steering.length ?? 0) + (queue?.followUp.length ?? 0) > 0 ||
		(items?.steering.length ?? 0) + (items?.followUp.length ?? 0) > 0;
	const lanes: { lane: QueueLane; list: DisplayItem[] }[] = [
		{ lane: "steering", list: steering },
		{ lane: "followUp", list: followUp },
	];
	return (
		<TokenEnvContext.Provider value={tokenEnv}>
			<QueueSection
				testId="queue-bar"
				heading={t("queue.heading")}
				count={total}
				accent={steering.length > 0}
				open={open}
				onToggle={() => setOpen((v) => !v)}
				before={lostEdits}
				action={
					hasAuthoritative && (
						<Button
							size="sm"
							variant="ghost"
							onClick={() => void run(threadId, { type: "queue_clear" })}
						>
							{t("queue.clear")}
						</Button>
					)
				}
			>
				{lanes.map(({ lane, list }) =>
					list.length === 0 ? null : (
						<div key={lane}>
							<div className="mb-1 flex items-center gap-1.5 font-medium text-2xs text-faint">
								<span>{t(`queue.${lane}`)}</span>
								<span className="tabular-nums">{list.length}</span>
							</div>
							<ul className="flex flex-col gap-1">
								{list.map((item, i) => (
									<Item
										key={item.id}
										threadId={threadId}
										onView={onView}
										item={item}
										lane={lane}
										index={i}
										last={!list[i + 1] || list[i + 1]?.pending === true}
										edit={editOf.get(item)}
									/>
								))}
							</ul>
						</div>
					),
				)}
			</QueueSection>
		</TokenEnvContext.Provider>
	);
}
