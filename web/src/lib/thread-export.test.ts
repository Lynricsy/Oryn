import { afterEach, describe, expect, it, vi } from "vitest";
import { ApiError, type Entry } from "../api/client";
import { MAIN_THREAD, SESSION_FILE } from "../mock/fixtures";
import { MockServer } from "../mock/server";
import { exportThread, isThreadExportConflict } from "./thread-export";

afterEach(() => vi.unstubAllGlobals());

const marker = `sk-${"a".repeat(24)}`;

function message(
	seq: number,
	parentId: string | undefined,
	message: Record<string, unknown>,
): Entry {
	return {
		seq,
		file: SESSION_FILE,
		entryId: `e${seq}`,
		parentId,
		type: "message",
		payload: { type: "message", message },
	};
}

function conversation() {
	const server = new MockServer();
	server.entries.set(MAIN_THREAD, [
		message(1, undefined, { role: "user", content: "看一下 <script>" }),
		message(2, "e1", { role: "assistant", content: `旧分支 ${marker}` }),
		message(3, "e1", {
			role: "assistant",
			content: [
				{ type: "text", text: "读取文件" },
				{
					type: "toolCall",
					id: "c",
					name: "read",
					arguments: { path: "a.ts" },
				},
			],
		}),
		message(4, "e3", {
			role: "toolResult",
			toolCallId: "c",
			toolName: "read",
			content: [{ type: "text", text: "读取完成" }],
			details: { nested: [{ token: marker }] },
		}),
	]);
	vi.stubGlobal("fetch", async (req: Request) => {
		const res = await server.handleFetch(req);
		if (!res) throw new Error(`未处理请求 ${req.url}`);
		return res;
	});
	return server;
}

describe("对话导出", () => {
	it.each(["space", "assistant"] as const)("不导出 %s 线程", async (kind) => {
		const server = conversation();
		const t = server.threads.get(MAIN_THREAD);
		if (!t) throw new Error("缺少工作线程样本");
		server.threads.set(t.id, { ...t, kind });
		await expect(exportThread(t.id, { format: "json" })).rejects.toMatchObject({
			status: 404,
			code: "not_found",
		});
	});

	it.each(["md", "json", "html"] as const)(
		"%s：扫描范围内工具结果的嵌套字段，确认后可下载",
		async (format) => {
			conversation();
			const error = await exportThread(MAIN_THREAD, { format }).catch(
				(e: unknown) => e,
			);
			if (!isThreadExportConflict(error)) throw new Error("没有返回扫描冲突");
			expect(error.body.scan).toMatchObject({
				scanned: 3,
				findings: [
					{ seq: 4, tool: "read", role: "toolResult", rule: "api_key_sk" },
				],
			});
			expect(JSON.stringify(error.body)).not.toContain(marker);

			expect(error.body.untilSeq).toBe(4);
			const { blob, filename } = await exportThread(MAIN_THREAD, {
				format,
				acknowledgeFindings: true,
				ackToken: error.body.scanToken,
			});
			expect(filename).toBe(`${MAIN_THREAD}.${format}`);
			const text = await blob.text();
			expect(text).toContain("读取文件");
			expect(text).not.toContain("旧分支");
			if (format === "json") {
				expect(JSON.parse(text)).toMatchObject([
					{ seq: 1 },
					{ seq: 3 },
					{
						seq: 4,
						payload: { message: { details: { nested: [{ token: marker }] } } },
					},
				]);
			} else {
				expect(text).toMatch(/<details>.*read.*a\.ts.*读取完成.*<\/details>/s);
				if (format === "html") {
					expect(text).toContain("&lt;script&gt;");
					expect(text).not.toContain("<script>");
				}
			}
			const safe = await exportThread(MAIN_THREAD, {
				format,
				mode: "live",
				after: 1,
				untilSeq: 3,
			});
			const selected = await safe.blob.text();
			expect(selected).toContain("读取文件");
			expect(selected).not.toContain("看一下");
		},
	);

	it("追加消息或切换叶子后不接受旧的确认指纹", async () => {
		const server = conversation();
		const scan = async (ackToken?: string) => {
			const error = await exportThread(
				MAIN_THREAD,
				ackToken
					? { format: "md", acknowledgeFindings: true, ackToken }
					: { format: "md" },
			).catch((e: unknown) => e);
			if (!isThreadExportConflict(error)) throw new Error("未要求重新确认");
			return error.body;
		};
		const initial = await scan();
		server.entries
			.get(MAIN_THREAD)
			?.push(message(5, "e4", { role: "user", content: marker }));
		const added = await scan(initial.scanToken);
		expect(added.untilSeq).toBe(5);
		expect(added.scanToken).not.toBe(initial.scanToken);
		const thread = server.threads.get(MAIN_THREAD);
		if (!thread) throw new Error("缺少工作线程样本");
		server.threads.set(thread.id, { ...thread, leafEntryId: "e2" });
		const switched = await scan(added.scanToken);
		expect(switched.scanToken).not.toBe(added.scanToken);
		expect(switched.scan.findings[0]?.entryId).toBe("e2");
	});

	it("先回溯活动分支再按序号过滤，截止在旧分支时不导出旧分支", async () => {
		conversation();
		const { blob } = await exportThread(MAIN_THREAD, {
			format: "json",
			after: 1,
			untilSeq: 2,
		});
		expect(JSON.parse(await blob.text())).toEqual([]);
	});

	it("拒绝倒置的序号区间，不返回看似成功的空文件", async () => {
		conversation();
		await expect(
			exportThread(MAIN_THREAD, { format: "md", after: 3, untilSeq: 2 }),
		).rejects.toMatchObject({ status: 400 });
	});

	it("保留 JSON 的原始空白和大整数，并采用附件名", async () => {
		const raw = '[ { "seq": 9007199254740993 } ]\n';
		vi.stubGlobal(
			"fetch",
			async () =>
				new Response(raw, {
					headers: {
						"Content-Type": "application/json",
						"Content-Disposition": "attachment; filename*=UTF-8''chat.json",
					},
				}),
		);
		const { blob, filename } = await exportThread(MAIN_THREAD, {
			format: "json",
		});
		expect(filename).toBe("chat.json");
		expect(await blob.text()).toBe(raw);
	});

	it("其他冲突不能当作可确认的扫描结果", () => {
		expect(isThreadExportConflict(new ApiError(409, "busy", "busy"))).toBe(
			false,
		);
	});

	it("空范围返回空附件，缺少附件名时仍能保存", async () => {
		vi.stubGlobal(
			"fetch",
			async () =>
				new Response(null, {
					headers: { "Content-Length": "0", "Content-Type": "text/markdown" },
				}),
		);
		const { blob, filename } = await exportThread(MAIN_THREAD, {
			format: "md",
			untilSeq: 0,
		});
		expect(blob.size).toBe(0);
		expect(filename).toBe(`${MAIN_THREAD}.md`);
	});
});
