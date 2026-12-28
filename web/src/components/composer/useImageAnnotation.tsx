/**
 * 输入框附件条上的「编辑图片」（T28）：打开编辑器、打码时把原图登记为不可发送、完成后用副本替换附件。线程输入框与首页共用，
 * `draftId` 是它们的草稿键。`editor` 交给附件条渲染，不为空时调用方不发送。
 */
import { useRef, useState } from "react";
import { flushSync } from "react-dom";
import { useTranslation } from "react-i18next";
import {
	getComposerDraft,
	patchComposerDraft,
} from "../../state/composer-drafts";
import { settleComposerSync, unsureImages } from "../../state/composer-sync";
import { clearDraftHistory } from "../../state/draft-history";
import { showToast } from "../../state/toasts";
import {
	completeCopy,
	getWithheld,
	interruptedMarks,
	newWithholdMark,
	noteDrawing,
	recordDerivation,
	withdrawMarks,
	withheldMarks,
	withheldRefs,
	withholdAttachments,
} from "../../state/withheld";
import {
	annotateSource,
	fileContentUrl,
	newAttachmentKey,
} from "./attachments-core";
import type { AnnotateOrigin, ImageAnnotatorProps } from "./ImageAnnotator";
import { ImageHistoryNote, sameImages, untraceable } from "./redaction-history";
import type { useDraftAttachments } from "./useDraftAttachments";

/** 正在编辑的图；`id` 变了就从头开始。 */
export type ImageEdit = ImageAnnotatorProps & { id: string };

export function useImageAnnotation(
	draftId: string,
	att: Pick<ReturnType<typeof useDraftAttachments>, "items" | "replace">,
	/** 移除附件，连同输入框里它的占位 */
	removeAttachment: (key: string) => void,
): { open: (key: string) => void; editor: ImageEdit | null } {
	const { t } = useTranslation();
	/** 最新的附件：对齐草稿之后要在同一个回调里读到换上的那一版。 */
	const items = useRef(att.items);
	items.current = att.items;
	/** 正在编辑的附件：`src` 是本机选的原始文件，没有时是它的地址。 */
	const [annotating, setAnnotating] = useState<{
		key: string;
		name: string;
		src: string | File;
		origin: AnnotateOrigin;
		/** 副本没被采用，原图已从草稿移除 */
		refused?: boolean;
		/** 打开时原图的条目 key 与附件 id：标注途中草稿可能换成别的设备的版本，条目随之不在了 */
		refs: readonly string[];
		/** 底图是同一张图已打码的那份，不是主人点的这一份 */
		base: boolean;
		/** 这个浏览器以前在这张图上没画完的打码：画完这次就由它接替 */
		interrupted: readonly string[];
		/** 打开时已有的「无法确认来源」的图片，完成后只提示新出现的 */
		unsure: ReadonlyMap<string, string>;
	} | null>(null);
	/** 这次标注眼下的打码在原图上加的不可发送标记；没有打码（或撤销了）时为空。 */
	const redactMark = useRef<string | null>(null);
	/** 与正在打码的图内容相同的别的条目的 key 与附件 id：一起登记为不可发送。 */
	const twinRefs = useRef<readonly string[]>([]);
	/** 这次标注的副本的条目 key：登记过来源、还没放进草稿时，重试沿用它。 */
	const annotateSession = useRef(0);
	const copyKey = useRef<{ key: string; redacted: boolean } | null>(null);

	/** 打码途中移除原图：不能随撤销回来。 */
	const removeOriginal = (key: string) => {
		removeAttachment(key);
		clearDraftHistory(draftId);
	};

	/**
	 * 附件条上的「标注」：打开标注对话框（原图已上传与否决定对话框里的说明）。这张图已有一份包含全部打码的副本时，默认在那份上
	 * 继续：从原图或别的分支重新打码会漏掉已经遮过的地方，画完还要主人确认。`original`：主人要用点的这一份。
	 */
	const open = (key: string, original = false) => {
		const item = att.items.find((i) => i.key === key);
		const source = item && annotateSource(item);
		if (!item || !source) return;
		const src = source.file ?? source.src;
		if (!src) return;
		const copy = original ? undefined : completeCopy(draftId, item);
		const base = copy?.ref ? fileContentUrl(copy.ref) : src;
		setAnnotating({
			key,
			name: item.name,
			src: base,
			origin: source.uploaded ? "uploaded" : "local",
			refs: copy?.ref ? [copy.ref] : withheldRefs(item),
			base: !!copy?.ref,
			interrupted: interruptedMarks(draftId, item),
			unsure: unsureImages(draftId),
		});
		redactMark.current = null;
		copyKey.current = null;
		twinRefs.current = [];
		// 比对内容要读文件：读完时已经画了打码的，这时补登记
		const session = ++annotateSession.current;
		void findTwins(key, base).then((twins) => {
			if (annotateSession.current === session && redactMark.current && twins)
				withholdAttachments(draftId, twins, [redactMark.current]);
		});
	};

	/** 找出与底图内容相同的别的条目；没有时返回空。 */
	const findTwins = async (
		key: string,
		src: string | Blob,
	): Promise<readonly string[] | null> => {
		const twins = await sameImages(items.current, key, src).catch(() => []);
		twinRefs.current = twins.flatMap(withheldRefs);
		return twins.length > 0 ? twinRefs.current : null;
	};

	/** 底图的条目 key 与附件 id，连同内容相同的别的条目。 */
	const annotatedRefs = (): readonly string[] => [
		...new Set([...sourceRefs(), ...twinRefs.current]),
	];
	const sourceRefs = (): readonly string[] => {
		if (annotating?.base) return annotating.refs;
		const item = items.current.find((i) => i.key === annotating?.key);
		return item ? withheldRefs(item) : (annotating?.refs ?? []);
	};

	/**
	 * 标注层里有打码时，原图立即登记为不可发送（同一张图的其他未打码版本由服务端一并登记）：切线程、关页面、别的设备接手都不会
	 * 把它发出去。撤销打码从全部版本上撤回这次加的标记，别处加的不动；撤销过的标记不能再用，重画时换一个。
	 */
	const onRedactedChange = (redacted: boolean) => {
		const refs = annotatedRefs();
		const mark = redactMark.current;
		if (refs.length === 0 || redacted === (mark !== null)) return;
		if (mark === null) {
			redactMark.current = newWithholdMark();
			noteDrawing(redactMark.current, true);
			withholdAttachments(draftId, refs, [redactMark.current]);
		} else {
			withdrawRedaction();
		}
	};

	/** 这次打码没有完成：作废它的标记。没存上时图片仍不可发送，主人可以在附件条上放弃它。 */
	const withdrawRedaction = () => {
		const marks = redactMark.current ? [redactMark.current] : [];
		if (copyKey.current?.redacted) marks.push(`copy:${copyKey.current.key}`);
		redactMark.current = null;
		copyKey.current = null;
		void withdrawMarks(draftId, annotatedRefs(), marks).then(
			() => {
				for (const m of marks) noteDrawing(m, false);
			},
			() => undefined,
		);
	};

	const closeAnnotator = () => {
		setAnnotating(null);
	};

	/**
	 * 标注完成：副本替换原附件（原图摘出草稿、删除上传，不随消息发送），输入框里指向原图的占位改指副本；
	 * 草稿里不再留任何引用原图的占位或附件 id。替换成功才关掉标注层；没替换（副本超限、原附件已不在）时返回原因，
	 * 标注层保留编辑供重试，原图不再可发送。
	 * 副本的来源在服务端存好之前副本不进草稿：没存上时抛出，标注层显示原因，可以再点「完成」。
	 * 放进草稿之前先与服务端对齐：别的设备改过草稿时输入框换成那一版，原图可能已不在里面，这时副本加在末尾并说明；
	 * 那一版里没打码的图由来源关系标为不可发送。
	 */
	const finishAnnotation = async (
		file: File,
		redacted: boolean,
	): Promise<string | undefined> => {
		const cur = annotating;
		if (!cur) return;
		// 上一次「完成」登记了来源但没放进草稿（应答丢了、副本超限）：重试时还是同一份副本，不另算一次打码
		if (copyKey.current?.redacted !== redacted) {
			copyKey.current = { key: newAttachmentKey(), redacted };
			if (redacted) await findTwins(cur.key, cur.src);
		}
		const { key } = copyKey.current;
		const twins = redacted ? twinRefs.current : [];
		const marks = [
			...cur.interrupted,
			...(redactMark.current ? [redactMark.current] : []),
		];
		await recordDerivation(
			draftId,
			{ key, name: file.name },
			{
				refs: redacted ? annotatedRefs() : sourceRefs(),
				redacted,
				marks,
			},
		);
		if (redacted) for (const m of marks) noteDrawing(m, false);
		await settleComposerSync(draftId);
		// 对齐时换上的附件由 effect 放进附件条，先让它落地
		flushSync(() => undefined);
		const inFlight =
			getComposerDraft(draftId).inFlight?.keys.includes(cur.key) === true;
		const source = items.current.find((i) => i.key === cur.key);
		const { refused, appended } = att.replace(cur.key, key, file, {
			keepUpload: inFlight,
			untraced: source && untraceable(source),
		});
		if (refused !== undefined) {
			setAnnotating({ ...cur, refused: true });
			return refused;
		}
		redactMark.current = null;
		copyKey.current = null;
		closeAnnotator();
		// 另一台设备也打过码：这份缺它遮的地方，或原图上还有没画完的打码
		const held = withheldMarks(getWithheld(draftId), { key }).length > 0;
		if (redacted && held)
			showToast({ text: t("imageAnnotator.partial", { name: file.name }) });
		else if (appended)
			showToast({
				text: t(
					redacted
						? "imageAnnotator.appendedRedacted"
						: "imageAnnotator.appended",
				),
			});
		const names = items.current
			.filter((i) => twins.includes(i.key))
			.map((i) => i.name);
		if (names.length > 0)
			showToast({
				text: t("imageAnnotator.twins", {
					names: names.join(t("attachments.nameSep")),
				}),
			});
		const unsure = [...unsureImages(draftId)].filter(
			([k]) => !cur.unsure.has(k),
		);
		if (unsure.length > 0)
			showToast({
				text: t("attachments.unsureNotice", {
					names: unsure.map(([, name]) => name).join(t("attachments.nameSep")),
				}),
			});
		const { tokens: table } = getComposerDraft(draftId);
		patchComposerDraft(draftId, {
			tokens: table.map((x) =>
				(x.kind === "image" || x.kind === "file") && x.key === cur.key
					? { ...x, key }
					: x,
			),
		});
		// 原图不能随撤销回来
		clearDraftHistory(draftId);
	};

	const editor: ImageEdit | null = annotating && {
		id: annotating.base ? "copy" : "item",
		src: annotating.src,
		name: annotating.name,
		canRedact: true,
		notice: (
			<ImageHistoryNote
				threadId={draftId}
				refs={annotating.refs}
				src={annotating.src}
				item={att.items.find((i) => i.key === annotating.key)}
			/>
		),
		origin: annotating.origin,
		resumes: annotating.interrupted.length > 0,
		onUseOriginal: annotating.base
			? () => {
					withdrawRedaction();
					open(annotating.key, true);
				}
			: undefined,
		onCancel: () => {
			if (annotating.refused) removeOriginal(annotating.key);
			closeAnnotator();
		},
		onDone: finishAnnotation,
		// 副本被拒时原图已经移除，退出没有要决定的
		redactedExit: annotating.refused
			? undefined
			: {
					onRemove: () => {
						removeOriginal(annotating.key);
						closeAnnotator();
					},
					onKeep: () => {
						withdrawRedaction();
						closeAnnotator();
					},
				},
		onRedactedChange,
	};
	return { open, editor };
}
