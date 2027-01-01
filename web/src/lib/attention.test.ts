/**
 * 「等你的 / 接下来」的纯规则（M48）：卡片键、Bot 卡（不含 worker）、深链、作答方式、「明天 9:00」式时间。
 */
import { describe, expect, it } from "vitest";
import type { Thread } from "../api/client";
import {
	type AttentionWaiting,
	botCards,
	formatUpcoming,
	markUnclear,
	mayBeDesktopAsk,
	waitingAnswerOf,
	waitingHref,
	waitingKey,
} from "./attention";

function w(p: Partial<AttentionWaiting>): AttentionWaiting {
	return {
		kind: "ask",
		botId: "bot_primary",
		threadId: "A-1",
		title: "t",
		summary: "",
		createdAt: 1,
		...p,
	};
}

const quick = {
	question: "删掉？",
	options: [
		{ i: 0, label: "Yes", role: "yes" as const },
		{ i: 1, label: "No", role: "no" as const },
	],
};

describe("attention 规则", () => {
	it("键：确认卡用 confirmationId、排队的守门人卡用 reviewId、其余用 requestId、worker 用线程 id", () => {
		expect(
			waitingKey(
				w({ kind: "gate", confirmationId: "cfm_1", reviewId: "grv_1" }),
			),
		).toBe("gate:cfm_1");
		expect(waitingKey(w({ kind: "gate_queued", reviewId: "grv_2" }))).toBe(
			"gate_queued:grv_2",
		);
		expect(waitingKey(w({ requestId: "ui-1" }))).toBe("ask:ui-1");
		expect(waitingKey(w({ kind: "worker", threadId: "T-9" }))).toBe(
			"worker:T-9",
		);
	});

	it("同一对话里看上去一模一样的几件只给「去处理」，看得出差别、或不在同一对话的照常就地作答", () => {
		const card = (id: string, duties: string, threadId = "A-1") =>
			w({
				kind: "confirm",
				threadId,
				confirmationId: id,
				request: {
					type: "extension_ui_request",
					method: "confirm",
					id,
					title: "t",
					message: `m（请在 ${id} 之前批准）`,
					orynAt: Number(id),
					oryn: {
						card: {
							kind: "update_profile",
							deadline: Number(id),
							facts: [{ key: "duties", value: duties }],
							paramsTruncated: true,
						},
					},
				},
			});
		const kinds = (...items: AttentionWaiting[]) =>
			markUnclear(items).map((x) => waitingAnswerOf(x).kind);
		expect(kinds(card("1", "甲"), card("2", "甲"), card("3", "乙"))).toEqual([
			"link",
			"link",
			"confirm",
		]);
		expect(kinds(card("1", "甲"), card("2", "甲", "A-2"))).toEqual([
			"confirm",
			"confirm",
		]);
		// 只差收在详情里的请求地址（两条同名的线程）：看着一样
		const target = (id: string, path: string) => {
			const c = card(id, "甲");
			const oryn = {
				card: { kind: "api_call", facts: [{ key: "request", value: path }] },
			};
			return { ...c, request: { ...c.request, oryn } };
		};
		expect(kinds(target("1", "DELETE /a"), target("2", "DELETE /b"))).toEqual([
			"link",
			"link",
		]);
		const tool = (id: string, title: string) =>
			w({
				requestId: id,
				request: {
					type: "extension_ui_request",
					method: "select",
					id,
					toolCallId: `call_${id}`,
					orynAt: Number(id),
					title,
					options: ["Approve", "Deny"],
				},
			});
		const cut = "Allow tool: edit\nFile: a.ts";
		expect(kinds(tool("1", cut), tool("2", cut))).toEqual(["link", "link"]);
		expect(kinds(tool("1", cut), tool("2", "Allow tool: bash"))).toEqual([
			"select",
			"select",
		]);
		const gate = (id: string) =>
			w({
				kind: "gate",
				confirmationId: id,
				request: {
					type: "extension_ui_request",
					method: "select",
					id,
					title: "发邮件",
					options: ["Approve once", "Deny"],
					oryn: {
						action: "gate_review",
						reviewId: id,
						createdAt: Number(id),
						args: "{}",
					},
				},
			});
		expect(kinds(gate("1"))).toEqual(["gate"]);
		expect(kinds(gate("1"), gate("2"))).toEqual(["link", "link"]);
		expect(
			kinds(
				w({ requestId: "1", notificationId: "n1", quickAnswer: quick }),
				w({ requestId: "2", notificationId: "n2", quickAnswer: quick }),
			),
		).toEqual(["link", "link"]);
	});

	it("Bot 卡不含 worker", () => {
		expect(
			botCards([w({ kind: "confirm" }), w({ kind: "worker" })]).map(
				(x) => x.kind,
			),
		).toEqual(["confirm"]);
	});

	it("深链：电脑屏上的请求到它的电脑、worker 到线程页、其余到对话（专职 Bot 的主线是它的落地页）", () => {
		expect(waitingHref(w({ kind: "desktop_ask" }), undefined)).toBe(
			"/assistant/b/bot_primary?computer=1&ask=1",
		);
		expect(
			waitingHref(w({ kind: "desktop_ask", botId: "bot_r" }), undefined),
		).toBe("/assistant/b/bot_r?computer=1&ask=1");
		expect(waitingHref(w({ kind: "worker", threadId: "T-9" }), undefined)).toBe(
			"/t/T-9",
		);
		expect(waitingHref(w({}), undefined)).toBe("/assistant/A-1");
		const main = { id: "R-main", main: true, botId: "bot_r" } as Thread;
		expect(waitingHref(w({ threadId: "R-main" }), main)).toBe(
			"/assistant/b/bot_r",
		);
	});

	it("是不是等在桌面上的：电脑停着时按对话里的请求列出，拿不到原文的说不准也算", () => {
		const req = (title: string, options: string[]) =>
			w({
				request: {
					type: "extension_ui_request",
					id: "r",
					method: "select",
					title,
					options,
				},
			});
		expect(mayBeDesktopAsk(w({ kind: "desktop_ask" }))).toBe(true);
		expect(
			mayBeDesktopAsk(
				req("需要你操作桌面（登录）：登录 GitHub", ["完成", "跳过"]),
			),
		).toBe(true);
		expect(mayBeDesktopAsk(w({}))).toBe(true);
		expect(mayBeDesktopAsk(req("用哪个分支？", ["main", "dev"]))).toBe(false);
		expect(mayBeDesktopAsk(w({ kind: "confirm" }))).toBe(false);
		expect(mayBeDesktopAsk(w({ kind: "worker" }))).toBe(false);
	});

	it("作答方式：confirm / select / 守门人卡就地作答，其次一触作答，其余深链", () => {
		const frame = (p: object) => ({
			type: "extension_ui_request",
			id: "x",
			...p,
		});
		expect(
			waitingAnswerOf(
				w({
					kind: "confirm",
					request: frame({ method: "confirm", title: "?", message: "" }),
					notificationId: "n",
					quickAnswer: quick,
				}),
			).kind,
		).toBe("confirm");
		expect(
			waitingAnswerOf(
				w({ request: frame({ method: "select", title: "?", options: ["a"] }) }),
			).kind,
		).toBe("select");
		expect(
			waitingAnswerOf(
				w({
					kind: "gate",
					request: frame({
						method: "select",
						title: "?",
						options: ["Approve once", "Deny"],
						oryn: { action: "gate_review", reviewId: "grv_1" },
					}),
				}),
			).kind,
		).toBe("gate");
		// 电脑屏上的请求、多问题 ask、没有原文：一触作答或深链
		expect(
			waitingAnswerOf(
				w({
					request: frame({
						method: "select",
						title: "需要你操作桌面（登录）：登 GitHub",
						options: ["完成", "跳过"],
					}),
				}),
			).kind,
		).toBe("link");
		expect(
			waitingAnswerOf(w({ request: frame({ method: "ask", questions: [] }) }))
				.kind,
		).toBe("link");
		expect(
			waitingAnswerOf(w({ notificationId: "n", quickAnswer: quick })),
		).toMatchObject({ kind: "quick", notificationId: "n" });
		expect(
			waitingAnswerOf(
				w({ kind: "desktop_ask", notificationId: "n", quickAnswer: quick }),
			).kind,
		).toBe("link");
		expect(waitingAnswerOf(w({ kind: "gate_queued" })).kind).toBe("link");
	});

	it("接下来的时间：一小时内相对，今天 / 明天 + 时刻，一周内星期，再远月日", () => {
		const now = new Date(2026, 11, 5, 8, 0).getTime();
		const at = (d: number, h: number) =>
			new Date(2026, 11, 5 + d, h, 0).getTime();
		expect(formatUpcoming(now + 30 * 60_000, now, "zh-CN")).toBe("30分钟后");
		expect(formatUpcoming(at(0, 21), now, "zh-CN")).toBe("今天 21:00");
		expect(formatUpcoming(at(1, 9), now, "zh-CN")).toBe("明天 9:00");
		expect(formatUpcoming(at(1, 9), now, "en")).toBe("Tomorrow 9:00 AM");
		expect(formatUpcoming(at(3, 9), now, "en")).toBe("Tue 9:00 AM");
		expect(formatUpcoming(at(10, 9), now, "en")).toBe("12/15 9:00 AM");
	});
});
