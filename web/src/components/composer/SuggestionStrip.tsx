/**
 * 输入框上方的候选小条（M47）：常用语（主人置顶）+ 最多 2 个习惯，单行、放不下时横向滑动。
 * 点一下把文字填进输入框（不发送）；键盘：Tab 进入小条（一个 Tab 位），←/→、Home/End 在候选间移动，Enter / 空格填入，
 * Esc 回到输入框。条目由 `lib/composer-suggestions` 的 `stripItems` 算好。
 */
import { type ReactNode, type RefObject, useRef, useState } from "react";
import { useTranslation } from "react-i18next";
import type { StripItem } from "../../lib/composer-suggestions";

export function SuggestionStrip({
	items,
	onPick,
	inputRef,
	className = "px-3 pt-3",
}: {
	items: readonly StripItem[];
	onPick: (item: StripItem) => void;
	/** Esc 时把焦点还给它 */
	inputRef: RefObject<HTMLTextAreaElement | null>;
	/** 外层内边距（线程输入坞与首页托盘各自对齐文字线） */
	className?: string;
}): ReactNode {
	const { t } = useTranslation();
	const [focus, setFocus] = useState(0);
	const listRef = useRef<HTMLDivElement>(null);
	if (items.length === 0) return null;
	const current = Math.min(focus, items.length - 1);
	const moveTo = (i: number) => {
		const next = (i + items.length) % items.length;
		setFocus(next);
		listRef.current
			?.querySelectorAll<HTMLButtonElement>("button")
			[next]?.focus({ preventScroll: false });
	};
	return (
		<div className={className} data-composer-aside="">
			<div
				ref={listRef}
				role="toolbar"
				aria-label={t("composer.suggestions.label")}
				aria-orientation="horizontal"
				data-testid="composer-suggestions"
				className="focus-inset flex min-w-0 items-center gap-1.5 overflow-x-auto [scrollbar-width:none] [&::-webkit-scrollbar]:hidden"
				// 普通鼠标只有竖向滚轮
				onWheel={(e) => {
					if (!e.shiftKey) e.currentTarget.scrollLeft += e.deltaY;
				}}
				onKeyDown={(e) => {
					const keys: Record<string, number> = {
						ArrowRight: current + 1,
						ArrowLeft: current - 1,
						Home: 0,
						End: items.length - 1,
					};
					const to = keys[e.key];
					if (to !== undefined) {
						e.preventDefault();
						moveTo(to);
						return;
					}
					if (e.key === "Escape") {
						e.preventDefault();
						inputRef.current?.focus({ preventScroll: true });
					}
				}}
			>
				{items.map((it, i) => (
					<button
						key={`${it.kind}:${it.text}`}
						type="button"
						tabIndex={i === current ? 0 : -1}
						title={it.text}
						data-kind={it.kind}
						aria-label={t(`composer.suggestions.${it.kind}`, { text: it.text })}
						className="inline-flex h-7 max-w-64 shrink-0 items-center rounded-full border border-border bg-panel px-3 text-muted text-xs transition-colors duration-150 hover:border-border-strong hover:text-fg"
						// 不抢输入框焦点（指针点选后焦点直接回输入框）
						onMouseDown={(e) => e.preventDefault()}
						onFocus={() => setFocus(i)}
						onClick={() => onPick(it)}
					>
						<span className="truncate">{it.text}</span>
					</button>
				))}
			</div>
		</div>
	);
}
