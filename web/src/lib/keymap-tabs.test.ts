/**
 * 两个标签页各改各的快捷键：同一份 localStorage、各自加载一份动作表。
 * 浏览器只给别的标签页派发 `storage` 事件；`tell` 之前就是事件还没到的那一刻。
 */
import { beforeEach, describe, expect, it, vi } from "vitest";
import type { ActionId } from "./actions";
import type { KeyCombo } from "./shortcuts";

const STORAGE_KEY = "oryn.keymap";
const key = (letter: string): KeyCombo => ({
	key: letter,
	code: `Key${letter.toUpperCase()}`,
	mod: true,
	shift: false,
});
const J = key("j");
const M = key("m");

async function openTab() {
	vi.resetModules();
	const a = await import("./actions");
	const { renderHook } = await import("@testing-library/react");
	const { result } = renderHook(() => a.useKeymap());
	return {
		bind: (id: ActionId, value: readonly KeyCombo[] | null | undefined) =>
			a.setBinding(a.actionById(id), value)?.id,
		reset: a.resetKeymap,
		/** 设置页此刻显示的 */
		shown: () => result.current,
	};
}
const tell = async (key: string | null = STORAGE_KEY) => {
	const { act } = await import("@testing-library/react");
	act(() => {
		window.dispatchEvent(new StorageEvent("storage", { key }));
	});
};
const stored = () => JSON.parse(localStorage.getItem(STORAGE_KEY) ?? "{}");

beforeEach(() => localStorage.clear());

describe("两个标签页改快捷键", () => {
	it("各改各的动作：两边都留着，另一页收到后立即显示", async () => {
		const a = await openTab();
		const b = await openTab();
		a.bind("fork", [J]);
		b.bind("share", [M]);
		expect(stored()).toEqual({ fork: [J], share: [M] });
		await tell();
		expect(a.shown()).toEqual({ fork: [J], share: [M] });
		expect(b.shown()).toEqual({ fork: [J], share: [M] });
	});

	it("同一个动作：后写的生效", async () => {
		const a = await openTab();
		const b = await openTab();
		a.bind("fork", [J]);
		b.bind("fork", [M]);
		await tell();
		expect(stored()).toEqual({ fork: [M] });
		expect(a.shown()).toEqual({ fork: [M] });
	});

	it("恢复一个动作的默认键：别的标签页刚改的不丢", async () => {
		const a = await openTab();
		a.bind("fork", [J]);
		const b = await openTab();
		a.bind("share", [M]);
		b.bind("fork", undefined);
		expect(stored()).toEqual({ share: [M] });
	});

	it("全部恢复：连别的标签页改的一起清空，那边也立即跟上", async () => {
		const a = await openTab();
		const b = await openTab();
		a.bind("fork", [J]);
		b.reset();
		await tell();
		expect(localStorage.getItem(STORAGE_KEY)).toBeNull();
		expect(a.shown()).toEqual({});
	});

	it("别的标签页刚占用的键，这边再用时报占用者，不写进去", async () => {
		const a = await openTab();
		const b = await openTab();
		a.bind("fork", [J]);
		expect(b.bind("share", [J])).toBe("fork");
		expect(stored()).toEqual({ fork: [J] });
	});

	it("存着本版本不认识的动作（另一页是别的版本）：改键与单个恢复都原样保留", async () => {
		localStorage.setItem(
			STORAGE_KEY,
			JSON.stringify({ laterAction: [J], fork: [M] }),
		);
		const a = await openTab();
		a.bind("share", null);
		a.bind("fork", undefined);
		expect(stored()).toEqual({ laterAction: [J], share: null });
	});

	it("存储写不进去：改动只在本页生效，之后不被存储里的旧内容盖掉", async () => {
		const a = await openTab();
		const setItem = vi
			.spyOn(Storage.prototype, "setItem")
			.mockImplementation(() => {
				throw new DOMException("full", "QuotaExceededError");
			});
		a.bind("fork", [J]);
		a.bind("share", [M]);
		setItem.mockRestore();
		await tell();
		expect(a.shown()).toEqual({ fork: [J], share: [M] });
	});
});
