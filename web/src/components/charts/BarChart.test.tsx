import { fireEvent, render, screen } from "@testing-library/react";
import { useState } from "react";
import { describe, expect, it, vi } from "vitest";
import { BarChart } from "./BarChart";
import type { Selection } from "./StackedBars";

const buckets = ["a", "b", "c", "d"].map((k) => ({
	key: k,
	label: k,
	long: `第 ${k} 天`,
}));

function Chart({ onOpen }: { onOpen: (i: number) => void }) {
	const [sel, setSel] = useState<Selection | null>(null);
	return (
		<BarChart
			buckets={buckets}
			series={[
				{ key: "x", label: "X", color: "--viz-1" },
				{ key: "y", label: "Y", color: "--viz-2" },
			]}
			values={[
				[100, 50],
				[0, 0],
				[100, 0.01],
				[9, 9],
			]}
			format={(v) => `$${v}`}
			minHeight={200}
			elapsed={3}
			selected={sel}
			onSelect={setSel}
			onOpen={onOpen}
			ariaLabel="图"
			animationKey="k"
		/>
	);
}

describe("BarChart", () => {
	it("还没到的桶不画也选不到；方向键读出这一桶各项，回车打开", () => {
		const onOpen = vi.fn();
		render(<Chart onOpen={onOpen} />);
		const el = screen.getByRole("group", { name: "图" });
		expect(el.querySelectorAll("[data-bucket]")).toHaveLength(3);
		fireEvent.keyDown(el, { key: "End" });
		expect(el).toHaveTextContent("第 c 天");
		fireEvent.keyDown(el, { key: "ArrowRight" });
		fireEvent.keyDown(el, { key: "Enter" });
		expect(onOpen).toHaveBeenLastCalledWith(2);
		fireEvent.keyDown(el, { key: "Home" });
		expect(el).toHaveTextContent("第 a 天 $150 X $100，Y $50");
		fireEvent.keyDown(el, { key: "Escape" });
		fireEvent.keyDown(el, { key: "Enter" });
		expect(onOpen).toHaveBeenCalledTimes(1);
	});

	it("薄得看不清的一层不单独画线，免得柱子里全是细纹", () => {
		render(<Chart onOpen={() => {}} />);
		const third = document.querySelector("[data-bucket=c]") as Element;
		expect(third.querySelectorAll("path")).toHaveLength(1);
		expect(third.querySelector("path")).toHaveAttribute("data-series", "x");
	});

	it("触屏：第一下只选中，再点同一根才打开", () => {
		const onOpen = vi.fn();
		render(<Chart onOpen={onOpen} />);
		const el = screen.getByRole("group", { name: "图" });
		const tap = () => {
			fireEvent.pointerDown(el, { pointerType: "touch" });
			fireEvent.click(el, { clientX: 100 });
		};
		tap();
		expect(onOpen).not.toHaveBeenCalled();
		tap();
		expect(onOpen).toHaveBeenCalledWith(0);
	});

	it("数个数时刻度不重复：最多 2 个就标 1、2", () => {
		render(
			<BarChart
				buckets={buckets}
				series={[{ key: "x", label: "X", color: "--viz-1" }]}
				values={[[2], [0], [1], [0]]}
				format={(v) => `读数 ${v}`}
				formatAxis={(v) => `刻度 ${v}`}
				whole
				minHeight={200}
				selected={null}
				onSelect={() => {}}
				ariaLabel="图"
				animationKey="a"
			/>,
		);
		expect(screen.getAllByText(/^刻度/).map((e) => e.textContent)).toEqual([
			"刻度 1",
			"刻度 2",
		]);
	});
});
