/**
 * 冷直达 `/assistant/<id>`（M19）：刷新后索引尚未到达，浏览器 WebSocket 的 onopen 先于首条 `index` 处理。
 * 主线身份（`Thread.main`）只在索引里，未到之前不得发出订阅——否则首条 sub 不带 tail，服务端整条回放主线，
 * 之后带 tail 的重订阅也撤不回已发出的条目。
 * `AssistantPage`、`ThreadScreen` 与 `RealtimeClient` 都用真的；转录、输入坞等子件换成桩，WebSocket 换成假的，
 * 服务端按收到的订阅（afterSeq / tail）应答快照与补发。
 */
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { act, render, waitFor } from "@testing-library/react";
import { MemoryRouter, Route, Routes } from "react-router";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { Entry } from "../api/client";
import { threads as fixtureThreads, M9_IDS } from "../mock/fixtures";
import { MockServer } from "../mock/server";
import { realtime } from "../realtime/socket";
import { getThreadStore, indexStore, resetThreadStores } from "../state/stores";
import { AssistantPage } from "./AssistantPage";

vi.mock("../state/terminals", () => ({
	terminalHub: { attach: () => () => {}, onSnapshot: () => {} },
	useTerminals: () => false,
}));
vi.mock("../components/transcript/Transcript", () => ({
	Transcript: () => <div data-testid="transcript" />,
}));
vi.mock("../components/transcript/WorkingFooter", () => ({
	WorkingFooter: () => null,
}));
vi.mock("../components/composer/Composer", () => ({ Composer: () => null }));
vi.mock("../components/composer/DockTray", () => ({
	dockArrived: () => {},
	takeArrival: () => false,
	useDockMorph: () => "idle",
}));
vi.mock("../components/thread/Dialogs", () => ({
	PlanProposalDialog: () => null,
	ThreadDialogs: () => null,
	useSubagentTree: () => ({ nodes: [] }),
}));
vi.mock("../components/thread/EnvBanner", () => ({ EnvBanner: () => null }));
vi.mock("../components/thread/ModeBar", () => ({
	AboveEditorWidgets: () => null,
	BelowEditorWidgets: () => null,
}));
vi.mock("../components/thread/QueueBar", () => ({ QueueBar: () => null }));
vi.mock("../components/thread/UiRequestCard", () => ({
	UiRequestCard: () => null,
}));

type Json = Record<string, unknown>;

class FakeWS {
	static readonly CONNECTING = 0;
	static readonly OPEN = 1;
	static readonly CLOSING = 2;
	static readonly CLOSED = 3;
	static instances: FakeWS[] = [];
	readyState = FakeWS.CONNECTING;
	sent: Json[] = [];
	onopen: (() => void) | null = null;
	onmessage: ((ev: { data: string }) => void) | null = null;
	onclose: (() => void) | null = null;
	constructor() {
		FakeWS.instances.push(this);
	}
	send(data: string) {
		this.sent.push(JSON.parse(data) as Json);
	}
	close() {
		this.readyState = FakeWS.CLOSED;
	}
	accept() {
		this.readyState = FakeWS.OPEN;
		this.onopen?.();
	}
	recv(msg: Json) {
		this.onmessage?.({ data: JSON.stringify(msg) });
	}
}

/** 线程在服务端的条目数（同一版本）。 */
const LAST = 1200;
const entry = (seq: number): Entry => ({
	seq,
	file: "s.jsonl",
	entryId: `e${seq}`,
	type: "message",
	payload: { type: "message", id: `e${seq}` },
});

/**
 * 按发出顺序应答该线程的订阅：快照（afterSeq=0 且带 tail 时开窗）后每批 200 条补发，
 * 与服务端读循环同步、逐条处理订阅一致。
 */
function serve(ws: FakeWS, threadId: string) {
	const thread = fixtureThreads.find((t) => t.id === threadId);
	act(() => {
		for (const m of [...ws.sent]) {
			if (m.type !== "sub" || m.threadId !== threadId) continue;
			const after = Number(m.afterSeq ?? 0);
			const tail = typeof m.tail === "number" ? m.tail : 0;
			const windowStart = after === 0 && tail > 0 ? LAST - tail : 0;
			ws.recv({
				type: "thread.snapshot",
				threadId,
				thread,
				agent: { status: "ready", pendingUi: [], subagents: [], live: [] },
				lastSeq: LAST,
				transcriptRev: 1,
				fullReplay: false,
				...(windowStart > 0 ? { windowStart } : {}),
			});
			for (let a = Math.max(after, windowStart) + 1; a <= LAST; a += 200) {
				const b = Math.min(a + 199, LAST);
				ws.recv({
					type: "entries",
					threadId,
					entries: Array.from({ length: b - a + 1 }, (_, i) => entry(a + i)),
					lastSeq: b,
				});
			}
		}
		realtime.flush();
	});
}

beforeEach(() => {
	FakeWS.instances = [];
	resetThreadStores();
	const server = new MockServer();
	vi.stubGlobal("WebSocket", FakeWS);
	vi.stubGlobal(
		"fetch",
		async (input: RequestInfo | URL, init?: RequestInit) => {
			const req = input instanceof Request ? input : new Request(input, init);
			const path = new URL(req.url, "http://x").pathname;
			if (path === "/api/v1/ws-ticket")
				return Response.json({ ticket: "tk", expiresIn: 30 });
			if (/settings\/(agent|assistant)-identity$/.test(path))
				return Response.json({});
			return (
				(await server.handleFetch(req)) ?? new Response(null, { status: 404 })
			);
		},
	);
	// 冷启动：索引尚未到达
	indexStore.setState({ threads: {}, rev: 0, loaded: false });
});

afterEach(() => {
	realtime.close();
	vi.unstubAllGlobals();
	indexStore.getState().setAll([], 0);
	resetThreadStores();
});

/** 冷直达 `/assistant/<id>`：页面先挂载，再连 WS（AppShell 的 connect effect 在子树之后）；onopen 之后才到首条 index。 */
async function coldOpen(threadId: string): Promise<FakeWS> {
	const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
	render(
		<QueryClientProvider client={qc}>
			<MemoryRouter initialEntries={[`/assistant/${threadId}`]}>
				<Routes>
					<Route path="/assistant/:threadId" element={<AssistantPage />} />
				</Routes>
			</MemoryRouter>
		</QueryClientProvider>,
	);
	realtime.connect();
	await waitFor(() => expect(FakeWS.instances.length).toBe(1));
	const ws = FakeWS.instances[0] as FakeWS;
	act(() => ws.accept());
	act(() =>
		ws.recv({
			type: "index",
			rev: 1,
			threads: fixtureThreads.filter((t) => !t.archivedAt),
		}),
	);
	return ws;
}

const subsOf = (ws: FakeWS, threadId: string) =>
	ws.sent.filter(
		(m) => (m.type === "sub" || m.type === "unsub") && m.threadId === threadId,
	);

describe("AssistantPage 冷直达（M19 尾部订阅）", () => {
	it("主线：索引到达前不订阅，首条 sub 即带 tail=600，首屏只有尾窗", async () => {
		const MAIN = M9_IDS.main;
		expect(fixtureThreads.find((t) => t.id === MAIN)?.main).toBe(true);
		const ws = await coldOpen(MAIN);
		await waitFor(() => expect(subsOf(ws, MAIN).length).toBeGreaterThan(0));
		serve(ws, MAIN);

		expect(subsOf(ws, MAIN)).toEqual([
			{ type: "sub", threadId: MAIN, afterSeq: 0, tail: 600 },
		]);
		const st = getThreadStore(MAIN).getState();
		expect(st.entries.length).toBe(600);
		expect(st.entries[0]?.seq).toBe(601);
		expect(st.windowStart).toBe(600);
	});

	it("普通助手对话：索引到达后订阅不带 tail，整条补发", async () => {
		const ID = M9_IDS.assistant;
		const ws = await coldOpen(ID);
		await waitFor(() => expect(subsOf(ws, ID).length).toBeGreaterThan(0));
		serve(ws, ID);

		expect(subsOf(ws, ID)).toEqual([
			{ type: "sub", threadId: ID, afterSeq: 0 },
		]);
		const st = getThreadStore(ID).getState();
		expect(st.entries.length).toBe(LAST);
		expect(st.windowStart).toBe(0);
	});
});
