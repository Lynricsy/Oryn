/**
 * `video_read` — GPT-6.3 Astra 原生视频工具的客户端执行（oryn-core `tools/video-read.ts`）：模型按 `video_id`
 * 取本会话附上或读过的视频的元数据（`action: "metadata"`），或某段时间的帧与音频（`action: "read"`）。
 * 交给模型的结构化输出在结果的 `providerMetadata.output`：元数据是 `{ duration_seconds, width, height,
 * source_fps?, has_audio }`，读取是 `{ frames?: [{ timestamp_seconds, image_url }], audio?: { start_seconds,
 * audio_url } }`，出错（未知 id、范围不合法）时是一句诊断。转录条目里帧与音频是 `blob:sha256:` 引用，blob 里存的是
 * 整串 data URL 的 UTF-8 文本（不是解码后的字节），取回文本、校验类型与 base64 后再显示；
 * 实时帧里的 data URL 已被控制面裁掉（空串 + `orynElided`），帧与音频要等回合入库后才显示。
 * 头部：视频 id 与所读区间、模态；读数是帧数与音频。输出段是帧缩略图（带时间戳）与音频片段播放器。
 */
import { type ReactNode, useEffect, useState } from "react";
import { useTranslation } from "react-i18next";
import { useAssetUrls } from "../../lib/asset-urls";
import { rasterMime } from "../../lib/image-src";
import { fetchDataUrlBlob, MediaAudio, parseDataUrl } from "../media";
import { Badge, ErrorBlock, Note, ResultImages } from "../parts";
import type {
	ToolRenderer,
	ToolRenderProps,
	ToolResultImage,
	ToolResultLike,
} from "../types";
import { isRecord, num, resultTextOf, str } from "../util";
import { formatClock } from "./desktop-record";

/** `providerMetadata` 里交给模型的输出；没有时 undefined。 */
function outputOf(result: ToolResultLike | undefined): unknown {
	const pm = result?.providerMetadata;
	return isRecord(pm) ? pm.output : undefined;
}

/** 秒数写成 `m:ss`；有小数时保留一位（`0:05.5`），先按十分位取整再拆（59.99 秒是 `1:00`）。 */
function clock(sec: number): string {
	const ticks = Math.round(sec * 10);
	const whole = formatClock(Math.floor(ticks / 10) * 1000);
	const tenth = ticks % 10;
	return tenth ? `${whole}.${tenth}` : whole;
}

/** 帧：时间戳，内联的图片块（data URL 直接拆出），或入库后的 blob 引用（取回后才是图片）；都没有时数据已被裁掉。 */
interface Frame {
	at: number | null;
	image: ToolResultImage | null;
	sha: string | null;
}

const BLOB_REF = /^blob:sha256:([0-9a-f]{64})$/;

/** data URL 里的栅格图（类型不在白名单时 null）。 */
function rasterOf(
	d: { mimeType: string; data: string } | null,
): ToolResultImage | null {
	const mime = d ? rasterMime(d.mimeType) : null;
	return d && mime ? { type: "image", data: d.data, mimeType: mime } : null;
}

function framesOf(out: Record<string, unknown>): Frame[] {
	if (!Array.isArray(out.frames)) return [];
	return out.frames.filter(isRecord).map((f) => {
		const url = str(f.image_url) ?? "";
		return {
			at: num(f.timestamp_seconds),
			image: rasterOf(parseDataUrl(url)),
			sha: BLOB_REF.exec(url)?.[1] ?? null,
		};
	});
}

/**
 * 帧缩略图：blob 引用的帧在挂载时取回 data URL 文本（取不回或不是栅格图的记为失败），与内联的帧一起按时间排开；
 * 被裁掉的帧与失败的帧各给一行说明。
 */
function FrameGallery({ frames }: { frames: Frame[] }): ReactNode {
	const { t } = useTranslation();
	const assets = useAssetUrls();
	const shas = frames.flatMap((f) => (f.sha ? [f.sha] : [])).join(",");
	const [fetched, setFetched] = useState<
		Readonly<Record<string, ToolResultImage | false>>
	>({});
	useEffect(() => {
		if (!shas) return;
		let live = true;
		for (const sha of shas.split(","))
			fetchDataUrlBlob(assets.blob(sha))
				.then(rasterOf, () => null)
				.then((img) => {
					if (live) setFetched((p) => ({ ...p, [sha]: img ?? false }));
				});
		return () => {
			live = false;
		};
	}, [shas, assets]);
	const shown: { at: number | null; image: ToolResultImage }[] = [];
	let pending = 0;
	let failed = 0;
	for (const f of frames) {
		const got = f.sha ? fetched[f.sha] : undefined;
		const image = f.image ?? got ?? null;
		if (image) shown.push({ at: f.at, image });
		else if (got === false) failed++;
		else if (!f.sha) pending++;
	}
	return (
		<>
			{shown.length > 0 && (
				<>
					<ResultImages result={{ content: shown.map((f) => f.image) }} />
					<div className="tv-read-caption">
						{shown.map((f) => (f.at === null ? "…" : clock(f.at))).join(" · ")}
					</div>
				</>
			)}
			{pending > 0 && (
				<Note>
					{t("toolRender.videoRead.framesPending", { count: pending })}
				</Note>
			)}
			{failed > 0 && (
				<Note tone="err">
					{t("toolRender.videoRead.framesFailed", { count: failed })}
				</Note>
			)}
		</>
	);
}

function rangeOf(args: Record<string, unknown>): string | null {
	const from = num(args.start_seconds);
	const to = num(args.end_seconds);
	if (from === null && to === null) return null;
	return `${from === null ? "…" : clock(from)}–${to === null ? "…" : clock(to)}`;
}

function Summary({ args }: ToolRenderProps): ReactNode {
	const { t } = useTranslation();
	const action = str(args.action);
	const range = rangeOf(args);
	const modalities = Array.isArray(args.modalities)
		? args.modalities.filter((m): m is string => typeof m === "string")
		: [];
	return (
		<>
			<span className="tv-muted">
				{action === "metadata"
					? t("toolRender.videoRead.metadata")
					: t("toolRender.videoRead.read")}
			</span>
			{str(args.video_id) && <span>{str(args.video_id)}</span>}
			{range && <span className="tv-faint">{range}</span>}
			{modalities.map((m) => (
				<span key={m} className="tv-faint">
					{m === "frames"
						? t("toolRender.videoRead.frames")
						: m === "audio"
							? t("toolRender.videoRead.audio")
							: m}
				</span>
			))}
		</>
	);
}

/** 右侧读数：读取是帧数与有无音频，元数据是分辨率与时长。 */
function Meta({ result }: ToolRenderProps): ReactNode {
	const { t } = useTranslation();
	if (!result || result.isError) return null;
	const out = outputOf(result);
	if (!isRecord(out)) return null;
	if (Array.isArray(out.frames) || isRecord(out.audio)) {
		const n = Array.isArray(out.frames) ? out.frames.length : 0;
		return (
			<>
				{n > 0 && (
					<span>{t("toolRender.videoRead.frameCount", { count: n })}</span>
				)}
				{isRecord(out.audio) && <span>{t("toolRender.videoRead.audio")}</span>}
			</>
		);
	}
	const w = num(out.width);
	const h = num(out.height);
	const d = num(out.duration_seconds);
	return (
		<>
			{w !== null && h !== null && (
				<span>
					{w}×{h}
				</span>
			)}
			{d !== null && <span>{clock(d)}</span>}
		</>
	);
}

/** 元数据：时长、分辨率、帧率、有无声音。 */
function MetadataFacts({ out }: { out: Record<string, unknown> }): ReactNode {
	const { t } = useTranslation();
	const d = num(out.duration_seconds);
	const w = num(out.width);
	const h = num(out.height);
	const fps = num(out.source_fps);
	const chips = [
		d === null ? null : clock(d),
		w === null || h === null ? null : `${w}×${h}`,
		fps === null ? null : `${Number(fps.toFixed(2))} fps`,
		typeof out.has_audio === "boolean"
			? t(
					out.has_audio
						? "toolRender.media.hasAudio"
						: "toolRender.media.silent",
				)
			: null,
	].filter((c): c is string => c !== null);
	if (chips.length === 0) return null;
	return (
		<span className="tv-badges">
			{chips.map((c) => (
				<Badge key={c}>{c}</Badge>
			))}
		</span>
	);
}

function Result({ result }: ToolRenderProps): ReactNode {
	const { t } = useTranslation();
	if (!result) return null;
	const text = resultTextOf(result).trim();
	if (result.isError)
		return <ErrorBlock text={text || t("toolRender.generic.failed")} />;
	const out = outputOf(result);
	// 诊断（未知 id、区间不合法）是一句话：照错误显示
	if (typeof out === "string") return <ErrorBlock text={out} />;
	if (!isRecord(out)) return text ? <Note>{text}</Note> : null;
	if (!Array.isArray(out.frames) && !isRecord(out.audio))
		return <MetadataFacts out={out} />;
	const frames = framesOf(out);
	const audio = isRecord(out.audio) ? out.audio : null;
	const audioUrl = audio ? (str(audio.audio_url) ?? "") : "";
	// 入库后的 blob 里是 data URL 文本，真实类型取回后才知道；这里的类型只用于判定能否播放（片段是 WAV）
	const audioData = BLOB_REF.test(audioUrl)
		? { data: audioUrl, mimeType: "audio/wav" }
		: (parseDataUrl(audioUrl) ?? { data: "", mimeType: "audio/wav" });
	const audioFrom = audio ? num(audio.start_seconds) : null;
	const audioTo = audio ? num(audio.end_seconds) : null;
	return (
		<>
			{frames.length > 0 && <FrameGallery frames={frames} />}
			{audio && (
				<>
					<MediaAudio
						data={audioData.data}
						mimeType={audioData.mimeType}
						duration={
							audioFrom !== null && audioTo !== null
								? audioTo - audioFrom
								: undefined
						}
						elided={num(audio.orynElided) ?? undefined}
						dataUrlBlob
					/>
					{audioFrom !== null && (
						<div className="tv-read-caption">
							{t("toolRender.videoRead.audioFrom", { at: clock(audioFrom) })}
						</div>
					)}
				</>
			)}
		</>
	);
}

export const videoReadRenderer: ToolRenderer = { Summary, Meta, Result };
