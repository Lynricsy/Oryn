/**
 * 输入框 `#` 引用（M14）：`refToken` 的边界（中文后紧跟 `#` 也触发）；已绑定项目的线程输入框里键入 `#lo` 弹出候选，
 * Enter 选中后 `#lo` 换成 `pr://acme/widgets/12` 留在输入框里并画出底色、不发 prompt、不生成附件；未绑定项目不弹；
 * Esc 只关菜单不清空输入；防抖期间回车不会插入上一次查询的候选。
 */
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import {
	act,
	fireEvent,
	render,
	screen,
	waitFor,
} from "@testing-library/react";
import { MemoryRouter } from "react-router";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { Schemas, Thread } from "../../api/client";
import { qk } from "../../api/queries";
import i18n from "../../i18n";
import { resetComposerDrafts } from "../../state/composer-drafts";
import { indexStore, resetThreadStores } from "../../state/stores";
import { Composer } from "./Composer";
import { refToken } from "./RefMenu";

const { cmd } = vi.hoisted(() => ({ cmd: vi.fn() }));
vi.mock("../../realtime/socket", () => ({
	realtime: {
		cmd: (...args: unknown[]) => cmd(...args),
		uiResponse: () => true,
		subscribe: () => () => undefined,
		focus: () => undefined,
	},
	OmpCommandError: class extends Error {},
}));

const BOUND = "prj_01JCZ8M3W4X5Y6Z7A8B9C0REF1";
const UNBOUND = "prj_01JCZ8M3W4X5Y6Z7A8B9C0REF2";
const T_BOUND = "T-0193a1b2-0000-7000-8000-0000000000r1";
const T_UNBOUND = "T-0193a1b2-0000-7000-8000-0000000000r2";

function project(id: string, bound: boolean): Schemas["Project"] {
	return {
		id,
		name: id,
		repoUrl: "https://github.com/acme/widgets",
		shallowClone: false,
		createdAt: 1,
		updatedAt: 1,
		snapshots: false,
		warmOrbs: 0,
		...(bound
			? {
					github: {
						repoId: 42,
						fullName: "acme/widgets",
						bound: true,
						listen: { reviews: true, comments: true, ci: true },
					},
				}
			: {}),
	} as Schemas["Project"];
}

function thread(id: string, projectId: string): Thread {
	return {
		id,
		title: "t",
		titleSource: "auto",
		state: "idle",
		stateChangedAt: 1,
		pinned: false,
		labels: [],
		unread: false,
		createdAt: 1,
		updatedAt: 1,
		projectId,
	} as Thread;
}

const REF: Schemas["GitHubRef"] = {
	number: 12,
	kind: "pull",
	title: "Fix login redirect loop",
	state: "open",
	url: "https://github.com/acme/widgets/pull/12",
	updatedAt: 1,
};

/** 空查询（刚敲下 `#`）给出的最近项：与按查询词查到的不是同一个编号 */
const RECENT: Schemas["GitHubRef"] = {
	...REF,
	number: 128,
	title: "Recent unrelated issue",
	kind: "issue",
	url: "https://github.com/acme/widgets/issues/128",
};

let requests: { method: string; path: string; query: string }[];

function mount(threadId: string) {
	const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
	qc.setQueryData(qk.projects, {
		projects: [project(BOUND, true), project(UNBOUND, false)],
	});
	return render(
		<QueryClientProvider client={qc}>
			<MemoryRouter>
				<Composer threadId={threadId} />
			</MemoryRouter>
		</QueryClientProvider>,
	);
}

function box(): HTMLTextAreaElement {
	return screen.getByRole("textbox", {
		name: i18n.t("composer.label"),
	}) as HTMLTextAreaElement;
}

function prompts(): Record<string, unknown>[] {
	return cmd.mock.calls
		.map((c): Record<string, unknown> => c[1])
		.filter((f) => f.type === "prompt");
}

beforeEach(() => {
	i18n.changeLanguage("zh-CN");
	cmd.mockReset();
	resetThreadStores();
	resetComposerDrafts();
	indexStore.getState().upsertThread(thread(T_BOUND, BOUND));
	indexStore.getState().upsertThread(thread(T_UNBOUND, UNBOUND));
	requests = [];
	vi.stubGlobal(
		"fetch",
		vi.fn(async (req: Request) => {
			const url = new URL(req.url);
			requests.push({
				method: req.method,
				path: url.pathname,
				query: url.search,
			});
			if (url.pathname === `/api/v1/projects/${BOUND}/github/refs`)
				return Response.json({
					refs: url.searchParams.get("q") ? [REF] : [RECENT],
				});
			return Response.json(
				{ code: "not_found", message: "x" },
				{ status: 404 },
			);
		}),
	);
});

afterEach(() => {
	vi.unstubAllGlobals();
	vi.restoreAllMocks();
});

describe("refToken", () => {
	it("光标前的 #查询；# 须在行首、空白、开括号 / 引号之后或紧跟非 ASCII 字符", () => {
		expect(refToken("see #12", 7)).toEqual({ start: 4, query: "12" });
		expect(refToken("#", 1)).toEqual({ start: 0, query: "" });
		expect(refToken("x\n#log more", 6)).toEqual({ start: 2, query: "log" });
		expect(refToken("修复#12", 5)).toEqual({ start: 2, query: "12" });
		expect(refToken("见（#3", 4)).toEqual({ start: 2, query: "3" });
		expect(refToken("(#3", 3)).toEqual({ start: 1, query: "3" });
		// 词内、仓库名与 URL 片段里的 # 不算
		expect(refToken("a#12", 4)).toBeNull();
		expect(refToken("C#", 2)).toBeNull();
		expect(refToken("acme/widgets#1", 14)).toBeNull();
		// 只看光标之前：光标后面还有别的词时，片段不在光标处结束就不算
		expect(refToken("#log more", 9)).toBeNull();
	});
});

describe("Composer 的 # 菜单", () => {
	it("已绑定项目：#lo 选中后换成 pr://acme/widgets/12 留在输入框并画底色，不发 prompt、不生成附件", async () => {
		mount(T_BOUND);
		fireEvent.change(box(), { target: { value: "看看 #lo" } });
		const option = await screen.findByRole("option", { name: /#12/ });
		expect(option).toHaveTextContent("Fix login redirect loop");
		expect(
			requests.some(
				(r) =>
					r.path === `/api/v1/projects/${BOUND}/github/refs` &&
					new URLSearchParams(r.query).get("q") === "lo",
			),
		).toBe(true);
		await act(async () => {
			fireEvent.keyDown(box(), { key: "Enter" });
		});
		expect(box().value).toBe("看看 pr://acme/widgets/12 ");
		expect(screen.queryByTestId("ref-menu")).toBeNull();
		expect(
			screen
				.getByTestId("ref-highlight")
				.querySelector("mark")
				?.getAttribute("data-ref-url"),
		).toBe("pr://acme/widgets/12");
		expect(prompts()).toHaveLength(0);
		expect(requests.some((r) => r.method === "POST")).toBe(false);
		// 再回车把引用作为正文发出去
		await act(async () => {
			fireEvent.keyDown(box(), { key: "Enter" });
		});
		await waitFor(() => expect(prompts()).toHaveLength(1));
		expect(JSON.stringify(prompts()[0])).toContain("pr://acme/widgets/12");
	});

	it("issue 候选插入 issue://owner/repo/N；紧跟中文的 # 也弹出菜单", async () => {
		mount(T_BOUND);
		fireEvent.change(box(), { target: { value: "修复#" } });
		await screen.findByRole("option", { name: /#128/ });
		await act(async () => {
			fireEvent.keyDown(box(), { key: "Enter" });
		});
		expect(box().value).toBe("修复issue://acme/widgets/128 ");
	});

	it("防抖期间 #12 立即回车：不插入空查询候选里的 #128、也不发送；候选到齐后回车才插入", async () => {
		mount(T_BOUND);
		fireEvent.change(box(), { target: { value: "看 #" } });
		await screen.findByRole("option", { name: /#128/ });
		fireEvent.change(box(), { target: { value: "看 #12" } });
		await act(async () => {
			fireEvent.keyDown(box(), { key: "Enter" });
		});
		expect(box().value).toBe("看 #12");
		expect(prompts()).toHaveLength(0);
		await screen.findByRole("option", { name: /#12/ });
		await act(async () => {
			fireEvent.keyDown(box(), { key: "Enter" });
		});
		expect(box().value).toBe("看 pr://acme/widgets/12 ");
	});

	it("未绑定项目：键入 # 不出现菜单", async () => {
		mount(T_UNBOUND);
		fireEvent.change(box(), { target: { value: "#" } });
		await act(() => new Promise((r) => setTimeout(r, 300)));
		expect(screen.queryByTestId("ref-menu")).toBeNull();
		expect(requests.some((r) => r.path.includes("/github/refs"))).toBe(false);
	});

	it("菜单打开时 Esc 只关菜单不清空输入；再输入又会打开", async () => {
		mount(T_BOUND);
		fireEvent.change(box(), { target: { value: "#lo" } });
		await screen.findByRole("option", { name: /#12/ });
		fireEvent.keyDown(box(), { key: "Escape" });
		expect(screen.queryByTestId("ref-menu")).toBeNull();
		expect(box().value).toBe("#lo");
		fireEvent.change(box(), { target: { value: "#log" } });
		await waitFor(() =>
			expect(screen.getByTestId("ref-menu")).toBeInTheDocument(),
		);
	});

	it("Esc 收起后删掉再敲回同样的文本，菜单重新弹出", async () => {
		mount(T_BOUND);
		fireEvent.change(box(), { target: { value: "#log" } });
		await screen.findByTestId("ref-menu");
		fireEvent.keyDown(box(), { key: "Escape" });
		expect(screen.queryByTestId("ref-menu")).toBeNull();
		fireEvent.change(box(), { target: { value: "#lo" } });
		fireEvent.change(box(), { target: { value: "#log" } });
		await waitFor(() =>
			expect(screen.getByTestId("ref-menu")).toBeInTheDocument(),
		);
	});
});
