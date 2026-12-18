import {
	lazy,
	type ReactNode,
	Suspense,
	useCallback,
	useMemo,
	useState,
} from "react";
import { useTranslation } from "react-i18next";
import { Icon } from "../components/ui/icons";
import { HeatChart, Legend, TraceButton } from "./SpotlightHeat";
import { isTrace, saving, type Trace, VIEW_LINES } from "./spotlight";
import type { ToolRenderHost, ToolResultLike } from "./types";
import { detailsRecord } from "./util";

const SpotlightSheet = lazy(() => import("./SpotlightSheet"));
export type ReadSpill = NonNullable<ToolRenderHost["readSpotlight"]>;

export function SpotlightNotice({
	result,
	commandIndex,
	read,
}: {
	result: ToolResultLike;
	commandIndex?: number;
	read: ReadSpill;
}): ReactNode {
	const value = detailsRecord(result)?.spotlight;
	const trace = useMemo(() => (isTrace(value) ? value : null), [value]);
	const readChild = useCallback(
		(url: string, signal: AbortSignal) => read(url, signal, commandIndex),
		[read, commandIndex],
	);
	if (!trace) return null;
	return (
		<Notice
			trace={trace}
			result={result}
			nested={commandIndex !== undefined}
			read={commandIndex === undefined ? read : readChild}
		/>
	);
}

function Notice({
	trace,
	read,
	result,
	nested,
}: {
	trace: Trace;
	nested: boolean;
	read: ReadSpill;
	result: ToolResultLike;
}) {
	const { t, i18n } = useTranslation();
	const [open, setOpen] = useState(false);
	const { original, scoreFree } = trace;
	const held = Boolean(trace.gated || trace.holdout);
	// 多窗口可能只有部分窗口被 plain-cap 拦下，仍按本次实际合计量展示。
	const capped =
		!original &&
		!held &&
		(trace.cappedTokens !== undefined ||
			(trace.steps.includes("plain-cap") && !trace.savedTokens));
	const saved = saving(trace);
	const change = held
		? saved < 0
			? "wouldAdd"
			: "wouldSave"
		: saved < 0
			? "added"
			: saved > 0
				? "saved"
				: "same";
	const label = [
		"Spotlight",
		nested ? trace.tool : null,
		trace.gated
			? t("spotlightTrace.gated")
			: trace.holdout
				? t("spotlightTrace.holdout")
				: scoreFree
					? t("spotlightTrace.rules")
					: null,
		capped
			? t("spotlightTrace.capped")
			: t(`spotlightTrace.${change}`, {
					n: Math.abs(saved).toLocaleString(i18n.language),
				}),
	]
		.filter(Boolean)
		.join(" · ");
	const applied = !held && !capped;
	return (
		<>
			<TraceButton
				onClick={() => setOpen(true)}
				className={`flex min-h-6 max-w-full cursor-pointer items-center gap-1.5 rounded-sm px-1.5 text-left font-sans text-xs tabular-nums hover:bg-hover ${applied && original ? "text-[var(--accent-ink)]" : "text-muted"}`}
				tip={
					original && (
						<>
							<div className="h-12">
								<HeatChart
									original={original}
									from={0}
									end={Math.min(original.lines, VIEW_LINES)}
								/>
							</div>
							<Legend original={original} held={held} brief />
						</>
					)
				}
			>
				{applied && (
					<span className="relative shrink-0">
						{saved > 10_000 && (
							<span
								aria-hidden
								className="absolute -bottom-0.5 -left-1 h-1 w-2.5 -rotate-45 border-current border-y"
							/>
						)}
						<Icon
							name="star"
							size={14}
							weight={saved > 10_000 ? "regular" : "fill"}
						/>
					</span>
				)}
				<span>{label}</span>
				<Icon name="chevronRight" size={11} className="shrink-0" />
			</TraceButton>
			{open && (
				<Suspense
					fallback={
						<span role="status" className="text-muted text-xs">
							{t("spotlightTrace.loading")}
						</span>
					}
				>
					<SpotlightSheet
						key={original?.url}
						label={label}
						trace={trace}
						result={result}
						read={read}
						onClose={() => setOpen(false)}
					/>
				</Suspense>
			)}
		</>
	);
}
