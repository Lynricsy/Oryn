/** 托盘面板：分组与计数、点线程的命令参数、旧页面（没有 panel）退回 items、未连接时只给「打开 Oryn」。 */
import { act, fireEvent, render, screen, within } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import i18n from "../i18n";
import { HOST_EVENT } from "../lib/host";
import type { TrayState } from "./bridge";
import { TrayPanel } from "./TrayPanel";

let state: TrayState;
const invoke = vi.fn(async (cmd: string, _args?: Record<string, unknown>) =>
	cmd === "tray_state" ? state : undefined,
);

function makeState(p: Partial<TrayState> = {}): TrayState {
	return {
		lang: "zh-CN",
		version: "0.3.0",
		connected: true,
		server: "oryn.example.com",
		awaiting: 0,
		unread: 0,
		items: [],
		panel: null,
		update: null,
		quickShortcut: "Alt+Space",
		surface: { material: "solid", radius: 0, inset: 0 },
		...p,
	};
}

beforeEach(() => {
	invoke.mockClear();
	window.__TAURI__ = { core: { invoke: invoke as never } };
	state = makeState();
});

afterEach(async () => {
	delete window.__TAURI__;
	vi.restoreAllMocks();
	await i18n.changeLanguage("zh-CN");
});

const section = (name: string) =>
	screen.getByRole("heading", { name: new RegExp(`^${name}`) })
		.parentElement as HTMLElement;

describe("托盘面板", () => {
	it("带 panel：四类分组的标题、计数与行；点行打开该线程", async () => {
		state = makeState({
			awaiting: 1,
			unread: 2,
			panel: {
				awaiting: [{ threadId: "A", title: "等你批准", updatedAt: 1 }],
				unread: [
					{ threadId: "U1", title: "看报告", project: "Oryn", updatedAt: 1 },
					{ threadId: "U2", title: "第二条", updatedAt: 1 },
				],
				working: [
					{
						threadId: "W",
						title: "跑测试",
						activity: "cargo test",
						updatedAt: 1,
					},
				],
				recent: [{ threadId: "R", title: "旧的", updatedAt: 1 }],
				workingCount: 7,
				theme: "dark",
				accent: "teal",
			},
		});
		render(<TrayPanel />);
		expect(await screen.findByText("等你批准")).toBeInTheDocument();
		expect(section("待你处理")).toHaveTextContent("1");
		expect(within(section("未读")).getAllByRole("button")).toHaveLength(2);
		expect(section("未读")).toHaveTextContent("2");
		expect(section("进行中")).toHaveTextContent("7");
		expect(within(section("进行中")).getByText("cargo test")).toBeVisible();
		expect(section("最近")).toBeInTheDocument();
		expect(screen.getByText("Alt+Space")).toBeInTheDocument();
		// 实色时跟随主页面推来的明暗
		expect(document.documentElement.dataset.theme).toBe("dark");

		fireEvent.click(screen.getByRole("button", { name: /看报告/ }));
		expect(invoke).toHaveBeenLastCalledWith("tray_action", {
			action: { kind: "openThread", threadId: "U1" },
		});
	});

	it("旧页面没有 panel：用 items 拼出待处理与未读两组", async () => {
		state = makeState({
			awaiting: 1,
			unread: 3,
			items: [
				{ threadId: "A", title: "等你", kind: "awaiting" },
				{ threadId: "U", title: "未读的", kind: "unread" },
			],
		});
		render(<TrayPanel />);
		expect(await screen.findByText("等你")).toBeInTheDocument();
		expect(section("未读")).toHaveTextContent("3");
		expect(screen.queryByRole("heading", { name: /进行中/ })).toBeNull();
	});

	it("未连接：没有提问入口与线程，主按钮打开 Oryn", async () => {
		state = makeState({ connected: false, server: null });
		render(<TrayPanel />);
		const open = await screen.findByRole("button", { name: "打开 Oryn" });
		expect(screen.getByText("未连接")).toBeInTheDocument();
		expect(screen.queryByText("问点什么…")).toBeNull();
		fireEvent.click(open);
		expect(invoke).toHaveBeenLastCalledWith("tray_action", {
			action: { kind: "openMain" },
		});
	});

	it("壳推来的新状态替换旧的；Esc 收起面板", async () => {
		render(<TrayPanel />);
		expect(await screen.findByText("还没有线程")).toBeInTheDocument();
		act(() => {
			window.dispatchEvent(
				new CustomEvent(HOST_EVENT, {
					detail: {
						type: "tray",
						state: makeState({
							unread: 1,
							items: [{ threadId: "N", title: "新来的", kind: "unread" }],
						}),
					},
				}),
			);
		});
		expect(screen.getByText("新来的")).toBeInTheDocument();
		fireEvent.keyDown(screen.getByRole("dialog"), { key: "Escape" });
		expect(invoke).toHaveBeenLastCalledWith("tray_action", {
			action: { kind: "dismiss" },
		});
	});

	it("Windows 阴影边：点在面板外的边上收起，点面板里不收起", async () => {
		state = makeState({
			surface: { material: "acrylic", radius: 14, inset: 24 },
		});
		render(<TrayPanel />);
		expect(await screen.findByText("还没有线程")).toBeInTheDocument();
		expect(
			document.documentElement.style.getPropertyValue("--float-inset"),
		).toBe("24px");
		const dismiss = { action: { kind: "dismiss" } };
		fireEvent.pointerDown(screen.getByText("还没有线程"));
		expect(invoke).not.toHaveBeenCalledWith("tray_action", dismiss);
		fireEvent.pointerDown(document.body);
		expect(invoke).toHaveBeenLastCalledWith("tray_action", dismiss);
	});
});
