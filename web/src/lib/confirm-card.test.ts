import { beforeAll, describe, expect, it } from "vitest";
import i18n from "../i18n";
import type { ExtensionUiRequest } from "../omp/types";
import {
	confirmLevel,
	confirmVerb,
	describeFact,
	parseConfirmCard,
} from "./confirm-card";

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
