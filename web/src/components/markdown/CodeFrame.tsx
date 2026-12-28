/**
 * 代码块的画面（对话与文档查看器共用）：标题栏（语言或文件路径 + 调用方给的工具按钮）、按需语法高亮、超长代码收起、
 * diff 逐行底色。右键菜单、侧问等应用能力由应用的 `CodeBlock`（Markdown.tsx）包在外面。
 */
import {
	memo,
	type ReactNode,
	type Ref,
	useEffect,
	useMemo,
	useRef,
	useState,
} from "react";
import { useHighlighted } from "../../lib/highlight";
import { useRevealOpen } from "../../lib/reveal-open";
import { Glyph } from "./glyphs";
import { useMarkdownText } from "./text";

/** 超过这么多行的代码块默认收起。 */
const FOLD_LINES = 24;

/** 流式长代码块高亮节流：超过 1KB 的流式代码块按 ~110ms 节流语法高亮，流式结束后立刻高亮全文。 */
const STREAM_HL_THRESHOLD = 1024;
const STREAM_HL_MS = 110;

function useStreamingHighlightCode(code: string, streaming: boolean): string {
	const [settled, setSettled] = useState(code);
	const lastAt = useRef(0);
	const pending = useRef<number | undefined>(undefined);
	useEffect(() => {
		if (!streaming || code.length <= STREAM_HL_THRESHOLD) {
			clearTimeout(pending.current);
			pending.current = undefined;
			setSettled(code);
			lastAt.current = performance.now();
			return;
		}
		const now = performance.now();
		const wait = STREAM_HL_MS - (now - lastAt.current);
		if (wait <= 0) {
			clearTimeout(pending.current);
			pending.current = undefined;
			lastAt.current = now;
			setSettled(code);
			return;
		}
		clearTimeout(pending.current);
		pending.current = window.setTimeout(() => {
			pending.current = undefined;
			lastAt.current = performance.now();
			setSettled(code);
		}, wait);
		return () => {
			clearTimeout(pending.current);
			pending.current = undefined;
		};
	}, [code, streaming]);
	return !streaming || code.length <= STREAM_HL_THRESHOLD ? code : settled;
}

function countLines(code: string): number {
	let n = 1;
	for (let i = code.indexOf("\n"); i !== -1; i = code.indexOf("\n", i + 1)) n++;
	return n;
}

/** diff 行的种类（同 Core diff 围栏）：文件头、hunk 头、增、删、其余为上下文。 */
function diffKind(line: string): string | undefined {
	if (
		/^(?:diff |index |--- |\+\+\+ |new file|deleted file|similarity|rename)/.test(
			line,
		)
	)
		return "header";
	if (line.startsWith("@@")) return "hunk";
	if (line.startsWith("+")) return "add";
	if (line.startsWith("-")) return "del";
	return undefined;
}

/** diff 围栏逐行渲染：增删行整行底色，hunk 头与文件头淡色。不走 highlight.js（它只给文字上色）。 */
function DiffLines({ code }: { code: string }): ReactNode {
	const lines = useMemo(() => code.split("\n"), [code]);
	return (
		<code className="md-diff">
			{lines.map((line, i) => (
				// biome-ignore lint/suspicious/noArrayIndexKey: 行按源码顺序，流式中只在末尾追加
				<span key={i} className="md-diff-line" data-diff={diffKind(line)}>
					{line}
					{"\n"}
				</span>
			))}
		</code>
	);
}

const DIFF_PLUS_RE = /^\+\+\+ (?:b\/)?([^\t\n]+)/m;

/**
 * 代码块标题栏的文件路径：info string 里语言之后的第一个词（` ```diff src/foo.ts `，`meta` 见 `lib/markdown/tidy.ts`）；
 * diff 没写时取第一个 `+++ ` 头（同 Core 的 diff 围栏，`/dev/null` 不算）。
 */
export function codeTitle(
	meta: string | undefined,
	lang: string | undefined,
	text: string,
): string | undefined {
	const word = meta?.trim().split(/\s+/)[0];
	if (word) return word;
	if (lang !== "diff" && lang !== "patch") return undefined;
	const path = DIFF_PLUS_RE.exec(text)?.[1]?.trim();
	return path && path !== "/dev/null" ? path : undefined;
}

export interface CodeFrameProps {
	code: string;
	lang?: string | null;
	streaming?: boolean;
	/** 标题栏显示的文件路径（` ```diff src/foo.ts ` 的 info string 第二个词） */
	title?: string;
	/** 标题栏右端的工具（复制按钮等）。 */
	tools?: ReactNode;
	/** 外框元素（应用挂右键菜单）。 */
	frameRef?: Ref<HTMLDivElement>;
	className?: string;
	/** 不折起长代码：审批卡自己管「看全文」，里面不能再藏一段。 */
	whole?: boolean;
}

export const CodeFrame = memo(function CodeFrame({
	code,
	lang,
	streaming = false,
	title,
	tools,
	frameRef,
	className = "md-code",
	whole = false,
}: CodeFrameProps): ReactNode {
	const text = useMarkdownText();
	const diff = lang === "diff" || lang === "patch";
	const hlCode = useStreamingHighlightCode(code, streaming);
	// diff 逐行自己上色，不再整段高亮一遍
	const html = useHighlighted(diff ? "" : hlCode, diff ? null : lang);
	const showHtml = html !== null && hlCode === code;
	const lineCount = useMemo(() => countLines(code), [code]);
	// 长代码默认收起到 FOLD_LINES 行（流式中不收，免得正在写的内容被折走）
	const foldable = !whole && !streaming && lineCount > FOLD_LINES;
	// 在眼前写完的代码不自动收起，免得正在读的位置跳走；重新打开对话时才收起
	const [open, setOpen] = useState(streaming);
	useRevealOpen(() => setOpen(true));
	const folded = foldable && !open;
	return (
		<div
			ref={frameRef}
			className={className}
			data-folded={folded ? "" : undefined}
		>
			<div className="md-code-bar" data-ctx-touch="">
				{title ? (
					<span className="md-code-title" title={title}>
						<span className="md-code-path">{title}</span>
						<span className="md-code-lang">{lang}</span>
					</span>
				) : (
					<span>{lang ?? ""}</span>
				)}
				{tools}
			</div>
			<pre>
				{diff ? (
					<DiffLines code={code} />
				) : showHtml ? (
					// biome-ignore lint/security/noDangerouslySetInnerHtml: highlight.js 输出已转义
					<code className="hljs" dangerouslySetInnerHTML={{ __html: html }} />
				) : (
					<code>{code}</code>
				)}
			</pre>
			{foldable && (
				<button
					type="button"
					className="md-code-fold"
					aria-expanded={open}
					onClick={() => setOpen((v) => !v)}
				>
					<Glyph name={open ? "chevronUp" : "chevronDown"} size={13} />
					{open ? text.collapseCode : text.expandCode(lineCount)}
				</button>
			)}
		</div>
	);
});
