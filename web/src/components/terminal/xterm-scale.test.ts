import type { Terminal } from "@xterm/xterm";
import { afterEach, expect, it, vi } from "vitest";
import { themeStore } from "../../state/theme";
import { createXterm } from "./xterm";

const made: Terminal[] = [];
vi.mock("@xterm/xterm", async (original) => {
	const real = await original<typeof import("@xterm/xterm")>();
	return {
		...real,
		Terminal: class extends real.Terminal {
			constructor(...args: ConstructorParameters<typeof Terminal>) {
				super(...args);
				made.push(this);
			}
		},
	};
});

afterEach(() => themeStore.getState().setDisplay({ textScale: "m" }));

it("xterm 字号 = 基准字号 × 文字大小系数，rescale 后取新值", () => {
	window.innerWidth = 1024;
	themeStore.getState().setDisplay({ textScale: "l" });
	const term = createXterm({ onInput: () => {}, onFocus: () => {} });
	expect(made[0]?.options.fontSize).toBeCloseTo(13 * 1.125);
	themeStore.getState().setDisplay({ textScale: "s" });
	term.rescale?.();
	expect(made[0]?.options.fontSize).toBeCloseTo(13 * 0.9);
	term.dispose();
});
