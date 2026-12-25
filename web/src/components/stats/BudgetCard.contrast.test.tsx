/** 预算卡的级别文字用够清楚的那组颜色；颜色本身的对比度见 styles/tokens.contrast.test.ts。 */
import { render, screen } from "@testing-library/react";
import { MemoryRouter } from "react-router";
import { describe, expect, it } from "vitest";
import type { BudgetStatus } from "../../api/stats-queries";
import { BudgetCard } from "./BudgetCard";

const status: BudgetStatus = {
	budget: {
		dailyUsd: 10,
		monthlyUsd: 200,
		warnPct: 80,
		timezone: "UTC",
		enabled: true,
	},
	day: {
		key: "2026-11-15",
		from: 0,
		to: 1,
		spentUsd: 8.5,
		limitUsd: 10,
		level: "warn",
	},
	month: {
		key: "2026-11",
		from: 0,
		to: 1,
		spentUsd: 214.5,
		limitUsd: 200,
		level: "over",
	},
};

describe("预算级别文字的对比度", () => {
	it("「接近上限」用 text-warn-ink、「已超出」用 text-err", () => {
		render(
			<MemoryRouter>
				<BudgetCard status={status} />
			</MemoryRouter>,
		);
		const [warn, over] = screen.getAllByTestId("budget-level");
		expect(warn).toHaveClass("text-warn-ink");
		expect(warn).not.toHaveClass("text-warn");
		expect(over).toHaveClass("text-err");
	});
});
