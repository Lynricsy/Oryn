/**
 * `video_read` — GPT-6.3 Astra 原生视频工具的客户端执行（oryn-core `tools/video-read.ts`）：模型按 `video_id`
 * 取本会话附上或读过的视频的元数据（`action: "metadata"`），或某段时间的帧与音频（`action: "read"`）。
 * 交给模型的结构化输出在结果的 `providerMetadata.output`：元数据是 `{ duration_seconds, width, height,
 * source_fps?, has_audio }`，读取是 `{ frames?: [{ timestamp_seconds, image_url }], audio?: { start_seconds,
 * audio_url } }`，出错（未知 id、范围不合法）时是一句诊断。转录条目里帧与音频是 `blob:sha256:` 引用；
 * 实时帧里的 data URL 已被控制面裁掉（空串 + `orynElided`），帧与音频要等回合入库后才显示。
 * 头部：视频 id 与所读区间、模态；读数是帧数与音频。输出段是帧缩略图（带时间戳）与音频片段播放器。
 */
import type { ReactNode } from "react";
import { useTranslation } from "react-i18next";
import { MediaAudio, parseDataUrl } from "../media";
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

/** 秒数写成 `m:ss`；有小数时保留一位（`0:05.5`）。 */
function clock(sec: number): string {
	const whole = formatClock(Math.floor(sec) * 1000);
	const frac = sec - Math.floor(sec);
	return frac >= 0.05 ? `${whole}.${Math.round(frac * 10) % 10}` : whole;
}

/** 帧：时间戳与可显示的图片块（数据被裁掉时 image 为 null）。 */
interface Frame {
	at: number | null;
	image: ToolResultImage | null;
}

/** blob 引用或 data URL → 图片块；空串（实时帧里已裁掉）等 null。帧是 JPEG，入库后的引用丢了类型，按 JPEG 记。 */
function imageOf(url: string): ToolResultImage | null {
	if (url.startsWith("blob:sha256:"))
		return { type: "image", data: url, mimeType: "image/jpeg" };
	const d = parseDataUrl(url);
	return d ? { type: "image", data: d.data, mimeType: d.mimeType } : null;
}

function framesOf(out: Record<string, unknown>): Frame[] {
	if (!Array.isArray(out.frames)) return [];
	return out.frames.filter(isRecord).map((f) => ({
		at: num(f.timestamp_seconds),
		image: imageOf(str(f.image_url) ?? ""),
	}));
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
	const shown = frames.filter((f) => f.image !== null);
	const audio = isRecord(out.audio) ? out.audio : null;
	const audioUrl = audio ? (str(audio.audio_url) ?? "") : "";
	const audioData = audioUrl.startsWith("blob:sha256:")
		? { data: audioUrl, mimeType: "audio/wav" }
		: (parseDataUrl(audioUrl) ?? { data: "", mimeType: "audio/wav" });
	const audioFrom = audio ? num(audio.start_seconds) : null;
	const audioTo = audio ? num(audio.end_seconds) : null;
	return (
		<>
			{shown.length > 0 && (
				<>
					<ResultImages
						result={{ content: shown.map((f) => f.image as ToolResultImage) }}
					/>
					<div className="tv-read-caption">
						{shown.map((f) => (f.at === null ? "…" : clock(f.at))).join(" · ")}
					</div>
				</>
			)}
			{shown.length < frames.length && (
				<Note>
					{t("toolRender.videoRead.framesPending", {
						count: frames.length - shown.length,
					})}
				</Note>
			)}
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
