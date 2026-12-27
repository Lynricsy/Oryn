/** 请系统横屏：App 里走壳，不碰网页全屏；旧壳和别的浏览器没有按钮、什么都不做。 */
import { afterEach, describe, expect, it, vi } from "vitest";

const shell = vi.hoisted(() => ({
	host: { kind: "tauri", mobile: { setOrientation: null } } as {
		kind: string;
		mobile: { setOrientation: ((to: string | null) => void) | null } | null;
	},
}));
vi.mock("./host", () => shell);

import { canTurn, turnBack, turnTo } from "./landscape";

afterEach(() => vi.restoreAllMocks());

describe("横屏", () => {
	it("App：横过来、竖回去、还给系统都交给壳", async () => {
		const set = vi.fn();
		shell.host = { kind: "tauri", mobile: { setOrientation: set } };
		expect(canTurn()).toBe(true);
		expect(await turnTo("landscape")).toBe(true);
		await turnTo("portrait");
		turnBack();
		expect(set.mock.calls).toEqual([["landscape"], ["portrait"], [null]]);
	});

	it("旧壳、桌面 App、iPhone 浏览器：没有横屏按钮，点放大也不报错", async () => {
		for (const host of [
			{ kind: "tauri", mobile: { setOrientation: null } },
			{ kind: "tauri", mobile: null },
			{ kind: "web", mobile: null },
		]) {
			shell.host = host;
			expect(canTurn()).toBe(false);
			expect(await turnTo("landscape")).toBe(false);
			turnBack();
		}
	});
});
