/**
 * CodeMirror 6 编辑器封装。整个模块经 `React.lazy` 按需加载，不进首屏包；
 * 语言包再按文件扩展名经 `@codemirror/language-data` 懒加载。
 * `value` 变化且与当前文档不同时（重新加载）整体替换文档，这类替换不触发 `onChange`；`Mod-s` 触发 `onSave`。
 * CodeMirror 自带界面（搜索 / 替换面板、跳转行、折叠提示等）的文案经 `EditorState.phrases` 跟随界面语言。
 */
import { indentWithTab } from "@codemirror/commands";
import {
	HighlightStyle,
	LanguageDescription,
	syntaxHighlighting,
} from "@codemirror/language";
import { languages } from "@codemirror/language-data";
import {
	Annotation,
	Compartment,
	EditorState,
	type Extension,
	Prec,
	type StateEffect,
} from "@codemirror/state";
import { EditorView, keymap } from "@codemirror/view";
import { tags } from "@lezer/highlight";
import { basicSetup } from "codemirror";
import type { TFunction } from "i18next";
import { type ReactNode, useEffect, useRef } from "react";
import { useTranslation } from "react-i18next";
import i18n from "../../i18n";
import { copyToClipboard } from "../../lib/clipboard";
import { useContextTarget } from "../../lib/context-menu/registry";
import { anchorOf } from "../../lib/context-menu/selection";
import {
	copyWithToast,
	selectionGroups,
} from "../../lib/context-menu/selection-groups";
import type { ContextRequest, MenuGroup } from "../../lib/context-menu/types";
import { AROUND_MAX } from "../../lib/side-ask";
import { TEXT_SCALE, useTheme } from "../../state/theme";
import { showToast } from "../../state/toasts";
import { languageFromPath } from "../../tool-render/util";
import type { MenuItem } from "../ui/primitives";

export interface CodeEditorProps {
	value: string;
	/** 用于按扩展名选择语言；也作为无障碍名称 */
	path: string;
	readOnly?: boolean;
	onChange?(value: string): void;
	onSave?(): void;
	/** 选中第 `line` 行（从 1 起，超出时取末行）并滚到视野中间；`n` 变化即再跳一次 */
	jumpTo?: { line: number; n: number };
}

/** CodeMirror 内置文案（英文原文）→ `editor.phrases.*` 键。`$` 是 CodeMirror 的参数占位符。 */
export const PHRASE_KEYS = {
	Find: "find",
	Replace: "replace",
	next: "next",
	previous: "previous",
	all: "all",
	"match case": "matchCase",
	regexp: "regexp",
	"by word": "byWord",
	replace: "replaceOne",
	"replace all": "replaceAll",
	close: "close",
	"current match": "currentMatch",
	"on line": "onLine",
	"replaced $ matches": "replacedMatches",
	"replaced match on line $": "replacedMatchOnLine",
	"Go to line": "goToLine",
	go: "go",
	"Folded lines": "foldedLines",
	"Unfolded lines": "unfoldedLines",
	to: "to",
	"folded code": "foldedCode",
	unfold: "unfold",
	"Fold line": "foldLine",
	"Unfold line": "unfoldLine",
	"Control character": "controlCharacter",
	Completions: "completions",
	Diagnostics: "diagnostics",
	"No diagnostics": "noDiagnostics",
	"Selection deleted": "selectionDeleted",
} as const;

function phrasesFor(t: TFunction): Extension {
	const out: Record<string, string> = {};
	for (const [phrase, key] of Object.entries(PHRASE_KEYS))
		out[phrase] = t(`editor.phrases.${key}`);
	return EditorState.phrases.of(out);
}

/** 由外部 `value` 引起的整体替换（不是用户编辑）。 */
const external = Annotation.define<boolean>();

// 只引原始令牌变量（--r-* / --mono / --sans / --sh-*），Tailwind 的 inline 主题变量不保证输出到 :root
const FIELD = {
	border: "1px solid var(--line)",
	borderRadius: "var(--r-md)",
	fontFamily: "var(--sans)",
};

const theme = EditorView.theme({
	"&": {
		height: "100%",
		backgroundColor: "var(--inset)",
		color: "var(--text)",
	},
	".cm-scroller": { fontFamily: "var(--mono)", lineHeight: "1.55" },
	".cm-content": { caretColor: "var(--brand)" },
	".cm-gutters": {
		backgroundColor: "var(--raised)",
		color: "var(--text-faint)",
		borderRight: "1px solid var(--line)",
	},
	".cm-activeLine, .cm-activeLineGutter": { backgroundColor: "var(--hover)" },
	"&.cm-focused": { outline: "none" },
	"&.cm-focused .cm-cursor": { borderLeftColor: "var(--brand)" },
	"&.cm-focused > .cm-scroller > .cm-selectionLayer .cm-selectionBackground, .cm-selectionBackground, .cm-content ::selection":
		{ backgroundColor: "color-mix(in oklab, var(--brand) 22%, transparent)" },
	".cm-searchMatch": {
		backgroundColor: "color-mix(in oklab, var(--caution) 28%, transparent)",
		outline: "none",
		borderRadius: "var(--r-xs)",
	},
	".cm-searchMatch.cm-searchMatch-selected": {
		backgroundColor: "color-mix(in oklab, var(--caution) 55%, transparent)",
	},
	".cm-selectionMatch": {
		backgroundColor: "color-mix(in oklab, var(--brand) 12%, transparent)",
	},
	".cm-foldPlaceholder": {
		backgroundColor: "var(--raised)",
		border: "1px solid var(--line)",
		borderRadius: "var(--r-xs)",
		color: "var(--text-muted)",
	},
	".cm-panels": {
		backgroundColor: "var(--panel)",
		color: "var(--text)",
		fontFamily: "var(--sans)",
	},
	".cm-panels.cm-panels-top": { borderBottom: "1px solid var(--line)" },
	".cm-panels.cm-panels-bottom": { borderTop: "1px solid var(--line)" },
	".cm-panel.cm-search": { padding: "6px 28px 6px 8px" },
	".cm-panel.cm-search label": { color: "var(--text-muted)" },
	".cm-textfield": {
		...FIELD,
		backgroundColor: "var(--inset)",
		color: "var(--text)",
		padding: "3px 8px",
	},
	".cm-textfield:focus-visible": {
		outline: "2px solid var(--ring)",
		outlineOffset: "0",
	},
	".cm-button": {
		...FIELD,
		backgroundImage: "none",
		backgroundColor: "var(--panel)",
		color: "var(--text)",
		padding: "3px 10px",
		boxShadow: "var(--sh-xs)",
	},
	".cm-button:hover": { backgroundColor: "var(--hover)" },
	".cm-button:active": {
		backgroundImage: "none",
		backgroundColor: "var(--active)",
	},
	".cm-tooltip": {
		backgroundColor: "var(--panel)",
		color: "var(--text)",
		border: "1px solid var(--line)",
		borderRadius: "var(--r-md)",
		boxShadow: "var(--sh-lg)",
		overflow: "hidden",
	},
	".cm-tooltip-autocomplete > ul": { fontFamily: "var(--mono)" },
	".cm-tooltip-autocomplete > ul > li[aria-selected]": {
		backgroundColor: "var(--active)",
		color: "var(--text)",
	},
});

/** 字号乘文字大小设置的系数；单独成一个扩展，设置变化时重配它，CodeMirror 随之重新测量行高。 */
const sizeTheme = (scale: number): Extension =>
	EditorView.theme({
		"&": { fontSize: `${12.5 * scale}px` },
		".cm-panel.cm-search label, .cm-textfield, .cm-button": {
			fontSize: `${12 * scale}px`,
		},
	});

/** 语法配色走 `--syn-*` 令牌,随明暗主题切换;覆盖 basicSetup 自带的 fallback 配色。 */
const highlight = HighlightStyle.define([
	{
		tag: [
			tags.keyword,
			tags.operatorKeyword,
			tags.modifier,
			tags.controlKeyword,
		],
		color: "var(--syn-keyword)",
	},
	{
		tag: [tags.string, tags.special(tags.string), tags.regexp, tags.inserted],
		color: "var(--syn-string)",
	},
	{
		tag: [tags.number, tags.bool, tags.null, tags.atom],
		color: "var(--syn-number)",
	},
	{
		tag: [
			tags.function(tags.variableName),
			tags.function(tags.propertyName),
			tags.definition(tags.function(tags.variableName)),
			tags.heading,
		],
		color: "var(--syn-title)",
	},
	{
		tag: [tags.typeName, tags.className, tags.namespace, tags.tagName],
		color: "var(--syn-type)",
	},
	{ tag: [tags.attributeName, tags.propertyName], color: "var(--syn-type)" },
	{
		tag: [tags.comment, tags.meta],
		color: "var(--text-faint)",
		fontStyle: "italic",
	},
	{ tag: tags.deleted, color: "var(--bad)" },
	{ tag: tags.invalid, color: "var(--bad)" },
	{ tag: tags.link, textDecoration: "underline" },
	{ tag: tags.strong, fontWeight: "600" },
	{ tag: tags.emphasis, fontStyle: "italic" },
]);

/** 重配会改变行高或重建视图的扩展，视野最上面那一行留在原处。 */
function keepScroll(v: EditorView, effects: StateEffect<unknown>): void {
	const at = v.scrollSnapshot();
	v.dispatch({ effects });
	v.dispatch({ effects: at });
}

export default function CodeEditor({
	value,
	path,
	readOnly = false,
	onChange,
	onSave,
	jumpTo,
}: CodeEditorProps): ReactNode {
	const host = useRef<HTMLDivElement>(null);
	const view = useRef<EditorView | null>(null);
	const language = useRef(new Compartment());
	const editable = useRef(new Compartment());
	const phrases = useRef(new Compartment());
	const size = useRef(new Compartment());
	const scale = useTheme((s) => TEXT_SCALE[s.textScale]);
	const { t, i18n } = useTranslation();
	// 回调经 ref 读取，避免重建编辑器
	const handlers = useRef({ onChange, onSave });
	handlers.current = { onChange, onSave };

	// biome-ignore lint/correctness/useExhaustiveDependencies: 编辑器只在挂载时创建；value / readOnly / path / 字号由下面的副作用同步
	useEffect(() => {
		const parent = host.current;
		if (!parent) return;
		const v = new EditorView({
			parent,
			state: EditorState.create({
				doc: value,
				extensions: [
					Prec.highest(
						keymap.of([
							{
								key: "Mod-s",
								preventDefault: true,
								run: () => {
									handlers.current.onSave?.();
									return true;
								},
							},
						]),
					),
					phrases.current.of(phrasesFor(t)),
					basicSetup,
					keymap.of([indentWithTab]),
					theme,
					size.current.of(sizeTheme(scale)),
					syntaxHighlighting(highlight),
					EditorView.lineWrapping,
					language.current.of([]),
					editable.current.of([
						EditorState.readOnly.of(readOnly),
						EditorView.editable.of(!readOnly),
					]),
					EditorView.contentAttributes.of({ "aria-label": path }),
					EditorView.updateListener.of((u) => {
						if (
							u.docChanged &&
							!u.transactions.some((tr) => tr.annotation(external))
						) {
							const next = u.state.doc.toString();
							lastEmitted.current = next;
							handlers.current.onChange?.(next);
						}
					}),
				],
			}),
		});
		view.current = v;
		return () => {
			v.destroy();
			view.current = null;
		};
	}, []);

	const appliedLanguage = useRef(i18n.language);
	const appliedScale = useRef(scale);
	useEffect(() => {
		if (appliedScale.current === scale) return;
		appliedScale.current = scale;
		if (view.current)
			keepScroll(view.current, size.current.reconfigure(sizeTheme(scale)));
	}, [scale]);

	const lastEmitted = useRef<string | null>(null);

	useEffect(() => {
		const v = view.current;
		if (!v) return;
		// 本次 value 正是编辑器自身刚刚 emit 出去的文本，跳过第二次 doc.toString() 与兆级字符串对比
		if (lastEmitted.current === value) return;
		lastEmitted.current = null;
		const cur = v.state.doc.toString();
		if (cur !== value)
			v.dispatch({
				changes: { from: 0, to: cur.length, insert: value },
				annotations: external.of(true),
			});
	}, [value]);

	// 跳行放在 value 同步之后：先有内容再定位
	// biome-ignore lint/correctness/useExhaustiveDependencies: 只在新的跳转请求时定位
	useEffect(() => {
		const v = view.current;
		if (!v || !jumpTo) return;
		const doc = v.state.doc;
		const line = doc.line(Math.min(Math.max(1, jumpTo.line), doc.lines));
		v.dispatch({
			selection: { anchor: line.from, head: line.to },
			effects: EditorView.scrollIntoView(line.from, { y: "center" }),
		});
	}, [jumpTo?.n]);

	// 界面语言切换：重新配置内置文案（已打开的搜索面板随之更新）。文案一变 CodeMirror 就重建整个视图，滚动位置和还没执行的
	// 滚动目标都会丢：挂载时文案已是当前语言，不重配，否则首次打开的跳行停在第 1 行
	// biome-ignore lint/correctness/useExhaustiveDependencies: t 随 language 变化
	useEffect(() => {
		const v = view.current;
		if (!v || appliedLanguage.current === i18n.language) return;
		appliedLanguage.current = i18n.language;
		keepScroll(v, phrases.current.reconfigure(phrasesFor(t)));
	}, [i18n.language]);

	useEffect(() => {
		view.current?.dispatch({
			effects: editable.current.reconfigure([
				EditorState.readOnly.of(readOnly),
				EditorView.editable.of(!readOnly),
			]),
		});
	}, [readOnly]);

	useEffect(() => {
		let cancelled = false;
		const desc = LanguageDescription.matchFilename(languages, path);
		view.current?.dispatch({ effects: language.current.reconfigure([]) });
		if (!desc) return;
		void desc.load().then(
			(support) => {
				if (!cancelled)
					view.current?.dispatch({
						effects: language.current.reconfigure(support),
					});
			},
			() => {
				// 语言包加载失败时保持纯文本
			},
		);
		return () => {
			cancelled = true;
		};
	}, [path]);

	const ctxRef = useContextTarget<HTMLDivElement>({
		// 编辑器里的选区由 items 按 CodeMirror 的选择处理，不让外层按 DOM 选区再出一份
		selection: () => null,
		items: (req) => editorMenu(req, view.current, path, readOnly),
	});

	return (
		<div
			ref={(el) => {
				host.current = el;
				ctxRef(el);
			}}
			data-testid="code-editor"
			className="focus-inset h-full min-h-0 overflow-hidden"
		/>
	);
}

/** 编辑器的上下文菜单：有选区时给选区组（AI 动作、引用到输入框、复制…）与编辑组；没有选区放行原生菜单（保住粘贴）。 */
function editorMenu(
	req: ContextRequest,
	v: EditorView | null,
	path: string,
	readOnly: boolean,
): MenuGroup[] | null {
	const main = v?.state.selection.main;
	if (!v || !main || main.empty) return null;
	const { state } = v;
	const text = state.sliceDoc(main.from, main.to);
	const startLine = state.doc.lineAt(main.from).number;
	const endLine = state.doc.lineAt(main.to).number;
	const location = `${path}:${startLine}-${endLine}`;
	const lang = languageFromPath(path) ?? "";
	const a = v.coordsAtPos(main.from);
	const b = v.coordsAtPos(main.to);
	const edit: MenuItem[] = [];
	if (!readOnly)
		edit.push({
			key: "cut",
			icon: "edit",
			label: i18n.t("contextMenu.cut"),
			onSelect: () =>
				void copyToClipboard(text).then((ok) => {
					if (ok) v.dispatch(v.state.replaceSelection(""));
					else
						showToast({ text: i18n.t("contextMenu.copyFailed"), tone: "err" });
				}),
		});
	if (!readOnly && navigator.clipboard?.readText)
		edit.push({
			key: "paste",
			icon: "clipboard",
			label: i18n.t("contextMenu.paste"),
			onSelect: () =>
				void navigator.clipboard.readText().then(
					(pasted) => v.dispatch(v.state.replaceSelection(pasted)),
					() => {
						// 读剪贴板被拒：静默
					},
				),
		});
	edit.push({
		key: "copyLocation",
		icon: "locate",
		label: i18n.t("contextMenu.copyLocation"),
		onSelect: () => void copyWithToast(location),
	});
	return [
		...selectionGroups({
			threadId: req.askThreadId,
			text,
			// 信封里的 <before> / <after> 只收单行文字：压掉换行
			before: state
				.sliceDoc(Math.max(0, main.from - AROUND_MAX), main.from)
				.replace(/\s+/g, " "),
			after: state.sliceDoc(main.to, main.to + AROUND_MAX).replace(/\s+/g, " "),
			source: { kind: "file", path, startLine, endLine },
			anchor:
				a && b
					? { left: a.left, top: a.top, right: b.right, bottom: b.bottom }
					: anchorOf(null, req.x, req.y),
			insert: () => `\`${location}\`\n\`\`\`${lang}\n${text}\n\`\`\``,
		}),
		{ key: "edit", items: edit },
	];
}
