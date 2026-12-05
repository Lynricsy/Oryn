/**
 * Bot 导入的纯逻辑（M47）：本地检查、默认选择与 `selection`、导出文件名。
 */
import { describe, expect, it } from "vitest";
import type { BotImportPreview } from "../api/bot-import-queries";
import {
	buildSelection,
	exportFileName,
	initialChoices,
	MAX_PACKAGE_BYTES,
	memoryImportable,
	parsePackageText,
	willImport,
} from "./bot-import";
import { PRIMARY_BOT_ID } from "./bots";

const bot = (
	over: Partial<BotImportPreview["bots"][number]>,
): BotImportPreview["bots"][number] => ({
	key: "id:a",
	status: "new",
	name: "A",
	persona: "",
	skills: [],
	routines: [],
	memoryCount: 0,
	secrets: [],
	warnings: [],
	...over,
});

const PREVIEW: BotImportPreview = {
	warnings: [],
	bots: [
		bot({
			key: "id:a",
			memoryCount: 2,
			skills: [
				{
					key: "s1",
					name: "x",
					description: "",
					content: "c",
					imported: false,
				},
				{ key: "s2", name: "y", description: "", content: "c", imported: true },
			],
			routines: [
				{
					key: "r1",
					name: "r",
					prompt: "p",
					kind: "manual",
					timezone: "UTC",
					imported: false,
				},
			],
		}),
		bot({ key: "name:b", status: "name_conflict", existingBotId: "bot_b" }),
	],
};

describe("parsePackageText", () => {
	it("空、超过 2 MiB、不是 JSON 时给出原因", () => {
		expect(parsePackageText("  ")).toEqual({ ok: false, reason: "empty" });
		expect(parsePackageText("{")).toEqual({
			ok: false,
			reason: "invalid_json",
		});
		expect(parsePackageText(`"${"x".repeat(MAX_PACKAGE_BYTES)}"`)).toEqual({
			ok: false,
			reason: "too_large",
		});
		expect(parsePackageText('{"schema":"oryn.bot"}')).toEqual({
			ok: true,
			value: { schema: "oryn.bot" },
		});
	});
});

describe("默认选择与 selection", () => {
	it("全部导入；没导入过的技能与例程全选；记忆不导；冲突默认改名新建", () => {
		const c = initialChoices(PREVIEW);
		expect(c["id:a"]).toEqual({
			include: true,
			skills: ["s1"],
			routines: ["r1"],
			memory: false,
			conflict: "rename",
		});
		expect(buildSelection(PREVIEW, c)).toEqual({
			bots: {
				"id:a": {
					include: true,
					skills: ["s1"],
					routines: ["r1"],
					memory: false,
				},
				"name:b": {
					include: true,
					skills: [],
					routines: [],
					memory: false,
					conflict: "rename",
				},
			},
		});
	});

	it("冲突选跳过时不算导入；记忆只在可导时带上", () => {
		const c = initialChoices(PREVIEW);
		const b = PREVIEW.bots[1];
		if (!b || !c["name:b"] || !c["id:a"]) throw new Error("fixture");
		c["name:b"].conflict = "skip";
		c["id:a"].memory = true;
		expect(willImport(b, c["name:b"])).toBe(false);
		const sel = buildSelection(PREVIEW, c);
		expect(sel.bots["name:b"]?.conflict).toBe("skip");
		expect(sel.bots["id:a"]?.memory).toBe(true);
	});

	it("合并进主 Bot 时不能导入记忆", () => {
		expect(
			memoryImportable(
				bot({
					status: "imported",
					existingBotId: PRIMARY_BOT_ID,
					memoryCount: 3,
				}),
			),
		).toBe(false);
		expect(
			memoryImportable(
				bot({
					status: "name_conflict",
					existingBotId: PRIMARY_BOT_ID,
					memoryCount: 3,
				}),
			),
		).toBe(true);
		expect(memoryImportable(bot({ memoryCount: 0 }))).toBe(false);
	});
});

describe("exportFileName", () => {
	it("去掉文件系统不认的字符，名字空时用 bot", () => {
		expect(exportFileName("研究员")).toBe("研究员.oryn-bot.json");
		expect(exportFileName('a/b:c*"d')).toBe("a-b-c-d.oryn-bot.json");
		expect(exportFileName(" .. ")).toBe("bot.oryn-bot.json");
	});
});
