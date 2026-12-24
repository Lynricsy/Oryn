/**
 * Jupyter Notebook（nbformat 4）只读渲染：Markdown 单元走站内 Markdown 渲染，代码单元按内核语言高亮，
 * 输出按 MIME 优先级取一种：位图 / SVG（`data:` URL 的 `<img>`）→ HTML（惰性 iframe）→ Markdown → LaTeX → JSON → 纯文本；
 * 错误输出去掉 ANSI 转义后显示 traceback。不启动内核，也不执行单元格。
 * 在线程里打开时，左侧一栏可点选单元格；右键（触屏长按左侧一栏）或底部按钮「交给 agent 解释」把它们插入输入框，不发送。
 */
import { type ReactNode, useEffect, useMemo, useRef, useState } from "react";
import { useTranslation } from "react-i18next";
import {
	resolveAskThread,
	useContextTarget,
} from "../../../lib/context-menu/registry";
import { insertIntoComposer } from "../../../state/composer-drafts";
import { CodeBlock, Markdown } from "../../markdown/Markdown";
import { ImageViewer } from "../../ui/ImageViewer";
import { Icon } from "../../ui/icons";
import { Button } from "../../ui/primitives";
import { InertFrame } from "./InertFrame";
import {
	ANSI,
	errorText,
	formatCellsQuote,
	IMAGE_TYPES,
	joined,
	type MultiLine,
	type NbCell,
	type NbOutput,
	notebookLang,
	parseNotebook,
} from "./notebook-model";

/** 纯文本输出（stream / text/plain / traceback / raw 单元）的样式。 */
const TEXT_BLOCK =
	"whitespace-pre-wrap break-words rounded-md px-2.5 py-1.5 font-mono text-xs";

function RichOutput({
	data,
	title,
}: {
	data: Record<string, MultiLine | object>;
	title: string;
}): ReactNode {
	const { t } = useTranslation();
	const [viewingSrc, setViewingSrc] = useState<string | null>(null);
	const str = (k: string) => {
		const v = data[k];
		return typeof v === "string" || Array.isArray(v)
			? joined(v as MultiLine)
			: undefined;
	};
	const renderZoomable = (src: string) => (
		<>
			<button
				type="button"
				onClick={() => setViewingSrc(src)}
				aria-label={t("image.lightbox.fullscreen")}
				title={t("image.lightbox.fullscreen")}
				className="block max-w-full cursor-zoom-in rounded-sm focus-visible:outline-2 focus-visible:outline-[var(--ring)] focus-visible:outline-offset-2"
			>
				<img src={src} alt={title} className="block max-w-full bg-white" />
			</button>
			{viewingSrc && (
				<ImageViewer
					entry="notebook"
					src={viewingSrc}
					alt={title}
					caption={title}
					onClose={() => setViewingSrc(null)}
				/>
			)}
		</>
	);
	for (const type of IMAGE_TYPES) {
		const b64 = str(type);
		if (b64)
			return renderZoomable(`data:${type};base64,${b64.replace(/\s+/g, "")}`);
	}
	const svg = str("image/svg+xml");
	if (svg)
		return renderZoomable(
			`data:image/svg+xml;charset=utf-8,${encodeURIComponent(svg)}`,
		);
	const html = str("text/html");
	if (html) return <InertFrame html={html} title={title} autoHeight />;
	const md = str("text/markdown");
	if (md) return <Markdown text={md} />;
	const latex = str("text/latex");
	if (latex) return <Markdown text={latex} />;
	const json = data["application/json"];
	if (json !== undefined)
		return <CodeBlock code={JSON.stringify(json, null, 2)} lang="json" />;
	const plain = str("text/plain");
	if (plain !== undefined)
		return (
			<pre className={`${TEXT_BLOCK} bg-inset`}>{plain.replace(ANSI, "")}</pre>
		);
	return null;
}

function Output({ out, title }: { out: NbOutput; title: string }): ReactNode {
	switch (out.output_type) {
		case "stream":
			return (
				<pre
					className={`${TEXT_BLOCK} ${out.name === "stderr" ? "bg-warn/8 text-warn" : "bg-inset"}`}
				>
					{joined(out.text).replace(ANSI, "")}
				</pre>
			);
		case "error":
			return (
				<pre className={`${TEXT_BLOCK} bg-err/8 text-err`}>
					{errorText(out)}
				</pre>
			);
		default:
			return out.data ? <RichOutput data={out.data} title={title} /> : null;
	}
}

/** 一个单元格的正文（源码与输出）。 */
function CellBody({
	cell,
	n,
	lang,
}: {
	cell: NbCell;
	n: number;
	lang: string;
}): ReactNode {
	const { t } = useTranslation();
	const src = joined(cell.source);
	if (cell.cell_type === "markdown") return <Markdown text={src} />;
	if (cell.cell_type === "raw")
		return <pre className={`${TEXT_BLOCK} bg-inset`}>{src}</pre>;
	return (
		<div className="flex min-w-0 flex-col gap-1.5">
			<CodeBlock code={src} lang={lang} />
			{cell.outputs?.map((out, j) => (
				<div
					// biome-ignore lint/suspicious/noArrayIndexKey: 输出没有稳定标识，只读列表顺序不变
					key={j}
					className="min-w-0 overflow-x-auto"
				>
					<Output out={out} title={t("files.preview.notebook.output", { n })} />
				</div>
			))}
		</div>
	);
}

const GUTTER =
	"flex w-10 shrink-0 flex-col items-end gap-0.5 rounded-sm pt-1.5 pr-1 font-mono text-2xs text-faint";

export default function NotebookPreview({
	text,
	path,
}: {
	text: string;
	path: string;
}): ReactNode {
	const { t } = useTranslation();
	const parsed = useMemo(() => {
		try {
			return { nb: parseNotebook(text) };
		} catch (e) {
			return { error: e };
		}
	}, [text]);
	// 选择按单元格下标记，内容一变下标就可能错位，所以和当时的内容绑在一起
	const [picked, setPicked] = useState<{
		text: string;
		cells: ReadonlySet<number>;
	}>({ text, cells: new Set() });
	const selected = picked.text === text ? picked.cells : new Set<number>();
	const rootEl = useRef<HTMLDivElement | null>(null);
	// 归哪个线程由外层登记决定（与右键菜单同一来源）；没有线程的页面（设置、仓库浏览）不提供选择
	const [threadId, setThreadId] = useState<string | null>(null);
	useEffect(() => setThreadId(resolveAskThread(rootEl.current)), []);

	const nb = parsed.nb;
	const clear = () => setPicked({ text, cells: new Set() });
	const toggle = (i: number) => {
		const cells = new Set(selected);
		if (!cells.delete(i)) cells.add(i);
		setPicked({ text, cells });
	};
	const explain = (to: string, cells: Iterable<number>) => {
		if (!nb) return;
		insertIntoComposer(
			to,
			formatCellsQuote(
				nb,
				path,
				[...cells].sort((a, b) => a - b),
			),
		);
		clear();
	};
	// 右键点在选中的单元格上：作用于全部选中项；点在没选中的单元格上：只作用于它
	const ctxRef = useContextTarget<HTMLDivElement>({
		items: (req) => {
			const to = req.askThreadId;
			if (!to) return null;
			const at = req.target.closest<HTMLElement>("[data-nb-cell]");
			const index = at ? Number(at.dataset.nbCell) : null;
			const cells =
				index === null || selected.has(index) ? [...selected] : [index];
			if (cells.length === 0) return null;
			return [
				{
					key: "notebook",
					items: [
						{
							key: "explainCells",
							icon: "sparkle",
							label: t("files.preview.notebook.explain"),
							hint:
								cells.length > 1
									? t("files.preview.notebook.selected", {
											count: cells.length,
										})
									: undefined,
							onSelect: () => explain(to, cells),
						},
					],
				},
			];
		},
	});

	if (!nb)
		return (
			<p className="p-3 text-err text-sm">
				{t("files.preview.notebook.invalid", {
					reason: String(parsed.error),
				})}
			</p>
		);
	const lang = notebookLang(nb);
	return (
		<div
			ref={(el) => {
				rootEl.current = el;
				ctxRef(el);
			}}
			className="flex h-full min-h-0 flex-col"
		>
			<div className="min-h-0 flex-1 overflow-y-auto px-3 py-3">
				{nb.metadata?.kernelspec?.display_name && (
					<p className="mb-3 text-faint text-xs">
						{nb.metadata.kernelspec.display_name}
					</p>
				)}
				{nb.cells.length === 0 && (
					<p className="text-faint text-sm">
						{t("files.preview.notebook.empty")}
					</p>
				)}
				<div className="flex flex-col gap-2">
					{nb.cells.map((cell, i) => {
						const on = selected.has(i);
						const key = `${i}:${cell.cell_type}`;
						const gutter = (
							<>
								<span>#{i + 1}</span>
								{cell.cell_type === "code" && (
									<span>[{cell.execution_count ?? " "}]</span>
								)}
							</>
						);
						return (
							<div
								key={key}
								data-nb-cell={i}
								className={`flex min-w-0 gap-2 rounded-md p-1 ${on ? "bg-accent/10" : ""}`}
							>
								{threadId ? (
									<button
										type="button"
										aria-pressed={on}
										aria-label={t("files.preview.notebook.select", {
											n: i + 1,
										})}
										title={t("files.preview.notebook.selectHint")}
										// 长按只登记在左侧这一栏：正文里的长按仍用来选文字
										data-ctx-touch=""
										className={`${GUTTER} cursor-pointer touch-manipulation select-none hover:bg-hover hover:text-fg`}
										onClick={() => toggle(i)}
									>
										<span
											className={`grid h-4 w-4 place-items-center rounded-sm border ${on ? "border-accent bg-accent text-accent-fg" : "border-border-strong"}`}
										>
											{on && <Icon name="check" size={11} />}
										</span>
										{gutter}
									</button>
								) : (
									<div className={GUTTER}>{gutter}</div>
								)}
								<div className="min-w-0 flex-1">
									<CellBody cell={cell} n={i + 1} lang={lang} />
								</div>
							</div>
						);
					})}
				</div>
			</div>
			{threadId && selected.size > 0 && (
				<div className="flex shrink-0 items-center gap-2 border-border border-t bg-raised px-3 py-1.5 text-xs">
					<span className="min-w-0 flex-1 truncate" aria-live="polite">
						{t("files.preview.notebook.selected", { count: selected.size })}
					</span>
					<Button size="sm" variant="ghost" onClick={clear}>
						{t("files.preview.notebook.clear")}
					</Button>
					<Button
						size="sm"
						variant="primary"
						icon="sparkle"
						onClick={() => explain(threadId, selected)}
					>
						{t("files.preview.notebook.explain")}
					</Button>
				</div>
			)}
		</div>
	);
}
