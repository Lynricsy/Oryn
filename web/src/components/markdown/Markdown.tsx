/**
 * Markdown 渲染：react-markdown + remark-gfm + remark-breaks（单个换行即换行，与 omp 自带 Web 端的 `breaks: true` 一致）+ rehype-sanitize；代码块按需高亮（highlight.js 懒加载），
 * ```mermaid 图与 $…$ 数学公式在首次出现时才加载 mermaid / KaTeX。
 * `blob:sha256:<hex>` 图片引用改写为 `AssetUrlContext` 给出的地址（站内 `GET /api/v1/blobs/<hex>`，分享页为公开接口）。
 * mermaid 用 `base` 主题，配色取自当前令牌，明暗 / 主题色切换（THEME_EVENT）后重渲染。
 * 文档首行起的 YAML frontmatter（SKILL.md、rules/*.md 等）渲染成字段网格，不再被当成 setext 标题；解析不了时原样交给 Markdown。
 * `relativeTo`（M24，仓库 README 等）：相对地址的链接改成站内路由（react-router Link，不新开窗口），相对图片改成可加载的地址。
 * `document`（仓库文件、README 等文档）：按 GitHub 渲染文件的方式——单个换行不断行（不用 remark-breaks）、内嵌 HTML
 * 经 rehype-raw 解析后同样过 rehype-sanitize（GitHub 的白名单：`<div align>`、`<img width>`、`<details>` 等），样式见 `.md-doc`。
 * 外链图片不带 Referer。
 */

import type { MermaidConfig } from "mermaid";
import {
	type ComponentProps,
	createContext,
	memo,
	type ReactNode,
	useCallback,
	useContext,
	useEffect,
	useLayoutEffect,
	useMemo,
	useRef,
	useState,
} from "react";
import ReactMarkdown, {
	type Components,
	defaultUrlTransform,
	type Options,
	type UrlTransform,
} from "react-markdown";
import { Link } from "react-router";
import type rawHtml from "rehype-raw";
import rehypeSanitize, { defaultSchema } from "rehype-sanitize";
import remarkBreaks from "remark-breaks";
import remarkCjkFriendly from "remark-cjk-friendly";
import remarkCjkFriendlyGfmStrikethrough from "remark-cjk-friendly-gfm-strikethrough";
import remarkGfm from "remark-gfm";
import i18n from "../../i18n";
import { useAssetUrls } from "../../lib/asset-urls";
import { imageGroup } from "../../lib/context-menu/image-actions";
import { useContextTarget } from "../../lib/context-menu/registry";
import { copyWithToast } from "../../lib/context-menu/selection-groups";
import type {
	ContextRequest,
	MenuGroup,
	SelectionSource,
} from "../../lib/context-menu/types";
import { cssColor } from "../../lib/css-color";
import {
	ATOM_TOKEN_RE,
	EMBED_HREF_SCHEMES,
	stripPendingTokenSuffix,
} from "../../lib/embed-target";
import { splitFrontmatter } from "../../lib/frontmatter";
import { useHighlighted } from "../../lib/highlight";
import { remarkOrynBlocks } from "../../lib/markdown/syntax";
import { remarkHeadingIds } from "../../lib/markdown/tidy";
import {
	BlockNesting,
	directiveName,
	OPENER_RE,
} from "../../lib/markdown/vocabulary";
import { locateEntry, runSideAsk, sideAskBusy } from "../../state/side-ask";
import { THEME_EVENT } from "../../state/theme";
import { CopyButton } from "../ui/CopyButton";
import { ImageViewer, type LightboxImage } from "../ui/ImageViewer";
import { Icon } from "../ui/icons";
import { parseItemHref, WorkItemLink } from "../workitems/item-link";
import { attr, HEADINGS, InlineTag, MdDiv } from "./Blocks";
import { remarkEmbeds } from "./embeds";
import { FrontmatterFields } from "./Frontmatter";
import { remarkMentions } from "./mentions";
import { remarkRefs } from "./refs";
import { MarkdownSourceContext, MdTable } from "./Table";
import "./markdown.css";

type PluggableList = NonNullable<Options["remarkPlugins"]>;

const MATH_RE =
	/\$\$[\s\S]+?\$\$|\\\(|\\\[|(?:^|[^\\$\w])\$[^\s$][^$\n]*?[^\s\\$]\$(?!\w)/;
const BLOB_RE = /blob:sha256:([0-9a-f]{64})/g;

/** 富块（`lib/markdown/syntax.ts`）写的标记属性：只放行固定的名字，值由组件按词汇解读。 */
const DIRECTIVE_DIV = [
	"dataDirective",
	"dataKind",
	"dataLabel",
	"dataUnclosed",
	"dataDirTitle",
];

const schema = {
	...defaultSchema,
	// `<mark>`（行内 `<mark>…</mark>`，见 `lib/markdown/tidy.ts`）；`<kbd>` 默认已放行
	tagNames: [...(defaultSchema.tagNames ?? []), "mark"],
	attributes: {
		...defaultSchema.attributes,
		code: [
			["className", /^language-./, "math-inline", "math-display"],
			// info string 语言之后的部分（`lib/markdown/tidy.ts`），代码块标题用
			"dataMeta",
		],
		span: [
			...(defaultSchema.attributes?.span ?? []),
			["className", "math-inline", "math-display"],
			// 名字提及（`mentions.ts`）；只在调用方给的名字表里命中才换成芯片
			"dataMention",
			"dataTag",
			"dataStat",
			"dataNode",
		],
		div: [
			...(defaultSchema.attributes?.div ?? []),
			["className", "math-display"],
			...DIRECTIVE_DIV,
		],
		ul: [
			...(defaultSchema.attributes?.ul ?? []),
			"dataSteps",
			"dataStats",
			"dataTree",
		],
		ol: [
			...(defaultSchema.attributes?.ol ?? []),
			"dataSteps",
			"dataStats",
			"dataTree",
		],
		li: [
			...(defaultSchema.attributes?.li ?? []),
			"dataStatus",
			"dataN",
			"dataDir",
		],
	},
};

/**
 * 有内嵌与引用能力（`MarkdownProps.embeds`，M51）时的清洗白名单：href 只额外放行固定的 scheme 集合
 * （`oryn issue pr session git mcp ssh file`），src 只额外放行 `file`（本地路径是相对地址，本来就放行）；
 * `javascript:` 等照旧剥掉。另放行 remark 插件（`embeds.ts`）写的标记属性。
 */
const embedSchema = {
	...schema,
	protocols: {
		...defaultSchema.protocols,
		href: [...(defaultSchema.protocols?.href ?? []), ...EMBED_HREF_SCHEMES],
		src: [...(defaultSchema.protocols?.src ?? []), "file"],
	},
	attributes: {
		...schema.attributes,
		a: [
			...(defaultSchema.attributes?.a ?? []),
			"dataTarget",
			"dataSolo",
			"dataAuto",
		],
		img: [...(defaultSchema.attributes?.img ?? []), "dataTarget", "dataSolo"],
		span: [
			...schema.attributes.span,
			"dataAtom",
			"dataSolo",
			// 位置与进程引用（`refs.ts`）
			"dataLoc",
			"dataLine",
			"dataCol",
			"dataEnd",
			"dataCode",
			"dataProc",
			"dataUrl",
		],
		div: [
			...(defaultSchema.attributes?.div ?? []),
			["className", "math-display", "md-solo"],
			...DIRECTIVE_DIV,
		],
	},
};

const HREF_SCHEMES = new Set<string>(EMBED_HREF_SCHEMES);

/** 与 `embedSchema` 同一集合的 urlTransform（react-markdown 缺省只放行 http(s)、mailto 等）。 */
const embedUrlTransform: UrlTransform = (url, key) => {
	const scheme = /^([a-z][a-z0-9+.-]*):/i.exec(url)?.[1]?.toLowerCase();
	if (scheme && (key === "src" ? scheme === "file" : HREF_SCHEMES.has(scheme)))
		return url;
	return defaultUrlTransform(url);
};

interface MathPlugins {
	remark: PluggableList;
	rehype: PluggableList;
}

let mathPlugins: MathPlugins | null = null;
let mathPromise: Promise<MathPlugins> | null = null;

function loadMath(): Promise<MathPlugins> {
	mathPromise ??= Promise.all([
		import("remark-math"),
		import("rehype-katex"),
		import("katex/dist/katex.min.css"),
	]).then(([rm, rk]) => {
		mathPlugins = { remark: [rm.default], rehype: [rk.default] };
		return mathPlugins;
	});
	return mathPromise;
}

function useMath(needed: boolean): MathPlugins | null {
	const [plugins, setPlugins] = useState<MathPlugins | null>(mathPlugins);
	useEffect(() => {
		if (!needed || plugins) return;
		let alive = true;
		void loadMath().then((p) => {
			if (alive) setPlugins(p);
		});
		return () => {
			alive = false;
		};
	}, [needed, plugins]);
	return needed ? plugins : null;
}

// 只有文档会解析内嵌 HTML。聊天不下载 parse5；加载期间仍走清洗链，不直接插入 HTML。
type RawPlugin = typeof rawHtml;
let rawPlugin: RawPlugin | undefined;
function useDocumentHtml(enabled: boolean): RawPlugin | undefined {
	const [plugin, setPlugin] = useState(() => rawPlugin);
	useEffect(() => {
		if (!enabled || plugin) return;
		let alive = true;
		void import("rehype-raw").then(
			({ default: raw }) => {
				rawPlugin = raw;
				if (alive) setPlugin(() => raw);
			},
			(error) => console.warn("文档 HTML 解析器加载失败", error),
		);
		return () => {
			alive = false;
		};
	}, [enabled, plugin]);
	return enabled ? plugin : undefined;
}

// 只复用已离屏的图，避免在虚拟列表滚回或切回线程时重新测量整张图。
// 同一份 SVG 只能被一个实例取走，否则渐变、箭头等内部 id 会互相引用。
const retiredDiagrams = new Map<string, string>();
const MAX_DIAGRAMS = 8;
const MAX_DIAGRAM_CHARS = 256_000;
let diagramId = 0;

function diagramTheme() {
	const { theme, accent } = document.documentElement.dataset;
	return `${theme}:${accent}`;
}

/** 图内字号：不超过界面正文 13px，免得图比散文（14.5px）还抢眼。 */
const MERMAID_FONT_PX = 13;
const MERMAID_SMALL_FONT_PX = 12;

/** 从当前令牌读出 mermaid `base` 主题变量（mermaid 只认 hex）。节点白底细描边，不用灰块。 */
function mermaidThemeVariables(sans: string): Record<string, string | boolean> {
	const panel = cssColor("--panel", "#fcfcfd");
	const inset = cssColor("--inset", "#f1f2f5");
	const raised = cssColor("--raised", "#f5f6f8");
	const line = cssColor("--line", "#e2e4e8");
	const lineStrong = cssColor("--line-strong", "#cfd2d8");
	const text = cssColor("--text", "#202329");
	const muted = cssColor("--text-muted", "#5a5f6b");
	return {
		darkMode: document.documentElement.dataset.theme === "dark",
		fontFamily: sans,
		fontSize: `${MERMAID_FONT_PX}px`,
		background: panel,
		primaryColor: panel,
		primaryBorderColor: lineStrong,
		primaryTextColor: text,
		secondaryColor: inset,
		secondaryBorderColor: line,
		secondaryTextColor: text,
		tertiaryColor: raised,
		tertiaryBorderColor: line,
		tertiaryTextColor: text,
		mainBkg: panel,
		nodeBorder: lineStrong,
		clusterBkg: inset,
		clusterBorder: line,
		edgeLabelBackground: panel,
		lineColor: muted,
		textColor: text,
		actorBkg: panel,
		actorBorder: lineStrong,
		actorTextColor: text,
		actorLineColor: lineStrong,
		signalColor: muted,
		signalTextColor: text,
		labelBoxBkgColor: inset,
		labelBoxBorderColor: line,
		labelTextColor: text,
		loopTextColor: muted,
		noteBkgColor: inset,
		noteBorderColor: line,
		noteTextColor: muted,
		activationBkgColor: inset,
		activationBorderColor: lineStrong,
		sequenceNumberColor: panel,
	};
}

/**
 * 完整 mermaid 配置。`useMaxWidth: false` 让 SVG 保持自身尺寸（只随容器缩小，不放大），图内字号才是真实的 13px；
 * `look: "classic"`：mermaid 12 默认的 neo 外观给时序图参与者预留 44px 图形带，盒子会高出一倍。
 */
function mermaidConfig(): MermaidConfig {
	const sans =
		getComputedStyle(document.documentElement)
			.getPropertyValue("--sans")
			.trim() || "sans-serif";
	const fit = { useMaxWidth: false };
	return {
		startOnLoad: false,
		securityLevel: "strict",
		theme: "base",
		look: "classic",
		fontFamily: sans,
		fontSize: MERMAID_FONT_PX,
		themeVariables: mermaidThemeVariables(sans),
		flowchart: {
			...fit,
			padding: 8,
			nodeSpacing: 32,
			rankSpacing: 36,
			diagramPadding: 8,
		},
		sequence: {
			...fit,
			diagramMarginX: 8,
			diagramMarginY: 8,
			width: 96,
			height: 34,
			actorMargin: 48,
			boxMargin: 8,
			boxTextMargin: 4,
			noteMargin: 8,
			messageMargin: 28,
			actorFontSize: MERMAID_FONT_PX,
			actorFontFamily: sans,
			messageFontSize: MERMAID_SMALL_FONT_PX,
			messageFontFamily: sans,
			noteFontSize: MERMAID_SMALL_FONT_PX,
			noteFontFamily: sans,
		},
		class: fit,
		state: fit,
		er: fit,
		gantt: { ...fit, fontSize: MERMAID_SMALL_FONT_PX },
		journey: fit,
		timeline: fit,
		pie: fit,
		mindmap: fit,
		gitGraph: fit,
		requirement: fit,
		quadrantChart: fit,
		xyChart: fit,
		sankey: fit,
		block: fit,
		architecture: fit,
	};
}

const MermaidBlock = memo(function MermaidBlock({
	code,
}: {
	code: string;
}): ReactNode {
	const [theme, setTheme] = useState(diagramTheme);
	const [svg, setSvg] = useState<string | null>(null);
	const previousCode = useRef(code);
	useEffect(() => {
		const change = () => setTheme(diagramTheme());
		window.addEventListener(THEME_EVENT, change);
		return () => window.removeEventListener(THEME_EVENT, change);
	}, []);
	useLayoutEffect(() => {
		const key = `${theme}\0${code}`;
		let output = retiredDiagrams.get(key);
		if (output) retiredDiagrams.delete(key);
		let alive = true;
		if (output) setSvg(output);
		else {
			// 仅换主题时保留旧图直到新图就绪，不在中间闪回源码。
			if (code !== previousCode.current) setSvg(null);
			void import("mermaid")
				.then(async ({ default: mermaid }) => {
					if (!alive) return;
					mermaid.initialize(mermaidConfig());
					const out = await mermaid.render(`orynDiagram${++diagramId}`, code);
					if (!alive) return;
					output = out.svg;
					setSvg(output);
				})
				.catch(() => {
					if (alive) setSvg(null);
				});
		}
		previousCode.current = code;
		return () => {
			alive = false;
			if (
				!output ||
				theme !== diagramTheme() ||
				key.length + output.length > MAX_DIAGRAM_CHARS
			)
				return;
			retiredDiagrams.set(key, output);
			if (retiredDiagrams.size > MAX_DIAGRAMS) {
				const oldest = retiredDiagrams.keys().next();
				if (!oldest.done) retiredDiagrams.delete(oldest.value);
			}
		};
	}, [code, theme]);
	if (svg === null) return <CodeBlock code={code} lang="mermaid" />;
	return (
		<div
			className="md-mermaid"
			// biome-ignore lint/security/noDangerouslySetInnerHtml: 只挂载 Mermaid strict 模式清洗过的 SVG
			dangerouslySetInnerHTML={{ __html: svg }}
		/>
	);
});

/** 代码块的来源：在转录行里时带上消息与回合信息。 */
function codeSource(el: Element, threadId: string): SelectionSource {
	const row = el.closest("[data-index]");
	const role = row?.getAttribute("data-role");
	if (!row || (role !== "user" && role !== "assistant"))
		return { kind: "other" };
	return {
		kind: "message",
		role,
		part: "text",
		...locateEntry(threadId, row.getAttribute("data-entry-id") ?? undefined),
		live: row.hasAttribute("data-live"),
		spans: false,
	};
}

/** 流式长代码块高亮节流：超过 1KB 的流式代码块按 ~110ms 节流语法高亮，流式结束后立刻高亮全文。 */
const STREAM_HL_THRESHOLD = 1024;
const STREAM_HL_MS = 110;

function useStreamingHighlightCode(code: string, streaming: boolean): string {
	const [settled, setSettled] = useState(code);
	const lastAt = useRef(0);
	const pending = useRef<ReturnType<typeof setTimeout> | null>(null);
	useEffect(() => {
		if (!streaming || code.length <= STREAM_HL_THRESHOLD) {
			if (pending.current !== null) {
				clearTimeout(pending.current);
				pending.current = null;
			}
			setSettled(code);
			lastAt.current = performance.now();
			return;
		}
		const now = performance.now();
		const wait = STREAM_HL_MS - (now - lastAt.current);
		if (wait <= 0) {
			if (pending.current !== null) {
				clearTimeout(pending.current);
				pending.current = null;
			}
			lastAt.current = now;
			setSettled(code);
			return;
		}
		if (pending.current !== null) clearTimeout(pending.current);
		pending.current = setTimeout(() => {
			pending.current = null;
			lastAt.current = performance.now();
			setSettled(code);
		}, wait);
		return () => {
			if (pending.current !== null) {
				clearTimeout(pending.current);
				pending.current = null;
			}
		};
	}, [code, streaming]);
	return !streaming || code.length <= STREAM_HL_THRESHOLD ? code : settled;
}

export const CodeBlock = memo(function CodeBlock({
	code,
	lang,
	streaming = false,
	title,
}: {
	code: string;
	lang?: string | null;
	streaming?: boolean;
	/** 标题栏显示的文件路径（` ```diff src/foo.ts ` 的 info string 第二个词） */
	title?: string;
}): ReactNode {
	const diff = lang === "diff" || lang === "patch";
	const hlCode = useStreamingHighlightCode(code, streaming);
	// diff 逐行自己上色，不再整段高亮一遍
	const html = useHighlighted(diff ? "" : hlCode, diff ? null : lang);
	const showHtml = html !== null && hlCode === code;
	const self = useRef<HTMLDivElement | null>(null);
	const ctxRef = useContextTarget<HTMLDivElement>({
		items: (req) => {
			const items: MenuGroup["items"] = [
				{
					key: "copy",
					icon: "copy",
					label: i18n.t("contextMenu.copyCode"),
					onSelect: () => void copyWithToast(code),
				},
			];
			const threadId = req.askThreadId;
			const el = self.current;
			if (threadId && el) {
				const busy = sideAskBusy(threadId);
				const r = el.getBoundingClientRect();
				items.push({
					key: "explain",
					icon: "sparkle",
					label: i18n.t("contextMenu.explainCode"),
					disabled: busy,
					title: busy ? i18n.t("sideAsk.busy") : undefined,
					onSelect: () =>
						void runSideAsk(
							{ kind: "explain" },
							{
								threadId,
								text: code,
								before: "",
								after: "",
								source: codeSource(el, threadId),
								anchor: {
									left: r.left,
									top: r.top,
									right: r.right,
									bottom: r.bottom,
								},
							},
						),
				});
			}
			return [{ key: "code", items }];
		},
	});
	const setRef = useCallback(
		(el: HTMLDivElement | null) => {
			self.current = el;
			ctxRef(el);
		},
		[ctxRef],
	);
	const lineCount = useMemo(() => countLines(code), [code]);
	// 长代码默认收起到 FOLD_LINES 行（流式中不收，免得正在写的内容被折走）
	const foldable = !streaming && lineCount > FOLD_LINES;
	const [open, setOpen] = useState(false);
	const folded = foldable && !open;
	return (
		<div
			ref={setRef}
			className="md-code focus-inset group"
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
				<CopyButton text={code} />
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
					<Icon
						name={open ? "chevronUp" : "chevronDown"}
						size={13}
						aria-hidden
					/>
					{open
						? i18n.t("markdown.collapseCode")
						: i18n.t("markdown.expandCode", { count: lineCount })}
				</button>
			)}
		</div>
	);
});

/** 超过这么多行的代码块默认收起。 */
const FOLD_LINES = 24;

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

const MarkdownRenderContext = createContext({
	streaming: false,
	images: true,
});

function MdPre({ children }: ComponentProps<"pre">): ReactNode {
	return <>{children}</>;
}

const DIFF_PLUS_RE = /^\+\+\+ (?:b\/)?([^\t\n]+)/m;

/**
 * 代码块标题栏的文件路径：info string 里语言之后的第一个词（` ```diff src/foo.ts `）；diff 没写时取第一个 `+++ ` 头
 *（同 Core 的 diff 围栏，`/dev/null` 不算）。
 */
function codeTitle(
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

function MdCode({
	className,
	children,
	...rest
}: ComponentProps<"code"> & { node?: unknown }): ReactNode {
	const { streaming, images } = useContext(MarkdownRenderContext);
	const text = String(children ?? "").replace(/\n$/, "");
	const m = /language-([\w+#-]+)/.exec(className ?? "");
	const lang = m?.[1];
	const isBlock = Boolean(lang) || text.includes("\n");
	if (!isBlock) {
		const { node: _node, ...props } = rest;
		return (
			<code className="md-inline-code" {...props}>
				{children}
			</code>
		);
	}
	// 禁图模式不交给 mermaid：它渲染时会加载节点里写的图片地址（`img:`），等于自动向外站发请求
	if (lang === "mermaid" && !streaming && images)
		return <MermaidBlock code={text} />;
	return (
		<CodeBlock
			code={text}
			lang={lang}
			streaming={streaming}
			title={codeTitle(attr(rest, "data-meta"), lang, text)}
		/>
	);
}

function MdImageSwitch(
	props: ComponentProps<"img"> & { node?: unknown },
): ReactNode {
	const { images } = useContext(MarkdownRenderContext);
	const embeds = useContext(EmbedContext);
	const live = useContext(ChunkLiveContext);
	if (!images) return <MdImageLink {...props} />;
	const target = attr(props, "data-target");
	if (embeds && target !== undefined) {
		const out = embeds.image({
			target,
			alt: props.alt ?? "",
			title: props.title,
			solo: attr(props, "data-solo") !== undefined,
			live,
		});
		if (out !== undefined) return out;
	}
	return <MdImage {...props} />;
}

function MdTableWrap({
	children,
	node,
}: ComponentProps<"table"> & {
	node?: { position?: ComponentProps<typeof MdTable>["position"] };
}): ReactNode {
	return <MdTable position={node?.position}>{children}</MdTable>;
}

function MdOl({ start, children }: ComponentProps<"ol">): ReactNode {
	return (
		<ol
			start={start}
			style={
				typeof start === "number" && start !== 1
					? { counterReset: `md-ol ${start - 1}` }
					: undefined
			}
		>
			{children}
		</ol>
	);
}

/** 单一稳定组件映射：流式结束时 streaming 从 true 切到 false 不再卸载重建所有代码块、表格与有序列表。 */
const MARKDOWN_COMPONENTS: Components = {
	...HEADINGS,
	pre: MdPre,
	code: MdCode,
	a: MdLink,
	span: MdSpan,
	div: MdDiv,
	img: MdImageSwitch,
	table: MdTableWrap,
	ol: MdOl,
};

/** 链接引用定义或脚注定义（`[id]: url` / `[^id]:`）：存在时整篇一次性解析，不按块切分。 */
const LINK_REF_DEF_RE = /^ {0,3}\[[^\]]+\]:/m;
const FENCE_RE = /^ {0,3}(`{3,}|~{3,})/;
const LIST_OR_QUOTE_OR_INDENT_RE =
	/^(?: {4}|\t| {0,3}(?:[-*+]|\d+[.)])\s| {0,3}>)/;

const DETAILS_OPEN_LINE_RE = /^ {0,3}<details(?:\s[^>]*)?>/i;
const DETAILS_TAG_RE = /<(\/?)details(?:\s[^>]*)?>/gi;
/** 组成员（`tab` / `column` / `card`）的开块行：闭合后只隔空行的同名成员结成隐式组，组内不切。 */
const MEMBER_OPENER_RE =
	/^ {0,3}:{3,}[ \t]*(tab|column|card)(?![A-Za-z0-9-])(?=[ \t[]|$)/i;

/**
 * 将长 Markdown 在安全的顶层空行边界切分为独立块：
 * 围栏代码块、数学公式块（$$）、松散列表、引用块、缩进代码块、富块（`:::name` … `:::`，闭合规则同 `syntax.ts`）、
 * 跨行 `<details>`、相邻的组成员与含引用定义的文档均不被错误拆开。
 * 流式输出时已完成的前序块字符串不变，经 `MemoMarkdownChunk` 零重解析、零重高亮，只增量重解析末尾活动块。
 */
export function splitMarkdownBlocks(source: string): string[] {
	if (source.length < 256 || !source.includes("\n\n")) return [source];
	if (LINK_REF_DEF_RE.test(source)) return [source];
	const lines = source.split("\n");
	const blocks: string[] = [];
	let start = 0;
	let fenceChar = "";
	let fenceLen = 0;
	let inMath = false;
	/** 正在读的顶层富块（体内嵌套状态）；读完关块行后清空 */
	let directive: BlockNesting | null = null;
	/** 顶层富块刚关上的成员名：下一个非空行若是同名成员开块行，并入同一块 */
	let member = "";
	let details = 0;

	for (let i = 0; i < lines.length; i++) {
		const line = lines[i] ?? "";
		if (directive) {
			if (directive.closes(line)) directive = null;
			else directive.advance(line);
			continue;
		}
		if (details > 0) {
			for (const m of line.matchAll(DETAILS_TAG_RE)) details += m[1] ? -1 : 1;
			continue;
		}
		if (fenceChar) {
			const m = FENCE_RE.exec(line);
			if (
				m?.[1] &&
				m[1][0] === fenceChar &&
				m[1].length >= fenceLen &&
				line.slice(m[0].length).trim() === ""
			) {
				fenceChar = "";
				fenceLen = 0;
			}
			continue;
		}
		const trimmed = line.trim();
		if (trimmed.startsWith("$$")) {
			// 单行 `$$ ... $$` 开合同行；独立 `$$` 行切换块态
			const rest = trimmed.slice(2);
			if (!rest.includes("$$")) inMath = !inMath;
			continue;
		}
		if (inMath) continue;
		const opener = OPENER_RE.exec(line);
		if (opener?.[1] && opener[2] && directiveName(opener[2])) {
			directive = new BlockNesting(opener[1].length);
			member = MEMBER_OPENER_RE.exec(line)?.[1]?.toLowerCase() ?? "";
			continue;
		}
		if (DETAILS_OPEN_LINE_RE.test(line)) {
			details = 0;
			for (const m of line.matchAll(DETAILS_TAG_RE)) details += m[1] ? -1 : 1;
			continue;
		}
		const fm = FENCE_RE.exec(line);
		const fmFence = fm?.[1];
		if (fm && fmFence) {
			const ch = fmFence[0] ?? "";
			// 反引号围栏的 info string 不能包含反引号
			if (ch !== "`" || !line.slice(fm[0].length).includes("`")) {
				fenceChar = ch;
				fenceLen = fmFence.length;
				continue;
			}
		}
		if (trimmed === "" && i > start && i + 1 < lines.length) {
			// 跳过连续空行找到下一非空行，若其为列表/引用/缩进则并入同一块
			let next = i + 1;
			while (next < lines.length && (lines[next] ?? "").trim() === "") next++;
			const nextLine = lines[next];
			const sameMember =
				member !== "" &&
				nextLine !== undefined &&
				MEMBER_OPENER_RE.exec(nextLine)?.[1]?.toLowerCase() === member;
			if (
				nextLine !== undefined &&
				!sameMember &&
				!LIST_OR_QUOTE_OR_INDENT_RE.test(nextLine)
			) {
				const chunk = lines.slice(start, i).join("\n");
				if (chunk.trim() !== "") blocks.push(chunk);
				start = next;
				i = next - 1;
			}
		}
		if (trimmed !== "") member = "";
	}
	const tail = lines.slice(start).join("\n");
	if (tail.trim() !== "" || blocks.length === 0) blocks.push(tail);
	return blocks;
}

/** 脚注区的标题（读屏）与返回链接的说明：随界面语言，缺省是英文。 */
function footnoteOptions() {
	return {
		footnoteLabel: i18n.t("markdown.footnotes"),
		footnoteBackLabel: i18n.t("markdown.footnoteBack"),
	};
}

const MemoMarkdownChunk = memo(function MemoMarkdownChunk({
	source,
	remarkPlugins,
	rehypePlugins,
	urlTransform,
	live,
}: {
	source: string;
	remarkPlugins: PluggableList;
	rehypePlugins: PluggableList;
	urlTransform?: UrlTransform;
	/** 流式中还在长的末块：内嵌与卡片先不挂载 */
	live: boolean;
}): ReactNode {
	return (
		<MarkdownSourceContext.Provider value={source}>
			<ChunkLiveContext.Provider value={live}>
				<ReactMarkdown
					remarkPlugins={remarkPlugins}
					rehypePlugins={rehypePlugins}
					remarkRehypeOptions={footnoteOptions()}
					components={MARKDOWN_COMPONENTS}
					urlTransform={urlTransform}
				>
					{source}
				</ReactMarkdown>
			</ChunkLiveContext.Provider>
		</MarkdownSourceContext.Provider>
	);
});

/**
 * 相对地址的解析（README 等仓库文档）：不带 scheme、不以 `#` 或 `//` 开头的 href / src 交给它（`/x` 在仓库文档里是仓库根路径）。
 * 链接返回 null 时原样输出；不以 `/` 开头的相对图片解析不出（或没给 relativeTo）时不渲染 `<img>`：按页面地址解析会落到
 * 主站 SPA 路由，回 HTML，显示成破图。
 */
export interface RelativeUrls {
	/** 返回站内路由（以 `/` 开头），用 react-router 的 Link 打开，不新开窗口 */
	link(href: string): string | null;
	/** 返回可直接加载的图片地址 */
	image(src: string): string | null;
}

const RelativeUrlContext = createContext<RelativeUrls | null>(null);

function isRelativeUrl(u: string): boolean {
	return (
		!/^[a-z][a-z0-9+.-]*:/i.test(u) && !u.startsWith("#") && !u.startsWith("//")
	);
}

/** 正文里的名字提及：只在调用方给的名字表里才换成芯片（`MarkdownProps.mentions`）。 */
export interface MarkdownMentions {
	names: readonly string[];
	render(name: string): ReactNode;
}

const MentionContext = createContext<MarkdownMentions | null>(null);

/** 链接（含 autolink）的引用：`data-target` 是 mdast 节点的原始目标（见 `embeds.ts`）。 */
export interface MarkdownEmbedLink {
	target: string;
	/** urlTransform / 清洗之后的 href（目标被剥掉时为 undefined） */
	href?: string;
	/** agent 写的链接文字（纯文本）；autolink 时为空串 */
	text: string;
	children: ReactNode;
	/** 独占一段：块级卡片形态 */
	solo: boolean;
	/** 流式中还在长的段：不挂载卡片与媒体、不发请求 */
	live: boolean;
}

export interface MarkdownEmbedImage {
	target: string;
	alt: string;
	title?: string;
	solo: boolean;
	live: boolean;
}

export interface MarkdownEmbedAtom {
	/** 令牌名（`IMG1`） */
	name: string;
	solo: boolean;
	live: boolean;
}

/** 文件位置（`src/foo.ts:42`，见 `refs.ts`）。 */
export interface MarkdownEmbedLocation {
	/** 写下的路径（未解析） */
	path: string;
	line: number;
	/** 正文里写的样子 */
	text: string;
	/** 写在反引号里 */
	code: boolean;
	live: boolean;
}

/** 裸写的 `agent://<id>` / `proc://<id>`。 */
export interface MarkdownEmbedProc {
	id: string;
	url: string;
	live: boolean;
}

/**
 * 助手正文的内嵌与引用能力（M51，`docs/plan-m51.md` 契约 1）：由调用方注入渲染（`components/embeds`），
 * Markdown 只负责认出引用、判定「独占一段」与放行 scheme。不给时（非助手正文的二十多处复用）行为与原先完全相同。
 * `link` / `image` 返回 undefined 时走缺省渲染（http(s) 链接与图片等）。
 */
export interface MarkdownEmbeds {
	link(p: MarkdownEmbedLink): ReactNode | undefined;
	image(p: MarkdownEmbedImage): ReactNode | undefined;
	atom(p: MarkdownEmbedAtom): ReactNode;
	location(p: MarkdownEmbedLocation): ReactNode;
	proc(p: MarkdownEmbedProc): ReactNode;
}

const EmbedContext = createContext<MarkdownEmbeds | null>(null);
const ChunkLiveContext = createContext(false);

/** hast 节点的纯文本（链接文字）。 */
function hastText(node: unknown): string {
	if (!node || typeof node !== "object") return "";
	const n = node as { type?: string; value?: unknown; children?: unknown[] };
	if (n.type === "text") return typeof n.value === "string" ? n.value : "";
	return (n.children ?? []).map(hastText).join("");
}

function MdSpan({
	node,
	children,
	...rest
}: ComponentProps<"span"> & { node?: unknown }): ReactNode {
	const mentions = useContext(MentionContext);
	const embeds = useContext(EmbedContext);
	const live = useContext(ChunkLiveContext);
	const atom = attr(rest, "data-atom");
	if (atom !== undefined && embeds)
		return embeds.atom({
			name: atom,
			solo: attr(rest, "data-solo") !== undefined,
			live,
		});
	const tag = attr(rest, "data-tag");
	if (tag !== undefined) return <InlineTag name={tag} />;
	const loc = attr(rest, "data-loc");
	if (loc !== undefined && embeds)
		return embeds.location({
			path: loc,
			line: Number(attr(rest, "data-line")),
			text: hastText(node),
			code: attr(rest, "data-code") !== undefined,
			live,
		});
	const proc = attr(rest, "data-proc");
	if (proc !== undefined && embeds)
		return embeds.proc({
			id: proc,
			url: attr(rest, "data-url") ?? "",
			live,
		});
	const name = attr(rest, "data-mention");
	if (name !== undefined && mentions?.names.includes(name))
		return mentions.render(name);
	return <span {...rest}>{children}</span>;
}

function MdLink({
	href,
	children,
	node,
	...rest
}: ComponentProps<"a"> & { node?: unknown }): ReactNode {
	const rel = useContext(RelativeUrlContext);
	const embeds = useContext(EmbedContext);
	const live = useContext(ChunkLiveContext);
	// 页内锚点（脚注、标题锚点）：在这一篇正文里找目标滚过去，不开新窗口。同一页有多篇正文（转录）时 id 可能重复，按正文找
	if (href?.startsWith("#"))
		return (
			<a
				{...rest}
				href={href}
				onClick={(e) => {
					const root = e.currentTarget.closest(".md");
					// 清洗给 id 加了 `user-content-` 前缀（防 DOM clobbering），作者写的 `#标题` 两种都认
					const id = decodeURIComponent(href.slice(1));
					const target =
						root?.querySelector(`[id="${CSS.escape(id)}"]`) ??
						root?.querySelector(`[id="user-content-${CSS.escape(id)}"]`);
					if (!target) return;
					e.preventDefault();
					target.scrollIntoView({ block: "start", behavior: "smooth" });
				}}
			>
				{children}
			</a>
		);
	const to = rel && href && isRelativeUrl(href) ? rel.link(href) : null;
	if (to !== null) return <Link to={to}>{children}</Link>;
	// 事项链接（M49，Bot 写的 `[#12 标题](/items/12)`）站内打开；仓库文档（有 relativeTo）里 `/items/…` 是仓库路径，不算
	const item = rel ? null : parseItemHref(href);
	if (item !== null) return <WorkItemLink n={item}>{children}</WorkItemLink>;
	const target = attr(rest, "data-target");
	if (embeds && target !== undefined) {
		const out = embeds.link({
			target,
			href,
			text: attr(rest, "data-auto") !== undefined ? "" : hastText(node),
			children,
			solo: attr(rest, "data-solo") !== undefined,
			live,
		});
		if (out !== undefined) return out;
	}
	return (
		<a href={href} target="_blank" rel="noopener noreferrer">
			{children}
		</a>
	);
}

function MdImage({
	src,
	alt,
	node: _node,
	...rest
}: ComponentProps<"img"> & { node?: unknown }): ReactNode {
	const rel = useContext(RelativeUrlContext);
	const raw = typeof src === "string" ? src : undefined;
	const relative = raw !== undefined && isRelativeUrl(raw);
	const resolved = relative && rel ? rel.image(raw) : null;
	if (relative && resolved === null && !raw.startsWith("/")) {
		// 没有可解析的基准（工具输出、聊天正文里的 `images/x.png`）：不发请求，显示 alt，悬停看原地址
		return (
			<span className="md-image-unresolved" title={raw}>
				{alt || raw}
			</span>
		);
	}
	// rest 只剩清洗白名单里的属性（内嵌 HTML 的 width / height / align / title）
	return (
		<img
			{...rest}
			src={resolved ?? raw}
			alt={alt ?? ""}
			loading="lazy"
			referrerPolicy="no-referrer"
		/>
	);
}

/**
 * 不加载图片时的 `![alt](src)`：渲染成指向原图的链接（文字取 alt，没有就是地址）。
 * 用于第三方写的正文（GitHub 评审 / 评论回流）：打开线程不能自动向正文指定的站点发请求。
 */
function MdImageLink({
	src,
	alt,
}: ComponentProps<"img"> & { node?: unknown }): ReactNode {
	const href = typeof src === "string" ? src : undefined;
	if (!href) return alt ?? null;
	return (
		<a href={href} target="_blank" rel="noopener noreferrer">
			{alt || href}
		</a>
	);
}

export interface MarkdownProps {
	text: string;
	/** 流式中：不渲染 mermaid（代码未完整）。 */
	streaming?: boolean;
	/** 相对链接与相对图片的解析；不给时相对地址原样输出 */
	relativeTo?: RelativeUrls;
	/** 按文档渲染（仓库文件、README）：允许清洗后的内嵌 HTML，单个换行不断行 */
	document?: boolean;
	/**
	 * 为 false 时正文不触发任何外部图片请求（第三方写的正文用）：`![alt](src)` 显示成指向原图的链接，
	 * mermaid 围栏按普通代码块显示（mermaid 渲染时会加载节点里的图片）
	 */
	images?: boolean;
	/** 正文里整词出现的这些名字换成芯片（链接、代码里的不换）；流式中不要给，免得每个增量都重扫 */
	mentions?: MarkdownMentions;
	/**
	 * 内嵌与引用（M51，只给助手正文）：本地媒体内嵌、文件 / 控制面对象 / Core 地址的药丸与卡片、`$$IMG1$$` 回指令牌。
	 * 要求引用稳定（memo）；`images={false}` 时整个能力不启用（不发任何请求）。
	 */
	embeds?: MarkdownEmbeds;
}

export const Markdown = memo(function Markdown({
	text,
	streaming = false,
	relativeTo,
	document = false,
	images = true,
	mentions,
	embeds: embedsProp,
}: MarkdownProps): ReactNode {
	const embeds = images ? (embedsProp ?? null) : null;
	const assets = useAssetUrls();
	const root = useRef<HTMLDivElement | null>(null);
	// 正文里的链接、图片、行内代码各有自己的菜单组
	const ctxRef = useContextTarget<HTMLDivElement>({
		items: (req) => markdownGroups(req, root.current),
	});
	const [lightbox, setLightbox] = useState<{
		images: LightboxImage[];
		index: number;
	} | null>(null);
	// 点击正文里非链接包裹的图片时，在内置灯箱中以整篇画廊打开（排除 [![badge](...)](...) 徽章链接）
	useEffect(() => {
		const el = root.current;
		if (!el || !images) return;
		const onClick = (e: MouseEvent) => {
			if (e.button !== 0 || e.metaKey || e.ctrlKey || e.shiftKey || e.altKey)
				return;
			const target = e.target;
			if (!(target instanceof Element)) return;
			const img = target.closest("img");
			if (!img || !el.contains(img) || skipLightbox(img, el)) return;
			const all = Array.from(el.querySelectorAll("img")).filter(
				(node) => !skipLightbox(node, el),
			);
			const items: LightboxImage[] = [];
			let clickedIdx = 0;
			for (const node of all) {
				const src = node.currentSrc || node.getAttribute("src") || "";
				if (!src) continue;
				if (node === img) clickedIdx = items.length;
				items.push({
					src,
					alt: node.alt || "",
					caption: node.title || node.alt || undefined,
					referrerPolicy: "no-referrer",
				});
			}
			if (items.length > 0) setLightbox({ images: items, index: clickedIdx });
		};
		el.addEventListener("click", onClick);
		return () => el.removeEventListener("click", onClick);
	}, [images]);
	const doc = useMemo(() => splitFrontmatter(text), [text]);
	const source = useMemo(() => {
		const raw = doc ? doc.body : text;
		const body = raw.includes("blob:sha256:")
			? raw.replace(BLOB_RE, (_, sha: string) => assets.blob(sha))
			: raw;
		// 流式中途藏起 `$$` 令牌未闭合的尾巴（`$$I`…），等下一个增量补齐
		return embeds && streaming ? stripPendingTokenSuffix(body) : body;
	}, [doc, text, assets, embeds, streaming]);
	// `$$IMG1$$` 等回指令牌不是公式：有内嵌能力时判定前先去掉
	const math = useMath(
		useMemo(
			() =>
				MATH_RE.test(
					embeds && source.includes("$$")
						? source.replace(ATOM_TOKEN_RE, "")
						: source,
				),
			[source, embeds],
		),
	);
	const mentionNames = mentions?.names;
	const hasEmbeds = embeds !== null;
	const remarkPlugins = useMemo<PluggableList>(() => {
		// CJK 友好：`她**「瓦沙嘉」**，` 这类定界符紧挨中文与全角标点时，CommonMark 原规则不认作强调
		const list: PluggableList = [
			remarkGfm,
			remarkCjkFriendly,
			remarkCjkFriendlyGfmStrikethrough,
			remarkOrynBlocks,
			// 文档（README、文件预览）标题带锚点，同 GitHub；聊天正文不需要
			...(document ? [remarkHeadingIds] : [remarkBreaks]),
			...(math?.remark ?? []),
		];
		if (hasEmbeds) list.push(remarkRefs, remarkEmbeds);
		if (mentionNames && mentionNames.length > 0)
			list.push([remarkMentions, { names: mentionNames }]);
		return list;
	}, [document, math, mentionNames, hasEmbeds]);
	// 内嵌 HTML 先解析成元素再统一清洗；先清洗再交给 KaTeX，避免其输出被剥掉样式类
	const rehypeRaw = useDocumentHtml(document && source.includes("<"));
	const rehypePlugins = useMemo<PluggableList>(
		() => [
			...(rehypeRaw ? [rehypeRaw] : []),
			[rehypeSanitize, hasEmbeds ? embedSchema : schema],
			...(math?.rehype ?? []),
		],
		[rehypeRaw, math, hasEmbeds],
	);
	const renderCtx = useMemo(() => ({ streaming, images }), [streaming, images]);
	const chunks = useMemo(
		() => (document ? [source] : splitMarkdownBlocks(source)),
		[document, source],
	);
	const setRootRef = useCallback(
		(el: HTMLDivElement | null) => {
			root.current = el;
			ctxRef(el);
		},
		[ctxRef],
	);
	return (
		<div ref={setRootRef} className={document ? "md md-doc" : "md"}>
			{doc && <FrontmatterFields fields={doc.fields} />}
			<RelativeUrlContext.Provider value={relativeTo ?? null}>
				<MentionContext.Provider value={mentions ?? null}>
					<MarkdownRenderContext.Provider value={renderCtx}>
						<EmbedContext.Provider value={embeds}>
							{chunks.map((chunk, idx) => (
								<MemoMarkdownChunk
									// biome-ignore lint/suspicious/noArrayIndexKey: 顶层块按文档顺序稳定追加，完成块不变
									key={idx}
									source={chunk}
									remarkPlugins={remarkPlugins}
									rehypePlugins={rehypePlugins}
									urlTransform={hasEmbeds ? embedUrlTransform : undefined}
									live={streaming && idx === chunks.length - 1}
								/>
							))}
						</EmbedContext.Provider>
					</MarkdownRenderContext.Provider>
				</MentionContext.Provider>
			</RelativeUrlContext.Provider>
			{lightbox && (
				<ImageViewer
					images={lightbox.images}
					initialIndex={lightbox.index}
					onClose={() => setLightbox(null)}
				/>
			)}
		</div>
	);
});

/**
 * 不进正文灯箱画廊的图片：链接里的（徽章、截图链接）、按钮与卡片里的（artifact 缩略图等），以及标了
 * `data-lightbox-skip` 的（内嵌引用自己管点击的缩略图）。
 */
function skipLightbox(img: Element, root: Element): boolean {
	const host = img.closest("a, button, [data-lightbox-skip]");
	return host !== null && root.contains(host);
}

function markdownGroups(
	req: ContextRequest,
	root: HTMLElement | null,
): MenuGroup[] | null {
	if (!root) return null;
	const link = req.target.closest("a[href]");
	if (link && root.contains(link)) {
		const href = link.getAttribute("href") ?? "";
		return [
			{
				key: "link",
				items: [
					{
						key: "open",
						icon: "external",
						label: i18n.t("contextMenu.openLink"),
						onSelect: () => window.open(href, "_blank", "noopener"),
					},
					{
						key: "copyLink",
						icon: "link",
						label: i18n.t("contextMenu.copyLink"),
						onSelect: () => void copyWithToast(href),
					},
				],
			},
		];
	}
	const img = req.target.closest("img");
	if (img && root.contains(img))
		return [imageGroup(img.currentSrc || img.src, req.askThreadId)];
	const inline = req.target.closest("code.md-inline-code");
	if (inline && root.contains(inline))
		return [
			{
				key: "code",
				items: [
					{
						key: "copy",
						icon: "copy",
						label: i18n.t("common.copy"),
						onSelect: () => void copyWithToast(inline.textContent ?? ""),
					},
				],
			},
		];
	return null;
}
