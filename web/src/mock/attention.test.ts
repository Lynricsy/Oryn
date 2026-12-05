/**
 * mock 的跨 Bot「等你的」与「接下来」（M48）：夹具覆盖每类卡、Bot 派出的 worker、定时、GitHub 触发（带 botId）与研究话题；
 * botId 过滤与 404；广播后节流重算、变了才推 `attention.changed`。
 */
import { afterEach, describe, expect, it, vi } from "vitest";
import type { Schemas, Thread } from "../api/client";
import {
	ATTENTION_EVERY_MS,
	M48_ATTENTION_IDS,
	MockAttention,
} from "./attention";
import { M44_IDS } from "./fixtures";
import { M48_CONFIRM_NOTE, resetNotifyMock } from "./notify";
import { MockServer } from "./server";

type Attention = Schemas["AssistantAttention"];

async function get(s: MockServer, query = "") {
	const res = await s.handleFetch(
		new Request(`http://x/api/v1/assistant/attention${query}`),
	);
	if (!res) throw new Error("mock 未处理 assistant/attention");
	return { status: res.status, json: (await res.json()) as Attention };
}

afterEach(() => {
	vi.useRealTimers();
});

describe("mock assistant/attention", () => {
	it("夹具覆盖每类卡、worker、定时、触发与研究话题；按 createdAt 从旧到新", async () => {
		const s = new MockServer();
		const { status, json } = await get(s);
		expect(status).toBe(200);
		const kinds = new Set(json.waiting.map((w) => w.kind));
		expect([...kinds].sort()).toEqual(
			["ask", "confirm", "desktop_ask", "gate", "gate_queued", "worker"].sort(),
		);
		const times = json.waiting.map((w) => w.createdAt);
		expect(times).toEqual([...times].sort((a, b) => a - b));
		const worker = json.waiting.find((w) => w.kind === "worker");
		expect(worker?.botId).toBeTruthy();
		expect(s.threads.get(worker?.threadId ?? "")?.originBotId).toBe(
			worker?.botId,
		);
		const confirm = json.waiting.find(
			(w) => w.requestId === M48_ATTENTION_IDS.confirm,
		);
		expect(confirm).toMatchObject({
			kind: "confirm",
			botId: M44_IDS.primary,
			confirmationId: M48_ATTENTION_IDS.confirm,
		});
		expect(confirm?.request).toMatchObject({ method: "confirm" });
		expect(json.waiting.find((w) => w.kind === "gate")?.request).toBeTruthy();
		expect(
			Object.values(json.running).reduce((a, b) => a + b, 0),
		).toBeGreaterThan(0);

		const upKinds = json.upcoming.map((u) => u.kind);
		expect(upKinds).toContain("schedule");
		expect(upKinds).toContain("topic");
		// 顺序：定时 → 触发 → 话题 → 巡视建议（M49）
		expect(upKinds.join(",")).toMatch(
			/^(schedule,)+(trigger,)+(topic,)+(suggestion,?)+$/,
		);
		const trig = json.upcoming.find((u) => u.id === M48_ATTENTION_IDS.trigger);
		expect(trig).toMatchObject({
			kind: "trigger",
			botId: M44_IDS.researcher,
			event: "pull_request_opened",
		});
		expect(trig?.nextRunAt).toBeUndefined();
	});

	it("botId 过滤：只给这个 Bot 的，专职 Bot 没有研究话题；不存在 → 404", async () => {
		const s = new MockServer();
		const { json } = await get(s, `?botId=${M44_IDS.researcher}`);
		expect(json.waiting.length).toBeGreaterThan(0);
		for (const w of json.waiting) expect(w.botId).toBe(M44_IDS.researcher);
		for (const u of json.upcoming) expect(u.botId).toBe(M44_IDS.researcher);
		expect(json.upcoming.some((u) => u.kind === "topic")).toBe(false);
		expect(
			Object.keys(json.running).every((k) => k === M44_IDS.researcher),
		).toBe(true);
		expect((await get(s, "?botId=bot_nope")).status).toBe(404);
	});

	it("广播后节流 1 秒重算，变了才推 attention.changed", () => {
		vi.useFakeTimers();
		const sent: Record<string, unknown>[] = [];
		const pendingUi = new Map<string, Record<string, unknown>[]>();
		const threads = new Map<string, Thread>([
			[
				"T-a",
				{
					id: "T-a",
					kind: "assistant",
					botId: M44_IDS.primary,
					title: "a",
					stateChangedAt: 1,
				} as Thread,
			],
		]);
		const ma = new MockAttention({
			threads,
			pendingUi,
			botState: (id) => (id === M44_IDS.primary ? "ok" : undefined),
			schedules: () => [],
			triggers: new Map(),
			projects: () => [],
			topics: () => [],
			broadcast: (m) => sent.push(m),
		});
		// 夹具不落在这些线程上：一开始只有主 Bot 电脑屏的 desktop_ask
		expect(ma.snapshot("").waiting.map((w) => w.kind)).toEqual(["desktop_ask"]);

		pendingUi.set("T-a", [
			{
				type: "extension_ui_request",
				id: "ui-1",
				method: "input",
				title: "Name?",
			},
		]);
		ma.observe({ type: "frame", frame: { type: "extension_ui_request" } });
		ma.observe({ type: "index.patch" });
		vi.advanceTimersByTime(0);
		expect(sent).toEqual([{ type: "attention.changed" }]);

		// 变了：距上次推送不满 1 秒时等满 1 秒再推
		vi.advanceTimersByTime(ATTENTION_EVERY_MS / 2);
		pendingUi.set("T-a", []);
		ma.observe({ type: "ui.resolved" });
		vi.advanceTimersByTime(ATTENTION_EVERY_MS / 2 - 1);
		expect(sent).toHaveLength(1);
		vi.advanceTimersByTime(1);
		expect(sent).toHaveLength(2);

		// 没变：不推；不相关的消息不触发重算
		ma.observe({ type: "index.patch" });
		ma.observe({ type: "pong" });
		ma.observe({ type: "frame", frame: { type: "message_update" } });
		vi.advanceTimersByTime(2 * ATTENTION_EVERY_MS);
		expect(sent).toHaveLength(2);
	});

	it("确认卡带上通知 mock 里对应的 input 通知与一触作答；通知解决后不再带", async () => {
		resetNotifyMock();
		const s = new MockServer();
		const confirm = (await get(s)).json.waiting.find(
			(w) => w.requestId === M48_ATTENTION_IDS.confirm,
		);
		expect(confirm?.notificationId).toBe(M48_CONFIRM_NOTE);
		expect(confirm?.quickAnswer?.options.map((o) => o.role)).toEqual([
			"yes",
			"no",
		]);
		// 别的卡没有对应的通知
		expect(
			(await get(s)).json.waiting.find(
				(w) => w.requestId === M48_ATTENTION_IDS.ask,
			)?.notificationId,
		).toBeUndefined();
		await s.handleFetch(
			new Request(`http://x/api/v1/notifications/${M48_CONFIRM_NOTE}/answer`, {
				method: "POST",
				body: JSON.stringify({ option: 1 }),
			}),
		);
		const after = (await get(s)).json.waiting.find(
			(w) => w.requestId === M48_ATTENTION_IDS.confirm,
		);
		expect(after?.notificationId).toBeUndefined();
		resetNotifyMock();
	});
});
