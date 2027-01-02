import { describe, expect, it } from "vitest";
import {
	answers,
	type Held,
	type HeldAnswer,
	heldEntry,
	holdBodyOf,
	leftovers,
	nextPhaseIn,
	outdated,
	phaseOf,
	undoUntil,
	withoutHeld,
} from "./held";
import type { WaitingEntry } from "./inbox";

const answer = (p: Partial<HeldAnswer> = {}): HeldAnswer => ({
	id: "hla_1",
	key: "k1",
	threadId: "T-1",
	requestId: "req-1",
	state: "held",
	heldAt: 1000,
	sendAt: 4000,
	remainingMs: 3000,
	...p,
});
const entry = (p: Partial<WaitingEntry>): WaitingEntry => ({
	key: "thread:T-1",
	threadId: "T-1",
	since: 0,
	...p,
});
const question = entry({
	key: "question:oqs_1",
	question: { id: "oqs_1", threadId: "T-1" } as never,
});

describe("能撤回到什么时候", () => {
	it("自己提交的从发出请求起算：应答慢了也不会比服务端晚到头", () => {
		// 0 发出，路上 1.2 秒，服务端说还剩 2.9 秒
		expect(undoUntil(answer({ remainingMs: 2900 }), 1200, 0)).toBe(3000);
		// 服务端剩得更少就照它的
		expect(undoUntil(answer({ remainingMs: 500 }), 1200, 0)).toBe(1700);
	});

	it("别的设备照剩下的时间；再收到一份应答只会提前，不会延后", () => {
		expect(undoUntil(answer({ remainingMs: 2000 }), 5000)).toBe(7000);
		expect(
			undoUntil(answer({ remainingMs: 2000 }), 6000, undefined, 7000),
		).toBe(7000);
	});

	it("已经在送：当时就收起，不等倒数", () => {
		expect(
			undoUntil(answer({ state: "sending", remainingMs: 0 }), 1500, 0, 3000),
		).toBe(1500);
	});
});

describe("显示到哪一步", () => {
	const h: Held = { answer: answer(), until: 3000 };
	it("倒数到头还没消息也先收起撤回；过一阵还没送到才说正在送", () => {
		expect(phaseOf(h, 2999)).toBe("undoable");
		expect(phaseOf(h, 3000)).toBe("closing");
		expect(phaseOf(h, 4499)).toBe("closing");
		expect(phaseOf(h, 4500)).toBe("sending");
		expect(nextPhaseIn(h, 1000)).toBe(2000);
		expect(nextPhaseIn(h, 3000)).toBe(1500);
		expect(nextPhaseIn(h, 9000)).toBeUndefined();
	});
	it("提前送走时，从那一刻算", () => {
		const early: Held = {
			answer: answer({ state: "sending", remainingMs: 0 }),
			until: 1000,
		};
		expect(phaseOf(early, 1000)).toBe("closing");
		expect(phaseOf(early, 2500)).toBe("sending");
	});
});

it("状态只往前走，有了结局不再变", () => {
	const [held, sending, undone, sent] = (
		["held", "sending", "undone", "sent"] as const
	).map((state) => answer({ state }));
	if (!held || !sending || !undone || !sent) throw new Error();
	expect(outdated(held, sending)).toBe(true);
	expect(outdated(sending, held)).toBe(false);
	expect(outdated(sent, undone)).toBe(true);
	expect(outdated(held, undone)).toBe(true);
});

describe("哪些能先存着", () => {
	const ui = { type: "extension_ui_response" as const, id: "req-1" };
	const text = (secret: boolean) =>
		({ is: "text", req: { method: "input", secret } }) as never;
	const questions = { is: "questions" } as never;

	it("提问的回答能存，三种来路各用各的写法", () => {
		expect(
			holdBodyOf(question, questions, {
				via: "question",
				reply: { selected: [1], text: "" },
			}),
		).toEqual({
			question: { id: "oqs_1", threadId: "T-1", selected: [1], text: "" },
		});
		expect(
			holdBodyOf(entry({}), questions, { via: "option", id: "n1", option: 0 }),
		).toEqual({ notification: { id: "n1", option: 0 } });
		expect(
			holdBodyOf(entry({}), text(false), {
				via: "ui",
				response: { ...ui, value: "好" },
			}),
		).toEqual({ ui: { threadId: "T-1", response: { ...ui, value: "好" } } });
	});

	it("审批、要密码的、「不用答了」、不回答、换配置不存", () => {
		const act = { is: "act" } as never;
		expect(
			holdBodyOf(entry({}), act, { via: "option", id: "n1", option: 0 }),
		).toBeNull();
		expect(
			holdBodyOf(entry({}), text(true), {
				via: "ui",
				response: { ...ui, value: "x" },
			}),
		).toBeNull();
		expect(
			holdBodyOf(question, questions, { via: "question", reply: "dismiss" }),
		).toBeNull();
		expect(
			holdBodyOf(entry({}), questions, {
				via: "ui",
				response: { ...ui, cancelled: true },
			}),
		).toBeNull();
		expect(
			holdBodyOf(entry({}), questions, { via: "resize", decision: "approve" }),
		).toBeNull();
	});
});

describe("和清单对上", () => {
	const note = (id: string, request: string) =>
		({ id, threadId: "T-1", request: { id: request } }) as never;
	const thread = { id: "T-1" } as never;

	it("认通知、认请求、认提问卡；不认同一条线程的别的请求", () => {
		const a = answer({ notificationId: "n1" as never });
		expect(answers(a, entry({ thread, input: note("n1", "x") }))).toBe(true);
		expect(answers(a, entry({ thread, input: note("n9", "req-1") }))).toBe(
			true,
		);
		expect(answers(a, entry({ thread, input: note("n2", "req-2") }))).toBe(
			false,
		);
		expect(answers(a, question)).toBe(false);
		expect(answers(answer({ requestId: "oqs_1" }), question)).toBe(true);
	});

	it("同一条线程还有别的请求在等：拿掉答了的，剩下的仍列", () => {
		const held = [answer({ notificationId: "n1" as never })];
		const left = withoutHeld(held, [note("n1", "req-1"), note("n2", "req-2")]);
		expect(left.map((n: { id: string }) => n.id)).toEqual(["n2"]);
		expect(heldEntry(held, entry({ thread, input: note("n2", "req-2") }))).toBe(
			false,
		);
		// 没有别的了，线程的状态还没跟上
		expect(heldEntry(held, entry({ thread }))).toBe(true);
	});

	it("送到之后它又问了新的，要列出来", () => {
		const sent = [answer({ state: "sent", settledAt: 4000 })];
		expect(heldEntry(sent, entry({ thread, since: 500 }))).toBe(true);
		expect(heldEntry(sent, entry({ thread, since: 4100 }))).toBe(false);
	});
});

it("没送出去、提问也不在了的才单独说；再答过的、在别处答过的、关掉的不说", () => {
	const h = (p: Partial<HeldAnswer>): Held => ({ answer: answer(p), until: 0 });
	const failed = (id: string, requestId: string, p: Partial<HeldAnswer> = {}) =>
		h({ id, requestId, state: "failed", reason: "stopped", ...p });
	const all = [
		failed("a", "r1", { heldAt: 1 }),
		failed("b", "r2", { heldAt: 2, reason: "unconfirmed" }),
		failed("c", "r3", { reason: "answered" }),
		failed("d", "r4"),
		failed("e", "r5", { heldAt: 1 }),
		h({ id: "f", requestId: "r5", state: "sent", heldAt: 2 }),
		failed("g", "oqs_1", { reason: "undelivered" }),
	];
	expect(
		leftovers(all, [question], new Set(["d"])).map((x) => x.answer.id),
	).toEqual(["b", "a"]);
});
