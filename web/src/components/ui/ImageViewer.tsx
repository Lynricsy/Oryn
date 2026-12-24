/**
 * 应用内图片查看器：基于 `ImageLightbox` 渲染（只用 `<img>` 显示，不导航到原始字节、不新开窗口，
 * 因此即便图片数据可疑也不会成为同源的活动文档）。
 * 同时支持单图（`src` + `alt`）与多图画廊（`images` + `initialIndex`）。
 *
 * 「标注副本」（T28）：在线程页（路由带 `threadId`）里打开时，顶栏可把当前图片标注成一份副本，作为新附件放进这个线程的草稿
 * （原图不动，也不随消息发送）。调用方可用 `onAnnotate` 接管（如输入区附件条：副本替换附件），传 `null` 关掉入口。
 */
import {
	type HTMLAttributeReferrerPolicy,
	lazy,
	type ReactNode,
	Suspense,
	useState,
} from "react";
import { useTranslation } from "react-i18next";
import { useParams } from "react-router";
import { knownFileId, originOfChatImage } from "../../lib/chat-image-origin";
import { enqueueComposerFiles } from "../../state/composer-drafts";
import { showToast } from "../../state/toasts";
import { uiStore } from "../../state/ui";
import { setFileOrigin } from "../../state/withheld";
import { ImageLightbox, type LightboxImage } from "./ImageLightbox";

export type { LightboxImage };

// 标注器只在点「标注副本」时才需要：按需加载，不进各处图片预览的首包
const ImageAnnotator = lazy(() =>
	import("../composer/ImageAnnotator").then((m) => ({
		default: m.ImageAnnotator,
	})),
);

/**
 * 能打开大图、因而可能标注的每个入口。标注出的副本要登记来源，打码才拦得住原图；加一个入口就在这里加一项，
 * `ImageViewer.entries.test.tsx` 要求每一项都说明来源怎样认到。
 */
export type ImageEntry =
	| "composer"
	| "queue"
	| "message"
	| "messageAttachment"
	| "markdown"
	| "tool"
	| "askForm"
	| "sessionTree"
	| "library"
	| "filePreview"
	| "notebook"
	| "embed"
	| "share";

/** 「标注副本」：函数接管（参数是图片序号），`null` 关掉；省略时在线程页里把副本放进草稿。 */
type AnnotateProp = ((index: number) => void) | null;

export type ImageViewerProps = { entry: ImageEntry } & (
	| {
			src: string;
			alt: string;
			caption?: string;
			filename?: string;
			referrerPolicy?: HTMLAttributeReferrerPolicy;
			onClose: () => void;
			onAnnotate?: AnnotateProp;
			images?: undefined;
			initialIndex?: undefined;
			onIndexChange?: undefined;
	  }
	| {
			images: readonly LightboxImage[];
			initialIndex?: number;
			onClose: () => void;
			onIndexChange?: (index: number) => void;
			onAnnotate?: AnnotateProp;
			src?: undefined;
			alt?: undefined;
			caption?: undefined;
			filename?: undefined;
			referrerPolicy?: undefined;
	  }
);

export function ImageViewer(props: ImageViewerProps): ReactNode {
	const { t } = useTranslation();
	const { threadId } = useParams();
	const images: readonly LightboxImage[] = props.images ?? [
		{
			src: props.src,
			alt: props.alt,
			caption: props.caption,
			filename: props.filename,
			referrerPolicy: props.referrerPolicy,
		},
	];
	const [annotating, setAnnotating] = useState<LightboxImage | null>(null);
	const onAnnotate =
		props.onAnnotate === undefined
			? threadId
				? (index: number) => setAnnotating(images[index] ?? null)
				: undefined
			: (props.onAnnotate ?? undefined);
	if (annotating && threadId) {
		const name =
			annotating.filename || annotating.caption || annotating.alt || "image";
		return (
			<Suspense fallback={null}>
				<ImageAnnotator
					src={annotating.src}
					name={name}
					origin={
						knownFileId(annotating.src, annotating.origin)
							? "chat"
							: "chatUnknown"
					}
					// 取消回到查看器
					onCancel={() => setAnnotating(null)}
					onDone={async (file, redacted) => {
						setFileOrigin(
							file,
							await originOfChatImage(
								annotating.src,
								annotating.origin,
								redacted,
							),
						);
						enqueueComposerFiles(threadId, [file]);
						uiStore.getState().setThreadTab("agent");
						showToast({ text: t("imageAnnotator.added") });
						props.onClose();
						return undefined;
					}}
				/>
			</Suspense>
		);
	}
	return (
		<ImageLightbox
			entry={props.entry}
			images={images}
			initialIndex={props.initialIndex}
			onClose={props.onClose}
			onIndexChange={props.onIndexChange}
			onAnnotate={onAnnotate}
		/>
	);
}
