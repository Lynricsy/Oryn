import { beforeAll, describe, expect, it } from "vitest";
import i18n from "../i18n";
import type { ExtensionUiRequest } from "../omp/types";
import {
	confirmLevel,
	confirmVerb,
	describeCard,
	describeFact,
	parseConfirmCard,
} from "./confirm-card";
import { browserZone } from "./schedule";

describe("发布确认卡写明公开哪一版、之后的新版本会不会公开", () => {
	beforeAll(async () => {
		await i18n.changeLanguage("zh-CN");
	});
	it.each([
		["fixed", "只公开第 2 版，之后的新版本不会自动公开。"],
		[
			"fixed_stop",
			"只公开第 2 版，并会关闭自动更新：之后的新版本不会自动公开。",
		],
		["follow", "公开第 2 版，之后的新版本也会自动公开。"],
		["follow_behind", "公开第 2 版；已有的第 3 版和之后的新版本也会自动公开。"],
	])("%s", (code, want) => {
		const card = parseConfirmCard({
			type: "extension_ui_request",
			id: "cfm_1",
			method: "confirm",
			title: "t",
			message: "m",
			oryn: {
				card: {
					kind: "api_call",
					facts: [
						{
							key: "publish",
							value: "English",
							code,
							nums: { version: 2, head: 3 },
						},
					],
				},
			},
		} as ExtensionUiRequest);
		const fact = card?.facts[0];
		if (!fact) throw new Error("没有解析出 publish 一项");
		expect(describeFact(fact, i18n.t).value).toBe(want);
	});
});

it("动作是删除的一律高风险，不管出卡原因写的是什么", () => {
	const card = (kind: string, reason: string) =>
		parseConfirmCard({
			type: "extension_ui_request",
			id: "c",
			method: "confirm",
			title: "t",
			message: "m",
			oryn: { card: { kind, reason } },
		} as ExtensionUiRequest);
	const gone = card("delete_skill", "unattended");
	const made = card("schedule_create", "unattended");
	// 把应用或作品设为公开走的是这个原因
	const open = card("api_call", "api_condition");
	if (!gone || !made || !open) throw new Error("没有解析出卡面");
	expect([confirmLevel(gone), confirmVerb(gone)]).toEqual(["high", "delete"]);
	expect(confirmLevel(open)).toBe("high");
	expect([confirmLevel(made), confirmVerb(made)]).toEqual(["mid", "allow"]);
});

it("重复的定时写成「每天 9:00 运行」：时区和本机不同才写，翻不了的规则照抄", async () => {
	const line = (repeat: string, tz: string) =>
		describeCard(
			{
				kind: "schedule_delete",
				object: "备份",
				repeat,
				tz,
				facts: [],
				paramsTruncated: false,
				fullTextUnavailable: false,
			},
			i18n.t,
			String,
			(k) => i18n.exists(k),
		);
	const here = browserZone();
	const away = here === "Asia/Tokyo" ? "Europe/Paris" : "Asia/Tokyo";
	await i18n.changeLanguage("zh-CN");
	expect(line("0 9 * * *", here)).toBe("删除定时「备份」，每天 9:00 运行");
	expect(line("0 9 * * *", away)).toBe(
		`删除定时「备份」，每天 9:00 运行（${away}）`,
	);
	expect(line("0 9 1-7 * 1", here)).toBe(
		"删除定时「备份」，按 0 9 1-7 * 1 运行",
	);
	await i18n.changeLanguage("en");
	expect(line("0 9 * * *", here)).toBe(
		"Delete the schedule “备份”, running daily at 9:00",
	);
	await i18n.changeLanguage("zh-CN");
});
