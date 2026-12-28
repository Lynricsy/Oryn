/**
 * Bot 的电脑里「录一段演示」（M47 演示模式）：开始前先确认（写明会录下输入、最长 10 分钟），取消不发请求；确认后
 * 代主人接管并开始录制、切到桌面，顶栏红点 + 计时 +「停止」；停下后视频存进主线文件库，结果条给「让 X 学成技能」
 * （以主人身份在主线发固定消息、视频作附件）与「丢弃」（删掉文件库里的视频）；交还控制让录制自己结束时页面自动取走一次。
 * 走 mock 后端，桌面会话换成空的假会话，发消息的 realtime.cmd 换成记录。
 */
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import {
	cleanup,
	fireEvent,
	render,
	screen,
	waitFor,
	within,
} from "@testing-library/react";
import { MemoryRouter, Route, Routes } from "react-router";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { ConfirmHost } from "../../components/ui/ConfirmHost";
import { learnFromDemoMessage } from "../../lib/learn-from-demo";
import { M9_IDS, M44_IDS } from "../../mock/fixtures";
import { MockServer } from "../../mock/server";
import { realtime } from "../../realtime/socket";
import { indexStore } from "../../state/stores";
import ComputerLayer from "../assistant/ComputerLayer";
import { useComputerView } from "../assistant/computer-view";

vi.mock("./session", () => ({
	openDesktopSession: (
		_target: HTMLElement,
		_orbId: string,
		h: { onStatus(s: string): void },
	) => {
		h.onStatus("connecting");
		return {
			setViewOnly() {},
			setScale() {},
			holdRemoteSize() {},
			paste: () => true,
			sendKey() {},
			focus() {},
			setFocusOnClick() {},
			close() {},
		};
	},
}));

let server: MockServer;
let requests: { method: string; path: string; body: string }[];

beforeEach(() => {
	server = new MockServer();
	requests = [];
	vi.stubGlobal(
		"fetch",
		async (input: RequestInfo | URL, init?: RequestInit) => {
			const req =
				input instanceof Request
					? input
					: new Request(
							typeof input === "string"
								? new URL(input, "http://localhost")
								: input,
							init,
						);
			requests.push({
				method: req.method,
				path: new URL(req.url).pathname,
				body: req.method === "GET" ? "" : await req.clone().text(),
			});
			return (
				(await server.handleFetch(req)) ?? new Response(null, { status: 404 })
			);
		},
	);
});

afterEach(() => {
	cleanup();
	vi.restoreAllMocks();
	vi.unstubAllGlobals();
	indexStore.getState().setAll([], 0);
	localStorage.clear();
});

async function call(method: string, path: string, body?: unknown) {
	return server.handleFetch(
		new Request(`http://localhost/api/v1/${path}`, {
			method,
			...(body === undefined
				? {}
				: {
						body: JSON.stringify(body),
						headers: { "content-type": "application/json" },
					}),
		}),
	);
}

/** 代替 Bot 页：主线，和按地址开着的那一层。 */
function Host() {
	const [view, setView] = useComputerView({
		botId: M44_IDS.primary,
		beside: true,
		onOpen: () => {},
	});
	return (
		<>
			<p>{view?.big ? "covered" : "main conversation"}</p>
			{view && (
				<ComputerLayer
					botId={M44_IDS.primary}
					back="返回"
					view={view}
					onView={setView}
					compact={false}
				/>
			)}
		</>
	);
}

function mount() {
	const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
	return render(
		<QueryClientProvider client={qc}>
			<MemoryRouter initialEntries={["/assistant/b/bot_primary?computer=1"]}>
				<Routes>
					<Route path="/assistant/b/:botId" element={<Host />} />
				</Routes>
				<ConfirmHost />
			</MemoryRouter>
		</QueryClientProvider>,
	);
}

const demoPosts = (op: string) =>
	requests.filter(
		(r) =>
			r.method === "POST" &&
			r.path === `/api/v1/bots/${M44_IDS.primary}/computer/demo/${op}`,
	);
const controls = () => screen.getByTestId("computer-status");

/** 唤醒电脑并打开页面，等到就绪。 */
async function ready() {
	await call("POST", "assistant/computer/wake");
	mount();
	await waitFor(() =>
		expect(screen.getByTestId("computer-state")).toHaveTextContent("就绪"),
	);
}

/** 点「录一段演示」并在确认框里确认。 */
async function startDemo() {
	fireEvent.click(within(controls()).getByTestId("demo-start"));
	const dialog = await screen.findByRole("dialog");
	fireEvent.click(
		within(dialog).getByRole("button", { name: "接管并开始录制" }),
	);
	await screen.findByTestId("demo-recording");
}

describe("录一段演示（M47）", () => {
	it("先确认（写明会录下输入、最长 10 分钟），取消不发请求；确认后接管并开始，顶栏红点计时、切到桌面", async () => {
		await ready();
		fireEvent.click(within(controls()).getByTestId("demo-start"));
		const dialog = await screen.findByRole("dialog");
		expect(dialog).toHaveTextContent("包括输入的内容，都会被录下来");
		expect(dialog).toHaveTextContent("最长 10 分钟");
		fireEvent.click(within(dialog).getByRole("button", { name: "取消" }));
		await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
		expect(demoPosts("start")).toHaveLength(0);

		await startDemo();
		expect(demoPosts("start")).toHaveLength(1);
		expect(screen.getByTestId("demo-recording")).toHaveTextContent("录制中");
		expect(screen.getByTestId("demo-elapsed").textContent).toMatch(/^\d:\d\d$/);
		expect(screen.getByRole("tab", { name: "桌面" })).toHaveAttribute(
			"aria-selected",
			"true",
		);
		expect(screen.queryByTestId("demo-start")).toBeNull();
		// 代主人接管：桌面横幅是主人持有
		const orb = [...server.orbs.values()].find((o) => o.computer);
		expect(orb?.desktop?.control?.userHeld).toBe(true);
		expect(orb?.desktop?.control?.demo?.state).toBe("recording");
	});

	it("停止：视频存进主线文件库；「让 X 学成技能」以主人身份在主线发固定消息、视频作附件", async () => {
		const cmd = vi.spyOn(realtime, "cmd").mockResolvedValue(undefined);
		await ready();
		await startDemo();
		fireEvent.click(screen.getByTestId("demo-stop"));
		const bar = await screen.findByTestId("demo-result");
		expect(demoPosts("stop")).toHaveLength(1);
		expect(JSON.parse(demoPosts("stop")[0]?.body ?? "{}")).toEqual({
			discard: false,
		});
		expect(bar).toHaveTextContent("演示已录好");
		await waitFor(() =>
			expect(screen.queryByTestId("demo-recording")).toBeNull(),
		);
		expect(screen.getByTestId("demo-start")).toBeInTheDocument();
		const files = (await (
			await call("GET", `assistant/files?threadId=${M9_IDS.main}`)
		)?.json()) as { files: { id: string; name: string }[] };
		const video = files.files.find((f) => f.name.startsWith("demo-"));
		expect(video).toBeTruthy();

		// 放大着点「学成技能」：露出主线
		fireEvent.click(screen.getByRole("button", { name: "放大" }));
		expect(screen.getByText("covered")).toBeInTheDocument();
		fireEvent.click(within(bar).getByTestId("demo-learn"));
		await screen.findByText("main conversation");
		expect(cmd).toHaveBeenCalledWith(
			M9_IDS.main,
			expect.objectContaining({
				type: "prompt",
				message: learnFromDemoMessage(),
				orynFiles: [video?.id],
			}),
		);
	});

	it("丢弃：删掉文件库里的视频，结果条消失", async () => {
		await ready();
		await startDemo();
		fireEvent.click(screen.getByTestId("demo-stop"));
		const bar = await screen.findByTestId("demo-result");
		fireEvent.click(within(bar).getByTestId("demo-discard"));
		await waitFor(() => expect(screen.queryByTestId("demo-result")).toBeNull());
		const del = requests.filter((r) => r.method === "DELETE");
		expect(del).toHaveLength(1);
		expect(del[0]?.path).toMatch(/^\/api\/v1\/assistant\/files\/afl_/);
	});

	it("交还控制让录制自己结束：页面自动取走一次，结果条说明是交还时结束的", async () => {
		await call("POST", "assistant/computer/wake");
		await call("POST", `bots/${M44_IDS.primary}/computer/demo/start`);
		const orbId = [...server.orbs.values()].find((o) => o.computer)?.id;
		await call("POST", `orbs/${orbId}/desktop/control`, {
			action: "release",
		});
		mount();
		const bar = await screen.findByTestId("demo-result");
		expect(bar).toHaveTextContent("交还控制时录制随之结束");
		expect(demoPosts("stop")).toHaveLength(1);
		await waitFor(() =>
			expect(screen.getByTestId("demo-start")).toBeInTheDocument(),
		);
		expect(demoPosts("stop")).toHaveLength(1);
	});
});
