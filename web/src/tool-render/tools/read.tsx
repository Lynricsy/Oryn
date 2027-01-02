/**
 * `read` — 读文件 / 目录 / 图片 / 网址。整个展开体就是「这个文件」：文件头条（图标、路径、所读范围，
 * 右侧语言与大小）下接带行号栏的代码；所选范围外 read 自动补的上下文行弱化。目录是带大小、时间列的树，
 * 图片是缩略图，网址正文按 Markdown 渲染，录音的转写是带时间的逐句文字。头部读数是读到的行数（只读了一段时写 `12 / 340 行`）、
 * 冲突数与截断。结果形状见 oryn-core `tui/src/tools/read.ts`（`ReadToolDetails`）。
 */
import { Fragment, type ReactNode, useContext, useState } from "react";
import { useTranslation } from "react-i18next";
import { FileTypeIcon } from "../../components/ui/FileTypeIcon";
import { formatBytes } from "../../lib/format";
import { ShowAllLines } from "../all-lines";
import { hasResultMedia, ResultMedia } from "../media";
import {
	CodeLines,
	type CodeRow,
	EmptyNote,
	ErrorBlock,
	ExpandToggle,
	FileHead,
	FootNotes,
	MarkdownBlock,
	Output,
	PathText,
	ResultImages,
	SiteMark,
} from "../parts";
import type { ToolRenderer, ToolRenderProps, ToolResultLike } from "../types";
import {
	detailsRecord,
	hostOf,
	isMediaPath,
	isRecord,
	languageFromPath,
	num,
	replaceTabs,
	resultAudiosOf,
	resultImagesOf,
	resultTextOf,
	resultVideosOf,
	splitPathSel,
	str,
	stripAnsi,
} from "../util";

interface ReadArgs {
	path: string;
	sel: string | null;
	/** 所选的单段行范围（`:40-52`、`:40+5`、`offset/limit`）；多段、`raw` 等为 null。 */
	from: number | null;
	to: number | null;
}

/** 单段行范围选择器：`40`、`40-52`、`40-`、`40+5`。 */
const RANGE_SEL_RE = /^(\d+)(?:-(\d*)|\+(\d+))?$/;

function readArgs(args: Record<string, unknown>): ReadArgs {
	const rawPath = str(args.path) ?? str(args.file_path) ?? "";
	const split = splitPathSel(rawPath);
	const sel = str(args.sel) ?? split.sel;
	let from: number | null = null;
	let to: number | null = null;
	// 音视频的 `:412`、`:90-150` 是帧号与秒数，不是行号
	const range =
		sel && !isMediaPath(split.path)
			? RANGE_SEL_RE.exec(sel.replace(/:raw$/i, ""))
			: null;
	if (range) {
		from = Number(range[1]);
		if (range[2]) to = Number(range[2]);
		else if (range[3]) to = from + Number(range[3]) - 1;
		else if (range[2] === undefined) to = from;
	} else {
		const offset = num(args.offset);
		const limit = num(args.limit);
		if (offset !== null || limit !== null) {
			from = offset ?? 1;
			to = limit !== null ? from + limit - 1 : null;
		}
	}
	return { path: split.path || rawPath, sel, from, to };
}

/** `ReadToolDetails` 里卡片用得上的字段（线路上的 JSON，逐项收窄）。 */
interface ReadInfo {
	multiple: boolean;
	kind: string | null;
	isDirectory: boolean;
	resolvedPath: string | null;
	suffixFrom: string | null;
	suffixTo: string | null;
	display: {
		text: string;
		startLine: number;
		lineNumbers: (number | null)[] | null;
	} | null;
	rowPrefixes: boolean | null;
	totalLines: number | null;
	fileSize: number | null;
	truncated: boolean;
	conflictCount: number;
	contentType: string | null;
	url: string | null;
}

function readInfo(result: ToolResultLike | undefined): ReadInfo {
	const d = detailsRecord(result);
	const suffix = d && isRecord(d.suffixResolution) ? d.suffixResolution : null;
	const meta = d && isRecord(d.meta) ? d.meta : null;
	const dc = d && isRecord(d.displayContent) ? d.displayContent : null;
	const dcText = dc ? str(dc.text) : null;
	return {
		multiple:
			Array.isArray(d?.displayReadTargets) && d.displayReadTargets.length > 1,
		kind: d ? str(d.kind) : null,
		isDirectory: d?.isDirectory === true,
		resolvedPath: d ? str(d.resolvedPath) : null,
		suffixFrom: suffix ? str(suffix.from) : null,
		suffixTo: suffix ? str(suffix.to) : null,
		display:
			dc && dcText !== null
				? {
						text: dcText,
						startLine: num(dc.startLine) ?? 1,
						lineNumbers: Array.isArray(dc.lineNumbers)
							? dc.lineNumbers.map((n) => num(n))
							: null,
					}
				: null,
		rowPrefixes: typeof d?.rowPrefixes === "boolean" ? d.rowPrefixes : null,
		totalLines: d ? num(d.totalLines) : null,
		fileSize: d ? num(d.fileSize) : null,
		truncated:
			d !== null &&
			(isRecord(d.truncation) ||
				(meta !== null && isRecord(meta.truncation)) ||
				d.truncated === true),
		conflictCount: (d ? num(d.conflictCount) : null) ?? 0,
		contentType: d ? str(d.contentType) : null,
		url: d ? (str(d.finalUrl) ?? str(d.url)) : null,
	};
}

/** 行首前缀：hashline `12:`、行号模式 `12|`；结构摘要里合并的花括号对 `12-40:`。 */
const PREFIX_ROW_RE = /^(\d+)(?:-\d+)?[:|](.*)$/;
/** 单文件 hashline 头 `[src/a.ts#7F3A]`。 */
const HASHLINE_HEAD_RE = /^\[[^\s\]]+#[0-9A-Za-z]{4}\]$/;
/** 头尾的方括号提示：`[Showing lines 1-200 of 900 …]`、`[Path 'x' not found; resolved to …]`。 */
const BRACKET_NOTE_RE = /^\[(.+)\]$/;
const ELLIPSIS_RE = /^(?:…|\.\.\.)$/;

/** 结果文本拆成正文、头尾的提示与冲突警告。 */
function splitReadText(text: string): {
	body: string[];
	notes: string[];
	conflicts: string;
} {
	const lines = replaceTabs(stripAnsi(text)).replace(/\n+$/, "").split("\n");
	const notes: string[] = [];
	// 冲突警告：空行后以 `⚠` 开头的一整段
	let conflicts = "";
	const warn = lines.findIndex(
		(l, i) => l.startsWith("⚠ ") && (i === 0 || lines[i - 1]?.trim() === ""),
	);
	if (warn >= 0) {
		conflicts = lines.slice(warn).join("\n");
		lines.length = warn;
	}
	// 开头的提示（按后缀纠正的路径等）与 hashline 头
	while (lines.length > 0) {
		const first = lines[0]?.trim() ?? "";
		if (HASHLINE_HEAD_RE.test(first)) lines.shift();
		else if (BRACKET_NOTE_RE.test(first) && lines.length > 1) {
			notes.push(first.slice(1, -1));
			lines.shift();
		} else break;
	}
	// 末尾的续读 / 截断提示
	const tail: string[] = [];
	while (lines.length > 0) {
		const last = lines[lines.length - 1]?.trim() ?? "";
		if (last === "") lines.pop();
		else if (BRACKET_NOTE_RE.test(last) && lines.length > 1) {
			tail.unshift(last.slice(1, -1));
			lines.pop();
		} else break;
	}
	return { body: lines, notes: [...notes, ...tail], conflicts };
}

interface Transcript {
	/** 转写用的模型 `provider/id`；没有声音、没有转写时为 null。 */
	model: string | null;
	lines: { time: string | null; text: string }[];
	/** 没标时间、写到上限等说明。 */
	notes: string[];
}

const TRANSCRIPT_HEAD_RE =
	/^Transcript of .+ by (\S+)\. Times are from the start of the file/;
const SILENT_RE =
	/^The audio of .+ is silent, so there is nothing to transcribe\.$/;
/** 一句的开始时间，格式见 Core `formatMediaTimestamp`（`mm:ss.s`，满一小时 `h:mm:ss.s`）。 */
const TRANSCRIPT_LINE_RE = /^\[((?:\d+:)?\d{2}:\d{2})\.\d\] (.*)$/;

/** `read <录音>:transcript` 的结果（格式见 Core `ReadTool.#readTranscript`）；不是转写时 null。 */
function parseTranscript(sel: string | null, text: string): Transcript | null {
	if (!sel || !/(?:^|:)transcript$/i.test(sel)) return null;
	const rows = text.split("\n");
	const head = rows.findIndex(
		(l) => TRANSCRIPT_HEAD_RE.test(l) || SILENT_RE.test(l),
	);
	if (head < 0) return null;
	const model = TRANSCRIPT_HEAD_RE.exec(rows[head] ?? "")?.[1] ?? null;
	const body = rows.slice(head + 1).filter((l) => l.trim() !== "");
	const notes: string[] = [];
	while (body.length > 0) {
		const last = body.at(-1) ?? "";
		const note = BRACKET_NOTE_RE.exec(last);
		if (!note || TRANSCRIPT_LINE_RE.test(last)) break;
		notes.unshift(note[1] ?? "");
		body.pop();
	}
	const lines = body
		.map((l) => {
			const m = TRANSCRIPT_LINE_RE.exec(l);
			return { time: m?.[1] ?? null, text: m?.[2] ?? l };
		})
		.filter((l) => l.text.trim() !== "(no speech)");
	return { model, lines, notes };
}

/** 收起时显示的句数。 */
const TRANSCRIPT_LINES = 12;

function TranscriptBody({ transcript }: { transcript: Transcript }): ReactNode {
	const { t } = useTranslation();
	const [expanded, setExpanded] = useState(false);
	const all = useContext(ShowAllLines);
	const { model, lines, notes } = transcript;
	const collapsible = !all && lines.length > TRANSCRIPT_LINES + 1;
	const shown =
		collapsible && !expanded ? lines.slice(0, TRANSCRIPT_LINES) : lines;
	return (
		<>
			{lines.length === 0 ? (
				<EmptyNote>{t("toolRender.read.noSpeech")}</EmptyNote>
			) : (
				<div className="tv-out">
					<div className="tv-transcript">
						{shown.map((l, i) => (
							<div key={i} className="tv-transcript-row">
								{l.time && <span className="tv-transcript-time">{l.time}</span>}
								<span className="tv-transcript-text">{l.text}</span>
							</div>
						))}
					</div>
					{collapsible && (
						<ExpandToggle
							expanded={expanded}
							hidden={lines.length - TRANSCRIPT_LINES}
							onToggle={() => setExpanded((v) => !v)}
						/>
					)}
				</div>
			)}
			{model && (
				<div className="tv-read-caption">
					{t("toolRender.read.transcribedBy", { model })}
				</div>
			)}
			<FootNotes notes={notes} tone="warn" />
		</>
	);
}

/** 正文行转成代码行：认得行号前缀时用它的行号，否则从 `start` 起顺序编号。 */
function bodyRows(
	body: string[],
	start: number,
	prefixes: boolean | null,
): CodeRow[] {
	const nonBlank = body.filter((l) => l.trim() !== "");
	const prefixed = nonBlank.filter(
		(l) => PREFIX_ROW_RE.test(l) || ELLIPSIS_RE.test(l.trim()),
	).length;
	const usePrefix =
		prefixes === true ||
		(prefixes === null &&
			nonBlank.length > 0 &&
			prefixed / nonBlank.length >= 0.8);
	if (!usePrefix)
		return body.map((text, i) => ({ kind: "ctx", no: start + i, text }));
	return body.map((line) => {
		if (ELLIPSIS_RE.test(line.trim())) return { kind: "gap", text: "" };
		const m = PREFIX_ROW_RE.exec(line);
		return m
			? { kind: "ctx", no: Number(m[1]), text: m[2] ?? "" }
			: { kind: "ctx", text: line };
	});
}

/** `displayContent`（无前缀的原文 + 起始行 + 每行行号，null 是省略）转成代码行。 */
function displayRows(display: NonNullable<ReadInfo["display"]>): CodeRow[] {
	const lines = replaceTabs(display.text).replace(/\n+$/, "").split("\n");
	return lines.map((text, i) => {
		if (display.lineNumbers) {
			const no = display.lineNumbers[i];
			return no == null ? { kind: "gap", text: "" } : { kind: "ctx", no, text };
		}
		return { kind: "ctx", no: display.startLine + i, text };
	});
}

/** 所选范围外的行（read 给范围读补的前后文）弱化。 */
function dimOutside(rows: CodeRow[], from: number | null, to: number | null) {
	if (from === null) return rows;
	return rows.map((r) =>
		r.no != null && (r.no < from || (to !== null && r.no > to))
			? { ...r, dim: true }
			: r,
	);
}

/** 目录列表的一行：`  - src/   4.0KB  2m ago`、`  - … 28 more`。 */
interface DirEntry {
	depth: number;
	name: string;
	size: string | null;
	age: string | null;
	more: boolean;
}

const DIR_ROW_RE = /^(\s*)- (.+)$/;
const SIZE_RE = /^[\d.]+\s?[KMGT]?i?B$/i;

function parseDirListing(body: string[]): {
	root: string | null;
	entries: DirEntry[];
} {
	let root: string | null = null;
	const entries: DirEntry[] = [];
	for (const line of body) {
		if (!line.trim()) continue;
		const m = DIR_ROW_RE.exec(line);
		if (!m) {
			// 归档目录：`name/`、`name (1.2KB)`；普通目录的首行是根名
			const archive = /^(.+?) \(([^()]+)\)$/.exec(line.trim());
			if (entries.length === 0 && root === null && !archive) {
				root = line.trim();
				continue;
			}
			entries.push({
				depth: 0,
				name: archive?.[1] ?? line.trim(),
				size: archive?.[2] ?? null,
				age: null,
				more: false,
			});
			continue;
		}
		const depth = Math.max(0, Math.floor((m[1]?.length ?? 2) / 2) - 1);
		const cols = (m[2] ?? "").split(/\s{2,}/);
		const name = cols.shift() ?? "";
		let size: string | null = null;
		if (cols[0] && SIZE_RE.test(cols[0])) size = cols.shift() ?? null;
		entries.push({
			depth,
			name,
			size,
			age: cols.join(" ") || null,
			more: /^… \d+ more$/.test(name),
		});
	}
	return { root, entries };
}

function DirTree({ body }: { body: string[] }): ReactNode {
	const { t } = useTranslation();
	const { entries } = parseDirListing(body);
	if (entries.length === 0)
		return <EmptyNote>{t("toolRender.read.emptyDir")}</EmptyNote>;
	return (
		<div className="tv-dir">
			{entries.map((e, i) => {
				const dir = e.name.endsWith("/");
				return (
					<div
						key={i}
						className={`tv-dir-row${e.more ? " tv-dir-row--more" : ""}${dir ? " tv-dir-row--dir" : ""}`}
					>
						{e.depth > 0 && (
							<span className="tv-dir-indent" aria-hidden="true">
								{Array.from({ length: e.depth }, (_, k) => (
									<i key={k} />
								))}
							</span>
						)}
						<span className="tv-dir-icon" aria-hidden="true">
							{!e.more && <FileTypeIcon name={e.name} size={14} />}
						</span>
						<span className="tv-dir-name">{e.name}</span>
						{e.size && <span className="tv-dir-size">{e.size}</span>}
						{e.age && <span className="tv-dir-age">{e.age}</span>}
					</div>
				);
			})}
		</div>
	);
}

/** 网址读取：`URL: …` 等头部行，`---` 之后是 Markdown 正文。 */
function UrlBody({ text, info }: { text: string; info: ReadInfo }): ReactNode {
	const sep = text.indexOf("\n---\n");
	const head = sep >= 0 ? text.slice(0, sep) : "";
	const body = sep >= 0 ? text.slice(sep + 5).trim() : text.trim();
	const url = info.url ?? /^URL: (.+)$/m.exec(head)?.[1] ?? "";
	const type = info.contentType ?? /^Content-Type: (.+)$/m.exec(head)?.[1];
	const host = hostOf(url);
	return (
		<>
			{url && (
				<div className="tv-fh">
					{host && <SiteMark url={url} label={host} />}
					<span className="tv-fh-path">
						<span className="tv-fh-dir">{url}</span>
					</span>
					{type && <span className="tv-fh-aside">{type}</span>}
				</div>
			)}
			{body && <MarkdownBlock text={body} html />}
		</>
	);
}

function Summary(props: ToolRenderProps): ReactNode {
	const { path, sel } = readArgs(props.args);
	return <PathText path={path || "…"} sel={sel} />;
}

/** 头部读数：读到的行数（只读了一段且知道总行数时 `12 / 340 行`）、目录项数、图片、冲突与截断。 */
function Meta({ args, result }: ToolRenderProps): ReactNode {
	const { t } = useTranslation();
	if (!result || result.isError) return null;
	const info = readInfo(result);
	const text = resultTextOf(result);
	let main: ReactNode = null;
	if (!info.multiple && parseTranscript(readArgs(args).sel, text))
		main = t("toolRender.read.transcript");
	else if (resultVideosOf(result).length > 0) main = t("toolRender.read.video");
	else if (resultAudiosOf(result).length > 0) main = t("toolRender.read.audio");
	else if (resultImagesOf(result).length > 0) main = t("toolRender.read.image");
	else if (info.isDirectory) {
		const { entries } = parseDirListing(splitReadText(text).body);
		const n = entries.filter((e) => !e.more).length;
		main = t("toolRender.read.entries", { count: n });
	} else if (info.kind !== "url") {
		const rows = readRows(args, result, info);
		const n = rows.filter((r) => r.kind !== "gap" && !r.dim).length;
		if (n > 0)
			main =
				info.totalLines !== null && n < info.totalLines
					? t("toolRender.read.partial", { shown: n, total: info.totalLines })
					: t("toolRender.meta.lines", { count: n });
	}
	return (
		<>
			{main && <span>{main}</span>}
			{info.conflictCount > 0 && (
				<span className="tv-meta-err">
					{t("toolRender.read.conflicts", { count: info.conflictCount })}
				</span>
			)}
			{info.truncated && (
				<span className="tv-meta-warn">{t("toolRender.read.truncated")}</span>
			)}
		</>
	);
}

/** 正文的代码行（displayContent 优先，否则解析结果文本），所选范围外的行弱化。 */
function readRows(
	args: Record<string, unknown>,
	result: ToolResultLike | undefined,
	info: ReadInfo,
): CodeRow[] {
	const { from, to } = readArgs(args);
	const rows = info.display
		? displayRows(info.display)
		: bodyRows(
				splitReadText(resultTextOf(result)).body,
				from ?? 1,
				info.rowPrefixes,
			);
	return dimOutside(rows, from, to);
}

/** 文件头条右侧：语言 · 总行数 · 大小。 */
function HeadAside({ lang, info }: { lang: string | null; info: ReadInfo }) {
	const { t } = useTranslation();
	const parts: string[] = [];
	if (lang) parts.push(lang);
	if (info.totalLines !== null)
		parts.push(t("toolRender.meta.lines", { count: info.totalLines }));
	if (info.fileSize !== null) parts.push(formatBytes(info.fileSize));
	return parts.length > 0 ? <span>{parts.join(" · ")}</span> : null;
}

function Result({ args, result, running, host }: ToolRenderProps): ReactNode {
	const { t } = useTranslation();
	const { path, sel, from, to } = readArgs(args);
	if (!path && !result) return null;
	const info = readInfo(result);
	const shownPath = info.suffixTo ?? info.resolvedPath ?? path;
	const lang =
		languageFromPath(path) ??
		(shownPath ? languageFromPath(shownPath) : null) ??
		null;
	const rangeFrom = from ?? null;
	const rangeTo = to ?? null;
	const head = path && (
		<FileHead
			path={info.kind === "url" ? path : path || shownPath}
			from={rangeFrom}
			to={rangeTo}
		>
			{sel && rangeFrom === null && <span className="tv-lines">:{sel}</span>}
			{!running && !result?.isError && <HeadAside lang={lang} info={info} />}
		</FileHead>
	);
	if (!result) return head;
	const text = resultTextOf(result);
	if (result.isError)
		return (
			<>
				{head}
				<ErrorBlock text={text} />
			</>
		);
	const transcript = info.multiple ? null : parseTranscript(sel, text);
	// 转写里的 `[…]` 不是续读提示
	const split = splitReadText(transcript ? "" : text);

	let body: ReactNode;
	if (transcript) {
		body = <TranscriptBody transcript={transcript} />;
	} else if (resultImagesOf(result).length > 0 || hasResultMedia(result)) {
		body = (
			<>
				<ResultImages result={result} />
				<ResultMedia result={result} path={info.resolvedPath} host={host} />
				<ReadCaption results={[result]} />
			</>
		);
	} else if (info.kind === "url" || /^URL: /.test(text)) {
		body = <UrlBody text={text} info={info} />;
	} else if (info.isDirectory) {
		body = <DirTree body={split.body} />;
	} else if (text.trim() === "The file is empty.") {
		body = <EmptyNote>{t("toolRender.read.emptyFile")}</EmptyNote>;
	} else if (
		split.body.length === 0 ||
		(split.body.length === 1 &&
			BRACKET_NOTE_RE.test(split.body[0]?.trim() ?? ""))
	) {
		// 只有一条提示（二进制、越界……）
		const only = (split.body[0] ?? text).trim().replace(BRACKET_NOTE_RE, "$1");
		body = only ? <FootNotes notes={[only]} tone="warn" /> : null;
	} else {
		body = (
			<CodeLines
				rows={readRows(args, result, info)}
				lang={lang}
				maxLines={24}
			/>
		);
	}
	// 网页的地址在正文上面那一条里
	const told = info.kind === "url" && path === info.url;
	return (
		<>
			{!told && head}
			<Corrected info={info} />
			{body}
			<ReadRemarks split={split} info={info} />
		</>
	);
}

/** 给的路径不全，工具按后缀找到了另一个：说清实际读的是哪个。 */
function Corrected({ info }: { info: ReadInfo }): ReactNode {
	const { t } = useTranslation();
	if (!info.suffixFrom || !info.suffixTo) return null;
	return (
		<FootNotes
			notes={[
				t("toolRender.read.suffix", {
					from: info.suffixFrom,
					to: info.suffixTo,
				}),
			]}
		/>
	);
}

/**
 * 图片、音视频下面那一行：`Read image file [image/png]` 只留类型，其后的尺寸等说明照录；音视频的说明行
 * （`Video: …`、`Attached for native video_read …`）照录成一行，写给模型的转写用法不显示
 */
export function ReadCaption({
	results,
}: {
	results: readonly ToolResultLike[];
}): ReactNode {
	const caption = results
		.flatMap((r) => resultTextOf(r).split("\n"))
		.map((l) => l.trim().replace(/^Read (?:image|SVG) file \[(.+?)\]/, "$1"))
		.filter((l) => l && !l.startsWith("For timestamped speech only, "))
		.join(" · ");
	return caption ? <div className="tv-read-caption">{caption}</div> : null;
}

/** 正文之后工具补的话：续读提示、截断、冲突。 */
function ReadRemarks({
	split,
	info,
}: {
	split: ReturnType<typeof splitReadText>;
	info: ReadInfo;
}): ReactNode {
	// 按后缀纠正路径的提示已在正文前面说过
	const notes = split.notes.filter(
		(n) => !(info.suffixFrom && info.suffixTo && n.startsWith("Path '")),
	);
	const truncNotes = notes.filter((n) => /^Showing |truncated|elided/i.test(n));
	return (
		<>
			<FootNotes notes={notes.filter((n) => !truncNotes.includes(n))} />
			<FootNotes notes={truncNotes} tone="warn" />
			{split.conflicts && (
				<div className="tv-read-conflicts">
					<Output text={split.conflicts} maxLines={8} variant="plain" bare />
				</div>
			)}
		</>
	);
}

/** 大纸上的同一份说明：合了几次读取就各写各的。 */
export function ReadNotes({
	path,
	results,
}: {
	path: string;
	results: readonly ToolResultLike[];
}): ReactNode {
	const infos = results.map((r) => ({
		split: splitReadText(resultTextOf(r)),
		info: readInfo(r),
	}));
	const main = infos.find(({ info }) => info.fileSize !== null) ?? infos[0];
	return (
		<>
			{main && (
				<div className="rs-about">
					<HeadAside lang={languageFromPath(path)} info={main.info} />
				</div>
			)}
			{infos.map((x, i) => (
				<Fragment key={i}>
					<Corrected info={x.info} />
					<ReadRemarks {...x} />
				</Fragment>
			))}
		</>
	);
}

export const readRenderer: ToolRenderer = { Summary, Meta, Result };

/** 一次读取落在纸片上的内容。`rows` 是读到的行；`plain` 为假时交给原来的展开内容画。 */
export interface ReadPaper {
	path: string;
	rows: CodeRow[];
	totalLines: number | null;
	images: ReturnType<typeof resultImagesOf>;
	error: string | null;
	plain: boolean;
	/** 是录音、录像的转写，不是文件本身 */
	transcript: boolean;
	folder: boolean;
	/** 只要了其中一段 */
	partial: boolean;
	conflicts: number;
	truncated: boolean;
}
export function readPaper(
	args: unknown,
	result: ToolResultLike | undefined,
): ReadPaper {
	const a = readArgs(isRecord(args) ? args : {});
	const info = readInfo(result);
	const text = result ? resultTextOf(result) : "";
	const images = resultImagesOf(result);
	const path = info.resolvedPath ?? a.path;
	const transcript = parseTranscript(a.sel, text) !== null;
	const plain =
		!isMediaPath(path) &&
		!info.multiple &&
		!info.isDirectory &&
		info.url === null &&
		!/^[a-z]+:\/\//.test(a.path) &&
		!transcript;
	const rows =
		!result || result.isError || images.length > 0
			? []
			: readRows(isRecord(args) ? args : {}, result, info);
	return {
		path,
		rows,
		totalLines: info.totalLines,
		images,
		error: result?.isError ? text : null,
		plain,
		transcript,
		folder: info.isDirectory,
		partial: a.sel !== null && a.sel !== "raw",
		conflicts: info.conflictCount,
		truncated: info.truncated,
	};
}
