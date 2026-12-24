/** 标注着排队消息里的图时，那条消息去了哪（T28）：行不见了不等于送达，只认服务端推来的依据。 */
import { beforeEach, expect, it } from "vitest";
import { type QueuedRef, queuedFate, queuedRef } from "./queued-image";
import {
	addOptimisticQueue,
	getThreadStore,
	resetThreadStores,
	settleOptimisticQueue,
} from "./stores";

const T = "T-0193a1b2-0000-7000-8000-0000000000fc";
beforeEach(() => resetThreadStores());

const state = () => getThreadStore(T).getState();
const frame = (f: { type: string } & Record<string, unknown>) =>
	state().apply([{ type: "frame", frame: f }]);
const queue = (
	steering: [string, string][],
	followUp: [string, string][] = [],
) => {
	const items = (l: [string, string][]) =>
		l.map(([id, text]) => ({ id, text, editable: true, timestamp: 1 }));
	frame({
		type: "queue_update",
		steering: items(steering),
		followUp: items(followUp),
	});
};
const user = (text: string) =>
	frame({
		type: "message_start",
		message: { role: "user", content: [{ type: "text", text }], timestamp: 2 },
	});
const fate = (ref: QueuedRef, id = ref.id) => queuedFate(state(), ref, id);

it("被读走：排队区里没了、又作为用户消息进了会话，才算送达", () => {
	queue([["s1", "看图"]]);
	const ref = queuedRef(T, "s1", "看图");
	expect(fate(ref).fate).toBe("queued");
	queue([]);
	expect(fate(ref).fate).toBe("unknown");
	user("看图");
	expect(fate(ref).fate).toBe("delivered");
});

it("打开之前就在会话里的同文消息不算它", () => {
	user("看图");
	queue([["s1", "看图"]]);
	const ref = queuedRef(T, "s1", "看图");
	queue([]);
	expect(fate(ref).fate).toBe("unknown");
});

it("别处移走：服务端说了才算移走", () => {
	queue([["s1", "看图"]]);
	const ref = queuedRef(T, "s1", "看图");
	frame({ type: "queue_removed", queueIds: ["s1"] });
	expect(fate(ref).fate).toBe("queued");
	queue([]);
	expect(fate(ref).fate).toBe("removed");
});

it("刚发出的换成正式 id、从引导变成排队、别处改了正文：都还在排队", () => {
	const opt = addOptimisticQueue(T, "steering", "看图");
	const ref = queuedRef(T, opt, "看图");
	queue([["s7", "看图"]]);
	settleOptimisticQueue(T, opt);
	const now = fate(ref);
	expect(now).toEqual({ id: "s7", fate: "queued" });
	queue([], [["s7", "看图"]]);
	expect(fate(ref, now.id).fate).toBe("queued");
	queue([], [["s7", "改过"]]);
	expect(fate(ref, now.id).fate).toBe("queued");
	queue([]);
	frame({ type: "queue_removed", queueIds: ["s7"] });
	expect(fate(ref, now.id).fate).toBe("removed");
});

it("同文的另一条被读走：不当成这一条送达；两条都进了会话才算", () => {
	queue([
		["s1", "看图"],
		["s2", "看图"],
	]);
	const ref = queuedRef(T, "s2", "看图");
	queue([["s2", "看图"]]);
	user("看图");
	expect(fate(ref).fate).toBe("queued");
	queue([]);
	expect(fate(ref).fate).toBe("unknown");
	frame({ type: "message_end", message: { role: "user", content: "看图" } });
	user("看图");
	expect(fate(ref).fate).toBe("delivered");
});

it("agent 换了进程、断线重连：排队区没了，说不准", () => {
	queue([["s1", "看图"]]);
	const ref = queuedRef(T, "s1", "看图");
	state().patchLocal({ queueItems: null, queue: null });
	expect(fate(ref).fate).toBe("unknown");
	queue([["s1", "看图"]]);
	expect(fate(ref).fate).toBe("queued");
});
