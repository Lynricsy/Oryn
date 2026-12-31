/**
 * 全局助手页（M9 / M44）：`/assistant` 落到主 Bot，`/assistant/b/<botId>` 是该 Bot 的主线（索引里没有时确保一次）；
 * 页头动作菜单（新对话（同一个 Bot）/ 归档此对话，M9.6 起切换对话只在侧栏；M17 起助手记忆可用时多一个「不进助手记忆」切换）；
 * 页头小头像跟随 Bot 的生效头像（圆形）；协调宿主不可用时不建主线、显示原因与指向设置 → 关于，已有对话只读。
 * M19 主线：页头标题是 Bot 的名字、菜单只有「新对话」；转录用主线模式。
 * M48 主线旁是「现场」（`BotSide`）：备忘、提醒、跟进都从那里进，页头不再有这三个按钮；expanded 是右侧一列，
 * 窄屏是「聊天 | 现场」标签（有等你的事时带点，换 Bot 回到聊天）；普通对话不挂。
 * `ThreadScreen` 换成桩。数据走 mock 后端，身份接口由本文件的桩应答。
 */

import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import {
	act,
	cleanup,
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
import type { Schemas } from "../api/client";
import { ConfirmHost } from "../components/ui/ConfirmHost";
import { useIntentNavigation } from "../lib/intent";
import { threads as fixtureThreads, M9_IDS, M44_IDS } from "../mock/fixtures";
import { MockServer } from "../mock/server";
import {
	getComposerDraft,
	resetComposerDrafts,
} from "../state/composer-drafts";
import { clearKeptDrafts } from "../state/kept-drafts";
import {
	type AppNotification,
	notificationsStore,
} from "../state/notifications";
import { getThreadStore, indexStore, type ThreadStore } from "../state/stores";
import { loadSideColumns, uiStore } from "../state/ui";
import { answerConfirm } from "../test/confirm";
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
		edgeRight = true,
		hidden,
		subheader,
	}: {
		threadId: string;
		variant: string;
		header?: (l: ThreadPageModule.ScreenHeaderLayout) => ReactNode;
		disabled?: boolean;
		dockNotice?: ReactNode;
		mainline?: boolean;
		edgeRight?: boolean;
		hidden?: boolean;
		subheader?: ReactNode;
	}) => (
		<div
			data-testid="screen"
			data-thread={threadId}
			data-variant={variant}
			data-disabled={String(Boolean(disabled))}
			data-mainline={String(Boolean(mainline))}
			data-edge-right={String(edgeRight)}
			data-hidden={String(Boolean(hidden))}
		>
			{header?.({
				sidebarToggle: false,
				veil: 64,
			})}
			{subheader}
			{dockNotice}
		</div>
	),
}));

let server: MockServer;

let go: NavigateFunction = () => undefined;
let notify: (url: string) => void;
/** 非空时，下一个 PATCH 先等它放行（手动 resolve）。 */
let holdPatch: Promise<void> | null = null;
/** 经过桩的请求（`METHOD /path`），断言发出的写请求用。 */
let requests: string[] = [];

function Where() {
	go = useNavigate();
	notify = useIntentNavigation();
	return <span data-testid="where">{useLocation().pathname}</span>;
}

/** 助手与 agent 身份（由桩应答，不依赖 mock 后端的身份实现）。 */
let identities: Record<"agent" | "assistant", Record<string, string>>;

beforeEach(() => {
	clearKeptDrafts();
	localStorage.removeItem("oryn.mock.coordinator");
	server = new MockServer();
	identities = { agent: {}, assistant: {} };
	holdPatch = null;
	// jsdom 视口 1024 宽：现场列默认收起，这里按宽屏展开（收起由专门的用例覆盖）
	uiStore.setState({ botSideOpen: true });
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
	cleanup();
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

/** 右侧栏的「更多」菜单 →「备忘」，返回备忘对话框。 */
async function openNotes(side: HTMLElement): Promise<HTMLElement> {
	fireEvent.click(within(side).getByRole("button", { name: "更多操作" }));
	fireEvent.click(await screen.findByRole("menuitem", { name: "备忘" }));
	return screen.findByRole("dialog", { name: "备忘" });
}

/** 切到右侧栏的「定时」页并返回它。 */
async function openSchedule(side: HTMLElement): Promise<HTMLElement> {
	fireEvent.click(within(side).getByRole("tab", { name: "定时" }));
	return within(side).findByTestId("bot-side-schedule");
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
		// 研究不按 Bot 分：专职 Bot 的右侧栏菜单里有新建提醒，没有「管理跟进」
		const side = await screen.findByTestId("bot-side");
		fireEvent.click(within(side).getByRole("button", { name: "更多操作" }));
		expect(
			await screen.findByRole("menuitem", { name: "新建提醒" }),
		).toBeVisible();
		expect(screen.queryByRole("menuitem", { name: "管理跟进" })).toBeNull();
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
		expect((await answerConfirm(true)).body).toContain("原文找不回来");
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

	it("新建对话的响应晚于另一条通知：新对话仍创建，不抢走通知打开的页面", async () => {
		const path = `/assistant/${M9_IDS.assistant}`;
		mount(path);
		await screen.findByTestId("screen");
		fireEvent.click(screen.getByRole("button", { name: "对话操作" }));
		fireEvent.click(screen.getByRole("menuitem", { name: "新对话" }));
		// 在 POST 返回前，通知又指向当前对话（不能仅凭 pathname 判断是否已切走）。
		act(() => notify(path));
		await waitFor(() =>
			expect(
				Object.keys(indexStore.getState().threads).some((id) =>
					id.startsWith("T-mock-coord-"),
				),
			).toBe(true),
		);
		expect(screen.getByTestId("where").textContent).toBe(path);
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
		const s = await screen.findByTestId("screen");
		fireEvent.click(within(s).getByRole("button", { name: "文件库" }));
		const dialog = await screen.findByRole("dialog", { name: "文件库" });
		expect(
			await within(dialog).findByRole("listitem", {
				name: "周报-11月第2周.md",
			}),
		).toBeVisible();
		act(() => go("/assistant/T-elsewhere"));
		await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
	});

	it("右侧栏里打开的文件库同样在跳到别的对话后收起", async () => {
		mount(`/assistant/${M9_IDS.assistant}`);
		const side = await screen.findByTestId("bot-side");
		fireEvent.click(await within(side).findByTestId("bot-side-library"));
		await screen.findByRole("dialog", { name: "文件库" });
		act(() => go(`/assistant/${M9_IDS.main}`));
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

	it("头像页头：名字胶囊是 Bot 的名字，点开是模型 / 查看过程 / 新对话 / Bot 设置，没有归档；转录用主线模式", async () => {
		identities.assistant = { name: "小管家" };
		uiStore.getState().setBotSide(false);
		mount(`/assistant/${M9_IDS.main}`);
		const s = await screen.findByTestId("screen");
		expect(s).toHaveAttribute("data-mainline", "true");
		await waitFor(() =>
			expect(within(s).getByTestId("bot-hero-name")).toHaveTextContent(
				"小管家",
			),
		);
		expect(within(s).queryByRole("button", { name: "对话操作" })).toBeNull();
		fireEvent.click(within(s).getByTestId("bot-hero"));
		const labels = screen
			.getAllByRole("menuitem")
			.map((m) => m.textContent ?? "");
		expect(labels.some((l) => l.startsWith("模型"))).toBe(true);
		expect(labels).toContain("查看过程");
		expect(labels).toContain("新对话");
		expect(labels).toContain("Bot 设置");
		expect(labels.some((l) => l.includes("归档"))).toBe(false);
		fireEvent.click(screen.getByRole("menuitem", { name: "查看过程" }));
		expect(uiStore.getState().processFor).toBe(M9_IDS.main);
		act(() => uiStore.getState().setProcess(null));
	});

	it("右侧栏开着时页头不再画头像和名字，点侧栏里的名字是同一份菜单；收起后点头像打开", async () => {
		mount(`/assistant/${M9_IDS.main}`);
		const s = await screen.findByTestId("screen");
		const side = await screen.findByTestId("bot-side");
		expect(within(s).queryByTestId("bot-hero")).toBeNull();
		fireEvent.click(within(side).getByTestId("rail-name"));
		fireEvent.click(await screen.findByRole("menuitem", { name: "查看过程" }));
		expect(uiStore.getState().processFor).toBe(M9_IDS.main);
		act(() => uiStore.getState().setProcess(null));
		fireEvent.click(within(side).getByTestId("rail-collapse"));
		expect(side).not.toBeVisible();
		fireEvent.click(within(s).getByTestId("bot-hero-avatar"));
		expect(side).toBeVisible();
	});

	it("旁支对话：右侧栏是同一个 Bot 的，名字不是菜单（模型在输入框上选）；收起后从页头打开", async () => {
		mount(`/assistant/${M9_IDS.assistant}`);
		const s = await screen.findByTestId("screen");
		expect(s).toHaveAttribute("data-mainline", "false");
		expect(s).toHaveAttribute("data-edge-right", "false");
		const side = await screen.findByTestId("bot-side");
		expect(within(side).queryByTestId("rail-name")).toBeNull();
		expect(within(s).queryByTestId("rail-toggle")).toBeNull();
		fireEvent.click(within(side).getByTestId("rail-collapse"));
		expect(s).toHaveAttribute("data-edge-right", "true");
		fireEvent.click(within(s).getByTestId("rail-toggle"));
		expect(side).toBeVisible();
	});

	it("主线（expanded）：收起 / 展开右侧栏，收起时聊天是最右侧纸面，备忘草稿不丢", async () => {
		mount(`/assistant/${M9_IDS.main}`);
		const s = await screen.findByTestId("screen");
		const side = await screen.findByTestId("bot-side");
		const notes = await openNotes(side);
		fireEvent.change(
			await within(notes).findByRole("textbox", { name: "备忘" }),
			{ target: { value: "没保存的草稿" } },
		);
		fireEvent.keyDown(window, { key: "Escape" });
		await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
		const threadPanel = uiStore.getState().panelOpen;
		fireEvent.click(within(side).getByTestId("rail-collapse"));
		expect(side).not.toBeVisible();
		// 收着时里面的提问卡不能再接键盘
		expect(side.closest("[inert]")).not.toBeNull();
		expect(screen.getByTestId("screen")).toBe(s);
		expect(s).toHaveAttribute("data-edge-right", "true");
		// 收起记到下次打开，和线程页右栏分开
		expect(loadSideColumns().botSideOpen).toBe(false);
		expect(uiStore.getState().panelOpen).toBe(threadPanel);
		fireEvent.click(within(s).getByTestId("rail-toggle"));
		expect(side).toBeVisible();
		expect(s).toHaveAttribute("data-edge-right", "false");
		const reopened = await openNotes(side);
		expect(within(reopened).getByRole("textbox", { name: "备忘" })).toHaveValue(
			"没保存的草稿",
		);
	});

	it("主线（expanded）：右侧栏能拖宽，宽度记到下次打开，和 Space 右列分开记", async () => {
		const space = uiStore.getState().spaceSideWidth;
		mount(`/assistant/${M9_IDS.main}`);
		const side = await screen.findByTestId("bot-side-column");
		const bar = within(side).getByRole("separator");
		const before = Number(bar.getAttribute("aria-valuenow"));
		fireEvent.keyDown(bar, { key: "ArrowLeft", shiftKey: true });
		expect(side.style.getPropertyValue("--pw")).toBe(`${before + 64}px`);
		uiStore.setState(loadSideColumns());
		expect(uiStore.getState().botSideWidth).toBe(before + 64);
		expect(uiStore.getState().spaceSideWidth).toBe(space);
	});

	it("备忘：从右侧栏的「更多」菜单打开；带出现有内容与字数，超过 1500 字提示压缩、不能保存；保存后写回服务端", async () => {
		mount(`/assistant/${M9_IDS.main}`);
		const side = await screen.findByTestId("bot-side");
		const notes = await openNotes(side);
		const box = await within(notes).findByRole("textbox", { name: "备忘" });
		expect((box as HTMLTextAreaElement).value).toBe(
			server.assistant.notes.text,
		);
		const save = within(notes).getByRole("button", { name: "保存" });
		// 没改动不能保存
		expect(save).toBeDisabled();
		fireEvent.change(box, { target: { value: "字".repeat(1501) } });
		expect(within(notes).getByTestId("notes-count")).toHaveTextContent(
			"1501 / 1500",
		);
		expect(within(notes).getByRole("alert")).toHaveTextContent(
			"超过 1500 字，请压缩后再保存",
		);
		expect(save).toBeDisabled();
		fireEvent.change(box, { target: { value: "- 周五提醒写周报" } });
		expect(within(notes).queryByRole("alert")).toBeNull();
		fireEvent.click(save);
		await waitFor(() =>
			expect(server.assistant.notes.text).toBe("- 周五提醒写周报"),
		);
		await waitFor(() => expect(save).toBeDisabled());
	});

	it("提醒：主线提醒在「定时」页；页底「新建提醒」打开主线的定时对话框（名称必填）", async () => {
		mount(`/assistant/${M9_IDS.main}`);
		const side = await screen.findByTestId("bot-side");
		const card = await openSchedule(side);
		expect(await within(card).findByText("早间简报")).toBeVisible();
		fireEvent.click(within(card).getByRole("button", { name: "新建提醒" }));
		const form = await screen.findByRole("dialog", { name: "定时" });
		expect(within(form).getByText("名称")).toBeVisible();
	});

	it("提醒：已暂停的主线提醒收成一行，点开是提醒列表，可重新启用", async () => {
		const reminder = server.automation.schedules.find(
			(s) => s.id === M9_IDS.mainReminder,
		);
		if (!reminder) throw new Error("mock 应有主线提醒");
		reminder.enabled = false;
		mount(`/assistant/${M9_IDS.main}`);
		const side = await screen.findByTestId("bot-side");
		const card = await openSchedule(side);
		fireEvent.click(
			await within(card).findByRole("button", { name: "1 个提醒已暂停" }),
		);
		const dialog = await screen.findByRole("dialog", { name: "提醒" });
		expect(await within(dialog).findByText("早间简报")).toBeVisible();
		fireEvent.click(within(dialog).getByRole("switch"));
		await waitFor(() =>
			expect(
				server.automation.schedules.find((s) => s.id === M9_IDS.mainReminder)
					?.enabled,
			).toBe(true),
		);
	});

	it("跟进（M26）：主 Bot 的「定时」页底「管理跟进」打开话题列表；删除先确认，再 DELETE 该话题", async () => {
		mount(`/assistant/${M9_IDS.main}`);
		const side = await screen.findByTestId("bot-side");
		const card = await openSchedule(side);
		fireEvent.click(within(card).getByRole("button", { name: "管理跟进" }));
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

/** 这条线程来提问，返回这一下有没有弹提示。 */
function asks(threadId: string): boolean {
	const s = notificationsStore.getState;
	const id = `ntf_${s().items.length}_${threadId}`;
	act(() =>
		s().onNotification({
			id,
			kind: "input",
			threadId,
			title: "要不要继续？",
			body: "",
			url: `/t/${threadId}`,
			createdAt: Date.now(),
			deliveries: [],
		} as AppNotification),
	);
	const shown = s().toasts.some((n) => n.id === id);
	act(() => s().dismissToast(id));
	return shown;
}

describe("AssistantPage：侧栏里点开的线程来提问", () => {
	const open = async () => {
		const row = await waitFor(() => {
			const el = document.querySelector<HTMLElement>("button[data-worker]");
			if (!el) throw new Error("派出的线程还没到");
			return el;
		});
		fireEvent.click(row);
		await screen.findByTestId("worker-layer");
		return row.dataset.worker as string;
	};
	const width = window.innerWidth;
	afterEach(() => {
		window.innerWidth = width;
		notificationsStore.setState({ items: [], toasts: [], unread: 0 });
	});

	it("看得见时不弹提示，收起侧栏后要弹，再展开又不弹", async () => {
		window.innerWidth = 1440;
		mount("/assistant/b/bot_primary");
		const id = await open();
		expect(asks(id)).toBe(false);
		act(() => uiStore.getState().setBotSide(false));
		expect(screen.getByTestId("worker-layer")).not.toBeVisible();
		expect(asks(id)).toBe(true);
		act(() => uiStore.getState().setBotSide(true));
		expect(screen.getByTestId("worker-layer")).toBeVisible();
		expect(asks(id)).toBe(false);
	});

	it("手机上回到对话后要弹", async () => {
		window.innerWidth = 390;
		mount("/assistant/b/bot_primary");
		await screen.findByTestId("screen");
		fireEvent.click(await screen.findByTestId("rail-toggle"));
		const id = await open();
		expect(asks(id)).toBe(false);
		fireEvent.click(screen.getByTestId("rail-back"));
		fireEvent.click(await screen.findByTestId("rail-to-chat"));
		expect(screen.getByTestId("assistant-chat")).not.toHaveAttribute("inert");
		expect(asks(id)).toBe(true);
	});
});

describe("AssistantPage：它的电脑", () => {
	it("按链接打开时右侧栏露出来；放大盖住对话、收回还在旁边；收起右侧栏就关掉，地址也不留", async () => {
		uiStore.setState({ botSideOpen: false });
		const width = window.innerWidth;
		window.innerWidth = 1440;
		try {
			mount("/assistant/b/bot_primary?computer=1");
			const chat = await screen.findByTestId("screen");
			const layer = await screen.findByTestId("computer-layer");
			expect(layer).toBeVisible();
			act(() => go("/assistant/b/bot_primary?computer=full"));
			expect(chat.closest("[inert]")).not.toBeNull();
			// 盖住时不算在看这段对话，新消息照常通知
			expect(chat).toHaveAttribute("data-hidden", "true");
			expect(screen.getByTestId("computer-layer")).toBe(layer);
			// 点左侧栏的 Bot：露出对话，电脑还在旁边
			act(() => go("/assistant/b/bot_primary"));
			expect(chat.closest("[inert]")).toBeNull();
			expect(screen.getByTestId("computer-layer")).toBe(layer);
			act(() => uiStore.getState().setBotSide(false));
			expect(screen.queryByTestId("computer-layer")).toBeNull();
			act(() => uiStore.getState().setBotSide(true));
			expect(screen.queryByTestId("computer-layer")).toBeNull();
			expect(screen.getByTestId("screen")).toBe(chat);
			expect(chat).toHaveAttribute("data-hidden", "false");
		} finally {
			window.innerWidth = width;
		}
	});
});

describe("AssistantPage：主线的窄屏（M48）", () => {
	let width = 0;
	beforeEach(() => {
		width = window.innerWidth;
		window.innerWidth = 390;
	});
	afterEach(() => {
		window.innerWidth = width;
	});

	it("同一 Bot 的通知从右侧栏回到聊天，聊天和未保存的备忘都保留", async () => {
		const path = "/assistant/b/bot_primary";
		mount(path);
		const chat = await screen.findByTestId("screen");
		const sideTab = within(chat).getByTestId("rail-toggle");
		fireEvent.click(sideTab);
		const notes = await openNotes(await screen.findByTestId("bot-side"));
		fireEvent.change(await within(notes).findByRole("textbox"), {
			target: { value: "还未保存" },
		});
		fireEvent.keyDown(window, { key: "Escape" });
		await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
		act(() => notify(path));
		expect(screen.getByTestId("assistant-chat")).not.toHaveAttribute("inert");
		expect(screen.getByTestId("screen")).toBe(chat);
		fireEvent.click(sideTab);
		const reopened = await openNotes(screen.getByTestId("bot-side"));
		expect(within(reopened).getByRole("textbox")).toHaveValue("还未保存");
	});

	it("按链接打开它的电脑：切到右侧栏那一页，返回一层还在右侧栏", async () => {
		mount("/assistant/b/bot_primary?computer=1");
		const layer = await screen.findByTestId("computer-layer");
		expect(screen.getByTestId("assistant-chat")).toHaveAttribute("inert");
		fireEvent.click(within(layer).getByTestId("rail-back"));
		expect(screen.queryByTestId("computer-layer")).toBeNull();
		expect(screen.getByTestId("assistant-chat")).toHaveAttribute("inert");
	});

	it("页头开关：切到右侧栏时聊天保持挂载但 inert；角上写等你的件数；侧栏左上角回到聊天；换 Bot 回到聊天", async () => {
		mount(`/assistant/b/bot_primary`);
		const s = await screen.findByTestId("screen");
		expect(s).toHaveAttribute("data-edge-right", "true");
		const toggle = within(s).getByTestId("rail-toggle");
		expect(toggle).toHaveAttribute("aria-expanded", "false");
		expect(screen.queryByTestId("bot-side")).toBeNull();
		const count = server.attention.snapshot("bot_primary").waiting.length;
		expect(
			await within(toggle).findByTestId("rail-toggle-count"),
		).toHaveTextContent(String(count));
		expect(toggle).toHaveAccessibleDescription(/\d+ 件等你/);
		fireEvent.click(toggle);
		expect(await screen.findByTestId("bot-side")).toBeVisible();
		expect(screen.getByTestId("assistant-chat")).toHaveAttribute("inert");
		fireEvent.click(screen.getByTestId("rail-to-chat"));
		expect(screen.getByTestId("assistant-chat")).not.toHaveAttribute("inert");
		fireEvent.click(toggle);
		act(() => go(`/assistant/b/${M44_IDS.researcher}`));
		await waitFor(() =>
			expect(screen.getByTestId("screen")).toHaveAttribute(
				"data-thread",
				M44_IDS.researcherMain,
			),
		);
		await waitFor(() => expect(screen.queryByTestId("bot-side")).toBeNull());
		expect(screen.getByTestId("assistant-chat")).not.toHaveAttribute("inert");
	});
});

describe("AssistantPage：主线的双段视口（M48）", () => {
	let width = 0;
	beforeEach(() => {
		width = window.innerWidth;
		window.innerWidth = 900;
		window.viewport = {
			segments: [
				{ x: 0, y: 0, top: 0, width: 440, height: 800 } as DOMRectReadOnly,
				{ x: 460, y: 0, top: 0, width: 440, height: 800 } as DOMRectReadOnly,
			],
		};
	});
	afterEach(() => {
		window.innerWidth = width;
		window.viewport = undefined;
	});

	it("左段聊天、右段隔着铰链常驻右侧栏，不给开关", async () => {
		mount(`/assistant/b/bot_primary`);
		const side = await screen.findByTestId("bot-side-column");
		expect(screen.queryByTestId("rail-toggle")).toBeNull();
		// 聊天宽度等于左段，右侧栏从铰链之后开始
		expect(side.previousElementSibling).toHaveStyle({ width: "440px" });
		expect(side).toHaveStyle({ marginLeft: "20px" });
		expect(screen.getByTestId("screen")).toHaveAttribute(
			"data-edge-right",
			"false",
		);
	});
});

describe("AssistantPage：第一次对话的空状态（M49）", () => {
	/** 经 mock 后端新建一个 Bot（带首轮），返回它的 id。 */
	async function createBot(name: string): Promise<string> {
		const res = await server.handleFetch(
			new Request("http://x/api/v1/bots", {
				method: "POST",
				body: JSON.stringify({ name }),
			}),
		);
		// mock 后端的 POST bots 应答即 BotCreated
		const created: Schemas["BotCreated"] = await res?.json();
		return created.bot.id;
	}

	/** 打开 Bot 的主线，标记快照已到、转录为空，返回主线 id。 */
	async function openEmptyMain(botId: string): Promise<string> {
		mount(`/assistant/b/${botId}`);
		const threadId = (await screen.findByTestId("screen")).dataset.thread ?? "";
		act(() =>
			getThreadStore(threadId).setState({
				snapshotReceived: true,
				awaitingReplay: false,
			}),
		);
		return threadId;
	}

	afterEach(() => resetComposerDrafts());

	it("手写的 Bot：通用文案与三个起手句；点了只填进输入框（不发送）", async () => {
		withoutConversations();
		const botId = await createBot("周报员");
		const threadId = await openEmptyMain(botId);
		const first = await screen.findByTestId("first-run");
		// 头像与名字只在页头，空状态不重复
		expect(first).not.toHaveTextContent("周报员");
		expect(first.querySelector("img, svg")).toBeNull();
		expect(first).toHaveTextContent("告诉我先做什么");
		const starters = within(first).getAllByRole("button");
		expect(starters.map((b) => b.textContent)).toEqual([
			"你在这里主要帮我做这些事：",
			"先从这件事开始：",
			"先说好：你什么时候、怎么给我汇报？",
		]);
		const sent = requests.length;
		fireEvent.click(starters[1] as HTMLElement);
		expect(getComposerDraft(threadId)).toMatchObject({
			text: "",
			insert: { text: "先从这件事开始：" },
		});
		expect(requests.length).toBe(sent);
	});

	it("模板建的 Bot：显示模板的 firstChat，起手句里有建议的第一个触发；转录有内容后收起", async () => {
		withoutConversations();
		const tpl = (await (
			await server.handleFetch(new Request("http://x/api/v1/bots/templates"))
		)?.json()) as Schemas["BotTemplateList"];
		const pkg = tpl.templates.find((x) => x.id === "pr-review")?.package;
		const rep = (await (
			await server.handleFetch(
				new Request("http://x/api/v1/bots/import", {
					method: "POST",
					body: JSON.stringify({
						package: pkg,
						selection: {
							bots: { "id:oryn-template:pr-review": { include: true } },
						},
					}),
				}),
			)
		)?.json()) as Schemas["BotImportReport"];
		const threadId = await openEmptyMain(rep.bots[0]?.botId ?? "");
		const first = await screen.findByTestId("first-run");
		expect(first).toHaveTextContent("新 PR 打开时我先评审一遍");
		expect(
			within(first).getByRole("button", {
				name: "帮我接上建议的触发「PR 打开：评审后报告」",
			}),
		).toBeInTheDocument();
		act(() =>
			getThreadStore(threadId).setState({
				liveMessage: {} as ThreadStore["liveMessage"],
			}),
		);
		expect(screen.queryByTestId("first-run")).toBeNull();
	});

	it("首轮结束（firstRun 消失）后不再显示", async () => {
		withoutConversations();
		const botId = await createBot("周报员");
		const threadId = await openEmptyMain(botId);
		await screen.findByTestId("first-run");
		cleanup();
		server.bots.endFirstRun(threadId);
		await openEmptyMain(botId);
		await waitFor(() => expect(requests).toContain(`GET /api/v1/bots`));
		expect(screen.queryByTestId("first-run")).toBeNull();
	});

	it("主 Bot（没有首轮）不显示", async () => {
		await openEmptyMain("bot_primary");
		await waitFor(() => expect(requests).toContain("GET /api/v1/bots"));
		expect(screen.queryByTestId("first-run")).toBeNull();
	});
});
