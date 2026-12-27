/**
 * 房间输入框（M46）：精简版输入坞，没有附件、命令与模型，只有正文、`@` 点名与回复引用。外观由线程输入区的同一批部件
 * 拼成（`ComposerParts`、`ExpandedEditor`），一行排法同和 Bot 单独聊的输入坞。
 * - `@` 补全（仿 `RefMenu` 的键盘模型）：光标前是 `@查询` 时弹出「所有人」+ 活跃成员（按名字筛选，同步、不发请求）；
 *   ↑ / ↓ 循环、Enter（无 Shift）或 Tab 选中、Esc 只关菜单（文本再变化后重新允许打开）；输入法组字中的按键一律不处理。
 *   选中后把 `@查询` 换成 `@去空格的名字 `（服务端认去空格全名）。菜单走 `Floating`，贴着托盘向上展开。
 * - 回复某帖：托盘第一节是引用条（作者 + 摘要 + 移除钮），发送时带 `replyToSeq`（回复某成员的帖即点名它）。
 * - 发送键跟随「设置 → 输入」（`isSendKey`）；粘贴里有密钥时先问怎么保护（`usePlainSecretPaste`）。发送成功才去掉发出的那段，等待期间接着写的留着。归档的房间禁用。
 */

import {
	type ReactNode,
	type Ref,
	type RefObject,
	useEffect,
	useImperativeHandle,
	useRef,
	useState,
} from "react";
import { useTranslation } from "react-i18next";
import {
	type Room,
	type RoomMessage,
	usePostRoomMessage,
} from "../../api/room-queries";
import { isSendKey } from "../../lib/composer";
import { useImeComposition } from "../../lib/ime";
import { useKeptDraft, useKeptSend } from "../../state/kept-drafts";
import {
	composerInputClass,
	INPUT_PAD,
	SendKey,
	useSendTitle,
} from "../composer/ComposerParts";
import { ExpandedEditor } from "../composer/ExpandedEditor";
import { useExpandedInput, useGrowingInput } from "../composer/useGrowingInput";
import { usePlainSecretPaste } from "../composer/useSecretPrompt";
import { Floating } from "../ui/Floating";
import { Icon } from "../ui/icons";
import { describeError, IconButton } from "../ui/primitives";
import { EmptyLine } from "../ui/QueryState";
import { MemberAvatar } from "./members";
import { mentionName, mentionToken, snippet } from "./room-model";

/** 菜单里的一项：「所有人」或一个活跃成员。 */
type MentionEntry =
	| { kind: "everyone"; token: string; label: string }
	| { kind: "member"; token: string; label: string; botId: string };

export interface RoomComposerHandle {
	/** 在光标处插入 `@名字 `，焦点交给输入框 */
	mention(name: string): void;
	focus(): void;
}

/** 房间输入框草稿的键（`useKeptDraft`）；侧栏据此看正在点名谁。 */
export const roomDraftKey = (roomId: string) => `room:${roomId}`;

export function RoomComposer({
	handle,
	room,
	nameOf,
	replyTo,
	replyAuthor,
	onCancelReply,
	disabled,
	anchor,
}: {
	handle?: Ref<RoomComposerHandle>;
	room: Room;
	nameOf: (botId: string) => string;
	replyTo: RoomMessage | null;
	/** 被回复那一行的作者显示名 */
	replyAuthor: string;
	onCancelReply: () => void;
	disabled: boolean;
	/** `@` 菜单的锚点（整块托盘） */
	anchor: RefObject<HTMLElement | null>;
}): ReactNode {
	const { t } = useTranslation();
	const post = usePostRoomMessage(room.id);
	const ime = useImeComposition();
	const ref = useRef<HTMLTextAreaElement>(null);
	const draftKey = roomDraftKey(room.id);
	const [text, setText] = useKeptDraft(draftKey, "");
	const [sending, sendDraft] = useKeptSend(draftKey, ref, ime.isComposing);
	const [caret, setCaret] = useState(0);
	const [expanded, toggleExpanded] = useExpandedInput(ref, setCaret);
	useGrowingInput(ref, text, expanded);
	const sendTitle = useSendTitle(t("rooms.send"));
	const secret = usePlainSecretPaste({
		inputRef: ref,
		text,
		setText,
		onCaret: setCaret,
	});
	// Esc 关掉时记下当时的文本；文本一变就重新允许打开（渲染期派生）
	const [dismissedAt, setDismissedAt] = useState<string | null>(null);
	if (dismissedAt !== null && dismissedAt !== text) setDismissedAt(null);
	const token = disabled ? null : mentionToken(text, caret);
	const open = token !== null && dismissedAt === null;
	const q = (token?.query ?? "").toLowerCase();
	const everyone = t("rooms.mention.everyoneToken");
	const entries = open
		? [
				{
					kind: "everyone" as const,
					token: everyone,
					label: t("rooms.mention.everyone"),
				},
				...room.members
					.filter((m) => m.active)
					.map((m) => {
						const name = nameOf(m.botId);
						return {
							kind: "member" as const,
							token: mentionName(name),
							label: name,
							botId: m.botId,
						};
					}),
			].filter(
				(e) =>
					!q ||
					e.label.toLowerCase().includes(q) ||
					e.token.toLowerCase().includes(q) ||
					(e.kind === "everyone" &&
						["everyone", "all", "所有人"].some((w) => w.startsWith(q))),
			)
		: [];
	// 高亮项按查询词记：查询变了回到第一项（渲染期派生）
	const [cursor, setCursor] = useState({ q, index: 0 });
	const active =
		cursor.q === q && cursor.index < entries.length ? cursor.index : 0;

	// 点了「回复」：焦点交给输入框
	useEffect(() => {
		if (replyTo) ref.current?.focus({ preventScroll: true });
	}, [replyTo]);

	const setAt = (next: string, at: number) => {
		setText(next);
		setCaret(at);
		requestAnimationFrame(() => {
			const el = ref.current;
			if (!el) return;
			el.focus({ preventScroll: true });
			el.setSelectionRange(at, at);
		});
	};
	const pick = (e: MentionEntry) => {
		if (!token) return;
		const after = text.slice(caret);
		const ins = `@${e.token}${/^\s/.test(after) ? "" : " "}`;
		setAt(text.slice(0, token.start) + ins + after, token.start + ins.length);
	};
	useImperativeHandle(handle, () => ({
		mention: (name) => {
			const at = ref.current?.selectionStart ?? text.length;
			const before = text.slice(0, at);
			const after = text.slice(at);
			const ins = `${/\S$/.test(before) ? " " : ""}@${mentionName(name)} `;
			setAt(before + ins + after.replace(/^ /, ""), at + ins.length);
		},
		focus: () => ref.current?.focus({ preventScroll: true }),
	}));
	const send = () => {
		const body = text.trim();
		if (!body || disabled || sending) return;
		if (secret.pending) return secret.focus();
		// 从放大编辑层发出：发出后回到输入坞
		if (expanded) toggleExpanded(false);
		void sendDraft(() =>
			post
				.mutateAsync({
					text: body,
					...(replyTo ? { replyToSeq: replyTo.seq } : {}),
				})
				.then(
					() => {
						onCancelReply();
						return true;
					},
					// 原因由 `post.error` 显示
					() => false,
				),
		).then(() => setCaret(ref.current?.selectionStart ?? 0));
	};

	const onKeyDown = (e: React.KeyboardEvent<HTMLTextAreaElement>) => {
		if (ime.shouldIgnoreKeyDown(e)) return;
		if (open) {
			if (e.key === "Escape") {
				e.preventDefault();
				setDismissedAt(text);
				return;
			}
			const accept = (e.key === "Enter" && !e.shiftKey) || e.key === "Tab";
			if (entries.length > 0) {
				const move = (d: number) => {
					e.preventDefault();
					setCursor({
						q,
						index: (active + d + entries.length) % entries.length,
					});
				};
				if (e.key === "ArrowDown") return move(1);
				if (e.key === "ArrowUp") return move(-1);
				if (accept) {
					e.preventDefault();
					const entry = entries[active];
					if (entry) pick(entry);
					return;
				}
			}
		}
		if (expanded && e.key === "Escape") {
			e.preventDefault();
			toggleExpanded(false);
			return;
		}
		if (e.key === "Escape" && replyTo && text === "") {
			e.preventDefault();
			onCancelReply();
			return;
		}
		if (isSendKey(e.nativeEvent)) {
			e.preventDefault();
			send();
		}
	};

	const canSend = !disabled && text.trim().length > 0 && !sending;
	const listId = `room-mention-${room.id}`;
	const reply = replyTo && (
		<div className="px-3 pt-3" data-testid="room-reply-bar">
			<div className="flex items-start gap-2 rounded-lg border border-border bg-panel py-1.5 pr-1.5 pl-3 shadow-xs">
				<Icon
					name="reply"
					size={14}
					aria-hidden
					className="mt-[3px] shrink-0 text-faint"
				/>
				<p className="min-w-0 flex-1 text-muted text-xs leading-5">
					<span className="font-medium text-fg">
						{t("rooms.replyingTo", { name: replyAuthor })}
					</span>{" "}
					<span className="line-clamp-2 break-words">
						{snippet(replyTo.text, 120)}
					</span>
				</p>
				<IconButton
					icon="close"
					box="xs"
					label={t("rooms.cancelReply")}
					onClick={onCancelReply}
				/>
			</div>
		</div>
	);
	const input = (
		<textarea
			ref={ref}
			rows={1}
			data-draft-kept=""
			value={text}
			disabled={disabled}
			aria-label={t("rooms.composerLabel")}
			aria-autocomplete="list"
			aria-controls={open ? listId : undefined}
			placeholder={
				disabled ? t("rooms.placeholderArchived") : t("rooms.placeholder")
			}
			className={`${composerInputClass(expanded, expanded ? INPUT_PAD : "px-1.5 py-1.5", "min-h-8")} disabled:cursor-not-allowed`}
			onChange={(e) => {
				setText(e.target.value);
				setCaret(e.target.selectionStart);
			}}
			onSelect={(e) => setCaret(e.currentTarget.selectionStart)}
			onKeyUp={(e) => setCaret(e.currentTarget.selectionStart)}
			onKeyDown={onKeyDown}
			onPaste={secret.onPaste}
			onCompositionStart={ime.onCompositionStart}
			onCompositionEnd={ime.onCompositionEnd}
			onBlur={ime.onBlur}
		/>
	);
	const sendKey = (
		<SendKey
			label={t("rooms.send")}
			title={sendTitle}
			disabled={!canSend}
			waiting={sending}
			onClick={send}
		/>
	);
	const failed = post.error && (
		<p role="alert" className="px-5 pb-2 text-err text-xs">
			{t("rooms.sendFailed")} · {describeError(post.error, t)}
		</p>
	);
	const menu = open && (
		<Floating
			// 放大时贴着编辑层的底栏（缺省锚点是父元素）
			anchor={expanded ? undefined : anchor}
			side="top"
			align="stretch"
			gap={8}
			maxHeight={9 * 32 + 40}
			bare
			data-testid="room-mention-menu"
			className="overflow-hidden"
		>
			<div className="shrink-0 border-[var(--glass-line)] border-b px-3 py-1 text-2xs text-faint">
				{t("rooms.mention.hint")}
			</div>
			<div
				id={listId}
				role="listbox"
				aria-label={t("rooms.mention.label")}
				className="min-h-0 flex-1 overflow-y-auto scroll-py-1 p-1"
			>
				{entries.length === 0 && (
					<div className="px-2">
						<EmptyLine>{t("rooms.mention.empty")}</EmptyLine>
					</div>
				)}
				{entries.map((e, i) => {
					const selected = i === active;
					const member =
						e.kind === "member"
							? room.members.find((m) => m.botId === e.botId)
							: undefined;
					return (
						<button
							key={e.kind === "member" ? e.botId : "everyone"}
							type="button"
							role="option"
							aria-selected={selected}
							data-mention={e.token}
							className={`flex h-8 w-full items-center gap-2 rounded-md px-2 text-left text-sm transition-colors duration-150 hover:bg-hover ${selected ? "bg-hover" : ""}`}
							// 不抢输入框焦点
							onMouseDown={(ev) => {
								ev.preventDefault();
								pick(e);
							}}
						>
							{member ? (
								<MemberAvatar member={member} size={20} />
							) : (
								<span className="inline-grid h-5 w-5 shrink-0 place-items-center rounded-full bg-raised text-muted ring-1 ring-border ring-inset">
									<Icon name="at" size={12} aria-hidden />
								</span>
							)}
							<span className="min-w-0 flex-1 truncate text-fg">{e.label}</span>
							<span className="shrink-0 text-faint text-xs">
								{e.kind === "everyone"
									? t("rooms.mention.everyoneHint")
									: member?.working
										? t("rooms.thinkingShort")
										: `@${e.token}`}
							</span>
						</button>
					);
				})}
			</div>
		</Floating>
	);
	return (
		<div data-testid="room-composer">
			{expanded ? (
				// 放大时输入坞被盖住：引用条、密钥询问与错误一起搬进编辑层
				<ExpandedEditor
					onCollapse={() => toggleExpanded(false)}
					footer={
						<>
							{menu}
							{sendKey}
						</>
					}
				>
					{secret.dialog}
					{reply}
					{input}
					{failed}
				</ExpandedEditor>
			) : (
				<>
					{secret.dialog}
					{reply}
				</>
			)}
			<div className="flex items-end gap-1 p-2.5">
				<div className="min-w-0 flex-1">{!expanded && input}</div>
				<div className="flex h-8 shrink-0 items-center">
					<IconButton
						icon="maximize"
						label={t("composerExpand.open")}
						disabled={disabled}
						onClick={() => toggleExpanded(true)}
					/>
					{sendKey}
				</div>
			</div>
			{!expanded && failed}
			{!expanded && menu}
		</div>
	);
}
