import { act, cleanup, renderHook } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { HeldAnswer } from "../lib/held";
import { askSentOf, clearAskDrafts, useAskDraft } from "./ask-drafts";
import {
	clearHeldAnswers,
	holdAnswer,
	undoHeldAnswer,
	useHeldAnswers,
	useRealtimeHeldAnswersSync,
} from "./held-answers";

const NOW = 1_000_000;
const body = { question: { id: "oqs_1", threadId: "T-1", selected: [0] } };
const MINE = {
	entry: { key: "question:oqs_1", threadId: "T-1", since: 0 },
	said: "你选了：不算",
	reply: { via: "question" as const, reply: { selected: [0], text: "" } },
};
const answer = (p: Partial<HeldAnswer> = {}): HeldAnswer => ({
	id: "hla_1",
	key: "k",
	threadId: "T-1",
	requestId: "oqs_1",
	state: "held",
	heldAt: NOW,
	sendAt: NOW + 3000,
	remainingMs: 3000,
	...p,
});

type Call = { method: string; path: string; body: Record<string, unknown> };
let calls: Call[] = [];
/** 服务端存着的；`reply` 决定提交时怎么回 */
let listed: HeldAnswer[] | 404 = [];
let reply: (key: string) => Response | Promise<Response>;
let push: (a: HeldAnswer) => void;
let reconnect: () => void;

const json = (x: unknown, status = 200) => Response.json(x, { status });
const refuse = (status: number, code: string) =>
	json({ code, message: code }, status);
const posts = () =>
	calls.filter((c) => c.path === "/api/v1/held-answers" && c.method === "POST");

beforeEach(() => {
	vi.useFakeTimers({
		now: NOW,
		toFake: ["setTimeout", "clearTimeout", "Date"],
	});
	calls = [];
	listed = [];
	reply = (key) => json(answer({ key }));
	vi.stubGlobal("fetch", async (req: Request) => {
		const path = new URL(req.url, location.origin).pathname;
		const text = await req.text();
		calls.push({
			method: req.method,
			path,
			body: text ? JSON.parse(text) : {},
		});
		if (req.method === "GET")
			return listed === 404
				? refuse(404, "not_found")
				: json({ answers: listed });
		return reply(String(calls.at(-1)?.body.key ?? ""));
	});
});
afterEach(() => {
	cleanup();
	clearHeldAnswers();
	clearAskDrafts();
	vi.useRealTimers();
	vi.unstubAllGlobals();
});

const client = {
	onHeldAnswer: (cb: (a: HeldAnswer) => void) => {
		push = (a) => act(() => cb(a));
		return () => {};
	},
	onHeldAnswersStale: (cb: () => void) => {
		reconnect = cb;
		return () => {};
	},
};

async function mount() {
	const view = renderHook(() => {
		useRealtimeHeldAnswersSync(client);
		return {
			records: useHeldAnswers(),
			draft: useAskDraft("T-1", { reqId: "oqs_1", title: "问题" }),
		};
	});
	await act(() => vi.advanceTimersByTimeAsync(0));
	calls = [];
	return view;
}
const hold = async (b = body) => {
	let r: unknown;
	await act(async () => {
		r = await holdAnswer(MINE, b);
	});
	return r;
};
const write = (view: Awaited<ReturnType<typeof mount>>) =>
	act(() =>
		view.result.current.draft.write(
			{ id: "q", index: 0, label: "", from: "", secret: false },
			{ text: "写了一半", selected: ["不算"] },
		),
	);
const only = (view: Awaited<ReturnType<typeof mount>>) =>
	[...view.result.current.records.values()][0];

describe("提交", () => {
	it("慢网：应答 1.2 秒后才到，撤回仍只到发出请求后 3 秒", async () => {
		const view = await mount();
		reply = async (key) => {
			await new Promise((r) => setTimeout(r, 1200));
			return json(answer({ key, remainingMs: 2950 }));
		};
		const done = holdAnswer(MINE, body);
		await act(() => vi.advanceTimersByTimeAsync(1200));
		expect(await done).toEqual({ is: "held", id: "hla_1" });
		expect(only(view)).toMatchObject({
			until: NOW + 3000,
			mine: { said: "你选了：不算" },
		});
	});

	it("「正在送」的推送比应答先到：迟到的应答不会把撤回变回来", async () => {
		const view = await mount();
		reply = async (key) => {
			push(answer({ key, state: "sending", remainingMs: 0 }));
			return json(answer({ key }));
		};
		await hold();
		expect(only(view)?.answer.state).toBe("sending");
		expect(only(view)?.until).toBe(NOW);
	});

	it("没等到应答但其实存下了：对清单认出来，不当成失败", async () => {
		const view = await mount();
		reply = (key) => {
			listed = [answer({ key })];
			throw new TypeError("network");
		};
		expect(await hold()).toEqual({ is: "held", id: "hla_1" });
		expect(only(view)?.mine?.said).toBe("你选了：不算");
	});

	it("没存下：同样的内容再交用原来的键，改了内容换新键", async () => {
		await mount();
		reply = () => {
			throw new TypeError("network");
		};
		expect(await hold()).toMatchObject({ is: "failed" });
		await hold();
		await hold({ question: { ...body.question, selected: [1] } });
		const keys = posts().map((c) => c.body.key);
		expect(keys[1]).toBe(keys[0]);
		expect(keys[2]).not.toBe(keys[0]);
	});

	it("不能暂存的改走直接作答", async () => {
		await mount();
		reply = () => refuse(422, "not_undoable");
		expect(await hold()).toEqual({ is: "direct" });
	});

	it("旧控制面：直接作答，一次都不去试", async () => {
		listed = 404;
		await mount();
		expect(await hold()).toEqual({ is: "direct" });
		expect(calls).toEqual([]);
	});

	it("控制面中途换回旧版：那一次也改走直接作答", async () => {
		await mount();
		reply = () => {
			listed = 404;
			return refuse(404, "not_found");
		};
		expect(await hold()).toEqual({ is: "direct" });
	});

	it("别处先答了、过期了、别的设备的回答正等着送", async () => {
		await mount();
		reply = () => refuse(409, "input_resolved");
		expect(await hold()).toEqual({ is: "elsewhere", expired: false });
		reply = () => refuse(409, "question_expired");
		expect(await hold()).toEqual({ is: "elsewhere", expired: true });
		reply = () => refuse(409, "answer_held");
		expect(await hold()).toEqual({ is: "elsewhere", expired: false });
	});

	it("当场送出的（自带时限、快过期）没有撤回", async () => {
		await mount();
		reply = (key) =>
			json(answer({ key, state: "sent", remainingMs: 0, settledAt: NOW }));
		expect(await hold()).toEqual({ is: "sent" });
	});
});

describe("撤回和结局", () => {
	it("撤回后写过的还在，再答同样的内容换新键", async () => {
		const view = await mount();
		write(view);
		await hold();
		const key = posts()[0]?.body.key as string;
		expect(askSentOf("T-1", "oqs_1")).toEqual({ key, stored: true });
		reply = () => json(answer({ key, state: "undone", remainingMs: 0 }));
		let r: unknown;
		await act(async () => {
			r = await undoHeldAnswer("hla_1");
		});
		expect(r).toBe("undone");
		expect(view.result.current.draft.answers[0]?.selected).toEqual(["不算"]);
		expect(askSentOf("T-1", "oqs_1")).toBeUndefined();
		reply = (k) => json(answer({ id: "hla_2", key: k }));
		await hold();
		expect(posts().at(-1)?.body.key).not.toBe(key);
	});

	it("撤回和发送撞上：以服务端为准", async () => {
		await mount();
		await hold();
		reply = () => json(answer({ key: "k", state: "sending", remainingMs: 0 }));
		await act(async () => {
			expect(await undoHeldAnswer("hla_1")).toBe("late");
		});
	});

	it("撤回时断网：不说撤回成了", async () => {
		await mount();
		await hold();
		listed = [answer({ key: posts()[0]?.body.key as string })];
		reply = () => {
			throw new TypeError("network");
		};
		await act(async () => {
			expect(await undoHeldAnswer("hla_1")).toBe("unknown");
		});
	});

	it("断线期间送到了：重连后对上，草稿清掉", async () => {
		const view = await mount();
		write(view);
		await hold();
		const key = posts()[0]?.body.key as string;
		listed = [answer({ key, state: "sent", remainingMs: 0, settledAt: NOW })];
		await act(async () => {
			reconnect();
			await vi.advanceTimersByTimeAsync(0);
		});
		expect(only(view)?.answer.state).toBe("sent");
		expect(view.result.current.draft.answers).toEqual([]);
	});

	it("存下以后关页面不问要不要保存；没送成又要问", async () => {
		const view = await mount();
		write(view);
		const asks = () => {
			const e = new Event("beforeunload", { cancelable: true });
			window.dispatchEvent(e);
			return e.defaultPrevented;
		};
		expect(asks()).toBe(true);
		await hold();
		expect(asks()).toBe(false);
		push(
			answer({
				key: posts()[0]?.body.key as string,
				state: "failed",
				reason: "undelivered",
				remainingMs: 0,
			}),
		);
		expect(asks()).toBe(true);
	});

	it("别的设备答的：不动这台设备写了一半的", async () => {
		const view = await mount();
		write(view);
		push(answer({ key: "别的设备" }));
		push(answer({ key: "别的设备", state: "sent", remainingMs: 0 }));
		expect(view.result.current.draft.answers).toHaveLength(1);
		expect(askSentOf("T-1", "oqs_1")).toBeUndefined();
	});
});
