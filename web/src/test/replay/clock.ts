/**
 * 回放用的假时钟：计时器、动画帧、`performance` 与 `Date` 都走它，回放全程不等真实时间。
 * 起点固定，帧 JSON 里的时间戳据此手写。
 */
import { act } from "@testing-library/react";
import { vi } from "vitest";

/** 2026-01-01T00:00:00Z */
export const T0 = 1_767_225_600_000;

/** 假时钟不接管 setImmediate：只用来让出事件循环，让 fetch 桩的应答体读完。 */
const immediate = globalThis.setImmediate;
const SLICE_MS = 50;

export interface ReplayClock {
	/** 从 T0 起经过的毫秒数 */
	now(): number;
	/** 走 `ms` 毫秒（0 = 只落地已到期的计时器与微任务），每一小段之后结算一次布局。 */
	advance(ms: number): Promise<void>;
	/** 每一小段之后要跑的结算（布局模型） */
	onSettle(cb: () => void): void;
	restore(): void;
}

export function installClock(): ReplayClock {
	vi.useFakeTimers({
		now: T0,
		toFake: [
			"setTimeout",
			"clearTimeout",
			"setInterval",
			"clearInterval",
			"requestAnimationFrame",
			"cancelAnimationFrame",
			"performance",
			"Date",
		],
	});
	let settle = () => {};
	const slice = async (ms: number) => {
		await act(async () => {
			await vi.advanceTimersByTimeAsync(ms);
			await new Promise<void>((done) => immediate(() => done()));
		});
		settle();
	};
	return {
		now: () => Date.now() - T0,
		advance: async (ms) => {
			let left = ms;
			do {
				const step = Math.min(left, SLICE_MS);
				await slice(step);
				left -= step;
			} while (left > 0);
		},
		onSettle: (cb) => {
			settle = cb;
		},
		restore: () => vi.useRealTimers(),
	};
}
