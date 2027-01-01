import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import {
	act,
	fireEvent,
	render,
	screen,
	waitFor,
	within,
} from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { Orb } from "../../api/client";
import i18n from "../../i18n";
import { handleOrbFetch, resetOrbFs } from "../../mock/orbfs";
import { realtime } from "../../realtime/socket";
import { getThreadStore, indexStore } from "../../state/stores";
import { uiStore } from "../../state/ui";
import { discardDraft, draftKey, editDraft } from "./drafts";
import FilesPanel from "./FilesPanel";
import { ACTIVITY_DEBOUNCE_MS } from "./hooks";

vi.mock("../../state/terminals", () => ({
	terminalHub: { onExit: vi.fn(() => () => {}) },
}));

const t = (k: string, o: Record<string, unknown> = {}) =>
	i18n.t(k as "common.save", o);
const REPO = "/home/user/workspace/repo";
const ORB = "orb-files00000000000000000001";
/** 停机预览对这台 orb 回 409 `offline_unsupported`（provider 不支持） */
const ORB_NO_OFFLINE = "orb-nooff00000000000000000001";
let listCalls: string[];
/** 带 `offline` 的 orb 文件请求 */
let offlineCalls: string[];
let wakeCalls: string[];

beforeEach(() => {
	resetOrbFs();
	localStorage.clear();
	listCalls = [];
	offlineCalls = [];
	wakeCalls = [];
	vi.stubGlobal(
		"fetch",
		vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => {
			const req =
				input instanceof Request
					? input
					: new Request(new URL(String(input), location.origin), init);
			const url = new URL(req.url);
			if (url.pathname.endsWith("/fs/list"))
				listCalls.push(url.searchParams.get("path") ?? "");
			if (url.searchParams.has("offline")) offlineCalls.push(url.pathname);
			const wake = /^\/api\/v1\/threads\/([^/]+)\/wake$/.exec(url.pathname);
			if (wake && req.method === "POST") {
				wakeCalls.push(wake[1] ?? "");
				return new Response(null, { status: 202 });
			}
			if (
				url.pathname.startsWith(`/api/v1/orbs/${ORB_NO_OFFLINE}/`) &&
				url.searchParams.has("offline")
			)
				return Response.json(
					{ code: "offline_unsupported", message: "provider 不支持停机预览" },
					{ status: 409 },
				);
			if (url.pathname === "/api/v1/projects/prj_a/agent-config/files")
				return Response.json({
					files: [
						{
							path: "rules/p.md",
							size: 3,
							mode: 420,
							sha256: "0".repeat(64),
							updatedAt: 1,
						},
					],
				});
			if (url.pathname === "/api/v1/agent-config/files")
				return Response.json({
					files: [
						{
							path: "AGENTS.md",
							size: 3,
							mode: 420,
							sha256: "0".repeat(64),
							updatedAt: 1,
						},
					],
				});
			return (await handleOrbFetch(req)) ?? new Response(null, { status: 404 });
		}),
	);
});
afterEach(() => {
	vi.useRealTimers();
	vi.unstubAllGlobals();
	vi.restoreAllMocks();
});

/** 面板里的「发布为公开链接」用到 TanStack Query 的 mutation，需要 QueryClient。 */
function renderPanel(threadId: string, orbId?: string, projectId?: string) {
	const client = new QueryClient();
	return render(
		<QueryClientProvider client={client}>
			<FilesPanel threadId={threadId} orbId={orbId} projectId={projectId} />
		</QueryClientProvider>,
	);
}

/** 「换位置」按钮；`now` 给了就等到它显示那个位置 */
const switcher = (now?: string) =>
	screen.findByRole("button", {
		name: now ? t("files.roots.switch", { name: t(now) }) : /^换位置/,
	});
/** 打开「换位置」，返回各项 */
async function places() {
	const at = await switcher();
	if (at.getAttribute("aria-expanded") !== "true") fireEvent.click(at);
	return screen.getAllByRole("menuitemradio");
}
const goTo = async (key: string) => {
	const at = (await places()).find((el) => el.textContent?.startsWith(t(key)));
	if (!at) throw new Error(key);
	fireEvent.click(at);
};
const names = (items: HTMLElement[]) => items.map((el) => el.textContent);

describe("FilesPanel", () => {
	it("有 orb：能换到工作区、主目录、Agent 配置，默认打开工作区", async () => {
		renderPanel("T-f1", ORB);
		await switcher("files.roots.workspace");
		expect(await screen.findByText("README.md")).toBeInTheDocument();
		await waitFor(async () => {
			expect(names(await places())).toHaveLength(3);
		});
		await goTo("files.roots.agentConfig");
		expect(await screen.findByText("AGENTS.md")).toBeInTheDocument();
	});

	it("正显示的文件有未保存改动时登记，改回或关掉面板即撤销（快速打开据此不预览）", async () => {
		localStorage.setItem(
			"oryn.files.thread.T-dirty",
			JSON.stringify({
				root: `orb:${ORB}|${REPO}`,
				selected: `${REPO}/README.md`,
			}),
		);
		const view = renderPanel("T-dirty", ORB);
		await switcher("files.roots.workspace");
		expect(uiStore.getState().fileDirty["T-dirty"]).toBeUndefined();
		const key = draftKey(`orb:${ORB}`, `${REPO}/README.md`);
		const other = draftKey(`orb:${ORB}`, `${REPO}/src/main.ts`);
		act(() => editDraft(other, "y", { text: "x" }));
		expect(uiStore.getState().fileDirty["T-dirty"]).toBeUndefined();
		// 标签是异步加载后才出现的：机器忙时这一刻面板的 effect 可能还没跑，未保存标记会晚一点登记
		act(() => editDraft(key, "y", { text: "x" }));
		await waitFor(() =>
			expect(uiStore.getState().fileDirty["T-dirty"]).toBe(true),
		);
		act(() => discardDraft(key));
		expect(uiStore.getState().fileDirty["T-dirty"]).toBeUndefined();
		act(() => editDraft(key, "y", { text: "x" }));
		view.unmount();
		expect(uiStore.getState().fileDirty["T-dirty"]).toBeUndefined();
		discardDraft(key);
		discardDraft(other);
	});

	it("orb 已删除：只剩 Agent 配置并提示", async () => {
		renderPanel("T-f2");
		expect(await screen.findByText(t("files.orbDeleted"))).toBeInTheDocument();
		// 只剩一个位置时不给「换位置」
		expect(screen.queryByRole("button", { name: /^换位置/ })).toBeNull();
		expect(await screen.findByText("AGENTS.md")).toBeInTheDocument();
	});

	it("旧版 orbd：提示新建线程，Agent 配置仍可用", async () => {
		renderPanel("T-f3", "orb-old00000000000000000000e4");
		expect(await screen.findByText(t("files.outdated"))).toBeInTheDocument();
		expect(await screen.findByText("AGENTS.md")).toBeInTheDocument();
	});

	it("线程属于项目：Agent 配置之前多一个项目 Agent 配置根，列的是该项目的配置", async () => {
		renderPanel("T-f5", ORB, "prj_a");
		await screen.findByText("README.md");
		expect(names(await places())).toEqual([
			t("files.roots.workspace"),
			t("files.roots.home"),
			t("files.roots.projectAgentConfig"),
			t("files.roots.agentConfig"),
		]);
		await goTo("files.roots.projectAgentConfig");
		expect(await screen.findByText("rules")).toBeInTheDocument();
		expect(screen.queryByText("AGENTS.md")).toBeNull();
	});

	it("线程属于项目但 orb 已删除：两份 Agent 配置都在", async () => {
		renderPanel("T-f6", undefined, "prj_a");
		expect(names(await places())).toEqual([
			t("files.roots.projectAgentConfig"),
			t("files.roots.agentConfig"),
		]);
	});

	describe("搜文件", () => {
		const candidate = (path: string) => ({
			value: `@${path}`,
			label: path,
			group: "files",
		});
		const hit = {
			files: [
				{
					path: "src/main.ts",
					matches: [
						{ line: 3, text: "export function main()", start: 16, end: 20 },
						{ line: 7, text: "main();", start: 0, end: 4 },
					],
				},
			],
			truncated: false,
		};
		const seed = async (threadId: string) => {
			getThreadStore(threadId)
				.getState()
				.patchLocal({ orb: { id: ORB, state: "ready" } as Orb });
			const cmd = vi.spyOn(realtime, "cmd").mockResolvedValue({
				items: [candidate("src/"), candidate("src/main.ts ")],
			} as never);
			renderPanel(threadId, ORB);
			await screen.findByText("README.md");
			return cmd;
		};
		const type = (value: string) =>
			fireEvent.change(screen.getByRole("searchbox"), { target: { value } });

		it("按文件名搜整个仓库，不限已展开的目录；目录在树里展开，文件打开", async () => {
			const cmd = await seed("T-find1");
			type("main");
			const file = await screen.findByRole("option", { name: /main\.ts/ });
			expect(cmd).toHaveBeenCalledWith(
				"T-find1",
				expect.objectContaining({ token: "@main", lock: "files" }),
			);
			// 键盘不用离开搜索框：往上绕到末尾的目录 src，回车在树里展开它
			fireEvent.keyDown(screen.getByRole("searchbox"), { key: "ArrowUp" });
			fireEvent.keyDown(screen.getByRole("searchbox"), { key: "Enter" });
			expect(
				await screen.findByRole("treeitem", { name: "main.ts" }),
			).toBeInTheDocument();
			expect(file).not.toBeInTheDocument();
			expect(screen.getByRole("searchbox")).toHaveValue("");

			type("main");
			fireEvent.click(await screen.findByRole("option", { name: /main\.ts/ }));
			await waitFor(() =>
				expect(
					JSON.parse(localStorage.getItem("oryn.files.thread.T-find1") ?? "{}")
						.selected,
				).toBe(`${REPO}/src/main.ts`),
			);
		});

		it("按内容搜：列出命中的行，回车打开选中的那条，搜索还留着", async () => {
			const real = globalThis.fetch;
			vi.stubGlobal("fetch", async (input: RequestInfo | URL) => {
				const url = input instanceof Request ? input.url : String(input);
				if (new URL(url, "http://x").pathname.endsWith("/fs/search"))
					return Response.json(hit);
				return real(input);
			});
			await seed("T-find2");
			type("main");
			fireEvent.click(
				screen.getByRole("button", { name: t("files.find.text") }),
			);
			expect(await screen.findAllByRole("option")).toHaveLength(2);
			fireEvent.keyDown(screen.getByRole("searchbox"), { key: "ArrowDown" });
			fireEvent.keyDown(screen.getByRole("searchbox"), { key: "Enter" });
			await waitFor(() =>
				expect(
					JSON.parse(localStorage.getItem("oryn.files.thread.T-find2") ?? "{}")
						.selected,
				).toBe(`${REPO}/src/main.ts`),
			);
			expect(screen.getByRole("searchbox")).toHaveValue("main");
		});

		it("主目录不在仓库里：在已读到的目录里筛，不去问仓库", async () => {
			const cmd = await seed("T-find3");
			await goTo("files.roots.home");
			await screen.findByRole("treeitem", { name: "workspace" });
			type("nothing");
			expect(
				await screen.findByText(t("review.filter.empty")),
			).toBeInTheDocument();
			expect(cmd).not.toHaveBeenCalled();
		});
	});

	it("agent 回合结束后 1s 防抖刷新已展开的目录", async () => {
		renderPanel("T-f4", ORB);
		await screen.findByText("README.md");
		await waitFor(() =>
			expect(listCalls).toEqual(["/home/user/workspace/repo"]),
		);
		vi.useFakeTimers();
		act(() => getThreadStore("T-f4").getState().patchLocal({ running: true }));
		act(() => getThreadStore("T-f4").getState().patchLocal({ running: false }));
		await act(async () => {
			await vi.advanceTimersByTimeAsync(ACTIVITY_DEBOUNCE_MS - 10);
		});
		expect(listCalls).toHaveLength(1);
		await act(async () => {
			await vi.advanceTimersByTimeAsync(20);
		});
		expect(listCalls).toHaveLength(2);
	});

	it("orb 没启动起来：不去读它的文件，给原因和「重试」，Agent 配置仍可用；起来后文件回来", async () => {
		const set = (state: string) =>
			act(() => {
				const orb = { id: ORB, state, failureReason: "disk full" } as Orb;
				getThreadStore("T-fail").getState().patchLocal({ orb });
				indexStore.getState().upsertOrb(orb);
			});
		set("failed");
		renderPanel("T-fail", ORB);
		const card = await screen.findByTestId("info-start-failed");
		expect(card).toHaveTextContent("disk full");
		expect(
			within(card).getByRole("button", { name: t("env.retry") }),
		).toBeInTheDocument();
		expect(await screen.findByText("AGENTS.md")).toBeInTheDocument();
		expect(listCalls).toEqual([]);
		set("ready");
		expect(await screen.findByText("README.md")).toBeInTheDocument();
		expect(screen.queryByTestId("info-start-failed")).toBeNull();
	});

	describe("orb 停机：只读预览", () => {
		const setOrbState = (threadId: string, orbId: string, state: string) =>
			getThreadStore(threadId)
				.getState()
				.patchLocal({ orb: { id: orbId, state } as Orb });

		it("带 offline 读取、显示提示条，隐藏一切写入口；离开停机后换回在线来源", async () => {
			setOrbState("T-off1", ORB, "stopped");
			renderPanel("T-off1", ORB);
			expect(
				await screen.findByText(t("files.offline.banner")),
			).toBeInTheDocument();
			expect(await screen.findByText("README.md")).toBeInTheDocument();
			expect(offlineCalls).toContain(`/api/v1/orbs/${ORB}/fs/roots`);
			expect(offlineCalls).toContain(`/api/v1/orbs/${ORB}/fs/list`);
			const add = { name: t("files.actions.add") };
			expect(screen.queryByRole("button", add)).toBeNull();

			act(() => setOrbState("T-off1", ORB, "starting"));
			await waitFor(() =>
				expect(screen.queryByText(t("files.offline.banner"))).toBeNull(),
			);
			expect(await screen.findByRole("button", add)).toBeInTheDocument();
			const before = offlineCalls.length;
			expect(await screen.findByText("README.md")).toBeInTheDocument();
			expect(offlineCalls).toHaveLength(before);
		});

		it("「唤醒」唤醒该线程的 orb", async () => {
			setOrbState("T-off2", ORB, "stopped");
			renderPanel("T-off2", ORB);
			fireEvent.click(
				await screen.findByRole("button", { name: t("files.offline.wake") }),
			);
			await waitFor(() => expect(wakeCalls).toEqual(["T-off2"]));
		});

		it("搜不到时只留一个空状态和一个「唤醒」；搜得到时照常列出，并写明只搜了打开过的", async () => {
			setOrbState("T-off4", ORB, "stopped");
			renderPanel("T-off4", ORB);
			await screen.findByText("README.md");
			const type = (value: string) =>
				fireEvent.change(screen.getByRole("searchbox"), { target: { value } });
			const wake = { name: t("files.offline.wake") };
			// main.ts 在没展开过的 src 里
			type("main");
			expect(screen.getByText(t("files.offline.searched"))).toBeInTheDocument();
			expect(screen.queryByText(t("files.offline.banner"))).toBeNull();
			expect(screen.queryByText(t("review.filter.empty"))).toBeNull();
			expect(screen.queryByText(t("actions.searchContent"))).toBeNull();
			expect(screen.getAllByRole("button", wake)).toHaveLength(1);

			type("READ");
			expect(screen.getByRole("treeitem", { name: /README/ })).toBeVisible();
			expect(screen.getByText(t("files.offline.searched"))).toBeInTheDocument();
			expect(screen.getAllByRole("button", wake)).toHaveLength(1);
		});

		it("provider 不支持停机预览：就地提示并给出唤醒按钮，Agent 配置仍可用", async () => {
			setOrbState("T-off3", ORB_NO_OFFLINE, "stopped");
			renderPanel("T-off3", ORB_NO_OFFLINE);
			expect(
				await screen.findByText(t("files.offline.unsupported")),
			).toBeInTheDocument();
			expect(
				screen.getAllByRole("button", { name: t("files.offline.wake") }),
			).toHaveLength(2);
			expect(await screen.findByText("AGENTS.md")).toBeInTheDocument();
		});
	});
});
