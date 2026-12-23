/**
 * 事项对话框里写到一半的内容：开合记在地址里，后退先确认；别处（Bot、另一台设备）同时改了这件事项时，
 * 只写回主人改过的字段，两边都改了同一字段先问主人。用浏览器历史，才有真的后退事件。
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
import { BrowserRouter, useLocation } from "react-router";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { invalidateWorkItems, type WorkItem } from "../../api/workitem-queries";
import { confirmStore } from "../../lib/confirm";
import { MockServer } from "../../mock/server";
import { M49_ITEM_IDS } from "../../mock/workitems";
import { answerConfirm } from "../../test/confirm";
import { LeaveGuard } from "../layout/LeaveGuard";
import { useItemParam, WorkItemHost, WorkItemLink } from "./item-link";
import { WorkItemDialog } from "./WorkItemDialog";

const N = M49_ITEM_IDS.nightly;
const LONG = "这段说明写了很久，还没有保存。";

let server: MockServer;
let qc: QueryClient;
/** 拦住下一次改事项的请求：先到服务端，应答由返回的函数放行或丢掉 */
let holdPatch: ((lost: boolean) => void) | null;
let holding: Promise<boolean> | null;

const call = async (method: string, body?: unknown): Promise<WorkItem> => {
	const res = await server.handleFetch(
		new Request(`http://x/api/v1/work-items/${N}`, {
			method,
			...(body ? { body: JSON.stringify(body) } : {}),
		}),
	);
	return (await (res as Response).json()) as WorkItem;
};
const stored = () => call("GET");
/** 别处改了事项，推送让本页重取 */
const editElsewhere = async (body: Record<string, unknown>) => {
	const { version } = await stored();
	await call("PATCH", { expectedVersion: version, ...body });
	await act(async () => invalidateWorkItems(qc, null));
};

beforeEach(() => {
	server = new MockServer();
	holdPatch = null;
	holding = null;
	vi.stubGlobal("fetch", async (input: RequestInfo, init?: RequestInit) => {
		const req = input instanceof Request ? input : new Request(input, init);
		const held = req.method === "PATCH" ? holding : null;
		const res = await server.handleFetch(req);
		if (held && (await held)) throw new TypeError("Failed to fetch");
		return res ?? new Response(null, { status: 404 });
	});
});
afterEach(() => {
	vi.unstubAllGlobals();
	confirmStore.getState().pending?.resolve(false);
});

const hold = () => {
	holding = new Promise((resolve) => {
		holdPatch = resolve;
	});
};

function Host() {
	const { item, close } = useItemParam();
	const l = useLocation();
	return (
		<WorkItemHost>
			<WorkItemLink n={N}>打开</WorkItemLink>
			<WorkItemLink n={M49_ITEM_IDS.release}>另一件</WorkItemLink>
			<span data-testid="where">{l.pathname + l.search}</span>
			{item && <WorkItemDialog key={item} itemRef={item} onClose={close} />}
		</WorkItemHost>
	);
}

const PAGE = "/assistant/b/bot_primary";
const where = () => screen.getByTestId("where").textContent;
const asked = () => confirmStore.getState().pending !== null;
const back = () => act(() => window.history.back());
/** 历史回退是异步的 */
const settle = () => act(() => new Promise((r) => setTimeout(r, 50)));
const field = (name: string) => screen.getByRole("textbox", { name });
const type = (name: string, value: string) =>
	fireEvent.change(field(name), { target: { value } });
const save = () =>
	fireEvent.click(screen.getByRole("button", { name: "保存" }));

function mount(path = PAGE) {
	window.history.pushState(null, "", "/before");
	window.history.pushState(null, "", path);
	qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
	render(
		<QueryClientProvider client={qc}>
			<BrowserRouter>
				<LeaveGuard>
					<Host />
				</LeaveGuard>
			</BrowserRouter>
		</QueryClientProvider>,
	);
}
async function edit() {
	const dialog = await screen.findByTestId("work-item-dialog");
	fireEvent.click(within(dialog).getByRole("button", { name: "编辑" }));
}
async function openAndEdit() {
	mount();
	fireEvent.click(screen.getByText("打开"));
	await edit();
}

describe("事项对话框：写到一半时后退", () => {
	it("先确认；取消后弹窗、内容与地址都在，再退一次仍会问；确认后只关掉弹窗", async () => {
		await openAndEdit();
		type("说明", LONG);
		await settle();
		for (let i = 0; i < 2; i++) {
			back();
			await answerConfirm(false);
			await settle();
			expect(where()).toBe(`${PAGE}?item=${N}`);
			expect(field("说明")).toHaveValue(LONG);
		}
		back();
		await answerConfirm(true);
		await waitFor(() => expect(where()).toBe(PAGE));
		expect(screen.queryByTestId("work-item-dialog")).toBeNull();
		await settle();
		expect(where()).toBe(PAGE);
		expect(asked()).toBe(false);
		back();
		await waitFor(() => expect(where()).toBe("/before"));
	});

	it("关掉之后再打开、再写：后退照样先问", async () => {
		await openAndEdit();
		type("说明", LONG);
		await settle();
		back();
		await answerConfirm(true);
		await waitFor(() => expect(where()).toBe(PAGE));
		fireEvent.click(screen.getByText("打开"));
		await edit();
		type("说明", LONG);
		await settle();
		back();
		await answerConfirm(false);
		await settle();
		expect(where()).toBe(`${PAGE}?item=${N}`);
		expect(field("说明")).toHaveValue(LONG);
	});

	it("用 Esc 关：只问一次，回到打开前的那一页", async () => {
		await openAndEdit();
		type("说明", LONG);
		await settle();
		fireEvent.keyDown(window, { key: "Escape" });
		await answerConfirm(true);
		await waitFor(() => expect(where()).toBe(PAGE));
		await settle();
		expect(asked()).toBe(false);
		back();
		await waitFor(() => expect(where()).toBe("/before"));
	});

	it("改回原样：后退不问，只关掉弹窗", async () => {
		await openAndEdit();
		const before = (field("说明") as HTMLTextAreaElement).value;
		type("说明", LONG);
		await settle();
		type("说明", before);
		back();
		await waitFor(() => expect(where()).toBe(PAGE));
		await settle();
		expect(where()).toBe(PAGE);
		expect(asked()).toBe(false);
	});

	it("直接按地址打开的：Esc 确认后去掉参数，之后后退不会再打开它", async () => {
		mount(`${PAGE}?item=${N}`);
		await edit();
		type("说明", LONG);
		await settle();
		fireEvent.keyDown(window, { key: "Escape" });
		await answerConfirm(true);
		await waitFor(() => expect(where()).toBe(PAGE));
		await settle();
		expect(asked()).toBe(false);
		back();
		await waitFor(() => expect(where()).toBe("/before"));
	});

	it("换到另一件事项也先问", async () => {
		await openAndEdit();
		type("说明", LONG);
		fireEvent.click(screen.getByText("另一件"));
		await answerConfirm(false);
		expect(where()).toBe(`${PAGE}?item=${N}`);
		expect(field("说明")).toHaveValue(LONG);
	});
});

describe("事项对话框：编辑时别处也在改", () => {
	it("只写回主人改过的字段；没动过的跟着最新的显示", async () => {
		await openAndEdit();
		type("说明", LONG);
		await editElsewhere({ doneMeans: "连续三晚全绿" });
		await waitFor(() =>
			expect(field("怎样算完成")).toHaveValue("连续三晚全绿"),
		);
		expect(field("说明")).toHaveValue(LONG);
		save();
		await waitFor(async () => expect((await stored()).description).toBe(LONG));
		expect((await stored()).doneMeans).toBe("连续三晚全绿");
	});

	it("保存时才发现别处刚改过：主人的字还在，重取后再存只写回改过的字段", async () => {
		await openAndEdit();
		type("说明", LONG);
		const { version } = await stored();
		await call("PATCH", {
			expectedVersion: version,
			doneMeans: "连续三晚全绿",
		});
		save();
		fireEvent.click(await screen.findByTestId("work-item-refresh"));
		await waitFor(() =>
			expect(field("怎样算完成")).toHaveValue("连续三晚全绿"),
		);
		expect(field("说明")).toHaveValue(LONG);
		save();
		await waitFor(async () => expect((await stored()).description).toBe(LONG));
		expect((await stored()).doneMeans).toBe("连续三晚全绿");
	});

	it("两边都改了同一字段：不能直接保存；选用我写的才覆盖", async () => {
		await openAndEdit();
		type("说明", LONG);
		await editElsewhere({ description: "Bot 写的说明" });
		const conflict = await screen.findByTestId("work-item-conflict");
		expect(conflict).toHaveTextContent("Bot 写的说明");
		expect(field("说明")).toHaveValue(LONG);
		expect(screen.getByRole("button", { name: "保存" })).toBeDisabled();
		expect((await stored()).description).toBe("Bot 写的说明");
		fireEvent.click(within(conflict).getByRole("button", { name: "用我写的" }));
		save();
		await waitFor(async () => expect((await stored()).description).toBe(LONG));
	});

	it("两边都改了同一字段：选用最新的就换成它", async () => {
		await openAndEdit();
		type("说明", LONG);
		await editElsewhere({ description: "Bot 写的说明" });
		const conflict = await screen.findByTestId("work-item-conflict");
		fireEvent.click(within(conflict).getByRole("button", { name: "用最新的" }));
		expect(field("说明")).toHaveValue("Bot 写的说明");
		expect(screen.queryByTestId("work-item-conflict")).toBeNull();
	});

	it("保存途中接着写：存下的是前一份，后写的留着，不算和自己冲突", async () => {
		await openAndEdit();
		type("说明", LONG);
		hold();
		save();
		type("说明", `${LONG}又写了一段。`);
		await act(async () => holdPatch?.(false));
		await waitFor(async () => expect((await stored()).description).toBe(LONG));
		holding = null;
		await waitFor(() =>
			expect(screen.getByRole("button", { name: "保存" })).toBeEnabled(),
		);
		expect(field("说明")).toHaveValue(`${LONG}又写了一段。`);
		expect(screen.queryByTestId("work-item-conflict")).toBeNull();
	});

	it("已经存下、应答丢了：重取后不当成别处的改动，后写的留着", async () => {
		await openAndEdit();
		type("说明", LONG);
		hold();
		save();
		type("说明", `${LONG}又写了一段。`);
		await act(async () => holdPatch?.(true));
		holding = null;
		await act(async () => invalidateWorkItems(qc, null));
		await waitFor(() =>
			expect(screen.getByRole("button", { name: "保存" })).toBeEnabled(),
		);
		await settle();
		expect(field("说明")).toHaveValue(`${LONG}又写了一段。`);
		expect(screen.queryByTestId("work-item-conflict")).toBeNull();
	});
});
