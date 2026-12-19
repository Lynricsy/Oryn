import type { TFunction } from "i18next";
import { lazy, type ReactNode, Suspense, useCallback, useState } from "react";
import { useTranslation } from "react-i18next";
import { Icon } from "../components/ui/icons";
import type { MenuItem } from "../components/ui/primitives";
import { useContextTarget } from "../lib/context-menu/registry";
import { HeatChart, Legend } from "./SpotlightHeat";
import { isTrace, saving, type Trace, tones, VIEW_LINES } from "./spotlight";
import type { ToolRenderHost, ToolResultLike } from "./types";
import { detailsRecord } from "./util";

const SpotlightSheet = lazy(() => import("./SpotlightSheet"));
export type ReadSpill = NonNullable<ToolRenderHost["readSpotlight"]>;

/** 一条可能带 Spotlight 记录的结果；`commandIndex` 指向脚本里的工具命令（嵌套记录）。 */
export interface SpotlightSource {
	result: ToolResultLike;
	commandIndex?: number;
}

interface Summary {
	held: boolean;
	capped: boolean;
	saved: number;
	/** 模型实际收到的是剪裁稿 */
	applied: boolean;
	/** 对照组 / 为编辑保留 / 仅规则 */
	status: string | null;
	/** 节省量或「未采用剪裁」 */
	change: string;
	/** 详情弹窗标题 */
	label: string;
}

function summarize(
	trace: Trace,
	nested: boolean,
	t: TFunction,
	lang: string,
): Summary {
	const held = Boolean(trace.gated || trace.holdout);
	// 多窗口可能只有部分窗口被 plain-cap 拦下，仍按本次实际合计量展示。
	const capped =
		!trace.original &&
		!held &&
		(trace.cappedTokens !== undefined ||
			(trace.steps.includes("plain-cap") && !trace.savedTokens));
	const saved = saving(trace);
	const kind = held
		? saved < 0
			? "wouldAdd"
			: "wouldSave"
		: saved < 0
			? "added"
			: saved > 0
				? "saved"
				: "same";
	const status = trace.gated
		? t("spotlightTrace.gated")
		: trace.holdout
			? t("spotlightTrace.holdout")
			: trace.scoreFree
				? t("spotlightTrace.rules")
				: null;
	const change = capped
		? t("spotlightTrace.capped")
		: t(`spotlightTrace.${kind}`, { n: Math.abs(saved).toLocaleString(lang) });
	const label = ["Spotlight", nested ? trace.tool : null, status, change]
		.filter(Boolean)
		.join(" · ");
	return {
		held,
		capped,
		saved,
		applied: !held && !capped,
		status,
		change,
		label,
	};
}

function traceOf(result: ToolResultLike): Trace | null {
	const value = detailsRecord(result)?.spotlight;
	return isTrace(value) ? value : null;
}

/**
 * 工具卡的 Spotlight 入口：不在卡片上直接显示，挂进卡片的右键菜单。每条记录是一项，悬停（或 →）展开的子菜单
 * 顶部是概览卡（节省量、token 流向、行热度、保留情况），下面一项打开完整的剪裁详情。
 * 返回的 `ref` 挂到卡片根元素上；`sheet` 是详情弹窗，渲染在卡片旁边。
 */
export function useSpotlightMenu(
	read: ReadSpill | undefined,
	sources: readonly SpotlightSource[],
): { ref: (el: Element | null) => void; sheet: ReactNode } {
	const { t, i18n } = useTranslation();
	const [open, setOpen] = useState<number | null>(null);
	const ref = useContextTarget<Element>({
		items: () => {
			if (!read) return null;
			const items: MenuItem[] = [];
			sources.forEach((source, i) => {
				const trace = traceOf(source.result);
				if (!trace) return;
				const nested = source.commandIndex !== undefined;
				const s = summarize(trace, nested, t, i18n.language);
				items.push({
					key: `spotlight-${i}`,
					leading: (
						<Icon
							name="star"
							size={14}
							weight={s.applied ? "fill" : "regular"}
							className={s.applied ? "text-[var(--accent-ink)]" : undefined}
						/>
					),
					label: nested ? `Spotlight · ${trace.tool}` : "Spotlight",
					hint: s.change,
					note: <SpotlightCard trace={trace} nested={nested} summary={s} />,
					children: [
						{
							key: "open",
							icon: "eye",
							label: t("spotlightTrace.open"),
							onSelect: () => setOpen(i),
						},
					],
				});
			});
			return items.length ? [{ key: "spotlight", items }] : null;
		},
	});
	const source = open === null ? undefined : sources[open];
	const trace = source && traceOf(source.result);
	const sheet =
		read && source && trace ? (
			<SheetHost
				read={read}
				source={source}
				trace={trace}
				onClose={() => setOpen(null)}
			/>
		) : null;
	return { ref, sheet };
}

function SheetHost({
	read,
	source,
	trace,
	onClose,
}: {
	read: ReadSpill;
	source: SpotlightSource;
	trace: Trace;
	onClose: () => void;
}): ReactNode {
	const { t, i18n } = useTranslation();
	const { commandIndex } = source;
	// 弹窗按 read 的身份决定是否重新读取原文：嵌套记录的读取器要稳定
	const readChild = useCallback(
		(url: string, signal: AbortSignal) => read(url, signal, commandIndex),
		[read, commandIndex],
	);
	const nested = commandIndex !== undefined;
	return (
		<Suspense
			fallback={
				<span role="status" className="sr-only">
					{t("spotlightTrace.loading")}
				</span>
			}
		>
			<SpotlightSheet
				key={trace.original?.url}
				label={summarize(trace, nested, t, i18n.language).label}
				trace={trace}
				result={source.result}
				read={nested ? readChild : read}
				onClose={onClose}
			/>
		</Suspense>
	);
}

/** 右键子菜单顶部的概览卡。 */
function SpotlightCard({
	trace,
	nested,
	summary,
}: {
	trace: Trace;
	nested: boolean;
	summary: Summary;
}): ReactNode {
	const { t, i18n } = useTranslation();
	const fmt = (n: number) => n.toLocaleString(i18n.language);
	const { original } = trace;
	const { applied, held, saved, status, change } = summary;
	// 与 saving() 同一基准：有普通结果时节省量相对普通结果算，旧记录相对原始输入。
	// 条形是模型收到（或假设收到）的量占该基准的比例，流向两端之差即节省量。
	const plain = trace.plainTokens !== undefined;
	const base = trace.plainTokens ?? trace.inTokens;
	const ratio = base > 0 ? Math.min(1, trace.outTokens / base) : null;
	return (
		<div className="flex w-64 max-w-full flex-col gap-2 font-sans">
			<div className="flex min-w-0 items-center gap-1.5">
				<Icon
					name="star"
					size={13}
					weight={applied ? "fill" : "regular"}
					className={`shrink-0 ${applied ? "text-[var(--accent-ink)]" : "text-faint"}`}
				/>
				<span className="font-semibold text-fg">Spotlight</span>
				{nested && (
					<span className="truncate font-mono text-faint">{trace.tool}</span>
				)}
				{status && (
					<span className="ml-auto shrink-0 rounded-full bg-hover px-1.5 py-px text-2xs text-muted">
						{status}
					</span>
				)}
			</div>
			<div
				className={`font-semibold text-base tabular-nums leading-tight ${applied && saved > 0 ? "text-[var(--accent-ink)]" : "text-fg"}`}
			>
				{change}
			</div>
			{ratio !== null && (
				<div className="flex flex-col gap-1">
					<div
						aria-hidden
						className="h-1 overflow-hidden rounded-full bg-hover"
					>
						<div
							className="h-full rounded-full"
							style={{
								width: `${Math.max(ratio * 100, 2)}%`,
								background: applied ? tones.a : tones.s,
							}}
						/>
					</div>
					<span className="text-muted tabular-nums">
						{t(plain ? "spotlightTrace.plain" : "spotlightTrace.input")}{" "}
						{t("spotlightTrace.flow", {
							from: fmt(base),
							to: fmt(trace.outTokens),
						})}
					</span>
				</div>
			)}
			{original && (
				<>
					<div className="h-9 rounded-md bg-[var(--panel)] px-1.5 pt-1.5">
						<HeatChart
							original={original}
							from={0}
							end={Math.min(original.lines, VIEW_LINES)}
						/>
					</div>
					<Legend original={original} held={held} brief />
				</>
			)}
			<div className="truncate font-mono text-2xs text-faint">
				{trace.steps.join(" → ")}
			</div>
		</div>
	);
}
