import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import {
	act,
	fireEvent,
	render,
	screen,
	waitFor,
} from "@testing-library/react";
import { MemoryRouter, useLocation } from "react-router";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import i18n from "../../i18n";
import type { ContentSearchResult } from "../../lib/search-api";
import {
	closeContentSearch,
	contentSearchStore,
	openContentSearch,
	threadSearch,
} from "../../state/content-search";
import { getThreadStore } from "../../state/stores";
import { uiStore } from "../../state/ui";
import ContentSearchDialog from "./ContentSearchDialog";

const REPO = "/home/user/workspace/repo";
const T = "T-search";

interface Call {
	url: URL;
	signal: AbortSignal;
	reply(r: ContentSearchResult): void;
}
let calls: Call[];
let others: string[];

const hits = (
	path: string,
	n: number,
	truncated = false,
): ContentSearchResult => ({
	files: [
		{
			path,
			matches: Array.from({ length: n }, (_, i) => ({
				line: i + 1,
				col: 1,
				text: `greet ${path} ${i + 1}`,
			})),
		},
	],
	truncated,
});

function seed(state: "ready" | "frozen") {
	getThreadStore(T).setState({
		thread: { id: T, orbId: "orb-1", projectId: "prj_1" } as never,
		orb: { id: "orb-1", state, stateChangedAt: 1 } as never,
	});
}

function Where() {
	const l = useLocation();
	return <p data-testid="where">{l.pathname + l.search}</p>;
}

function mount() {
	const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
	return render(
		<QueryClientProvider client={qc}>
			<MemoryRouter>
				<Where />
				<ContentSearchDialog threadId={T} />
			</MemoryRouter>
		</QueryClientProvider>,
	);
}

const input = () =>
	screen.getByRole("combobox", { name: i18n.t("contentSearch.query") });
const type = (q: string) => fireEvent.change(input(), { target: { value: q } });
const enter = () => fireEvent.keyDown(input(), { key: "Enter" });
const calledTimes = (n: number) => waitFor(() => expect(calls).toHaveLength(n));
const reply = async (i: number, r: ContentSearchResult) => {
	await act(async () => {
		calls[i]?.reply(r);
	});
};

beforeEach(() => {
	calls = [];
	others = [];
	uiStore.setState({ fileSel: {}, fileOrigin: {} });
	contentSearchStore.setState({ open: null, origin: undefined, threads: {} });
	vi.stubGlobal("fetch", (req: Request) => {
		const url = new URL(req.url);
		if (/\/search$/.test(url.pathname))
			// 故意不理会取消：模拟已经发出、中止后才到的响应
			return new Promise<Response>((resolve) =>
				calls.push({
					url,
					signal: req.signal,
					reply: (r) => resolve(Response.json(r)),
				}),
			);
		others.push(url.pathname);
		if (url.pathname.endsWith("/fs/roots"))
			return Promise.resolve(
				Response.json({ home: "/home/user", workdir: REPO }),
			);
		if (url.pathname.endsWith("/repo"))
			return Promise.resolve(Response.json({ baseBranch: "main" }));
		return Promise.resolve(new Response(null, { status: 404 }));
	});
});
afterEach(() => {
	act(() => closeContentSearch());
	vi.unstubAllGlobals();
});

describe("ContentSearchDialog", () => {
	it("按文件分组、写明截断条数；点结果在右栏打开到那一行", async () => {
		seed("ready");
		act(() => openContentSearch(T));
		mount();
		type("greet");
		enter();
		await calledTimes(1);
		expect(calls[0]?.url.pathname).toBe("/api/v1/orbs/orb-1/fs/search");
		await reply(0, {
			files: [...hits("src/util.ts", 2).files, ...hits("src/main.ts", 1).files],
			truncated: true,
		});
		const group = await screen.findByRole("group", { name: "src/util.ts" });
		expect(group.querySelectorAll('[role="option"]')).toHaveLength(2);
		expect(screen.getByRole("group", { name: "src/main.ts" })).toBeVisible();
		expect(
			screen.getByText(i18n.t("contentSearch.truncated", { n: 3 })),
		).toBeVisible();
		fireEvent.click(screen.getAllByRole("option")[1] as HTMLElement);
		await waitFor(() =>
			expect(uiStore.getState().fileSel[T]).toMatchObject({
				path: `${REPO}/src/util.ts`,
				line: 2,
			}),
		);
		expect(contentSearchStore.getState().open).toBeNull();
	});

	it("改查询词取消上一个请求；旧响应后到也不覆盖新结果", async () => {
		seed("ready");
		act(() => openContentSearch(T));
		mount();
		type("old");
		enter();
		await calledTimes(1);
		type("new");
		expect(calls[0]?.signal.aborted).toBe(true);
		enter();
		await calledTimes(2);
		await reply(1, hits("new.ts", 1));
		await screen.findByRole("group", { name: "new.ts" });
		await reply(0, hits("old.ts", 1));
		expect(screen.queryByRole("group", { name: "old.ts" })).toBeNull();
		expect(screen.getByRole("group", { name: "new.ts" })).toBeVisible();
	});

	it("进行中可以取消，取消后才到的响应不显示", async () => {
		seed("ready");
		act(() => openContentSearch(T));
		mount();
		type("greet");
		enter();
		await calledTimes(1);
		fireEvent.click(
			screen.getByRole("button", { name: i18n.t("contentSearch.cancel") }),
		);
		expect(calls[0]?.signal.aborted).toBe(true);
		await reply(0, hits("late.ts", 1));
		expect(screen.queryByRole("option")).toBeNull();
		expect(screen.getByText(i18n.t("contentSearch.canceled"))).toBeVisible();
	});

	it("终端选区预填：取第一条非空行，按普通文本搜当前工作区；打开后记下来处", async () => {
		seed("ready");
		contentSearchStore.setState({
			threads: {
				[T]: {
					form: {
						q: "x",
						regex: true,
						matchCase: false,
						path: "docs",
						source: "commit",
						mount: "",
						commit: "v1",
					},
					run: null,
				},
			},
		});
		const terminal = {
			id: "t1",
			view: { lines: ["E"], index: 3, offset: 0 },
		};
		act(() =>
			openContentSearch(T, {
				text: "\n  a.b(c)  \nsecond",
				terminal,
			}),
		);
		mount();
		expect(input()).toHaveValue("a.b(c)");
		await calledTimes(1);
		const q = calls[0]?.url.searchParams;
		expect(calls[0]?.url.pathname).toBe("/api/v1/orbs/orb-1/fs/search");
		expect([q?.get("q"), q?.get("regex"), q?.get("path")]).toEqual([
			"a.b(c)",
			null,
			null,
		]);
		await reply(0, hits("src/util.ts", 1));
		enter();
		await waitFor(() =>
			expect(uiStore.getState().fileOrigin[T]).toEqual({ terminal }),
		);
	});

	it("搜提交：缺省用基线分支，说明点开的是工作区版本，打开后仍带着提交", async () => {
		seed("ready");
		act(() => openContentSearch(T));
		mount();
		fireEvent.click(
			screen.getByRole("button", { name: i18n.t("contentSearch.commit") }),
		);
		type("greet");
		await calledTimes(1);
		expect(calls[0]?.url.pathname).toBe("/api/v1/projects/prj_1/search");
		expect(calls[0]?.url.searchParams.get("commit")).toBe("main");
		expect(
			screen.getByText(i18n.t("contentSearch.commitNote", { ref: "main" })),
		).toBeVisible();
		await reply(0, hits("src/util.ts", 1));
		fireEvent.click(await screen.findByRole("option"));
		await waitFor(() =>
			expect(uiStore.getState().fileOrigin[T]).toEqual({ commit: "main" }),
		);
	});

	it("orb 未就绪：搜工作区只提示、一个 orb 请求都不发；提交的结果改到仓库页打开", async () => {
		seed("frozen");
		act(() => openContentSearch(T, { text: "greet" }));
		mount();
		expect(
			screen.getByText(
				i18n.t("contentSearch.notReady", { state: i18n.t("orbState.frozen") }),
			),
		).toBeVisible();
		enter();
		expect(threadSearch(T).run).toBeNull();
		fireEvent.click(
			screen.getByRole("button", { name: i18n.t("contentSearch.commit") }),
		);
		await calledTimes(1);
		await reply(0, hits("src/util.ts", 1));
		fireEvent.click(await screen.findByRole("option"));
		expect(screen.getByTestId("where")).toHaveTextContent(
			"/projects/prj_1/files/src/util.ts?ref=main",
		);
		expect(uiStore.getState().fileSel[T]).toBeUndefined();
		expect(others.filter((p) => p.includes("/orbs/"))).toEqual([]);
	});
});
