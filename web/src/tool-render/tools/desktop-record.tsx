/**
 * `desktop_record` — 录制线程 orb 的桌面（M25 3.3，工具在 `internal/orbdrt/assets/oryn-orb.ts`）。
 * 参数 `{action: "start" | "stop", title?, summary?}`，stop 时填标题与说明。
 * start 成功时没有 details，卡片头部是带录制红点的「开始录制桌面」，输出段一行回执；stop 的 details 是 `DesktopRecording`
 * （`{path, bytes, durationMs, width, height, truncated, stoppedBy}`，`stoppedBy ∈ agent | limit | error | control`；
 * control = 用户接管、agent 请求人工操作或回合结束时，为保护人工输入提前结束）。
 * 出错时 isError，details 为 `{tool, error: {code, message}}`。
 * stop 成功时显示 `RecordingCard`：先放控制面存下的那份（`host.snapshotUrl(path)`，分享页也有），没有存档（旧录像、超过 100 MiB）
 * 或加载失败时放 orb 上的原文件（`host.orbFileUrl(path)`，分享页没有）。`details` 残缺或类型不对时一律当作没有。
 *
 * 摘要、读数、录像卡片与出错卡片几个部件也给 `computer_record`（`./computer-record`）用。
 */
import { type ReactNode, useState } from "react";
import { useTranslation } from "react-i18next";
import { Icon } from "../../components/ui/icons";
import { formatBytes } from "../../lib/format";
import { ArgsTree } from "../generic";
import { ErrorBlock, InvalidArg, PathText } from "../parts";
import type { ToolRenderer, ToolRenderProps, ToolResultLike } from "../types";
import { detailsRecord, isRecord, num, resultTextOf, str } from "../util";

/** stop 结果里的一段录像。 */
export interface DesktopRecordingCard {
	path: string;
	bytes: number | null;
	durationMs: number | null;
	width: number | null;
	height: number | null;
	truncated: boolean;
	stoppedBy: "agent" | "limit" | "error" | "control" | null;
}

/** 把一个 `DesktopRecording` 对象读成卡片数据；不是对象或缺路径时为 null。 */
export function parseRecording(d: unknown): DesktopRecordingCard | null {
	if (!isRecord(d)) return null;
	const path = str(d.path);
	if (!path) return null;
	const stoppedBy = str(d.stoppedBy);
	return {
		path,
		bytes: num(d.bytes),
		durationMs: num(d.durationMs),
		width: num(d.width),
		height: num(d.height),
		truncated: d.truncated === true,
		stoppedBy:
			stoppedBy === "agent" ||
			stoppedBy === "limit" ||
			stoppedBy === "error" ||
			stoppedBy === "control"
				? stoppedBy
				: null,
	};
}

/** 从成功的 stop 结果里取录像（details 本身就是 `DesktopRecording`）；出错、没有 details 或缺路径时为 null。 */
export function recordingOf(
	result: ToolResultLike | undefined,
): DesktopRecordingCard | null {
	if (!result || result.isError) return null;
	return parseRecording(detailsRecord(result));
}

/** 时长 `m:ss`（与工具给模型的文本同一写法）。 */
export function formatClock(ms: number): string {
	const s = Math.max(0, Math.round(ms / 1000));
	return `${Math.floor(s / 60)}:${String(s % 60).padStart(2, "0")}`;
}

/** 头部摘要：start 带录制红点；stop 带停止方块与录像路径。 */
export function RecordSummary({
	action,
	rec,
}: {
	action: string | null;
	rec: DesktopRecordingCard | null;
}): ReactNode {
	const { t } = useTranslation();
	if (action === "start")
		return (
			<span className="tv-rec-sum">
				<i className="tv-rec-dot" aria-hidden="true" />
				{t("toolRender.desktopRecord.start")}
			</span>
		);
	if (action !== "stop") return <InvalidArg what="action" />;
	return (
		<>
			<span className="tv-rec-sum">
				<i className="tv-rec-stop" aria-hidden="true" />
				{t("toolRender.desktopRecord.stop")}
			</span>
			{rec && <PathText path={rec.path} />}
		</>
	);
}

/** 右侧读数：时长与大小；没能正常收尾时加一条警告。 */
export function RecordMeta({
	rec,
}: {
	rec: DesktopRecordingCard | null;
}): ReactNode {
	const { t } = useTranslation();
	if (!rec) return null;
	return (
		<>
			{rec.durationMs !== null && <span>{formatClock(rec.durationMs)}</span>}
			{rec.bytes !== null && <span>{formatBytes(rec.bytes)}</span>}
			{rec.truncated && (
				<span className="tv-meta-warn">
					{t("toolRender.desktopRecord.incomplete")}
				</span>
			)}
		</>
	);
}

/** 录像的一个来源。`none`：只在用户点播放时才发请求（取环境里的文件会唤醒冻结的 orb）。 */
export interface RecordingSource {
	url: string;
	preload: "metadata" | "none";
}

/**
 * 录像卡片：播放器在上，下面是 agent 停止录制时填的标题与说明（参数 `title`、`summary`；旧的录像没有，标题写「桌面录像」）、
 * 时长 / 分辨率 / 大小、下载，以及录像不完整的原因。放在回复里时外面没有工具卡（见 `MessageView` 的 `ToolCard`）。
 *
 * `sources` 按顺序试，加载失败换下一个；一个也没有时显示 `missing`，都失败时显示 `failed`。
 */
export function RecordingCard({
	rec,
	args,
	sources,
	missing,
	failed,
	onOpen,
}: {
	rec: DesktopRecordingCard;
	args: Record<string, unknown>;
	sources: readonly RecordingSource[];
	missing: string;
	failed: string;
	/** 都放不了时的出路：在文件面板打开 */
	onOpen?: () => void;
}): ReactNode {
	const { t } = useTranslation();
	const [broken, setBroken] = useState<readonly string[]>([]);
	const source = sources.find((s) => !broken.includes(s.url));
	const title = str(args.title)?.trim() || t("toolRender.desktopRecord.video");
	const summary = str(args.summary)?.trim();
	const ratio =
		rec.width && rec.height ? `${rec.width} / ${rec.height}` : "16 / 9";
	const notes = [
		rec.stoppedBy === "limit" && t("toolRender.desktopRecord.stoppedByLimit"),
		rec.stoppedBy === "error" && t("toolRender.desktopRecord.stoppedByError"),
		rec.stoppedBy === "control" &&
			t("toolRender.desktopRecord.stoppedByControl"),
		rec.truncated && t("toolRender.desktopRecord.truncated"),
	].filter((n) => n !== false);
	return (
		<figure className="rec-card" data-testid="recording-card">
			{source ? (
				// biome-ignore lint/a11y/useMediaCaption: 桌面录像没有声音，也没有字幕可配
				<video
					key={source.url}
					data-testid="record-video"
					className="rec-video"
					style={{ aspectRatio: ratio }}
					src={source.url}
					controls
					playsInline
					preload={source.preload}
					aria-label={title}
					onError={() => setBroken((b) => [...b, source.url])}
				/>
			) : (
				<div className="rec-poster">
					<Icon name="videoCamera" size={20} />
					<span>{sources.length > 0 ? failed : missing}</span>
					{sources.length > 0 && onOpen && (
						<button type="button" className="md-embed-action" onClick={onOpen}>
							{t("toolRender.desktopRecord.openInFiles")}
						</button>
					)}
				</div>
			)}
			<figcaption className="rec-caption">
				<div className="rec-head">
					<span className="rec-title">{title}</span>
					{source && (
						<a
							className="rec-download"
							href={source.url}
							download={rec.path.slice(rec.path.lastIndexOf("/") + 1)}
							aria-label={t("embed.download")}
							title={t("embed.download")}
						>
							<Icon name="download" size={15} />
						</a>
					)}
				</div>
				{summary && <p className="rec-summary">{summary}</p>}
				<div className="rec-facts">
					{rec.durationMs !== null && (
						<span>{formatClock(rec.durationMs)}</span>
					)}
					{rec.width !== null && rec.height !== null && (
						<span>
							{rec.width}×{rec.height}
						</span>
					)}
					{rec.bytes !== null && <span>{formatBytes(rec.bytes)}</span>}
				</div>
				{notes.map((n) => (
					<p key={n} className="rec-note">
						{n}
					</p>
				))}
			</figcaption>
		</figure>
	);
}

/** 出错的调用：控制面给的错误信息，没有就用结果文本。 */
export function RecordErrorResult({
	result,
}: {
	result: ToolResultLike;
}): ReactNode {
	const d = detailsRecord(result);
	const text =
		(isRecord(d?.error) ? str(d.error.message) : null) ??
		resultTextOf(result).trim();
	return text ? <ErrorBlock text={text} /> : null;
}

/** start 的回执：录制红点 + 结果文本（写到哪个文件）。 */
export function RecordStarted({ text }: { text: ReactNode }): ReactNode {
	if (!text) return null;
	return (
		<div className="tv-rec-started">
			<i className="tv-rec-dot tv-rec-dot--live" aria-hidden="true" />
			<span>{text}</span>
		</div>
	);
}

function Summary({ args, result }: ToolRenderProps): ReactNode {
	return <RecordSummary action={str(args.action)} rec={recordingOf(result)} />;
}

function Meta({ result }: ToolRenderProps): ReactNode {
	return <RecordMeta rec={recordingOf(result)} />;
}

export function DesktopRecordResult({
	args,
	result,
	host,
}: ToolRenderProps): ReactNode {
	const { t } = useTranslation();
	if (!result) return null;
	if (result.isError) return <RecordErrorResult result={result} />;
	const rec = recordingOf(result);
	if (!rec)
		return str(args.action) === "start" ? (
			<RecordStarted text={resultTextOf(result).trim()} />
		) : null;
	const saved = host?.snapshotUrl?.(rec.path);
	const live = host?.orbFileUrl?.(rec.path);
	const sources: RecordingSource[] = [];
	if (saved) sources.push({ url: saved, preload: "metadata" });
	if (live) sources.push({ url: live, preload: "none" });
	const open = host?.openOrbFile;
	return (
		<RecordingCard
			rec={rec}
			args={args}
			sources={sources}
			missing={t("toolRender.desktopRecord.notSaved")}
			failed={t("toolRender.desktopRecord.loadFailed")}
			onOpen={open && (() => open(rec.path))}
		/>
	);
}

export const desktopRecordRenderer: ToolRenderer = {
	Summary,
	Meta,
	Input: ArgsTree,
	Result: DesktopRecordResult,
};
