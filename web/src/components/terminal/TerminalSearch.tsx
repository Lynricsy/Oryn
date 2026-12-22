/**
 * 终端回滚搜索条：输入即增量查找，Enter / Shift+Enter 下一个 / 上一个，显示匹配计数；
 * Esc 或关闭按钮收起并把焦点还给终端。只搜 xterm 当前缓存的回滚（最多 5000 行）。
 * 带 `data-terminal-scope`：焦点在搜索框里时终端动作（再按搜索键）仍然生效。
 */
import { type ReactNode, useEffect, useRef, useState } from "react";
import { useTranslation } from "react-i18next";
import { isImeKeyEvent } from "../../lib/ime";
import type { TermLike, TermSearchResults } from "../../state/terminals";
import { Icon } from "../ui/icons";

const ICON_BUTTON =
	"inline-flex h-6 w-6 shrink-0 items-center justify-center rounded-md text-muted hover:bg-hover hover:text-fg disabled:opacity-40";

export function TerminalSearch({
	term,
	focusSeq,
	onClose,
}: {
	term: TermLike;
	/** 每次（再次）呼出时递增：聚焦并全选输入框。 */
	focusSeq: number;
	onClose: () => void;
}): ReactNode {
	const { t } = useTranslation();
	const input = useRef<HTMLInputElement>(null);
	const [query, setQuery] = useState("");
	const [results, setResults] = useState<TermSearchResults | null>(null);

	useEffect(() => term.onSearchResults?.(setResults), [term]);
	useEffect(() => () => term.clearSearch?.(), [term]);
	// biome-ignore lint/correctness/useExhaustiveDependencies: focusSeq 是重新聚焦的信号
	useEffect(() => {
		input.current?.focus();
		input.current?.select();
	}, [focusSeq]);

	const find = (dir: "next" | "prev", incremental = false) =>
		term.search?.(query, dir, incremental);
	const close = () => {
		onClose();
		term.focus?.();
	};

	let count = "";
	if (query && results) {
		count =
			results.count === 0
				? t("terminal.search.none")
				: results.index < 0
					? t("terminal.search.many", { count: results.count })
					: t("terminal.search.count", {
							index: results.index + 1,
							count: results.count,
						});
	}

	return (
		<div
			data-terminal-scope
			data-testid="terminal-search"
			className="absolute top-2 right-4 z-10 w-[min(22rem,calc(100%-2rem))] rounded-lg border border-border bg-panel px-2 py-1.5 shadow-lg"
		>
			<div className="flex items-center gap-1">
				<Icon name="search" size={13} className="shrink-0 text-faint" />
				<input
					ref={input}
					value={query}
					aria-label={t("terminal.search.placeholder")}
					placeholder={t("terminal.search.placeholder")}
					spellCheck={false}
					className="min-w-0 flex-1 bg-transparent px-1 text-fg text-sm outline-none"
					onChange={(e) => {
						const q = e.target.value;
						setQuery(q);
						if (!q) setResults(null);
						term.search?.(q, "next", true);
					}}
					onKeyDown={(e) => {
						if (isImeKeyEvent(e.nativeEvent)) return;
						if (e.key === "Escape") {
							e.preventDefault();
							e.stopPropagation();
							close();
						} else if (e.key === "Enter") {
							e.preventDefault();
							find(e.shiftKey ? "prev" : "next");
						}
					}}
				/>
				<span
					data-testid="terminal-search-count"
					aria-live="polite"
					className="shrink-0 text-faint text-xs tabular-nums"
				>
					{count}
				</span>
				<button
					type="button"
					className={ICON_BUTTON}
					aria-label={t("terminal.search.prev")}
					title={t("terminal.search.prev")}
					disabled={!query}
					onClick={() => find("prev")}
				>
					<Icon name="chevronUp" size={14} />
				</button>
				<button
					type="button"
					className={ICON_BUTTON}
					aria-label={t("terminal.search.next")}
					title={t("terminal.search.next")}
					disabled={!query}
					onClick={() => find("next")}
				>
					<Icon name="chevronDown" size={14} />
				</button>
				<button
					type="button"
					className={ICON_BUTTON}
					aria-label={t("terminal.search.close")}
					title={t("terminal.search.close")}
					onClick={close}
				>
					<Icon name="close" size={14} />
				</button>
			</div>
			<p className="px-1 pt-0.5 text-[11px] text-faint">
				{t("terminal.search.hint")}
			</p>
		</div>
	);
}
