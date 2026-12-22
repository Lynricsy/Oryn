/**
 * xterm.js 工厂（计划 M3 2.5）：默认 DOM 渲染器（不装 WebGL / canvas 插件），fit / web-links / unicode11 插件；
 * 主题取界面 CSS 变量；`Ctrl+Shift+C/V` 复制粘贴。只由终端面板模块导入，主包不含 xterm。
 * 粘贴（`Ctrl+Shift+V` 与原生 paste 事件）不直接写入，交给视图设置的粘贴处理（多行确认，见 paste.ts）；
 * 回滚搜索用 search 插件；绑定到终端动作的组合键不交给 PTY，留给动作注册表分发。
 */
import { FitAddon } from "@xterm/addon-fit";
import { SearchAddon } from "@xterm/addon-search";
import { Unicode11Addon } from "@xterm/addon-unicode11";
import { WebLinksAddon } from "@xterm/addon-web-links";
import { type ITheme, Terminal } from "@xterm/xterm";
import "@xterm/xterm/css/xterm.css";
import { isScopedActionKey } from "../../lib/actions";
import { cssColor } from "../../lib/css-color";
import type {
	TermFactory,
	TermHandlers,
	TermLike,
	TermSearchResults,
} from "../../state/terminals";
import { textScaleFactor } from "../../state/theme";
import { confirmPaste } from "./paste";

/** 与 index.css 的 `--mono` 同栈（xterm 不解析 CSS 变量，只能写字面量）。 */
const FONT_FAMILY =
	'"JetBrains Mono Variable", "Symbols Nerd Font Mono", ui-monospace, "SF Mono", Menlo, Consolas, monospace';

/** 主题取当前令牌（明暗 / 主题色切换后经 `retheme` 重取）。滑块透明度与 index.css 的自绘滚动条一致（22% / 36% / 48%）。 */
function theme(): ITheme {
	const bg = cssColor("--inset", "#1e1e1e");
	const fg = cssColor("--text", "#e6e6e6");
	return {
		background: bg,
		foreground: fg,
		cursor: cssColor("--brand", "#e0823d"),
		cursorAccent: bg,
		selectionBackground: `${cssColor("--brand", "#e0823d")}55`,
		scrollbarSliderBackground: `${fg}38`,
		scrollbarSliderHoverBackground: `${fg}5c`,
		scrollbarSliderActiveBackground: `${fg}7a`,
	};
}

/** 两个 `#rrggbb` 按比例混合（搜索高亮须是不透明色，与背景混出浅色块，文字仍可读）。 */
function mix(a: string, b: string, t: number): string {
	const ch = (hex: string, i: number) =>
		Number.parseInt(hex.slice(1 + i * 2, 3 + i * 2), 16);
	return `#${[0, 1, 2]
		.map((i) =>
			Math.round(ch(a, i) * (1 - t) + ch(b, i) * t)
				.toString(16)
				.padStart(2, "0"),
		)
		.join("")}`;
}

function searchDecorations() {
	const bg = cssColor("--inset", "#1e1e1e");
	const warn = cssColor("--warn", "#d4a72c");
	const brand = cssColor("--brand", "#e0823d");
	return {
		matchBackground: mix(bg, warn, 0.35),
		matchOverviewRuler: warn,
		activeMatchBackground: mix(bg, brand, 0.6),
		activeMatchColorOverviewRuler: brand,
	};
}

class XtermTerm implements TermLike {
	private readonly term: Terminal;
	private readonly fit = new FitAddon();
	private readonly finder = new SearchAddon();
	/** 标准文字大小下的字号；实际字号乘文字大小设置的系数（见 rescale）。 */
	private readonly baseFontSize: number;
	private readonly onFocus: () => void;
	private readonly onInput: (data: string) => void;
	private focusBound = false;
	private pasteHandler: ((text: string) => void) | null = null;
	/** 已 write 但 xterm 尚未解析的字符数。 */
	private pending = 0;

	constructor(handlers: TermHandlers) {
		// 仅在真正创建终端时预取等宽字体，避免首屏 / 登录页白白下载 JetBrains Mono
		void document.fonts?.load('13px "JetBrains Mono Variable"');
		const compact = typeof window !== "undefined" && window.innerWidth < 600;
		this.baseFontSize = compact ? 12 : 13;
		this.term = new Terminal({
			scrollback: 5000,
			allowProposedApi: true,
			macOptionIsMeta: true,
			fontSize: this.baseFontSize * textScaleFactor(),
			fontFamily: FONT_FAMILY,
			cols: 100,
			rows: 30,
			theme: theme(),
		});
		this.term.loadAddon(this.fit);
		this.term.loadAddon(new WebLinksAddon());
		this.term.loadAddon(new Unicode11Addon());
		this.term.loadAddon(this.finder);
		this.term.unicode.activeVersion = "11";
		this.term.onData((d) => handlers.onInput(d));
		this.term.onBinary((d) => handlers.onInput(d));
		this.term.attachCustomKeyEventHandler((ev) => {
			if (ev.type !== "keydown") return true;
			// 终端动作（如搜索）的键：xterm 不处理也不拦截，冒泡给动作注册表
			if (isScopedActionKey(ev, "terminal")) return false;
			if (!ev.ctrlKey || !ev.shiftKey) return true;
			const key = ev.key.toLowerCase();
			if (key === "c") {
				const sel = this.term.getSelection();
				if (sel) void navigator.clipboard?.writeText(sel).catch(() => {});
				return false;
			}
			if (key === "v") {
				void navigator.clipboard
					?.readText()
					.then((text) => this.requestPaste(text))
					.catch(() => {});
				return false;
			}
			return true;
		});
		this.onFocus = handlers.onFocus;
		this.onInput = handlers.onInput;
	}

	get cols() {
		return this.term.cols;
	}
	get rows() {
		return this.term.rows;
	}
	write(data: string) {
		this.pending += data.length;
		this.term.write(data, () => {
			this.pending -= data.length;
		});
	}
	reset() {
		// xterm 的 reset 立即生效而写缓冲是异步的：排进写队列，避免积压的旧输出落在复位之后
		this.term.write("", () => this.term.reset());
	}
	backlog() {
		return this.pending;
	}
	resize(cols: number, rows: number) {
		if (cols < 2 || rows < 1) return;
		if (cols === this.term.cols && rows === this.term.rows) return;
		this.term.resize(cols, rows);
	}
	dispose() {
		this.term.dispose();
	}
	paste(text: string) {
		if (text) this.term.paste(text);
	}
	/** 用户发起的粘贴：交给视图设置的处理（带终端名）；没设时同样走 `confirmPaste`，绝不绕过确认直写。 */
	private requestPaste(text: string) {
		if (!text) return;
		if (this.pasteHandler) this.pasteHandler(text);
		else
			void confirmPaste(text, {
				name: "",
				bracketed: () => this.bracketedPaste(),
				paste: (t) => this.paste(t),
				enter: () => this.onInput("\r"),
			});
	}
	setPasteHandler(handler: ((text: string) => void) | null) {
		this.pasteHandler = handler;
	}
	bracketedPaste() {
		return this.term.modes.bracketedPasteMode;
	}
	search(query: string, dir: "next" | "prev", incremental = false) {
		if (!query) {
			this.finder.clearDecorations();
			return;
		}
		const opts = { incremental, decorations: searchDecorations() };
		if (dir === "prev") this.finder.findPrevious(query, opts);
		else this.finder.findNext(query, opts);
	}
	clearSearch() {
		this.finder.clearDecorations();
		this.term.clearSelection();
	}
	onSearchResults(cb: (r: TermSearchResults) => void) {
		const sub = this.finder.onDidChangeResults((r) =>
			cb({ index: r.resultIndex, count: r.resultCount }),
		);
		return () => sub.dispose();
	}
	focus() {
		this.term.focus();
	}
	mount(el: HTMLElement) {
		const node = this.term.element;
		if (node) {
			if (node.parentElement !== el) el.appendChild(node);
		} else this.term.open(el);
		if (!this.focusBound && this.term.textarea && this.term.element) {
			this.focusBound = true;
			this.term.textarea.addEventListener("focus", () => this.onFocus());
			// 原生粘贴（⌘V、中键等）在捕获阶段截下，xterm 自己的 paste 监听收不到
			this.term.element.addEventListener(
				"paste",
				(ev) => {
					ev.preventDefault();
					ev.stopPropagation();
					this.requestPaste(ev.clipboardData?.getData("text/plain") ?? "");
				},
				true,
			);
		}
	}
	refont() {
		// 字体异步到位后单元格宽度会变：先换成别的字体再换回，强制 xterm 重新测量
		const family = this.term.options.fontFamily ?? FONT_FAMILY;
		this.term.options.fontFamily = "monospace";
		this.term.options.fontFamily = family;
	}
	retheme() {
		this.term.options.theme = theme();
	}
	rescale() {
		this.term.options.fontSize = this.baseFontSize * textScaleFactor();
	}
	getSelection() {
		return this.term.getSelection();
	}
	selectAll() {
		this.term.selectAll();
	}
	clear() {
		this.term.clear();
	}
	mouseTracking() {
		return this.term.modes.mouseTrackingMode !== "none";
	}
	propose() {
		if (!this.term.element?.parentElement) return undefined;
		const d = this.fit.proposeDimensions();
		if (!d || !Number.isFinite(d.cols) || !Number.isFinite(d.rows))
			return undefined;
		const cols = Math.max(2, Math.floor(d.cols));
		const rows = Math.max(1, Math.floor(d.rows));
		return { cols, rows };
	}
	text() {
		const buf = this.term.buffer.active;
		const lines: string[] = [];
		for (let i = 0; i < buf.length; i++) {
			const line = buf.getLine(i);
			if (!line) continue;
			const s = line.translateToString(true);
			if (line.isWrapped && lines.length > 0) lines[lines.length - 1] += s;
			else lines.push(s);
		}
		while (lines.length > 0 && lines[lines.length - 1] === "") lines.pop();
		return lines.join("\n");
	}
}

export const createXterm: TermFactory = (handlers) => new XtermTerm(handlers);
