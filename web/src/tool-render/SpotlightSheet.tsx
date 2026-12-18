import { type ReactNode, useEffect, useMemo, useState } from "react";
import { useTranslation } from "react-i18next";
import { Dialog } from "../components/ui/primitives";
import { SpotlightCode } from "./SpotlightCode";
import { Legend } from "./SpotlightHeat";
import type { ReadSpill } from "./SpotlightNotice";
import type { Trace } from "./spotlight";
import type { ToolResultLike } from "./types";
import { stripAnsi } from "./util";

// 两个 spill 各自结束，关窗就中止。旧记录只有原文，没有另存的假设结果。
function useSpill(read: ReadSpill, url?: string) {
	const [file, setFile] = useState<{
		url: string;
		read: ReadSpill;
		data: { text: string; truncated: boolean } | null;
	}>();
	useEffect(() => {
		if (!url) return;
		const controller = new AbortController();
		const { signal } = controller;
		void read(url, signal).then(
			(data) => {
				if (!signal.aborted) setFile({ url, read, data });
			},
			() => {
				if (!signal.aborted) setFile({ url, read, data: null });
			},
		);
		return () => controller.abort();
	}, [read, url]);
	return !url
		? null
		: file?.url === url && file.read === read
			? file.data
			: undefined;
}

const fields = [
	"intent",
	"said",
	"task",
	"commands",
	"source",
	"probe",
	"model",
	"thinking",
] as const;

function Request({ request }: { request: Record<string, unknown> }) {
	const { t } = useTranslation();
	const rows: ReactNode[] = [];
	for (const name of fields) {
		const raw = request[name];
		const value =
			name === "commands" && Array.isArray(raw)
				? raw
						.slice(0, 3)
						.filter((v) => typeof v === "string")
						.join("\n")
				: raw;
		if (typeof value !== "string" || !value.trim()) continue;
		rows.push(
			<div key={name} className="grid grid-cols-[5rem_minmax(0,1fr)] gap-2">
				<dt className="text-muted" title={name}>
					{t(`spotlightTrace.param.${name}`)}
				</dt>
				<dd className="max-h-40 overflow-y-auto whitespace-pre-wrap font-mono [overflow-wrap:anywhere]">
					{stripAnsi(value)}
				</dd>
			</div>,
		);
	}
	if (!rows.length) return null;
	return (
		<details className="group text-xs">
			<summary className="cursor-pointer py-1 font-medium">
				{t("spotlightTrace.request")}
				{typeof request.intent === "string" && (
					<span className="ml-2 inline-block max-w-[60%] truncate align-bottom font-normal text-muted group-open:hidden">
						{request.intent}
					</span>
				)}
			</summary>
			<dl className="space-y-2 py-1">{rows}</dl>
		</details>
	);
}

const pre =
	"max-h-60 overflow-auto whitespace-pre-wrap rounded-md bg-inset px-3 py-2 font-mono text-xs [overflow-wrap:anywhere]";

export default function SpotlightSheet({
	trace,
	result,
	label,
	read,
	onClose,
}: {
	trace: Trace;
	result: ToolResultLike;
	label: string;
	read: ReadSpill;
	onClose: () => void;
}): ReactNode {
	const { t, i18n } = useTranslation();
	const { original, request } = trace;
	const held = Boolean(trace.gated || trace.holdout);
	const source = useSpill(read, original?.url);
	const shaped = useSpill(read, held ? original?.shapedUrl : undefined);
	// 与 Core 的原始结果拼接一致。不能给文本块间补换行，否则 map 的备注位置会整体偏移。
	const actual = useMemo(() => {
		const parts: string[] = [];
		for (const block of result.content) {
			if (
				block?.type === "text" &&
				"text" in block &&
				typeof block.text === "string"
			)
				parts.push(block.text);
		}
		return parts.length ? stripAnsi(parts.join("")) : undefined;
	}, [result]);
	const reduced = held ? shaped?.text : actual;
	const notes = useMemo(() => {
		const map = original?.map;
		if (!map || !reduced) return "";
		return reduced
			.split("\n", map.length)
			.filter((line, index) => map[index] === null && line.trim())
			.join("\n");
	}, [original, reduced]);
	const size = (tokens: number, chars?: number) =>
		`${tokens.toLocaleString(i18n.language)} token${chars === undefined ? "" : ` / ${t("spotlightTrace.chars", { n: chars.toLocaleString(i18n.language) })}`}`;
	return (
		<Dialog open size="xl" onClose={onClose} title={label} wrapTitle>
			<div className="min-w-0 space-y-3 text-fg text-xs [overflow-wrap:anywhere]">
				<div className="space-y-1">
					<div className="flex flex-wrap gap-x-3 font-mono">
						<strong>{trace.tool}</strong>
						<span className="text-muted">{trace.steps.join(" → ")}</span>
					</div>
					<div className="flex flex-wrap gap-x-4 gap-y-1 text-muted tabular-nums">
						<span>
							{t("spotlightTrace.input")} {size(trace.inTokens, trace.inChars)}
						</span>
						{trace.plainTokens !== undefined && (
							<span>
								{t("spotlightTrace.plain")}{" "}
								{size(trace.plainTokens, trace.plainChars)}
							</span>
						)}
						<span>
							{t(
								held ? "spotlightTrace.hypothetical" : "spotlightTrace.actual",
							)}{" "}
							{size(trace.outTokens, trace.outChars)}
						</span>
						{trace.cappedTokens !== undefined && (
							<span>
								{t("spotlightTrace.capped")}{" "}
								{size(trace.cappedTokens, trace.cappedChars)}
							</span>
						)}
					</div>
					{held && <p>{t("spotlightTrace.held")}</p>}
					{trace.steps.includes("plain-cap") && (
						<p>{t("spotlightTrace.capReason")}</p>
					)}
				</div>
				{request && <Request request={request} />}
				{original && (
					<>
						<Legend original={original} held={held} />
						{source === undefined ? (
							<p role="status">{t("spotlightTrace.loading")}</p>
						) : (
							<>
								{source === null ? (
									<p className="text-muted">
										{t("spotlightTrace.unavailable")}
									</p>
								) : (
									source.truncated && (
										<p className="text-muted">
											{t("spotlightTrace.truncated")}
										</p>
									)
								)}
								<SpotlightCode original={original} text={source?.text} />
							</>
						)}
					</>
				)}
				{notes && (
					<div className="space-y-1">
						<h3 className="font-medium">
							{t(held ? "spotlightTrace.wouldNotes" : "spotlightTrace.notes")}
						</h3>
						<pre className={pre}>{notes}</pre>
					</div>
				)}
				<details open={!source}>
					<summary className="cursor-pointer py-1 font-medium">
						{t("spotlightTrace.actual")}
					</summary>
					<pre className={pre}>
						{actual ?? t("spotlightTrace.missingResult")}
					</pre>
				</details>
				{held && (
					<details open={!source}>
						<summary className="cursor-pointer py-1 font-medium">
							{t("spotlightTrace.hypothetical")}
							{shaped?.truncated && ` · ${t("spotlightTrace.truncated")}`}
						</summary>
						<pre className={pre}>
							{shaped === undefined
								? t("spotlightTrace.loading")
								: shaped
									? stripAnsi(shaped.text)
									: t("spotlightTrace.missingCut")}
						</pre>
					</details>
				)}
			</div>
		</Dialog>
	);
}
