/**
 * 工具卡片里的紧凑音频播放器（`tts` 的合成语音、`read` / `video_read` 交给模型的音频）：播放 / 暂停、可拖动的进度、
 * 已播 / 总时长。`preload="none"`：打开对话不取音频，点播放才发请求（orb 上的文件不会被提前唤醒）。
 * 地址两种来源：`src` 直接给出；或 `load` 在第一次点播放时才取回（转录 blob 按声明类型包成对象 URL），
 * 卸载时释放它创建的对象 URL。
 */
import {
	type CSSProperties,
	type ReactNode,
	useEffect,
	useRef,
	useState,
} from "react";
import { useTranslation } from "react-i18next";
import { Icon } from "../components/ui/icons";
import { formatClock } from "./tools/desktop-record";

export function AudioPlayer({
	src,
	load,
	duration: knownDuration,
	failed: failedView,
}: {
	src?: string;
	/** 第一次播放时取回地址；与 `src` 二选一。 */
	load?: () => Promise<string>;
	/** 已知时长（秒）：元数据加载前就显示总时长。 */
	duration?: number;
	failed: ReactNode;
}): ReactNode {
	const { t } = useTranslation();
	const ref = useRef<HTMLAudioElement>(null);
	const loaded = useRef<string | null>(null);
	const [playing, setPlaying] = useState(false);
	const [loading, setLoading] = useState(false);
	const [time, setTime] = useState(0);
	const [duration, setDuration] = useState<number | null>(
		knownDuration !== undefined && Number.isFinite(knownDuration)
			? knownDuration
			: null,
	);
	const [failed, setFailed] = useState(false);
	useEffect(
		() => () => {
			if (loaded.current?.startsWith("blob:"))
				URL.revokeObjectURL(loaded.current);
		},
		[],
	);
	if (failed) return failedView;
	const play = (el: HTMLAudioElement) =>
		void el.play().catch((e: unknown) => {
			// 加载中被 pause() 打断（AbortError）是正常暂停；取回耗时过长、用户激活已过期（NotAllowedError）时再点一次即可
			if (
				!(
					e instanceof DOMException &&
					(e.name === "AbortError" || e.name === "NotAllowedError")
				)
			)
				setFailed(true);
		});
	const toggle = () => {
		const el = ref.current;
		if (!el || loading) return;
		if (!el.paused) {
			el.pause();
			return;
		}
		if (src !== undefined || loaded.current !== null || !load) {
			play(el);
			return;
		}
		setLoading(true);
		load().then(
			(url) => {
				loaded.current = url;
				el.src = url;
				setLoading(false);
				play(el);
			},
			() => setFailed(true),
		);
	};
	const pct = duration ? Math.min(100, (time / duration) * 100) : 0;
	return (
		<div
			className="tv-tts-player"
			data-playing={playing ? "" : undefined}
			aria-busy={loading || undefined}
		>
			{/* biome-ignore lint/a11y/useMediaCaption: 合成语音、音频片段都没有单独的字幕轨 */}
			<audio
				ref={ref}
				src={src}
				preload="none"
				data-testid="tts-audio"
				onPlay={() => setPlaying(true)}
				onPause={() => setPlaying(false)}
				onEnded={() => setPlaying(false)}
				onTimeUpdate={(e) => setTime(e.currentTarget.currentTime)}
				onLoadedMetadata={(e) => {
					const d = e.currentTarget.duration;
					if (Number.isFinite(d)) setDuration(d);
				}}
				onError={() => setFailed(true)}
			/>
			<button
				type="button"
				className="tv-tts-play"
				aria-label={
					playing ? t("toolRender.tts.pause") : t("toolRender.tts.play")
				}
				onClick={toggle}
			>
				<Icon
					name={loading ? "hourglass" : playing ? "pause" : "play"}
					size={13}
				/>
			</button>
			<input
				type="range"
				className="tv-tts-seek"
				min={0}
				max={duration ?? 0}
				step={0.05}
				value={time}
				disabled={duration === null || (load !== undefined && !loaded.current)}
				aria-label={t("toolRender.tts.seek")}
				style={{ "--tv-tts-p": `${pct}%` } as CSSProperties}
				onChange={(e) => {
					const el = ref.current;
					const v = Number(e.currentTarget.value);
					if (el) el.currentTime = v;
					setTime(v);
				}}
			/>
			<span className="tv-tts-time">
				{formatClock(time * 1000)}
				<span className="tv-faint">
					{" / "}
					{duration === null ? "–:––" : formatClock(duration * 1000)}
				</span>
			</span>
		</div>
	);
}
