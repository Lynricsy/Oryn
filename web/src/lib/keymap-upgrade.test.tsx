/**
 * 升级后的键位：本机早先保存的自定义键与新版本默认键相同时，自定义键生效、默认键让位；自定义键释放后默认键恢复。
 * 这种数据只能在启动时从 localStorage 读到（设置页会拒绝冲突），所以每个用例都重置模块后按「重新打开页面」加载。
 */
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import {
	act,
	fireEvent,
	render,
	renderHook,
	screen,
	within,
} from "@testing-library/react";
import { MemoryRouter } from "react-router";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { ActionId, Keymap } from "./actions";
import type { KeyCombo } from "./shortcuts";

const STORAGE_KEY = "oryn.keymap";
const key = (letter: string, shift = false): KeyCombo => ({
	key: letter,
	code: `Key${letter.toUpperCase()}`,
	mod: true,
	shift,
});
const FREE = key("j");

/** 以 `saved` 为本机已存的键位重新加载动作表。键位只在模块加载时读一次，静态导入覆盖不到，所以本文件动态导入。 */
async function reopen(saved: Keymap) {
	localStorage.setItem(STORAGE_KEY, JSON.stringify(saved));
	vi.resetModules();
	const actions = await import("./actions");
	const { default: i18n } = await import("../i18n");
	return {
		...actions,
		titleOf: (id: ActionId) => i18n.t(actions.actionById(id).title),
		/** 按本机已存的键位，该动作当前生效的键 */
		keysOf: (id: ActionId) =>
			actions.effectiveCombos(actions.actionById(id), actions.loadKeymap()),
		bind: (id: ActionId, value: readonly KeyCombo[] | null | undefined) =>
			actions.setBinding(actions.actionById(id), value)?.id,
	};
}
const stored = () => JSON.parse(localStorage.getItem(STORAGE_KEY) ?? "{}");

function press(c: KeyCombo): boolean {
	return !fireEvent.keyDown(window, {
		key: c.shift ? c.key.toUpperCase() : c.key,
		code: c.code,
		shiftKey: Boolean(c.shift),
		ctrlKey: true,
	});
}

beforeEach(() => {
	localStorage.clear();
	// 重置模块后 i18n 重新初始化，缺省按 jsdom 的语言取英文
	localStorage.setItem("oryn.language", "zh-CN");
});
afterEach(() => {
	localStorage.clear();
	vi.unstubAllGlobals();
});

describe("自定义键与新默认键相同", () => {
	it.each<{ why: string; x: ActionId; y: ActionId; combo: KeyCombo }>([
		{
			why: "线程动作占用应用动作的默认键",
			x: "fork",
			y: "quickAnswer",
			combo: key("y", true),
		},
		{
			why: "应用动作占用线程动作的默认键",
			x: "theme",
			y: "searchContent",
			combo: key("f", true),
		},
		{
			why: "应用动作占用终端动作的默认键",
			x: "theme",
			y: "terminalSearch",
			combo: key("f"),
		},
	])("$why：只触发自定义的动作，不改写本机数据", async ({ x, y, combo }) => {
		const saved = { [x]: [combo] };
		const a = await reopen(saved);
		const calls: string[] = [];
		renderHook(() =>
			a.useRegisterActions({
				[x]: () => calls.push(x),
				[y]: () => calls.push(y),
			}),
		);
		expect(press(combo)).toBe(true);
		expect(calls).toEqual([x]);
		expect(a.keysOf(x)).toEqual([combo]);
		expect(a.keysOf(y)).toEqual([]);
		expect(a.displacedDefaults(a.actionById(y), a.loadKeymap())).toMatchObject([
			{ combo, owner: { id: x } },
		]);
		expect(a.displacedDefaults(a.actionById(x), a.loadKeymap())).toEqual([]);
		expect(stored()).toEqual(saved);
	});

	it.each([
		{ why: "录制为物理数字", digit: "1" },
		{ why: "旧数据里存的是符号", digit: "&" },
	])("AZERTY 数字行（$why）与默认数字键相撞时默认键让位", async ({ digit }) => {
		const a = await reopen({
			fork: [{ key: digit, code: "Digit1", mod: true, shift: false }],
		});
		const calls: string[] = [];
		renderHook(() =>
			a.useRegisterActions({
				sections: () => calls.push("sections"),
				fork: () => calls.push("fork"),
			}),
		);
		// AZERTY 不按 Shift 时数字行给出符号
		press({ key: "&", code: "Digit1", mod: true });
		expect(calls).toEqual(["fork"]);
		expect(a.keysOf("sections")).toEqual([]);
		expect(a.keysOf("sectionBots")).toHaveLength(1);
	});

	it("德式 Shift+7 录制的斜线与助手的默认斜线相撞时默认键让位", async () => {
		const a = await reopen({
			fork: [{ key: "/", code: "Digit7", mod: true, shift: true }],
		});
		expect(a.keysOf("assistant")).toEqual([]);
	});

	it.each<{ how: string; value: readonly KeyCombo[] | null | undefined }>([
		{ how: "改成别的键", value: [FREE] },
		{ how: "禁用", value: null },
		{ how: "恢复默认", value: undefined },
	])("自定义键 $how 后，默认键重新生效", async ({ value }) => {
		const combo = key("y", true);
		const a = await reopen({ fork: [combo] });
		const calls: string[] = [];
		renderHook(() =>
			a.useRegisterActions({
				quickAnswer: () => calls.push("quickAnswer"),
				fork: () => calls.push("fork"),
			}),
		);
		press(combo);
		expect(a.bind("fork", value)).toBeUndefined();
		press(combo);
		expect(calls).toEqual(["fork", "quickAnswer"]);
		expect(a.keysOf("quickAnswer")).toEqual([combo]);
	});

	it("自定义键原样重新录制能保存；别的动作不能借让位占用它或别处仍生效的默认键", async () => {
		const combo = key("y", true);
		const a = await reopen({ fork: [combo] });
		expect(a.bind("fork", [combo])).toBeUndefined();
		expect(a.bind("theme", [combo])).toBe("fork");
		expect(a.bind("fork", [key("k")])).toBe("palette");
		expect(stored()).toEqual({ fork: [combo] });
	});

	it("默认键被占用时恢复默认：报告占用者，原值不变", async () => {
		const combo = key("y", true);
		const unset = await reopen({ fork: [combo] });
		expect(unset.bind("quickAnswer", undefined)).toBe("fork");
		expect(stored()).toEqual({ fork: [combo] });

		const saved = { quickAnswer: [FREE], fork: [combo] };
		const custom = await reopen(saved);
		expect(custom.bind("quickAnswer", undefined)).toBe("fork");
		expect(custom.keysOf("quickAnswer")).toEqual([FREE]);
		expect(stored()).toEqual(saved);
	});
});

describe("界面显示", () => {
	const combo = key("y", true);

	it("命令面板只在自定义的动作旁显示该键", async () => {
		const a = await reopen({ fork: [combo] });
		const { CommandPalette } = await import(
			"../components/palette/CommandPalette"
		);
		const { openPalette } = await import("../components/palette/palette-state");
		vi.stubGlobal("fetch", async () => Response.json({}));
		renderHook(() =>
			a.useRegisterActions({ quickAnswer: () => {}, fork: () => {} }),
		);
		act(() => openPalette());
		render(
			<QueryClientProvider
				client={
					new QueryClient({ defaultOptions: { queries: { retry: false } } })
				}
			>
				<MemoryRouter>
					<CommandPalette />
				</MemoryRouter>
			</QueryClientProvider>,
		);
		const option = (q: string, name: RegExp) => {
			fireEvent.change(screen.getByRole("combobox"), { target: { value: q } });
			return screen.getByRole("option", { name });
		};
		expect(option("fork", /分叉/)).toHaveTextContent("Ctrl+Shift+Y");
		expect(option("quick answer", /快答/)).not.toHaveTextContent("Ctrl");
	});

	it("设置页把让位的动作显示为未设置并写明占用者；恢复默认报占用，释放后默认键回来", async () => {
		const a = await reopen({ fork: [combo] });
		const kit = await import("../pages/settings/agent/agent-config-mock");
		const { default: InputSettings } = await import(
			"../pages/settings/InputSettings"
		);
		kit.resetHome({});
		vi.stubGlobal("fetch", kit.agentFetch);
		kit.renderPage(<InputSettings tab="?tab=shortcuts" />);
		const row = (id: ActionId) => {
			const li = within(screen.getByRole("region", { name: "快捷键" }))
				.getByText(a.titleOf(id))
				.closest("li");
			if (!li) throw new Error(`没有 ${id} 行`);
			return li;
		};
		const y = row("quickAnswer");
		const x = row("fork");
		const xName = a.titleOf("fork");
		const note = `默认键 Ctrl+Shift+Y 已被「${xName}」使用`;
		expect(within(y).getByText("未设置")).toBeVisible();
		expect(within(y).getByText(note)).toBeVisible();
		expect(within(x).getByText("Ctrl+Shift+Y")).toBeVisible();

		fireEvent.click(within(y).getByRole("button", { name: /恢复默认快捷键/ }));
		expect(within(y).getByRole("alert")).toHaveTextContent(xName);
		expect(stored()).toEqual({ fork: [combo] });

		fireEvent.click(within(x).getByRole("button", { name: /禁用快捷键/ }));
		expect(within(y).getByText("Ctrl+Shift+Y")).toBeVisible();
		expect(within(y).queryByText(note)).toBeNull();
	});
});
