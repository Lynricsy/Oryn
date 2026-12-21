/** 动作与输入框共用的键位格式；应用动作目录在 lib/actions。 */
import type { ComposerAction, SendKey } from "./composer";

/** 一个组合键。`mod` = mac 上的 ⌘、其它平台的 Ctrl（处理方两者都认）。 */
export interface KeyCombo {
	/** `KeyboardEvent.key` */
	key: string;
	/** `KeyboardEvent.code`（物理键位；数字键按它判） */
	code: string;
	mod?: boolean;
	shift?: boolean;
	alt?: boolean;
}

export type ComposerShortcutId =
	| "send"
	| "newline"
	| "steer"
	| "followUp"
	| "abortAndSend"
	| "abort"
	| "rewind";

export interface ComposerShortcut {
	id: ComposerShortcutId;
	/** `composerKeyAction` 给出的动作 */
	action: ComposerAction;
	/** 回合进行中才有的动作 */
	busy: boolean;
	/** 输入框为空时才有的动作 */
	empty?: boolean;
	combos: readonly KeyCombo[];
	/** 连按两次 */
	twice?: boolean;
}

const ENTER = { key: "Enter", code: "Enter" } as const;
const ESC = { key: "Escape", code: "Escape" } as const;

/** 输入框按键（随发送键设置）；映射见 lib/composer.ts 文件头的表。 */
export function composerShortcuts(send: SendKey): readonly ComposerShortcut[] {
	const s: KeyCombo = send === "mod" ? { ...ENTER, mod: true } : ENTER;
	return [
		{ id: "send", action: "prompt", busy: false, combos: [s] },
		{
			id: "newline",
			action: "newline",
			busy: false,
			combos: send === "mod" ? [ENTER] : [{ ...ENTER, shift: true }],
		},
		{ id: "steer", action: "steer", busy: true, combos: [s] },
		{
			id: "followUp",
			action: "follow_up",
			busy: true,
			combos: [send === "mod" ? { ...s, shift: true } : { ...s, mod: true }],
		},
		{
			id: "abortAndSend",
			action: "abort_and_prompt",
			busy: true,
			combos: [{ ...s, alt: true }],
		},
		{ id: "abort", action: "abort", busy: true, combos: [ESC], twice: true },
		{
			id: "rewind",
			action: "rewind",
			busy: false,
			empty: true,
			combos: [ESC],
			twice: true,
		},
	];
}

/** mac / iOS 显示 ⌘ ⇧ ⌥，其它平台显示 Ctrl+Shift+Alt。 */
export function isApplePlatform(): boolean {
	return (
		typeof navigator !== "undefined" &&
		/mac|iphone|ipad/i.test(navigator.platform || navigator.userAgent)
	);
}

const KEY_LABEL: Record<string, string> = {
	Escape: "Esc",
	Enter: "Enter",
	" ": "Space",
};

/** 组合键的显示文字：mac 按系统惯例 ⌥⇧⌘ 连写（`⇧⌘P`），其它平台 `Ctrl+Shift+P`。 */
export function formatCombo(c: KeyCombo, mac = isApplePlatform()): string {
	const k = KEY_LABEL[c.key] ?? c.key.toUpperCase();
	if (mac)
		return `${c.alt ? "⌥" : ""}${c.shift ? "⇧" : ""}${c.mod ? "⌘" : ""}${k}`;
	return [c.mod && "Ctrl", c.shift && "Shift", c.alt && "Alt", k]
		.filter(Boolean)
		.join("+");
}
