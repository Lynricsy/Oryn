/**
 * 内嵌媒体（M51）：`![说明](本地媒体路径)` 与 http(s) 的视频 / 音频，不论位置都内嵌。
 *
 * 来源优先级：该条目 `Entry.embeds` 里 target 精确相等的快照 → `assets.blob(sha)`（分享页自动换成公开地址）；
 * 没有快照时活读线程 orb 上的文件（`useLocalFile`，只读页不活读）；http(s) 目标直接用地址（`referrerPolicy=no-referrer`）。
 * 都没有时是「不可用」占位：显示文件名，悬停看路径。Space 协调者的回复（`env.libraryOnly`）只有快照，没有时显示统一的说明。
 *
 * - 图片：`<img>`，点击进正文的灯箱画廊（`Markdown` 统一处理）。SVG 不直接加载（blob / 文件接口都不内联 SVG）：
 *   取回文本清洗后（`lib/svg-image.ts`）作 `data:` 图片显示。
 * - 视频：可见时取封面，按宽高比预留放映框（默认 16:9）；播放失败时给说明，本地文件再给「在文件中打开」。
 * - 音频：原生播放条，下面一行文件名。
 * 流式中还在长的段不挂载（`live`），只显示文件名占位，不发请求。
 */
import { useQuery } from "@tanstack/react-query";
import { type ReactNode, useState } from "react";
import { useTranslation } from "react-i18next";
import { useAssetUrls } from "../../lib/asset-urls";
import {
	fileNameOf,
	type MediaKind,
	type MediaType,
	mediaKindOfMime,
} from "../../lib/embed-target";
import { loadSvg } from "../../lib/svg-image";
import { threadVideoPreviewUrl } from "../../lib/thread-orb";
import { Icon, type IconName } from "../ui/icons";
import {
	type EmbedEnv,
	keptAsleep,
	openEnvFile,
	snapshotOf,
	useLocalFile,
} from "./env";
import { SourceNote } from "./SourceNote";
import { VideoPlayer } from "./VideoPlayer";

const KIND_ICON: Record<MediaKind, IconName> = {
	image: "image",
	video: "videoCamera",
	audio: "waveform",
};

export type MediaSource =
	/** `paths`：目标可能指的路径（`localPaths`） */
	{ kind: "local"; paths: readonly string[] } | { kind: "http"; url: string };

const NO_PATHS: readonly string[] = [];

/** 不可用 / 还没挂载时的占位：图标 + 文件名，悬停看路径。 */
export function MediaPlaceholder({
	kind,
	name,
	hint,
	unavailable,
}: {
	kind: MediaKind;
	name: string;
	hint: string;
	unavailable: boolean;
}): ReactNode {
	const { t } = useTranslation();
	return (
		<span
			data-embed-media="missing"
			data-pending={unavailable ? undefined : ""}
			className="md-embed-missing"
			title={unavailable ? t("embed.unavailableAt", { path: hint }) : hint}
		>
			<Icon name={KIND_ICON[kind]} size={14} className="shrink-0" />
			<span className={unavailable ? "line-through decoration-1" : undefined}>
				{name}
			</span>
			{unavailable && <span className="sr-only">{t("embed.unavailable")}</span>}
		</span>
	);
}

/** Space 协调者的回复里不能显示的媒体：同一句说明，不写路径，也不说文件是否存在。 */
function MediaBlocked({
	kind,
	label,
}: {
	kind: MediaKind;
	label: string;
}): ReactNode {
	const { t } = useTranslation();
	return (
		<span data-embed-media="blocked" className="md-embed-missing">
			<Icon name={KIND_ICON[kind]} size={14} className="shrink-0" />
			<span>
				{label
					? t("embed.libraryOnlyNamed", { name: label })
					: t("embed.libraryOnly")}
			</span>
		</span>
	);
}

export function EmbedMedia({
	env,
	target,
	source,
	media,
	alt,
	title,
	solo,
	live,
	eager = false,
}: {
	env: EmbedEnv;
	/** agent 写的原始目标（快照按它对号） */
	target: string;
	source: MediaSource;
	media: MediaType;
	alt: string;
	title?: string;
	solo: boolean;
	live: boolean;
	/** 图片在屏幕外也马上载入 */
	eager?: boolean | undefined;
}): ReactNode {
	const { t } = useTranslation();
	const assets = useAssetUrls();
	const snap = source.kind === "local" ? snapshotOf(env, target) : undefined;
	const libraryUrl = snap ? undefined : env.libraryUrl?.(target);
	const file = useLocalFile(
		env,
		source.kind === "local" ? source.paths : NO_PATHS,
		source.kind === "local" &&
			!env.snapshotOnly &&
			!env.libraryOnly &&
			!snap &&
			!libraryUrl &&
			!live,
		!live && (!!snap || libraryUrl !== undefined),
		snap?.name,
		media.kind === "video",
	);
	const raw = source.kind === "local" ? file.written : source.url;
	const library =
		libraryUrl !== undefined || (snap && raw.startsWith("~/library/"));
	const name = fileNameOf(
		source.kind === "local" ? raw : raw.replace(/[?#].*$/, ""),
	);
	const kind = (snap && mediaKindOfMime(snap.mime)) || media.kind;
	const src = snap
		? assets.blob(snap.sha256)
		: source.kind === "http"
			? source.url
			: (libraryUrl ?? file.url);
	const [failed, setFailed] = useState<string | null>(null);
	if (live || (!src && file.pending))
		return (
			<MediaPlaceholder
				kind={kind}
				name={alt || name}
				hint={raw}
				unavailable={false}
			/>
		);
	if (!src && env.libraryOnly) return <MediaBlocked kind={kind} label={alt} />;
	if (!src && source.kind === "local" && keptAsleep(env))
		return (
			<MediaPlaceholder
				kind={kind}
				name={t("embed.asleep", { name })}
				hint={raw}
				unavailable={false}
			/>
		);
	if (!src || (failed === src && kind === "image"))
		return <MediaPlaceholder kind={kind} name={name} hint={raw} unavailable />;
	const wrap = solo ? "md-embed md-embed-block" : "md-embed";
	const svg = (snap?.mime ?? media.mime) === "image/svg+xml";
	const onError = () => setFailed(src);
	// 本地文件放不了时的出路：在文件面板打开（只读页与没有路径时不给）
	const openFile =
		source.kind === "local" && !env.readOnly && !library && file.path
			? () => openEnvFile(env, file.path ?? "")
			: undefined;
	return (
		<span className={wrap} data-embed-media={kind}>
			{kind === "image" ? (
				svg ? (
					<SvgImage src={src} alt={alt} title={title} name={name} hint={raw} />
				) : (
					<img
						src={src}
						alt={alt}
						title={title}
						data-filename={source.kind === "local" ? name : undefined}
						loading={eager ? "eager" : "lazy"}
						referrerPolicy="no-referrer"
						onError={onError}
					/>
				)
			) : failed === src ? (
				<MediaFailed
					kind={kind}
					name={name}
					hint={raw}
					onOpen={openFile}
					download={library && !env.readOnly ? src : undefined}
				/>
			) : kind === "video" ? (
				<VideoPlayer
					key={src}
					className="md-embed-video"
					maxHeightRem={20}
					source={
						snap
							? { kind: "snapshot", url: src }
							: source.kind === "http"
								? { kind: "http", url: src }
								: libraryUrl
									? { kind: "library", url: src }
									: {
											kind: "orb",
											url: src,
											frameUrl: threadVideoPreviewUrl(env.threadId, src),
										}
					}
					label={alt || name}
					onError={onError}
				/>
			) : (
				<EmbedAudio src={src} label={alt || name} onError={onError} />
			)}
			{kind !== "image" && failed !== src && (
				<span className="md-embed-caption" title={raw}>
					{alt || name}
				</span>
			)}
			{snap?.sourceThreadId && (
				<span className="md-embed-caption">
					<SourceNote threadId={snap.sourceThreadId} />
				</span>
			)}
		</span>
	);
}

function EmbedAudio({
	src,
	label,
	onError,
}: {
	src: string;
	label: string;
	onError(): void;
}): ReactNode {
	return (
		// biome-ignore lint/a11y/useMediaCaption: agent 产出的音频没有字幕轨可配
		<audio
			className="md-embed-audio"
			src={src}
			controls
			preload="metadata"
			aria-label={label}
			onError={onError}
		/>
	);
}

/** 视频 / 音频加载失败：说明 + 本地文件的「在文件中打开」。 */
function MediaFailed({
	kind,
	name,
	hint,
	onOpen,
	download,
}: {
	kind: MediaKind;
	name: string;
	hint: string;
	onOpen?(): void;
	download?: string;
}): ReactNode {
	const { t } = useTranslation();
	return (
		<span className="md-embed-failed" title={hint}>
			<Icon name={KIND_ICON[kind]} size={18} className="text-faint" />
			<span>
				{kind === "video"
					? t("embed.videoFailed", { name })
					: t("embed.audioFailed", { name })}
			</span>
			{download && (
				<a className="md-embed-action" href={download} download={name}>
					{t("embed.download")}
				</a>
			)}
			{onOpen && (
				<button type="button" className="md-embed-action" onClick={onOpen}>
					{t("embed.openInFiles")}
				</button>
			)}
		</span>
	);
}

/** SVG：取回文本、清洗后作 `data:` 图片显示（`<img>` 里的 SVG 不执行脚本、不加载外部资源）。 */
function SvgImage({
	src,
	alt,
	title,
	name,
	hint,
}: {
	src: string;
	alt: string;
	title?: string;
	name: string;
	hint: string;
}): ReactNode {
	const q = useQuery({
		queryKey: ["embed-svg", src],
		queryFn: () => loadSvg(src),
		staleTime: Number.POSITIVE_INFINITY,
		retry: false,
	});
	if (q.data)
		return <img src={q.data} alt={alt} title={title} data-filename={name} />;
	return (
		<MediaPlaceholder
			kind="image"
			name={name}
			hint={hint}
			unavailable={q.isError}
		/>
	);
}
