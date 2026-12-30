/**
 * 结果里的音视频（omp 19.5 起 `read` 在 GPT-6.3 Astra 上返回原生音频块与视频引用块，`video_read` 回给模型帧与音频片段）。
 * 音频：转录条目里是 `blob:sha256:<hex>` 引用，第一次点播放时取回、按块声明的类型包成对象 URL（不依赖服务端的
 * Content-Type）；实时帧里的内联 base64 已被控制面裁掉（`orynElided`），此时有源文件路径就放 orb 上的文件，否则提示
 * 回合入库后再听。视频：本体留在 orb 上，宿主给了 `orbFileUrl` 且知道绝对路径时内嵌播放（`preload="none"`），
 * 否则显示联系表预览；下面一行是时长、分辨率、帧率与有无声音。
 */
import { type CSSProperties, type ReactNode, useState } from "react";
import { useTranslation } from "react-i18next";
import { rawFetch } from "../api/client";
import { Icon } from "../components/ui/icons";
import { type AssetUrls, useAssetUrls } from "../lib/asset-urls";
import { formatBytes } from "../lib/format";
import { imageSrc } from "../lib/image-src";
import { AudioPlayer } from "./audio-player";
import { Badge, Note, PathText } from "./parts";
import { formatClock } from "./tools/desktop-record";
import type {
	ToolRenderHost,
	ToolResultAudio,
	ToolResultLike,
	ToolResultVideo,
} from "./types";
import { isLocalMediaPath, resultAudiosOf, resultVideosOf } from "./util";

const BLOB_REF = /^blob:sha256:([0-9a-f]{64})$/;
const DATA_URL = /^data:([^;,]+)(?:;[^,]*)?;base64,(.*)$/s;

/** 浏览器 `<audio>` 能放的类型（无头 `audio/pcm` 不在内）。 */
const PLAYABLE_AUDIO: Readonly<Record<string, true>> = {
	"audio/mpeg": true,
	"audio/mp3": true,
	"audio/wav": true,
	"audio/wave": true,
	"audio/x-wav": true,
	"audio/mp4": true,
	"audio/m4a": true,
	"audio/x-m4a": true,
	"audio/aac": true,
	"audio/ogg": true,
	"audio/opus": true,
	"audio/webm": true,
	"audio/flac": true,
	"audio/x-flac": true,
};

/** 规范化后的可播放音频类型；不可播放返回 null。 */
export function playableAudioMime(mimeType: string): string | null {
	const mime = mimeType.split(";")[0]?.trim().toLowerCase() ?? "";
	return PLAYABLE_AUDIO[mime] === true ? mime : null;
}

/** `data:<mime>;base64,<data>` 拆成类型与 base64；不是 base64 data URL 时 null。 */
export function parseDataUrl(
	url: string,
): { mimeType: string; data: string } | null {
	const m = DATA_URL.exec(url);
	return m ? { mimeType: m[1] ?? "", data: m[2] ?? "" } : null;
}

const BASE64 = /^[A-Za-z0-9+/=\s]*$/;

/**
 * 取回外置成 blob 的 data URL：omp 把 `video_read` 输出里的 `image_url` / `audio_url` 整串按 UTF-8 文本存进
 * blob（`externalizeImageDataUrlSync`），与音频块、图片块存解码后的原始字节不同。取回文本后校验是 base64 data URL。
 */
export async function fetchDataUrlBlob(
	url: string,
): Promise<{ mimeType: string; data: string }> {
	const d = parseDataUrl((await (await rawFetch(url)).text()).trim());
	if (!d || !BASE64.test(d.data)) throw new Error("blob is not a data URL");
	return d;
}

/**
 * 音频数据的取回函数：blob 引用取回后按 `mime` 包成对象 URL（`dataUrlBlob` 时 blob 里是 data URL 文本，
 * 取回后按其中的类型给 data 地址）；内联 base64 直接给 data URL；空串（实时帧里已裁掉）或类型放不了时 null。
 */
export function audioLoader(
	data: string,
	mimeType: string,
	blob: AssetUrls["blob"],
	dataUrlBlob = false,
): (() => Promise<string>) | null {
	const mime = playableAudioMime(mimeType);
	if (!mime || !data) return null;
	const m = BLOB_REF.exec(data);
	if (m) {
		const url = blob(m[1] ?? "");
		if (dataUrlBlob)
			return async () => {
				const d = await fetchDataUrlBlob(url);
				const real = playableAudioMime(d.mimeType);
				if (!real) throw new Error(`unplayable ${d.mimeType}`);
				return `data:${real};base64,${d.data}`;
			};
		return async () => {
			const bytes = await (await rawFetch(url)).blob();
			return URL.createObjectURL(new Blob([bytes], { type: mime }));
		};
	}
	if (!BASE64.test(data)) return null;
	return () => Promise.resolve(`data:${mime};base64,${data}`);
}

/** orb 上能内嵌播放的地址：宿主给了 `orbFileUrl` 且是绝对路径或 `~/…`。 */
function orbSrc(
	path: string | null | undefined,
	host: ToolRenderHost | undefined,
): string | null {
	if (!host?.orbFileUrl || !path) return null;
	if (!path.startsWith("~/") && !isLocalMediaPath(path)) return null;
	return host.orbFileUrl(path);
}

/**
 * 媒体块 `sourcePath` 在 orb 上的路径：绝对路径原样；会话 `local://` 地址交给宿主解析（omp 为交给模型的音视频
 * 在会话里留的持久副本）；其它（解析不了）null。
 */
function sourceOnOrb(
	sourcePath: string | undefined,
	host: ToolRenderHost | undefined,
): string | null {
	if (!sourcePath) return null;
	if (isLocalMediaPath(sourcePath)) return sourcePath;
	return host?.localPath?.(sourcePath) ?? null;
}

/** orb 上的音频：依次试 `srcs`，一个加载失败就换下一个的播放器，全都失败时显示 `failed`。 */
function OrbAudio({
	srcs,
	duration,
	failed,
}: {
	srcs: readonly string[];
	duration?: number;
	failed: ReactNode;
}): ReactNode {
	const [src, ...rest] = srcs;
	if (!src) return failed;
	return (
		<AudioPlayer
			key={src}
			src={src}
			duration={duration}
			failed={
				rest.length > 0 ? (
					<OrbAudio srcs={rest} duration={duration} failed={failed} />
				) : (
					failed
				)
			}
		/>
	);
}

/** 一段音频：能取回就给播放器，放不了时说明原因。 */
export function MediaAudio({
	data,
	mimeType,
	duration,
	elided,
	dataUrlBlob,
	paths = [],
	host,
}: {
	data: string;
	mimeType: string;
	duration?: number;
	/** 实时帧里被裁掉的 base64 字节数。 */
	elided?: number;
	/** blob 引用里存的是 data URL 文本（`video_read` 的 `audio_url`）。 */
	dataUrlBlob?: boolean;
	/** 数据不在时依次试放的 orb 文件（会话里的持久副本在前，原文件在后；绝对路径或 `~/…`）。 */
	paths?: readonly (string | null | undefined)[];
	host?: ToolRenderHost;
}): ReactNode {
	const { t } = useTranslation();
	const assets = useAssetUrls();
	const failed = <Note tone="err">{t("toolRender.media.audioFailed")}</Note>;
	const load = audioLoader(data, mimeType, assets.blob, dataUrlBlob);
	if (load)
		return (
			<AudioPlayer
				key={data.slice(0, 80)}
				load={load}
				duration={duration}
				failed={failed}
			/>
		);
	// 数据不在（实时帧里已裁掉）或放不了（无头 PCM）时，源文件还在 orb 上就放它
	const srcs = [
		...new Set(
			paths.map((p) => orbSrc(p, host)).filter((s): s is string => s !== null),
		),
	];
	if (srcs.length > 0)
		return <OrbAudio srcs={srcs} duration={duration} failed={failed} />;
	if (!playableAudioMime(mimeType))
		return <Note>{t("toolRender.media.unplayable", { type: mimeType })}</Note>;
	return (
		<Note>
			{elided
				? t("toolRender.media.elided", {
						size: formatBytes(Math.floor((elided * 3) / 4)),
					})
				: t("toolRender.media.noAudio")}
		</Note>
	);
}

/** 视频的一行事实：时长、分辨率、帧率、有无声音（`sound` 是有声 / 无声两个标签）。 */
function videoFacts(
	v: ToolResultVideo["metadata"],
	sound: { on: string; off: string },
): string[] {
	if (!v) return [];
	const out: string[] = [];
	if (v.durationSeconds !== undefined && Number.isFinite(v.durationSeconds))
		out.push(formatClock(v.durationSeconds * 1000));
	if (v.width && v.height) out.push(`${v.width}×${v.height}`);
	if (v.sourceFps) out.push(`${Number(v.sourceFps.toFixed(2))} fps`);
	if (v.hasAudio !== undefined) out.push(v.hasAudio ? sound.on : sound.off);
	return out;
}

/** 放映框尺寸：知道分辨率时按它预留宽高比（最高 15rem、不超过卡片宽）。 */
function frameStyle(v: ToolResultVideo["metadata"]): CSSProperties | undefined {
	if (!v?.width || !v.height) return undefined;
	return {
		aspectRatio: `${v.width} / ${v.height}`,
		width: `min(100%, ${(15 * v.width) / v.height}rem)`,
	};
}

/**
 * 一个视频引用：能放就内嵌播放，否则联系表预览；下接文件、id 与事实行。播放依次试会话里的持久副本
 * （`sourcePath`，多为 `local://`）与原文件（`path`），都加载失败时退回预览。
 */
export function MediaVideo({
	video,
	path,
	host,
}: {
	/** eval 生成的视频只有保存路径，没有 read 的 videoId 与探测信息。 */
	video: Pick<ToolResultVideo, "sourcePath" | "metadata" | "preview"> & {
		videoId?: string;
	};
	/** 原文件的绝对路径（`read` 的 `resolvedPath`）：持久副本放不了时再试它，也是事实行里显示的路径。 */
	path?: string | null;
	host?: ToolRenderHost;
}): ReactNode {
	const { t } = useTranslation();
	const assets = useAssetUrls();
	const [attempt, setAttempt] = useState(0);
	const kept = sourceOnOrb(video.sourcePath, host);
	const candidates = [
		...new Set(
			[orbSrc(kept, host), orbSrc(path, host)].filter(
				(s): s is string => s !== null,
			),
		),
	];
	const src = candidates[attempt] ?? null;
	const failed = candidates.length > 0 && src === null;
	const shownPath = path ?? kept;
	const preview = video.preview
		? imageSrc(video.preview.data, video.preview.mimeType, assets.blob)
		: null;
	const facts = videoFacts(video.metadata, {
		on: t("toolRender.media.hasAudio"),
		off: t("toolRender.media.silent"),
	});
	return (
		<div className="tv-media-video">
			{src ? (
				// biome-ignore lint/a11y/useMediaCaption: 交给模型看的视频没有字幕轨
				<video
					key={src}
					className="tv-rec-frame"
					style={frameStyle(video.metadata)}
					src={src}
					controls
					preload="none"
					aria-label={t("toolRender.media.video")}
					onError={() => setAttempt((a) => a + 1)}
				/>
			) : preview ? (
				<img
					className="tv-img tv-media-sheet"
					src={preview}
					alt={t("toolRender.media.previewGrid")}
				/>
			) : (
				<div className="tv-rec-frame tv-rec-poster">
					<span className="tv-rec-poster-icon" aria-hidden="true">
						<Icon name="videoCamera" size={20} />
					</span>
					<span>{t("toolRender.media.storedInOrb")}</span>
				</div>
			)}
			{failed && <Note tone="err">{t("toolRender.media.videoFailed")}</Note>}
			<div className="tv-rec-caption">
				<Icon name="videoCamera" size={11} />
				{shownPath ? (
					<PathText path={shownPath} />
				) : (
					<span>{video.sourcePath}</span>
				)}
				{video.videoId && <Badge>{video.videoId}</Badge>}
				{facts.length > 0 && (
					<span className="tv-faint">{facts.join(" · ")}</span>
				)}
			</div>
		</div>
	);
}

/** 结果里全部的音视频块；没有时不渲染。`path` 是源文件的绝对路径（`read` 的 `resolvedPath`）。 */
export function ResultMedia({
	result,
	path,
	host,
}: {
	result: ToolResultLike | undefined;
	path?: string | null;
	host?: ToolRenderHost;
}): ReactNode {
	const audios = resultAudiosOf(result);
	const videos = resultVideosOf(result);
	if (audios.length === 0 && videos.length === 0) return null;
	return (
		<div className="tv-media">
			{videos.map((v) => (
				<MediaVideo key={v.videoId} video={v} path={path} host={host} />
			))}
			{audios.map((a: ToolResultAudio, i) => (
				<MediaAudio
					key={i}
					data={a.data}
					mimeType={a.mimeType}
					duration={a.durationSeconds}
					elided={a.orynElided}
					paths={[sourceOnOrb(a.sourcePath, host), path]}
					host={host}
				/>
			))}
		</div>
	);
}

/** 结果里有没有音视频块。 */
export function hasResultMedia(result: ToolResultLike | undefined): boolean {
	return resultAudiosOf(result).length > 0 || resultVideosOf(result).length > 0;
}
