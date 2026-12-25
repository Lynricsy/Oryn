/**
 * 输入区的占位、粘贴与密钥处理（线程输入区与首页新建输入框共用）：
 * - 粘贴：先把 `\r\n?` 换成 `\n`；检测到密钥时对每个不同的值询问怎么保护（`SecretPasteDialog`，停靠在输入框上方），被保护的值换成密钥占位；
 *   超过 10 行或 1000 字折叠成粘贴占位（不弹窗）：输入框上方停靠发送方式面板（`PastePrompt`，不挡输入与发送），
 *   可改为包成 `<ATT>` 块、存为文件、展开为文本；附件条上的粘贴卡片点一下（`openPaste`）随时再打开。Ctrl/Cmd+Shift+V 原样粘贴：
 *   keydown 记下标志，下一次 paste 不做任何处理。
 * - 占位是一个整体：Backspace / Delete（含选区）、按词删除与手机输入法的删除（`beforeinput`）碰到占位时整块删；
 *   ← / → 一次跨过整个占位（Shift 时把整个占位并进选区）；点击、拖选、按词移动让光标或选区落进占位时吸附到边缘
 *   （`selectionchange`，拖动途中不动，松手后再吸附）；仍被原生编辑切坏的占位（整行删除、组字以外的漏网之鱼）由
 *   `onEdit` 修补：整块删掉，或把插进占位中间的字挪到它后面。附件占位被删时移除附件（`removeAttachments`），
 *   反之由调用方在移除附件时调 `dropAttachmentTokens`。
 * - 主动插入密钥：`openSecretDialog({ value?, name?, range? })`；选中文字后 Ctrl/Cmd+Shift+K 把选区转成密钥。
 * - 密钥询问排队：面板不是模态的，询问期间还能再粘贴（排在后面依次问，不覆盖前一个）；有询问待决时（`pending`）
 *   调用方不发送，改为 `focusPrompt()` 把焦点交给面板；再次主动插入也只聚焦已有的面板。
 * - 提及调色板经 `insertToken(spec, range?)` 插入提及占位。
 * - 编辑：`onEdit(next)` 写入正文，某附件的最后一个占位被编辑掉时移除该附件。
 * - 发送展开由调用方用发出的那份草稿快照做（`lib/composer-tokens.ts` 的 `expandTokens` + `attachmentRefs`）。
 * 草稿（文本 + 占位表）由调用方保存：`host.get()` 同步读最新值，`host.set()` 一次写入两者。
 */
import { useQueryClient } from "@tanstack/react-query";
import {
	type ClipboardEvent,
	type KeyboardEvent,
	type ReactNode,
	type RefObject,
	useEffect,
	useRef,
	useState,
} from "react";
import { flushSync } from "react-dom";
import { useTranslation } from "react-i18next";
import { ApiError, api, unwrap } from "../../api/client";
import {
	addToken,
	attachmentDisplay,
	type ComposerToken,
	collapsesPaste,
	deleteTokenAt,
	findTokens,
	type MentionTokenSpec,
	mentionToken,
	nextTokenNumber,
	normalizePaste,
	pasteDisplay,
	repairTokenEdit,
	replaceValues,
	secretDisplay,
	snapSelectionToTokens,
	spliceTokens,
	stepOverToken,
	stripTokens,
	type TokenTable,
	tokenLabel,
	tokensInText,
} from "../../lib/composer-tokens";
import { confirmAction } from "../../lib/confirm";
import {
	type DetectedSecretSpan,
	detectPastedSecrets,
} from "../../lib/secret-detect";
import { showToast } from "../../state/toasts";
import { describeError } from "../ui/primitives";
import type { AddedAttachment } from "./attachments-core";
import { type PasteChoice, PastePrompt } from "./PastePrompt";
import {
	type ChatSecret,
	type SecretChoice,
	type SecretOutcome,
	SecretPasteDialog,
	type SecretRequest,
	SecretSaveCancelled,
} from "./SecretPasteDialog";

export interface TokenDraft {
	text: string;
	tokens: TokenTable;
}

export interface TokenHost {
	get(): TokenDraft;
	set(next: TokenDraft): void;
	/** 放大编辑层开合时输入框换了一个节点，原生监听要跟着换 */
	expanded?: boolean;
	inputRef: RefObject<HTMLTextAreaElement | null>;
	/** 程序改了光标位置（菜单、灰字等依赖它的状态跟着更新）。 */
	onCaret?: (caret: number) => void;
	/** 线程级密钥直接绑定到的线程（首页没有，首次被引用时绑定）。 */
	threadId?: string;
	/** 当前项目：可把密钥存到项目作用域。 */
	projectId?: string;
	/** 「存为文件」交给附件上传；没有附件入口时不给（菜单里没有这一项）。 */
	addFiles?: (files: File[]) => void;
	/** 文本里的附件占位被整块删掉：移除对应附件。 */
	removeAttachments?: (keys: string[]) => void;
}

/** 插入位置：发起时的选区，草稿在此期间没变时用它，否则用输入框当前的选区（未聚焦时是末尾）。 */
interface Anchor {
	snapshot: string;
	start: number;
	end: number;
}

type PendingSecret = SecretRequest & {
	/** 队列里的序号（面板按它换新实例，名字、作用域不串到下一个询问）。 */
	id: number;
	finish: (outcome: SecretOutcome | null) => void;
};

/** 首页没有线程、Space 聊天之类可能没有项目：按调用方给的作用域保存。 */
async function createChatSecret(body: {
	value: string;
	scope: SecretChoice["scope"];
	name?: string;
	projectId?: string;
	threadId?: string;
	label?: string;
	overwrite?: boolean;
}): Promise<{ secret: ChatSecret; reused: boolean }> {
	return unwrap(api.POST("/api/v1/chat-secrets", { body }));
}

export interface SecretDialogOptions {
	/** 预填的值（选中文字转密钥）。 */
	value?: string;
	/** 预填的名字（提及调色板「新建密钥…」带来的查询）。 */
	name?: string;
	/** 确认后替换这段文字；不给时插在光标处。 */
	range?: TextRange;
}

/** 输入区拿到的占位处理入口（见文件头）。 */
export interface ComposerTokens {
	onPaste(e: ClipboardEvent<HTMLTextAreaElement>): void;
	/** 在键盘处理的最前面调用：处理了返回 true（调用方不再处理这次按键）。 */
	onKeyDown(e: KeyboardEvent<HTMLTextAreaElement>): boolean;
	/**
	 * 主动插入密钥（掩码输入对话框）：`value` 预填值、`name` 预填名字（给了就缺省存到全局）；
	 * `range` 给出时确认后替换这段文字（选中文字转密钥），否则插在光标处。
	 */
	openSecretDialog(opts?: SecretDialogOptions): void;
	/** 把 `[start, end)` 换成纯文本 `text`（不登记占位），光标放到其后（提及调色板改写 `@查询` 时用）。 */
	replaceRange(start: number, end: number, text: string): void;
	/** 提及调色板选中候选：插入提及占位；`range` 给出时替换这段文字（键入的 `@查询`）。 */
	insertToken(spec: MentionTokenSpec, range?: TextRange): void;
	insertAttachments(added: readonly AddedAttachment[]): void;
	dropAttachmentTokens(keys: readonly string[]): void;
	/** 打开某段折叠粘贴的发送方式面板（附件条上的粘贴卡片）。 */
	openPaste(token: ComposerToken): void;
	removeToken(token: ComposerToken): void;
	/**
	 * 输入框的编辑：写入正文（切坏的占位先修补，见文件头），某附件在草稿里的最后一个占位消失时移除附件。
	 * `composing` 为真（输入法组字途中）时不修补，免得打断组字。
	 */
	onEdit(next: string, composing?: boolean): void;
	/** 密钥询问面板（渲染在输入框上方）。 */
	dialogs: ReactNode;
	/** 有密钥询问待决：调用方不发送（发送前先 `focusPrompt()`）。 */
	pending: boolean;
	/** 把焦点交给待决的密钥询问面板（没有时什么也不做）。 */
	focusPrompt(): void;
}

export interface TextRange {
	start: number;
	end: number;
}

export function useComposerTokens(host: TokenHost): ComposerTokens {
	const { t } = useTranslation();
	const qc = useQueryClient();
	const hostRef = useRef(host);
	hostRef.current = host;
	/** Ctrl/Cmd+Shift+V 之后的下一次粘贴原样插入。 */
	const rawNext = useRef(false);
	const rawTimer = useRef<ReturnType<typeof setTimeout> | undefined>(undefined);
	/** `paste-N.md` 的序号（与粘贴占位共用，避免同一草稿里撞名）。 */
	const fileSeq = useRef(0);
	/** 待决的密钥询问（先来先问；面板只显示第一个）。 */
	const [secrets, setSecrets] = useState<readonly PendingSecret[]>([]);
	/** 同步可读的待决数（状态要到下一次渲染才更新）。 */
	const pendingCount = useRef(0);
	const secretSeq = useRef(0);
	const promptRef = useRef<HTMLElement>(null);
	/** 发送方式面板开着的那段粘贴（草稿里的编号）；占位不在输入框里了面板就不显示。 */
	const [pasteOpen, setPasteOpen] = useState<number | null>(null);
	/** 最近一次移动光标的方向键方向：随后的 `selectionchange` 按它吸附（按词移动落进占位时继续往同一方向走）。 */
	const moveBias = useRef<"start" | "end" | null>(null);

	/** 删掉 `[start, end)` 碰到的占位（整块）；没碰到返回 false。附件的最后一个占位被删时移除附件。 */
	const deleteTokens = (
		start: number,
		end: number,
		key: "Backspace" | "Delete",
	): boolean => {
		const { text, tokens } = hostRef.current.get();
		const r = deleteTokenAt(text, tokens, start, end, key);
		if (!r) return false;
		// 同一个占位在文本里别处还有时不移除附件
		const keys = r.removed.flatMap((x) =>
			(x.kind === "image" || x.kind === "file") &&
			!findTokens(r.text, tokens).some((s) => s.token === x)
				? [x.key]
				: [],
		);
		commit({ text: r.text, tokens }, r.caret);
		if (keys.length > 0) hostRef.current.removeAttachments?.(keys);
		return true;
	};

	// 原生事件：按词删除与手机输入法的删除只有 beforeinput（不发 Backspace 的 keydown），点击与拖选只有 selectionchange
	// biome-ignore lint/correctness/useExhaustiveDependencies: 只在挂上时接一次，处理函数经 hostRef 读最新草稿
	useEffect(() => {
		const el = hostRef.current.inputRef.current;
		if (!el) return;
		const synced = () => el.value === hostRef.current.get().text;
		const onBeforeInput = (e: InputEvent) => {
			// 不可取消的（部分安卓输入法）拦不住原生删除：这里改了草稿，原生删除还会再删一次相邻文字。
			// 交给原生行为，切坏的占位由 onEdit 修补
			if (e.isComposing || !e.cancelable || !synced()) return;
			const back =
				e.inputType.startsWith("delete") && e.inputType.endsWith("Backward");
			const fwd =
				e.inputType.startsWith("delete") && e.inputType.endsWith("Forward");
			if (!back && !fwd) return;
			// 整行删除交给原生行为（删掉的范围在这里算不出来），切坏的占位由 onEdit 修补
			if (e.inputType.includes("Line") && el.selectionStart === el.selectionEnd)
				return;
			if (
				deleteTokens(
					el.selectionStart,
					el.selectionEnd,
					back ? "Backspace" : "Delete",
				)
			)
				e.preventDefault();
		};
		let pointerDown = false;
		const snap = () => {
			if (pointerDown || document.activeElement !== el || !synced()) return;
			const { text, tokens } = hostRef.current.get();
			const { selectionStart: s, selectionEnd: end } = el;
			const [ns, ne] = snapSelectionToTokens(
				text,
				tokens,
				s,
				end,
				moveBias.current ?? "nearest",
			);
			moveBias.current = null;
			if (ns === s && ne === end) return;
			el.setSelectionRange(ns, ne, el.selectionDirection ?? "none");
			hostRef.current.onCaret?.(el.selectionDirection === "backward" ? ns : ne);
		};
		const onPointerDown = () => {
			pointerDown = true;
			moveBias.current = null;
		};
		const onPointerUp = () => {
			if (!pointerDown) return;
			pointerDown = false;
			snap();
		};
		el.addEventListener("beforeinput", onBeforeInput);
		el.addEventListener("pointerdown", onPointerDown);
		window.addEventListener("pointerup", onPointerUp);
		window.addEventListener("pointercancel", onPointerUp);
		document.addEventListener("selectionchange", snap);
		return () => {
			el.removeEventListener("beforeinput", onBeforeInput);
			el.removeEventListener("pointerdown", onPointerDown);
			window.removeEventListener("pointerup", onPointerUp);
			window.removeEventListener("pointercancel", onPointerUp);
			document.removeEventListener("selectionchange", snap);
		};
	}, [host.expanded]);

	/** 焦点交给询问面板：手动插入时是值输入框，粘贴询问时是「保护」。 */
	const focusPrompt = () =>
		promptRef.current
			?.querySelector<HTMLElement>(
				'[data-testid="secret-dialog-value"], [data-testid="secret-dialog-confirm"]',
			)
			?.focus({ preventScroll: true });

	const anchorNow = (): Anchor => {
		const el = hostRef.current.inputRef.current;
		const snapshot = hostRef.current.get().text;
		return {
			snapshot,
			start: el?.selectionStart ?? snapshot.length,
			end: el?.selectionEnd ?? snapshot.length,
		};
	};

	const resolveAnchor = (a: Anchor | null): [number, number] => {
		const text = hostRef.current.get().text;
		if (a && text === a.snapshot) return [a.start, a.end];
		const el = hostRef.current.inputRef.current;
		// 输入框的值还没跟上草稿（同一轮里刚换过正文）时它的选区不可信，插在末尾
		if (el && document.activeElement === el && el.value === text)
			return [el.selectionStart, el.selectionEnd];
		return [text.length, text.length];
	};

	/** 写入草稿并把光标放到 `caret`。下一帧之前用户已接着输入（正文变了）时不再挪光标，免得把它拽回插入点。 */
	const commit = (next: TokenDraft, caret: number) => {
		const h = hostRef.current;
		h.set(next);
		h.onCaret?.(caret);
		requestAnimationFrame(() => {
			const el = h.inputRef.current;
			if (!el || el.value !== next.text) return;
			// 还有密钥在等回答（同一次粘贴里的下一个值、排队的粘贴）：焦点留给面板
			if (pendingCount.current > 0) {
				focusPrompt();
				return;
			}
			el.focus({ preventScroll: true });
			el.setSelectionRange(caret, caret);
		});
	};

	/** 在锚点处换入一段文字（不补空格：粘贴的内容原样落在光标处）。 */
	const insertRaw = (a: Anchor | null, insert: string, tokens: TokenTable) => {
		const { text } = hostRef.current.get();
		const [s, e] = resolveAnchor(a);
		commit(
			{ text: text.slice(0, s) + insert + text.slice(e), tokens },
			s + insert.length,
		);
	};

	/** 在锚点处插入占位（与前后文字隔开一个空格）。 */
	const insertTokens = (
		a: Anchor | null,
		added: readonly ComposerToken[],
		tokens: TokenTable,
	) => {
		const { text } = hostRef.current.get();
		const [s, e] = resolveAnchor(a);
		const r = spliceTokens(
			text,
			s,
			e,
			added.map((x) => x.display),
		);
		commit({ text: r.text, tokens }, r.caret);
	};

	/** 排进询问队列；回答后出队并交回结果（两次粘贴各问各的，不互相覆盖）。 */
	const askSecret = (req: SecretRequest) =>
		new Promise<SecretOutcome | null>((resolve) => {
			const id = ++secretSeq.current;
			pendingCount.current++;
			const item: PendingSecret = {
				...req,
				id,
				finish: (outcome) => {
					pendingCount.current--;
					setSecrets((q) => q.filter((x) => x.id !== id));
					resolve(outcome);
				},
			};
			setSecrets((q) => [...q, item]);
		});

	/** 保存一个密钥：同名不同值（409）时问是否覆盖；没同意就撤回（对话框保持打开）。 */
	const saveSecret = async (
		value: string,
		choice: SecretChoice,
		label: string | undefined,
	) => {
		const h = hostRef.current;
		const body = {
			value,
			scope: choice.scope,
			...(choice.name ? { name: choice.name } : {}),
			...(h.projectId ? { projectId: h.projectId } : {}),
			...(choice.scope === "thread" && h.threadId
				? { threadId: h.threadId }
				: {}),
			...(label ? { label } : {}),
		};
		let r: { secret: ChatSecret; reused: boolean };
		try {
			r = await createChatSecret(body);
		} catch (e) {
			if (!(e instanceof ApiError && e.code === "chat_secret_exists")) throw e;
			const ok = await confirmAction({
				title: t("composerPaste.secret.overwriteTitle", { id: choice.name }),
				body: t("composerPaste.secret.overwriteBody", { id: choice.name }),
				action: t("composerPaste.secret.overwrite"),
				danger: true,
			});
			if (!ok) throw new SecretSaveCancelled();
			r = await createChatSecret({ ...body, overwrite: true });
		}
		if (r.secret.scope !== "thread")
			void qc.invalidateQueries({ queryKey: ["chat-secrets"] });
		return r;
	};

	/** 把保存好的密钥登记进占位表（同一密钥复用已有的占位）。 */
	const secretToken = (
		tokens: TokenTable,
		s: ChatSecret,
	): { tokens: TokenTable; token: ComposerToken } => {
		const n =
			s.scope === "thread" ? nextTokenNumber(tokens, ["secret"]) : undefined;
		return addToken(tokens, {
			kind: "secret",
			display: secretDisplay(s.id, n),
			id: s.id,
			...(n !== undefined ? { n } : {}),
		});
	};

	const noteReused = (token: ComposerToken) =>
		showToast({
			text: t("composerPaste.secret.reused", {
				name: tokenLabel(token.display),
			}),
		});

	/** 处理一次需要接管的文字粘贴（已 preventDefault）。 */
	const processPaste = async (
		anchor: Anchor,
		text: string,
		spans: readonly DetectedSecretSpan[],
	) => {
		// 1. 密钥：每个不同的值问一次；被保护的值换成密钥占位
		const saved = new Map<string, { secret: ChatSecret; reused: boolean }>();
		const values = [...new Set(spans.map((s) => s.value))];
		for (const [i, value] of values.entries()) {
			const span = spans.find((s) => s.value === value);
			if (!span) continue;
			const out = await askSecret({
				mode: "paste",
				value,
				secretKind: span.secretKind,
				label: span.label,
				suggestedName: span.suggestedName,
				index: i + 1,
				total: values.length,
			});
			if (out?.kind === "saved") saved.set(value, out);
		}
		let tokens = hostRef.current.get().tokens;
		const display = new Map<string, string>();
		for (const [value, r] of saved) {
			const added = secretToken(tokens, r.secret);
			tokens = added.tokens;
			display.set(value, added.token.display);
			if (r.reused) noteReused(added.token);
		}
		// 被保护的值在整段粘贴里的每一处都换成占位（不只检测器报出的那几处）
		const body = replaceValues(text, display);
		// 2. 长文本：折叠成占位（发送方式在卡片上改）
		if (!collapsesPaste(text)) {
			insertRaw(anchor, body, tokens);
			return;
		}
		const n = Math.max(nextTokenNumber(tokens, ["paste"]), fileSeq.current + 1);
		const added = addToken(tokens, {
			kind: "paste",
			display: pasteDisplay(n),
			n,
			text: body,
			wrapped: false,
		});
		// 图标会压住紧挨着的字，隔开一个空格；前面是引号、括号等的不隔，免得改了代码的意思
		const before = hostRef.current
			.get()
			.text.slice(0, resolveAnchor(anchor)[0]);
		const gap = /[\p{L}\p{N}]$/u.test(before) ? " " : "";
		insertRaw(anchor, gap + added.token.display, added.tokens);
		// 发送方式在输入框上方的面板里问（缺省折叠，已经生效；不挡输入也不挡发送）
		setPasteOpen(n);
	};

	const onPaste = (e: ClipboardEvent<HTMLTextAreaElement>) => {
		if (e.defaultPrevented) return;
		if (rawNext.current) {
			// 原样粘贴：交给浏览器默认行为
			rawNext.current = false;
			clearTimeout(rawTimer.current);
			return;
		}
		const raw = e.clipboardData.getData("text/plain");
		if (!raw) return;
		const text = normalizePaste(raw);
		const spans = detectPastedSecrets(text);
		if (spans.length === 0 && !collapsesPaste(text)) return;
		e.preventDefault();
		const anchor = anchorNow();
		void processPaste(anchor, text, spans).catch((err: unknown) =>
			showToast({
				tone: "err",
				text: t("composerPaste.failed", { why: describeError(err, t) }),
			}),
		);
	};

	const openSecretDialog = (opts: SecretDialogOptions = {}) => {
		// 已有询问在等：不再叠一个，焦点交给它
		if (pendingCount.current > 0) {
			focusPrompt();
			return;
		}
		const a = anchorNow();
		const anchor = opts.range ? { ...a, ...opts.range } : a;
		void askSecret({
			mode: "manual",
			...(opts.value !== undefined ? { prefill: opts.value } : {}),
			...(opts.name !== undefined ? { name: opts.name } : {}),
		}).then((out) => {
			if (out?.kind !== "saved") {
				// 取消：焦点回到输入框（面板里的控件已随面板卸载）
				hostRef.current.inputRef.current?.focus({ preventScroll: true });
				return;
			}
			const added = secretToken(hostRef.current.get().tokens, out.secret);
			if (out.reused) noteReused(added.token);
			insertTokens(anchor, [added.token], added.tokens);
		});
	};

	const replaceRange = (start: number, end: number, text: string) => {
		const cur = hostRef.current.get();
		commit(
			{
				text: cur.text.slice(0, start) + text + cur.text.slice(end),
				tokens: cur.tokens,
			},
			start + text.length,
		);
	};

	/** 在键盘处理的最前面调用：处理了返回 true（调用方不再处理这次按键）。 */
	const onKeyDown = (e: KeyboardEvent<HTMLTextAreaElement>): boolean => {
		const mod = e.ctrlKey || e.metaKey;
		const key = e.key.toLowerCase();
		if (mod && e.shiftKey && !e.altKey && key === "v") {
			rawNext.current = true;
			clearTimeout(rawTimer.current);
			// 没有随后的 paste（剪贴板没有文字、浏览器另有用途）时不留着标志
			rawTimer.current = setTimeout(() => {
				rawNext.current = false;
			}, 1000);
			return false;
		}
		const el = e.currentTarget;
		if (mod && e.shiftKey && !e.altKey && key === "k") {
			const { selectionStart: s, selectionEnd: end } = el;
			if (s === end) return false;
			e.preventDefault();
			openSecretDialog({
				value: el.value.slice(s, end),
				range: { start: s, end },
			});
			return true;
		}
		if (
			(e.key === "Backspace" || e.key === "Delete") &&
			!mod &&
			!e.altKey &&
			!e.nativeEvent.isComposing
		) {
			if (!deleteTokens(el.selectionStart, el.selectionEnd, e.key))
				return false;
			e.preventDefault();
			return true;
		}
		if (
			(e.key === "ArrowLeft" || e.key === "ArrowRight") &&
			!e.nativeEvent.isComposing
		) {
			const dir = e.key === "ArrowRight" ? 1 : -1;
			// 按词 / 按行移动交给原生行为，落进占位时 selectionchange 往同一方向吸附
			moveBias.current = dir === 1 ? "end" : "start";
			if (mod || e.altKey) return false;
			const { text, tokens } = hostRef.current.get();
			if (el.value !== text) return false;
			const { selectionStart: s, selectionEnd: end } = el;
			if (!e.shiftKey) {
				// 有选区时原生行为把光标收到选区一端（两端不会在占位里）
				if (s !== end) return false;
				const to = stepOverToken(text, tokens, s, dir);
				if (to === null) return false;
				e.preventDefault();
				el.setSelectionRange(to, to);
				hostRef.current.onCaret?.(to);
				return true;
			}
			const backward = s !== end && el.selectionDirection === "backward";
			const anchor = backward ? end : s;
			const focus = backward ? s : end;
			const to = stepOverToken(text, tokens, focus, dir);
			if (to === null) return false;
			e.preventDefault();
			if (to < anchor) el.setSelectionRange(to, anchor, "backward");
			else el.setSelectionRange(anchor, to, "forward");
			hostRef.current.onCaret?.(to);
			return true;
		}
		if (
			e.key === "ArrowUp" ||
			e.key === "ArrowDown" ||
			e.key === "Home" ||
			e.key === "End"
		)
			moveBias.current = null;
		return false;
	};

	/** 新加入的附件：正文里有指代它的写法就换成占位，否则在光标处（未聚焦时在末尾）插入。 */
	const insertAttachments = (added: readonly AddedAttachment[]) => {
		if (added.length === 0) return;
		const before = hostRef.current.get();
		let { text, tokens } = before;
		const list: ComposerToken[] = [];
		for (const a of added) {
			const kind = a.image ? "image" : "file";
			const n = nextTokenNumber(tokens, ["image", "file"]);
			const r = addToken(tokens, {
				kind,
				display: attachmentDisplay(kind, n, a.name),
				key: a.key,
				n,
			});
			tokens = r.tokens;
			const { ref } = a;
			if (!ref || !text.includes(ref)) {
				list.push(r.token);
				continue;
			}
			// 一次放回几条消息时各有各的 #1：按先后各认一处
			const shared = added.some((x) => x !== a && x.ref === ref);
			text = shared
				? text.replace(ref, () => r.token.display)
				: text.split(ref).join(r.token.display);
		}
		if (text !== before.text) commit({ text, tokens }, text.length);
		if (list.length > 0) insertTokens(null, list, tokens);
	};

	/** 附件被移除（附件条的 ×、发送后摘出）：去掉文本里它们的占位。 */
	const dropAttachmentTokens = (keys: readonly string[]) => {
		if (keys.length === 0) return;
		const { text, tokens } = hostRef.current.get();
		const drop = (x: ComposerToken) =>
			(x.kind === "image" || x.kind === "file") && keys.includes(x.key);
		if (!tokens.some(drop)) return;
		hostRef.current.set({
			text: stripTokens(text, tokens, drop),
			tokens: tokens.filter((x) => !drop(x)),
		});
	};

	/** 提及调色板选中候选：插入提及占位；`range` 给出时替换这段文字（键入的 `@查询`）。 */
	const insertToken = (
		spec: MentionTokenSpec,
		range?: { start: number; end: number },
	) => {
		const r = addToken(hostRef.current.get().tokens, mentionToken(spec));
		const a = anchorNow();
		insertTokens(range ? { ...a, ...range } : a, [r.token], r.tokens);
	};

	/** 折叠的粘贴展开成可编辑文本（其中的密钥占位保留）。 */
	const expandPaste = (token: ComposerToken) => {
		if (token.kind !== "paste") return;
		const { text, tokens } = hostRef.current.get();
		const spans = findTokens(text, tokens).filter((s) => s.token === token);
		const first = spans[0];
		if (!first) return;
		let out = text;
		for (const s of [...spans].reverse())
			out = out.slice(0, s.start) + token.text + out.slice(s.end);
		commit(
			{ text: out, tokens: tokens.filter((x) => x !== token) },
			first.start + token.text.length,
		);
	};

	const setPasteWrapped = (token: ComposerToken, wrapped: boolean) => {
		if (token.kind !== "paste" || token.wrapped === wrapped) return;
		const cur = hostRef.current.get();
		hostRef.current.set({
			text: cur.text,
			tokens: cur.tokens.map((x) => (x === token ? { ...token, wrapped } : x)),
		});
	};

	const canPasteToFile = (token: ComposerToken) =>
		token.kind === "paste" &&
		hostRef.current.addFiles !== undefined &&
		!tokensInText(token.text, hostRef.current.get().tokens).some(
			(x) => x.kind === "secret",
		);

	const pasteToFile = (token: ComposerToken) => {
		if (token.kind !== "paste" || !canPasteToFile(token)) return;
		const h = hostRef.current;
		const { text, tokens } = h.get();
		const spans = findTokens(text, tokens).filter((s) => s.token === token);
		const first = spans[0];
		if (!first) return;
		let out = text;
		for (const s of [...spans].reverse())
			out = out.slice(0, s.start) + out.slice(s.end);
		fileSeq.current = Math.max(fileSeq.current, token.n);
		// 附件占位插在光标处：先同步写出去掉粘贴占位的正文，再把光标放回原处
		flushSync(() =>
			h.set({ text: out, tokens: tokens.filter((x) => x !== token) }),
		);
		const el = h.inputRef.current;
		if (el) {
			el.focus({ preventScroll: true });
			el.setSelectionRange(first.start, first.start);
		}
		h.onCaret?.(first.start);
		h.addFiles?.([
			new File([token.text], `paste-${token.n}.md`, { type: "text/markdown" }),
		]);
	};

	/** 删掉文本里的某个占位（卡片上的 ×）。 */
	const removeToken = (token: ComposerToken) => {
		const { text, tokens } = hostRef.current.get();
		hostRef.current.set({
			text: stripTokens(text, tokens, (x) => x === token),
			tokens: tokens.filter((x) => x !== token),
		});
		if (token.kind === "image" || token.kind === "file")
			hostRef.current.removeAttachments?.([token.key]);
	};

	/**
	 * 输入框的编辑（打字、剪切、粘贴替换选区、整段替换、输入法）：写入正文；某附件在草稿里的最后一个占位
	 * 因此消失时，从表里去掉它并移除附件。程序放回正文（回退、恢复）不走这里，不会误删附件。
	 */
	const onEdit = (input: string, composing = false) => {
		const { text, tokens } = hostRef.current.get();
		const repaired = composing ? null : repairTokenEdit(text, input, tokens);
		const next = repaired ? repaired.text : input;
		const isAtt = (x: ComposerToken) => x.kind === "image" || x.kind === "file";
		const before = tokensInText(text, tokens).filter(isAtt);
		const after =
			before.length > 0 ? new Set(tokensInText(next, tokens)) : undefined;
		const gone = after ? before.filter((x) => !after.has(x)) : [];
		hostRef.current.set({
			text: next,
			tokens:
				gone.length > 0 ? tokens.filter((x) => !gone.includes(x)) : tokens,
		});
		const keys = gone.flatMap((x) => (isAtt(x) && "key" in x ? [x.key] : []));
		if (keys.length > 0) hostRef.current.removeAttachments?.(keys);
		if (repaired) {
			// 输入框的值与草稿不同了：等它跟上再放光标（同 commit）
			hostRef.current.onCaret?.(repaired.caret);
			requestAnimationFrame(() => {
				const el = hostRef.current.inputRef.current;
				if (el && el.value === next)
					el.setSelectionRange(repaired.caret, repaired.caret);
			});
		}
	};

	const openPaste = (token: ComposerToken) => {
		if (token.kind === "paste") setPasteOpen(token.n);
	};

	const choosePaste = (token: ComposerToken, choice: PasteChoice) => {
		setPasteOpen(null);
		if (choice === "fold" || choice === "wrap") {
			setPasteWrapped(token, choice === "wrap");
			hostRef.current.inputRef.current?.focus({ preventScroll: true });
		} else if (choice === "file") pasteToFile(token);
		else expandPaste(token);
	};

	const secret = secrets[0];
	// 粘贴面板：密钥询问优先（同一时间只停一个面板）；对应的占位还在输入框里才显示
	const draft = host.get();
	const paste =
		!secret && pasteOpen !== null
			? tokensInText(draft.text, draft.tokens).find(
					(x) => x.kind === "paste" && x.n === pasteOpen,
				)
			: undefined;
	const dialogs: ReactNode = secret ? (
		<SecretPasteDialog
			key={secret.id}
			rootRef={promptRef}
			request={secret}
			projectAvailable={host.projectId !== undefined}
			save={saveSecret}
			finish={secret.finish}
		/>
	) : paste?.kind === "paste" ? (
		<PastePrompt
			key={paste.n}
			token={paste}
			canToFile={canPasteToFile(paste)}
			onChoose={(c) => choosePaste(paste, c)}
			onClose={() => {
				setPasteOpen(null);
				hostRef.current.inputRef.current?.focus({ preventScroll: true });
			}}
		/>
	) : null;

	return {
		onPaste,
		onKeyDown,
		openSecretDialog,
		replaceRange,
		insertToken,
		insertAttachments,
		dropAttachmentTokens,
		openPaste,
		removeToken,
		onEdit,
		dialogs,
		pending: secrets.length > 0,
		focusPrompt,
	};
}
