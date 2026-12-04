/**
 * 全局助手页（M9 / M44）：`/assistant` 落到主 Bot，`/assistant/b/<botId>` 是该 Bot 的主线（索引里没有时确保一次）；
 * 页头动作菜单（新对话（同一个 Bot）/ 归档此对话，M9.6 起切换对话只在侧栏；M17 起助手记忆可用时多一个「不进助手记忆」切换）；
 * 页头小头像跟随 Bot 的生效头像（圆形）；协调宿主不可用时不建主线、显示原因与指向设置 → 关于，已有对话只读。
 * M19 主线：页头标题是 Bot 的名字、菜单只有「新对话」，有「备忘」（字数与超长提示）与「提醒」；
 * 订阅带 tail、转录用主线模式。M26 主 Bot 的主线页头多一个「跟进」：列出后台研究的话题，删除先确认再 DELETE。
 * `ThreadScreen` 换成桩。数据走 mock 后端，身份接口由本文件的桩应答。
 */
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import {
	act,
	fireEvent,
	render,
	screen,
	waitFor,
	within,
} from "@testing-library/react";
import type { ReactNode } from "react";
import {
	MemoryRouter,
	Navigate,
	type NavigateFunction,
	Route,
	Routes,
	useLocation,
	useNavigate,
} from "react-router";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { ConfirmHost } from "../components/ui/ConfirmHost";
import { threads as fixtureThreads, M9_IDS, M44_IDS } from "../mock/fixtures";
import { MockServer } from "../mock/server";
import { indexStore } from "../state/stores";
import { AssistantPage } from "./AssistantPage";
import type * as ThreadPageModule from "./ThreadPage";

vi.mock("./ThreadPage", async (orig) => ({
	...(await orig<typeof ThreadPageModule>()),
	ThreadScreen: ({
		threadId,
		variant,
		header,
		disabled,
		dockNotice,
		mainline,
		tail,
	}: {
		threadId: string;
		variant: string;
		header?: (l: ThreadPageModule.ScreenHeaderLayout) => ReactNode;
		disabled?: boolean;
		dockNotice?: ReactNode;
		mainline?: boolean;
		tail?: number;
	}) => (
		<div
			data-testid="screen"
			data-thread={threadId}
			data-variant={variant}
			data-disabled={String(Boolean(disabled))}
			data-mainline={String(Boolean(mainline))}
			data-tail={tail ?? ""}
		>
			{header?.({
				sidebarToggle: false,
				veil: 64,
				chromeLeft: false,
				chromeRight: false,
			})}
			{dockNotice}
		</div>
	),
}));

let server: MockServer;

let go: NavigateFunction = () => undefined;
/** 非空时，下一个 PATCH 先等它放行（手动 resolve）。 */
let holdPatch: Promise<void> | null = null;
/** 经过桩的请求（`METHOD /path`），断言发出的写请求用。 */
let requests: string[] = [];

function Where() {
	go = useNavigate();
	return <span data-testid="where">{useLocation().pathname}</span>;
}

/** 助手与 agent 身份（由桩应答，不依赖 mock 后端的身份实现）。 */
let identities: Record<"agent" | "assistant", Record<string, string>>;

beforeEach(() => {
	localStorage.removeItem("oryn.mock.coordinator");
	server = new MockServer();
	identities = { agent: {}, assistant: {} };
	holdPatch = null;
	requests = [];
	vi.stubGlobal(
		"fetch",
		async (input: RequestInfo | URL, init?: RequestInit) => {
			const req = input instanceof Request ? input : new Request(input, init);
			requests.push(`${req.method} ${new URL(req.url, "http://x").pathname}`);
			const who = /\/api\/v1\/settings\/(agent|assistant)-identity$/.exec(
				new URL(req.url, "http://x").pathname,
			)?.[1] as "agent" | "assistant" | undefined;
			if (who) return Response.json(identities[who]);
			if (req.method === "PATCH" && holdPatch) {
				const gate = holdPatch;
				holdPatch = null;
				await gate;
			}
			return (
				(await server.handleFetch(req)) ?? new Response(null, { status: 404 })
			);
		},
	);
	indexStore.getState().setAll(
		fixtureThreads.filter((t) => !t.archivedAt),
		1,
	);
});

afterEach(() => {
	vi.unstubAllGlobals();
	localStorage.removeItem("oryn.mock.coordinator");
	indexStore.getState().setAll([], 0);
});

function mount(path: string) {
	const qc = new QueryClient({
		defaultOptions: { queries: { retry: false } },
	});
	return render(
		<QueryClientProvider client={qc}>
			<MemoryRouter initialEntries={[path]}>
				<Routes>
					<Route
						path="/assistant"
						element={<Navigate to="/assistant/b/bot_primary" replace />}
					/>
					<Route path="/assistant/b/:botId" element={<AssistantPage />} />
					<Route path="/assistant/:threadId" element={<AssistantPage />} />
				</Routes>
				<Where />
				<ConfirmHost />
			</MemoryRouter>
		</QueryClientProvider>,
	);
}

/** 只留工作线程（没有任何助手对话）。 */
function withoutConversations() {
	indexStore.getState().setAll(
		fixtureThreads.filter((t) => !t.archivedAt && t.kind !== "assistant"),
		1,
	);
}

describe("AssistantPage", () => {
	it("/assistant 落到主 Bot 的主线（M44）", async () => {
		mount("/assistant");
		await waitFor(() =>
			expect(screen.getByTestId("where")).toHaveTextContent(
				"/assistant/b/bot_primary",
			),
		);
		const s = screen.getByTestId("screen");
		expect(s).toHaveAttribute("data-thread", M9_IDS.main);
		expect(s).toHaveAttribute("data-variant", "coordinator");
		expect(s).toHaveAttribute("data-mainline", "true");
		expect(s).toHaveAttribute("data-disabled", "false");
	});

	it("专职 Bot 的落地页：索引里还没有它的主线时 GET bots/{id}/main 确保一条并进入（M44）", async () => {
		withoutConversations();
		mount(`/assistant/b/${M44_IDS.researcher}`);
		const s = await screen.findByTestId("screen");
		// 服务端已有它的主线（夹具）：确保后取回的就是它
		expect(s).toHaveAttribute("data-thread", M44_IDS.researcherMain);
		expect(s).toHaveAttribute("data-mainline", "true");
		expect(requests).toContain(`GET /api/v1/bots/${M44_IDS.researcher}/main`);
		const created = indexStore.getState().threads[s.dataset.thread ?? ""];
		expect(created?.botId).toBe(M44_IDS.researcher);
		// 研究不按 Bot 分：专职 Bot 的主线没有「跟进」
		expect(screen.queryByRole("button", { name: "跟进" })).toBeNull();
	});

	it("页头没有「对话」列表；动作菜单是新对话、归档此对话与「不进助手记忆」切换", async () => {
		mount(`/assistant/${M9_IDS.assistant}`);
		await screen.findByTestId("screen");
		expect(screen.queryByRole("button", { name: "对话" })).toBeNull();
		fireEvent.click(screen.getByRole("button", { name: "对话操作" }));
		expect(screen.getAllByRole("menuitem").map((m) => m.textContent)).toEqual([
			"新对话",
			"归档此对话",
		]);
		// 助手记忆可用时才出现，是唯一的勾选项（不是对话列表）
		expect(
			await screen.findByRole("menuitemradio", { name: "不进助手记忆" }),
		).toHaveAttribute("aria-checked", "false");
		expect(screen.getAllByRole("menuitemradio")).toHaveLength(1);
		fireEvent.click(screen.getByRole("menuitem", { name: "新对话" }));
		await waitFor(() =>
			expect(screen.getByTestId("where").textContent).toMatch(
				/^\/assistant\/T-mock-coord-/,
			),
		);
		const fresh = screen.getByTestId("where").textContent?.split("/").pop();
		fireEvent.click(screen.getByRole("button", { name: "对话操作" }));
		fireEvent.click(screen.getByRole("menuitem", { name: "归档此对话" }));
		await waitFor(() =>
			expect(server.threads.get(fresh ?? "")?.archivedAt).toBeDefined(),
		);
		// 归档后回到它所属 Bot 的落地页（主线）
		await waitFor(() =>
			expect(screen.getByTestId("where")).toHaveTextContent(
				"/assistant/b/bot_primary",
			),
		);
	});

	it("「不进助手记忆」切换本对话的排除", async () => {
		mount(`/assistant/${M9_IDS.assistant}`);
		await screen.findByTestId("screen");
		fireEvent.click(screen.getByRole("button", { name: "对话操作" }));
		fireEvent.click(
			await screen.findByRole("menuitemradio", { name: "不进助手记忆" }),
		);
		await waitFor(async () => {
			const res = await server.handleFetch(
				new Request("http://x/api/v1/owner-memory/exclusions"),
			);
			const body = (await res?.json()) as {
				items: { kind: string; targetId: string }[];
			};
			expect(body.items).toContainEqual(
				expect.objectContaining({ kind: "thread", targetId: M9_IDS.assistant }),
			);
		});
		fireEvent.click(screen.getByRole("button", { name: "对话操作" }));
		await waitFor(() =>
			expect(
				screen.getByRole("menuitemradio", { name: "不进助手记忆" }),
			).toHaveAttribute("aria-checked", "true"),
		);
		fireEvent.click(
			screen.getByRole("menuitemradio", { name: "不进助手记忆" }),
		);
		fireEvent.click(screen.getByRole("button", { name: "对话操作" }));
		await waitFor(() =>
			expect(
				screen.getByRole("menuitemradio", { name: "不进助手记忆" }),
			).toHaveAttribute("aria-checked", "false"),
		);
	});

	it("页头归档未完成时已切到别的对话：完成后留在新选的对话上", async () => {
		let release = () => {};
		holdPatch = new Promise<void>((r) => {
			release = r;
		});
		mount(`/assistant/${M9_IDS.assistant}`);
		await screen.findByTestId("screen");
		fireEvent.click(screen.getByRole("button", { name: "对话操作" }));
		fireEvent.click(screen.getByRole("menuitem", { name: "归档此对话" }));
		act(() => {
			go("/assistant/T-other");
		});
		expect(screen.getByTestId("where")).toHaveTextContent("/assistant/T-other");
		await act(async () => release());
		await waitFor(() =>
			expect(server.threads.get(M9_IDS.assistant)?.archivedAt).toBeDefined(),
		);
		await act(async () => {});
		expect(screen.getByTestId("where")).toHaveTextContent("/assistant/T-other");
	});

	it("页头小头像：未设置时是 sparkle 图标；设置了助手头像后是圆形头像", async () => {
		const view = mount(`/assistant/${M9_IDS.assistant}`);
		const heading = await screen.findByRole("heading", {
			name: "今天有哪些线程在等我",
		});
		const header = heading.parentElement as HTMLElement;
		await waitFor(() => expect(header.querySelector("svg")).not.toBeNull());
		expect(header.querySelector("[data-avatar-of]")).toBeNull();
		view.unmount();

		identities.assistant = { avatarIcon: "🦉" };
		mount(`/assistant/${M9_IDS.assistant}`);
		const h2 = await screen.findByRole("heading", {
			name: "今天有哪些线程在等我",
		});
		await waitFor(() =>
			expect(
				h2.parentElement?.querySelector('[data-avatar-of="assistant"]'),
			).not.toBeNull(),
		);
		const avatar = h2.parentElement?.querySelector(
			'[data-avatar-of="assistant"]',
		);
		expect(avatar).toHaveAttribute("data-avatar-shape", "circle");
		expect(avatar).toHaveClass("rounded-full");
		expect(avatar).toHaveTextContent("🦉");
	});

	it("落地页标题用助手自己的名字；只设了 agent 名字时不跟随", async () => {
		localStorage.setItem("oryn.mock.coordinator", "down");
		withoutConversations();
		identities.agent = { name: "Ling" };
		const view = mount("/assistant");
		expect(
			await screen.findByRole("heading", { level: 1, name: "全局助手" }),
		).toBeInTheDocument();
		view.unmount();
		identities.assistant = { name: "小助" };
		mount("/assistant");
		expect(
			await screen.findByRole("heading", { level: 1, name: "小助" }),
		).toBeInTheDocument();
	});

	it("协调宿主不可用：不创建对话，显示原因与设置 → 关于的链接", async () => {
		localStorage.setItem("oryn.mock.coordinator", "down");
		withoutConversations();
		mount("/assistant");
		const landing = await screen.findByTestId("assistant-landing");
		// 加载中的 Spinner 同样是 role=status：按标题找到提示块
		const callout = (
			await within(landing).findByText("全局助手暂不可用")
		).closest("[role=status]") as HTMLElement;
		expect(callout).toHaveTextContent("全局助手暂不可用");
		expect(callout).toHaveTextContent("does not match core/source.json");
		expect(within(callout).getByRole("link")).toHaveAttribute(
			"href",
			"/settings/about",
		);
		expect(screen.getByTestId("where")).toHaveTextContent(
			/^\/assistant\/b\/bot_primary$/,
		);
		expect(
			Object.values(indexStore.getState().threads).some(
				(t) => t.kind === "assistant",
			),
		).toBe(false);
	});

	it("协调宿主不可用：已有对话只读浏览，输入区禁用并提示", async () => {
		localStorage.setItem("oryn.mock.coordinator", "down");
		mount(`/assistant/${M9_IDS.assistant}`);
		const s = screen.getByTestId("screen");
		await waitFor(() => expect(s).toHaveAttribute("data-disabled", "true"));
		expect(within(s).getByRole("status")).toHaveTextContent("全局助手暂不可用");
		fireEvent.click(screen.getByRole("button", { name: "对话操作" }));
		expect(screen.getByRole("menuitem", { name: "新对话" })).toBeDisabled();
	});

	it("页头「文件库」打开文件库面板；面板里跳到别的对话后自动收起", async () => {
		mount(`/assistant/${M9_IDS.assistant}`);
		await screen.findByTestId("screen");
		fireEvent.click(screen.getByRole("button", { name: "文件库" }));
		const dialog = await screen.findByRole("dialog", { name: "文件库" });
		expect(
			await within(dialog).findByRole("listitem", {
				name: "周报-11月第2周.md",
			}),
		).toBeVisible();
		act(() => go("/assistant/T-elsewhere"));
		await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
	});
});

describe("AssistantPage：主线（M19）", () => {
	it("专职 Bot 的对话里新建对话：带同一个 botId（M44）", async () => {
		mount(`/assistant/${M44_IDS.researcherChat}`);
		await screen.findByTestId("screen");
		fireEvent.click(screen.getByRole("button", { name: "对话操作" }));
		fireEvent.click(screen.getByRole("menuitem", { name: "新对话" }));
		await waitFor(() =>
			expect(screen.getByTestId("where").textContent).toMatch(
				/^\/assistant\/T-mock-coord-/,
			),
		);
		const fresh = screen.getByTestId("where").textContent?.split("/").pop();
		expect(server.threads.get(fresh ?? "")?.botId).toBe(M44_IDS.researcher);
	});

	it("页头：标题是助手的名字，菜单只有「新对话」；订阅带 tail、转录用主线模式", async () => {
		identities.assistant = { name: "小管家" };
		mount(`/assistant/${M9_IDS.main}`);
		const s = await screen.findByTestId("screen");
		expect(s).toHaveAttribute("data-mainline", "true");
		expect(s).toHaveAttribute("data-tail", "600");
		expect(
			await within(s).findByRole("heading", { name: "小管家" }),
		).toBeVisible();
		fireEvent.click(screen.getByRole("button", { name: "对话操作" }));
		expect(screen.getAllByRole("menuitem").map((m) => m.textContent)).toEqual([
			"新对话",
		]);
		expect(screen.queryByRole("menuitemradio")).toBeNull();
	});

	it("普通对话：没有备忘与提醒按钮，订阅不带 tail", async () => {
		mount(`/assistant/${M9_IDS.assistant}`);
		const s = await screen.findByTestId("screen");
		expect(s).toHaveAttribute("data-mainline", "false");
		expect(s).toHaveAttribute("data-tail", "");
		expect(screen.queryByRole("button", { name: "备忘" })).toBeNull();
		expect(screen.queryByRole("button", { name: "提醒" })).toBeNull();
	});

	it("备忘：带出现有内容与字数；超过 1500 字提示压缩、不能保存；保存后写回服务端", async () => {
		mount(`/assistant/${M9_IDS.main}`);
		fireEvent.click(await screen.findByRole("button", { name: "备忘" }));
		const dialog = await screen.findByRole("dialog", { name: "备忘" });
		const box = await within(dialog).findByRole("textbox", { name: "备忘" });
		expect((box as HTMLTextAreaElement).value).toBe(
			server.assistant.notes.text,
		);
		const save = within(dialog).getByRole("button", { name: "保存" });
		// 没改动不能保存
		expect(save).toBeDisabled();
		fireEvent.change(box, { target: { value: "字".repeat(1501) } });
		expect(within(dialog).getByTestId("notes-count")).toHaveTextContent(
			"1501 / 1500",
		);
		expect(within(dialog).getByRole("alert")).toHaveTextContent(
			"超过 1500 字，请压缩后再保存",
		);
		expect(save).toBeDisabled();
		fireEvent.change(box, { target: { value: "- 周五提醒写周报" } });
		expect(within(dialog).queryByRole("alert")).toBeNull();
		fireEvent.click(save);
		await waitFor(() =>
			expect(screen.queryByRole("dialog", { name: "备忘" })).toBeNull(),
		);
		expect(server.assistant.notes.text).toBe("- 周五提醒写周报");
	});

	it("提醒：列出主线上的提醒，可暂停；「新建提醒」打开定时对话框（名称必填）", async () => {
		mount(`/assistant/${M9_IDS.main}`);
		fireEvent.click(await screen.findByRole("button", { name: "提醒" }));
		const dialog = await screen.findByRole("dialog", { name: "提醒" });
		expect(await within(dialog).findByText("早间简报")).toBeVisible();
		fireEvent.click(within(dialog).getByRole("switch"));
		await waitFor(() =>
			expect(
				server.automation.schedules.find((s) => s.id === M9_IDS.mainReminder)
					?.enabled,
			).toBe(false),
		);
		fireEvent.click(within(dialog).getByRole("button", { name: "新建提醒" }));
		const form = await screen.findByRole("dialog", { name: "定时" });
		expect(within(form).getByText("名称")).toBeVisible();
		expect(screen.queryByRole("dialog", { name: "提醒" })).toBeNull();
	});

	it("跟进（M26）：列出话题；删除先确认，再 DELETE 该话题", async () => {
		mount(`/assistant/${M9_IDS.main}`);
		fireEvent.click(await screen.findByRole("button", { name: "跟进" }));
		const dialog = await screen.findByRole("dialog", { name: "跟进" });
		const [first, second] = server.assistant.topics;
		if (!first || !second) throw new Error("mock 应有两条跟进话题");
		expect(await within(dialog).findByText(first.title)).toBeVisible();
		expect(within(dialog).getByText(second.title)).toBeVisible();
		const row = (id: string) =>
			dialog.querySelector(`[data-topic="${id}"]`) as HTMLElement;
		expect(row(first.id)).toHaveTextContent("问题跟进");
		expect(row(first.id)).toHaveTextContent("自动");
		expect(row(second.id)).toHaveTextContent("长期关注");
		expect(row(second.id)).toHaveTextContent("手动");
		// 后台研究总开关缺省关闭：顶部提示并链到设置
		expect(
			await within(dialog).findByText(
				"后台研究没有打开，这些话题暂时不会被检查。",
			),
		).toBeVisible();
		fireEvent.click(
			within(dialog).getByRole("button", {
				name: `「${second.title}」的操作`,
			}),
		);
		fireEvent.click(await screen.findByRole("menuitem", { name: "删除" }));
		const confirm = await screen.findByRole("dialog", {
			name: `删除跟进「${second.title}」？`,
		});
		expect(requests).not.toContain(
			`DELETE /api/v1/assistant/research/topics/${second.id}`,
		);
		fireEvent.click(within(confirm).getByRole("button", { name: "删除" }));
		await waitFor(() =>
			expect(requests).toContain(
				`DELETE /api/v1/assistant/research/topics/${second.id}`,
			),
		);
		await waitFor(() =>
			expect(within(dialog).queryByText(second.title)).toBeNull(),
		);
		expect(within(dialog).getByText(first.title)).toBeVisible();
	});
});
