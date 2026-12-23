/**
 * 从侧栏、列表、转录卡片、页头里打开的弹窗：打开它的那一处随断点换掉、清空或收起之后，弹窗与写到一半的内容仍在；
 * 从页面里打开的随换页关掉。
 */
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { act, fireEvent, render, screen } from "@testing-library/react";
import { type ReactNode, useState } from "react";
import { MemoryRouter, type NavigateFunction, useNavigate } from "react-router";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { AttentionUpcoming } from "../../lib/attention";
import { threads as fixtureThreads, M9_IDS } from "../../mock/fixtures";
import { MockServer } from "../../mock/server";
import { shellDialogStore } from "../../state/shell-dialog";
import { indexStore } from "../../state/stores";
import { UpcomingList } from "../attention/UpcomingList";
import { CompactThreadHeader } from "../thread/CompactThreadHeader";
import { ThreadHeader } from "../thread/ThreadHeader";
import type { BubbleLive } from "../transcript/bubble-rows";
import { LiveCard, LiveLatestContext } from "../transcript/LiveCard";
import { AssistantPane } from "./AssistantPane";
import { ShellDialogs } from "./ShellDialogs";
import { ThreadsPane } from "./ThreadsPane";

const LONG = "写了很久、还没有保存的内容。";

let swap: () => void;
let navigate: NavigateFunction;
/** 先显示 `before`，`swap()` 后换成 `after`：断点变了、列表空了 */
function Swap({ before, after }: { before: ReactNode; after: ReactNode }) {
	const [on, setOn] = useState(false);
	swap = () => act(() => setOn(true));
	navigate = useNavigate();
	return (
		<>
			{on ? after : before}
			<ShellDialogs />
		</>
	);
}

function mount(before: ReactNode, after: ReactNode = null) {
	const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
	render(
		<QueryClientProvider client={qc}>
			<MemoryRouter initialEntries={["/inbox"]}>
				<Swap before={before} after={after} />
			</MemoryRouter>
		</QueryClientProvider>,
	);
	return qc;
}

beforeEach(() => {
	const server = new MockServer();
	vi.stubGlobal("fetch", async (input: RequestInfo, init?: RequestInit) => {
		const req = input instanceof Request ? input : new Request(input, init);
		return (
			(await server.handleFetch(req)) ?? new Response(null, { status: 404 })
		);
	});
	indexStore.getState().setAll(
		fixtureThreads.filter((t) => !t.archivedAt),
		1,
	);
});
afterEach(() => {
	vi.unstubAllGlobals();
	indexStore.getState().setAll([], 0);
	shellDialogStore.setState({ dialog: null });
});

const write = async (name: RegExp) => {
	const box = await screen.findByRole("textbox", { name });
	fireEvent.change(box, { target: { value: LONG } });
};
const kept = (name: RegExp) =>
	expect(screen.getByRole("textbox", { name })).toHaveValue(LONG);
const PROMPT = /^提示词/;

const SCHEDULE: AttentionUpcoming = {
	kind: "schedule",
	botId: "bot_primary",
	id: M9_IDS.projectSchedule,
	name: "nightly",
	nextRunAt: Date.now() + 60_000,
};
const openUpcoming = () => {
	fireEvent.click(screen.getByRole("button", { name: /nightly/ }));
	return write(PROMPT);
};

describe("ShellDialogs", () => {
	it("侧栏新建空间：窗口缩窄、侧栏收走后内容还在", async () => {
		mount(<ThreadsPane />);
		fireEvent.click(screen.getByRole("button", { name: "新建空间" }));
		await write(/^目标/);
		swap();
		kept(/^目标/);
	});

	it("侧栏新建房间：同样留着", async () => {
		mount(<AssistantPane />);
		fireEvent.click(await screen.findByRole("button", { name: "新建房间" }));
		await write(/^房间名/);
		swap();
		kept(/^房间名/);
	});

	it("「接下来」里唯一的提醒到点、整节消失后，正在改的定时还在", async () => {
		const list = (items: AttentionUpcoming[]) => (
			<UpcomingList items={items} now={Date.now()} />
		);
		mount(list([SCHEDULE]));
		await openUpcoming();
		swap();
		expect(screen.queryByRole("button", { name: /nightly/ })).toBeNull();
		kept(PROMPT);
	});

	it("主线实况卡收起后，从卡里打开的定时还在", async () => {
		const row: BubbleLive = {
			kind: "live",
			key: "k",
			seq: 1,
			src: "e",
			threads: [],
			spawning: 0,
			schedules: [{ id: M9_IDS.projectSchedule, name: "nightly" }],
			scheduling: 0,
		};
		mount(
			<LiveLatestContext.Provider
				value={new Map([[M9_IDS.projectSchedule, "k"]])}
			>
				<LiveCard row={row} />
			</LiveLatestContext.Provider>,
		);
		fireEvent.click(await screen.findByRole("button", { name: /nightly/ }));
		await write(PROMPT);
		swap();
		kept(PROMPT);
	});

	it("线程页头随断点换成手机的，正在填的定时还在", async () => {
		mount(
			<ThreadHeader threadId={M9_IDS.spaceIdle} sidebarToggle={false} />,
			<CompactThreadHeader threadId={M9_IDS.spaceIdle} veil={0} />,
		);
		fireEvent.click(screen.getByRole("button", { name: "更多操作" }));
		fireEvent.click(await screen.findByRole("menuitem", { name: /^定时/ }));
		await write(PROMPT);
		swap();
		kept(PROMPT);
	});

	it("换到别的页面：从页面里打开的关掉", async () => {
		mount(<UpcomingList items={[SCHEDULE]} now={Date.now()} />);
		await openUpcoming();
		act(() => void navigate("/projects"));
		expect(screen.queryByRole("dialog")).toBeNull();
	});
});
