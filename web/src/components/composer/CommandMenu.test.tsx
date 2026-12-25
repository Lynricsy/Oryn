/** 命令菜单：TUI 专属命令不列、参数提示、高亮项展开完整描述、参数阶段的用法。 */
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { act, fireEvent, render, screen, within } from "@testing-library/react";
import { MemoryRouter } from "react-router";
import { beforeEach, describe, expect, it, vi } from "vitest";
import i18n from "../../i18n";
import { mainState } from "../../mock/fixtures";
import type { RpcAvailableSlashCommand } from "../../omp/types";
import { getThreadStore, resetThreadStores } from "../../state/stores";
import { Composer } from "./Composer";

vi.mock("../../realtime/socket", () => ({
	realtime: {
		cmd: async () => ({}),
		uiResponse: () => true,
		subscribe: () => () => undefined,
		focus: () => undefined,
	},
	OmpCommandError: class extends Error {},
}));

const A = "T-0193a1b2-0000-7000-8000-0000000000f2";

const COMMANDS: RpcAvailableSlashCommand[] = [
	{ name: "precise", source: "builtin", input: { hint: "[prompt]" } },
	{ name: "hotkeys", source: "builtin", textModeExecutable: false },
	{ name: "branch", source: "builtin", textModeExecutable: false },
	{
		name: "effort",
		source: "builtin",
		description: "Set the thinking effort level for this session",
		input: { hint: "[level]" },
		allowArgs: true,
		textModeExecutable: true,
	},
	{
		name: "goal",
		source: "builtin",
		allowArgs: true,
		textModeExecutable: false,
		subcommands: [
			{
				name: "set",
				description: "Set or replace the goal",
				usage: "<objective>",
			},
			{
				name: "budget",
				description: "Adjust the token budget",
				usage: "<N|off>",
			},
		],
	},
	{ name: "skill:review", source: "skill", description: "Review a diff" },
	{
		name: "prewalk",
		source: "builtin",
		description: "Arm, restart, or cancel a one-shot model handoff",
	},
];

function mount(coordinator = false) {
	getThreadStore(A).getState().patchLocal({ commands: COMMANDS });
	const client = new QueryClient();
	render(
		<QueryClientProvider client={client}>
			<MemoryRouter>
				<Composer threadId={A} coordinator={coordinator} />
			</MemoryRouter>
		</QueryClientProvider>,
	);
	return screen.getByRole("textbox", { name: i18n.t("composer.label") });
}

function type(box: HTMLElement, value: string) {
	fireEvent.change(box, { target: { value } });
}

function labels(): string[] {
	return screen
		.getAllByRole("option")
		.map((o) => o.querySelector(".font-mono")?.textContent ?? "");
}

describe("CommandMenu", () => {
	beforeEach(() => resetThreadStores());

	it("只能在 TUI 执行、客户端没接管的命令不列；客户端接管的照列", () => {
		const box = mount();
		type(box, "/");
		const all = labels();
		expect(all).not.toContain("/hotkeys");
		expect(all).toContain("/branch");
		expect(all).toContain("/git");
		expect(all).toContain("/effort");
	});

	it("协调对话只列白名单客户端命令：Core 公布的命令不列，参数阶段也不认", () => {
		const box = mount(true);
		type(box, "/");
		const all = labels();
		expect(all).toContain("/model");
		expect(all).not.toContain("/git");
		expect(all).not.toContain("/effort");
		expect(all).not.toContain("/skill:review");
		type(box, "/effort ");
		expect(screen.queryByTestId("menu-usage")).toBeNull();
	});

	it("/precise 依据会话能力而非同名命令显示菜单和参数提示", () => {
		const box = mount();
		type(box, "/");
		expect(labels()).not.toContain("/precise");
		type(box, "/precise ");
		expect(screen.queryByTestId("menu-usage")).toBeNull();
		expect(screen.queryByTestId("composer-arg-hint")).toBeNull();
		const state = { ...mainState(), preciseModeEnabled: false };
		act(() =>
			getThreadStore(A)
				.getState()
				.apply([{ type: "state", state }]),
		);
		expect(screen.getByTestId("menu-usage")).toHaveTextContent(
			i18n.t("slash.desc.precise"),
		);
		type(box, "/prec");
		expect(labels()).toEqual(["/precise"]);
	});

	it("Core 执行的 /prewalk 也用界面里的中文说明，不显示 Core 的英文", () => {
		const box = mount();
		type(box, "/prewalk");
		expect(labels()).toEqual(["/prewalk"]);
		expect(screen.getAllByText(/接力（prewalk）/).length).toBeGreaterThan(0);
		expect(screen.queryByText(/one-shot model handoff/)).toBeNull();
	});

	it("命令名后显示参数提示：客户端命令用自带提示，omp 命令用 input.hint", () => {
		const box = mount();
		type(box, "/ta");
		const tan = screen.getByRole("option", { selected: true });
		expect(within(tan).getByTestId("menu-hint")).toHaveTextContent("<work>");
		type(box, "/eff");
		expect(
			within(screen.getByRole("option", { selected: true })).getByTestId(
				"menu-hint",
			),
		).toHaveTextContent("[level]");
	});

	it("高亮项另起一行写全描述，方向键换高亮项后跟着换", () => {
		const box = mount();
		type(box, "/lo");
		const desc = i18n.t("slash.desc.loop");
		const active = screen.getByRole("option", { selected: true });
		expect(active).toHaveTextContent("/loop");
		const full = within(active).getByText(desc);
		expect(full.className).not.toMatch(/truncate/);
		type(box, "/");
		fireEvent.keyDown(box, { key: "ArrowDown" });
		const next = screen.getByRole("option", { selected: true });
		expect(
			within(next).getByText(i18n.t("slash.desc.plan-review")),
		).toBeTruthy();
		// 非高亮项单行截断，完整描述放进 title
		const first = screen.getAllByRole("option")[0] as HTMLElement;
		expect(first).toHaveAttribute("title", i18n.t("slash.desc.plan"));
	});

	it("参数阶段：列出子命令（含用法提示），底部给出该命令的用法", () => {
		const box = mount();
		type(box, "/goal ");
		expect(labels()).toEqual(["set", "budget"]);
		const usage = screen.getByTestId("menu-usage");
		expect(usage).toHaveTextContent("/goal");
		expect(usage).toHaveTextContent(i18n.t("slash.desc.goal"));
		type(box, "/goal b");
		expect(
			within(screen.getByRole("option", { selected: true })).getByTestId(
				"menu-hint",
			),
		).toHaveTextContent("<N|off>");
	});

	it("参数阶段没有候选时只显示用法，不显示「没有匹配的命令」", () => {
		const box = mount();
		type(box, "/tan 顺便修");
		expect(screen.queryByRole("listbox")).toBeNull();
		expect(screen.queryByText(i18n.t("composer.noCommands"))).toBeNull();
		expect(screen.getByTestId("menu-usage")).toHaveTextContent("<work>");
	});

	it("不认识的命令进入参数阶段后不弹菜单", () => {
		const box = mount();
		type(box, "/hotkeys x");
		expect(screen.queryByTestId("menu-usage")).toBeNull();
		type(box, "/nope x");
		expect(screen.queryByTestId("menu-usage")).toBeNull();
		expect(screen.queryByRole("listbox")).toBeNull();
	});
});
