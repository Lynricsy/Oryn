import { type ReactNode, useId, useRef, useState } from "react";
import { useTranslation } from "react-i18next";
import { Floating } from "../components/ui/Floating";
import {
	heatAt,
	type Original,
	type Tone,
	toneAt,
	tones,
	VIEW_LINES,
} from "./spotlight";

// 同 Core，合并到同一柱的行取最高热度，颜色优先提示高分被删。
const priority: Tone[] = ["hot", "a", "n", "c", "s", "cut"];

export function HeatChart({
	original,
	from,
	end,
}: {
	original: Original;
	from: number;
	end: number;
}): ReactNode {
	const { t } = useTranslation();
	const lines = end - from;
	const count = Math.min(lines, 120);
	if (!count) return null;
	const bars: ReactNode[] = [];
	for (let bar = 0; bar < count; bar++) {
		const start = from + Math.floor((bar * lines) / count);
		const stop = from + Math.floor(((bar + 1) * lines) / count);
		let peak = -1;
		let tone: Tone | undefined;
		for (let i = start; i < stop; i++) {
			peak = Math.max(peak, heatAt(original, i) ?? -1);
			const next = toneAt(original, i);
			if (next && (!tone || priority.indexOf(next) < priority.indexOf(tone)))
				tone = next;
		}
		bars.push(
			<span
				key={start}
				className="max-w-4 flex-1 rounded-t-[1px]"
				style={{
					height: peak < 0 ? 2 : `${10 + 90 * peak}%`,
					background: tones[tone ?? "s"],
				}}
			/>,
		);
	}
	return (
		<div
			role="img"
			aria-label={t("spotlightTrace.heat")}
			className="flex h-full items-end gap-px"
		>
			{bars}
		</div>
	);
}

export function Legend({
	original,
	held,
	brief = false,
}: {
	original: Original;
	held: boolean;
	brief?: boolean;
}): ReactNode {
	const { t, i18n } = useTranslation();
	const fmt = (n: number) => n.toLocaleString(i18n.language);
	const kept = original.kept.reduce((n, [a, b]) => n + b - a + 1, 0);
	const counts: Record<Tone, number> = {
		a: 0,
		s: 0,
		n: 0,
		c: 0,
		hot: 0,
		cut: 0,
	};
	for (let i = 0; i < (original.why?.length ?? 0); i++) {
		const tone = toneAt(original, i);
		if (tone) counts[tone]++;
	}
	const keys: Tone[] = brief
		? ["a", "hot"]
		: ["a", "s", "n", "c", "hot", "cut"];
	return (
		<div className="flex flex-wrap items-center gap-x-3 gap-y-1 text-muted text-xs tabular-nums">
			<span>
				{t(held ? "spotlightTrace.wouldKeep" : "spotlightTrace.kept", {
					kept: fmt(kept),
					total: fmt(original.lines),
				})}
			</span>
			{original.lines > VIEW_LINES && (
				<span>{t("spotlightTrace.prefix", { lines: fmt(VIEW_LINES) })}</span>
			)}
			{keys.map(
				(k) =>
					counts[k] > 0 && (
						<span key={k} className="inline-flex items-center gap-1">
							<span
								className="size-2 rounded-[2px]"
								style={{ background: tones[k] }}
							/>
							{t(`spotlightTrace.reason.${k}`)} {fmt(counts[k])}
						</span>
					),
			)}
		</div>
	);
}

/** 悬浮框只是补充，触屏点开也能看到同样的信息。关闭弹窗归还焦点时不再弹出悬浮框。 */
export function TraceButton({
	children,
	onClick,
	tip,
	className,
	expanded,
}: {
	children: ReactNode;
	onClick: () => void;
	tip?: ReactNode;
	className: string;
	expanded?: boolean;
}): ReactNode {
	const anchor = useRef<HTMLButtonElement>(null);
	const panel = useRef<HTMLDivElement>(null);
	const id = useId();
	const [show, setShow] = useState(false);
	function leave({ relatedTarget }: { relatedTarget: EventTarget | null }) {
		if (
			relatedTarget instanceof Node &&
			(anchor.current?.contains(relatedTarget) ||
				panel.current?.contains(relatedTarget))
		)
			return;
		setShow(false);
	}
	return (
		<div className="w-fit max-w-full">
			<button
				type="button"
				className={`${className} focus-visible:outline-2 focus-visible:-outline-offset-2 focus-visible:outline-[var(--ring)]`}
				ref={anchor}
				aria-expanded={expanded}
				aria-haspopup={expanded === undefined ? "dialog" : undefined}
				aria-describedby={show && tip ? id : undefined}
				onMouseEnter={() => setShow(true)}
				onMouseLeave={leave}
				onFocus={(event) =>
					setShow(event.currentTarget.matches(":focus-visible"))
				}
				onBlur={() => setShow(false)}
				onKeyDown={(event) => {
					if (event.key === "Escape" && show && tip) {
						event.stopPropagation();
						setShow(false);
					}
				}}
				onClick={() => {
					setShow(false);
					onClick();
				}}
			>
				{children}
			</button>
			{show && tip && (
				<Floating
					id={id}
					role="tooltip"
					ref={panel}
					onMouseLeave={leave}
					anchor={anchor}
					gap={0}
					side="top"
					motion={false}
					className="w-96 max-w-[calc(100vw-16px)] font-sans text-fg text-xs"
					bodyClassName="space-y-2 p-3"
				>
					{tip}
				</Floating>
			)}
		</div>
	);
}
