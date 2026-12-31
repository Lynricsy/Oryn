/**
 * 文件预览 / 编辑：`stat` 后按 `previewKind`（扩展名优先，其次 MIME 与 `text` 嗅探）分流——
 * - 文本且 ≤2MiB：CodeMirror 编辑器（懒加载）；更大：只读显示前 256KiB；
 *   Markdown、CSV/TSV、JSONL、HTML、Notebook、mermaid、SVG 另有「预览 / 源码」切换，缺省显示预览（有草稿时显示源码），
 *   预览跟随未保存的草稿；源码被截断时，预览以及跳到截断处之后某一行的源码改读整份文件（≤64MiB）；
 *   文件更大或整份读不到时只有开头，要跳的行不在其中就不跳，并提示该行未载入；
 * - 整份读入的预览（≤64MiB）：图片（含 HEIC / TIFF / PSD 本地解码）、PDF、Word、电子表格、演示文稿、字体、压缩包目录、3D 模型；
 * - 音视频：下载地址直接作 `<video>` / `<audio>` 的 src，按 Range 流式播放；
 * - SQLite：核对文件头后在 orb 里分页查询，不下载数据库；来源不支持查询（没有运行中的 orb）时给出说明；
 * - 其它或超过上限：类型、大小与下载按钮。
 * 不可信内容的边界：HTML 类内容只进惰性 iframe（不执行脚本、不发请求，见 InertFrame）；图片只经 `<img>`；
 * 表格、压缩包目录等一律作为文本交给 React 转义。
 * 保存带 `etag`；412 `modified` → 对话框「覆盖 / 重新加载」。只读（`readOnly`，如停机 orb 的预览）时不可编辑、保存或丢弃草稿。
 * 给了 `onToArtifact` 且是 Office 文件（含旧版与 OpenDocument）时，下载按钮旁有「转为 artifact」。
 * 读取遇到唤醒超时或停机预览的索引构建中时按 `withWakeRetry` 等待重试。
 * 草稿存在 `drafts` store（按来源 + 路径），换文件、关面板、换线程回来后仍在；
 * 保存期间继续编辑时，保存完成只把基线前移，不覆盖较新的草稿。
 * 预览（非编辑器）里的选区有「解释这里」「请改这里」：带路径插入输入框（不发送）；选中文字在显示的文本里
 * 恰好出现一次时附上行号。
 */
import {
	lazy,
	type ReactNode,
	Suspense,
	useCallback,
	useEffect,
	useMemo,
	useRef,
	useState,
} from "react";
import { useTranslation } from "react-i18next";
import { ApiError } from "../../api/client";
import i18n from "../../i18n";
import {
	isLegacyOfficeName,
	officeTypeOfName,
} from "../../lib/artifacts/office/formats";
import { useContextTarget } from "../../lib/context-menu/registry";
import { anchorOf } from "../../lib/context-menu/selection";
import {
	type FileEntry,
	type FileSource,
	isSqliteFile,
	isWithin,
	MAX_EDIT_BYTES,
	MAX_PREVIEW_BLOB_BYTES,
	PREVIEW_BYTES,
	type SqliteReader,
} from "../../lib/file-source";
import { formatBytes, formatDateTime } from "../../lib/format";
import {
	type BlobViewer,
	previewKind,
	type TextRender,
} from "../../lib/preview-kind";
import { AROUND_MAX } from "../../lib/side-ask";
import { insertIntoComposer } from "../../state/composer-drafts";
import { quoteFence } from "../../state/review-drafts";
import { Markdown, type RelativeUrls } from "../markdown/Markdown";
import { Badge } from "../ui/data";
import { FileTypeIcon } from "../ui/FileTypeIcon";
import { Icon } from "../ui/icons";
import {
	Button,
	Dialog,
	ErrorText,
	IconButton,
	type MenuItem,
	Spinner,
	tabClass,
} from "../ui/primitives";
import { LoadError, Skeleton } from "../ui/QueryState";
import {
	discardDraft,
	draftKey,
	editDraft,
	markSaved,
	useDraft,
} from "./drafts";
import { copyFilePath } from "./file-actions";
import { type RetryWait, withWakeRetry } from "./hooks";
import { InertFrame } from "./preview/InertFrame";
import MediaPreview from "./preview/MediaPreview";
import { PreviewBoundary } from "./preview/PreviewBoundary";

const CodeEditor = lazy(() => import("../editor/CodeEditor"));
const ImagePreview = lazy(() => import("./preview/ImagePreview"));
const PdfPreview = lazy(() => import("./preview/PdfPreview"));
const DocxPreview = lazy(() => import("./preview/DocxPreview"));
const SheetPreview = lazy(() => import("./preview/SheetPreview"));
const SlidesPreview = lazy(() => import("./preview/SlidesPreview"));
const FontPreview = lazy(() => import("./preview/FontPreview"));
const ArchivePreview = lazy(() => import("./preview/ArchivePreview"));
const ModelPreview = lazy(() => import("./preview/ModelPreview"));
const CsvPreview = lazy(() => import("./preview/CsvPreview"));
const JsonlPreview = lazy(() => import("./preview/JsonlPreview"));
const NotebookPreview = lazy(() => import("./preview/NotebookPreview"));
const SqlitePreview = lazy(() => import("./preview/SqlitePreview"));

type Loaded =
	| {
			kind: "text";
			entry: FileEntry;
			text: string;
			etag?: string;
			/** 只显示了前 `PREVIEW_BYTES`（太大或读取被截断） */
			truncated: boolean;
			readOnly: boolean;
			render?: TextRender;
	  }
	| { kind: "blob"; entry: FileEntry; viewer: BlobViewer; blob: Blob }
	| { kind: "media"; entry: FileEntry; media: "video" | "audio"; src: string }
	| { kind: "sqlite"; entry: FileEntry; reader: SqliteReader }
	| {
			kind: "binary";
			entry: FileEntry;
			/**
			 * 有预览方式但这里用不了：`tooLarge` 超过 `MAX_PREVIEW_BLOB_BYTES`；
			 * `noOrb` 是 SQLite 数据库，但来源没有运行中的 orb 可查询
			 */
			reason?: "tooLarge" | "noOrb";
	  };

function BlobView({
	viewer,
	blob,
	name,
	path,
}: {
	viewer: BlobViewer;
	blob: Blob;
	name: string;
	path: string;
}): ReactNode {
	switch (viewer) {
		case "image":
		case "heic":
		case "tiff":
		case "psd":
			return <ImagePreview blob={blob} name={name} decoder={viewer} />;
		case "pdf":
			return <PdfPreview blob={blob} name={name} />;
		case "docx":
			return <DocxPreview blob={blob} name={name} />;
		case "sheet":
			return <SheetPreview blob={blob} name={name} path={path} />;
		case "slides":
			return <SlidesPreview blob={blob} name={name} />;
		case "font":
			return <FontPreview blob={blob} name={name} />;
		case "archive":
			return <ArchivePreview blob={blob} name={name} />;
		case "model":
			return <ModelPreview blob={blob} name={name} />;
	}
}

/** 文本的渲染视图；`text` 为当前内容（含未保存的草稿）。 */
function TextView({
	render,
	text,
	partial,
	name,
	path,
	relativeTo,
	onJumpToLine,
}: {
	render: TextRender;
	text: string;
	/** `text` 只是文件的开头（文件超过预览上限） */
	partial: boolean;
	name: string;
	path: string;
	relativeTo?: RelativeUrls;
	onJumpToLine: (line: number) => void;
}): ReactNode {
	// SVG 以 Blob 交给图片查看器（`data:` URL 显示）；只随内容变化重建
	const svg = useMemo(
		() => (render === "svg" ? new Blob([text]) : null),
		[render, text],
	);
	switch (render) {
		case "markdown":
			return (
				<div className="h-full overflow-y-auto px-4 py-3">
					<Markdown text={text} relativeTo={relativeTo} document />
				</div>
			);
		case "mermaid":
			return (
				<div className="h-full overflow-auto px-4 py-3">
					<Markdown text={`\`\`\`mermaid\n${text}\n\`\`\``} />
				</div>
			);
		case "table":
			return (
				<CsvPreview text={text} name={name} path={path} partial={partial} />
			);
		case "jsonl":
			return (
				<JsonlPreview
					text={text}
					partial={partial}
					onJumpToLine={onJumpToLine}
				/>
			);
		case "html":
			return <InertFrame html={text} title={name} />;
		case "notebook":
			return <NotebookPreview text={text} path={path} />;
		case "svg":
			return svg && <ImagePreview blob={svg} name={name} decoder="image" />;
	}
}

/**
 * 文件预览选区的精确引用：首行「前缀 `路径` 第 a–b 行」，之后是选中文字的代码块。
 * 选中文字（去掉首尾空行）在 `shown` 里恰好出现一次时才有行号：渲染后的预览与源码对不上时宁可不写。
 */
export function formatFileQuote({
	prefix,
	path,
	text,
	shown,
}: {
	prefix: string;
	path: string;
	text: string;
	/** 预览所显示的原文；没有（如 PDF）时为 null */
	shown: string | null;
}): string {
	const body = text.replace(/^\n+|\n+$/g, "");
	const at = shown && body ? shown.indexOf(body) : -1;
	let head = `${prefix}\`${path}\``;
	if (shown && at >= 0 && shown.indexOf(body, at + 1) < 0) {
		const start = shown.slice(0, at).split("\n").length;
		const end = start + body.split("\n").length - 1;
		const range = start === end ? `${start}` : `${start}–${end}`;
		head += ` ${i18n.t("review.quote.lines", { range })}`;
	}
	const f = quoteFence(body);
	return [head, f, body, f].join("\n");
}

export function FileViewer({
	source,
	path,
	onSaved,
	onBack,
	onDownload,
	onToArtifact,
	readOnly = false,
	relativeTo,
	fitContent = false,
	extraTab,
	jumpTo,
	rootPath,
}: {
	source: FileSource;
	path: string;
	/** 标题里的路径从这个目录算起；完整路径在悬停提示里，点一下复制 */
	rootPath?: string;
	/** 跳到某行（`n` 变化即再跳一次）：以源码显示，编辑器选中该行并滚到视野中间 */
	jumpTo?: { line: number; n: number };
	onSaved?(entry: FileEntry): void;
	/** 窄布局下返回列表 */
	onBack?(): void;
	onDownload?(path: string): void;
	/** 「转为 artifact」（一次性快照）；只对 Office 文件显示 */
	onToArtifact?(path: string): void;
	/** 只预览不编辑（来源不支持写入，如助手文件库、停机的 orb） */
	readOnly?: boolean;
	/** Markdown 预览里相对链接与图片的解析（仓库文件页：相对文件所在目录） */
	relativeTo?: RelativeUrls;
	/**
	 * 高度跟随内容（仓库文件页）：Markdown / Mermaid 预览与源码随内容伸展、由外层页面滚动；图片、音视频、表格、
	 * 网页等需要定高的视图放进 70dvh 的盒子。缺省 false：填满父元素给的高度，内部滚动。
	 */
	fitContent?: boolean;
	/** 「预览 / 源码」旁边多出的一个标签（仓库文件页的「历史」）；`active` 时正文换成 `body` */
	extraTab?: {
		label: string;
		active: boolean;
		onSelect(active: boolean): void;
		body: ReactNode;
	};
}): ReactNode {
	const { t } = useTranslation();
	const rootEl = useRef<HTMLDivElement | null>(null);
	const [loaded, setLoaded] = useState<Loaded | null>(null);
	const [loadError, setLoadError] = useState<unknown>(null);
	const key = draftKey(source.id, path);
	const draft = useDraft(key);
	const [saving, setSaving] = useState(false);
	// 保存单飞：按钮靠 saving 禁用，但编辑器的 Mod+S 直接调 save；在途时第二笔会带同一旧 etag 撞 412。
	// state 要到下一次渲染才生效，所以同步闸门用 ref
	const savingRef = useRef(false);
	const [saveError, setSaveError] = useState<unknown>(null);
	const [conflict, setConflict] = useState(false);
	/**
	 * 用户为某个文件选的视图；没选过时缺省显示预览，有草稿或文件为空（如刚新建）时显示源码。`jump` 记下选择时的跳转序号：
	 * 之后来了新的跳行请求，以请求为准（切回源码），选择作废
	 */
	const [viewChoice, setViewChoice] = useState<{
		key: string;
		source: boolean;
		jump: number | undefined;
	} | null>(null);
	/** 预览里要求跳到的行；`after` 记下当时的外部跳转序号，之后来了新的外部请求即作废。`n` 取负数，不与外部的相撞 */
	const [ownJump, setOwnJump] = useState<{
		key: string;
		line: number;
		n: number;
		after: number | undefined;
	} | null>(null);
	/** 源码被截断时预览用的整份文本 */
	const [fullText, setFullText] = useState<{
		key: string;
		text?: string;
		error?: unknown;
	} | null>(null);
	const [reloadKey, setReloadKey] = useState(0);
	const [wait, setWait] = useState<RetryWait | null>(null);

	// biome-ignore lint/correctness/useExhaustiveDependencies: reloadKey 触发重新加载
	useEffect(() => {
		const ctl = new AbortController();
		let cancelled = false;
		setLoaded(null);
		setLoadError(null);
		setSaveError(null);
		setFullText(null);
		setWait(null);
		void withWakeRetry(
			async (): Promise<Loaded> => {
				const entry = await source.stat(path);
				if (ctl.signal.aborted) throw new DOMException("Aborted", "AbortError");
				const kind = previewKind(path, entry.mime, entry.text);
				// 超出编辑上限的 SVG 截断后无法显示，整份当图片读
				const big = entry.size > MAX_EDIT_BYTES;
				if (kind.kind === "text" && kind.render === "svg" && big)
					return entry.size > MAX_PREVIEW_BLOB_BYTES
						? { kind: "binary", entry, reason: "tooLarge" }
						: {
								kind: "blob",
								entry,
								viewer: "image",
								blob: await source.readBlob(path),
							};
				if (kind.kind === "blob") {
					if (entry.size > MAX_PREVIEW_BLOB_BYTES)
						return { kind: "binary", entry, reason: "tooLarge" };
					return {
						kind: "blob",
						entry,
						viewer: kind.viewer,
						blob: await source.readBlob(path),
					};
				}
				if (kind.kind === "media") {
					const src = source.downloadUrl(path);
					if (src) return { kind: "media", entry, media: kind.media, src };
					return { kind: "binary", entry };
				}
				if (
					kind.kind === "sqlite" &&
					(await isSqliteFile(source, path, ctl.signal))
				)
					return source.sqlite
						? { kind: "sqlite", entry, reader: source.sqlite }
						: { kind: "binary", entry, reason: "noOrb" };
				if (kind.kind === "text") {
					const r = await source.readText(
						path,
						big ? PREVIEW_BYTES : MAX_EDIT_BYTES,
					);
					const truncated = big || r.truncated;
					return {
						kind: "text",
						entry,
						text: r.text,
						etag: r.etag ?? entry.etag,
						truncated,
						readOnly: readOnly || truncated,
						render: kind.render,
					};
				}
				return { kind: "binary", entry };
			},
			(w) => !cancelled && setWait(w),
			{ signal: ctl.signal },
		).then(
			(l) => !cancelled && setLoaded(l),
			(e) => !cancelled && setLoadError(e),
		);
		return () => {
			cancelled = true;
			ctl.abort();
		};
	}, [source, path, readOnly, reloadKey]);

	// 外部跳转请求变了：此前自己选的视图与预览里的跳行都作废。直接清掉，免得外部请求撤销后旧的又生效
	if (ownJump && ownJump.after !== jumpTo?.n) setOwnJump(null);
	if (viewChoice && viewChoice.jump !== jumpTo?.n) setViewChoice(null);

	const text = loaded?.kind === "text" ? loaded : null;
	const dirty = text !== null && !text.readOnly && draft !== undefined;
	// 草稿开始之后磁盘上的文件又变了：保存会触发 412 再让用户选择
	const draftStale =
		dirty && text.etag !== undefined && draft.etag !== text.etag;
	// 用户在最近一次跳转之后自己切过视图时以用户的为准
	const showSource =
		!text?.render ||
		(viewChoice?.key === key
			? viewChoice.source
			: jumpTo !== undefined || draft !== undefined || text.entry.size === 0);
	const jump = ownJump?.key === key ? ownJump : jumpTo;
	// 截断的源码里完整的行数（最后一行可能只有一半）
	const cutLines = useMemo(
		() => (text?.truncated ? text.text.split(/\r\n?|\n/).length - 1 : 0),
		[text],
	);
	const needFull =
		text !== null &&
		(!showSource || (jump !== undefined && jump.line > cutLines)) &&
		text.truncated &&
		text.entry.size <= MAX_PREVIEW_BLOB_BYTES;
	// 整份读不到时，源码退回已读到的开头
	const fullError = needFull && fullText?.key === key && fullText.error;
	const sourceCut = showSource && !!fullError;
	/** 显示的只是文件开头：超过整份读取上限，或整份读不到 */
	const headOnly = !!text?.truncated && (!needFull || sourceCut);
	// 只有开头时能跳到的最后一行：末尾的半行算（行首已载入），正好以换行结尾时末尾的空串不算。
	// 更后面的行不能交给编辑器：它会把行号夹到末行，选中错误的行
	const jumpMissing =
		headOnly &&
		showSource &&
		jump !== undefined &&
		jump.line > (/[\r\n]$/.test(text.text) ? cutLines : cutLines + 1);

	// 「已加载」只看结果是否到达：读取开始时不写状态，否则状态变化会让本 effect 重跑、清理掉仍在途的读取
	const fullLoaded = fullText?.key === key;
	useEffect(() => {
		if (!needFull || fullLoaded) return;
		const ctl = new AbortController();
		let cancelled = false;
		void withWakeRetry(
			() => source.readBlob(path),
			(w) => !cancelled && setWait(w),
			{ signal: ctl.signal },
		)
			.then((b) => b.text())
			.then(
				(s) => !cancelled && setFullText({ key, text: s }),
				(e) => !cancelled && setFullText({ key, error: e }),
			);
		return () => {
			cancelled = true;
			ctl.abort();
		};
	}, [needFull, fullLoaded, key, source, path]);

	const onChange = useCallback(
		(value: string) => {
			if (!text || text.readOnly) return;
			editDraft(key, value, { text: text.text, etag: text.etag });
		},
		[key, text],
	);

	const save = useCallback(
		async (force: boolean) => {
			if (!text || text.readOnly || !draft || savingRef.current) return;
			const submitted = draft;
			savingRef.current = true;
			setSaving(true);
			setSaveError(null);
			try {
				const entry = await source.write(path, submitted.text, {
					etag: force ? undefined : submitted.etag,
				});
				setLoaded({ ...text, entry, text: submitted.text, etag: entry.etag });
				markSaved(key, submitted.rev, submitted.text, entry.etag);
				setConflict(false);
				onSaved?.(entry);
			} catch (e) {
				if (e instanceof ApiError && e.status === 412) setConflict(true);
				else setSaveError(e);
			} finally {
				savingRef.current = false;
				setSaving(false);
			}
		},
		[source, path, key, text, draft, onSaved],
	);

	const entry = loaded?.entry;
	const cut = path.lastIndexOf("/") + 1;
	const dirPart = path.slice(
		rootPath && rootPath !== "/" && isWithin(path, rootPath)
			? rootPath.length + 1
			: 0,
		cut,
	);
	const namePart = path.slice(cut);
	const pathText = (
		<span className="min-w-0 [overflow-wrap:anywhere]">
			{/* fitContent 的页面自己有路径导航，这里只写文件名 */}
			{dirPart && !fitContent && <span className="text-faint">{dirPart}</span>}
			<span className="font-medium text-fg">{namePart}</span>
		</span>
	);
	const loading = wait ? (
		<div className="flex items-center gap-2 p-3 text-muted text-sm">
			<Spinner />
			{t(wait === "indexing" ? "files.offline.indexing" : "files.waking")}
		</div>
	) : (
		<div className="p-3">
			<Skeleton variant="block" height={320} />
		</div>
	);
	/** fitContent 时给需要定高的视图（`fixed`）一个固定高度的盒子 */
	const sized = (node: ReactNode, fixed = true): ReactNode =>
		fitContent && fixed ? (
			<div className="h-[70dvh] min-h-80">{node}</div>
		) : (
			node
		);

	const pickView = (source: boolean) => () => {
		setViewChoice({ key, source, jump: jumpTo?.n });
		extraTab?.onSelect(false);
	};
	const onFile = !extraTab?.active;
	// 只有一种看法的文件只在有 extraTab 时才列出它，用来从 extraTab 切回来
	const views = [
		...(text && !text.render
			? []
			: [
					{
						label: t("files.viewer.preview"),
						on: onFile && !(text && showSource),
						pick: pickView(false),
					},
				]),
		...(text
			? [
					{
						label: t("files.viewer.source"),
						on: onFile && (!text.render || showSource),
						pick: pickView(true),
					},
				]
			: []),
		...(extraTab
			? [
					{
						label: extraTab.label,
						on: extraTab.active,
						pick: () => extraTab.onSelect(true),
					},
				]
			: []),
	];

	// 预览或源码要显示的文本；整份文件还没读到时为 null
	let previewText: string | null = null;
	let previewError: unknown = null;
	if (text) {
		if (dirty) previewText = draft.text;
		else if (!needFull || sourceCut) previewText = text.text;
		else if (fullText?.key === key) {
			previewText = fullText.text ?? null;
			previewError = fullError || null;
		}
	}

	// Markdown 预览等非编辑器视图里的选区；编辑器里的选区由 CodeEditor 自己的登记接管
	const ctxRef = useContextTarget<HTMLDivElement>({
		selection: (sel, req) => {
			const threadId = req.askThreadId;
			const quote = (prefix: string) => () => {
				if (threadId)
					insertIntoComposer(
						threadId,
						formatFileQuote({
							prefix,
							path,
							text: sel.text,
							shown: previewText,
						}),
					);
			};
			const actions: MenuItem[] = threadId
				? [
						{
							key: "explainHere",
							icon: "sparkle",
							label: t("review.explainHere"),
							onSelect: quote(t("review.quote.explainFile")),
						},
						{
							key: "changeHere",
							icon: "edit",
							label: t("review.changeHere"),
							onSelect: quote(t("review.quote.changeDiff")),
						},
					]
				: [];
			return {
				threadId,
				text: sel.text,
				before: sel.before(rootEl.current ?? sel.root, AROUND_MAX),
				after: sel.after(rootEl.current ?? sel.root, AROUND_MAX),
				source: { kind: "file", path },
				anchor: anchorOf(sel, req.x, req.y),
				actions,
			};
		},
	});

	return (
		<div
			ref={(el) => {
				rootEl.current = el;
				ctxRef(el);
			}}
			// 保存在途时改回原文会删掉草稿，但写请求还没有结果：也算没保存
			data-unsaved={dirty || saving ? "" : undefined}
			className={fitContent ? "flex flex-col" : "flex h-full min-h-0 flex-col"}
		>
			{/* 名字写全：和右边的按钮放不进一行时，按钮换到下一行 */}
			<div className="flex min-h-10 shrink-0 flex-wrap items-center gap-x-1.5 border-border border-b px-2 py-1">
				<span className="flex min-w-0 max-w-full flex-auto items-center gap-1.5">
					{onBack && (
						<IconButton
							icon="back"
							label={t("files.viewer.back")}
							onClick={onBack}
						/>
					)}
					<FileTypeIcon name={namePart} mime={entry?.mime} size={15} />
					<span
						className="flex min-w-0 flex-1 items-center font-mono text-xs"
						title={path}
					>
						{rootPath ? (
							<button
								type="button"
								title={`${t("files.viewer.copyPath")}\n${path}`}
								className="-mx-1 flex min-w-0 items-center rounded px-1 py-0.5 text-left transition-colors hover:bg-hover pointer-coarse:py-2.5"
								onClick={() => void copyFilePath(path, t)}
							>
								{pathText}
							</button>
						) : (
							pathText
						)}
						{dirty && (
							<span
								className="ml-1.5 h-1.5 w-1.5 shrink-0 rounded-full bg-accent"
								role="img"
								aria-label={t("files.unsaved")}
								title={t("files.unsaved")}
							/>
						)}
					</span>
				</span>
				<span className="ml-auto flex min-w-0 max-w-full items-center gap-1.5">
					{entry && (
						// 放不下时裁掉，不压到右侧的预览 / 源码切换上；类型只显示主体（参数如 charset 放进悬停提示），窄屏不显示
						<span className="flex min-w-0 shrink items-center gap-1 overflow-hidden">
							{entry.mime && !onBack && (
								<span className="hidden min-w-0 sm:flex">
									<Badge title={entry.mime}>{entry.mime.split(";")[0]}</Badge>
								</span>
							)}
							<Badge>{formatBytes(entry.size)}</Badge>
						</span>
					)}
					{(text?.render || extraTab) && (
						<div className="flex shrink-0 items-center gap-0.5">
							{views.map((v) => (
								<button
									key={v.label}
									type="button"
									aria-pressed={v.on}
									className={`${tabClass(v.on)} ${v.on ? "bg-hover" : ""}`}
									onClick={v.pick}
								>
									{v.label}
								</button>
							))}
						</div>
					)}
					{draft && !readOnly && (
						<Button
							size="sm"
							variant="ghost"
							pending={saving}
							onClick={() => discardDraft(key)}
						>
							{t("files.viewer.discard")}
						</Button>
					)}
					{text && !text.readOnly && (
						<Button
							size="sm"
							variant="primary"
							pending={saving}
							disabled={!dirty}
							onClick={() => void save(false)}
							title={t("editor.saveHint")}
						>
							{t("common.save")}
						</Button>
					)}
					{entry &&
						onToArtifact &&
						(officeTypeOfName(namePart) !== null ||
							isLegacyOfficeName(namePart)) && (
							<IconButton
								icon="fileText"
								label={t("files.actions.toArtifact")}
								data-testid="file-to-artifact"
								onClick={() => onToArtifact(path)}
							/>
						)}
					{entry && onDownload && source.caps.download && (
						<IconButton
							icon="download"
							label={t("files.actions.download")}
							onClick={() => onDownload(path)}
						/>
					)}
				</span>
			</div>
			{saveError ? (
				<div className="shrink-0 px-3 py-1.5">
					<ErrorText error={saveError} />
				</div>
			) : null}
			<div className={fitContent ? "" : "min-h-0 flex-1 overflow-hidden"}>
				{extraTab?.active ? (
					extraTab.body
				) : loadError ? (
					<div className="p-3">
						<LoadError
							query={{
								error: loadError,
								isFetching: false,
								refetch: () => setReloadKey((k) => k + 1),
							}}
						/>
					</div>
				) : !loaded ? (
					loading
				) : loaded.kind === "text" ? (
					<div
						className={
							fitContent ? "flex flex-col" : "flex h-full min-h-0 flex-col"
						}
					>
						{draftStale && (
							<p className="flex shrink-0 items-center gap-1.5 bg-warn/8 px-3 py-1.5 text-warn text-xs">
								<Icon name="alert" size={13} className="shrink-0" />
								{t("files.viewer.draftStale")}
							</p>
						)}
						{fullError ? (
							<div className="shrink-0 px-3 py-1.5">
								<LoadError
									query={{
										error: fullError,
										isFetching: false,
										refetch: () => setFullText(null),
									}}
								/>
							</div>
						) : null}
						{headOnly && (
							<p className="flex shrink-0 items-center gap-1.5 bg-warn/8 px-3 py-1.5 text-warn text-xs">
								<Icon name="info" size={13} className="shrink-0" />
								{t("files.viewer.previewTruncated", {
									shown: formatBytes(PREVIEW_BYTES),
									size: formatBytes(loaded.entry.size),
								})}
							</p>
						)}
						{jumpMissing && (
							<p
								role="status"
								className="flex shrink-0 items-center gap-1.5 bg-warn/8 px-3 py-1.5 text-warn text-xs"
							>
								<Icon name="alert" size={13} className="shrink-0" />
								{t("files.viewer.lineNotLoaded", { line: jump.line })}
							</p>
						)}
						<Suspense
							fallback={
								<div className="p-3 text-faint text-xs">
									{t("editor.loading")}
								</div>
							}
						>
							<div className={fitContent ? "" : "min-h-0 flex-1"}>
								{previewError ? null : previewText === null ? (
									loading
								) : !showSource && loaded.render ? (
									sized(
										<PreviewBoundary key={key}>
											<TextView
												render={loaded.render}
												text={previewText}
												partial={loaded.truncated && !needFull}
												name={namePart}
												path={path}
												relativeTo={relativeTo}
												onJumpToLine={(line) => {
													setOwnJump((j) => ({
														key,
														line,
														n: (j?.n ?? 0) - 1,
														after: jumpTo?.n,
													}));
													setViewChoice({
														key,
														source: true,
														jump: jumpTo?.n,
													});
												}}
											/>
										</PreviewBoundary>,
										loaded.render !== "markdown" && loaded.render !== "mermaid",
									)
								) : (
									// 有没有没保存的改动看上面的 `data-unsaved`：编辑器的 DOM 里没有换行、也只有可见的几行，没法与写请求比对
									<div data-draft-kept="" className="contents">
										<CodeEditor
											value={previewText}
											path={path}
											jumpTo={jumpMissing ? undefined : jump}
											readOnly={loaded.readOnly}
											onChange={onChange}
											onSave={() => void save(false)}
										/>
									</div>
								)}
							</div>
						</Suspense>
					</div>
				) : loaded.kind === "blob" ? (
					sized(
						<PreviewBoundary key={key}>
							<Suspense fallback={loading}>
								<BlobView
									viewer={loaded.viewer}
									blob={loaded.blob}
									name={namePart}
									path={path}
								/>
							</Suspense>
						</PreviewBoundary>,
					)
				) : loaded.kind === "sqlite" ? (
					sized(
						<PreviewBoundary key={key}>
							<Suspense fallback={loading}>
								<SqlitePreview reader={loaded.reader} path={path} />
							</Suspense>
						</PreviewBoundary>,
					)
				) : loaded.kind === "media" ? (
					sized(
						<PreviewBoundary key={key}>
							<MediaPreview
								src={loaded.src}
								media={loaded.media}
								name={namePart}
							/>
						</PreviewBoundary>,
					)
				) : (
					<div className="flex h-full flex-col items-center justify-center gap-2 p-6 text-center text-sm">
						<span className="grid h-11 w-11 place-items-center rounded-full bg-inset">
							<FileTypeIcon
								name={loaded.entry.name}
								mime={loaded.entry.mime}
								size={24}
							/>
						</span>
						<div className="max-w-full truncate font-medium">
							{loaded.entry.name}
						</div>
						<div className="text-muted text-xs">
							{t("files.viewer.binaryInfo", {
								mime: loaded.entry.mime || "application/octet-stream",
								size: formatBytes(loaded.entry.size),
							})}
						</div>
						{loaded.reason && (
							<div className="text-muted text-xs">
								{loaded.reason === "noOrb"
									? t("files.preview.sqlite.noOrb")
									: t("files.viewer.tooLargeToPreview", {
											max: formatBytes(MAX_PREVIEW_BLOB_BYTES),
										})}
							</div>
						)}
						{loaded.entry.mtime > 0 && (
							<div className="text-faint text-xs tabular-nums">
								{formatDateTime(loaded.entry.mtime)}
							</div>
						)}
						{onDownload && source.caps.download && (
							<Button
								size="sm"
								icon="download"
								className="mt-1"
								onClick={() => onDownload(path)}
							>
								{t("files.actions.download")}
							</Button>
						)}
					</div>
				)}
			</div>
			<Dialog
				open={conflict}
				onClose={() => setConflict(false)}
				title={t("files.conflict.title")}
				footer={
					<>
						<Button
							onClick={() => {
								setConflict(false);
								discardDraft(key);
								setReloadKey((k) => k + 1);
							}}
						>
							{t("files.conflict.reload")}
						</Button>
						<Button variant="danger" onClick={() => void save(true)}>
							{t("files.conflict.overwrite")}
						</Button>
					</>
				}
			>
				<p className="text-sm">{t("files.conflict.body", { path })}</p>
			</Dialog>
		</div>
	);
}
