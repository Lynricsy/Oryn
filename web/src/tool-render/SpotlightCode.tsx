import { type ReactNode, useMemo, useState } from "react";
import { useTranslation } from "react-i18next";
import { Icon } from "../components/ui/icons";
import { useHighlightedLines } from "../lib/highlight";
import { HeatChart, TraceButton } from "./SpotlightHeat";
import {
	heatAt,
	type Original,
	partsAt,
	type Rank,
	type TraceWindow,
	toneAt,
	tones,
	VIEW_LINES,
	visibility,
} from "./spotlight";
import { languageFromPath, stripAnsi } from "./util";

interface Section {
	original: Original;
	window: TraceWindow;
	labels: Record<string, string>;
	lines: string[];
	shown: Uint8Array;
	html: string[] | null;
}

function numberAt(w: TraceWindow, index: number) {
	return w.start + index - w.at;
}

function scoreText(parts: number[]) {
	const scores = parts.map((x) => x.toFixed(2));
	return scores.length > 1
		? `${scores.join(" + ")} = ${parts.reduce((a, b) => a + b, 0).toFixed(2)}`
		: scores[0];
}

/** 分项从左到右各占等宽一段。行首色条表达原因，数字表达热度，两者独立。 */
function wash(parts: number[], max: number): string {
	const stops = parts.map((part, i) => {
		const color = i % 2 ? "var(--cat-web)" : "var(--brand)";
		const percent = max ? (16 * part) / max : 0;
		return `color-mix(in oklab, ${color} ${percent}%, transparent) ${(100 * i) / parts.length}% ${(100 * (i + 1)) / parts.length}%`;
	});
	return `linear-gradient(to right, ${stops.join(",")})`;
}

function CodeRow({ section, index }: { section: Section; index: number }) {
	const { window: w, original, lines, html } = section;
	const tone = toneAt(original, index);
	const color = tone ? tones[tone] : "transparent";
	const heat = heatAt(original, index);
	const parts = w.rank && partsAt(w.rank, index - w.at);
	const highlighted = html?.[index - w.at];
	const why = original.why?.[index];
	const label = why && section.labels[why];
	const background =
		parts && w.rank
			? wash(parts, w.rank.max)
			: heat !== undefined
				? `color-mix(in oklab, var(--brand) ${heat * 14}%, transparent)`
				: undefined;
	return (
		<div
			className="flex min-h-5 min-w-full items-baseline border-l-[3px] font-mono text-xs leading-5 [content-visibility:auto] [contain-intrinsic-size:auto_20px]"
			style={{ borderColor: color, background }}
			title={[label, parts && scoreText(parts)].filter(Boolean).join(" · ")}
		>
			<span className="min-w-[6ch] shrink-0 select-none px-1 text-right text-muted">
				{numberAt(w, index)}
			</span>
			<span className="w-[6ch] shrink-0 select-none text-center text-muted">
				{heat?.toFixed(2)}
			</span>
			{label && <span className="sr-only">{label}</span>}
			{highlighted === undefined ? (
				<span>{lines[index]}</span>
			) : (
				// 仅插入 highlight.js 转义后的行，原文走 React 文本节点。
				<span dangerouslySetInnerHTML={{ __html: highlighted }} />
			)}
		</div>
	);
}

function HotLine({ section, index }: { section: Section; index: number }) {
	const { t, i18n } = useTranslation();
	const { window: w, original } = section;
	const { rank } = w;
	const last = rank?.last;
	const why = original.why?.[index];
	const parts = rank && partsAt(rank, index - w.at);
	return (
		<div className="space-y-1 whitespace-normal font-sans text-xs">
			<p className="text-muted">
				{t("spotlightTrace.hottest", { line: numberAt(w, index) })}
			</p>
			<div className="whitespace-pre-wrap [overflow-wrap:anywhere]">
				<CodeRow section={section} index={index} />
			</div>
			{rank && parts && (
				<p className="font-mono">
					{scoreText(parts)} ·{" "}
					{t("spotlightTrace.cutoff", { n: rank.cutoff.toFixed(2) })}
				</p>
			)}
			{why === "b" && rank && last && (
				<p className="text-[var(--bad)]">
					{t("spotlightTrace.last", {
						line: w.start + last.line - 1,
						score: scoreText(partsAt(rank, last.line - 1)),
						chars: last.chars.toLocaleString(i18n.language),
					})}
				</p>
			)}
		</div>
	);
}

function Fold({
	section,
	from,
	end,
}: {
	section: Section;
	from: number;
	end: number;
}) {
	const { t } = useTranslation();
	const [expanded, setExpanded] = useState(false);
	const { original, window: w } = section;
	let hot: number | undefined;
	let peak = -1;
	for (let i = from; i < end; i++) {
		peak = Math.max(peak, heatAt(original, i) ?? -1);
		if (hot === undefined && toneAt(original, i) === "hot") hot = i;
	}
	const why = hot === undefined ? undefined : original.why?.[hot];
	const tip = hot !== undefined && <HotLine section={section} index={hot} />;
	const rows: ReactNode[] = [];
	if (expanded)
		for (let i = from; i < end; i++)
			rows.push(<CodeRow key={i} section={section} index={i} />);
	return (
		<>
			<TraceButton
				className="flex min-h-6 max-w-full cursor-pointer flex-wrap items-center gap-x-2 rounded-sm px-1 text-left font-sans text-muted text-xs hover:bg-hover"
				expanded={expanded}
				onClick={() => setExpanded(!expanded)}
				tip={!expanded && tip}
			>
				<Icon
					name="chevronRight"
					size={11}
					className={expanded ? "rotate-90" : ""}
				/>
				<span className="font-mono">
					:{numberAt(w, from)}-{numberAt(w, end - 1)}
				</span>
				<span>{t("spotlightTrace.fold", { count: end - from })}</span>
				{peak >= 0 && (
					<span>{t("spotlightTrace.peak", { n: peak.toFixed(2) })}</span>
				)}
				{hot !== undefined && (why === "b" || why === "r" || why === "f") && (
					<span className="text-[var(--bad)]">
						{t("spotlightTrace.hotLine", { line: numberAt(w, hot) })} ·{" "}
						{t(`spotlightTrace.cut.${why}`)}
					</span>
				)}
			</TraceButton>
			{expanded && hot !== undefined && (
				<div className="bg-panel p-2">{tip}</div>
			)}
			{rows}
		</>
	);
}

function Ranking({ rank }: { rank: Rank }) {
	const { t, i18n } = useTranslation();
	return (
		<div className="flex flex-wrap gap-x-3 gap-y-1 text-muted text-xs tabular-nums">
			{rank.budget !== undefined && (
				<span>
					{t("spotlightTrace.budget", {
						used: (rank.used ?? 0).toLocaleString(i18n.language),
						budget: rank.budget.toLocaleString(i18n.language),
					})}
				</span>
			)}
			<span>{t("spotlightTrace.cutoff", { n: rank.cutoff.toFixed(2) })}</span>
			<span className="flex flex-wrap items-center gap-1">
				{t("spotlightTrace.parts")}
				{rank.parts.map((part, i) => (
					<span key={`${part}-${i}`} className="inline-flex items-center gap-1">
						<span
							className="h-2 w-5"
							style={{
								background: `linear-gradient(to right, transparent, ${i % 2 ? "var(--cat-web)" : "var(--brand)"})`,
							}}
						/>
						{part}
					</span>
				))}
			</span>
		</div>
	);
}

function WindowCode({
	original,
	window: w,
	lines,
	shown,
}: Omit<Section, "html" | "labels">) {
	const { t } = useTranslation();
	const end = Math.min(lines.length, w.at + w.lines);
	const lang = w.path && end > w.at ? languageFromPath(w.path) : null;
	const text = useMemo(
		() => (lang ? lines.slice(w.at, end).join("\n") : ""),
		[lang, lines, w.at, end],
	);
	const html = useHighlightedLines(text, lang);
	// 一窗共用一份译文，展开长折叠时不为几千行各自订阅语言变更。
	const labels = useMemo(
		() => ({
			a: t("spotlightTrace.reason.a"),
			s: t("spotlightTrace.reason.s"),
			n: t("spotlightTrace.reason.n"),
			c: t("spotlightTrace.reason.c"),
			b: t("spotlightTrace.cut.b"),
			r: t("spotlightTrace.cut.r"),
			f: t("spotlightTrace.cut.f"),
		}),
		[t],
	);
	const section = { original, window: w, lines, shown, html, labels };
	const rows: ReactNode[] = [];
	for (let i = w.at; i < end; ) {
		if (shown[i]) {
			rows.push(<CodeRow key={i} section={section} index={i} />);
			i++;
		} else {
			const from = i;
			while (i < end && !shown[i]) i++;
			rows.push(<Fold key={from} section={section} from={from} end={i} />);
		}
	}
	return (
		<div className="min-w-0 space-y-1.5">
			{w.path && (
				<p className="font-mono text-xs [overflow-wrap:anywhere]">{w.path}</p>
			)}
			{w.rank && <Ranking rank={w.rank} />}
			{end - w.at >= 60 && (
				<div className="h-6">
					<HeatChart original={original} from={w.at} end={end} />
				</div>
			)}
			{end < w.at + w.lines && (
				<p className="text-muted text-xs">
					{t("spotlightTrace.windowClip", {
						shown: Math.max(0, end - w.at),
						total: w.lines,
					})}
				</p>
			)}
			{rows.length > 0 && (
				<div className="max-h-[48dvh] overflow-auto rounded-md bg-inset py-1 text-fg">
					<div
						className={
							w.path
								? "w-max min-w-full whitespace-pre"
								: "whitespace-pre-wrap [overflow-wrap:anywhere]"
						}
					>
						{rows}
					</div>
				</div>
			)}
		</div>
	);
}

export function SpotlightCode({
	original,
	text,
}: {
	original: Original;
	text?: string;
}): ReactNode {
	const { lines, shown } = useMemo(() => {
		const lines =
			text === undefined
				? []
				: stripAnsi(text).split(/\r?\n/, Math.min(VIEW_LINES, original.lines));
		return { lines, shown: visibility(original, lines.length) };
	}, [original, text]);
	const windows = original.windows?.length
		? original.windows
		: [{ ...original, at: 0 }];
	return windows.map((w, i) => (
		<WindowCode
			key={`${w.at}-${i}`}
			original={original}
			window={w}
			lines={lines}
			shown={shown}
		/>
	));
}
