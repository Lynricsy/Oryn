/** 进程排行：只在打开且页面可见时采样、不叠加请求；不显示命令参数；停止走既有动作。 */
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { act, fireEvent, render, screen } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import i18n from "../../i18n";
import { host } from "../../lib/host";
import { realtime } from "../../realtime/socket";
import { uiStore } from "../../state/ui";
import { OrbMetricTiles } from "./info-parts";
import { ProcTopPopover } from "./ProcTopPopover";

const TID = "T-0193a1b2-0000-7000-8000-0000000000f1";
const ORB = "orb-1";
const T = (k: string, o: Record<string, unknown> = {}) =>
	i18n.t(k as "common.copy", o);
const row = (pid: number, name: string, owner: Record<string, unknown>) => ({
	pid,
	name,
	owner,
	cpuPct: 125,
	rssBytes: 64 * 1024 * 1024,
});
const ROWS = [
	{
		...row(1, "node", { kind: "service", serviceName: "web" }),
		// 就算响应里混进了参数，界面也不能显示
		cmdline: "node --token=hunter2",
		args: ["--token=hunter2"],
	},
	row(2, "esbuild", {
		kind: "background",
		threadId: TID,
		terminalId: "term-2",
	}),
	row(3, "python", { kind: "background", threadId: TID }),
	row(4, "zsh", { kind: "terminal", threadId: TID, terminalId: "term-4" }),
	row(5, "sshd", { kind: "other" }),
];

let requests: Request[];
let hold: boolean;
let foreground: boolean;
let notify: () => void;
let rerender: (next?: { orbId: string; threadId: string }) => void;
const proc = { orbId: ORB, threadId: TID };
const polls = () => requests.filter((r) => r.url.includes("/proc/top"));
const wait = (ms: number) => act(() => vi.advanceTimersByTimeAsync(ms));
const tile = (sort: "cpu" | "rss") =>
	screen.getByRole("button", { name: T(`procTop.title.${sort}`) });

beforeEach(() => {
	vi.useFakeTimers();
	requests = [];
	hold = false;
	foreground = true;
	notify = () => {};
	vi.spyOn(host, "isForeground").mockImplementation(() => foreground);
	vi.spyOn(host, "onForegroundChange").mockImplementation((cb) => {
		notify = cb;
		return () => {
			notify = () => {};
		};
	});
	vi.stubGlobal("fetch", async (req: Request) => {
		requests.push(req);
		if (hold) return new Promise<Response>(() => {});
		return req.url.includes("/proc/top")
			? Response.json({ processes: ROWS })
			: Response.json({});
	});
	const client = new QueryClient();
	const ui = (next?: { orbId: string; threadId: string }) => (
		<QueryClientProvider client={client}>
			<OrbMetricTiles samples={[]} proc={next} />
		</QueryClientProvider>
	);
	const view = render(ui(proc));
	rerender = (next) => view.rerender(ui(next));
});
afterEach(() => {
	vi.useRealTimers();
	vi.unstubAllGlobals();
	vi.restoreAllMocks();
	uiStore.getState().close();
});

describe("进程排行", () => {
	it("打开才采样，每 2 秒一次，关闭后停止；内存读数按 rss 排序", async () => {
		await wait(5_000);
		expect(polls()).toHaveLength(0);
		fireEvent.click(tile("rss"));
		await wait(0);
		expect(new URL(polls()[0]?.url ?? "").searchParams.get("sort")).toBe("rss");
		await wait(1_900);
		expect(polls()).toHaveLength(1);
		await wait(200);
		expect(polls()).toHaveLength(2);
		fireEvent.mouseDown(tile("rss"));
		fireEvent.click(tile("rss"));
		expect(screen.queryByTestId("proc-top")).toBeNull();
		await wait(10_000);
		expect(polls()).toHaveLength(2);
	});

	it("上一次没返回时不叠加；关闭时中止在途请求", async () => {
		hold = true;
		fireEvent.click(tile("cpu"));
		await wait(10_000);
		expect(polls()).toHaveLength(1);
		fireEvent.keyDown(document, { key: "Escape" });
		expect(polls()[0]?.signal.aborted).toBe(true);
	});

	it("orb 停机时关掉弹层并停止采样，恢复后不会自己弹出来", async () => {
		fireEvent.click(tile("cpu"));
		await wait(0);
		rerender();
		expect(screen.queryByTestId("proc-top")).toBeNull();
		rerender(proc);
		await wait(10_000);
		expect(screen.queryByTestId("proc-top")).toBeNull();
		expect(polls()).toHaveLength(1);
	});

	it("页面不可见时停止，回到前台立即续上", async () => {
		fireEvent.click(tile("cpu"));
		await wait(0);
		foreground = false;
		act(() => notify());
		await wait(10_000);
		expect(polls()).toHaveLength(1);
		foreground = true;
		act(() => notify());
		await wait(0);
		expect(polls()).toHaveLength(2);
	});

	it("显示进程名、PID、占用与归属，不出现命令参数", async () => {
		fireEvent.click(tile("cpu"));
		await wait(0);
		const text = screen.getByTestId("proc-top").textContent ?? "";
		for (const s of [
			"node",
			"PID 1",
			"125%",
			"64.0 MB",
			T("procTop.service", { name: "web" }),
		])
			expect(text).toContain(s);
		expect(document.body.innerHTML).not.toContain("hunter2");
	});

	it("服务与后台任务确认后走既有停止动作；终端与其他进程没有停止入口", async () => {
		const cmd = vi.spyOn(realtime, "cmd").mockResolvedValue({} as never);
		fireEvent.click(tile("cpu"));
		await wait(0);
		for (const pid of [4, 5])
			expect(document.querySelector(`[data-pid="${pid}"] button`)).toBeNull();

		fireEvent.click(
			screen.getByRole("button", { name: T("services.stop", { name: "web" }) }),
		);
		expect(requests.some((r) => r.method === "POST")).toBe(false);
		fireEvent.click(screen.getByRole("button", { name: T("procTop.stop") }));
		await wait(0);
		expect(
			requests
				.filter((r) => r.method === "POST")
				.map((r) => new URL(r.url).pathname),
		).toEqual([`/api/v1/orbs/${ORB}/services/web/stop`]);

		fireEvent.click(
			screen.getByRole("button", { name: T("procTop.stopTask") }),
		);
		fireEvent.click(screen.getByRole("button", { name: T("procTop.stop") }));
		await wait(0);
		expect(cmd.mock.calls).toEqual([
			[TID, { type: "terminal_close", terminalId: "term-2" }],
		]);
	});

	it.each([
		["切到另一个线程", { orbId: "orb-2", threadId: "T-other" }],
		["同一线程换了 orb", { orbId: "orb-2", threadId: TID }],
		["切到共用同一 orb 的线程", { orbId: ORB, threadId: "T-other" }],
	])(
		"选了停止目标还没确认，%s：弹层关掉，重新打开也不带着旧的确认",
		async (_, next) => {
			fireEvent.click(tile("cpu"));
			await wait(0);
			fireEvent.click(
				screen.getByRole("button", {
					name: T("services.stop", { name: "web" }),
				}),
			);
			rerender(next);
			expect(screen.queryByTestId("proc-top")).toBeNull();
			fireEvent.click(tile("cpu"));
			await wait(0);
			expect(
				screen.queryByRole("button", { name: T("procTop.stop") }),
			).toBeNull();
			expect(requests.some((r) => r.method === "POST")).toBe(false);
		},
	);

	it("弹层本身换了 orb：待确认的停止作废，不把旧目标发给新 orb", async () => {
		const client = new QueryClient();
		const ui = (orbId: string) => (
			<QueryClientProvider client={client}>
				<ProcTopPopover
					orbId={orbId}
					threadId={TID}
					sort="cpu"
					align="start"
					onClose={() => {}}
				/>
			</QueryClientProvider>
		);
		const view = render(ui(ORB));
		await wait(0);
		fireEvent.click(
			screen.getByRole("button", { name: T("services.stop", { name: "web" }) }),
		);
		view.rerender(ui("orb-2"));
		await wait(0);
		const confirm = screen.queryByRole("button", { name: T("procTop.stop") });
		if (confirm) fireEvent.click(confirm);
		await wait(0);
		expect(
			requests.filter((r) => r.method === "POST").map((r) => r.url),
		).toEqual([]);
		expect(confirm).toBeNull();
	});

	it("对不上具体任务的后台进程带去任务列表", async () => {
		fireEvent.click(tile("cpu"));
		await wait(0);
		fireEvent.click(
			screen.getByRole("button", { name: T("procTop.viewTasks") }),
		);
		expect(uiStore.getState().dialog).toEqual({
			kind: "report",
			report: "get_jobs",
		});
		expect(screen.queryByTestId("proc-top")).toBeNull();
	});
});
