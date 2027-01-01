/**
 * 提问卡里能点开的图：题干、选项与说明里的都走这里，不管里面是文件、网页图片还是 SVG。
 *
 * - 点图、或键盘聚焦后回车，在灯箱里看原图；同一题各选项的图一起翻着看。只看图，不选也不交；
 * - 载入后记下横竖：选项据此决定一行一张还是并排（{@link useOptionTiles}），同一张图再画时一开始就排对；
 * - 排法变了的那一下，这张卡短时间不接点击，免得点到刚挪过来的选项。
 */
import {
	createContext,
	type MouseEvent,
	type ReactNode,
	type SyntheticEvent,
	useContext,
	useLayoutEffect,
	useMemo,
	useRef,
	useSyncExternalStore,
} from "react";
import { useTranslation } from "react-i18next";
import { useParams } from "react-router";
import {
	type AskToken,
	allPictured,
	PICTURE_TILES,
	pictureSource,
} from "../../lib/ask-refs";
import { ConversationThreadContext } from "../../lib/conversation-thread";
import { SVG_THEME_VARS } from "../../lib/svg-theme";
import { viewPictures } from "../../state/viewing-pictures";
import type { LightboxImage } from "../ui/ImageLightbox";
import { Icon } from "../ui/icons";
import { SETTLE_MS } from "../ui/twice";
import "./ask-picture.css";

type Shape = "wide" | "tall" | "small" | "strip" | "none";

/** 原图不超过这么大的（图标、小徽章）照原样放，不拉满 */
const SMALL = 240;

function shapeOf(width: number, height: number, vector: boolean): Shape {
	// 没写尺寸的 SVG 量不出来
	if (!width || !height) return "wide";
	const ratio = width / height;
	if (ratio <= 1.1) return !vector && height <= SMALL ? "small" : "tall";
	// 矢量图没有原样大小可言，照宽图拉满
	if (vector) return "wide";
	return width <= SMALL ? "small" : ratio > 2.5 ? "strip" : "wide";
}

const shapes = new Map<string, Shape>();
const watching = new Set<() => void>();

function subscribe(changed: () => void): () => void {
	watching.add(changed);
	return () => watching.delete(changed);
}

function setShape(id: string, shape: Shape): void {
	if (shapes.get(id) === shape) return;
	shapes.set(id, shape);
	for (const changed of watching) changed();
}

/** 图属于哪条对话，由 `AskScope` 给：不同对话里同名的文件不是一张图。 */
export const PictureScopeContext = createContext("");

const pictureId = (scope: string, source: string) => `${scope}\n${source}`;

/** 里面不是 `<img>` 的（内联 SVG）自己报大小；读不到时报 null。 */
export const PictureSizeContext = createContext<
	((size: { width: number; height: number } | null) => void) | undefined
>(undefined);

/** 内联的 SVG 换成图片地址：主题变量在图片里取不到，换成此刻的值。 */
function svgSource(svg: SVGSVGElement): string {
	const copy = svg.cloneNode(true) as SVGSVGElement;
	const now = getComputedStyle(svg);
	copy.style.color = now.color;
	for (const name of Object.keys(SVG_THEME_VARS))
		copy.style.setProperty(name, now.getPropertyValue(name));
	const box = svg.viewBox?.baseVal;
	if (box?.width && !copy.hasAttribute("width")) {
		copy.setAttribute("width", String(box.width));
		copy.setAttribute("height", String(box.height));
	}
	return `data:image/svg+xml;charset=utf-8,${encodeURIComponent(
		new XMLSerializer().serializeToString(copy),
	)}`;
}

function imageOf(button: HTMLElement): LightboxImage | null {
	const host = button.parentElement;
	const name = button.dataset.askPicture || undefined;
	const img = host?.querySelector("img");
	if (img)
		return {
			src: img.currentSrc || img.src,
			alt: img.alt || name,
			caption: name,
			filename: img.dataset.filename,
			referrerPolicy: "no-referrer",
		};
	const svg = host?.querySelector<SVGSVGElement>("[role=img] svg");
	return svg ? { src: svgSource(svg), alt: name, caption: name } : null;
}

/** 一起翻着看的：选项的图是这一题全部选项的，题干的图是这段题干的。 */
function album(button: HTMLElement): HTMLElement[] {
	const option = button.closest("[data-ask-option-media]");
	const root = option
		? option.closest("fieldset, ul, [role=group]")
		: button.closest(".md");
	const all = root?.querySelectorAll<HTMLElement>(
		option
			? "[data-ask-option-media] [data-ask-picture]"
			: "[data-ask-picture]",
	);
	return all ? Array.from(all) : [button];
}

/** 排法刚变：手指下面可能换成了别的选项。键盘与数字键不看位置，照常；点图不作答，也照常。 */
function holdClicks(el: Element): void {
	const card = el.closest("[data-ask-card], form, fieldset, [role=group]");
	if (!card) return;
	const stop = (e: Event) => {
		if (e instanceof globalThis.MouseEvent && e.detail === 0) return;
		if (e.target instanceof Element && e.target.closest(".ask-pic")) return;
		e.preventDefault();
		e.stopPropagation();
	};
	card.addEventListener("click", stop, true);
	setTimeout(() => card.removeEventListener("click", stop, true), SETTLE_MS);
}

export function AskPicture({
	source,
	name,
	children,
}: {
	/** 写下的地址，或附件的令牌名（`pictureSource`） */
	source: string;
	/** 灯箱的标题与读屏名字：哪个选项，或图的说明 */
	name: string;
	children: ReactNode;
}): ReactNode {
	const { t } = useTranslation();
	const params = useParams();
	const threadId = useContext(ConversationThreadContext) ?? params.threadId;
	const id = pictureId(useContext(PictureScopeContext), source);
	const host = useRef<HTMLSpanElement>(null);
	const button = useRef<HTMLButtonElement>(null);
	const shape = useSyncExternalStore(subscribe, () => shapes.get(id));
	// 留位置时按宽图留：不是宽图的，载入后才会挪动下面的东西
	const placed = useRef(shape);
	useLayoutEffect(() => {
		const before = placed.current ?? "wide";
		placed.current = shape;
		if (host.current && shape && shape !== before) holdClicks(host.current);
	}, [shape]);
	const report = useMemo(
		() => (size: { width: number; height: number } | null) =>
			setShape(id, size ? shapeOf(size.width, size.height, true) : "none"),
		[id],
	);
	const open = (e: MouseEvent) => {
		// 图可能在能点的东西里面：只看图
		e.preventDefault();
		e.stopPropagation();
		const own = button.current;
		if (!own) return;
		const shown = album(own).flatMap((b) => {
			const image = imageOf(b);
			return image ? [{ b, image }] : [];
		});
		// 关掉后焦点回到这张图
		own.focus({ preventScroll: true });
		viewPictures({
			images: shown.map((s) => s.image),
			index: Math.max(
				0,
				shown.findIndex((s) => s.b === own),
			),
			threadId,
		});
	};
	return (
		<PictureSizeContext value={report}>
			{/* biome-ignore lint/a11y/noStaticElementInteractions: 点按接在这一层，键盘用盖在图上的按钮（它不接指针） */}
			{/* biome-ignore lint/a11y/useKeyWithClickEvents: 同上 */}
			<span
				ref={host}
				className="ask-pic"
				data-shape={shape ?? "wait"}
				data-lightbox-skip=""
				onClick={(e) => {
					if (
						e.target instanceof Element &&
						e.target.closest("img, [role=img]")
					)
						open(e);
				}}
				onLoadCapture={(e: SyntheticEvent) => {
					const img = e.target;
					if (img instanceof HTMLImageElement)
						setShape(
							id,
							shapeOf(
								img.naturalWidth,
								img.naturalHeight,
								/^data:image\/svg|\.svg(?:[?#]|$)/i.test(img.src),
							),
						);
				}}
				onErrorCapture={(e: SyntheticEvent) => {
					if (e.target instanceof HTMLImageElement) setShape(id, "none");
				}}
			>
				{children}
				{shape && shape !== "none" && (
					<button
						ref={button}
						type="button"
						data-ask-picture={name}
						aria-label={t("ui.viewPicture", {
							name: name || t("image.viewer"),
						})}
						className="ask-pic-open"
						onClick={open}
					>
						<span aria-hidden>
							<Icon name="zoomIn" size={12} />
						</span>
					</button>
				)}
			</span>
		</PictureSizeContext>
	);
}

/**
 * 每个选项各带一张图时怎么排：有宽图就一行一张、占满卡宽，都是竖图（或小图）才并排；还没载入的先按宽图。
 * 不是各带一张图的，用 `rows` 给的排法。
 */
export function useOptionTiles(
	parts: readonly { media: readonly AskToken[] }[],
	rows: string,
): { className: string; "data-ask-tiles": "" | "beside" | undefined } {
	const scope = useContext(PictureScopeContext);
	const tiled = allPictured(parts);
	const beside = useSyncExternalStore(subscribe, () => {
		if (!tiled) return false;
		const known = parts.flatMap(({ media }) => {
			const source = media[0] && pictureSource(media[0]);
			const shape = source && shapes.get(pictureId(scope, source));
			return shape && shape !== "none" ? [shape] : [];
		});
		return (
			known.length > 0 && known.every((s) => s === "tall" || s === "small")
		);
	});
	return {
		className: beside ? PICTURE_TILES : rows,
		"data-ask-tiles": beside ? "beside" : tiled ? "" : undefined,
	};
}
