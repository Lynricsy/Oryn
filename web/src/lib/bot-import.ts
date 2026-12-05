/**
 * Bot 导入（M47）的纯逻辑：粘贴内容的本地检查、预览里的默认选择与导入请求的 `selection`、导出文件名。
 * 默认选择：每个 Bot 都导入；没导入过的技能与例程全选（导入过的服务端会跳过，不可选）；记忆默认不导；
 * 同名冲突默认「改名新建」（新建的 Bot 不碰现有的那个，主人可改成跳过）。
 */
import type {
	BotImportPreview,
	BotImportPreviewBot,
	BotImportSelection,
} from "../api/bot-import-queries";
import { PRIMARY_BOT_ID } from "./bots";

/** 包的大小上限（同服务端 `importer.MaxPackageBytes`）。 */
export const MAX_PACKAGE_BYTES = 2 << 20;

/** 本地检查粘贴的内容：空、超过 2 MiB、不是 JSON 时给出原因，否则交回解析结果（其余校验由服务端预览做）。 */
export function parsePackageText(
	text: string,
):
	| { ok: true; value: unknown }
	| { ok: false; reason: "empty" | "too_large" | "invalid_json" } {
	if (!text.trim()) return { ok: false, reason: "empty" };
	if (new TextEncoder().encode(text).length > MAX_PACKAGE_BYTES)
		return { ok: false, reason: "too_large" };
	try {
		return { ok: true, value: JSON.parse(text) };
	} catch {
		return { ok: false, reason: "invalid_json" };
	}
}

/** 一个 Bot 的选择。 */
export interface BotChoice {
	include: boolean;
	/** 选中的技能 / 例程 `key` */
	skills: string[];
	routines: string[];
	memory: boolean;
	conflict: "rename" | "skip";
}

/** 能导入记忆：有记忆，且不是合并进主 Bot（主 Bot 没有私有记忆）。 */
export function memoryImportable(b: BotImportPreviewBot): boolean {
	return (
		b.memoryCount > 0 &&
		!(b.status === "imported" && b.existingBotId === PRIMARY_BOT_ID)
	);
}

/** 预览的默认选择（按 Bot 的 `key`）。 */
export function initialChoices(
	preview: BotImportPreview,
): Record<string, BotChoice> {
	const out: Record<string, BotChoice> = {};
	for (const b of preview.bots)
		out[b.key] = {
			include: true,
			skills: b.skills.filter((s) => !s.imported).map((s) => s.key),
			routines: b.routines.filter((r) => !r.imported).map((r) => r.key),
			memory: false,
			conflict: "rename",
		};
	return out;
}

/** 这个 Bot 会不会真的导入：勾选了，且不是「同名冲突 → 跳过」。 */
export function willImport(
	b: BotImportPreviewBot,
	c: BotChoice | undefined,
): boolean {
	return (
		Boolean(c?.include) &&
		!(b.status === "name_conflict" && c?.conflict === "skip")
	);
}

/** 导入请求的 `selection`：技能与例程一律给出明确的列表（不用「省略 = 全部」），冲突策略只在同名时给。 */
export function buildSelection(
	preview: BotImportPreview,
	choices: Record<string, BotChoice>,
): BotImportSelection {
	const bots: BotImportSelection["bots"] = {};
	for (const b of preview.bots) {
		const c = choices[b.key];
		if (!c) continue;
		bots[b.key] = {
			include: c.include,
			skills: c.skills,
			routines: c.routines,
			memory: c.memory && memoryImportable(b),
			...(b.status === "name_conflict" ? { conflict: c.conflict } : {}),
		};
	}
	return { bots };
}

/** 导出文件名 `<名字>.oryn-bot.json`：去掉文件系统不认的字符，名字空时用 `bot`。 */
export function exportFileName(name: string): string {
	// biome-ignore lint/suspicious/noControlCharactersInRegex: 文件名里去掉控制字符
	const safe = name.replace(/[\\/:*?"<>|\u0000-\u001f]+/g, "-").trim();
	return `${safe.replace(/^[.-]+|[.-]+$/g, "") || "bot"}.oryn-bot.json`;
}
