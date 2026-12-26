import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { ExtensionUiRequest } from "../omp/types";
import { OmpCommandError, realtime } from "../realtime/socket";
import { clearAskSends, sendAskAnswer } from "./ask-send";
import { getThreadStore } from "./stores";
import { toastsStore } from "./toasts";

const T = "T-note";
const deny = {
	type: "extension_ui_response",
	id: "a1",
	value: "Deny",
} as const;
const pending = () =>
	getThreadStore(T)
		.getState()
		.pendingUi.map((r) => r.id);

describe("拒绝并附说明", () => {
	const order: string[] = [];
	let say: ReturnType<typeof vi.spyOn>;
	beforeEach(() => {
		order.length = 0;
		vi.spyOn(realtime, "answerUi").mockImplementation(async () => {
			order.push("deny");
		});
		say = vi.spyOn(realtime, "answerByMessage").mockImplementation(async () => {
			order.push("note");
		});
		const req = {
			type: "extension_ui_request",
			id: "a1",
			method: "select",
			title: "Allow tool: bash\nCommand: ls",
			options: ["Approve", "Deny"],
		} as ExtensionUiRequest;
		getThreadStore(T)
			.getState()
			.apply([{ type: "frame", frame: req }]);
	});
	afterEach(() => {
		clearAskSends();
		vi.restoreAllMocks();
	});

	it("说明送到之后才交拒绝", async () => {
		let arrive = () => {};
		say.mockImplementation(
			() =>
				new Promise<void>((resolve) => {
					arrive = () => {
						order.push("note");
						resolve();
					};
				}),
		);
		const sent = sendAskAnswer(T, deny, { note: { text: "只跑一个" } });
		await Promise.resolve();
		expect(order).toEqual([]);
		arrive();
		await sent;
		expect(order).toEqual(["note", "deny"]);
	});

	it("说明没送到就不拒绝，卡片留着；没等到回执时用同一个键重试，不会说两遍", async () => {
		say.mockRejectedValueOnce(new OmpCommandError("steer", "timeout", "x"));
		await sendAskAnswer(T, deny, { note: { text: "只跑一个" } });
		expect(order).toEqual([]);
		expect(pending()).toEqual(["a1"]);
		await sendAskAnswer(T, deny, { note: { text: "只跑一个" } });
		expect(order).toEqual(["note", "deny"]);
		const [first, second] = say.mock.calls;
		expect(second?.[2]).toBe(first?.[2]);
	});

	it("没确认送达之后断着网再点：不换键，连上后仍是同一条说明", async () => {
		const fail = (code: string, message = "") =>
			say.mockRejectedValueOnce(new OmpCommandError("steer", code, message));
		fail("send_unconfirmed");
		await sendAskAnswer(T, deny, { note: { text: "别跑" } });
		fail("disconnected", "not connected");
		await sendAskAnswer(T, deny, { note: { text: "别跑" } });
		await sendAskAnswer(T, deny, { note: { text: "别跑" } });
		const keys = say.mock.calls.map((c: unknown[]) => c[2]);
		expect(keys).toHaveLength(3);
		expect(new Set(keys).size).toBe(1);
		expect(order).toEqual(["note", "deny"]);
	});

	it("别处已经处理：说明没发，也不再交拒绝", async () => {
		say.mockRejectedValueOnce(new OmpCommandError("steer", "ui_resolved", "x"));
		await sendAskAnswer(T, deny, { note: { text: "只跑一个" } });
		expect(order).toEqual([]);
		expect(say.mock.calls[0]?.[3]).toBe("a1");
	});

	it("说明重试才送到、拒绝被别处抢先：照样告诉主人拒绝没有生效", async () => {
		say.mockRejectedValueOnce(
			new OmpCommandError("steer", "send_returned", "x"),
		);
		await sendAskAnswer(T, deny, { note: { text: "只跑一个" } });
		vi.mocked(realtime.answerUi).mockRejectedValueOnce(
			new OmpCommandError("ui.response", "ui_resolved", "x"),
		);
		await sendAskAnswer(T, deny, { note: { text: "只跑一个" } });
		expect(pending()).toEqual([]);
		expect(toastsStore.getState().toasts.map((t) => t.text)).toContain(
			"说明发出去了，但这件已经在别处处理，你的拒绝没有生效。",
		);
	});

	it("说明被退回时同样不当作已经答过，重试换新的键", async () => {
		say.mockRejectedValueOnce(
			new OmpCommandError("steer", "send_returned", "x"),
		);
		await sendAskAnswer(T, deny, { note: { text: "只跑一个" } });
		expect(order).toEqual([]);
		expect(pending()).toEqual(["a1"]);
		await sendAskAnswer(T, deny, { note: { text: "只跑一个" } });
		const [first, second] = say.mock.calls;
		expect(second?.[2]).not.toBe(first?.[2]);
	});
});
