import { describe, expect, it } from "vitest";
import type { JsonRecord } from "../../state/message-builder";
import type { BubbleRow } from "./bubble-rows";
import { modelErrorKind, retryErrors } from "./retry-errors";

const row = (seq: number, message: JsonRecord): BubbleRow => ({
	kind: "message",
	key: `e${seq}`,
	seq,
	message: { role: "assistant", ...message },
	live: false,
});
const failed = (seq: number, content: unknown[] = []) =>
	row(seq, { content, stopReason: "error", errorMessage: `429 #${seq}` });
const text = (t: string) => [{ type: "text", text: t }];
const ok = (seq: number) =>
	row(seq, { content: text("好了"), stopReason: "stop" });

describe("retryErrors", () => {
	it("连续失败后成功：并成第一行的一条「已恢复」，同一段给出同一个对象", () => {
		const rows = [failed(1), failed(2), failed(3), ok(4)];
		const view = retryErrors(rows, new Set([0]));
		expect([...view.lines]).toEqual([
			[0, { errors: ["429 #1", "429 #2", "429 #3"], recovered: true }],
		]);
		expect([...view.merged]).toEqual([1, 2]);
		expect([...view.recovered]).toEqual([0, 1, 2]);
		expect(retryErrors([...rows], new Set([0])).lines.get(0)).toBe(
			view.lines.get(0),
		);
	});

	it("以 narration 思考块返回的正文同样算恢复", () => {
		const said = row(2, {
			content: [{ type: "thinking", thinking: "好了", narration: true }],
			stopReason: "stop",
		});
		expect(
			retryErrors([failed(1), said], new Set([0])).lines.get(0)?.recovered,
		).toBe(true);
	});

	it("最后仍失败：只留最后一条，标明没恢复", () => {
		const view = retryErrors([failed(1), failed(2)], new Set([0]));
		expect([...view.lines]).toEqual([
			[1, { errors: ["429 #1", "429 #2"], recovered: false }],
		]);
		expect([...view.merged]).toEqual([0]);
		expect(view.recovered.size).toBe(0);
	});

	it("说到一半断开又接着写：正文那行留着，只是不再算出错", () => {
		const view = retryErrors([failed(1, text("前半")), ok(2)], new Set([0]));
		expect(view.lines.get(0)?.recovered).toBe(true);
		expect(view.merged.size + view.recovered.size).toBe(0);
	});

	it("下一个回合的成功不算这一回合恢复", () => {
		const view = retryErrors([failed(1), ok(2)], new Set([0, 1]));
		expect(view.lines.get(0)?.recovered).toBe(false);
	});

	it("重试刚开始、还没有输出时不算恢复；开始输出就算", () => {
		const live = (content: unknown[]) => row(2, { content });
		expect(
			retryErrors([failed(1), live([])], new Set([0])).lines.get(0)?.recovered,
		).toBe(false);
		expect(
			retryErrors([failed(1), live(text("好"))], new Set([0])).lines.get(0)
				?.recovered,
		).toBe(true);
	});
});

describe("modelErrorKind", () => {
	it.each([
		["429 Too Many Requests", "rateLimit"],
		["529 Overloaded", "rateLimit"],
		["401 invalid x-api-key", "auth"],
		["ECONNRESET: The socket connection was closed unexpectedly", "network"],
		["500 Internal Server Error", "server"],
		["max_tokens must be at most 500 tokens", undefined],
	])("%s", (message, kind) => {
		expect(modelErrorKind(message)).toBe(kind);
	});
});
