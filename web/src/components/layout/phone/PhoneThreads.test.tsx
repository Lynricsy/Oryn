/** 手机侧栏的块：开着时露出来的行不收回；没推送的收着也看得见；等你的写在等什么。 */
import { act, cleanup, render, screen } from "@testing-library/react";
import { MemoryRouter } from "react-router";
import { afterEach, beforeEach, expect, it } from "vitest";
import type { Thread } from "../../../api/client";
import "../../../i18n";
import { indexStore } from "../../../state/stores";
import { uiStore } from "../../../state/ui";
import { queryWrapper } from "../../../test/query";
import { PhoneThreadsPane } from "./PhoneThreads";

const th = (id: string, p: Partial<Thread> = {}): Thread => ({
	id,
	title: id,
	titleSource: "auto",
	state: "idle",
	stateChangedAt: Date.now() - 60_000,
	pinned: false,
	labels: [],
	unread: false,
	createdAt: Date.now(),
	updatedAt: Date.now(),
	lastMessageAt: Date.now(),
	...p,
});
const held = {
	workState: {
		state: "unpushed" as const,
		unpushed: 2,
		uncommitted: 0,
		sampledAt: 0,
	},
};
const put = (...list: Thread[]) =>
	act(() =>
		indexStore.setState((s) => ({
			threads: {
				...s.threads,
				...Object.fromEntries(list.map((t) => [t.id, t])),
			},
		})),
	);
const side = (open: boolean) => act(() => uiStore.getState().setSidebar(open));
/** 块里露在外面的线程，按顺序 */
const rows = () =>
	[...document.querySelectorAll<HTMLElement>("[data-block] [data-row]")]
		.filter((el) => !el.closest("[inert]"))
		.map((el) => el.dataset.row);

beforeEach(() => {
	window.innerWidth = 390;
	indexStore.setState({ threads: {} });
	uiStore.setState({ openBlocks: {}, expandedSections: {} });
});
afterEach(() => {
	side(false);
	cleanup();
});
const show = () =>
	render(
		<MemoryRouter>
			<PhoneThreadsPane />
		</MemoryRouter>,
		{ wrapper: queryWrapper() },
	);

it("正在翻的列表里有一条开始跑：别的几条不收走；下次打开才重排", () => {
	put(th("a"), th("b"), th("c"));
	show();
	act(() => uiStore.getState().setBlock("project:", true));
	side(true);
	expect(rows()).toHaveLength(3);
	put(th("a", { state: "working" }));
	expect(rows()).toHaveLength(3);
	side(false);
	side(true);
	expect(rows()).toEqual(["a"]);
	expect(screen.getByText("其余 2 条")).toBeTruthy();
});

it("在跑的做完、看过了：侧栏开着时留在原处，块也不合上", () => {
	put(th("a", { state: "working" }), th("b"), th("c"));
	show();
	side(true);
	expect(rows()).toEqual(["a"]);
	put(th("a"));
	expect(rows()).toEqual(["a"]);
	// 轮到问你：上面列出来，原处的也不抽走
	put(th("a", { state: "awaiting_input" }));
	expect(rows()).toEqual(["a"]);
	put(th("a"));
	side(false);
	side(true);
	expect(rows()).toEqual([]);
});

it("「其余」点开着时，里面开始跑的一条不往上搬", () => {
	put(th("a", { state: "working" }), th("b"), th("c"), th("d"));
	show();
	side(true);
	act(() => screen.getByText("其余 3 条").click());
	const before = rows();
	expect(before).toHaveLength(4);
	put(th(before[2] as string, { state: "working" }));
	expect(rows()).toEqual(before);
});

it("「其余」点开过，里面一条开始跑：关侧栏再开，它排最前，其余的能点开也能收回去", () => {
	put(th("a", { state: "working" }), th("b"), th("c"), th("d"));
	show();
	side(true);
	act(() => screen.getByText("其余 3 条").click());
	const runs = rows().at(-1) as string;
	put(th("a"), th(runs, { state: "working" }));
	side(false);
	side(true);
	expect(rows()).toEqual([runs]);
	act(() => screen.getByText("其余 3 条").click());
	expect(rows()).toHaveLength(4);
	expect(rows()[0]).toBe(runs);
	act(() => screen.getByText("收起").click());
	expect(rows()[0]).toBe(runs);
	expect(screen.getByText("其余 3 条")).toBeTruthy();
});

it("「其余」点开过，再打开时都停了：整块照常全列出来", () => {
	put(th("a", { state: "working" }), th("b"), th("c"));
	show();
	act(() => uiStore.getState().setBlock("project:", true));
	side(true);
	act(() => screen.getByText("其余 2 条").click());
	side(false);
	put(th("a"));
	side(true);
	expect(rows()).toHaveLength(3);
	put(th("c", { state: "working" }));
	expect(rows()).toHaveLength(3);
	side(false);
	side(true);
	expect(rows()).toEqual(["c"]);
});

it("没推送的：收着的写在「其余」那行，点开排最前；整块合着写在块头，点了露出来", async () => {
	put(th("a", { state: "working" }), th("b"), th("c", held), th("d", held));
	show();
	side(true);
	const rest = screen.getByText("其余 3 条");
	expect(rest.textContent).toContain("2 条没推送");
	act(() => rest.click());
	expect(new Set(rows().slice(1, 3))).toEqual(new Set(["c", "d"]));
	act(() => rest.click());

	act(() => uiStore.getState().setBlock("project:", false));
	const chip = screen.getByRole("button", { name: "跳到2 条没推送" });
	act(() => chip.click());
	expect(rows()).toContain("c");
});

it("在等你、拿不到问题原文：写「在等你回答」，不写角色名", () => {
	put(th("a", { state: "awaiting_input", modelRole: "task" }));
	show();
	side(true);
	expect(screen.getByText("在等你回答")).toBeTruthy();
	expect(screen.queryByText("子任务")).toBeNull();
});
