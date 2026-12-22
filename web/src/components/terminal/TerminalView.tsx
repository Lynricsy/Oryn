/**
 * 单个终端的 xterm 视图：把模块级会话里的 xterm 挂进容器；容器变化（`ResizeObserver`，防抖 100ms）与
 * `visualViewport` 变化时重新 fit，属主窗口据此发 `terminal_resize`；标签激活时认领尺寸并聚焦。
 * 非属主窗口按属主的尺寸显示，容器可滚动。等宽 webfont 到位或文字大小设置变化后重新测量并 fit；主题切换时重取配色。
 * 右键菜单：xterm 里有选区时给选区组（解释、引用到输入框、复制…），另有粘贴 / 全选 / 清屏；
 * 程序开了鼠标上报时右键交给程序。触屏长按留给 xterm 自己（不打 `data-ctx-touch`）。
 * 用户发起的粘贴一律经 `confirmPaste`；焦点在终端（含搜索条）时登记「终端搜索」动作。
 * 选区菜单里的「在项目里搜索」与输出里的「路径:行」链接都带上当前位置，看完源码可以回到原来的日志行；
 * 切走标签再回来也停在原处（见 `lib/term-view`）。
 */
import { type ReactNode, useEffect, useRef, useState } from "react";
import i18n from "../../i18n";
import { useRegisterActions } from "../../lib/actions";
import { useContextTarget } from "../../lib/context-menu/registry";
import { anchorOf } from "../../lib/context-menu/selection";
import { selectionGroups } from "../../lib/context-menu/selection-groups";
import type { MenuGroup } from "../../lib/context-menu/types";
import { host } from "../../lib/host";
import { THEME_EVENT } from "../../lib/theme-event";
import {
	contentSearchStore,
	openContentSearch,
} from "../../state/content-search";
import { terminalHub } from "../../state/terminals";
import { themeStore } from "../../state/theme";
import { uiStore } from "../../state/ui";
import type { MenuItem } from "../ui/primitives";
import { confirmPaste, pasteIntoTerminal, pasteTarget } from "./paste";
import { createPathResolver } from "./path-links";
import { TerminalSearch } from "./TerminalSearch";

const FIT_DEBOUNCE_MS = 100;
/** 与 main.tsx 预加载的字体一致。 */
const MONO_FONT = '13px "JetBrains Mono Variable"';

export function TerminalView({
	threadId,
	terminalId,
	autoFocus,
}: {
	threadId: string;
	terminalId: string;
	autoFocus: boolean;
}): ReactNode {
	const ref = useRef<HTMLDivElement | null>(null);
	const wrapRef = useRef<HTMLDivElement>(null);
	const [focused, setFocused] = useState(false);
	// 焦点在终端或搜索条里才登记终端动作
	useEffect(() => {
		const wrap = wrapRef.current;
		if (!wrap) return;
		const onIn = () => setFocused(true);
		const onOut = (e: FocusEvent) => {
			if (!wrap.contains(e.relatedTarget as Node | null)) setFocused(false);
		};
		wrap.addEventListener("focusin", onIn);
		wrap.addEventListener("focusout", onOut);
		return () => {
			wrap.removeEventListener("focusin", onIn);
			wrap.removeEventListener("focusout", onOut);
		};
	}, []);
	/** 搜索条呼出次数（0 = 关闭）；再次呼出时递增以重新聚焦输入框。 */
	const [searchSeq, setSearchSeq] = useState(0);
	const term = terminalHub.session(threadId, terminalId)?.term;
	useRegisterActions({
		terminalSearch:
			focused && term?.search ? () => setSearchSeq((n) => n + 1) : undefined,
	});

	useEffect(() => {
		const el = ref.current;
		const session = terminalHub.ensure(threadId, terminalId);
		const term = session?.term;
		if (!el || !session || !term) return;
		term.mount?.(el);
		term.setPasteHandler?.((text) => {
			const target = pasteTarget(threadId, terminalId);
			if (target) void confirmPaste(text, target);
		});
		term.setPathLinks?.({
			resolve: createPathResolver(
				threadId,
				() =>
					terminalHub.store(threadId).getState().terminals[terminalId]?.info
						.cwd,
			),
			open: (path, line) => {
				const view = term.captureView?.(true) ?? null;
				if (view) terminalHub.keepView(threadId, terminalId, view);
				uiStore.getState().openFile(threadId, path, line, {
					terminal: { id: terminalId, view },
				});
			},
		});
		// 会话在视图卸载期间可能错过主题或文字大小的切换：挂载时先对齐一次
		term.retheme?.();
		term.rescale?.();
		const kept = terminalHub.keptView(threadId, terminalId);
		if (kept) term.restoreView?.(kept);
		const refit = () => {
			const size = term.propose?.();
			if (size) terminalHub.fitted(threadId, terminalId, size);
		};
		session.refit = refit;
		// 标签激活：成为属主并按本窗口尺寸显示
		terminalHub.claimSize(threadId, terminalId);
		if (autoFocus) term.focus?.();
		let timer: ReturnType<typeof setTimeout> | undefined;
		const schedule = () => {
			clearTimeout(timer);
			timer = setTimeout(refit, FIT_DEBOUNCE_MS);
		};
		const ro =
			typeof ResizeObserver === "function"
				? new ResizeObserver(schedule)
				: null;
		ro?.observe(el);
		const vv = window.visualViewport;
		vv?.addEventListener("resize", schedule);
		// 等宽字体异步加载：到位后单元格宽度变化，重新测量再 fit
		let disposed = false;
		void document.fonts
			?.load(MONO_FONT)
			.then(() => {
				if (disposed) return;
				term.refont?.();
				schedule();
			})
			.catch(() => {});
		const retheme = () => term.retheme?.();
		window.addEventListener(THEME_EVENT, retheme);
		const unscale = themeStore.subscribe((s, prev) => {
			if (s.textScale === prev.textScale) return;
			term.rescale?.();
			refit();
		});
		// 非属主窗口按属主尺寸显示时 xterm 可能比容器小：点容器空白处也聚焦终端
		const focus = () => term.focus?.();
		el.addEventListener("click", focus);
		return () => {
			disposed = true;
			clearTimeout(timer);
			ro?.disconnect();
			vv?.removeEventListener("resize", schedule);
			window.removeEventListener(THEME_EVENT, retheme);
			unscale();
			el.removeEventListener("click", focus);
			term.setPasteHandler?.(null);
			term.setPathLinks?.(null);
			terminalHub.leaveView(threadId, terminalId);
			if (session.refit === refit) session.refit = null;
		};
	}, [threadId, terminalId, autoFocus]);

	const ctxRef = useContextTarget<HTMLDivElement>({
		// 终端的选区在 xterm 里，不是 DOM 选区：由 items 自己取
		selection: () => null,
		items: (req) => {
			const term = terminalHub.session(threadId, terminalId)?.term;
			if (!term) return null;
			// 终端里的程序开了鼠标上报：右键交给它
			if (term.mouseTracking?.()) return "suppress";
			const text = term.getSelection?.() ?? "";
			const groups: MenuGroup[] = text
				? selectionGroups({
						threadId: req.askThreadId,
						text,
						before: "",
						after: "",
						source: { kind: "terminal" },
						actions:
							contentSearchStore.getState().available === threadId
								? [
										{
											key: "searchProject",
											icon: "search",
											label: i18n.t("terminal.searchProject"),
											onSelect: () =>
												openContentSearch(threadId, {
													text,
													terminal: {
														id: terminalId,
														view: term.captureView?.(true) ?? null,
													},
												}),
										},
									]
								: undefined,
						anchor: anchorOf(null, req.x, req.y),
						insert: () => `\`\`\`\n${text}\n\`\`\``,
					})
				: [];
			const items: MenuItem[] = [];
			// Android WebView 读不了剪贴板：粘贴走按键条的输入行
			if (
				host.platform !== "android" &&
				typeof navigator.clipboard?.readText === "function"
			)
				items.push({
					key: "paste",
					icon: "clipboard",
					label: i18n.t("contextMenu.paste"),
					disabled:
						terminalHub.store(threadId).getState().terminals[terminalId]
							?.status !== "live",
					onSelect: () => void pasteIntoTerminal(threadId, terminalId),
				});
			if (term.selectAll)
				items.push({
					key: "selectAll",
					icon: "textT",
					label: i18n.t("contextMenu.selectAll"),
					onSelect: () => term.selectAll?.(),
				});
			if (term.clear)
				items.push({
					key: "clear",
					icon: "trash",
					label: i18n.t("contextMenu.clearTerminal"),
					onSelect: () => term.clear?.(),
				});
			return [...groups, { key: "terminal", items }];
		},
	});

	return (
		<div ref={wrapRef} className="relative h-full w-full">
			<div
				ref={(el) => {
					ref.current = el;
					ctxRef(el);
				}}
				data-testid="terminal-view"
				data-terminal-id={terminalId}
				className="oryn-term h-full w-full overflow-auto"
			/>
			{searchSeq > 0 && term && (
				<TerminalSearch
					term={term}
					focusSeq={searchSeq}
					onClose={() => setSearchSeq(0)}
				/>
			)}
		</div>
	);
}
