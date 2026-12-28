/**
 * 「录一段演示」（M47 演示模式，C 入口二）：Bot 的电脑顶栏的录制控件与停下后的结果条。
 *
 * - 开始：`confirmAction` 写明「录制期间你在这块屏上的所有操作，包括输入的内容，都会被录下来，最长 10 分钟」，确认后
 *   `POST …/demo/start`（控制面代主人接管这块屏并开始录制），页面切到「桌面」页签、这个 Bot 自己的屏，本地「可控制」打开。
 * - 录制中（这块屏的 `control.demo.state = recording`，随 orb 推送）：页头红点 + 已录时长 +「停止」。
 * - 停下：「停止」调 `…/demo/stop`；交还、自动交还、park、10 分钟到点让录制自己结束（`stopped`）时，本页自动取走一次。
 *   视频存进这个 Bot 主线的文件库后显示结果条：「让 X 学成技能」（在主线以主人身份发固定消息，视频作附件，然后跳到主线）
 *   与「丢弃」（删掉文件库里的视频）。
 */
import { type ReactNode, useEffect, useRef, useState } from "react";
import { useTranslation } from "react-i18next";
import { useStartBotDemo, useStopBotDemo } from "../../api/bot-demo-queries";
import { ApiError, type Orb } from "../../api/client";
import { useDeleteAssistantFile } from "../../api/library-queries";
import { botPath } from "../../lib/bots";
import { confirmAction } from "../../lib/confirm";
import {
	DEMO_MAX_MS,
	type DemoResult,
	type DemoState,
	demoOf,
	formatDemoElapsed,
	sendDemoToBot,
} from "../../lib/demo-recording";
import { formatBytes } from "../../lib/format";
import { useIntentNavigation } from "../../lib/intent";
import { elapsedSince } from "../../lib/server-clock";
import { showToast } from "../../state/toasts";
import { uiStore } from "../../state/ui";
import { Callout } from "../ui/data";
import { Button, ErrorText, IconButton, Spinner } from "../ui/primitives";

export interface DemoRecorder {
	/** 这块屏上的演示录制（推送来的状态） */
	demo: DemoState | undefined;
	recording: boolean;
	/** 正在开始或正在取回 / 保存 */
	busy: boolean;
	/** 正在取回 / 保存 */
	saving: boolean;
	/** 最近一次停下并存好的视频（主人还没选「学」或「丢弃」） */
	result: DemoResult | null;
	error: unknown;
	start: () => Promise<void>;
	stop: () => void;
	learn: () => Promise<void>;
	discard: () => void;
	learning: boolean;
	discarding: boolean;
}

/**
 * 演示录制的状态与动作。`screen` 是这个 Bot 自己的屏；`onStarted` 在开始成功后调用（页面切到桌面页签与这块屏）。
 */
export function useDemoRecorder({
	botId,
	botName,
	orb,
	screen,
	onStarted,
}: {
	botId: string;
	botName: string;
	orb: Orb | undefined;
	screen: string;
	onStarted: () => void;
}): DemoRecorder {
	const { t } = useTranslation();
	const navigate = useIntentNavigation();
	const startMut = useStartBotDemo(botId);
	const stopMut = useStopBotDemo(botId);
	const del = useDeleteAssistantFile();
	const [result, setResult] = useState<DemoResult | null>(null);
	const [error, setError] = useState<unknown>(null);
	const [learning, setLearning] = useState(false);
	const demo = demoOf(orb, screen);
	// 已经取走（或正在取走）的那一次（按开始时间认）：自动取走只做一次
	const collected = useRef<number | null>(null);

	const collect = (startedAt: number | undefined, auto: boolean) => {
		if (startedAt !== undefined) collected.current = startedAt;
		setError(null);
		stopMut.mutate(false, {
			onSuccess: (res) => setResult(res),
			onError: (e) => {
				// 另一个标签页先取走了：不算错
				if (auto && e instanceof ApiError && e.code === "not_recording") return;
				setError(e);
			},
		});
	};

	const stoppedAt = demo?.state === "stopped" ? demo.startedAt : undefined;
	// biome-ignore lint/correctness/useExhaustiveDependencies: collect 每次渲染都是新函数；只按「出现了一次新的已结束录制」触发
	useEffect(() => {
		if (stoppedAt === undefined || collected.current === stoppedAt) return;
		collect(stoppedAt, true);
	}, [stoppedAt]);

	return {
		demo,
		recording: demo?.state === "recording",
		busy: startMut.isPending || stopMut.isPending,
		saving: stopMut.isPending,
		result,
		error,
		learning,
		discarding: del.isPending,
		start: async () => {
			const ok = await confirmAction({
				title: t("assistantComputer.demo.confirmTitle"),
				body: t("assistantComputer.demo.confirmBody"),
				action: t("assistantComputer.demo.confirmAction"),
			});
			if (!ok) return;
			setError(null);
			setResult(null);
			startMut.mutate(undefined, {
				onSuccess: () => {
					// 录的就是主人的操作：本地「可控制」打开
					uiStore.getState().setDesktopControl(true);
					onStarted();
				},
				onError: setError,
			});
		},
		stop: () => collect(demo?.startedAt, false),
		learn: async () => {
			if (!result?.fileId) return;
			setLearning(true);
			setError(null);
			try {
				await sendDemoToBot(botId, result.fileId);
				setResult(null);
				showToast({
					text: t("assistantComputer.demo.sent", { name: botName }),
				});
				navigate(botPath(botId));
			} catch (e) {
				setError(e);
			} finally {
				setLearning(false);
			}
		},
		discard: () => {
			const id = result?.fileId;
			if (!id) {
				setResult(null);
				return;
			}
			setError(null);
			del.mutate(id, {
				onSuccess: () => {
					setResult(null);
					showToast({ text: t("assistantComputer.demo.discarded") });
				},
				onError: setError,
			});
		},
	};
}

/** 录制中每秒刷新一次的已录时长。 */
function useElapsed(startedAt: number | undefined): number {
	const [now, setNow] = useState(() => Date.now());
	useEffect(() => {
		if (startedAt === undefined) return;
		setNow(Date.now());
		const timer = setInterval(() => setNow(Date.now()), 1000);
		return () => clearInterval(timer);
	}, [startedAt]);
	return startedAt === undefined
		? 0
		: Math.min(elapsedSince(startedAt, now), DEMO_MAX_MS);
}

/** 页头控件：没在录时「录一段演示」，录制中红点 + 计时 +「停止」，取回中转圈。`compact` 时开始按钮只显示图标。 */
export function DemoControl({
	rec,
	compact,
}: {
	rec: DemoRecorder;
	compact: boolean;
}): ReactNode {
	const { t } = useTranslation();
	const elapsed = useElapsed(rec.recording ? rec.demo?.startedAt : undefined);
	if (rec.recording)
		return (
			<span className="flex shrink-0 items-center gap-1">
				<span
					data-testid="demo-recording"
					title={t("assistantComputer.demo.limitHint")}
					className="inline-flex h-7 items-center gap-1.5 rounded-full bg-err/10 px-2.5 font-medium text-err text-xs tabular-nums"
				>
					<span className="relative inline-flex h-2 w-2 shrink-0">
						<span className="absolute inset-0 animate-ping rounded-full bg-err opacity-50" />
						<span className="relative h-2 w-2 rounded-full bg-err" />
					</span>
					<span className={compact ? "sr-only" : undefined}>
						{t("assistantComputer.demo.recording")}
					</span>
					<span data-testid="demo-elapsed">{formatDemoElapsed(elapsed)}</span>
				</span>
				<Button
					size="sm"
					icon="stop"
					data-testid="demo-stop"
					pending={rec.busy}
					onClick={rec.stop}
				>
					{t("assistantComputer.demo.stop")}
				</Button>
			</span>
		);
	if (rec.saving)
		return (
			<span
				data-testid="demo-saving"
				className="inline-flex shrink-0 items-center gap-1.5 text-muted text-xs"
			>
				<Spinner size={11} />
				{!compact && t("assistantComputer.demo.saving")}
			</span>
		);
	return compact ? (
		<IconButton
			icon="videoCamera"
			data-testid="demo-start"
			label={t("assistantComputer.demo.start")}
			pending={rec.busy}
			onClick={() => void rec.start()}
		/>
	) : (
		<Button
			size="sm"
			icon="videoCamera"
			data-testid="demo-start"
			pending={rec.busy}
			onClick={() => void rec.start()}
		>
			{t("assistantComputer.demo.start")}
		</Button>
	);
}

/** 页头下的结果条（存好的视频与两个动作）与错误；都没有时不渲染。 */
export function DemoResultBar({
	rec,
	botName,
}: {
	rec: DemoRecorder;
	botName: string;
}): ReactNode {
	const { t } = useTranslation();
	const r = rec.result;
	if (!r && !rec.error) return null;
	return (
		<div
			data-testid="demo-result"
			className="flex shrink-0 flex-col gap-1.5 border-border border-b px-3 py-2 sm:px-4"
		>
			{r && (
				<Callout
					tone="ok"
					icon="videoCamera"
					role="status"
					title={t("assistantComputer.demo.savedTitle", {
						duration: formatDemoElapsed(r.durationMs),
						size: formatBytes(r.sizeBytes),
					})}
				>
					<p>
						{r.stoppedBy === "limit"
							? t("assistantComputer.demo.endedLimit")
							: r.stoppedBy === "control"
								? t("assistantComputer.demo.endedControl")
								: r.stoppedBy === "error"
									? t("assistantComputer.demo.endedError")
									: t("assistantComputer.demo.savedHint")}
					</p>
					<div className="mt-2 flex flex-wrap gap-1.5">
						<Button
							size="sm"
							variant="accent"
							icon="sparkle"
							data-testid="demo-learn"
							disabled={rec.learning || rec.discarding || !r.fileId}
							onClick={() => void rec.learn()}
						>
							{t("assistantComputer.demo.learn", { name: botName })}
						</Button>
						<Button
							size="sm"
							variant="ghost"
							icon="trash"
							data-testid="demo-discard"
							disabled={rec.learning || rec.discarding}
							onClick={rec.discard}
						>
							{t("assistantComputer.demo.discard")}
						</Button>
					</div>
				</Callout>
			)}
			<ErrorText error={rec.error} />
		</div>
	);
}
