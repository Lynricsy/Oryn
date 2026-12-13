/**
 * mock 的主人投递（M52，`POST threads/{id}/messages`）：工作线程带附件成功、同一个 key 只投递一次；斜杠命令、空消息、
 * key 不合法 → 400；归档 → 409；工作线程不收文件库、协调对话不收附件；协调对话带文件库文件成功；线程不存在 → 404。
 */
import { beforeEach, describe, expect, it, vi } from "vitest";
import type { Schemas, Thread } from "../api/client";
import { MockServer } from "./server";

let server: MockServer;

beforeEach(() => {
	server = new MockServer();
	server.delay = 0;
});

async function call(
	method: string,
	path: string,
	body?: BodyInit | object,
): Promise<{ status: number; body: Record<string, unknown> }> {
	const raw = body instanceof Uint8Array || typeof body === "string";
	const res = await server.handleFetch(
		new Request(`http://mock/api/v1/${path}`, {
			method,
			...(body === undefined
				? {}
				: raw
					? { body: body as BodyInit }
					: {
							body: JSON.stringify(body),
							headers: { "content-type": "application/json" },
						}),
		}),
	);
	if (!res) throw new Error(`${method} ${path} 没有处理`);
	const text = await res.text();
	return { status: res.status, body: text ? JSON.parse(text) : {} };
}

const post = (id: string, body: object) =>
	call("POST", `threads/${id}/messages`, body);

/** 线程里 user 消息的正文：runPrompt 在后台写 user 条目，等它落进 entries。 */
function userTexts(id: string, n: number): Promise<string[]> {
	return vi.waitFor(() => {
		const texts: string[] = [];
		for (const e of server.entries.get(id) ?? []) {
			const p: unknown = e.payload;
			if (!p || typeof p !== "object" || !("message" in p)) continue;
			const msg: unknown = p.message;
			if (
				msg &&
				typeof msg === "object" &&
				"role" in msg &&
				msg.role === "user" &&
				"content" in msg
			)
				texts.push(String(msg.content));
		}
		if (texts.length < n)
			throw new Error(`thread ${id} 只有 ${texts.length} 条 user 消息`);
		return texts;
	});
}

function pick(pred: (t: Thread) => boolean): Thread {
	const t = [...server.threads.values()].find(pred);
	if (!t) throw new Error("fixture 里没有合适的线程");
	server.entries.set(t.id, []);
	return t;
}

describe("mock：threads/{id}/messages", () => {
	it("工作线程：带附件投递、同一个 key 只投递一次；各种拒绝", async () => {
		const t = pick((x) => (x.kind ?? "work") === "work" && !x.archivedAt);
		const up = await call(
			"POST",
			"attachments?name=shot.png",
			new Uint8Array([1, 2, 3]),
		);
		expect(up.status).toBe(201);
		const att = up.body as Schemas["Attachment"];

		const body = {
			message: "看看这张图",
			key: "share-0001",
			attachments: [att.id],
		};
		for (let i = 0; i < 2; i++) {
			const r = await post(t.id, body);
			expect(r.status).toBe(202);
			expect(r.body).toEqual({ threadId: t.id, queued: true });
		}
		expect(
			(await post(t.id, { message: "again", key: "share-0002" })).status,
		).toBe(202);
		const texts = await userTexts(t.id, 2);
		expect(texts).toHaveLength(2);
		expect(texts[0]).toMatch(/^看看这张图\n\n<oryn-attachments>/);
		expect(texts[0]).toContain(`/${att.id}/shot.png`);
		expect(texts[1]).toBe("again");

		for (const [b, status, code] of [
			[{ message: "/model x", key: "share-0003" }, 400, "invalid_request"],
			[{ message: "  ", key: "share-0004" }, 400, "invalid_request"],
			[{ message: "x", key: "short" }, 400, "invalid_request"],
			[{ message: "x", key: "share-0005", files: ["afl_x"] }, 400, "invalid"],
		] as const) {
			const r = await post(t.id, b);
			expect([r.status, r.body.code]).toEqual([status, code]);
		}
		expect(
			(await post("T-missing", { message: "x", key: "share-0006" })).status,
		).toBe(404);

		server.threads.set(t.id, { ...t, archivedAt: Date.now() });
		const r = await post(t.id, { message: "x", key: "share-0007" });
		expect([r.status, r.body.code]).toEqual([409, "archived"]);
	});

	it("协调对话：带文件库文件投递（沙箱路径）、不收附件", async () => {
		const t = pick((x) => x.kind === "assistant" && !x.archivedAt);
		const up = await call(
			"POST",
			"assistant/files?name=brief.txt",
			new TextEncoder().encode("brief"),
		);
		expect(up.status).toBe(201);
		const file = up.body as Schemas["AssistantFile"];

		const ok = await post(t.id, {
			message: "读一下",
			key: "share-c001",
			files: [file.id],
		});
		expect(ok.status).toBe(202);
		const [text] = await userTexts(t.id, 1);
		expect(text).toContain(`~/library/threads/${t.id}/${file.id}/brief.txt`);

		const r = await post(t.id, {
			message: "x",
			key: "share-c002",
			attachments: ["att_x"],
		});
		expect([r.status, r.body.code]).toEqual([400, "coordinator_restricted"]);
	});
});
