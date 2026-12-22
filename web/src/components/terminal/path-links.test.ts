import { type ILinkProvider, Terminal } from "@xterm/xterm";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { findView, takeView } from "../../lib/term-view";
import { handleOrbFetch, resetOrbFs, seedLinkedRepo } from "../../mock/orbfs";
import { getThreadStore } from "../../state/stores";
import type { TermLike } from "../../state/terminals";
import { createPathResolver, findPathLinks } from "./path-links";
import { createXterm } from "./xterm";

const REPO = "/home/user/workspace/repo";
const LINKED = "/home/user/workspace/linked/oryn-core";
const ORB = "orb-links00000000000000000001";

function seedThread(id: string, state: "ready" | "frozen") {
	getThreadStore(id).setState({
		thread: { id, orbId: ORB, state: "idle" } as never,
		orb: { id: ORB, state, stateChangedAt: 1 } as never,
		agentStatus: "ready",
		snapshotReceived: true,
	});
}

const flush = (term: TermLike) =>
	vi.waitFor(() => expect(term.backlog?.()).toBe(0));

describe("findPathLinks", () => {
	it("认出「路径:行[:列]」，范围连同行列号", () => {
		const text = "    at greet (src/util.ts:2:9) → ./a/[id]/page.tsx:14";
		const hits = findPathLinks(text);
		expect(hits.map((h) => [h.path, h.line])).toEqual([
			["src/util.ts", 2],
			["./a/[id]/page.tsx", 14],
		]);
		expect(text.slice(hits[0]?.start, hits[0]?.end)).toBe("src/util.ts:2:9");
	});

	it("file:// 地址、行首方括号与 Makefile", () => {
		expect(
			findPathLinks("file:///x/y.js:3:1 [src/a.ts:7] Makefile:12:").map((h) => [
				h.path,
				h.line,
			]),
		).toEqual([
			["/x/y.js", 3],
			["src/a.ts", 7],
			["Makefile", 12],
		]);
	});

	it("时间、网址与 主机:端口 不算；第 0 行不算", () => {
		expect(
			findPathLinks(
				"12:30:45 http://localhost:5173 127.0.0.1:8080 localhost:3000 a.ts:0",
			),
		).toEqual([]);
	});
});

describe("createPathResolver", () => {
	let calls: URL[];
	beforeEach(() => {
		resetOrbFs();
		seedLinkedRepo(ORB, "oryn-core");
		calls = [];
		vi.stubGlobal("fetch", async (req: Request) => {
			calls.push(new URL(req.url));
			return (await handleOrbFetch(req)) ?? new Response(null, { status: 404 });
		});
	});
	afterEach(() => vi.unstubAllGlobals());

	it("按终端目录、主仓库、关联仓库依次找，只认存在的文件；请求都不唤醒 orb", async () => {
		seedThread("T-res", "ready");
		const resolve = createPathResolver("T-res", () => `${REPO}/src`);
		expect(await resolve("util.ts")).toBe(`${REPO}/src/util.ts`);
		expect(await resolve("src/main.ts")).toBe(`${REPO}/src/main.ts`);
		const seq = "packages/coding-agent/src/session/seq.ts";
		expect(await resolve(seq)).toBe(`${LINKED}/${seq}`);
		// 目录、不存在的文件、线程之外的路径都不成为链接
		expect(await resolve("../src")).toBeNull();
		expect(await resolve("src/nope.ts")).toBeNull();
		expect(await resolve("/etc/passwd")).toBeNull();
		expect(calls.length).toBeGreaterThan(0);
		expect(calls.every((u) => u.searchParams.get("bg") === "true")).toBe(true);
		expect(
			calls.some((u) => u.searchParams.get("path") === "/etc/passwd"),
		).toBe(false);
		// 刚查过的不再请求
		const n = calls.length;
		await resolve("util.ts");
		expect(calls).toHaveLength(n);
	});

	it("orb 没就绪时不发请求", async () => {
		seedThread("T-cold", "frozen");
		expect(
			await createPathResolver("T-cold", () => REPO)("src/util.ts"),
		).toBeNull();
		expect(calls).toEqual([]);
	});
});

describe("终端滚动位置", () => {
	const log = (n: number, from = 1) =>
		Array.from({ length: n }, (_, i) => `line ${from + i}`).join("\r\n");

	it("快照重写、日志被推远之后仍回到原来那几行", async () => {
		const term = createXterm({ onInput: vi.fn(), onFocus: vi.fn() });
		term.resize(80, 10);
		term.write(log(100));
		await flush(term);
		// 停在末尾：跟随新输出，不记；指定要记时才记
		expect(term.captureView?.()).toBeNull();
		const view = term.captureView?.(true);
		expect(view?.lines[0]).toBe("line 91");
		term.reset();
		// 快照裁掉了最早的 30 行，末尾又多了 50 行
		term.write(log(120, 31));
		if (view) term.restoreView?.(view);
		// 不带 `force`：只有确实往上翻着时才有值
		await vi.waitFor(() =>
			expect(term.captureView?.()?.lines[0]).toBe("line 91"),
		);
		term.dispose();
	});

	it("相同内容取离原位置最近的；内容没了退回原来的行号", () => {
		const buf = (rows: string[]) => ({
			length: rows.length,
			getLine: (y: number) => {
				const text = rows[y];
				return text === undefined
					? undefined
					: { isWrapped: text.startsWith("~"), translateToString: () => text };
			},
		});
		const rows = Array.from({ length: 40 }, () => "same");
		expect(findView(buf(rows), takeView(buf(rows), 25))).toBe(25);
		const other = Array.from({ length: 40 }, (_, i) => `x${i}`);
		expect(findView(buf(other), takeView(buf(rows), 25))).toBe(25);
		// 顶端是折行的后半截
		const wrapped = ["a", "b", "~b2", "c"];
		expect(findView(buf(wrapped), takeView(buf(wrapped), 2))).toBe(2);
	});
});

describe("xterm 链接", () => {
	it("只有解析成线程内文件的才是链接，点开带行号；右键不打开", async () => {
		const register = vi.spyOn(Terminal.prototype, "registerLinkProvider");
		const term = createXterm({ onInput: vi.fn(), onFocus: vi.fn() });
		// 网址插件在 open 之后才登记，这里只有路径链接
		const provider: ILinkProvider | undefined = register.mock.calls.at(-1)?.[0];
		register.mockRestore();
		term.resize(30, 10);
		const open = vi.fn();
		term.setPathLinks?.({
			resolve: async (p) => (p === "src/util.ts" ? "/r/src/util.ts" : null),
			open,
		});
		// 宽字符占两格，链接跨过折行
		term.write("错误错误错误错误错 src/util.ts:12 src/nope.ts:3");
		await flush(term);
		const reply = vi.fn();
		provider?.provideLinks(1, reply);
		await vi.waitFor(() => expect(reply).toHaveBeenCalled());
		const links = reply.mock.calls[0]?.[0];
		expect(links).toHaveLength(1);
		expect(links[0]?.range).toEqual({
			start: { x: 20, y: 1 },
			end: { x: 3, y: 2 },
		});
		links[0]?.activate(new MouseEvent("mouseup", { button: 2 }), "");
		expect(open).not.toHaveBeenCalled();
		links[0]?.activate(new MouseEvent("mouseup", { button: 0 }), "");
		expect(open).toHaveBeenCalledWith("/r/src/util.ts", 12);
		term.dispose();
	});
});
