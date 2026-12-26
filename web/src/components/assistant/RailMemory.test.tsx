/**
 * Bot 右侧栏的「记忆」：走 mock 服务端（与 orynd 同格式）。覆盖停用后离开列表并计入「已停用」、忘掉先确认再按来源遗忘、
 * 编辑失败保留输入、待确认的记住 / 不要记、只有专职 Bot 有日志、没打开时给去设置的动作。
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
import { type ReactNode, useState } from "react";
import { MemoryRouter } from "react-router";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import i18n from "../../i18n";
import { settleConfirm } from "../../lib/confirm";
import { M44_IDS } from "../../mock/fixtures";
import { MockServer } from "../../mock/server";
import { clearKeptDrafts } from "../../state/kept-drafts";
import { MemoryLayer, type MemoryRef, RailMemory } from "./RailMemory";

const T = (k: string, o?: Record<string, unknown>): string =>
	String(i18n.t(k as "common.copy", { ...o }));
const M = (k: string, o?: Record<string, unknown>) => T(`rail.memory.${k}`, o);

const PRIMARY = "bot_primary";
const API = "/api/v1/owner-memory";

let server: MockServer;
let writes: string[];
/** 返回非空时用它代替服务端的应答 */
let intercept: (
	method: string,
	path: string,
) => Response | Promise<Response> | null;

beforeEach(() => {
	server = new MockServer();
	writes = [];
	intercept = () => null;
	vi.stubGlobal("fetch", async (input: Request) => {
		const { pathname } = new URL(input.url);
		if (input.method !== "GET") writes.push(`${input.method} ${pathname}`);
		return (
			(await intercept(input.method, pathname)) ??
			(await server.handleFetch(input)) ??
			new Response(null, { status: 404 })
		);
	});
});

afterEach(() => {
	cleanup();
	clearKeptDrafts();
	vi.unstubAllGlobals();
});

function Harness({ botId }: { botId: string }): ReactNode {
	const [open, setOpen] = useState<MemoryRef | null>(null);
	return (
		<>
			<RailMemory botId={botId} onOpen={setOpen} />
			{open && <MemoryLayer item={open} onBack={() => setOpen(null)} />}
		</>
	);
}

function mount(botId = PRIMARY) {
	const qc = new QueryClient({ defaultOptions: { queries: { retry: false } } });
	return render(
		<QueryClientProvider client={qc}>
			<MemoryRouter>
				<Harness botId={botId} />
			</MemoryRouter>
		</QueryClientProvider>,
	);
}

const press = (root: HTMLElement, name: string) =>
	fireEvent.click(within(root).getByRole("button", { name }));

/** 点开列表里的一条，返回那一层。 */
async function openRow(text: string): Promise<HTMLElement> {
	const list = await screen.findByTestId("rail-memory-list");
	fireEvent.click(await within(list).findByText(text));
	return screen.getByTestId("rail-memory-layer");
}

const WEEKEND = "主人周末会集中处理 Oryn 的大改动。";
const BUN = "Oryn 前端项目用 bun，不用 npm。";
const BIRTHDAY = "主人的生日是 3 月 14 日。";

describe("RailMemory", () => {
	it("停用后离开列表、计入已停用，恢复后回来", async () => {
		mount();
		const layer = await openRow(WEEKEND);
		press(layer, M("disable"));
		await waitFor(() =>
			expect(screen.queryByTestId("rail-memory-layer")).toBeNull(),
		);
		await waitFor(() => expect(screen.queryByText(WEEKEND)).toBeNull());
		// 夹具里原本有一条停用的
		fireEvent.click(await screen.findByText(M("off", { n: "2" })));
		const row = screen.getByText(WEEKEND).closest<HTMLElement>("[data-memory]");
		press(row as HTMLElement, M("restore"));
		await waitFor(() => expect(screen.queryByText(WEEKEND)).toBeNull());
		fireEvent.click(screen.getByText(M("offBack")));
		expect(await screen.findByText(WEEKEND)).toBeInTheDocument();
	});

	it("忘掉自动整理的一条：先写明整个来源都会忘掉，确认后按来源遗忘", async () => {
		mount();
		const layer = await openRow(WEEKEND);
		press(layer, M("forget"));
		expect(writes).toEqual([]);
		const confirm = within(layer).getByRole("alertdialog");
		expect(confirm).toHaveTextContent(/全部忘掉，无法恢复|forgotten for good/);
		press(confirm, M("forget"));
		await waitFor(() =>
			expect(screen.queryByTestId("rail-memory-layer")).toBeNull(),
		);
		expect(writes).toHaveLength(1);
		expect(writes[0]).toMatch(new RegExp(`^DELETE ${API}/sources/`));
		await waitFor(() => expect(screen.queryByText(WEEKEND)).toBeNull());
	});

	it("忘掉明确记忆只删这一条；取消则什么都不做", async () => {
		mount();
		const layer = await openRow(BUN);
		press(layer, M("forget"));
		press(layer, T("common.cancel"));
		expect(within(layer).queryByRole("alertdialog")).toBeNull();
		expect(writes).toEqual([]);
		press(layer, M("forget"));
		press(within(layer).getByRole("alertdialog"), M("forget"));
		await waitFor(() =>
			expect(writes).toEqual([`DELETE ${API}/explicit/ome_02`]),
		);
	});

	it("编辑失败写出原因、留着输入，再存一次就好", async () => {
		mount();
		const layer = await openRow(BUN);
		press(layer, T("common.edit"));
		const box = within(layer).getByLabelText(M("text"));
		fireEvent.change(box, { target: { value: "一律用 bun。" } });
		intercept = (method) =>
			method === "PATCH"
				? Response.json(
						{ code: "memory_upstream", message: "x" },
						{ status: 502 },
					)
				: null;
		press(layer, T("common.save"));
		expect(await within(layer).findByRole("alert")).toHaveTextContent(
			T("memoryPage.errors.memory_upstream.why"),
		);
		expect(within(layer).getByLabelText(M("text"))).toHaveValue("一律用 bun。");
		intercept = () => null;
		press(layer, T("common.save"));
		await waitFor(() =>
			expect(within(layer).queryByLabelText(M("text"))).toBeNull(),
		);
		expect(within(layer).getByText("一律用 bun。")).toBeInTheDocument();
	});

	it("自动整理的不能编辑，归纳出来的也不能单独停用", async () => {
		mount();
		let layer = await openRow(WEEKEND);
		expect(
			within(layer).queryByRole("button", { name: T("common.edit") }),
		).toBeNull();
		press(layer, M("back"));
		layer = await openRow("主人倾向于小步提交，每步都跑完检查再继续。");
		expect(
			within(layer).queryByRole("button", { name: M("disable") }),
		).toBeNull();
		expect(
			within(layer).getByRole("button", { name: M("forget") }),
		).toBeInTheDocument();
	});

	it("待确认的点「记住」后成为明确记忆", async () => {
		mount();
		const card = (await screen.findByText(BIRTHDAY)).closest<HTMLElement>(
			"[data-pending]",
		);
		press(card as HTMLElement, M("keep"));
		const list = await screen.findByTestId("rail-memory-list");
		expect(await within(list).findByText(BIRTHDAY)).toBeInTheDocument();
		expect(writes).toEqual([`POST ${API}/explicit/ome_01/approve`]);
	});

	it("待确认的点「不要记」后消失", async () => {
		mount();
		const card = (await screen.findByText(BIRTHDAY)).closest<HTMLElement>(
			"[data-pending]",
		);
		press(card as HTMLElement, M("drop"));
		await waitFor(() => expect(screen.queryByText(BIRTHDAY)).toBeNull());
		expect(writes).toEqual([`DELETE ${API}/explicit/ome_01`]);
	});

	it("「记住」还没有结果时点开详情，两边都不能再提交；成功后立即按已生效处理", async () => {
		let answer: () => void = () => undefined;
		let approved = false;
		intercept = (method, path) => {
			if (path.endsWith("/approve"))
				return new Promise<Response>((resolve) => {
					answer = () => {
						approved = true;
						resolve(
							Response.json({
								id: "ome_01",
								content: BIRTHDAY,
								status: "active",
								createdAt: 1,
								updatedAt: 2,
							}),
						);
					};
				});
			// 之后的重取一直不回来
			return approved && method === "GET" && path === `${API}/explicit`
				? new Promise<Response>(() => undefined)
				: null;
		};
		mount();
		const text = await screen.findByText(BIRTHDAY);
		press(
			text.closest<HTMLElement>("[data-pending]") as HTMLElement,
			M("keep"),
		);
		fireEvent.click(text);
		const layer = screen.getByTestId("rail-memory-layer");
		const drop = await within(layer).findByRole("button", { name: M("drop") });
		await waitFor(() => expect(drop).toBeDisabled());
		fireEvent.click(drop);
		expect(writes).toEqual([`POST ${API}/explicit/ome_01/approve`]);

		answer();
		const forget = await within(layer).findByRole("button", {
			name: M("forget"),
		});
		expect(within(layer).queryByRole("button", { name: M("drop") })).toBeNull();
		fireEvent.click(forget);
		expect(within(layer).getByRole("alertdialog")).toBeInTheDocument();
		expect(writes).toHaveLength(1);
	});

	it("「不要记」还没有结果时点开详情，删掉后这一层自己关上", async () => {
		let answer: () => void = () => undefined;
		intercept = (method, path) =>
			method === "DELETE"
				? new Promise<Response>((resolve) => {
						answer = () =>
							void server
								.handleFetch(new Request(`http://x${path}`, { method }))
								.then((r) => resolve(r as Response));
					})
				: null;
		mount();
		const text = await screen.findByText(BIRTHDAY);
		press(
			text.closest<HTMLElement>("[data-pending]") as HTMLElement,
			M("drop"),
		);
		fireEvent.click(text);
		const keep = within(screen.getByTestId("rail-memory-layer")).getByRole(
			"button",
			{ name: M("keep") },
		);
		await waitFor(() => expect(keep).toBeDisabled());
		answer();
		await waitFor(() =>
			expect(screen.queryByTestId("rail-memory-layer")).toBeNull(),
		);
		expect(writes).toEqual([`DELETE ${API}/explicit/ome_01`]);
	});

	it("新记忆写到一半离开再回来还在，存好后不再留着", async () => {
		intercept = (method, path) =>
			method === "GET" && /\/(explicit|facts)$/.test(path)
				? Response.json({ items: [], hasMore: false })
				: null;
		const first = mount();
		fireEvent.click(await screen.findByRole("button", { name: M("add") }));
		fireEvent.change(screen.getByLabelText(M("text")), {
			target: { value: "喜欢先看结论" },
		});
		first.unmount();

		const second = mount();
		expect(await screen.findByLabelText(M("text"))).toHaveValue("喜欢先看结论");
		fireEvent.click(screen.getByRole("button", { name: T("common.save") }));
		await waitFor(() => expect(screen.queryByLabelText(M("text"))).toBeNull());
		second.unmount();

		mount();
		expect(
			await screen.findByRole("button", { name: M("add") }),
		).toBeInTheDocument();
		expect(screen.queryByLabelText(M("text"))).toBeNull();
	});

	it("改到一半离开再点开还在；点返回先问，放弃后是原文", async () => {
		const first = mount();
		let layer = await openRow(BUN);
		press(layer, T("common.edit"));
		fireEvent.change(within(layer).getByLabelText(M("text")), {
			target: { value: "一律用 bun。" },
		});
		first.unmount();

		mount();
		layer = await openRow(BUN);
		expect(within(layer).getByLabelText(M("text"))).toHaveValue("一律用 bun。");
		press(layer, M("back"));
		await act(async () => settleConfirm(false));
		expect(within(layer).getByLabelText(M("text"))).toHaveValue("一律用 bun。");
		press(layer, M("back"));
		await act(async () => settleConfirm(true));
		expect(screen.queryByTestId("rail-memory-layer")).toBeNull();
		layer = await openRow(BUN);
		expect(within(layer).queryByLabelText(M("text"))).toBeNull();
		expect(within(layer).getByText(BUN)).toBeInTheDocument();
	});

	it("搜索只留提到的，没有时可以清除", async () => {
		mount();
		await openRow(WEEKEND);
		press(screen.getByTestId("rail-memory-layer"), M("back"));
		const box = screen.getByRole("searchbox", { name: M("search") });
		fireEvent.change(box, { target: { value: "没有这个词" } });
		expect(
			await screen.findByText(M("noHits", { q: "没有这个词" })),
		).toBeInTheDocument();
		fireEvent.click(screen.getByRole("button", { name: M("clear") }));
		expect(await screen.findByText(WEEKEND)).toBeInTheDocument();
	});

	it("一条都没有时就地添加，失败留着输入", async () => {
		intercept = (method, path) =>
			method === "GET" && /\/(explicit|facts)$/.test(path)
				? Response.json({ items: [], hasMore: false })
				: method === "POST"
					? Response.json(
							{ code: "memory_upstream", message: "x" },
							{ status: 502 },
						)
					: null;
		mount();
		fireEvent.click(await screen.findByRole("button", { name: M("add") }));
		const box = screen.getByLabelText(M("text"));
		fireEvent.change(box, { target: { value: "喜欢先看结论" } });
		fireEvent.click(screen.getByRole("button", { name: T("common.save") }));
		expect(await screen.findByRole("alert")).toBeInTheDocument();
		expect(box).toHaveValue("喜欢先看结论");
		expect(writes).toEqual([`POST ${API}/explicit`]);
	});

	it("专职 Bot 有日志，可以确认后删除；主 Bot 没有", async () => {
		const primary = mount();
		await screen.findByTestId("rail-memory-list");
		expect(screen.queryByRole("button", { name: M("log") })).toBeNull();
		primary.unmount();

		mount(M44_IDS.researcher);
		fireEvent.click(await screen.findByRole("button", { name: M("log") }));
		const list = await screen.findByTestId("rail-memory-journal");
		const rows = list.querySelectorAll<HTMLElement>("[data-memory]");
		const id = rows[0]?.dataset.memory ?? "";
		fireEvent.click(rows[0] as HTMLElement);
		const layer = screen.getByTestId("rail-memory-layer");
		press(layer, T("common.delete"));
		expect(writes).toEqual([]);
		press(within(layer).getByRole("alertdialog"), T("common.delete"));
		await waitFor(() =>
			expect(list.querySelector(`[data-memory="${id}"]`)).toBeNull(),
		);
		expect(writes).toHaveLength(1);
		expect(decodeURIComponent(writes[0] ?? "")).toBe(
			`DELETE /api/v1/bots/${M44_IDS.researcher}/journal/${id}`,
		);
	});

	it("记忆没打开：一句话加去设置，不读记忆", async () => {
		intercept = (_, path) =>
			path === `${API}/settings`
				? Response.json({ enabled: false, available: true, ownerNames: [] })
				: null;
		mount();
		const blocked = await screen.findByTestId("rail-memory-blocked");
		expect(blocked).toHaveTextContent(M("disabled"));
		expect(
			within(blocked).getByRole("button", { name: M("settings") }),
		).toBeInTheDocument();
		expect(screen.queryByTestId("rail-memory-list")).toBeNull();
	});
});
