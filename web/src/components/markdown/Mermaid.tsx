/**
 * ```mermaid 图：首次出现时才经 `MermaidLoaderContext` 加载 mermaid（应用里是懒加载分块，文档查看器里是帧内单独的脚本），
 * 配色取自当前令牌，明暗 / 主题色切换（THEME_EVENT）后重渲染；没有加载方式、渲染失败或加载不到时照常显示源码代码块。
 */
import type { Mermaid, MermaidConfig } from "mermaid";
import {
	createContext,
	memo,
	type ReactNode,
	useContext,
	useEffect,
	useLayoutEffect,
	useRef,
	useState,
} from "react";
import { cssColor } from "../../lib/css-color";
import { THEME_EVENT } from "../../lib/theme-event";
import { CodeFrame } from "./CodeFrame";

/**
 * 取 mermaid 的方式：应用是 `import("mermaid")`（Markdown.tsx 提供），查看器从帧根加载打包好的脚本。
 * 缺省不给：单文件的查看器包若引用了 `import("mermaid")` 会把整个 mermaid 内联进去。
 */
export type MermaidLoader = () => Promise<Mermaid>;

export const MermaidLoaderContext = createContext<MermaidLoader | null>(null);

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

export const MermaidBlock = memo(function MermaidBlock({
	code,
}: {
	code: string;
}): ReactNode {
	const load = useContext(MermaidLoaderContext);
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
		else if (load) {
			// 仅换主题时保留旧图直到新图就绪，不在中间闪回源码。
			if (code !== previousCode.current) setSvg(null);
			void load()
				.then(async (mermaid) => {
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
	}, [code, theme, load]);
	if (svg === null) return <CodeFrame code={code} lang="mermaid" />;
	return (
		<div
			className="md-mermaid"
			// biome-ignore lint/security/noDangerouslySetInnerHtml: 只挂载 Mermaid strict 模式清洗过的 SVG
			dangerouslySetInnerHTML={{ __html: svg }}
		/>
	);
});
