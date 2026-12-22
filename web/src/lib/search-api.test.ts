import {
	afterEach,
	beforeAll,
	beforeEach,
	describe,
	expect,
	it,
	vi,
} from "vitest";
import { ApiError } from "../api/client";
import { M39_IDS, MAIN_THREAD, threads } from "../mock/fixtures";
import { resetOrbFs } from "../mock/orbfs";
import { MOCK_REPO_HEAD_SHA } from "../mock/repo";
import { MockServer } from "../mock/server";
import { searchOrbFiles, searchProjectFiles } from "./search-api";

afterEach(() => vi.unstubAllGlobals());

describe("内容搜索请求", () => {
	it("保留查询中的空格、加号、正则字符、目录和分支名，路径参数只编码一次", async () => {
		const urls: URL[] = [];
		vi.stubGlobal("fetch", async (req: Request) => {
			urls.push(new URL(req.url));
			return Response.json({ files: [], truncated: false });
		});
		const q = " 中+文&?#%|[a-z] ";
		const path = "src/含 # 和 +";
		await searchOrbFiles("o/a", {
			q,
			path,
			thread: "t+1",
			root: "~/repo & lib",
			regex: true,
			case: true,
			limit: 3,
		});
		const commit = "feature/new+code";
		await searchProjectFiles("p/a", { q, path, commit });
		expect(
			urls.map((u) => [u.pathname, Object.fromEntries(u.searchParams)]),
		).toEqual([
			[
				"/api/v1/orbs/o%2Fa/fs/search",
				{
					q,
					path,
					thread: "t+1",
					root: "~/repo & lib",
					regex: "true",
					case: "true",
					limit: "3",
				},
			],
			["/api/v1/projects/p%2Fa/search", { q, path, commit }],
		]);
	});

	it.each(["工作区", "镜像"])(
		"%s：请求发出后可取消，不包装为 ApiError",
		async (source) => {
			const ac = new AbortController();
			vi.stubGlobal("fetch", async (req: Request, init?: RequestInit) => {
				ac.abort(new DOMException("取消", "AbortError"));
				(init?.signal ?? req.signal).throwIfAborted();
				return Response.json({ files: [], truncated: false });
			});
			const result =
				source === "工作区"
					? searchOrbFiles("o", { q: "a" }, ac.signal)
					: searchProjectFiles("p", { q: "a", commit: "main" }, ac.signal);
			await expect(result).rejects.toMatchObject({
				name: "AbortError",
				message: "取消",
			});
		},
	);

	it("保留服务端错误状态、错误码和消息", async () => {
		vi.stubGlobal("fetch", async () =>
			Response.json(
				{ code: "rg_unavailable", message: "缺少 rg" },
				{ status: 501 },
			),
		);
		const result = searchOrbFiles("o", { q: "a" });
		await expect(result).rejects.toBeInstanceOf(ApiError);
		await expect(result).rejects.toMatchObject({
			status: 501,
			code: "rg_unavailable",
			message: "缺少 rg",
		});
	});
});

describe("内容搜索 mock", () => {
	const main = threads.find((t) => t.id === MAIN_THREAD);
	if (!main?.orbId || !main.projectId)
		throw new Error("主线程缺少工作区或项目");
	const orbId = main.orbId;
	const projectId = main.projectId;
	let server: MockServer;
	beforeAll(() => {
		server = new MockServer();
		return resetOrbFs;
	});
	beforeEach(() => {
		vi.stubGlobal("fetch", async (req: Request) => {
			const response = await server.handleFetch(req);
			if (!response) throw new Error(`mock 未处理 ${req.url}`);
			return response;
		});
	});

	it("工作区读取未提交内容：按命中行计数，首列为字节，预览按码点截断", async () => {
		const text = `中x+y x+y${"𠮷".repeat(392)}`;
		const put = await server.handleFetch(
			new Request(
				`http://x/api/v1/orbs/${orbId}/fs/file?path=~/workspace/repo/src/new.txt`,
				{
					method: "PUT",
					body: `前言\n${text}超长\r\nX+Y\r\n`,
				},
			),
		);
		expect(put?.ok).toBe(true);
		const query = { q: "x+y", path: "src", limit: 1 };
		const matches = [{ line: 2, col: 4, text }];
		await expect(searchOrbFiles(orbId, query)).resolves.toEqual({
			files: [{ path: "src/new.txt", matches }],
			truncated: true,
		});
		await expect(
			searchOrbFiles(orbId, { ...query, case: true }),
		).resolves.toEqual({
			files: [{ path: "src/new.txt", matches }],
			truncated: false,
		});
		await expect(
			searchOrbFiles(orbId, { q: "x+y", root: "~/workspace/repo/src" }),
		).resolves.toEqual({
			files: [
				{
					path: "new.txt",
					matches: [...matches, { line: 3, col: 1, text: "X+Y" }],
				},
			],
			truncated: false,
		});
	});

	it("关联仓库按子目录筛选，正则命中的路径保留子目录", async () => {
		const path = "packages/coding-agent/src/session";
		const found = await searchOrbFiles(orbId, {
			mount: "oryn-core",
			path,
			regex: true,
			q: "\\bseq\\b",
		});
		expect(found).toEqual({
			files: [
				{
					path: `${path}/seq.ts`,
					matches: [{ line: 1, col: 12, text: "export let seq = 0;" }],
				},
			],
			truncated: false,
		});
	});

	it.each([
		[undefined, 200],
		[1001, 1000],
	] as const)(
		"大日志按默认上限或硬上限截断（limit = %s）",
		async (limit, n) => {
			const result = await searchOrbFiles(orbId, {
				q: " line ",
				path: "logs",
				limit,
			});
			expect(result.files[0]?.matches).toHaveLength(n);
			expect(result.truncated).toBe(true);
		},
	);

	it("镜像按指定快照读取，路径和上限跨文件生效", async () => {
		const q = "ListFiles";
		for (const commit of ["main", "v0.1.0", MOCK_REPO_HEAD_SHA]) {
			await expect(
				searchProjectFiles(projectId, { commit, q }),
			).resolves.toEqual({ files: [], truncated: false });
		}
		const commit = "feature/repo-browser";
		const all = await searchProjectFiles(projectId, { commit, q, limit: 2 });
		expect(all.files.map((f) => f.path).sort()).toEqual([
			"src/lib/util.go",
			"src/main.go",
		]);
		expect(all.truncated).toBe(true);
		const lib = await searchProjectFiles(projectId, {
			commit,
			q,
			path: "src/lib",
			limit: 2,
		});
		expect(lib.files.map((f) => f.path)).toEqual(["src/lib/util.go"]);
		expect(lib.files[0]?.matches.map((m) => m.line)).toEqual([17, 18]);
		expect(lib.truncated).toBe(false);
	});

	it("拒绝越界路径、无效正则、缺失的引用与空查询", async () => {
		await expect(
			searchOrbFiles(orbId, { path: "../src", q: "x" }),
		).rejects.toMatchObject({ code: "invalid_path" });
		await expect(
			searchOrbFiles(orbId, { regex: true, q: "[" }),
		).rejects.toMatchObject({ code: "invalid_request" });
		await expect(
			searchProjectFiles(projectId, { commit: "unknown", q: "a" }),
		).rejects.toMatchObject({ status: 404, code: "ref_not_found" });
		await expect(
			searchProjectFiles(projectId, { commit: "main", q: "" }),
		).rejects.toMatchObject({ code: "invalid_request" });
	});

	it("停机工作区报 orb_not_ready，不唤醒", async () => {
		const id = M39_IDS.reclaimSoonOrb;
		await expect(searchOrbFiles(id, { q: "a" })).rejects.toMatchObject({
			status: 409,
			code: "orb_not_ready",
		});
		expect(server.orbs.get(id)?.state).toBe("stopped");
	});
});
