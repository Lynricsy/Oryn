/**
 * mock 的常用语与习惯（M47）：常用语增删改与重排的校验（重复 409、上限 409、长度 400、ids 必须恰好全部）、按线程分组的候选
 * （首页只给常用语、开关关着时为空、未知线程 404）、主人发消息后学到习惯、接受反馈淘汰被忽略的习惯、清空，及 `composer.changed`。
 */
import { beforeEach, describe, expect, it } from "vitest";
import type { Schemas, Thread } from "../api/client";
import { MockComposer } from "./composer";
import { M44_IDS } from "./fixtures";

type Json = Record<string, unknown>;

const WORK = "T-work";
const BOT = "T-bot";
const ROOMISH = "T-other";
let sent: Json[];
let mc: MockComposer;

beforeEach(() => {
	sent = [];
	const threads = new Map<string, Thread>([
		[WORK, { id: WORK, kind: "work", projectId: "prj_x" } as Thread],
		[BOT, { id: BOT, kind: "assistant", botId: M44_IDS.primary } as Thread],
		[ROOMISH, { id: ROOMISH, kind: "research" } as unknown as Thread],
	]);
	mc = new MockComposer({ threads, broadcast: (m) => sent.push(m) });
});

async function call<T>(
	method: string,
	path: string,
	body?: unknown,
): Promise<{ status: number; body: T }> {
	const req = new Request(`http://localhost/api/v1/${path}`, {
		method,
		...(body === undefined
			? {}
			: {
					body: JSON.stringify(body),
					headers: { "content-type": "application/json" },
				}),
	});
	const res = await mc.handle(req, path.split("?")[0] ?? "", method);
	if (!res) throw new Error(`${method} ${path} 没有处理`);
	const text = await res.text();
	return { status: res.status, body: (text ? JSON.parse(text) : null) as T };
}

type List = Schemas["ComposerPhraseList"];
type Sugg = Schemas["ComposerSuggestions"];

describe("MockComposer", () => {
	it("常用语：新增排最后、重复与过长被拒、改写保留位置、重排要求全部 id、删除；每次改动推 composer.changed", async () => {
		const before = (await call<List>("GET", "composer/phrases")).body.phrases;
		const add = await call<Schemas["ComposerPhrase"]>(
			"POST",
			"composer/phrases",
			{
				text: "  部署到预发  ",
			},
		);
		expect(add.status).toBe(201);
		expect(add.body.text).toBe("部署到预发");
		expect(
			(
				await call<Json>("POST", "composer/phrases", {
					text: "「部署到预发」。",
				})
			).body.code,
		).toBe("phrase_exists");
		expect(
			(
				await call<Json>("POST", "composer/phrases", {
					text: "长".repeat(121),
				})
			).status,
		).toBe(400);
		const edited = await call<Schemas["ComposerPhrase"]>(
			"PATCH",
			`composer/phrases/${add.body.id}`,
			{ text: "部署到生产" },
		);
		expect(edited.body.position).toBe(add.body.position);
		const ids = [add.body.id, ...before.map((p) => p.id)];
		expect(
			(await call<Json>("PUT", "composer/phrases/order", { ids: ids.slice(1) }))
				.status,
		).toBe(400);
		const order = await call<List>("PUT", "composer/phrases/order", { ids });
		expect(order.body.phrases[0]?.text).toBe("部署到生产");
		expect(
			(await call("DELETE", `composer/phrases/${add.body.id}`)).status,
		).toBe(204);
		expect(
			(await call("DELETE", `composer/phrases/${add.body.id}`)).status,
		).toBe(404);
		expect(sent.filter((m) => m.type === "composer.changed")).toHaveLength(4);
	});

	it("满 50 条 → 409 phrase_limit", async () => {
		const have = (await call<List>("GET", "composer/phrases")).body.phrases
			.length;
		for (let i = have; i < 50; i++)
			await call("POST", "composer/phrases", { text: `短句 ${i}` });
		const res = await call<Json>("POST", "composer/phrases", { text: "再来" });
		expect(res.status).toBe(409);
		expect(res.body.code).toBe("phrase_limit");
	});

	it("候选：首页只给常用语；工作线程按项目分组；不学的线程没有 scope；未知线程 404；开关关着时对应部分为空", async () => {
		const home = await call<Sugg>("GET", "composer/suggestions");
		expect(home.body.scope).toBeUndefined();
		expect(home.body.phrases.length).toBeGreaterThan(0);
		expect(home.body.habits).toEqual([]);
		for (let i = 0; i < 3; i++) mc.learn(WORK, "跑一下 lint");
		mc.learn(WORK, "只说过一次");
		mc.learn(WORK, "要不要我再跑一遍？");
		mc.learn(WORK, "[Oryn schedule] 早报");
		const work = await call<Sugg>(
			"GET",
			`composer/suggestions?threadId=${WORK}`,
		);
		expect(work.body.scope).toBe("project:prj_x");
		expect(work.body.habits.map((h) => h.text)).toEqual(["跑一下 lint"]);
		const other = await call<Sugg>(
			"GET",
			`composer/suggestions?threadId=${ROOMISH}`,
		);
		expect(other.body.scope).toBeUndefined();
		expect(
			(await call("GET", "composer/suggestions?threadId=T-none")).status,
		).toBe(404);
		await call("PUT", "composer/settings", { learning: false, phrases: false });
		const off = await call<Sugg>(
			"GET",
			`composer/suggestions?threadId=${WORK}`,
		);
		expect(off.body).toEqual({
			scope: "project:prj_x",
			phrases: [],
			habits: [],
		});
	});

	it("反馈：被忽略 4 次且从没接受的习惯淘汰；清空学习记录后没有习惯", async () => {
		for (let i = 0; i < 3; i++) {
			mc.learn(WORK, "看日志");
			mc.learn(WORK, "跑测试");
		}
		for (let i = 0; i < 4; i++)
			expect(
				(
					await call("POST", "composer/feedback", {
						threadId: WORK,
						accepted: "跑测试",
						shown: ["跑测试", "看日志"],
					})
				).status,
			).toBe(204);
		const left = await call<Sugg>(
			"GET",
			`composer/suggestions?threadId=${WORK}`,
		);
		expect(left.body.habits.map((h) => h.text)).toEqual(["跑测试"]);
		expect(
			(await call("POST", "composer/shown", { threadId: WORK, shown: ["x"] }))
				.status,
		).toBe(204);
		expect((await call("DELETE", "composer/habits")).status).toBe(204);
		const bot = await call<Sugg>("GET", `composer/suggestions?threadId=${BOT}`);
		expect(bot.body.scope).toBe(`bot:${M44_IDS.primary}`);
		expect(bot.body.habits).toEqual([]);
		expect(sent.at(-1)).toEqual({ type: "composer.changed" });
	});
});
