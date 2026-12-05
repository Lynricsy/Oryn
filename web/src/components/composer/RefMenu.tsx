/**
 * 输入框里的 `#` 引用（M14）：已绑定 GitHub 的项目里，光标前是 `#查询` 时弹出该仓库的 issue / PR 候选；
 * 选中后把 `#查询` 换成 omp 的完整内部地址 `issue://owner/repo/N` / `pr://owner/repo/N`（GitHub Enterprise 再带主机名），
 * agent 用 `read` 经 `gh` 读取。仓库取自候选自带的 URL：草稿换了项目、或 agent 的工作目录不是这个仓库时，引用仍指向原仓库。
 * 文本留在输入框里，由 `RefHighlight` 画出底色。
 * `#` 须在行首、空白、开括号 / 引号 / `<` / `=` 之后，或紧跟非 ASCII 字符（中文里不用先敲空格）；
 * `foo#1`、`C#`、`owner/repo#1`、URL 片段不算。
 * 键盘：↑ / ↓ 循环移动，Enter（无 Shift）或 Tab 选中，Esc 只关菜单（文本再变化后重新允许打开）。
 * 候选只有属于当前查询时才可选：防抖或请求在途时按 Enter / Tab 不选也不发送，
 * 不会插入上一次查询的另一个编号，也不会把半截 `#查询` 当消息发出去。
 * 面板与列表项的样式与 `/` 命令菜单一致。
 */
import {
	memo,
	type ReactNode,
	type RefObject,
	useEffect,
	useLayoutEffect,
	useMemo,
	useRef,
	useState,
} from "react";
import { useTranslation } from "react-i18next";
import type { Schemas } from "../../api/client";
import { useGitHubRefs } from "../../api/github-queries";
import { isImeKeyEvent } from "../../lib/ime";
import { Icon } from "../ui/icons";

type GitHubRef = Schemas["GitHubRef"];

const TOKEN_RE = /(?:^|[^\x21-\x7e]|["'`(<=])#([^\s#]{0,50})$/;
const DEBOUNCE_MS = 200;
/** 输入框里要画底色的引用：整词的 `issue://[host/][owner/repo/]N` / `pr://…` */
const REF_URL_RE =
	/(?<![\w/:])(?:issue|pr):\/\/(?:[\w.-]+\/){0,3}[1-9]\d*(?![\w/])/g;

/** 候选的 omp 内部地址：仓库段取自它的网页 URL（`https://host/owner/repo/{issues|pull}/N`），github.com 不写主机。 */
function refUrl(r: GitHubRef): string {
	const u = new URL(r.url);
	const [owner, repo] = u.pathname.split("/").filter(Boolean);
	const host = u.hostname === "github.com" ? "" : `${u.hostname}/`;
	return `${r.kind === "pull" ? "pr" : "issue"}://${host}${owner}/${repo}/${r.number}`;
}

/** 光标前的 `#查询` 片段（边界规则见文件头）；没有则返回 null。 */
export function refToken(
	text: string,
	caret: number,
): { start: number; query: string } | null {
	const m = TOKEN_RE.exec(text.slice(0, caret));
	if (!m) return null;
	const query = m[1] ?? "";
	return { start: caret - query.length - 1, query };
}

export interface RefMenuModel {
	open: boolean;
	entries: GitHubRef[];
	active: number;
	pending: boolean;
	/** 菜单处理了这次按键时返回 true（已 `preventDefault`），调用方随即返回 */
	onKeyDown: (e: React.KeyboardEvent<HTMLTextAreaElement>) => boolean;
	pick: (r: GitHubRef) => void;
	dismiss: () => void;
}

export function useRefMenu(o: {
	/** 未绑定项目传 undefined（不启用） */
	projectId: string | undefined;
	text: string;
	caret: number;
	setText: (next: string, caret: number) => void;
}): RefMenuModel {
	const token = o.projectId ? refToken(o.text, o.caret) : null;
	// Esc 关掉时记下当时的文本；文本一离开这个值就清掉记录（渲染期派生），
	// 之后再改回同样的文本也会重新弹出，不会一直算「已收起」
	const [dismissedAt, setDismissedAt] = useState<string | null>(null);
	if (dismissedAt !== null && dismissedAt !== o.text) setDismissedAt(null);
	const open = token !== null && dismissedAt === null;
	const [query, setQuery] = useState(token?.query ?? "");
	const raw = token?.query ?? "";
	useEffect(() => {
		const id = setTimeout(() => setQuery(raw), DEBOUNCE_MS);
		return () => clearTimeout(id);
	}, [raw]);
	const refs = useGitHubRefs(o.projectId ?? "", query, open);
	// 防抖期间 query 仍是上一次的值，refs 也是旧查询的结果：只展示、只允许选中与当前输入一致的候选
	const current = open && query === raw;
	const entries = current ? (refs.data?.refs ?? []) : [];
	const loading = open && (!current || refs.isPending);
	// 高亮项按查询词记：查询变了回到第一项（渲染期派生，不用 effect）
	const [cursor, setCursor] = useState({ query, index: 0 });
	const active =
		cursor.query === query && cursor.index < entries.length ? cursor.index : 0;

	const pick = (r: GitHubRef) => {
		if (!token) return;
		const after = o.text.slice(o.caret);
		const ref = `${refUrl(r)}${/^\s/.test(after) ? "" : " "}`;
		o.setText(
			o.text.slice(0, token.start) + ref + after,
			token.start + ref.length,
		);
	};
	const dismiss = () => setDismissedAt(o.text);

	const onKeyDown = (e: React.KeyboardEvent<HTMLTextAreaElement>) => {
		if (!open || isImeKeyEvent(e.nativeEvent)) return false;
		if (e.key === "Escape") {
			e.preventDefault();
			dismiss();
			return true;
		}
		const accept = (e.key === "Enter" && !e.shiftKey) || e.key === "Tab";
		if (loading) {
			if (!accept) return false;
			e.preventDefault();
			return true;
		}
		if (entries.length === 0) return false;
		const move = (d: number) => {
			e.preventDefault();
			setCursor({
				query,
				index: (active + d + entries.length) % entries.length,
			});
			return true;
		};
		if (e.key === "ArrowDown") return move(1);
		if (e.key === "ArrowUp") return move(-1);
		if (accept) {
			e.preventDefault();
			const r = entries[active];
			if (r) pick(r);
			return true;
		}
		return false;
	};

	return {
		open,
		entries,
		active,
		pending: loading,
		onKeyDown,
		pick,
		dismiss,
	};
}

/**
 * 输入框里 `issue://N` / `pr://N` 的底色：放在文本框之下、排版与它一致的镜像层，字透明，只画引用的底色
 * （字仍由文本框绘制，文本框须是定位元素且排在本层之后）。`className` 传文本框的内边距与字号；
 * 滚动位置跟随 `inputRef`。没有引用时不渲染。
 */
export const RefHighlight = memo(function RefHighlight({
	text,
	className,
	inputRef,
}: {
	text: string;
	className: string;
	inputRef: RefObject<HTMLTextAreaElement | null>;
}): ReactNode {
	const layerRef = useRef<HTMLDivElement>(null);
	const parts = useMemo(() => {
		if (!text.includes("://")) return null;
		const out: ReactNode[] = [];
		let last = 0;
		for (const m of text.matchAll(REF_URL_RE)) {
			out.push(
				text.slice(last, m.index),
				<mark
					key={m.index}
					data-ref-url={m[0]}
					className="rounded-sm bg-[color-mix(in_oklab,var(--brand)_22%,transparent)] text-transparent shadow-[0_0_0_2px_color-mix(in_oklab,var(--brand)_22%,transparent)]"
				>
					{m[0]}
				</mark>,
			);
			last = m.index + m[0].length;
		}
		if (out.length === 0) return null;
		out.push(text.slice(last));
		return out;
	}, [text]);
	const shown = parts !== null;
	useLayoutEffect(() => {
		const input = inputRef.current;
		const layer = layerRef.current;
		if (!shown || !input || !layer) return;
		const sync = () => {
			layer.scrollTop = input.scrollTop;
		};
		sync();
		input.addEventListener("scroll", sync, { passive: true });
		return () => input.removeEventListener("scroll", sync);
	}, [shown, inputRef]);
	if (!parts) return null;
	return (
		<div
			ref={layerRef}
			aria-hidden
			data-testid="ref-highlight"
			className={`pointer-events-none absolute inset-0 overflow-hidden whitespace-pre-wrap break-words text-transparent ${className}`}
		>
			{parts}
		</div>
	);
});

export function RefMenu({
	entries,
	active,
	pending,
	onPick,
}: {
	entries: GitHubRef[];
	active: number;
	pending: boolean;
	onPick: (r: GitHubRef) => void;
}): ReactNode {
	const { t } = useTranslation();
	const listRef = useRef<HTMLDivElement>(null);
	// biome-ignore lint/correctness/useExhaustiveDependencies: active 变化即需要滚动
	useEffect(() => {
		listRef.current
			?.querySelector<HTMLElement>("[aria-selected=true]")
			?.scrollIntoView?.({ block: "nearest" });
	}, [active]);
	return (
		<div
			data-testid="ref-menu"
			className="glass pop-in absolute right-0 bottom-full left-0 z-30 mb-2 overflow-hidden rounded-xl"
		>
			<div className="border-[var(--glass-line)] border-b px-3 py-1 text-2xs text-faint">
				{t("composer.refs.hint")}
			</div>
			<div
				ref={listRef}
				role="listbox"
				aria-label={t("composer.refs.label")}
				className="max-h-[calc(9*1.75rem+0.5rem)] overflow-y-auto scroll-py-1 p-1"
			>
				{entries.length === 0 && (
					<div className="flex h-7 items-center px-2 text-faint text-sm">
						{pending ? t("composer.refs.loading") : t("composer.refs.empty")}
					</div>
				)}
				{entries.map((r, i) => {
					const selected = i === active;
					return (
						<button
							key={r.number}
							type="button"
							role="option"
							aria-selected={selected}
							data-ref={r.number}
							title={r.title}
							className={`flex h-7 w-full items-center gap-2 rounded-sm px-2 text-left text-xs transition-colors duration-150 hover:bg-hover ${selected ? "bg-hover" : ""}`}
							onMouseDown={(ev) => {
								ev.preventDefault();
								onPick(r);
							}}
						>
							<Icon
								name={r.kind === "pull" ? "pullRequest" : "circle"}
								size={13}
								aria-hidden
								className={`shrink-0 ${r.state === "open" ? "text-ok" : "text-faint"}`}
							/>
							<span className="shrink-0 font-medium font-mono text-fg tabular-nums">
								{`#${r.number}`}
							</span>
							<span className="min-w-0 flex-1 truncate text-muted">
								{r.title}
							</span>
							<span className="shrink-0 text-2xs text-faint">
								{t(`composer.refs.state.${r.state}`)}
							</span>
						</button>
					);
				})}
			</div>
		</div>
	);
}
