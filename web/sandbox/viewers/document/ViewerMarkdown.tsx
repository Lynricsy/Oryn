/**
 * 文档查看器的 Markdown 渲染：与对话、仓库文档同一套语法（`remarkOrynBlocks` 富块、CJK 友好强调、脚注、标题锚点）、
 * 同一份清洗白名单与部件（富块、代码块、mermaid、frontmatter），只换掉依赖应用的部分：
 * - 链接留在本页（外链由帧运行时拦下交给外壳提示），图片按版本根解析；
 * - 不解析原生 HTML（`<kbd>`、`<mark>` 由语法层认出）；
 * - 数学公式与 mermaid 只在正文用到时，从帧根加载单独打包的脚本（`document-math.js`、`document-mermaid.js`）。
 */
import type { Element, ElementContent, Root as HastRoot } from "hast";
import type { Parent, Root } from "mdast";
import type { Mermaid } from "mermaid";
import {
	type ComponentProps,
	createContext,
	memo,
	type ReactNode,
	useContext,
	useEffect,
	useMemo,
	useState,
} from "react";
import ReactMarkdown, { type Components, type Options } from "react-markdown";
import rehypeSanitize from "rehype-sanitize";
import remarkCjkFriendly from "remark-cjk-friendly";
import remarkCjkFriendlyGfmStrikethrough from "remark-cjk-friendly-gfm-strikethrough";
import remarkGfm from "remark-gfm";
import {
	attr,
	HEADINGS,
	InlineTag,
	MdDiv,
} from "../../../src/components/markdown/Blocks";
import {
	CodeFrame,
	codeTitle,
} from "../../../src/components/markdown/CodeFrame";
import { FrontmatterFields } from "../../../src/components/markdown/Frontmatter";
import {
	MermaidBlock,
	type MermaidLoader,
	MermaidLoaderContext,
} from "../../../src/components/markdown/Mermaid";
import { AnchorLink, MdOl } from "../../../src/components/markdown/parts";
import {
	MATH_RE,
	markdownSchema,
} from "../../../src/components/markdown/schema";
import {
	type MarkdownText,
	MarkdownTextProvider,
} from "../../../src/components/markdown/text";
import { splitFrontmatter } from "../../../src/lib/frontmatter";
import { remarkOrynBlocks } from "../../../src/lib/markdown/syntax";
import { remarkHeadingIds } from "../../../src/lib/markdown/tidy";
import { resolveAsset } from "../shared/config";

type PluggableList = NonNullable<Options["remarkPlugins"]>;

/** 帧里按需加载的资源（`_oryn/viewer/` 下的绝对地址）。 */
export interface DocumentAssets {
	/** 数学插件脚本（`document-math.js`）。 */
	math: string;
	/** KaTeX 样式表（`katex/katex.min.css`，字体按它的相对地址解析）。 */
	katexCss: string;
	/** mermaid 脚本（`document-mermaid.js`）。 */
	mermaid: string;
}

/** 帧根下的资源地址。 */
export function documentAssets(root: string, page: string): DocumentAssets {
	const at = (p: string) => new URL(`${root}_oryn/viewer/${p}`, page).href;
	return {
		math: at("document-math.js"),
		katexCss: at("katex/katex.min.css"),
		mermaid: at("document-mermaid.js"),
	};
}

interface MathPlugins {
	remark: PluggableList;
	rehype: PluggableList;
}

let mathPromise: Promise<MathPlugins | null> | null = null;

/** 加载数学插件与 KaTeX 样式；加载不到时公式按原文显示（返回 null，之后不再重试）。 */
function loadMath(assets: DocumentAssets): Promise<MathPlugins | null> {
	mathPromise ??= (async () => {
		const link = document.createElement("link");
		link.rel = "stylesheet";
		link.href = assets.katexCss;
		document.head.append(link);
		try {
			// 地址按帧根在运行时算出（查看器是单文件包，静态导入会把 KaTeX 内联进去）
			const m = (await import(/* @vite-ignore */ assets.math)) as MathPlugins;
			return { remark: m.remark, rehype: m.rehype };
		} catch (error) {
			console.warn("数学公式插件加载失败", error);
			return null;
		}
	})();
	return mathPromise;
}

function mermaidLoader(assets: DocumentAssets): MermaidLoader {
	let p: Promise<Mermaid> | null = null;
	return () => {
		// 同上：帧根下单独打包的 mermaid，地址运行时才知道
		p ??= import(/* @vite-ignore */ assets.mermaid).then(
			(m: { default: Mermaid }) => m.default,
		);
		return p;
	};
}

/** 图片按版本根解析（`images/…` 落在页面所在的版本）。 */
const BaseContext = createContext("");

function ViewerImage({
	src,
	alt,
	node: _node,
	...rest
}: ComponentProps<"img"> & { node?: unknown }): ReactNode {
	const base = useContext(BaseContext);
	return (
		<img
			{...rest}
			src={typeof src === "string" ? resolveAsset(src, base) : undefined}
			alt={alt ?? ""}
			loading="lazy"
		/>
	);
}

/** 链接：页内锚点在正文内滚动；其余留在本页（外链会被运行时拦下并交给外壳提示），不开新窗口。 */
function ViewerLink({
	href,
	children,
	node: _node,
	...rest
}: ComponentProps<"a"> & { node?: unknown }): ReactNode {
	if (href?.startsWith("#"))
		return (
			<AnchorLink {...rest} href={href}>
				{children}
			</AnchorLink>
		);
	return (
		<a {...rest} href={href} target="_self">
			{children}
		</a>
	);
}

function ViewerPre({ children }: ComponentProps<"pre">): ReactNode {
	return <>{children}</>;
}

function ViewerCode({
	className,
	children,
	...rest
}: ComponentProps<"code"> & { node?: unknown }): ReactNode {
	const text = String(children ?? "").replace(/\n$/, "");
	const lang = /language-([\w+#-]+)/.exec(className ?? "")?.[1];
	if (!lang && !text.includes("\n")) {
		const { node: _node, ...props } = rest;
		return (
			<code className="md-inline-code" {...props}>
				{children}
			</code>
		);
	}
	if (lang === "mermaid") return <MermaidBlock code={text} />;
	return (
		<CodeFrame
			code={text}
			lang={lang}
			title={codeTitle(attr(rest, "data-meta"), lang, text)}
		/>
	);
}

function ViewerSpan({
	node: _node,
	children,
	...rest
}: ComponentProps<"span"> & { node?: unknown }): ReactNode {
	const tag = attr(rest, "data-tag");
	if (tag !== undefined) return <InlineTag name={tag} />;
	return <span {...rest}>{children}</span>;
}

function ViewerTable({
	node: _node,
	children,
}: ComponentProps<"table"> & { node?: unknown }): ReactNode {
	// 同对话的表格外框（`.md-table`），不带复制工具
	return (
		<div className="md-table-wrap">
			<div className="md-table-box">
				<div className="md-table">
					<table>{children}</table>
				</div>
			</div>
		</div>
	);
}

const COMPONENTS: Components = {
	...HEADINGS,
	a: ViewerLink,
	img: ViewerImage,
	pre: ViewerPre,
	code: ViewerCode,
	span: ViewerSpan,
	div: MdDiv,
	table: ViewerTable,
	ol: MdOl,
};

/** 正文里有没有 ```mermaid 围栏（决定是否给 mermaid 的加载方式；没有就不加载）。 */
const MERMAID_RE = /^ {0,3}(`{3,}|~{3,})[ \t]*mermaid\b/im;

/**
 * 按块渲染：脚注引用换成全篇编号的 `[n]`（上标），块里的脚注定义去掉，所以块下面不生成脚注区；
 * 全篇的脚注区由调用方另外渲染一次（`footnotesOnly`）。
 */
function remarkBlockNotes(notes: ReadonlyMap<string, number>) {
	return (tree: Root) => {
		const visit = (node: Parent) => {
			for (let i = node.children.length - 1; i >= 0; i--) {
				const c = node.children[i];
				if (!c) continue;
				if (c.type === "footnoteDefinition") node.children.splice(i, 1);
				else if (c.type === "footnoteReference")
					// 包成强调节点借它的子节点结构，渲染成 `<sup>[n]</sup>`
					node.children[i] = {
						type: "emphasis",
						children: [
							{ type: "text", value: `[${notes.get(c.identifier) ?? "?"}]` },
						],
						data: { hName: "sup" },
					};
				else if ("children" in c) visit(c);
			}
		};
		visit(tree);
	};
}

/** 只留脚注区（全篇的脚注列表）；返回链接指向的引用号按块渲染时不存在，一并去掉。 */
function rehypeOnlyFootnotes() {
	const strip = (nodes: ElementContent[]): ElementContent[] =>
		nodes.flatMap((n): ElementContent[] => {
			if (n.type !== "element") return [n];
			if (n.tagName === "a" && n.properties.dataFootnoteBackref !== undefined)
				return [];
			n.children = strip(n.children);
			return [n];
		});
	return (tree: HastRoot) => {
		tree.children = tree.children.filter(
			(c): c is Element =>
				c.type === "element" &&
				c.tagName === "section" &&
				c.properties.dataFootnotes !== undefined,
		);
		for (const section of tree.children)
			if (section.type === "element")
				section.children = strip(section.children);
	};
}

export interface ViewerMarkdownProps {
	text: string;
	/** 相对图片的基准（版本根）。 */
	base: string;
	assets: DocumentAssets;
	strings: MarkdownText;
	/** 开头的 YAML frontmatter 显示成字段表（整篇与第一块）。 */
	frontmatter?: boolean;
	/** 按块渲染：全篇的脚注编号（见 `remarkBlockNotes`）。 */
	notes?: ReadonlyMap<string, number>;
	/** 只渲染全篇的脚注区（按块渲染时接在文末）。 */
	footnotesOnly?: boolean;
}

/** 一篇（或一块）文档正文，放在调用方的 `.md` 容器里。 */
export const ViewerMarkdown = memo(function ViewerMarkdown({
	text,
	base,
	assets,
	strings,
	frontmatter = false,
	notes,
	footnotesOnly = false,
}: ViewerMarkdownProps): ReactNode {
	const doc = useMemo(
		() => (frontmatter ? splitFrontmatter(text) : null),
		[frontmatter, text],
	);
	const source = doc ? doc.body : text;
	const wantsMath = useMemo(() => MATH_RE.test(source), [source]);
	const [math, setMath] = useState<MathPlugins | null>(null);
	useEffect(() => {
		if (!wantsMath || math) return;
		let alive = true;
		void loadMath(assets).then((m) => {
			if (alive && m) setMath(m);
		});
		return () => {
			alive = false;
		};
	}, [wantsMath, math, assets]);
	const usesMermaid = useMemo(() => MERMAID_RE.test(source), [source]);
	const loader = useMemo(
		() => (usesMermaid ? mermaidLoader(assets) : null),
		[usesMermaid, assets],
	);
	const remarkPlugins = useMemo<PluggableList>(
		() => [
			remarkGfm,
			remarkCjkFriendly,
			remarkCjkFriendlyGfmStrikethrough,
			remarkOrynBlocks,
			remarkHeadingIds,
			...(wantsMath && math ? math.remark : []),
			...(notes
				? [[remarkBlockNotes, notes] satisfies PluggableList[number]]
				: []),
		],
		[wantsMath, math, notes],
	);
	// 先清洗再交给 KaTeX，避免其输出被剥掉样式类
	const rehypePlugins = useMemo<PluggableList>(
		() => [
			[rehypeSanitize, markdownSchema],
			...(wantsMath && math ? math.rehype : []),
			...(footnotesOnly ? [rehypeOnlyFootnotes] : []),
		],
		[wantsMath, math, footnotesOnly],
	);
	const footnotes = useMemo(
		() => ({
			footnoteLabel: strings.footnotes,
			footnoteBackLabel: strings.footnoteBack,
		}),
		[strings],
	);
	return (
		<MarkdownTextProvider value={strings}>
			<MermaidLoaderContext.Provider value={loader}>
				<BaseContext.Provider value={base}>
					{doc && !footnotesOnly && <FrontmatterFields fields={doc.fields} />}
					<ReactMarkdown
						remarkPlugins={remarkPlugins}
						rehypePlugins={rehypePlugins}
						remarkRehypeOptions={footnotes}
						components={COMPONENTS}
						skipHtml
					>
						{source}
					</ReactMarkdown>
				</BaseContext.Provider>
			</MermaidLoaderContext.Provider>
		</MarkdownTextProvider>
	);
});
