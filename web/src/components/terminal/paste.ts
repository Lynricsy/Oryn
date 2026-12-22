/**
 * 终端粘贴的唯一入口 `confirmPaste`：右键菜单、按键条、`Ctrl+Shift+V` 与原生 paste 事件（⌘V、中键）都走这里。
 * 单行且末尾没有换行时直接粘贴；否则交给预览确认（`PasteConfirm.tsx` 渲染）。最终一律经 `term.paste()`，
 * 保留 bracketed paste 与 TUI 的输入语义。
 *
 * 安全约束：终端没开 bracketed paste 时，每个 CR/LF 都会让前面的行立即执行，所以默认的「插入（不执行）」
 * 不会把含 CR/LF 的文本写进 PTY；只有用户明确点「执行」才会。
 * 含控制字符（Tab、CR、LF 除外）的内容也进预览，预览里先去掉它们：ESC 能伪造 bracketed paste 的结束符
 * （xterm 不过滤）跳出整块粘贴，Ctrl+O 之类的键也能直接执行。
 */
import { createStore } from "zustand/vanilla";
import { terminalHub } from "../../state/terminals";

export interface PasteTarget {
	/** 预览里显示的目标终端名。 */
	name: string;
	/** 终端当前是否开启 bracketed paste（写入前会再查一次：预览期间程序可能切换）。 */
	bracketed(): boolean;
	/** `term.paste()`：开启 bracketed paste 时整块包起来，换行转成 CR。 */
	paste(text: string): void;
	/** 回车键（「执行」时在粘贴后按一次）。 */
	enter(): void;
}

export type PasteOutcome = "pasted" | "inserted" | "executed" | "cancelled";
export type PasteChoice = "insert" | "execute" | "cancel";

interface PendingPaste {
	id: number;
	text: string;
	target: PasteTarget;
	resolve: (outcome: PasteOutcome) => void;
}

export const pasteStore = createStore<{ pending: PendingPaste | null }>(() => ({
	pending: null,
}));

const NEWLINE = /[\r\n]/;
let seq = 0;

export function stripTrailingNewlines(text: string): string {
	return text.replace(/[\r\n]+$/, "");
}

/** 去掉 C0 / C1 控制字符与 DEL，保留 Tab、CR、LF。 */
export function stripControls(text: string): string {
	let out = "";
	for (const ch of text) {
		const code = ch.charCodeAt(0);
		const control =
			(code < 0x20 && code !== 9 && code !== 10 && code !== 13) ||
			(code >= 0x7f && code <= 0x9f);
		if (!control) out += ch;
	}
	return out;
}

/** 「插入（不执行）」是否安全：去掉末尾换行后非空、不含控制字符，且未开 bracketed paste 时不再含换行。 */
export function canInsert(text: string, bracketed: boolean): boolean {
	const body = stripTrailingNewlines(text);
	return (
		body !== "" &&
		stripControls(body) === body &&
		(bracketed || !NEWLINE.test(body))
	);
}

export function confirmPaste(
	text: string,
	target: PasteTarget,
): Promise<PasteOutcome> {
	if (!text) return Promise.resolve("cancelled");
	if (!NEWLINE.test(text) && stripControls(text) === text) {
		target.paste(text);
		return Promise.resolve("pasted");
	}
	// 同时只有一个预览：新的请求先把旧的按取消结算
	settlePaste("cancel", "");
	return new Promise((resolve) => {
		pasteStore.setState({ pending: { id: ++seq, text, target, resolve } });
	});
}

/** 预览的结算；`text` 是用户编辑后的内容。插入不安全时不写入、预览保持打开，返回 false。 */
export function settlePaste(choice: PasteChoice, text: string): boolean {
	const pending = pasteStore.getState().pending;
	if (!pending) return false;
	const body = stripTrailingNewlines(stripControls(text));
	if (choice === "insert") {
		if (!canInsert(text, pending.target.bracketed())) return false;
		pending.target.paste(body);
	} else if (choice === "execute") {
		if (body) pending.target.paste(body);
		pending.target.enter();
	}
	pasteStore.setState({ pending: null });
	pending.resolve(
		choice === "insert"
			? "inserted"
			: choice === "execute"
				? "executed"
				: "cancelled",
	);
	return true;
}

export function pasteTarget(
	threadId: string,
	terminalId: string,
): PasteTarget | null {
	const term = terminalHub.session(threadId, terminalId)?.term;
	const paste = term?.paste?.bind(term);
	if (!term || !paste) return null;
	const info = terminalHub.store(threadId).getState().terminals[
		terminalId
	]?.info;
	return {
		name: info ? info.title || info.kind : terminalId,
		bracketed: () => term.bracketedPaste?.() ?? false,
		paste,
		enter: () => terminalHub.input(threadId, terminalId, "\r"),
	};
}

/** 读剪贴板粘贴到指定终端（右键菜单与按键条）。 */
export async function pasteIntoTerminal(
	threadId: string,
	terminalId: string,
): Promise<void> {
	let text: string;
	try {
		text = await navigator.clipboard.readText();
	} catch {
		// 未授权读取剪贴板
		return;
	}
	const target = pasteTarget(threadId, terminalId);
	if (target) await confirmPaste(text, target);
}
