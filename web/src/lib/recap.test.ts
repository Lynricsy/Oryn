/**
 * 每日回顾（M54）的显示层解析：流式中残缺的 `post_recap` 参数、引用写法、时间换算。
 */
import { describe, expect, it } from "vitest";
import {
	clockToMinute,
	minuteToClock,
	normalizeRecap,
	parseRecapRef,
} from "./recap";

describe("normalizeRecap", () => {
	it("流式中的残缺参数：没有正文的条目跳过，状态认不出的按 running，引用去重", () => {
		expect(
			normalizeRecap({
				headline: "  昨天合了两个 PR ",
				done: [{ text: "合了 #141", refs: ["o/r#141", "o/r#141", 3] }, {}],
				open: [
					{ text: "在等你", state: "waiting_owner" },
					{ text: "还在写", state: "sleeping" },
					{ state: "error" },
				],
				otherBots: [
					{ text: "运维 Bot 的证书续期做完了", state: "done", refs: ["T-1"] },
				],
				projects: [
					{ project: " Oryn ", text: "文档交付了", refs: ["T-2", "T-2"] },
					{ project: "还没流到正文" },
				],
				next: [
					{
						title: "合并 #142",
						why: "全绿",
						ask: "合并它",
						suggestionId: "bsg_1",
						refs: ["#2"],
					},
					{ title: "回答问题", why: "", refs: [] },
					{ why: "标题还没流到" },
				],
			}),
		).toEqual({
			headline: "昨天合了两个 PR",
			done: [{ text: "合了 #141", refs: ["o/r#141"] }],
			open: [
				{ text: "在等你", state: "waiting_owner", refs: [] },
				{ text: "还在写", state: "running", refs: [] },
			],
			otherBots: [
				{ text: "运维 Bot 的证书续期做完了", state: "done", refs: ["T-1"] },
			],
			projects: [{ project: "Oryn", text: "文档交付了", refs: ["T-2"] }],
			next: [
				{
					title: "合并 #142",
					why: "全绿",
					asks: true,
					suggestionId: "bsg_1",
					refs: ["#2"],
				},
				{ title: "回答问题", why: "", asks: false, refs: [] },
			],
		});
		expect(normalizeRecap(undefined)).toEqual({
			headline: "",
			done: [],
			open: [],
			projects: [],
			otherBots: [],
			next: [],
		});
	});
});

describe("parseRecapRef", () => {
	it("事项、线程、PR；其余原样", () => {
		expect(parseRecapRef("#12")).toEqual({ kind: "item", number: 12 });
		expect(parseRecapRef("T-0193a1b2-0000-7000-8000-00000000b003")).toEqual({
			kind: "thread",
			threadId: "T-0193a1b2-0000-7000-8000-00000000b003",
		});
		expect(parseRecapRef("oryn-demo/webapp#34")).toEqual({
			kind: "pr",
			repo: "oryn-demo/webapp",
			number: 34,
			url: "https://github.com/oryn-demo/webapp/pull/34",
		});
		for (const raw of ["#0", "javascript:alert(1)", "o/r#x", "T-"])
			expect(parseRecapRef(raw)).toEqual({ kind: "raw", text: raw });
	});
});

describe("时间", () => {
	it("分钟与 HH:MM 互换；写法不对为 null", () => {
		expect(minuteToClock(540)).toBe("09:00");
		expect(minuteToClock(1439)).toBe("23:59");
		expect(clockToMinute("9:05")).toBe(545);
		expect(clockToMinute("24:00")).toBeNull();
		expect(clockToMinute("abc")).toBeNull();
	});
});
