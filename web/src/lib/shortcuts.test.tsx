/**
 * 从动作表取默认键位，向真实外壳和角色切换钩子派发按键；输入框按键仍交给 composerKeyAction。
 * mac 用 ⌘（metaKey）、其它平台用 Ctrl（ctrlKey），两者都要认。
 */
import { QueryClient, QueryClientProvider } from "@tanstack/react-query";
import { act, fireEvent, render, renderHook } from "@testing-library/react";
import type { ReactNode } from "react";
import { MemoryRouter, Route, Routes } from "react-router";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { Orb } from "../api/client";
import { qk } from "../api/queries";
import { useRoleActions } from "../components/composer/RoleTrack";
import { AppShell } from "../components/layout/AppShell";
import { closePalette } from "../components/palette/palette-state";
import { ThreadFileCommands } from "../components/search/ThreadFileCommands";
import { getThreadStore, indexStore } from "../state/stores";
import { uiStore } from "../state/ui";
import {
	ACTIONS,
	actionById,
	effectiveCombos,
	loadKeymap,
	recordCombo,
	resetKeymap,
	setBinding,
	useRegisterActions,
} from "./actions";
import { composerKeyAction, type SendKey } from "./composer";
import { composerShortcuts, formatCombo, type KeyCombo } from "./shortcuts";

vi.mock("../realtime/socket", () => ({
	realtime: {
		connect: vi.fn(),
		close: vi.fn(),
		send: vi.fn(),
		cmd: vi.fn(async () => ({})),
		onSchedulesChanged: vi.fn(() => () => undefined),
		onGitHubChanged: vi.fn(() => () => undefined),
		onSshChanged: vi.fn(() => () => undefined),
		onProjectRepoChanged: vi.fn(() => () => undefined),
		onProjectTodosChanged: vi.fn(() => () => undefined),
		onOwnerQuestionsChanged: vi.fn(() => () => undefined),
		onHeldAnswer: vi.fn(() => () => undefined),
		onHeldAnswersStale: vi.fn(() => () => undefined),
		onCharactersChanged: vi.fn(() => () => undefined),
		onReconnected: vi.fn(() => () => undefined),
		onProjectLinksChanged: vi.fn(() => () => undefined),
		onBoxesChanged: vi.fn(() => () => undefined),
		onAssistantIdentityChanged: vi.fn(() => () => undefined),
		onBotsChanged: vi.fn(() => () => undefined),
		onComposerChanged: vi.fn(() => () => undefined),
		onComposerDraft: vi.fn(() => () => undefined),
		onAttentionChanged: vi.fn(() => () => undefined),
		onWorkItemsChanged: vi.fn(() => () => undefined),
		onMainTurnTitle: vi.fn(() => () => undefined),
		onRoomsChanged: vi.fn(() => () => undefined),
		onRoomMessage: vi.fn(() => () => undefined),
		onSandboxesChanged: vi.fn(() => () => undefined),
		onArtifactsChanged: vi.fn(() => () => undefined),
		onArtifactConsent: vi.fn(() => () => undefined),
		onArtifactWatchesChanged: vi.fn(() => () => undefined),
	},
}));

beforeEach(() => {
	window.innerWidth = 1280;
	localStorage.clear();
	uiStore.setState({ sidebarCollapsed: false, sidebarOpen: false });
	// 「快答」「下一个等我的线程」只在有等你作答的线程时可用
	const waiting = {
		titleSource: "auto",
		state: "awaiting_input",
		stateChangedAt: 1,
		pinned: false,
		labels: [],
		unread: false,
		createdAt: 1,
		updatedAt: 1,
	} as const;
	indexStore.getState().setAll(
		[
			{ ...waiting, id: "w-1", title: "w-1", labels: [] },
			{ ...waiting, id: "w-2", title: "w-2", labels: [] },
		],
		1,
	);
	vi.stubGlobal(
		"fetch",
		vi.fn(async (input: RequestInfo | URL) => {
			const url = new URL(
				input instanceof Request ? input.url : String(input),
				"http://x",
			);
			if (url.pathname === "/api/v1/projects")
				return Response.json({ projects: [] });
			if (url.pathname === "/api/v1/threads")
				return Response.json({ threads: [] });
			return Response.json({});
		}),
	);
});

afterEach(() => {
	act(resetKeymap);
	indexStore.getState().setAll([], 0);
	vi.unstubAllGlobals();
	window.innerWidth = 1024;
});

function client() {
	const qc = new QueryClient({
		defaultOptions: { queries: { retry: false, staleTime: Infinity } },
	});
	qc.setQueryData(qk.me, {
		displayName: "Ada",
		createdAt: 1,
		auth: { kind: "web" },
	});
	return qc;
}

const MODS = [
	["Ctrl", { ctrlKey: true }],
	["⌘", { metaKey: true }],
] as const;

/** 在 window 上按下组合键；返回是否被处理（preventDefault）。 */
function press(c: KeyCombo, mod: { ctrlKey?: true; metaKey?: true }): boolean {
	return !fireEvent.keyDown(window, {
		key: c.shift ? c.key.toUpperCase() : c.key,
		code: c.code,
		shiftKey: Boolean(c.shift),
		altKey: Boolean(c.alt),
		...(c.mod ? mod : {}),
	});
}

describe("应用级快捷键（AppShell）", () => {
	const app = ACTIONS.filter((s) => s.scope === "app");

	it.each(
		app.flatMap((s) =>
			s.combos.flatMap((c) =>
				MODS.map(([name, mod]) => ({ id: s.id, c, name, mod })),
			),
		),
	)("$id：$name 版 $c.code 被处理", ({ c, mod }) => {
		render(
			<QueryClientProvider client={client()}>
				<MemoryRouter initialEntries={["/"]}>
					<Routes>
						<Route element={<AppShell />}>
							<Route path="*" element={null} />
						</Route>
					</Routes>
				</MemoryRouter>
			</QueryClientProvider>,
		);
		expect(press(c, mod)).toBe(true);
	});

	it("清单之外的组合键不被 AppShell 处理（对照）", () => {
		render(
			<QueryClientProvider client={client()}>
				<MemoryRouter>
					<Routes>
						<Route element={<AppShell />}>
							<Route path="*" element={null} />
						</Route>
					</Routes>
				</MemoryRouter>
			</QueryClientProvider>,
		);
		expect(
			press({ key: "j", code: "KeyJ", mod: true }, { ctrlKey: true }),
		).toBe(false);
		expect(press({ key: "k", code: "KeyK" }, {})).toBe(false);
	});
});

describe("线程页快捷键（RoleTrack.useRoleActions、ThreadFileCommands）", () => {
	// 「在对话中查找」由线程页自己登记，见 ThreadPage.scroll.test.tsx
	const thread = ACTIONS.filter(
		(s) => s.scope === "thread" && s.id !== "findInThread",
	);

	it.each(
		thread.flatMap((s) =>
			s.combos.flatMap((c) =>
				MODS.map(([name, mod]) => ({ id: s.id, c, name, mod })),
			),
		),
	)("$id：$name 版被处理", ({ c, mod }) => {
		const qc = client();
		getThreadStore("T-1").setState({
			orb: { id: "orb-1", state: "ready", stateChangedAt: 1 } as Orb,
		});
		renderHook(() => useRoleActions("T-1"), {
			wrapper: ({ children }: { children: ReactNode }) => (
				<QueryClientProvider client={qc}>
					<ThreadFileCommands threadId="T-1" />
					{children}
				</QueryClientProvider>
			),
		});
		expect(press(c, mod)).toBe(true);
		act(() => closePalette());
	});
});

it("快速打开：⇧1 产生的字符是「!」也认；不占 Firefox / Edge 的 Ctrl+Shift+E，也不抢 Ctrl+1", () => {
	const run = vi.fn();
	const sections = vi.fn();
	renderHook(() => useRegisterActions({ quickOpen: run, sections }));
	const ctrl = { ctrlKey: true } as const;
	expect(
		press({ mod: true, key: "!", code: "Digit1", shift: true }, ctrl),
	).toBe(true);
	expect(run).toHaveBeenCalledTimes(1);
	expect(press({ mod: true, key: "E", code: "KeyE", shift: true }, ctrl)).toBe(
		false,
	);
	expect(press({ mod: true, key: "1", code: "Digit1" }, ctrl)).toBe(true);
	expect(run).toHaveBeenCalledTimes(1);
	expect(sections).toHaveBeenCalledTimes(1);
});

describe("动作注册和本机改键", () => {
	const next = actionById("roleNext");
	const palette = actionById("palette");
	const defaultKey = { key: "p", code: "KeyP", mod: true };
	const custom = { key: "j", code: "KeyJ", mod: true };
	const ctrl = { ctrlKey: true } as const;

	it("仅调用当前可用的处理函数，卸载后不再拦键", () => {
		let selected = "";
		const view = renderHook(
			(name?: string) =>
				useRegisterActions({
					roleNext: name
						? () => {
								selected = name;
							}
						: undefined,
				}),
			{ initialProps: "旧线程" },
		);
		view.rerender("新线程");
		expect(press(defaultKey, ctrl)).toBe(true);
		expect(selected).toBe("新线程");
		view.rerender("");
		expect(press(defaultKey, ctrl)).toBe(false);
		view.rerender("第三个线程");
		view.unmount();
		expect(press(defaultKey, ctrl)).toBe(false);
	});

	it("改键取代默认值，重读存储保留改键与禁用，恢复后默认值生效", () => {
		let count = 0;
		renderHook(() =>
			useRegisterActions({
				roleNext: () => {
					count++;
				},
			}),
		);
		setBinding(next, [custom]);
		expect(press(defaultKey, ctrl)).toBe(false);
		expect(press(custom, { metaKey: true })).toBe(true);
		expect(count).toBe(1);
		expect(effectiveCombos(next, loadKeymap())).toEqual([custom]);
		setBinding(next, null);
		expect(press(custom, ctrl)).toBe(false);
		expect(effectiveCombos(next, loadKeymap())).toEqual([]);
		setBinding(next, undefined);
		expect(press(defaultKey, ctrl)).toBe(true);
		expect(count).toBe(2);
		expect(loadKeymap()).toEqual({});
	});

	it("全局键在线程页也生效；冲突含恢复默认时被占用的键，拒绝后不改存储", () => {
		expect(setBinding(next, palette.combos)?.id).toBe("palette");
		setBinding(palette, [custom]);
		setBinding(next, palette.combos);
		expect(setBinding(palette, undefined)?.id).toBe("roleNext");
		expect(effectiveCombos(palette, loadKeymap())).toEqual([custom]);
		resetKeymap();
		expect(effectiveCombos(palette, loadKeymap())).toEqual(palette.combos);
	});

	it("Ctrl+F：焦点在终端的搜索框里归终端搜索，别处归在对话中查找；两边默认键相同不算冲突", () => {
		const calls: string[] = [];
		renderHook(() =>
			useRegisterActions({
				findInThread: () => calls.push("thread"),
				terminalSearch: () => calls.push("terminal"),
			}),
		);
		const bar = document.createElement("div");
		bar.dataset.terminalScope = "";
		const input = bar.appendChild(document.createElement("input"));
		document.body.append(bar);
		const f = { key: "f", code: "KeyF", ctrlKey: true };
		fireEvent.keyDown(input, f);
		fireEvent.keyDown(window, f);
		const terminal = actionById("terminalSearch");
		setBinding(terminal, [custom]);
		fireEvent.keyDown(input, f);
		bar.remove();
		expect(calls).toEqual(["terminal", "thread"]);

		expect(setBinding(terminal, undefined)).toBeUndefined();
		expect(setBinding(next, terminal.combos)?.scope).toBeDefined();
	});

	it("助手接受德式 Shift+7 的斜线和美式 Slash，分区仍按物理数字键触发", () => {
		const calls: string[] = [];
		renderHook(() =>
			useRegisterActions({
				assistant: () => calls.push("assistant"),
				sections: () => calls.push("sections"),
			}),
		);
		const slash = { key: "/", code: "Digit7", shift: true, mod: true };
		expect(press(slash, ctrl)).toBe(true);
		expect(press({ key: "/", code: "Slash", mod: true }, ctrl)).toBe(true);
		expect(press({ ...slash, key: "?", code: "Slash" }, ctrl)).toBe(true);
		expect(press({ ...slash, alt: true }, ctrl)).toBe(false);
		expect(press({ ...slash, key: "&" }, ctrl)).toBe(false);
		expect(press({ key: "&", code: "Digit1", mod: true }, ctrl)).toBe(true);
		expect(press({ key: "1", code: "Numpad1", mod: true }, ctrl)).toBe(false);
		expect(calls).toEqual(["assistant", "assistant", "assistant", "sections"]);
	});

	it("德式斜线改键与恢复默认双向查重，改绑后不会吞掉美式 Shift+7", () => {
		const assistant = actionById("assistant");
		const slash = recordCombo(
			new KeyboardEvent("keydown", {
				key: "/",
				code: "Digit7",
				shiftKey: true,
				...ctrl,
			}),
		);
		if (!slash) throw new Error("未录制斜线");
		expect(setBinding(next, [slash])?.id).toBe("assistant");
		setBinding(assistant, null);
		expect(setBinding(next, [slash])).toBeUndefined();
		expect(setBinding(assistant, undefined)?.id).toBe("roleNext");
		const run = vi.fn();
		renderHook(() => useRegisterActions({ roleNext: run }));
		expect(press({ key: "/", code: "Slash", mod: true }, ctrl)).toBe(true);
		expect(press({ ...slash, key: "&" }, ctrl)).toBe(false);
		expect(run).toHaveBeenCalledTimes(1);
	});

	it("非法存储不吞普通输入；数字按物理键位录制和查重", () => {
		localStorage.setItem(
			"oryn.keymap",
			'{"palette":[{"key":"a","code":"KeyA"}],"roleNext":null}',
		);
		expect(loadKeymap()).toEqual({ roleNext: null });
		localStorage.setItem("oryn.keymap", "{");
		expect(loadKeymap()).toEqual({});
		const digit = recordCombo(
			new KeyboardEvent("keydown", { key: "&", code: "Digit1", ...ctrl }),
		);
		if (!digit) throw new Error("未录制 Digit1");
		expect(digit.key).toBe("1");
		expect(setBinding(next, [digit])?.id).toBe("sections");
	});

	it("组字、已消费事件、终端和编辑器不触发动作，普通输入框保留原快捷键", () => {
		let count = 0;
		renderHook(() =>
			useRegisterActions({
				palette: () => {
					count++;
				},
			}),
		);
		const field = document.body.appendChild(document.createElement("textarea"));
		const key = { key: "k", ...ctrl };
		try {
			fireEvent.keyDown(field, { ...key, isComposing: true });
			fireEvent.keyDown(field, { ...key, keyCode: 229 });
			field.addEventListener("keydown", (e) => e.preventDefault(), {
				once: true,
			});
			fireEvent.keyDown(field, key);
			for (const name of ["xterm-helper-textarea", "cm-editor"]) {
				field.className = name;
				fireEvent.keyDown(field, key);
			}
			expect(count).toBe(0);
			field.className = "";
			fireEvent.keyDown(field, key);
			expect(count).toBe(1);
		} finally {
			field.remove();
		}
	});
});

describe("输入框按键（composerKeyAction）", () => {
	it.each(
		(["enter", "mod"] as const satisfies readonly SendKey[]).flatMap((send) =>
			composerShortcuts(send).flatMap((s) =>
				s.combos.flatMap((c) =>
					MODS.map(([name, mod]) => ({ send, s, c, name, mod })),
				),
			),
		),
	)("发送键 $send：$s.id（$name 版）→ $s.action", ({ send, s, c, mod }) => {
		const e = {
			key: c.key,
			shiftKey: Boolean(c.shift),
			altKey: Boolean(c.alt),
			...(c.mod ? mod : {}),
		};
		const empty = s.empty ?? false;
		let escAt: number | null = null;
		if (s.twice)
			escAt = composerKeyAction(e, s.busy, null, 1000, empty, send).escAt;
		expect(composerKeyAction(e, s.busy, escAt, 1100, empty, send).action).toBe(
			s.action,
		);
	});

	it("一览跟随发送键：⌘Enter 模式下 Enter 是换行、⌘Enter 发送", () => {
		const of = (send: SendKey, id: string) =>
			composerShortcuts(send)
				.find((s) => s.id === id)
				?.combos.map((c) => formatCombo(c, true));
		expect(of("enter", "send")).toEqual(["Enter"]);
		expect(of("enter", "newline")).toEqual(["⇧Enter"]);
		expect(of("mod", "send")).toEqual(["⌘Enter"]);
		expect(of("mod", "newline")).toEqual(["Enter"]);
		expect(of("mod", "followUp")).toEqual(["⇧⌘Enter"]);
	});
});

describe("formatCombo", () => {
	it("mac 用 ⌥⇧⌘ 连写，其它平台 Ctrl+Shift+Alt", () => {
		const c: KeyCombo = { key: "p", code: "KeyP", mod: true, shift: true };
		expect(formatCombo(c, true)).toBe("⇧⌘P");
		expect(formatCombo(c, false)).toBe("Ctrl+Shift+P");
		const e: KeyCombo = { key: "Enter", code: "Enter", mod: true, alt: true };
		expect(formatCombo(e, true)).toBe("⌥⌘Enter");
		expect(formatCombo(e, false)).toBe("Ctrl+Alt+Enter");
		expect(formatCombo({ key: "Escape", code: "Escape" }, false)).toBe("Esc");
	});
});
