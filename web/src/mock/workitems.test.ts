/**
 * mock 事项（M49）：列表按 Bot 与开关状态分页、单条按编号或 id、现算的链接视图与「在等你」、写入规则（版本冲突、等待说明、
 * 取消理由、关闭守卫与 force）、评论、写入后推 `work_items.changed`。
 */
import { beforeEach, describe, expect, it } from "vitest";
import type { Schemas } from "../api/client";
import { M44_IDS } from "./fixtures";
import { MockServer } from "./server";
import { M49_ITEM_IDS } from "./workitems";

type Item = Schemas["WorkItem"];

let server: MockServer;
let pushed: unknown[];

beforeEach(() => {
	server = new MockServer();
	pushed = [];
	server.connect({ deliver: (m) => pushed.push(m) });
});

async function call(
	method: string,
	path: string,
	body?: unknown,
): Promise<{ status: number; json: Record<string, unknown> }> {
	const res = await server.handleFetch(
		new Request(`http://x/api/v1/${path}`, {
			method,
			...(body ? { body: JSON.stringify(body) } : {}),
		}),
	);
	if (!res) throw new Error(`no handler for ${method} ${path}`);
	return { status: res.status, json: await res.json() };
}

describe("mock work items", () => {
	it("列表按 Bot 与 open / closed 分，按编号从大到小；limit 与 cursor 分页", async () => {
		const open = await call("GET", "work-items?botId=bot_primary&status=open");
		const items = open.json.items as Item[];
		expect(items.length).toBeGreaterThan(5);
		expect(items.every((it) => it.botId === "bot_primary")).toBe(true);
		expect(
			items.every((it) => it.status !== "done" && it.status !== "canceled"),
		).toBe(true);
		const nums = items.map((it) => it.number);
		expect(nums).toEqual([...nums].sort((a, b) => b - a));
		const page = await call(
			"GET",
			"work-items?botId=bot_primary&status=open&limit=2",
		);
		expect((page.json.items as Item[]).map((it) => it.number)).toEqual(
			nums.slice(0, 2),
		);
		const next = await call(
			"GET",
			`work-items?botId=bot_primary&status=open&limit=2&cursor=${page.json.nextCursor}`,
		);
		expect((next.json.items as Item[])[0]?.number).toBe(nums[2]);
		const closed = await call(
			"GET",
			`work-items?botId=${M44_IDS.researcher}&status=closed`,
		);
		expect((closed.json.items as Item[]).map((it) => it.status)).toEqual([
			"done",
		]);
	});

	it("现算：等你的确认卡与在等作答的线程是 needsYou；没读到的 PR 是 unread 并算未完成的工作；线程上的 PR 是派生链接", async () => {
		const release = (await call("GET", `work-items/${M49_ITEM_IDS.release}`))
			.json as unknown as Item;
		expect(release.needsYou).toBe(true);
		expect(release.waitingOn).toEqual([
			{ kind: "card", id: "cfm_01JDM48CONFIRM0000000001" },
		]);
		expect(release.links.find((l) => l.kind === "pr")).toMatchObject({
			state: "open",
			checks: "failure",
		});
		const docker = (await call("GET", `work-items/${M49_ITEM_IDS.docker}`))
			.json as unknown as Item;
		expect(docker.waitingOn[0]?.kind).toBe("thread");
		const upstream = (await call("GET", "work-items/17"))
			.json as unknown as Item;
		expect(upstream.links[0]?.state).toBe("unread");
		expect(upstream.openWork).toEqual([
			{ kind: "pr", ref: "can1357/oh-my-pi#2211", state: "unread" },
		]);
		const ws = (await call("GET", "work-items/15")).json as unknown as Item;
		expect(ws.links.find((l) => l.derived)).toMatchObject({
			kind: "pr",
			ref: "oryn-demo/webapp#7",
			viaThreadId: ws.links[0]?.ref,
		});
		// 按 id 也能取
		const byId = await call("GET", `work-items/${release.id}`);
		expect(byId.json.number).toBe(M49_ITEM_IDS.release);
	});

	it("写入规则：版本不符 409 item_changed；waiting 要单行 note；canceled 要 reason；还有未完成的工作时关闭被拦，force + reason 可关", async () => {
		const ref = `work-items/${M49_ITEM_IDS.release}`;
		const cur = (await call("GET", ref)).json as unknown as Item;
		expect(
			(
				await call("PATCH", ref, {
					expectedVersion: cur.version - 1,
					title: "x",
				})
			).json.code,
		).toBe("item_changed");
		expect(
			(
				await call("PATCH", ref, {
					expectedVersion: cur.version,
					status: "waiting",
				})
			).status,
		).toBe(400);
		expect(
			(
				await call("PATCH", ref, {
					expectedVersion: cur.version,
					status: "canceled",
				})
			).status,
		).toBe(400);
		const blocked = await call("PATCH", ref, {
			expectedVersion: cur.version,
			status: "done",
		});
		expect(blocked.status).toBe(409);
		expect(blocked.json.code).toBe("item_has_open_work");
		pushed = [];
		const forced = await call("PATCH", ref, {
			expectedVersion: cur.version,
			status: "done",
			force: true,
			reason: "PR 由别人接手",
		});
		expect(forced.status).toBe(200);
		expect(forced.json).toMatchObject({
			status: "done",
			closeNote: "PR 由别人接手",
			version: cur.version + 1,
		});
		expect(pushed).toContainEqual({
			type: "work_items.changed",
			botId: "bot_primary",
		});
		const events = (await call("GET", `${ref}/events`)).json
			.events as Schemas["WorkItemEvent"][];
		expect(events.at(-1)).toMatchObject({
			kind: "status",
			actorKind: "owner",
			data: {
				from: "working",
				to: "done",
				reason: "PR 由别人接手",
				force: true,
			},
		});
	});

	it("新建与评论：201 返回事项，评论记成事件", async () => {
		// 图标必填且须是 Nerd 字形
		for (const icon of [undefined, "🧪", "A"])
			expect(
				(
					await call("POST", "work-items", {
						botId: "bot_primary",
						title: "x",
						...(icon === undefined ? {} : { icon }),
					})
				).status,
			).toBe(400);
		const made = await call("POST", "work-items", {
			botId: "bot_primary",
			title: "  写周报 ",
			icon: "\u{F0093}",
			status: "planned",
		});
		expect(made.status).toBe(201);
		expect(made.json).toMatchObject({
			title: "写周报",
			icon: "\u{F0093}",
			status: "planned",
			createdBy: "owner",
		});
		const n = made.json.number as number;
		const c = await call("POST", `work-items/${n}/comments`, {
			text: "周五前",
		});
		expect(c.status).toBe(201);
		const events = (await call("GET", `work-items/${n}/events`)).json
			.events as Schemas["WorkItemEvent"][];
		expect(events.map((e) => e.kind)).toEqual(["made", "commented"]);
		expect(
			(
				await call("POST", "work-items", {
					botId: "bot_nope",
					title: "x",
					icon: "\u{F0093}",
				})
			).status,
		).toBe(404);
	});
});
