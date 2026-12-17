/** 设置 → 桌面应用：各更新状态的呈现、在对话框里改快捷键、开关、令牌存储提示、壳推来 update 后重取、本机 Agent。 */
import {
	fireEvent,
	render as rtlRender,
	screen,
	waitFor,
	within,
} from "@testing-library/react";
import type { ReactElement } from "react";
import {
	afterEach,
	beforeEach,
	describe,
	expect,
	it,
	type Mock,
	vi,
} from "vitest";
import {
	type DesktopHost,
	type DesktopInfo,
	host,
	type LocalAgentHost,
	type LocalAgentInfo,
} from "../../lib/host";
import { queryWrapper } from "../../test/query";
import { pickOption } from "../../test/select";
import DesktopSettings from "./DesktopSettings";

const render = (ui: ReactElement) => rtlRender(ui, { wrapper: queryWrapper() });

type FakeLocalAgent = { [K in keyof LocalAgentHost]: Mock<LocalAgentHost[K]> };

function makeInfo(p: Partial<DesktopInfo> = {}): DesktopInfo {
	return {
		version: "0.1.0",
		settings: {
			shortcut: "Control+Alt+Space",
			closeToTray: true,
			autoUpdate: false,
		},
		tokenStore: "keyring",
		update: { state: "none" },
		...p,
	};
}

let info: DesktopInfo;
let fake: {
	[K in Exclude<keyof DesktopHost, "localAgent">]: Mock<DesktopHost[K]>;
} & { localAgent: FakeLocalAgent | null };
let updateCb: (() => void) | undefined;
const h = host as { desktop: DesktopHost | null };

beforeEach(() => {
	info = makeInfo();
	fake = {
		info: vi.fn(async () => info),
		setSettings: vi.fn(async (patch: Partial<DesktopInfo["settings"]>) => {
			info = { ...info, settings: { ...info.settings, ...patch } };
			return info;
		}),
		checkUpdate: vi.fn(async () => null),
		installUpdate: vi.fn(async () => {}),
		changeServer: vi.fn(),
		localAgent: null,
	};
	h.desktop = fake;
	vi.spyOn(host, "onUpdate").mockImplementation((cb) => {
		updateCb = cb;
		return () => {
			updateCb = undefined;
		};
	});
});

afterEach(() => {
	h.desktop = null;
	vi.restoreAllMocks();
});

describe("设置 → 桌面应用", () => {
	it("显示版本与令牌存储；检查更新没有新版本时说明已是最新", async () => {
		render(<DesktopSettings />);
		expect(await screen.findByText("0.1.0")).toBeInTheDocument();
		expect(screen.getByText("系统凭据库")).toBeInTheDocument();
		fireEvent.click(screen.getByRole("button", { name: "检查更新" }));
		expect(await screen.findByText("已是最新版本")).toBeInTheDocument();
		expect(fake.checkUpdate).toHaveBeenCalledTimes(1);
	});

	it("available / downloading：进度文字，不给按钮", async () => {
		info = makeInfo({ update: { state: "downloading", version: "0.2.0" } });
		const view = render(<DesktopSettings />);
		expect(await screen.findByText("正在下载 v0.2.0…")).toBeInTheDocument();
		expect(screen.queryByRole("button", { name: "检查更新" })).toBeNull();
		view.unmount();
		info = makeInfo({ update: { state: "available", version: "0.2.0" } });
		render(<DesktopSettings />);
		expect(
			await screen.findByText("发现 v0.2.0，正在下载…"),
		).toBeInTheDocument();
	});

	it("ready：主按钮「重启以更新到 v…」调 installUpdate", async () => {
		info = makeInfo({ update: { state: "ready", version: "0.2.0" } });
		render(<DesktopSettings />);
		fireEvent.click(
			await screen.findByRole("button", { name: "重启以更新到 v0.2.0" }),
		);
		await waitFor(() => expect(fake.installUpdate).toHaveBeenCalledTimes(1));
	});

	it("error：显示原因，仍可再检查", async () => {
		info = makeInfo({ update: { state: "error", error: "network down" } });
		render(<DesktopSettings />);
		expect(
			await screen.findByText("检查更新失败：network down"),
		).toBeInTheDocument();
		expect(
			screen.getByRole("button", { name: "检查更新" }),
		).toBeInTheDocument();
	});

	it("修改快捷键：对话框里去掉首尾空白后提交，成功后关闭；壳报告的注册失败原因显示在行下方", async () => {
		fake.setSettings.mockImplementation(async (patch) => {
			info = {
				...info,
				settings: { ...info.settings, ...patch },
				shortcutError: "already registered",
			};
			return info;
		});
		render(<DesktopSettings />);
		expect(await screen.findByText("Control+Alt+Space")).toBeInTheDocument();
		fireEvent.click(screen.getByRole("button", { name: "修改 全局快捷键" }));
		const dialog = screen.getByRole("dialog");
		const input = within(dialog).getByDisplayValue("Control+Alt+Space");
		const save = within(dialog).getByRole("button", { name: "保存" });
		expect(save).toBeDisabled();
		fireEvent.change(input, { target: { value: "  Control+Alt+K " } });
		fireEvent.click(save);
		await waitFor(() =>
			expect(fake.setSettings).toHaveBeenCalledWith({
				shortcut: "Control+Alt+K",
			}),
		);
		await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
		expect(screen.getByText("Control+Alt+K")).toBeInTheDocument();
		expect(
			await screen.findByText("快捷键没有生效：already registered"),
		).toBeInTheDocument();
	});

	it("旧壳（settings 里没有 quickShortcut）不显示快速提问两行", async () => {
		render(<DesktopSettings />);
		expect(await screen.findByText("Control+Alt+Space")).toBeInTheDocument();
		expect(screen.queryByText("快速提问快捷键")).toBeNull();
		expect(screen.queryByText("空闲后开始新对话")).toBeNull();
	});

	it("快速提问：改快捷键提交 quickShortcut，注册失败原因显示在该行；重置时间提交数字", async () => {
		info = makeInfo({
			settings: {
				...makeInfo().settings,
				quickShortcut: "Alt+Space",
				quickResetMinutes: 10,
			},
			quickShortcutError: "already registered",
		});
		render(<DesktopSettings />);
		expect(await screen.findByText("Alt+Space")).toBeInTheDocument();
		expect(
			screen.getByText("快捷键没有生效：already registered"),
		).toBeInTheDocument();
		fireEvent.click(
			screen.getByRole("button", { name: "修改 快速提问快捷键" }),
		);
		const dialog = screen.getByRole("dialog");
		fireEvent.change(within(dialog).getByDisplayValue("Alt+Space"), {
			target: { value: "Control+Alt+J" },
		});
		fireEvent.click(within(dialog).getByRole("button", { name: "保存" }));
		await waitFor(() =>
			expect(fake.setSettings).toHaveBeenCalledWith({
				quickShortcut: "Control+Alt+J",
			}),
		);
		await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());

		pickOption(
			screen.getByRole("combobox", { name: "空闲后开始新对话" }),
			"从不",
		);
		await waitFor(() =>
			expect(fake.setSettings).toHaveBeenLastCalledWith({
				quickResetMinutes: 0,
			}),
		);
	});

	it("快捷键为空时显示「未设置」", async () => {
		info = makeInfo({
			settings: { shortcut: "", closeToTray: true, autoUpdate: false },
		});
		render(<DesktopSettings />);
		expect(await screen.findByText("未设置")).toBeInTheDocument();
	});

	it("开关：关闭到托盘与自动安装各自提交一个字段", async () => {
		render(<DesktopSettings />);
		fireEvent.click(await screen.findByLabelText("关闭窗口时隐藏到托盘"));
		await waitFor(() =>
			expect(fake.setSettings).toHaveBeenCalledWith({ closeToTray: false }),
		);
		await waitFor(() =>
			expect(screen.getByLabelText("下载后自动安装并重启")).toBeEnabled(),
		);
		fireEvent.click(screen.getByLabelText("下载后自动安装并重启"));
		await waitFor(() =>
			expect(fake.setSettings).toHaveBeenLastCalledWith({ autoUpdate: true }),
		);
	});

	it("开机自启：开关提交 autostart；未开启时「自启时隐藏窗口」禁用", async () => {
		info = makeInfo({
			settings: {
				...makeInfo().settings,
				autostart: false,
				startHidden: false,
			},
		});
		render(<DesktopSettings />);
		expect(await screen.findByLabelText("自启时隐藏窗口")).toBeDisabled();
		fireEvent.click(screen.getByLabelText("开机自动启动"));
		await waitFor(() =>
			expect(fake.setSettings).toHaveBeenCalledWith({ autostart: true }),
		);
	});

	it("已开机自启时「自启时隐藏窗口」提交 startHidden", async () => {
		info = makeInfo({
			settings: { ...makeInfo().settings, autostart: true, startHidden: false },
		});
		render(<DesktopSettings />);
		const hidden = await screen.findByLabelText("自启时隐藏窗口");
		expect(hidden).toBeEnabled();
		fireEvent.click(hidden);
		await waitFor(() =>
			expect(fake.setSettings).toHaveBeenCalledWith({ startHidden: true }),
		);
	});

	it("旧壳（settings 里没有 autostart）不显示自启两行", async () => {
		render(<DesktopSettings />);
		await screen.findByLabelText("关闭窗口时隐藏到托盘");
		expect(screen.queryByText("开机自动启动")).toBeNull();
		expect(screen.queryByText("自启时隐藏窗口")).toBeNull();
	});

	it("读不到自启登记：开关禁用并显示错误原因", async () => {
		info = makeInfo({
			settings: { ...makeInfo().settings, autostart: null },
			autostartError: "boom",
		});
		render(<DesktopSettings />);
		expect(await screen.findByLabelText("开机自动启动")).toBeDisabled();
		expect(screen.getByLabelText("自启时隐藏窗口")).toBeDisabled();
		expect(screen.getByText("boom")).toBeInTheDocument();
	});

	it("令牌存在文件里时给出警告；更换服务器不在这里（在账户与设备）", async () => {
		info = makeInfo({ tokenStore: "file" });
		render(<DesktopSettings />);
		expect(
			await screen.findByText("未找到系统凭据库，令牌以仅本人可读的文件保存。"),
		).toBeInTheDocument();
		expect(screen.getByText("本地文件")).toBeInTheDocument();
		expect(screen.queryByRole("button", { name: "更换服务器…" })).toBeNull();
	});

	describe("本机 Agent", () => {
		function withLocalAgent(start: LocalAgentInfo): FakeLocalAgent {
			let la = start;
			const f: FakeLocalAgent = {
				info: vi.fn(async () => la),
				setEnabled: vi.fn(async (on: boolean) => {
					la = { ...la, enabled: on, state: on ? "starting" : "off" };
					return la;
				}),
				pickFolder: vi.fn(async () => null),
			};
			fake.localAgent = f;
			return f;
		}

		it("旧壳（没有 localAgent）不显示这一组", async () => {
			render(<DesktopSettings />);
			await screen.findByLabelText("关闭窗口时隐藏到托盘");
			expect(screen.queryByText("本机 Agent")).toBeNull();
		});

		it("开关调用 setEnabled(true)，随后显示正在准备", async () => {
			const la = withLocalAgent({ enabled: false, state: "off" });
			render(<DesktopSettings />);
			const toggle = await screen.findByLabelText("在这台电脑上运行线程");
			await waitFor(() => expect(toggle).toBeEnabled());
			fireEvent.click(toggle);
			await waitFor(() => expect(la.setEnabled).toHaveBeenCalledWith(true));
			expect(
				await screen.findByText("正在准备（首次需要下载组件，可能要几分钟）"),
			).toBeInTheDocument();
		});

		it("服务器不提供组件：开关禁用并说明原因", async () => {
			withLocalAgent({
				enabled: false,
				state: "unsupported",
				reason: "server",
			});
			render(<DesktopSettings />);
			expect(
				await screen.findByText("服务器没有提供本机 Agent 组件，请升级服务器"),
			).toBeInTheDocument();
			expect(screen.getByLabelText("在这台电脑上运行线程")).toBeDisabled();
		});

		it("启动失败时显示 orbd 的报错", async () => {
			withLocalAgent({
				enabled: true,
				state: "failed",
				message: "runner.lock is held by another orbd",
			});
			render(<DesktopSettings />);
			expect(
				await screen.findByText("runner.lock is held by another orbd"),
			).toBeInTheDocument();
		});
	});

	it("壳推来 update 事件后重新取 info", async () => {
		render(<DesktopSettings />);
		await screen.findByText("0.1.0");
		info = makeInfo({ update: { state: "ready", version: "0.3.0" } });
		updateCb?.();
		expect(
			await screen.findByRole("button", { name: "重启以更新到 v0.3.0" }),
		).toBeInTheDocument();
		expect(fake.info).toHaveBeenCalledTimes(2);
	});
});
