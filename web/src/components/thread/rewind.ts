/**
 * 回退（rewind，对应 omp 的 Esc Esc、`/branch`、`/rewind`）：在原会话里把叶子移回所选用户消息之前（`switch_leaf`，
 * 原来的路径保留为分支，会话树里仍可切回），再把那条消息的原文与附件放回输入区。提示条带「撤销」：叶子回到回退前的
 * 位置，输入区回到回退前的草稿。会话树跳转带回的草稿也经这里放回输入区。
 */
import type { Entry } from "../../api/client";
import {
	type AssistantFile,
	listAssistantFiles,
} from "../../api/library-queries";
import i18n from "../../i18n";
import {
	type Attachment,
	attachmentSendTimeoutMs,
	listThreadAttachments,
	parseAttachmentBlock,
} from "../../lib/attachments";
import { chatImageOrigin } from "../../lib/chat-image-origin";
import { parseDraftEditsBlock } from "../../lib/draft-edits";
import type { ImageContent } from "../../omp/types";
import { realtime } from "../../realtime/socket";
import { promptFrame } from "../../state/actions";
import {
	enqueueComposerRestore,
	getComposerDraft,
	type RestoredAttachment,
} from "../../state/composer-drafts";
import { getThreadStore } from "../../state/stores";
import { showToast } from "../../state/toasts";
import { activeBranch } from "../../state/transcript";
import { uiStore } from "../../state/ui";
import { isRecord } from "../../tool-render/util";
import { turnsOf } from "../changes/turns";
import { describeError } from "../ui/primitives";

/** `switch_leaf` 应答里带回的草稿（目标是用户消息时才有）。 */
export interface LeafSwitchDraft {
	editorText?: string;
	editorImages?: ImageContent[];
}

let seq = 0;

const IMAGE_EXT: Record<string, string> = {
	"image/png": "png",
	"image/jpeg": "jpg",
	"image/webp": "webp",
	"image/gif": "gif",
};

/**
 * 把带回的草稿拆成输入区的正文与附件：去掉控制面追加的 `<oryn-attachments>` 块与写作块改稿块（`<oryn-draft-edits>`，
 * 改稿仍在服务端，不放回输入区），块里的附件按 id 对上线程附件后
 * 原样复用。发送时图片既上传为线程附件、又按条目顺序附一份内联副本，所以两边的图片个数相等时按顺序配回同一项；
 * 对不上（有的图片超了内联预算、只作为文件发送）时无法判断对应关系，图片只作为文件放回。没有线程附件的图片
 * （全局助手对话的图片只随 `images` 发送，或附件列表取不到）作为内联图片放回，由附件条登记它是哪张图：打过码的照样不发送。
 */
export function draftFromLeafSwitch(
	draft: LeafSwitchDraft,
	threadAttachments: readonly Attachment[],
	libraryFiles: readonly AssistantFile[] = [],
): { text: string; items: RestoredAttachment[] } {
	const parsed = parseAttachmentBlock(draft.editorText ?? "");
	const { attachments } = parsed;
	const { text } = parseDraftEditsBlock(parsed.text);
	const images = draft.editorImages ?? [];
	const byId = new Map(threadAttachments.map((a) => [a.id, a]));
	const libraryById = new Map(libraryFiles.map((f) => [f.id, f]));
	// 正文里的写法见 `attachmentRefs`：随图片发出的按图片编号，其余按附件块里的顺序编号
	const files = attachments.flatMap((m, i) => {
		const a = m.id ? byId.get(m.id) : undefined;
		return a ? [{ a, ref: `[Attachment #${i + 1}: ${m.name}]` }] : [];
	});
	// 助手与 Space 对话的附件在文件库里；图片另随 `images` 发送，不与它们配对
	const library = attachments.flatMap((m, i): RestoredAttachment[] => {
		const f = m.fileId ? libraryById.get(m.fileId) : undefined;
		return f
			? [
					{
						name: f.name,
						size: f.size,
						libraryFile: f,
						ref: `[Attachment #${i + 1}: ${m.name}]`,
					},
				]
			: [];
	});
	const imageFiles = files.filter(({ a }) =>
		a.mime.startsWith("image/"),
	).length;
	const paired = imageFiles === images.length;
	let next = 0;
	const items: RestoredAttachment[] = files.map(({ a, ref }) => {
		const image =
			paired && a.mime.startsWith("image/") ? images[next++] : undefined;
		return {
			name: a.name,
			size: a.size,
			attachment: a,
			...(image ? { image, ref: `[Image #${next}]` } : { ref }),
		};
	});
	if (imageFiles === 0)
		images.forEach((image, i) => {
			const from = chatImageOrigin(attachments, images.length, i);
			items.push({
				name: `image-${i + 1}.${IMAGE_EXT[image.mimeType] ?? "img"}`,
				size: Math.floor((image.data.length * 3) / 4),
				image,
				ref: `[Image #${i + 1}]`,
				near: from.id ? [from.id] : from.near,
			});
		});
	return { text, items: [...items, ...library] };
}

/** 把输入框换成 `text`（Composer 未挂载时挂载后再应用）。 */
export function setComposerText(threadId: string, text: string): void {
	const store = getThreadStore(threadId);
	store.getState().patchLocal({
		editorText: {
			text,
			prepend: false,
			nonce: (store.getState().editorText?.nonce ?? 0) + 1,
		},
	});
}

/**
 * 把若干条带回的草稿（回退带回的消息、撤回的排队消息）各自按 {@link draftFromLeafSwitch} 拆成正文与附件。
 * 正文里带附件 id 时取一次线程附件列表（文件库附件取文件库列表）；取不到时只拆出正文与内联图片，并提示附件没能放回。
 */
export async function splitRestoredDrafts(
	threadId: string,
	drafts: readonly LeafSwitchDraft[],
): Promise<{ texts: string[]; items: RestoredAttachment[] }> {
	const refs = drafts.flatMap(
		(d) => parseAttachmentBlock(d.editorText ?? "").attachments,
	);
	const hasIds = refs.some((a) => a.id);
	const hasFiles = refs.some((a) => a.fileId);
	let threadAttachments: Attachment[] = [];
	let libraryFiles: AssistantFile[] = [];
	if (hasIds || hasFiles)
		try {
			[threadAttachments, libraryFiles] = await Promise.all([
				hasIds ? listThreadAttachments(threadId) : [],
				hasFiles ? listAssistantFiles(threadId) : [],
			]);
		} catch (e) {
			showToast({
				tone: "err",
				text: i18n.t("rewind.attachmentsFailed", {
					error: describeError(e, i18n.t),
				}),
			});
		}
	const texts: string[] = [];
	const items: RestoredAttachment[] = [];
	for (const d of drafts) {
		const r = draftFromLeafSwitch(d, threadAttachments, libraryFiles);
		texts.push(r.text);
		items.push(...r.items);
	}
	return { texts, items };
}

/** 把放回的附件作为一批追加到输入区，返回这批的标记（撤销时据此去掉）。 */
export function addRestoredAttachments(
	threadId: string,
	items: RestoredAttachment[],
): string {
	const tag = `rewind-${++seq}`;
	if (items.length > 0)
		enqueueComposerRestore(threadId, { kind: "add", tag, items });
	return tag;
}

/**
 * 把 `switch_leaf` 带回的草稿放进输入区（替换正文，附件追加为一批）。没有草稿时什么也不做。
 * 返回这批附件的标记（撤销时据此去掉）；线程附件列表取不到时只放回正文与内联图片，并提示附件没能放回。
 */
export async function applyLeafSwitchDraft(
	threadId: string,
	draft: LeafSwitchDraft,
): Promise<string | null> {
	if (!draft.editorText && !draft.editorImages?.length) return null;
	const { texts, items } = await splitRestoredDrafts(threadId, [draft]);
	setComposerText(threadId, texts[0] ?? "");
	return addRestoredAttachments(threadId, items);
}

/**
 * 回退到 `entryId`：
 * - 用户消息 / 可编辑自定义消息：叶子移到该条目之前，原文与附件放回输入区（即使已是当前叶子也会移动）；
 * - 助手消息 / 工具调用等非用户消息：叶子落在该条目上，保留它及之前内容、裁掉之后内容，不改动输入区草稿；
 *   若它已经是当前叶子（无后续内容可裁），仅提示「已经在这个位置」而不发无效切换。
 * `switch_leaf` 失败（例如回合还在进行）时抛出，叶子不变。
 */
export async function rewindTo(
	threadId: string,
	entryId: string,
	opts?: { rewindsBefore?: boolean },
): Promise<"rewound" | "noop" | "cancelled"> {
	const prevLeaf = getThreadStore(threadId).getState().leafEntryId;
	const rewindsBefore = opts?.rewindsBefore ?? true;
	if (!rewindsBefore && prevLeaf === entryId) {
		showToast({ text: i18n.t("rewind.alreadyHere") });
		return "noop";
	}
	const prevText = getComposerDraft(threadId).text;
	const { entries, lastSeq } = getThreadStore(threadId).getState();
	// 目标是已答的 ask 工具结果时，Core 会重开表单等用户作答，超时与会话树跳转对齐。
	const res = await realtime.cmd(
		threadId,
		{ type: "switch_leaf", entryId },
		600_000,
	);
	if (res.cancelled || res.aborted) return "cancelled";
	noteLeftTurns(threadId, entries, prevLeaf, entryId, rewindsBefore, lastSeq);
	const hasDraft = Boolean(res.editorText || res.editorImages?.length);
	const tag = hasDraft ? await applyLeafSwitchDraft(threadId, res) : null;
	// Core 接受了 ask 重答时不会自己继续该回合，按协议由调用方发恢复命令。
	if (res.askReanswerCommitted === true)
		await realtime.cmd(threadId, { type: "resume_after_ask_reanswer" });
	showToast({
		text: hasDraft ? i18n.t("rewind.done") : i18n.t("rewind.donePoint"),
		...(prevLeaf
			? {
					action: {
						label: i18n.t("rewind.undo"),
						run: () =>
							void undoRewind(
								threadId,
								prevLeaf,
								hasDraft ? prevText : null,
								tag,
							),
					},
				}
			: {}),
	});
	return "rewound";
}

/**
 * 回退只动对话：记下离开了哪几轮，输入框上方据此说明文件还在并给出去处（`RewindNotice`）。
 * 接连回退时合在一起说；切到别的分支（目标不在原来的路径上）不算。
 */
function noteLeftTurns(
	threadId: string,
	entries: readonly Entry[],
	leaf: string | undefined,
	to: string,
	before: boolean,
	seq: number,
): void {
	const path = activeBranch(entries, leaf)
		.flat()
		.map((e) => e.entryId);
	const at = path.indexOf(to);
	const kept = new Set(path.slice(0, before ? at : at + 1));
	const all = turnsOf(entries, leaf);
	const { rewound, setRewound } = uiStore.getState();
	const last = rewound[threadId];
	// 撤销过回退的，那几轮又回到当前对话里了
	const earlier =
		last && !spokeSince(entries, last.seq)
			? last.turns.filter((id) => all.some((x) => x.id === id && !x.current))
			: [];
	const left = at < 0 ? [] : all.filter((x) => x.current && !kept.has(x.id));
	const turns = [...earlier, ...left.map((x) => x.id)];
	setRewound(threadId, turns.length > 0 ? { turns, seq } : null);
}

/** 主人（或自动消息）在 `seq` 之后又发过消息。 */
export function spokeSince(entries: readonly Entry[], seq: number): boolean {
	return entries.some((e) => {
		const m = e.seq > seq && e.type === "message" && e.payload.message;
		return isRecord(m) && m.role === "user";
	});
}

/** 撤销一次回退：叶子回到 `leaf`（回退时那条路径留成了分支）；回退时改过输入区草稿的才还原草稿与附件。 */
async function undoRewind(
	threadId: string,
	leaf: string,
	text: string | null,
	tag: string | null,
): Promise<void> {
	try {
		const res = await realtime.cmd(threadId, {
			type: "switch_leaf",
			entryId: leaf,
		});
		if (res.cancelled || res.aborted) return;
	} catch (e) {
		showToast({ tone: "err", text: describeError(e, i18n.t) });
		return;
	}
	if (text !== null) setComposerText(threadId, text);
	if (tag) enqueueComposerRestore(threadId, { kind: "drop", tag });
	showToast({ text: i18n.t("rewind.undone") });
}
/** 重新生成时原样重发的消息：正文、内联图片、线程附件 id、助手文件库 id，以及线程附件总字节（决定应答时限）。 */
interface ResendMessage {
	text: string;
	images: ImageContent[];
	attachmentIds: string[];
	fileIds: string[];
	attachmentBytes: number;
}

/**
 * 从 `switch_leaf` 带回的草稿严格还原原消息（不同于放回输入区的 {@link draftFromLeafSwitch}，这里不允许降级）：
 * 内联图片原样保留，附件块里的线程附件（`att_…`）对上线程附件列表、文件库文件（`afl_…`）取回 id。
 * 有附件认不出、已不在线程附件里，或附件列表取不到时抛出，调用方据此回滚，不发出缺附件的消息。
 */
async function restoreForResend(
	threadId: string,
	draft: LeafSwitchDraft,
): Promise<ResendMessage> {
	const parsed = parseAttachmentBlock(draft.editorText ?? "");
	const { text } = parseDraftEditsBlock(parsed.text);
	const images = draft.editorImages ?? [];
	const missing = (name: string) =>
		new Error(i18n.t("transcript.regenerateAttachmentMissing", { name }));
	const attachmentIds: string[] = [];
	const names = new Map<string, string>();
	const fileIds: string[] = [];
	for (const a of parsed.attachments) {
		if (a.id) {
			attachmentIds.push(a.id);
			names.set(a.id, a.name);
		} else if (a.fileId) fileIds.push(a.fileId);
		else throw missing(a.name);
	}
	let attachmentBytes = 0;
	if (attachmentIds.length > 0) {
		const byId = new Map(
			(await listThreadAttachments(threadId)).map((a) => [a.id, a]),
		);
		for (const id of attachmentIds) {
			const a = byId.get(id);
			if (!a) throw missing(names.get(id) ?? id);
			attachmentBytes += a.size;
		}
	}
	if (
		!text.trim() &&
		images.length === 0 &&
		attachmentIds.length === 0 &&
		fileIds.length === 0
	)
		throw new Error(i18n.t("transcript.regenerateEmpty"));
	return { text, images, attachmentIds, fileIds, attachmentBytes };
}

/**
 * 重新生成最新的回合（T16）：
 * - 回合以出错结束：发 `retry`，由 Core 重试这一轮；
 * - 否则回到该回合的用户消息之前（`switch_leaf`，原来的回复留在分支里，会话树里可切回），把带回的原文、内联图片、
 *   线程附件与文件库文件原样重发（带线程附件时用与普通发送相同的应答时限）。原消息还原不全（附件缺失、附件列表
 *   取不到）或重发失败时不发出残缺消息，叶子回到原处、不丢原来的回复，抛出的错误说明已取消。
 * 回合不是由主人消息开始的（没有 `userEntryId`）且没出错时无从重发，调用方不提供入口。
 */
export async function regenerateTurn(
	threadId: string,
	target: { userEntryId?: string; failed: boolean },
): Promise<void> {
	if (target.failed) {
		const res = await realtime.cmd(threadId, { type: "retry" });
		if (!res.retried)
			showToast({ text: i18n.t("transcript.regenerateNothing") });
		return;
	}
	if (!target.userEntryId) return;
	const prevLeaf = getThreadStore(threadId).getState().leafEntryId;
	const res = await realtime.cmd(
		threadId,
		{ type: "switch_leaf", entryId: target.userEntryId },
		600_000,
	);
	if (res.cancelled || res.aborted) return;
	try {
		const m = await restoreForResend(threadId, res);
		await realtime.cmd(
			threadId,
			promptFrame("prompt", m.text, m.images, m.attachmentIds, m.fileIds),
			m.attachmentIds.length > 0
				? attachmentSendTimeoutMs(m.attachmentBytes)
				: undefined,
		);
	} catch (e) {
		const error = describeError(e, i18n.t);
		const restored = prevLeaf
			? await realtime
					.cmd(threadId, { type: "switch_leaf", entryId: prevLeaf })
					.then(
						() => true,
						() => false,
					)
			: false;
		throw new Error(
			i18n.t(
				restored
					? "transcript.regenerateRolledBack"
					: "transcript.regenerateNotRolledBack",
				{ error },
			),
			{ cause: e },
		);
	}
	showToast({ text: i18n.t("transcript.regenerated") });
}

/** 消息菜单的「回到这里编辑」：失败时以提示条报错。 */
export function rewindWithToast(threadId: string, entryId: string): void {
	void rewindTo(threadId, entryId).catch((e: unknown) =>
		showToast({ tone: "err", text: describeError(e, i18n.t) }),
	);
}
