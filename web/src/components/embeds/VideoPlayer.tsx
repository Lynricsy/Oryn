import { type ReactNode, useEffect, useRef, useState } from "react";

/** 环境文件只有宿主明确给了后台地址才允许取帧。 */
export type VideoSource =
	| { url: string; kind: "snapshot" | "library" | "http" }
	| {
			url: string;
			kind: "orb";
			frameUrl?: string | null;
			sheet?: string | null;
	  };

function posterUrl(source: VideoSource): string | undefined {
	const { url } = source;
	switch (source.kind) {
		case "snapshot":
			// 在已解析的地址上追加，保留分享范围和查询参数。
			return url.replace(/(?=[?#]|$)/, "/poster");
		case "library": {
			const poster = url.replace(/^([^?#]*)\/content(?=[?#]|$)/, "$1/poster");
			return poster !== url ? poster : undefined;
		}
		case "orb":
			return source.sheet ?? undefined;
		case "http":
			return undefined;
	}
}

interface Frame {
	url: string;
	ratio: number;
}

// 环境可能随时被冻结。仅在当前页面内记住最近的几张小图，重新展开时不必唤醒它。
const orbFrames = new Map<string, Frame>();

function capture(video: HTMLVideoElement): Frame | undefined {
	const { videoWidth: w, videoHeight: h } = video;
	if (!w || !h) return;
	const canvas = document.createElement("canvas");
	const scale = Math.min(1, 720 / Math.max(w, h));
	canvas.width = Math.max(1, Math.round(w * scale));
	canvas.height = Math.max(1, Math.round(h * scale));
	const ctx = canvas.getContext("2d");
	if (!ctx) return;
	ctx.drawImage(video, 0, 0, canvas.width, canvas.height);
	try {
		return { url: canvas.toDataURL("image/jpeg", 0.82), ratio: w / h };
	} catch (e) {
		// 文件被重定向到跨域地址时浏览器不允许读画布，仍可正常播放。
		if (!(e instanceof DOMException && e.name === "SecurityError")) throw e;
	}
}

// 用媒体片段提示 Safari 解码首帧。外链不经控制面，已有的播放区间原样保留。
function firstFrameUrl(url: string): string {
	return url.includes("#") ? url : `${url}#t=0.001`;
}

/** 独立取帧，不偏移站内视频的播放起点。拿到首帧就停止读取。 */
function readFrame(url: string, show: (frame: Frame) => void): () => void {
	const probe = document.createElement("video");
	probe.muted = true;
	probe.playsInline = true;
	probe.preload = "metadata";
	function stop() {
		probe.onloadeddata = null;
		probe.onseeked = null;
		probe.onerror = null;
		probe.removeAttribute("src");
		if (probe.networkState !== probe.NETWORK_EMPTY) probe.load();
	}
	probe.onerror = stop;
	function decoded() {
		const frame = capture(probe);
		stop();
		if (frame) show(frame);
	}
	probe.onloadeddata = decoded;
	probe.onseeked = decoded;
	probe.src = firstFrameUrl(url);
	return stop;
}

/** 对话里的原生播放器。调用处以播放地址作 key，切换来源时一并丢弃旧封面和尺寸。 */
export function VideoPlayer({
	source,
	label,
	className,
	testId,
	initialRatio = 16 / 9,
	maxHeightRem,
	onError,
}: {
	source: VideoSource;
	label: string;
	className: string;
	testId?: string;
	initialRatio?: number;
	maxHeightRem?: number;
	onError(): void;
}): ReactNode {
	const ref = useRef<HTMLVideoElement>(null);
	const { kind, url } = source;
	const poster = posterUrl(source);
	const frameUrl = kind === "orb" ? source.frameUrl : url;
	const [near, setNear] = useState(typeof IntersectionObserver === "undefined");
	const [started, setStarted] = useState(false);
	const [frame, setFrame] = useState<Frame>();
	const [videoRatio, setVideoRatio] = useState<number>();
	const ratio = videoRatio ?? frame?.ratio ?? initialRatio;

	useEffect(() => {
		if (near || !ref.current) return;
		const observer = new IntersectionObserver(
			(entries) => {
				if (entries.some((e) => e.isIntersecting)) setNear(true);
			},
			{ rootMargin: "240px" },
		);
		observer.observe(ref.current);
		return () => observer.disconnect();
	}, [near]);

	useEffect(() => {
		if (!near || started || kind === "http") return;
		let stop: (() => void) | undefined;
		function fallback() {
			// 同一路径可能被覆写。能安全读环境时重新取帧，冻结时才用上次播放的画面。
			const cached = !frameUrl && kind === "orb" && orbFrames.get(url);
			if (cached) setFrame(cached);
			else if (frameUrl) stop = readFrame(frameUrl, setFrame);
		}
		if (!poster) {
			fallback();
			return stop;
		}
		// video 不报告 poster 加载失败。用 Image 单独探测，失败不进入播放错误分支。
		const image = new Image();
		image.onload = () =>
			setFrame({
				url: poster,
				// 联系表是多帧拼图，不能拿它的尺寸当视频尺寸。
				ratio:
					kind === "orb"
						? initialRatio
						: image.naturalWidth / image.naturalHeight,
			});
		image.onerror = fallback;
		image.src = poster;
		return () => {
			image.onload = null;
			image.onerror = null;
			stop?.();
		};
	}, [near, started, kind, url, poster, frameUrl, initialRatio]);

	return (
		// biome-ignore lint/a11y/useMediaCaption: 对话里的视频没有字幕轨可配
		<video
			ref={ref}
			data-testid={testId}
			className={className}
			style={{
				aspectRatio: String(ratio),
				width: maxHeightRem && `min(100%, ${maxHeightRem * ratio}rem)`,
			}}
			src={kind === "http" ? firstFrameUrl(url) : url}
			controls
			playsInline
			poster={frame?.url ?? (near ? poster : undefined)}
			preload={near && kind === "http" ? "metadata" : "none"}
			aria-label={label}
			onPlay={() => setStarted(true)}
			onLoadedMetadata={(e) => {
				const v = e.currentTarget;
				if (v.videoWidth && v.videoHeight)
					setVideoRatio(v.videoWidth / v.videoHeight);
			}}
			onLoadedData={(e) => {
				if (kind !== "orb" || poster) return;
				const first = (frameUrl && frame) || capture(e.currentTarget);
				if (!first) return;
				orbFrames.set(url, first);
				if (orbFrames.size > 24)
					orbFrames.delete(orbFrames.keys().next().value ?? "");
			}}
			onError={onError}
		/>
	);
}
