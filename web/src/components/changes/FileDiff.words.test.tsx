/**
 * 单词级高亮的计算量（T45）：密集的长行分批算，每次渲染填的格子数有上限；最终结果与一次算完相同，
 * 来回切换单栏 / 并排不重算。用计算量计数断言，不看墙钟时间。
 */
import { act, render, screen } from "@testing-library/react";
import { useMemo, useState } from "react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { PatchView } from "./FileDiff";
import type { GitFileDiff } from "./git";
import type * as WordDiffLib from "./word-diff";
import { WORD_DIFF_BATCH_CELLS } from "./word-diff";

/** 每次真正求差异所在的批与它用掉的格子数。 */
const { calls } = vi.hoisted(() => ({
	calls: [] as { batch: object | undefined; cells: number; del: string }[],
}));
vi.mock("./word-diff", async (orig) => {
	const real = await orig<typeof WordDiffLib>();
	return {
		...real,
		wordDiff: ((del, add, batch) => {
			const before = batch.left;
			const out = real.wordDiff(del, add, batch);
			if (out !== undefined)
				calls.push({ batch, cells: before - batch.left, del });
			return out;
		}) satisfies typeof real.wordDiff,
	};
});

/** `pairs` 对替换行，每行约 `4 * reps` 个 token，首尾不同，中间重复 `a,b;` / `b,a;`。 */
function densePatch(pairs: number, reps: number): GitFileDiff {
	const dels = Array.from(
		{ length: pairs },
		(_, i) => `-x${i}${"a,b;".repeat(reps)}p`,
	);
	const adds = Array.from(
		{ length: pairs },
		(_, i) => `+y${i}${"b,a;".repeat(reps)}q`,
	);
	return {
		path: "dense.txt",
		kind: "text",
		truncated: false,
		patch: [`@@ -1,${pairs} +1,${pairs} @@`, ...dels, ...adds, ""].join("\n"),
	} as GitFileDiff;
}

let setSplit: (split: boolean) => void;
function Host({ diff }: { diff: GitFileDiff }) {
	// 虚拟列表首次渲染就要拿到滚动容器：容器挂上之后再渲染 PatchView
	const [el, setEl] = useState<HTMLDivElement | null>(null);
	const scrollRef = useMemo(() => ({ current: el }), [el]);
	const [split, set] = useState(false);
	setSplit = set;
	return (
		<div ref={setEl}>
			{el && (
				<PatchView
					diff={diff}
					error={null}
					scrollRef={scrollRef}
					split={split}
				/>
			)}
		</div>
	);
}

/** 把排着的批次全部算完：每批结束的渲染才会排下一批，要逐批推进。 */
function settle() {
	while (vi.getTimerCount() > 0) act(() => vi.runOnlyPendingTimers());
}

const marked = () =>
	Array.from(
		screen.getByTestId("diff-rows").querySelectorAll("[data-row]"),
	).filter((el) => el.querySelector(".tv-diff-word")).length;

describe("单词级高亮的计算量", () => {
	beforeEach(() => {
		calls.length = 0;
		vi.useFakeTimers();
		vi.spyOn(HTMLElement.prototype, "clientHeight", "get").mockReturnValue(600);
	});
	afterEach(() => {
		vi.useRealTimers();
		vi.restoreAllMocks();
	});

	it("中等密集的行分批算完；每批不超预算，每对只算一次，来回切换不重算", () => {
		render(<Host diff={densePatch(20, 100)} />);
		// 第一次渲染只算得完一批，其余先整行着色
		const first = calls.length;
		expect(first).toBeGreaterThan(0);
		expect(first).toBeLessThan(20);
		settle();

		const perBatch = new Map<object | undefined, number>();
		for (const c of calls)
			perBatch.set(c.batch, (perBatch.get(c.batch) ?? 0) + c.cells);
		expect(Math.max(...perBatch.values())).toBeLessThanOrEqual(
			WORD_DIFF_BATCH_CELLS,
		);
		expect(calls).toHaveLength(20);
		expect(new Set(calls.map((c) => c.del)).size).toBe(20);
		expect(marked()).toBe(40);

		for (const split of [true, false, true]) {
			act(() => setSplit(split));
			settle();
		}
		expect(marked()).toBe(40);
		expect(calls).toHaveLength(20);
	});

	it("接近 2000 字符的密集行：一格都不填，整行着色", () => {
		render(<Host diff={densePatch(250, 490)} />);
		act(() => setSplit(true));
		settle();
		expect(calls.length).toBeGreaterThan(0);
		expect(calls.reduce((n, c) => n + c.cells, 0)).toBe(0);
		expect(marked()).toBe(0);
	});
});
