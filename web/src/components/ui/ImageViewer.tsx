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
	type ReactNode,
	useEffect,
	useRef,
	useState,
} from "react";
import { useParams } from "react-router";
import { annotateImage } from "../../state/annotating";
import type { QueuedRef } from "../../state/queued-image";
import { ImageLightbox, type LightboxImage } from "./ImageLightbox";

export type { LightboxImage };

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

export type ImageViewerProps = {
	entry: ImageEntry;
	/** 图在哪条排队消息里：标注时跟着说明它去了哪 */
	queued?: QueuedRef;
} & (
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
	const [annotating, setAnnotating] = useState(false);
	const mounted = useRef(true);
	useEffect(() => {
		mounted.current = true;
		return () => {
			mounted.current = false;
		};
	}, []);
	const annotate = async (image: LightboxImage | undefined) => {
		if (!threadId || !image) return;
		setAnnotating(true);
		const done = await annotateImage({ threadId, image, queued: props.queued });
		// 标注器挂在 App 根上：打开它的地方可能已经不在了
		if (!mounted.current) return;
		// 取消回到查看器
		if (done) props.onClose();
		else setAnnotating(false);
	};
	const onAnnotate =
		props.onAnnotate === undefined
			? threadId
				? (index: number) => void annotate(images[index])
				: undefined
			: (props.onAnnotate ?? undefined);
	if (annotating) return null;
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
