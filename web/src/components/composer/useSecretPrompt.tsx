/**
 * 粘贴密钥时「先问一句怎么保护」：询问排队、面板与焦点。主输入框（`useComposerTokens`）、房间输入框与提问的表单共用。
 * 面板不是模态的，询问期间还能再粘贴（排在后面依次问，不覆盖前一个）；有询问待决时（`pending`）调用方不发送。
 */

import type { TFunction } from "i18next";
import {
	type ClipboardEvent,
	type ReactNode,
	type RefObject,
	useRef,
	useState,
} from "react";
import { flushSync } from "react-dom";
import { useTranslation } from "react-i18next";
import {
	addToken,
	expandTokens,
	normalizePaste,
	replaceValues,
	secretDisplay,
	type TokenTable,
} from "../../lib/composer-tokens";
import {
	type DetectedSecretSpan,
	detectPastedSecrets,
} from "../../lib/secret-detect";
import { showToast } from "../../state/toasts";
import { describeError } from "../ui/primitives";
import {
	type ChatSecret,
	type SecretOutcome,
	SecretPasteDialog,
	type SecretRequest,
} from "./SecretPasteDialog";
import { useSaveChatSecret } from "./useSaveChatSecret";

type PendingSecret = SecretRequest & {
	/** 队列里的序号（面板按它换新实例，名字、作用域不串到下一个询问）。 */
	id: number;
	finish: (outcome: SecretOutcome | null) => void;
};

export interface SecretPrompt {
	/** 排进询问队列；回答后出队并交回结果（两次粘贴各问各的，不互相覆盖）。 */
	ask(req: SecretRequest): Promise<SecretOutcome | null>;
	/** 对粘贴里每个不同的值问一次，交回保存好的；有一个被取消就停下，返回 null。 */
	askPasted(
		spans: readonly DetectedSecretSpan[],
	): Promise<Map<string, { secret: ChatSecret; reused: boolean }> | null>;
	/** 询问面板（渲染在输入框上方）；没有待决的询问时为 null。 */
	dialog: ReactNode;
	pending: boolean;
	/** 同步可读的「有询问待决」（`pending` 要到下一次渲染才更新）。 */
	waiting(): boolean;
	/** 把焦点交给面板：手动插入时是值输入框，粘贴询问时是「保护」，还缺名字时是名字输入框。 */
	focus(): void;
}

export function useSecretPrompt(host: {
	threadId?: string;
	projectId?: string;
	/** 多个对话共用的输入框（房间）：没有「仅本线程」，关掉面板是取消这次粘贴。 */
	shared?: boolean;
}): SecretPrompt {
	const save = useSaveChatSecret(host);
	/** 待决的密钥询问（先来先问；面板只显示第一个）。 */
	const [queue, setQueue] = useState<readonly PendingSecret[]>([]);
	const count = useRef(0);
	const seq = useRef(0);
	const rootRef = useRef<HTMLElement>(null);

	const ask = (req: SecretRequest) =>
		new Promise<SecretOutcome | null>((resolve) => {
			const id = ++seq.current;
			count.current++;
			const item: PendingSecret = {
				...req,
				id,
				finish: (outcome) => {
					count.current--;
					setQueue((q) => q.filter((x) => x.id !== id));
					resolve(outcome);
				},
			};
			setQueue((q) => [...q, item]);
		});

	const askPasted = async (spans: readonly DetectedSecretSpan[]) => {
		const saved = new Map<string, { secret: ChatSecret; reused: boolean }>();
		const values = [...new Set(spans.map((s) => s.value))];
		for (const [i, value] of values.entries()) {
			const span = spans.find((s) => s.value === value);
			if (!span) continue;
			const out = await ask({
				mode: "paste",
				value,
				secretKind: span.secretKind,
				label: span.label,
				suggestedName: span.suggestedName,
				index: i + 1,
				total: values.length,
			});
			if (!out) return null;
			if (out.kind === "saved") saved.set(value, out);
		}
		return saved;
	};

	const first = queue[0];
	return {
		ask,
		askPasted,
		dialog: first ? (
			<SecretPasteDialog
				key={first.id}
				rootRef={rootRef}
				request={first}
				threadAvailable={!host.shared}
				projectAvailable={host.projectId !== undefined}
				save={save}
				finish={first.finish}
			/>
		) : null,
		pending: queue.length > 0,
		waiting: () => count.current > 0,
		focus: () =>
			rootRef.current
				?.querySelector<HTMLElement>(
					'[data-testid="secret-dialog-value"], [data-testid="secret-dialog-confirm"]:not(:disabled), [data-testid="secret-dialog-name"]',
				)
				?.focus({ preventScroll: true }),
	};
}

/** 纯文字输入框里的粘贴：接在 `before` 后面，被保护的值写成 `@s:<名字>`。返回到粘贴末尾为止的文字。 */
export function withSecretRefs(
	before: string,
	pasted: string,
	saved: ReadonlyMap<string, { secret: ChatSecret; reused: boolean }>,
	t: TFunction,
): string {
	let tokens: TokenTable = [];
	const display = new Map<string, string>();
	for (const [value, { secret, reused }] of saved) {
		const added = addToken(tokens, {
			kind: "secret",
			display: secretDisplay(secret.id),
			id: secret.id,
		});
		tokens = added.tokens;
		display.set(value, added.token.display);
		if (reused)
			showToast({
				text: t("composerPaste.secret.reused", { name: secret.id }),
			});
	}
	const head = expandTokens(before + replaceValues(pasted, display), tokens);
	// 引用后面紧挨着字就认不出来：总是隔开一个空格
	return /@s:[a-z0-9._-]+$/.test(head) ? `${head} ` : head;
}

/**
 * 只有纯文字的输入框（房间）接上同一个提醒：粘贴里有密钥时先问，被保护的值直接写成 `@s:<名字>`，
 * 与主输入框发出去的写法相同。没有密钥的粘贴交给浏览器。
 */
export function usePlainSecretPaste(host: {
	inputRef: RefObject<HTMLTextAreaElement | null>;
	text: string;
	setText: (next: string) => void;
	onCaret: (at: number) => void;
}): Pick<SecretPrompt, "dialog" | "pending" | "focus"> & {
	onPaste(e: ClipboardEvent<HTMLTextAreaElement>): void;
} {
	const { t } = useTranslation();
	const prompt = useSecretPrompt({ shared: true });
	const hostRef = useRef(host);
	hostRef.current = host;

	const insert = async (
		pasted: string,
		spans: readonly DetectedSecretSpan[],
	) => {
		const el = host.inputRef.current;
		const at = {
			text: host.text,
			start: el?.selectionStart ?? host.text.length,
			end: el?.selectionEnd ?? host.text.length,
		};
		const saved = await prompt.askPasted(spans);
		const h = hostRef.current;
		if (!saved) {
			h.inputRef.current?.focus({ preventScroll: true });
			return;
		}
		// 询问期间接着写了别的：插在末尾
		const [start, end] =
			h.text === at.text ? [at.start, at.end] : [h.text.length, h.text.length];
		const head = withSecretRefs(h.text.slice(0, start), pasted, saved, t);
		const caret = head.length;
		flushSync(() => h.setText(head + h.text.slice(end)));
		h.onCaret(caret);
		const input = h.inputRef.current;
		if (prompt.waiting()) return prompt.focus();
		input?.focus({ preventScroll: true });
		input?.setSelectionRange(caret, caret);
	};

	return {
		dialog: prompt.dialog,
		pending: prompt.pending,
		focus: prompt.focus,
		onPaste: (e) => {
			const text = normalizePaste(e.clipboardData.getData("text/plain"));
			const spans = detectPastedSecrets(text);
			if (spans.length === 0) return;
			e.preventDefault();
			void insert(text, spans).catch((err: unknown) =>
				showToast({
					tone: "err",
					text: t("composerPaste.failed", { why: describeError(err, t) }),
				}),
			);
		},
	};
}
