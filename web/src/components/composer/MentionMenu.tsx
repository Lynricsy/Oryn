/**
 * 输入框的 `@` 提及调色板（对照 omp 的统一提及调色板）：光标前是 `@查询` 时弹出，顶部是作用域栏
 * Files / Models / Chat / Git / MCP / SSH / Secrets，下面是候选。解析、作用域与候选映射在 `lib/mentions.ts`。
 *
 * 数据：线程里经 `realtime.cmd(threadId, { type: "get_mention_candidates", token })` 向 Core 要候选（token 即 `@` 到光标的原文，
 * 防抖 120ms）；Chat 作用域不问 Core（omp 的会话是单机的），列控制面给的可提及线程
 * `GET /api/v1/threads/{id}/mentionable-threads`（与读取 / 联系范围一致，标题取侧栏线程索引，见 `mentionableThreads`），
 * 选中插入 `thread://<id>`，agent 经控制面读取（见 docs/protocol.md「线程提及」）；Secrets 作用域来自 Oryn 的对话密钥接口
 * `GET /api/v1/chat-secrets?projectId=`（键 `["chat-secrets", projectId]`，与设置页、粘贴保存共享缓存）。
 * 首页（没有 threadId）只有 Chat 与 Secrets 可用：Chat 按将要新建的对话（`newThread`）问控制面
 * `GET /api/v1/mentionable-threads`，其它作用域显示「进入线程后可用」。Space 协调对话（`space`）的 Core 跑在没有仓库、
 * MCP 与 SSH 主机的空目录里，也不派子 agent：同样只有 Chat 与 Secrets，从不问 Core，`@` 直接列能提及的线程。MCP 作用域只有资源（Core 不列工具），
 * 没有服务器提供资源时空列表写明这一点。
 *
 * 作用域：语法指明的（`@m:` 等命名空间、`@./` 等路径、`@#`）就是当前作用域；裸 `@查询` 不限作用域（Core 混排，Files 在前），
 * 也可以被「钉」在 Files（草稿里没有记号，调色板记住这个 `@` 的位置）。切换作用域时改写草稿里的记号，保留已输入的查询。
 *
 * 键盘（菜单打开时，IME 组字中的按键一律不处理）：
 * - Tab / Shift+Tab：`@` 或作用域记号之后什么都没输入、且没用方向键挑过行时，切到下一个 / 上一个作用域
 *   （不限 → Files → Models → … → Secrets → Files，两端回绕；Shift+Tab 从不限进 Secrets；首页跳过要 Core 的作用域，
 *   只在 Chat 与 Secrets 之间轮换）；否则 Tab 同 Enter。
 * - ↑ / ↓：循环移动高亮；Enter（无 Shift）或 Tab：选中高亮项。
 * - Backspace：处在某个作用域且什么都没输入时，退回不限作用域（`@m:` → `@`、取消 Files 钉住），不删字。
 * - Esc：只关菜单，文本再变化后重新允许打开。
 * - 鼠标：点作用域栏切换（点当前作用域退回不限），点候选即选中。
 * 候选只有属于当前查询时才可选：防抖或请求在途时上一次的结果变淡显示，Enter / Tab 不选也不发送。
 *
 * 选中：
 * - 普通候选：把 `@查询`（`[start, caret)`）交给 `insertToken` 换成占位 `{kind:"mention", glyph, label, value, category}`；
 * - 目录（value 以 `/` 结尾）：不插占位，用 `replaceRange` 把查询换成该目录继续浏览；
 * - `@m:` 这类跳转行：切到对应作用域；
 * - Secrets 顶部固定的「新建密钥…」：删掉 `@s:查询` 后调用 `onCreateSecret(查询)`，由输入区打开掩码输入对话框。
 *
 * 接入（与 `useRefMenu` 同形）：
 * ```tsx
 * const mention = useMentionMenu({ threadId, projectId, text, caret, insertToken, replaceRange, onCreateSecret });
 * // onKeyDown 里先于发送处理：if (mention.onKeyDown(e)) return;
 * // 渲染在输入框外层的相对定位容器里：{mention.element}
 * ```
 * 面板与列表项的样式与 `/` 命令菜单、`#` 引用菜单一致。
 */
import { keepPreviousData, skipToken, useQuery } from "@tanstack/react-query";
import type { TFunction } from "i18next";
import { type ReactNode, useEffect, useRef, useState } from "react";
import { useTranslation } from "react-i18next";
import { type ChatSecret, chatSecretKeys } from "../../api/chat-secret-queries";
import { api, type Thread, unwrap } from "../../api/client";
import { GLYPH } from "../../lib/composer-glyphs";
import type { MentionTokenSpec } from "../../lib/composer-tokens";
import { formatRelative } from "../../lib/format";
import { isImeKeyEvent } from "../../lib/ime";
import {
	buildMentionEntries,
	filterSecrets,
	isDirectoryCandidate,
	MENTION_SCOPES,
	type MentionCandidate,
	type MentionEntry,
	type MentionRowView,
	type MentionScopeId,
	mentionableThreads,
	mentionCategory,
	mentionLabels,
	mentionRowView,
	mentionScope,
	mentionScopeAvailable,
	mentionScopeToken,
	mentionSources,
	mentionTokenSpec,
	mentionTrigger,
	nextMentionScope,
	secretCandidate,
	shortcutScope,
	threadCandidate,
} from "../../lib/mentions";
import { type TokenCategory, tokenTone } from "../../lib/token-style";
import { useDebounced } from "../../lib/use-debounced";
import { realtime } from "../../realtime/socket";
import { useIndex } from "../../state/stores";

const DEBOUNCE_MS = 120;
const NO_THREADS: Readonly<Record<string, Thread>> = {};

/** 首页将要新建的对话：决定 Chat 作用域的候选（`GET /api/v1/mentionable-threads`）。 */
export type NewThreadMention =
	| { target: "assistant" }
	| {
			target: "work";
			projectId?: string;
			/** 新 orb 将要挂载的关联项目；复用已有 orb 的执行位置（box、runner）不传 */
			linkedProjectIds?: readonly string[];
	  };

export interface MentionMenuOptions {
	/** 线程输入框传线程 id；首页新建线程不传（只有 Chat 与 Secrets 作用域可用） */
	threadId?: string | null;
	/** 首页（没有 threadId）将要新建的对话；不传时首页的 Chat 作用域也不可用 */
	newThread?: NewThreadMention;
	/** Space 协调对话：没有 Files / Git / MCP / SSH 作用域，裸 `@` 列能提及的线程 */
	space?: boolean;
	/** 当前项目：密钥列表带上该项目的项目级密钥 */
	projectId?: string | null;
	text: string;
	caret: number;
	/** 把 `[range.start, range.end)`（即 `@查询`）换成提及占位；补空格、占位表登记由输入区负责 */
	insertToken: (
		token: MentionTokenSpec,
		range: { start: number; end: number },
	) => void;
	/** 把 `[start, end)` 换成纯文本 `text`，光标放到它之后（切换作用域、进入目录、删除查询时用） */
	replaceRange: (start: number, end: number, text: string) => void;
	/** 「新建密钥…」：`@s:查询` 已删掉；`nameHint` 是去掉首尾空白后的查询（为空时省略） */
	onCreateSecret?: (nameHint?: string) => void;
	/** 为 false 时不启用（例如正在输入 `/` 命令）；缺省启用 */
	enabled?: boolean;
}

export interface MentionMenuModel {
	open: boolean;
	/** 菜单处理了这次按键时返回 true（已 `preventDefault`），调用方随即返回 */
	onKeyDown: (e: React.KeyboardEvent<HTMLTextAreaElement>) => boolean;
	/** 面板（打开时）；放在输入框外层的相对定位容器里 */
	element: ReactNode;
	dismiss: () => void;
}

export function useMentionMenu(o: MentionMenuOptions): MentionMenuModel {
	const { t } = useTranslation();
	const trig = o.enabled === false ? null : mentionTrigger(o.text, o.caret);
	// Files 钉住：记下那个 `@` 的位置；提及消失或换了一个 `@` 就作废（渲染期派生）
	const [pin, setPin] = useState<number | null>(null);
	if (pin !== null && trig?.start !== pin) setPin(null);
	const scope: MentionScopeId | undefined =
		trig?.scope ?? (trig && pin === trig.start ? "files" : undefined);
	// Esc 关掉时记下当时的文本；文本一变就清掉记录（同 `useRefMenu`）
	const [dismissedAt, setDismissedAt] = useState<string | null>(null);
	if (dismissedAt !== null && dismissedAt !== o.text) setDismissedAt(null);
	const open = trig !== null && dismissedAt === null;

	const threadId = o.threadId || null;
	const newThread = threadId === null ? o.newThread : undefined;
	const chat = threadId !== null || newThread !== undefined;
	const typed = trig?.typed ?? "";
	const place = { inThread: threadId !== null, chat, space: o.space };
	const sources = mentionSources({ ...place, scope, typed });

	const token = trig?.raw ?? "";
	const debounced = useDebounced(token, DEBOUNCE_MS);
	// 处在某个作用域时请 Core 锁定到它的类别（Secrets 不走 Core）；Files 只在有输入时带，裸 `@` Core 本来就锁文件
	const lock =
		scope && !(scope === "files" && typed === "")
			? mentionScope(scope).core
			: undefined;
	const core = useQuery({
		queryKey: ["rpc", threadId, "mention-candidates", debounced, lock],
		enabled: open && sources.core && threadId !== null && debounced !== "",
		retry: false,
		staleTime: 10_000,
		placeholderData: keepPreviousData,
		// 旧版 Core 忽略 `lock`，所以列表仍按 `group` 兜底过滤（见 `buildMentionEntries`）
		queryFn: () =>
			realtime.cmd(threadId ?? "", {
				type: "get_mention_candidates",
				token: debounced,
				...(lock ? { lock } : {}),
			}),
	});
	// 防抖期间 debounced 仍是上一次的 token，keepPreviousData 期间 data 是上一个 token 的：都不算当前查询的结果。
	// 失败（旧版 Core 没有这条命令等）算已结束，列表为空
	const coreSettled =
		debounced === token &&
		!core.isPlaceholderData &&
		(core.isSuccess || core.isError);

	const projectId = o.projectId ?? "";
	// 与 `useChatSecrets` 同键同形状（共享缓存）；只在需要密钥时才取，输入框常驻也不会白白请求
	const secretsQuery = useQuery({
		queryKey: chatSecretKeys.list(projectId),
		enabled: open && sources.secrets,
		staleTime: 30_000,
		queryFn: () =>
			unwrap(
				api.GET("/api/v1/chat-secrets", {
					params: { query: projectId ? { projectId } : {} },
				}),
			),
	});
	const secretsSettled = secretsQuery.isSuccess || secretsQuery.isError;
	// Chat 作用域：控制面按读取 / 联系范围算好的候选（选中后一定读得到），标题过滤在服务端的条数上限之前做（`q`），
	// 所以再旧的线程也搜得到；标题与状态取侧栏同一份线程索引。防抖期间沿用上一次的结果，本地再按标题筛一遍
	const threadQ = typed.trim();
	const debouncedThreadQ = useDebounced(threadQ, DEBOUNCE_MS);
	const threadsQuery = useQuery({
		queryKey: ["mentionable-threads", threadId, newThread, debouncedThreadQ],
		enabled: open && sources.threads,
		staleTime: 30_000,
		placeholderData: keepPreviousData,
		queryFn:
			threadId !== null
				? () =>
						unwrap(
							api.GET("/api/v1/threads/{id}/mentionable-threads", {
								params: {
									path: { id: threadId },
									query: debouncedThreadQ ? { q: debouncedThreadQ } : {},
								},
							}),
						)
				: newThread
					? // 首页：按将要新建的对话算
						() =>
							unwrap(
								api.GET("/api/v1/mentionable-threads", {
									params: {
										query: {
											...(newThread.target === "work"
												? {
														target: "work",
														...(newThread.projectId
															? { projectId: newThread.projectId }
															: {}),
														...(newThread.linkedProjectIds?.length
															? {
																	linkedProjectId: [
																		...newThread.linkedProjectIds,
																	],
																}
															: {}),
													}
												: { target: "assistant" }),
											...(debouncedThreadQ ? { q: debouncedThreadQ } : {}),
										},
									},
								}),
							)
					: skipToken,
	});
	const threadsSettled =
		debouncedThreadQ === threadQ &&
		!threadsQuery.isPlaceholderData &&
		(threadsQuery.isSuccess || threadsQuery.isError);
	const pending =
		open &&
		((sources.core && !coreSettled) ||
			(sources.secrets && !secretsSettled) ||
			(sources.threads && !threadsSettled));

	const describeSecret = (s: ChatSecret) =>
		[s.label, t(`mentions.secretScope.${s.scope}`)].filter(Boolean).join(" · ");
	const matchedSecrets = sources.secrets
		? filterSecrets(secretsQuery.data?.secrets ?? [], typed)
		: [];
	const threadIndex = useIndex((s) =>
		open && sources.threads ? s.threads : NO_THREADS,
	);
	const describeThread = (th: Thread) =>
		[
			t(`threadState.${th.state}`, { defaultValue: th.state }),
			formatRelative(th.lastMessageAt ?? th.updatedAt),
		].join(" · ");
	const matchedThreads = sources.threads
		? mentionableThreads(threadIndex, threadsQuery.data?.threadIds, typed).map(
				(th) => threadCandidate(th, describeThread),
			)
		: [];
	const entries = open
		? buildMentionEntries({
				inThread: threadId !== null,
				space: o.space,
				scope,
				typed,
				core: sources.core ? core.data?.items : undefined,
				secrets: matchedSecrets.map((s) => secretCandidate(s, describeSecret)),
				threads: matchedThreads,
				canCreate: o.onCreateSecret !== undefined,
			})
		: [];

	// 高亮项按「作用域 + token」记：查询变了回到第一项、`chosen`（用方向键挑过）清零（渲染期派生）
	const cursorKey = `${scope ?? ""}|${token}`;
	const [cursor, setCursor] = useState({ key: "", index: 0, chosen: false });
	const same = cursor.key === cursorKey;
	const active = same && cursor.index < entries.length ? cursor.index : 0;
	const chosen = same && cursor.chosen;

	const labels = mentionLabels(t);

	const setScope = (next: MentionScopeId | undefined) => {
		if (!trig) return;
		const nextToken = mentionScopeToken(next, trig.typed);
		if (nextToken !== trig.raw) o.replaceRange(trig.start, trig.end, nextToken);
		setPin(next === "files" ? trig.start : null);
	};

	const pick = (e: MentionEntry) => {
		if (!trig) return;
		if (e.kind === "create") {
			o.replaceRange(trig.start, trig.end, "");
			o.onCreateSecret?.(e.nameHint);
			return;
		}
		const c = e.candidate;
		const jump = shortcutScope(c);
		if (jump) {
			o.replaceRange(trig.start, trig.end, mentionScopeToken(jump, ""));
			setPin(null);
			return;
		}
		if (isDirectoryCandidate(c)) {
			o.replaceRange(trig.start, trig.end, c.value.replace(/\s+$/, ""));
			return;
		}
		o.insertToken(mentionTokenSpec(c, labels), {
			start: trig.start,
			end: trig.end,
		});
	};
	const dismiss = () => setDismissedAt(o.text);

	const onKeyDown = (e: React.KeyboardEvent<HTMLTextAreaElement>) => {
		if (!open || !trig || isImeKeyEvent(e.nativeEvent)) return false;
		const handled = () => {
			e.preventDefault();
			return true;
		};
		if (e.key === "Escape") {
			dismiss();
			return handled();
		}
		if (e.key === "Tab" && trig.typed === "" && (e.shiftKey || !chosen)) {
			// 跳过这里用不了的作用域（首页只在 Chat 与 Secrets 之间轮换，Space 协调对话跳过 Files / Git / MCP / SSH）
			setScope(
				nextMentionScope(scope, e.shiftKey ? -1 : 1, (s) =>
					mentionScopeAvailable(s, place),
				),
			);
			return handled();
		}
		const el = e.currentTarget;
		if (
			e.key === "Backspace" &&
			trig.typed === "" &&
			scope !== undefined &&
			el.selectionStart === el.selectionEnd
		) {
			setScope(undefined);
			return handled();
		}
		const accept = (e.key === "Enter" && !e.shiftKey) || e.key === "Tab";
		const arrow = e.key === "ArrowDown" || e.key === "ArrowUp";
		if (pending)
			return accept || (arrow && entries.length > 0) ? handled() : false;
		if (entries.length === 0) return false;
		if (arrow) {
			const d = e.key === "ArrowDown" ? 1 : -1;
			setCursor({
				key: cursorKey,
				index: (active + d + entries.length) % entries.length,
				chosen: true,
			});
			return handled();
		}
		if (accept) {
			const entry = entries[active];
			if (entry) pick(entry);
			return handled();
		}
		return false;
	};

	return {
		open,
		onKeyDown,
		dismiss,
		element: open ? (
			<MentionMenu
				entries={entries}
				active={active}
				pending={pending}
				scope={scope}
				typed={typed}
				inThread={threadId !== null}
				chat={chat}
				space={o.space === true}
				secretsEmpty={
					sources.secrets && secretsSettled && matchedSecrets.length === 0
				}
				onPick={(e) => {
					if (!pending) pick(e);
				}}
				onScope={(s) => setScope(s === scope ? undefined : s)}
			/>
		) : null,
	};
}

function MentionMenu({
	entries,
	active,
	pending,
	scope,
	typed,
	inThread,
	chat,
	space,
	secretsEmpty,
	onPick,
	onScope,
}: {
	entries: MentionEntry[];
	active: number;
	pending: boolean;
	scope: MentionScopeId | undefined;
	typed: string;
	inThread: boolean;
	chat: boolean;
	space: boolean;
	secretsEmpty: boolean;
	onPick: (e: MentionEntry) => void;
	onScope: (s: MentionScopeId) => void;
}): ReactNode {
	const { t } = useTranslation();
	const listRef = useRef<HTMLDivElement>(null);
	// biome-ignore lint/correctness/useExhaustiveDependencies: active 变化即需要滚动
	useEffect(() => {
		listRef.current
			?.querySelector<HTMLElement>("[aria-selected=true]")
			?.scrollIntoView?.({ block: "nearest" });
	}, [active]);
	const unavailable = (s: MentionScopeId) =>
		!mentionScopeAvailable(s, { inThread, chat, space });
	const unavailableText = t(
		inThread ? "mentions.notInSpace" : "mentions.needsThread",
	);
	// 不限作用域的混排：每个类别前加一行小标题
	const mixed =
		scope === undefined &&
		new Set(
			entries.map((e) =>
				e.kind === "candidate" ? mentionCategory(e.candidate.group) : "secrets",
			),
		).size > 1;
	let lastCategory: TokenCategory | null = null;
	const message =
		scope !== undefined && unavailable(scope)
			? unavailableText
			: !inThread && scope === undefined
				? t("mentions.homeHint")
				: scope === "secrets" && secretsEmpty && !pending
					? typed.trim()
						? t("mentions.empty")
						: t("mentions.noSecrets")
					: entries.length === 0
						? pending
							? t("mentions.loading")
							: typed.trim() === "" &&
									(scope === "chat" || (space && scope === undefined))
								? t("mentions.noThreads")
								: typed.trim() === "" && scope === "mcp"
									? t("mentions.noMcpResources")
									: t("mentions.empty")
						: null;
	return (
		<div
			data-testid="mention-menu"
			className="glass pop-in absolute right-0 bottom-full left-0 z-30 mb-2 overflow-hidden rounded-xl"
		>
			{/* 作用域栏按自身宽度（容器查询）收放：窄时只留字形（选中的仍带名字），再宽才显示快捷键提示；从不出现滚动条 */}
			<div className="@container border-[var(--glass-line)] border-b">
				<div className="flex items-center gap-0.5 overflow-hidden px-1.5 py-1">
					<div
						role="tablist"
						aria-label={t("mentions.scopes")}
						className="flex min-w-0 items-center gap-0.5"
					>
						{MENTION_SCOPES.map((s) => {
							const on = s.id === scope;
							const off = unavailable(s.id);
							const tone = tokenTone("mention", s.category);
							const name = t(`mentions.scope.${s.id}`);
							return (
								<button
									key={s.id}
									type="button"
									role="tab"
									aria-selected={on}
									aria-label={name}
									data-scope={s.id}
									title={off ? `${name} · ${unavailableText}` : name}
									className={`flex h-6 shrink-0 items-center gap-1 rounded-md px-1.5 text-2xs transition-colors duration-150 ${
										on
											? `${tone.bg} ${tone.ink} font-semibold`
											: off
												? "text-ghost hover:bg-hover"
												: "text-faint hover:bg-hover hover:text-muted"
									}`}
									onMouseDown={(ev) => {
										ev.preventDefault();
										onScope(s.id);
									}}
								>
									<span
										aria-hidden
										className={`text-xs leading-none ${on ? tone.glyph : ""}`}
									>
										{s.glyph}
									</span>
									<span className={on ? "" : "hidden @md:inline"}>{name}</span>
								</button>
							);
						})}
					</div>
					<span className="ml-auto hidden min-w-0 truncate pl-2 text-2xs text-faint @3xl:block">
						{typed === "" ? t("mentions.hint") : t("mentions.hintTyped")}
					</span>
				</div>
			</div>
			<div
				ref={listRef}
				role="listbox"
				aria-label={t("mentions.label")}
				aria-busy={pending}
				className="max-h-[calc(9*1.75rem+0.5rem)] overflow-y-auto scroll-py-1 p-1"
			>
				{entries.map((e, i) => {
					const selected = !pending && i === active;
					const view =
						e.kind === "create"
							? {
									glyph: GLYPH.secret,
									title: e.nameHint
										? t("mentions.createSecretNamed", { name: e.nameHint })
										: t("mentions.createSecret"),
									detail: undefined,
									mono: false,
									category: "secrets" as const,
								}
							: rowView(e.candidate, t);
					const header =
						mixed && view.category !== lastCategory ? (
							<div className="px-2 pt-1.5 pb-0.5 text-2xs text-faint">
								{/* 类别名与作用域 id 相同，只有 vcs 的作用域叫 git */}
								{t(
									`mentions.scope.${view.category === "vcs" ? "git" : view.category}`,
								)}
							</div>
						) : null;
					lastCategory = view.category;
					return (
						<div key={e.key}>
							{header}
							<button
								type="button"
								role="option"
								aria-selected={selected}
								aria-disabled={pending}
								data-mention={e.key}
								title={
									view.detail ? `${view.title} · ${view.detail}` : view.title
								}
								className={`flex h-7 w-full items-center gap-2 rounded-sm px-2 text-left text-xs transition-colors duration-150 hover:bg-hover ${selected ? "bg-hover" : ""} ${pending ? "opacity-50" : ""}`}
								onMouseDown={(ev) => {
									ev.preventDefault();
									onPick(e);
								}}
							>
								<span
									aria-hidden
									className={`w-4 shrink-0 text-center text-sm leading-none ${tokenTone("mention", view.category).glyph}`}
								>
									{view.glyph}
								</span>
								<span
									className={`max-w-[60%] shrink-0 truncate font-medium ${view.mono ? "font-mono" : ""} ${e.kind === "create" ? "text-muted" : "text-fg"}`}
								>
									{view.title}
								</span>
								<span className="min-w-0 flex-1 truncate text-muted">
									{view.detail}
								</span>
							</button>
						</div>
					);
				})}
				{message && (
					<div className="flex h-7 items-center px-2 text-faint text-sm">
						{message}
					</div>
				)}
			</div>
		</div>
	);
}

/** 一行候选的展示；`@m:` 跳转行用作用域的字形与本地化名字，说明写记号。 */
function rowView(c: MentionCandidate, t: TFunction): MentionRowView {
	const jump = shortcutScope(c);
	if (!jump) return mentionRowView(c);
	const def = mentionScope(jump);
	return {
		glyph: def.glyph,
		title: t(`mentions.scope.${jump}`),
		detail: mentionScopeToken(jump, ""),
		mono: false,
		category: def.category,
	};
}
