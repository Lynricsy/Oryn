import { afterEach, expect, it, vi } from "vitest";
import type { Thread } from "../api/client";
import { MAIN_THREAD } from "./fixtures";
import { MockServer } from "./server";

afterEach(() => vi.unstubAllGlobals());

const threadPath = `threads/${MAIN_THREAD}`;
const settings = "settings/quota-recovery";

function sample(phase: string | null) {
	vi.stubGlobal("localStorage", {
		getItem: (key: string) => (key === "oryn.mock.recovery" ? phase : null),
	});
	const server = new MockServer();
	const call = async (path: string, data?: unknown, method = "POST") => {
		const res = await server.handleFetch(
			new Request(`http://x/api/v1/${path}`, {
				method: data === undefined ? "GET" : method,
				body: JSON.stringify(data),
			}),
		);
		if (!res) throw new Error(`未处理 ${path}`);
		return res;
	};
	const read = async (): Promise<Thread> => {
		const res = await call(threadPath);
		if (!res.ok) throw new Error("读取模拟线程失败");
		return res.json();
	};
	const card = async () => {
		const r = (await read()).recovery;
		if (!r) throw new Error("缺少恢复记录");
		return r;
	};
	const act = (action: string, data: unknown) =>
		call(`${threadPath}/recovery/${action}`, data);
	return { server, call, read, card, act };
}

it("登录聚合关闭后单卡仍可继续，旧卡不能重复触发", async () => {
	const { call, card } = sample("login_ready");
	const { provider } = await card();
	const list = async () =>
		(
			await call(`recovery/login?provider=${encodeURIComponent(provider)}`)
		).json();
	const apply = async (action: string, items: unknown[]) =>
		(await call("recovery/login", { provider, action, items })).json();
	const rows = await list();
	expect(rows).toHaveLength(1);
	expect(await apply("dismiss", rows)).toEqual([
		{ threadId: MAIN_THREAD, status: "dismissed" },
	]);
	expect(await list()).toEqual([]);
	expect(await apply("continue", rows)).toEqual([
		{ threadId: MAIN_THREAD, status: "changed", reason: "recovery_changed" },
	]);
	const current = await card();
	expect(current.actions).toContain("continue");
	expect(
		await apply("continue", [{ ...current, threadId: MAIN_THREAD }]),
	).toEqual([{ threadId: MAIN_THREAD, status: "continued" }]);
	expect((await card()).phase).toBe("waiting");
});

it("旧卡不能停止等待，停下后保留原失败条目，只有新版本可以手动重试一次", async () => {
	const { card, act, server } = sample("waiting");
	const r = await card();
	const failure = server.entries
		.get(MAIN_THREAD)
		?.find((e) => e.entryId === r.entryId);
	expect(failure?.payload).toMatchObject({
		message: { role: "assistant", stopReason: "error" },
	});
	const wrong = await act("stop", { id: r.id, revision: r.revision + 1 });
	expect(wrong.status).toBe(409);
	expect(await wrong.json()).toMatchObject({ code: "recovery_changed" });
	expect((await act("stop", { id: "old", revision: r.revision })).status).toBe(
		409,
	);
	expect((await act("stop", r)).status).toBe(204);
	const stopped = await card();
	expect(stopped).toMatchObject({
		entryId: r.entryId,
		phase: "stopped",
		reason: "owner_stopped",
		actions: ["change_role", "retry"],
	});
	expect(stopped.checkAt).toBeUndefined();
	expect(stopped.resumeAt).toBeUndefined();
	expect((await act("retry", r)).status).toBe(409);
	expect((await act("retry", stopped)).status).toBe(204);
	const retry = await card();
	expect(retry).toMatchObject({
		phase: "waiting",
		reason: "manual_retry",
		actions: ["stop_waiting"],
		entryId: r.entryId,
	});
	expect(retry.id).not.toBe(stopped.id);
	expect(retry.revision).toBeGreaterThan(stopped.revision);
	const old = await act("retry", stopped);
	expect(old.status).toBe(409);
	expect(await old.json()).toMatchObject({ code: "recovery_replaced" });
	expect((await act("stop", stopped)).status).toBe(409);
	expect(await card()).toEqual(retry);
});

it.each([
	{
		selection: { role: "default" },
		provider: "anthropic",
		model: "claude-opus-5-5",
		origin: { source: "role", role: "default", alias: "Cyrene" },
	},
	{
		selection: { provider: "google", modelId: "gemini-4-carbon" },
		provider: "google",
		model: "gemini-4-carbon",
		origin: { source: "manual" },
	},
])(
	"卡片选择 $selection 写真实来源，旧卡不能重复操作",
	async ({ selection, provider, model, origin }) => {
		const { server, read, act, card } = sample("waiting");
		const old = await card();
		const data = { id: old.id, revision: old.revision, ...selection };
		const results = await Promise.all([act("role", data), act("role", data)]);
		expect(results.map((res) => res.status).sort()).toEqual([204, 409]);
		const next = await card();
		expect(next.id).not.toBe(old.id);
		expect(next.revision).toBeGreaterThan(old.revision);
		expect(next).toMatchObject({
			phase: "waiting",
			reason: "model_selected",
			provider,
			model,
			entryId: old.entryId,
		});
		expect(next.role).toBe(origin.role);
		expect(next.resumeAt).toBe(next.since);
		expect((await read()).model).toEqual({ provider, id: model });
		expect(server.states.get(MAIN_THREAD)?.model?.id).toBe(model);
		const entries = server.entries.get(MAIN_THREAD) ?? [];
		expect(
			entries.slice(entries.findIndex((e) => e.entryId === old.entryId) + 1),
		).toMatchObject([
			{
				type: "model_change",
				payload: { model: `${provider}/${model}`, role: "default" },
			},
			{
				type: "custom",
				payload: {
					customType: "oryn-model-source",
					data: { v: 1, ...origin, model: `${provider}/${model}` },
				},
			},
		]);
	},
);

it("不接受冲突的模型和角色，角色不可用时停下而不是沿原定时启动", async () => {
	const { act, card } = sample("waiting");
	const { id, revision } = await card();
	expect(
		(
			await act("role", {
				id,
				revision,
				role: "Mare",
				provider: "openai",
				modelId: "gpt-6.1-sol",
			})
		).status,
	).toBe(400);
	const unavailable = await act("role", { id, revision, role: "missing" });
	expect(unavailable.status).toBe(409);
	expect(await unavailable.json()).toMatchObject({ code: "model_unavailable" });
	expect(await card()).toMatchObject({
		phase: "stopped",
		reason: "model_unavailable",
	});
});

it("只能使用当前卡的动作，已发出的回合不因关开关或旧卡而停止", async () => {
	const weekly = sample("stopped");
	const r = await weekly.card();
	expect(r.actions).toContain("wait");
	expect(r.checkAt).toBeUndefined();
	expect((await weekly.act("retry", r)).status).toBe(409);
	const unsafe = sample("unsafe_retry");
	const u = await unsafe.card();
	const denied = await unsafe.act("role", {
		id: u.id,
		revision: u.revision,
		role: "Mare",
	});
	expect(denied.status).toBe(409);
	expect(await denied.json()).toMatchObject({ code: "recovery_gone" });
	expect((await unsafe.act("retry", u)).status).toBe(204);
	const sent = sample("resuming");
	const before = await sent.card();
	await sent.call(settings, { enabled: false }, "PUT");
	expect(await sent.card()).toEqual(before);
	const stop = await sent.act("stop", before);
	expect(stop.status).toBe(409);
	expect(await stop.json()).toMatchObject({ code: "recovery_sent" });
});

it("开关默认关，关掉后再打开不复活，单卡继续核对供应商与版本", async () => {
	const { call, card, read } = sample("waiting");
	const save = (enabled: unknown) => call(settings, { enabled }, "PUT");
	expect(await (await call(settings)).json()).toEqual({ enabled: false });
	expect(await (await save(true)).json()).toEqual({ enabled: true });
	expect((await save("false")).status).toBe(400);
	expect(await (await call(settings)).json()).toEqual({ enabled: true });
	const old = await card();
	expect((await read()).state).not.toBe("working");
	expect(old.actions).toContain("stop_waiting");
	expect(old.checkAt).toBe(old.resumeAt);
	expect(await (await save(false)).json()).toEqual({ enabled: false });
	const off = await card();
	expect(off).toMatchObject({
		phase: "stopped",
		reason: "disabled",
		actions: ["continue", "change_role"],
	});
	expect(off.checkAt).toBeUndefined();
	expect(off.resumeAt).toBeUndefined();
	await save(true);
	expect(await card()).toEqual(off);
	const resume = async (provider: string, revision: number) =>
		(
			await call("recovery/login", {
				provider,
				action: "continue",
				items: [{ threadId: MAIN_THREAD, id: off.id, revision }],
			})
		).json();
	const changed = [
		{ threadId: MAIN_THREAD, status: "changed", reason: "recovery_changed" },
	];
	expect(await resume("other", off.revision)).toEqual(changed);
	expect(await resume(off.provider, old.revision)).toEqual(changed);
	expect(await resume(off.provider, off.revision)).toEqual([
		{ threadId: MAIN_THREAD, status: "continued" },
	]);
	expect(await resume(off.provider, off.revision)).toEqual(changed);
	expect(await card()).toMatchObject({
		phase: "waiting",
		reason: "manual_continue",
		actions: ["stop_waiting"],
	});
});

it.each([
	{ type: "set_model", provider: "google", modelId: "gemini-4-carbon" },
	{ type: "oryn_select_model", role: "Mare" },
	{ type: "set_thinking_level", level: "medium" },
	{ type: "cycle_thinking_level" },
	{ type: "cycle_model" },
	{ type: "follow_up", message: "我来处理" },
])("普通 $type 只接管原等待，不创建新卡", async (frame) => {
	for (const phase of ["waiting", "model_error", null]) {
		const { server, read } = sample(phase);
		const old = (await read()).recovery;
		server.onClient(
			{ deliver: vi.fn() },
			{ type: "cmd", threadId: MAIN_THREAD, id: "takeover", frame },
		);
		const t = await read();
		if (phase === "waiting") {
			expect(t.recovery).toMatchObject({
				phase: "stopped",
				reason: "owner_took_over",
				entryId: old?.entryId,
				actions: [],
			});
			expect(t.state).not.toBe("working");
		} else {
			expect(old).toBeUndefined();
			expect(t.recovery).toBeUndefined();
		}
	}
});
