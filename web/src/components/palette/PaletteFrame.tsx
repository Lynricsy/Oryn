/**
 * 命令面板的外壳：遮罩、玻璃面板、搜索框（组合框）、结果列表框与底部键位提示。命令面板与文件模式（快速打开）共用。
 * 模态：背景 inert、Tab 圈在面板里；打开即聚焦输入框。卸载时先撤掉背景 inert，再按关闭方式还原焦点
 * （见 palette-state；元素已不在文档里时不还原）。
 */
import {
	type KeyboardEvent,
	type ReactNode,
	type Ref,
	useLayoutEffect,
	useRef,
} from "react";
import { createPortal } from "react-dom";
import { useTranslation } from "react-i18next";
import { isImeKeyEvent } from "../../lib/ime";
import { pushModal, trapTab } from "../../lib/modal";
import { splitHighlights, type TextRange } from "../../lib/palette-match";
import { useBreakpoint } from "../../lib/viewport";
import { useChromeSides } from "../layout/WindowControls";
import { Icon, type IconName } from "../ui/icons";
import { IconButton, Kbd } from "../ui/primitives";
import { closePalette, paletteStore } from "./palette-state";

export function Highlighted({
	text,
	ranges,
}: {
	text: string;
	ranges?: readonly TextRange[];
}): ReactNode {
	if (!ranges?.length) return text;
	return splitHighlights(text, ranges).map((p, i) =>
		p.hit ? (
			// biome-ignore lint/suspicious/noArrayIndexKey: 片段按位置切出，顺序固定
			<mark key={i} className="bg-transparent font-semibold text-fg">
				{p.text}
			</mark>
		) : (
			p.text
		),
	);
}

export function PaletteFrame({
	title,
	placeholder,
	icon = "search",
	query,
	maxLength,
	onQuery,
	onKeyDown,
	inputRef,
	listRef,
	listId,
	activeId,
	escHint,
	besideWidth = 0,
	children,
}: {
	title: string;
	placeholder: string;
	icon?: IconName;
	query: string;
	maxLength: number;
	onQuery: (q: string) => void;
	/** 输入法组字期间（含 Safari 在 compositionend 之后补发的 229）与 Tab 已处理，不会传来 */
	onKeyDown: (e: KeyboardEvent<HTMLInputElement>) => void;
	inputRef: Ref<HTMLInputElement>;
	listRef: Ref<HTMLDivElement>;
	listId: string;
	activeId?: string;
	/** 底部 Esc 的说明 */
	escHint: string;
	/** 右侧要让出来看清的宽度（px，文件模式的右栏预览）：面板在其余部分居中，遮罩不模糊 */
	besideWidth?: number;
	children: ReactNode;
}): ReactNode {
	const { t } = useTranslation();
	const compact = useBreakpoint() === "compact";
	// 桌面 App 的窄窗口：面板排在窗口按钮那一行下面
	const chrome = useChromeSides();
	const below = compact && (chrome.left ?? chrome.right) !== null;
	const hostRef = useRef<HTMLDivElement>(null);
	const panelRef = useRef<HTMLDivElement>(null);
	useLayoutEffect(() => {
		const hostEl = hostRef.current;
		if (!hostEl) return;
		const release = pushModal(hostEl);
		hostEl.querySelector("input")?.focus();
		return () => {
			release();
			const opener = paletteStore.getState().opener;
			if (opener?.isConnected) opener.focus();
		};
	}, []);
	return createPortal(
		<div
			ref={hostRef}
			className={`fixed inset-0 z-50 flex items-start justify-center px-2 sm:px-4 sm:pt-[12dvh] ${below ? "pt-13" : "pt-[max(0.5rem,var(--safe-top))]"}`}
			style={besideWidth ? { paddingRight: besideWidth + 16 } : undefined}
		>
			<button
				type="button"
				tabIndex={-1}
				aria-label={t("common.close")}
				className={`absolute inset-0 ${besideWidth ? "" : "bg-scrim backdrop-blur-[3px]"}`}
				onClick={() => closePalette()}
			/>
			<div
				ref={panelRef}
				role="dialog"
				aria-modal="true"
				data-leave-free=""
				aria-label={title}
				className={`pop-in relative flex w-full max-w-xl flex-col overflow-hidden rounded-xl bg-panel shadow-xl ring-1 ring-[var(--glass-line)] sm:max-h-[min(36rem,76dvh)] ${below ? "max-h-[min(36rem,calc(100dvh-3.75rem))]" : "max-h-[min(36rem,calc(100dvh-1rem))]"}`}
			>
				<div className="flex h-14 shrink-0 items-center gap-3 border-border border-b pr-3 pl-5">
					<Icon name={icon} size={16} className="shrink-0 text-faint" />
					<input
						ref={inputRef}
						value={query}
						onChange={(e) => onQuery(e.target.value)}
						onKeyDown={(e) => {
							if (isImeKeyEvent(e.nativeEvent)) return;
							if (e.key !== "Tab") onKeyDown(e);
							else if (panelRef.current) trapTab(e, panelRef.current);
						}}
						maxLength={maxLength}
						placeholder={placeholder}
						role="combobox"
						aria-expanded="true"
						aria-controls={listId}
						aria-activedescendant={activeId}
						aria-autocomplete="list"
						autoComplete="off"
						autoCapitalize="off"
						spellCheck={false}
						enterKeyHint="go"
						// 16px：iOS 不因聚焦放大页面
						className="h-full min-w-0 flex-1 bg-transparent text-base text-fg outline-none placeholder:text-faint focus-visible:outline-none"
					/>
					{compact ? (
						<IconButton
							icon="close"
							box="sm"
							label={t("common.close")}
							className="rounded-full! bg-inset"
							onClick={() => closePalette()}
						/>
					) : (
						<Kbd>Esc</Kbd>
					)}
				</div>
				<div
					ref={listRef}
					id={listId}
					role="listbox"
					aria-label={title}
					className="min-h-0 flex-1 scroll-py-2 overflow-y-auto overscroll-contain p-2"
				>
					{children}
				</div>
				{!compact && (
					<div className="flex h-9 shrink-0 items-center gap-4 border-border border-t px-5 text-faint text-xs">
						<span className="flex items-center gap-1.5">
							<Kbd>↑↓</Kbd>
							{t("palette.hints.navigate")}
						</span>
						<span className="flex items-center gap-1.5">
							<Kbd>↵</Kbd>
							{t("palette.hints.open")}
						</span>
						<span className="flex items-center gap-1.5">
							<Kbd>Esc</Kbd>
							{escHint}
						</span>
					</div>
				)}
			</div>
		</div>,
		document.body,
	);
}
