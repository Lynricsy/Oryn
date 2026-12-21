import { afterEach, describe, expect, it, vi } from "vitest";
import { MAIN_THREAD } from "../mock/fixtures";
import { MockServer } from "../mock/server";
import { sqliteRows, sqliteSchema, sqliteTables } from "./sqlite-api";

afterEach(() => vi.unstubAllGlobals());

describe("SQLite 只读浏览", () => {
	it("仅请求三个 JSON 接口，不下载整库；路径、标识符和分页参数原样传递", async () => {
		const requests: {
			method: string;
			path: string;
			query: Record<string, string>;
		}[] = [];
		const file = { thread: "T-1", path: "数据/a + b&c?#.db" };
		const table = '订单 & "明细"';
		const column = {
			name: "单价 + 税",
			type: "INTEGER",
			notNull: false,
			primaryKey: 0,
		};
		const responses = [
			{ tables: [table] },
			{ columns: [column] },
			{
				columns: [column.name],
				rows: [["9223372036854775807"], [null]],
				hasMore: true,
			},
		];
		vi.stubGlobal("fetch", (request: Request) => {
			const url = new URL(request.url);
			requests.push({
				method: request.method,
				path: url.pathname,
				query: Object.fromEntries(url.searchParams),
			});
			return Response.json(responses.shift());
		});
		const root = "~/项目 + 子目录";
		const mount = "oryn-core";
		const order = "单价 + 税 desc";
		await expect(sqliteTables("orb-1", { ...file, root })).resolves.toEqual({
			tables: [table],
		});
		await expect(
			sqliteSchema("orb-1", { ...file, mount, table }),
		).resolves.toEqual({ columns: [column] });
		const page = await sqliteRows("orb-1", {
			...file,
			mount,
			table,
			limit: 2,
			offset: 0,
			order,
		});
		expect(page.rows).toEqual([["9223372036854775807"], [null]]);
		expect(page.hasMore).toBe(true);
		expect(requests).toEqual([
			{
				method: "GET",
				path: "/api/v1/orbs/orb-1/fs/sqlite/tables",
				query: { ...file, root },
			},
			{
				method: "GET",
				path: "/api/v1/orbs/orb-1/fs/sqlite/schema",
				query: { ...file, mount, table },
			},
			{
				method: "GET",
				path: "/api/v1/orbs/orb-1/fs/sqlite/rows",
				query: { ...file, mount, table, limit: "2", offset: "0", order },
			},
		]);
	});

	it.each([
		[
			"tables",
			(signal: AbortSignal) => sqliteTables("orb-1", { path: "a.db" }, signal),
		],
		[
			"schema",
			(signal: AbortSignal) =>
				sqliteSchema("orb-1", { path: "a.db", table: "t" }, signal),
		],
		[
			"rows",
			(signal: AbortSignal) =>
				sqliteRows("orb-1", { path: "a.db", table: "t" }, signal),
		],
	] as const)("%s 在请求途中取消时透传 AbortError", async (_, load) => {
		const controller = new AbortController();
		vi.stubGlobal("fetch", (_request: Request, init?: RequestInit) => {
			controller.abort();
			init?.signal?.throwIfAborted();
			return Response.json({});
		});
		await expect(load(controller.signal)).rejects.toMatchObject({
			name: "AbortError",
		});
	});

	it("保留服务端错误码，不回退到文件下载", async () => {
		const fetch = vi.fn(() =>
			Response.json(
				{ code: "sqlite_busy", message: "数据库正在变化" },
				{ status: 409 },
			),
		);
		vi.stubGlobal("fetch", fetch);
		await expect(
			sqliteRows("orb-1", { path: "a.db", table: "t" }),
		).rejects.toMatchObject({
			name: "ApiError",
			status: 409,
			code: "sqlite_busy",
			message: "数据库正在变化",
		});
		expect(fetch).toHaveBeenCalledTimes(1);
	});

	it("模拟库先按整表排序再分页，支持含空格的列名和末页", async () => {
		const server = new MockServer();
		const id = server.threads.get(MAIN_THREAD)?.orbId;
		if (!id) throw new Error("缺少工作线程样本");
		vi.stubGlobal("fetch", async (req: Request) => {
			const response = await server.handleFetch(req);
			if (!response) throw new Error(`未处理请求 ${req.url}`);
			return response;
		});
		const file = { thread: MAIN_THREAD, path: "demo.sqlite" };
		const query = { ...file, table: "events" };
		expect((await sqliteTables(id, file)).tables).toContain(query.table);
		const schema = await sqliteSchema(id, query);
		const page = await sqliteRows(id, {
			...query,
			order: "id asc",
			offset: 8,
			limit: 3,
		});
		expect(page.columns).toEqual(schema.columns.map((column) => column.name));
		expect(page.rows.map((row) => row[0])).toEqual(["9", "10", "11"]);
		expect(page.hasMore).toBe(true);
		const last = await sqliteRows(id, {
			...query,
			order: "event name desc",
			offset: 235,
			limit: 3,
		});
		expect(last.rows.map((row) => row[0])).toEqual(["2", "1"]);
		expect(last.hasMore).toBe(false);
		await expect(
			sqliteRows(id, { ...query, order: "missing asc" }),
		).rejects.toMatchObject({ status: 400, code: "invalid_request" });
		await expect(
			sqliteSchema(id, { ...file, table: "missing" }),
		).rejects.toMatchObject({ status: 404, code: "table_not_found" });
	});
});
