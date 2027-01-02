/**
 * 在对话中查找（线程页 Ctrl/⌘+F、页头菜单）：由服务端在整个对话的消息正文里逐字找（含没加载的旧消息与收起的过程），
 * 逐条跳转走 `revealWhenReady`（自动翻页、展开折叠）。命中的文字用 CSS 自定义高亮标出，不改 DOM；
 * 不支持它的浏览器只剩定位时的描边。计数按消息算：一条消息里出现几次都算一条。
 */
import { useQuery } from "@tanstack/react-query";
import {
	type ReactNode,
	type RefObject,
	useCallback,
	useEffect,
	useLayoutEffect,
	useMemo,
	useRef,
	useState,
} from "react";
import { useTranslation } from "react-i18next";
import { api, type Entry, type Schemas, unwrap } from "../../api/client";
import { findTextRanges } from "../../lib/find-text";
import { isImeKeyEvent } from "../../lib/ime";
import { useDebounced } from "../../lib/use-debounced";
import { peekThreadStore, useThread } from "../../state/stores";
import { uiStore } from "../../state/ui";
import { revealWhenReady } from "../transcript/reveal";
import { Icon } from "../ui/icons";
import { Button, IconButton, Spinner } from "../ui/primitives";
import { LoadError } from "../ui/QueryState";

type Hit = Schemas["ThreadFindHit"];

const DEBOUNCE_MS = 200;
/** 跳到之后等命中的文字挂载、展开的帧数上限 */
const SCROLL_TRIES = 30;
const NO_HITS: readonly Hit[] = [];

/** 会进查找范围的条目：主会话里主人与 agent 的消息（工具结果、子 agent 的不算）。 */
function isSearchable(e: Entry): boolean {
	const role = (e.payload as { message?: { role?: string } }).message?.role;
	return (
		e.type === "message" &&
		!e.file.includes("/") &&
		(role === "user" || role === "assistant")
	);
}

function rowOf(pane: Element, entryId: string): Element | null {
	return pane.querySelector(`[data-entry-id="${CSS.escape(entryId)}"]`);
}

/**
 * 把一段文字滚到没被页头、输入坞与键盘盖住的那部分正中。按文字本身的位置算：很长的纯文本消息只有一个元素，
 * 滚元素会停在它的中段。
 */
function centerRange(range: Range): void {
	for (let el = range.startContainer.parentElement; el; el = el.parentElement) {
		const style = getComputedStyle(el);
		if (
			el.scrollHeight <= el.clientHeight ||
			!/auto|scroll/.test(style.overflowY)
		)
			continue;
		const box = el.getBoundingClientRect();
		const at = range.getBoundingClientRect();
		// 转录把页头与输入坞的高度写在 scroll-padding 里
		const top = box.top + (Number.parseFloat(style.scrollPaddingTop) || 0);
		const bottom =
			box.bottom - (Number.parseFloat(style.scrollPaddingBottom) || 0);
		el.scrollTop += (at.top + at.bottom - top - bottom) / 2;
	}
}

/** 视口里最上面那条消息的 seq：第一次查找从这里往下找。 */
function visibleSeq(pane: Element | null, threadId: string): number {
	const top = pane?.getBoundingClientRect().top ?? 0;
	const row = [...(pane?.querySelectorAll("[data-entry-id]") ?? [])].find(
		(el) => el.getBoundingClientRect().bottom > top,
	);
	const id = row?.getAttribute("data-entry-id");
	const entry = peekThreadStore(threadId)
		?.getState()
		.entries.find((e) => e.entryId === id);
	return entry?.seq ?? Number.POSITIVE_INFINITY;
}

/** 给屏幕上的命中消息标亮；转录增删行、展开、流式更新后重算。 */
function useHighlights(
	paneRef: RefObject<HTMLElement | null>,
	query: string,
	hits: readonly Hit[],
	current: Hit | undefined,
): void {
	useEffect(() => {
		const pane = paneRef.current;
		if (
			!pane ||
			!query ||
			hits.length === 0 ||
			typeof Highlight === "undefined" ||
			!CSS.highlights
		)
			return;
		const ids = new Set(hits.map((h) => h.entryId));
		let frame = 0;
		const paint = () => {
			frame = 0;
			const all = new Highlight();
			const now = new Highlight();
			now.priority = 1;
			for (const row of pane.querySelectorAll("[data-entry-id]")) {
				const id = row.getAttribute("data-entry-id") ?? "";
				if (!ids.has(id)) continue;
				const into = id === current?.entryId ? now : all;
				for (const range of findTextRanges(row, query)) into.add(range);
			}
			CSS.highlights.set("find-hit", all);
			CSS.highlights.set("find-current", now);
		};
		paint();
		// 正在流式输出、又不是命中的那一行不用重算
		const affects = ({ target }: MutationRecord) => {
			const el = target instanceof Element ? target : target.parentElement;
			const row = el?.closest("[data-entry-id]");
			return !row || ids.has(row.getAttribute("data-entry-id") ?? "");
		};
		const observer = new MutationObserver((records) => {
			if (records.some(affects)) frame ||= requestAnimationFrame(paint);
		});
		observer.observe(pane, {
			childList: true,
			characterData: true,
			subtree: true,
		});
		return () => {
			observer.disconnect();
			cancelAnimationFrame(frame);
			CSS.highlights.delete("find-hit");
			CSS.highlights.delete("find-current");
		};
	}, [paneRef, query, hits, current]);
}

export function FindBar({
	threadId,
	paneRef,
	onHits,
	top,
	onClose,
}: {
	threadId: string;
	/** 转录所在的面板：在其中标亮、量当前位置 */
	paneRef: RefObject<HTMLElement | null>;
	/** 命中的条目序号：滚动条据此标出在哪几问；关掉时给 null */
	onHits: (seqs: readonly number[] | null) => void;
	/** 距面板顶边（px）：页头下方 */
	top: number;
	onClose: () => void;
}): ReactNode {
	const { t } = useTranslation();
	const input = useRef<HTMLInputElement>(null);
	const [text, setText] = useState("");
	const typed = text.trim();
	const query = useDebounced(typed, DEBOUNCE_MS);
	// 查找时又有新消息落盘：重新查一次
	const lastSeq = useThread(
		threadId,
		(s) => s.entries.findLast(isSearchable)?.seq,
	);
	const find = useQuery({
		queryKey: ["thread-find", threadId, query, lastSeq],
		queryFn: ({ signal }) =>
			unwrap<Schemas["ThreadFindResults"]>(
				api.GET("/api/v1/threads/{id}/find", {
					params: { path: { id: threadId }, query: { q: query } },
					signal,
				}),
			),
		enabled: query !== "",
		placeholderData: (prev, prevQuery) =>
			prevQuery?.queryKey[2] === query ? prev : undefined,
	});
	// 防抖期内输入框已是新词，查询仍是旧词：旧词的结果不能算新词的
	const fresh = query === typed && query !== "";
	const data = fresh ? find.data : undefined;
	const hits = data?.hits ?? NO_HITS;
	useEffect(() => onHits(hits.map((h) => h.seq)), [hits, onHits]);
	useEffect(() => () => onHits(null), [onHits]);

	const [seq, setSeq] = useState<number>();
	const index = hits.findIndex((h) => h.seq === seq);
	const current = hits[index];
	const [locating, setLocating] = useState(false);
	const [missed, setMissed] = useState(false);
	/** 在途的这次定位：换词、关闭、跳到别的命中时只取消自己的 */
	const run = useRef<AbortController>(undefined);
	useHighlights(paneRef, query, hits, current);

	const go = useCallback(
		(hit: Hit) => {
			run.current?.abort();
			run.current = new AbortController();
			const { signal } = run.current;
			setSeq(hit.seq);
			setLocating(true);
			setMissed(false);
			void revealWhenReady(threadId, hit, undefined, signal).then((found) => {
				if (signal.aborted) return;
				setLocating(false);
				setMissed(!found);
				if (!found) return;
				// 长消息只滚到了中间：等文字挂上、收起的部分展开，再把第一处命中滚进来
				let tries = 0;
				const settle = () => {
					if (signal.aborted) return;
					const pane = paneRef.current;
					const row = pane && rowOf(pane, hit.entryId);
					const range = row && findTextRanges(row, query)[0];
					if (range) centerRange(range);
					else if (++tries < SCROLL_TRIES) requestAnimationFrame(settle);
				};
				// 先让被定位的行按展开后的高度排好
				requestAnimationFrame(() => requestAnimationFrame(settle));
			});
		},
		[threadId, paneRef, query],
	);

	// 新词的结果到了，或原来没有、这会儿才有：从当前命中（没有时从屏幕上的位置）往下找第一条，后面没有就取最后一条
	const searched = useRef("");
	useEffect(() => {
		if (!data) return;
		const kept = data.hits.some((h) => h.seq === seq);
		if (searched.current === query && (kept || data.hits.length === 0)) return;
		searched.current = query;
		const from = seq ?? visibleSeq(paneRef.current, threadId);
		const hit = data.hits.find((h) => h.seq >= from) ?? data.hits.at(-1);
		if (hit) go(hit);
	}, [data, query, seq, go, paneRef, threadId]);

	const step = (by: 1 | -1) => {
		const hit = hits[index < 0 ? 0 : (index + by + hits.length) % hits.length];
		if (hit) go(hit);
	};

	const opener = useRef<Element | null>(null);
	useLayoutEffect(() => {
		opener.current = document.activeElement;
		input.current?.focus({ preventScroll: true });
		return () => run.current?.abort();
	}, []);
	const close = () => {
		onClose();
		const back = opener.current;
		if (back instanceof HTMLElement && back.isConnected)
			back.focus({ preventScroll: true });
	};

	// 点了正文之后焦点不在查找条里，Esc 照样关闭；输入框、弹层与对话框里的 Esc 归它们自己
	const closeRef = useRef(close);
	closeRef.current = close;
	useEffect(() => {
		const onKeyDown = (e: KeyboardEvent) => {
			const el = e.target instanceof Element ? e.target : null;
			if (
				e.key !== "Escape" ||
				isImeKeyEvent(e) ||
				el?.closest("input, textarea, select, [contenteditable]") ||
				document.querySelector("[data-floating], [role=dialog]") ||
				uiStore.getState().dialog ||
				paneRef.current?.inert
			)
				return;
			e.preventDefault();
			e.stopPropagation();
			closeRef.current();
		};
		// 捕获阶段：先于线程页的「连按两次 Esc 回退」
		window.addEventListener("keydown", onKeyDown, true);
		return () => window.removeEventListener("keydown", onKeyDown, true);
	}, [paneRef]);

	const status = useMemo(() => {
		if (!data || find.isError) return "";
		if (hits.length === 0) return t("findBar.none");
		return t("findBar.count", { index: index + 1, count: hits.length });
	}, [data, find.isError, hits.length, index, t]);
	const note =
		fresh && data?.indexing
			? t("findBar.indexing")
			: data && !find.isError && hits.length === 0
				? t("findBar.scope")
				: null;

	return (
		<search
			data-testid="find-bar"
			className="glass absolute right-3 left-3 z-20 rounded-lg px-2 py-1.5 sm:left-auto sm:w-96"
			style={{ top }}
			onKeyDown={(e) => {
				if (isImeKeyEvent(e.nativeEvent) || e.key !== "Escape") return;
				e.preventDefault();
				e.stopPropagation();
				close();
			}}
		>
			<div className="flex items-center gap-1 pointer-coarse:gap-2">
				{(fresh && find.isFetching && !data) || locating ? (
					<Spinner size={13} />
				) : (
					<Icon name="search" size={13} className="shrink-0 text-faint" />
				)}
				<input
					ref={input}
					value={text}
					maxLength={200}
					enterKeyHint="search"
					aria-label={t("findBar.placeholder")}
					placeholder={t("findBar.placeholder")}
					spellCheck={false}
					autoComplete="off"
					className="min-w-0 flex-1 bg-transparent px-1 text-fg text-sm outline-none pointer-coarse:text-base"
					onChange={(e) => {
						setText(e.target.value);
						run.current?.abort();
						setLocating(false);
						setMissed(false);
					}}
					onKeyDown={(e) => {
						if (isImeKeyEvent(e.nativeEvent) || e.key !== "Enter") return;
						e.preventDefault();
						step(e.shiftKey ? -1 : 1);
					}}
				/>
				<span
					aria-live="polite"
					data-testid="find-count"
					className="shrink-0 text-muted text-xs tabular-nums"
				>
					{status}
				</span>
				<IconButton
					icon="chevronUp"
					box="xs"
					label={t("findBar.prev")}
					disabled={hits.length === 0}
					onClick={() => step(-1)}
				/>
				<IconButton
					icon="chevronDown"
					box="xs"
					label={t("findBar.next")}
					disabled={hits.length === 0}
					onClick={() => step(1)}
				/>
				<IconButton
					icon="close"
					box="xs"
					label={t("findBar.close")}
					onClick={close}
				/>
			</div>
			{fresh && find.isError && (
				<div className="pt-1.5">
					<LoadError query={find} />
				</div>
			)}
			{missed && current && (
				<div className="flex items-center gap-2 px-1 pt-1 text-err text-xs">
					<span className="min-w-0 flex-1">{t("findBar.missed")}</span>
					<Button size="sm" icon="refresh" onClick={() => go(current)}>
						{t("loadState.retry")}
					</Button>
				</div>
			)}
			{note && <p className="px-1 pt-1 text-faint text-xs">{note}</p>}
		</search>
	);
}
