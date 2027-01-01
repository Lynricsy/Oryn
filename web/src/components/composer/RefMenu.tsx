/**
 * 输入框里的 `#` 引用（M14）：已绑定 GitHub 的项目里，光标前是 `#查询` 时弹出该仓库的 issue / PR 候选；
 * 选中后 `#查询` 换成与 `@` 提及同一套「精致占位」：`insertToken` 收到 `{kind:"mention", glyph: GLYPH.pr | GLYPH.issue,
 * label, value, category:"vcs"}` 与要删掉的 `#查询` 范围，由输入区的占位表插入。`value` 是 omp 的完整内部地址
 * `pr://owner/repo/N` / `issue://owner/repo/N`（GitHub Enterprise 再带主机名），发送时展开成它，agent 用 `read` 经 `gh` 读取；
 * 仓库取自候选自带的 URL：草稿换了项目、或 agent 的工作目录不是这个仓库时，引用仍指向原仓库。
 * 标签短而可辨：与项目绑定的仓库（`repo`）相同时 `#24`，不同（或主机不同）时 `仓库名#24`；标题只在菜单里显示。
 * `#` 须在行首、空白、开括号 / 引号 / `<` / `=` 之后，或紧跟非 ASCII 字符（中文里不用先敲空格）；
 * `foo#1`、`C#`、`owner/repo#1`、URL 片段不算；占位（折叠粘贴、附件、密钥、提及，显示文本是「字形 + 细空格 + `#n`」）里的 `#` 也不算。
 * 键盘：↑ / ↓ 循环移动，Enter（无 Shift）或 Tab 选中，Esc 只关菜单（文本再变化后重新允许打开）。
 * 候选只有属于当前查询时才可选：防抖或请求在途时按 Enter / Tab 不选也不发送，
 * 不会插入上一次查询的另一个编号，也不会把半截 `#查询` 当消息发出去。
 * 面板与列表项的样式与 `@` 提及调色板一致（字形 + 编号 + 标题 + 状态）。
 * 手打的 `pr://` / `issue://` 地址（以及接入占位之前存下的草稿）不在占位表里，由 `RefHighlight` 画出与占位相同的药丸底色。
 * 关联仓库（M53）：`linkedProjectIds` 里已绑定 GitHub 的项目各取一次候选，排在主仓库之后；列表里它们的编号带仓库名。
 */

import { useQueries } from "@tanstack/react-query";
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
import { githubRefsQuery } from "../../api/github-queries";
import { useProjects } from "../../api/queries";
import { GLYPH } from "../../lib/composer-glyphs";
import {
	findTokens,
	type MentionTokenSpec,
	type TokenTable,
} from "../../lib/composer-tokens";
import { isImeKeyEvent } from "../../lib/ime";
import { NotAfter } from "../../lib/not-after";
import { TOKEN_PILL_SHAPE, tokenTone } from "../../lib/token-style";

type GitHubRef = Schemas["GitHubRef"];

const TOKEN_RE = /(?:^|[^\x21-\x7e]|["'`(<=])#([^\s#]{0,50})$/;
const DEBOUNCE_MS = 200;
/** 输入框里要画底色的引用：整词的 `issue://[host/][owner/repo/]N` / `pr://…` */
const REF_URL = new NotAfter(
	/[\w/:]/,
	/(?:issue|pr):\/\//,
	/(?:[\w.-]+\/){0,3}[1-9]\d*(?![\w/])/,
);
/** 与占位覆盖层一致的药丸（Git 类提及的色调，见 `lib/token-style.ts`） */
const PILL = `${TOKEN_PILL_SHAPE} ${tokenTone("mention", "vcs").bg} text-transparent`;

/** 候选网页 URL（`https://host/owner/repo/{issues|pull}/N`）里的主机与 `owner/repo`。 */
function refRepo(r: GitHubRef): { host: string; owner: string; repo: string } {
	const u = new URL(r.url);
	const [owner = "", repo = ""] = u.pathname.split("/").filter(Boolean);
	return { host: u.hostname, owner, repo };
}

/**
 * 候选 → 占位描述。`value` 是 omp 内部地址（github.com 不写主机）；`repo` 是项目绑定仓库的 `owner/repo`，
 * 候选属于它时标签只写 `#N`，否则写 `仓库名#N`。
 */
export function refTokenSpec(r: GitHubRef, repo?: string): MentionTokenSpec {
	const at = refRepo(r);
	const github = at.host === "github.com";
	const host = github ? "" : `${at.host}/`;
	const pull = r.kind === "pull";
	const same =
		github && repo?.toLowerCase() === `${at.owner}/${at.repo}`.toLowerCase();
	return {
		kind: "mention",
		glyph: pull ? GLYPH.pr : GLYPH.issue,
		label: `${same ? "" : at.repo}#${r.number}`,
		value: `${pull ? "pr" : "issue"}://${host}${at.owner}/${at.repo}/${r.number}`,
		category: "vcs",
	};
}

/** 光标前的 `#查询` 片段（边界规则见文件头）；`#` 落在 `tokens` 的某个占位里时不算。没有则返回 null。 */
export function refToken(
	text: string,
	caret: number,
	tokens?: TokenTable,
): { start: number; query: string } | null {
	const m = TOKEN_RE.exec(text.slice(0, caret));
	if (!m) return null;
	const query = m[1] ?? "";
	const start = caret - query.length - 1;
	if (
		tokens &&
		findTokens(text, tokens).some((s) => s.start <= start && start < s.end)
	)
		return null;
	return { start, query };
}

export interface RefMenuModel {
	open: boolean;
	entries: GitHubRef[];
	active: number;
	pending: boolean;
	/** 主项目绑定的 `owner/repo`：列表里属于它的候选只写 `#N` */
	repo?: string;
	/** 菜单处理了这次按键时返回 true（已 `preventDefault`），调用方随即返回 */
	onKeyDown: (e: React.KeyboardEvent<HTMLTextAreaElement>) => boolean;
	pick: (r: GitHubRef) => void;
	dismiss: () => void;
}

export function useRefMenu(o: {
	/** 未绑定项目传 undefined（主仓库不取候选） */
	projectId: string | undefined;
	/** 关联仓库所属的项目 id（M53）：其中已绑定 GitHub 的也取候选；不启用时省略 */
	linkedProjectIds?: readonly string[];
	/** 项目绑定仓库的 `owner/repo`（`project.github.fullName`）：同仓库的引用标签只写 `#N` */
	repo?: string;
	text: string;
	caret: number;
	/** 输入框的占位表：占位显示文本里的 `#n` 不弹候选 */
	tokens?: TokenTable;
	/** 把 `[range.start, range.end)`（即 `#查询`）换成引用占位；与 `@` 提及调色板用同一个回调 */
	insertToken: (
		token: MentionTokenSpec,
		range: { start: number; end: number },
	) => void;
}): RefMenuModel {
	const projects = useProjects().data?.projects;
	const linkedIds = (o.linkedProjectIds ?? []).filter(
		(id) =>
			id !== o.projectId &&
			projects?.some((p) => p.id === id && p.github?.bound === true),
	);
	// 主仓库在前
	const ids = o.projectId ? [o.projectId, ...linkedIds] : linkedIds;
	const token = ids.length > 0 ? refToken(o.text, o.caret, o.tokens) : null;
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
	const refs = useQueries({
		queries: ids.map((id) => githubRefsQuery(id, query, open)),
	});
	// 防抖期间 query 仍是上一次的值，refs 也是旧查询的结果：只展示、只允许选中与当前输入一致的候选
	const current = open && query === raw;
	const entries = current ? refs.flatMap((r) => r.data?.refs ?? []) : [];
	const loading = open && (!current || refs.some((r) => r.isPending));
	// 高亮项按查询词记：查询变了回到第一项（渲染期派生，不用 effect）
	const [cursor, setCursor] = useState({ query, index: 0 });
	const active =
		cursor.query === query && cursor.index < entries.length ? cursor.index : 0;

	const pick = (r: GitHubRef) => {
		if (!token) return;
		o.insertToken(refTokenSpec(r, o.repo), {
			start: token.start,
			end: o.caret,
		});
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
		repo: o.repo,
		onKeyDown,
		pick,
		dismiss,
	};
}

/**
 * 输入框里手打的 `issue://N` / `pr://N` 的底色：放在文本框之下、排版与它一致的镜像层，字透明，只画与占位相同的药丸底色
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
		for (const m of REF_URL.matchAll(text)) {
			out.push(
				text.slice(last, m.index),
				<mark key={m.index} data-ref-url={m[0]} className={PILL}>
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
	repo,
	onPick,
}: {
	entries: GitHubRef[];
	active: number;
	pending: boolean;
	/** 主项目绑定的 `owner/repo`（`RefMenuModel.repo`）：别的仓库的候选编号带仓库名 */
	repo?: string;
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
			data-dock-menu=""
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
							key={r.url}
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
							<span
								aria-hidden
								className={`w-4 shrink-0 text-center text-sm leading-none ${tokenTone("mention", "vcs").glyph}`}
							>
								{r.kind === "pull" ? GLYPH.pr : GLYPH.issue}
							</span>
							<span className="shrink-0 font-medium font-mono text-fg tabular-nums">
								{refTokenSpec(r, repo).label}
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
