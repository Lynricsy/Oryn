/**
 * Bot 导入的纯逻辑（M47）：本地检查、默认选择与 `selection`、导出文件名；M49 模板库的分组、搜索与上手说明。
 */
import { describe, expect, it } from "vitest";
import type { BotImportPreview, BotTemplate } from "../api/bot-import-queries";
import {
	buildSelection,
	exportFileName,
	groupTemplates,
	initialChoices,
	MAX_PACKAGE_BYTES,
	memoryImportable,
	parsePackageText,
	templateOnboarding,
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

describe("模板库（M49）", () => {
	const tpl = (
		id: string,
		category: BotTemplate["category"],
		over: { summary?: string; skills?: string[]; firstChat?: string } = {},
	): BotTemplate => ({
		id,
		category,
		name: id,
		summary: over.summary ?? "",
		package: {
			schema: "oryn.bot",
			version: 1,
			bots: [
				{
					name: id,
					skills: (over.skills ?? []).map((name) => ({
						name,
						description: "",
						content: "",
					})),
					...(over.firstChat
						? { onboarding: { firstChat: over.firstChat } }
						: {}),
				},
			],
		},
	});
	const labels: Record<string, string> = { coding: "写代码", release: "发布" };
	const label = (c: string) => labels[c] ?? c;
	const all = [
		tpl("writer", "general"),
		tpl("notes", "release", { summary: "整理发布说明" }),
		tpl("pr", "coding", { skills: ["pr-review-checklist"] }),
		tpl("dep", "coding"),
	];

	it("按固定的分类顺序分组，组内保持原顺序，空分组不出", () => {
		expect(
			groupTemplates(all, "", label).map((g) => [
				g.category,
				g.templates.map((x) => x.id),
			]),
		).toEqual([
			["coding", ["pr", "dep"]],
			["release", ["notes"]],
			["general", ["writer"]],
		]);
	});

	it("搜索名字、介绍、技能名与分类显示名；多个词都要命中，不分大小写", () => {
		const ids = (q: string) =>
			groupTemplates(all, q, label).flatMap((g) =>
				g.templates.map((x) => x.id),
			);
		expect(ids("WRITER")).toEqual(["writer"]);
		expect(ids("发布")).toEqual(["notes"]);
		expect(ids("checklist")).toEqual(["pr"]);
		expect(ids("写代码")).toEqual(["pr", "dep"]);
		expect(ids("写代码 checklist")).toEqual(["pr"]);
		expect(ids("没有")).toEqual([]);
	});

	it("上手说明取包里第一个带上手说明的 Bot 的那份", () => {
		const t = tpl("x", "triage", { firstChat: "告诉我要看哪个仓库。" });
		expect(templateOnboarding(t)?.firstChat).toBe("告诉我要看哪个仓库。");
		expect(templateOnboarding(tpl("y", "triage"))).toBeUndefined();
	});
});
